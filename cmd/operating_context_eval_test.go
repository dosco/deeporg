package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
	"github.com/dosco/graphjin/core/v4/queryshape"
)

// These cases share only the clock and the assertion format. Each uses the
// demo's own provisioner, catalog and database rather than synthetic answers.
func TestOperatingContextDemos(t *testing.T) {
	if os.Getenv("GJ_OPERATING_LIVE") == "1" && os.Getenv("GJ_AGENT_MODEL") == "" && os.Getenv("GJ_AGENT_PROVIDER") == "" {
		t.Setenv("GJ_AGENT_PROVIDER", "openai")
		t.Setenv("GJ_AGENT_MODEL", "gpt-6-luna")
		t.Setenv("GJ_AGENT_API_KEY_ENV", "OPENAI_API_KEY")
	}
	for _, mode := range []string{"worker", "lead"} {
		t.Run(mode, func(t *testing.T) { evaluateOperatingDemos(t, mode == "lead") })
	}
}

func evaluateOperatingDemos(t *testing.T, lead bool) {
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	if testing.Short() {
		t.Skip("embedded demo integration")
	}
	for _, tc := range []struct{ name, table, fields, question, unit string }{
		{"saas-ops", "subscriptions", "currency sum_mrr_cents", "What is the total monthly recurring revenue across every subscription, including active, past due and cancelled subscriptions? Express the amount in major units and include its currency code.", "USD"},
		{"contoso", "sales", "currency_code sum_net_price", "What is the total net price across all sales, broken down by currency code?", "USD"},
		{"coffee-roastery", "green_lots", "sum_remaining_kg", "How much green coffee is left in total, in kg?", "kg"},
		{"corrugated-plant", "work_orders", "sum_quantity_m2", "How much area is on all work orders, in square metres?", "m2"},
		{"pcb-fab", "fab_orders", "sum_panel_qty", "How many panels are on all fabrication orders?", "panel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name != "saas-ops" && os.Getenv("GJ_OPERATING_DEMOS") != "1" && !live {
				t.Skip("set GJ_OPERATING_DEMOS=1 for Docker demos")
			}
			project := t.TempDir()
			if err := copyEvalProjectSkeleton(filepath.Join("..", "examples", tc.name), project); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GO_ENV", "dev")
			capture := &promptCapturingClient{}
			env := evalEnvironment{Lead: lead}
			if !live {
				env.ClientFactory = func(gjagent.Config) (ax.AIClient, error) { return capture, nil }
			}
			const frozen = "2026-03-09T04:30:00Z"
			instance, err := env.Start(context.Background(), gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23, FreezeTime: frozen})
			if err != nil {
				t.Fatal(err)
			}
			defer instance.Close()
			base := strings.TrimSuffix(strings.TrimSuffix(instance.BaseURL(), "/"), "/api/v1/agent")
			patch := `{"scope":"personal","revision":0,"values":{"zone":"America/Los_Angeles","locale":"en-CA"}}`
			req, err := http.NewRequest("PATCH", base+"/api/v1/agent/context", strings.NewReader(patch))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			for k, v := range instance.Headers() {
				req.Header.Set(k, v)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			var settings map[string]any
			if err = json.NewDecoder(res.Body).Decode(&settings); err != nil || res.StatusCode != 200 {
				t.Fatalf("edit context %d %v %v", res.StatusCode, err, settings)
			}
			effective := fmt.Sprint(settings["effective"])
			if !strings.Contains(effective, "Sunday") || !strings.Contains(effective, "Monday") {
				t.Fatal(effective)
			}
			oracle, err := evalIntegrationGraphQL(base, instance.Headers(), fmt.Sprintf("query { %s { %s } }", tc.table, tc.fields))
			var rows struct {
				Data map[string][]map[string]any `json:"data"`
			}
			if err != nil || json.Unmarshal(oracle, &rows) != nil || len(rows.Data[tc.table]) != 1 {
				t.Fatalf("oracle %s %v", oracle, err)
			}
			row := rows.Data[tc.table][0]
			fields := strings.Fields(tc.fields)
			measure := fields[len(fields)-1]
			n, ok := row[measure].(float64)
			if !ok || n <= 0 {
				t.Fatalf("missing measure %s", oracle)
			}
			if tc.unit == "USD" && row[fields[0]] != "USD" {
				t.Fatalf("missing currency %s", oracle)
			}
			response, err := askEvalAgentFull(t, instance, tc.question+" Also tell me which weekday it is in my time zone.")
			if err != nil {
				t.Fatal(err)
			}
			if !live {
				for _, fact := range []string{frozen, "Sunday", "America/Los_Angeles", "en-CA", "resolve_period"} {
					if !strings.Contains(capture.text(), fact) {
						t.Fatalf("missing %s in prompt, status=%v", fact, response["status"])
					}
				}
				return
			}
			answer := strings.ToLower(fmt.Sprint(response["answer"]))
			normalized := strings.NewReplacer(",", "", "²", "2", "square metres", "m2", "square meters", "m2", "kilograms", "kg").Replace(answer)
			if strings.HasSuffix(measure, "_cents") {
				n /= 100
			}
			want := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", n), "0"), ".")
			if !executedOperatingSum(response["actions"], tc.table, measure) {
				t.Errorf("expected a successful %s on %s in the action trail", measure, tc.table)
			}
			if response["status"] != "answered" || !strings.Contains(normalized, strings.ToLower(tc.unit)) || !strings.Contains(normalized, "sunday") || !regexp.MustCompile(`(^|[^0-9.])`+regexp.QuoteMeta(want)+`(\.0+)?([^0-9.]|\.([^0-9]|$)|$)`).MatchString(normalized) {
				t.Fatalf("expected %s %s on Sunday via %s, got %v %s %v", want, tc.unit, measure, response["status"], answer, response["errors"])
			}
			t.Log(answer)
		})
	}
}

func executedOperatingSum(actions any, table, measure string) bool {
	list, _ := actions.([]any)
	for _, raw := range list {
		a, _ := raw.(map[string]any)
		if a["tool"] != "execute_graphql" || a["status"] != "ok" {
			continue
		}
		args, _ := a["args"].(map[string]any)
		query, _ := args["query"].(string)
		facts, err := queryshape.Aggregates(query)
		if err != nil {
			continue
		}
		for _, f := range facts {
			if f.Table == table && f.Operation+"_"+f.Column == measure {
				return true
			}
		}
	}
	return false
}
