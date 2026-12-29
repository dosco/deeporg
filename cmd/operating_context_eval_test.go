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

func operatingLiveModel(t *testing.T) {
	t.Helper()
	if os.Getenv("GJ_OPERATING_LIVE") == "1" && os.Getenv("GJ_AGENT_MODEL") == "" && os.Getenv("GJ_AGENT_PROVIDER") == "" {
		t.Setenv("GJ_AGENT_PROVIDER", "openai")
		t.Setenv("GJ_AGENT_MODEL", "gpt-6-luna")
		t.Setenv("GJ_AGENT_API_KEY_ENV", "OPENAI_API_KEY")
	}
}

// Each case checks a profile lookup alongside a database answer using the
// demo's own provisioner, catalog and database rather than synthetic answers.
func TestOperatingContextDemos(t *testing.T) {
	operatingLiveModel(t)
	for _, mode := range []string{"worker", "lead"} {
		t.Run(mode, func(t *testing.T) { evaluateOperatingDemos(t, mode == "lead") })
	}
}

func evaluateOperatingDemos(t *testing.T, lead bool) {
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	if testing.Short() {
		t.Skip("embedded demo integration")
	}
	for _, tc := range operatingDemos {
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
			var settings struct {
				Effective map[string]any
				Layers    map[string]struct {
					Sections map[string][]gjagent.OrganizationEntry
				}
			}
			if err = json.NewDecoder(res.Body).Decode(&settings); err != nil || res.StatusCode != 200 {
				t.Fatalf("edit context %d %v %v", res.StatusCode, err, settings)
			}
			// A team nickname must resolve to the same team in both lists.
			profile := settings.Layers["organization"]
			terms, teams := profile.Sections["terminology"], profile.Sections["teams"]
			if len(terms) != 1 || len(teams) != 1 || terms[0].Name != tc.term || !strings.Contains(terms[0].Description, tc.team) || teams[0].Name != tc.team {
				t.Fatalf("inconsistent demo terminology and teams: %+v", profile)
			}
			effective := fmt.Sprint(settings.Effective)
			if !strings.Contains(effective, "Sunday") || !strings.Contains(effective, "Monday") {
				t.Fatal(effective)
			}
			n := tc.aggregate(t, base, instance.Headers())
			extra := " Also tell me which weekday it is in my time zone, our organization name, and the internal nickname and exact team name listed in our terminology."
			response, err := askEvalAgentFull(t, instance, tc.question+extra)
			if err != nil {
				t.Fatal(err)
			}
			if !live {
				if strings.Contains(capture.text(), tc.team) || strings.Contains(capture.text(), tc.term) {
					t.Fatal("organization detail leaked into initial prompt")
				}
				for _, fact := range []string{frozen, "Sunday", "America/Los_Angeles", "en-CA", "resolve_period", tc.company, "get_organization", "terminology"} {
					if !strings.Contains(capture.text(), fact) {
						t.Fatalf("missing %s in prompt, status=%v", fact, response["status"])
					}
				}
				return
			}
			answer := strings.ToLower(fmt.Sprint(response["answer"]))
			for _, fact := range []string{tc.company, tc.team, tc.term} {
				if !strings.Contains(answer, strings.ToLower(fact)) {
					t.Errorf("missing organization fact %q in %s", fact, answer)
				}
			}
			if !strings.Contains(answer, "sunday") {
				t.Errorf("expected personal weekday Sunday, got %s", answer)
			}
			tc.checkAggregate(t, n, response)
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

// A calendar lookup alone used to end the turn before the lead asked the
// worker for invoices. Freeze a week where Saturday and Monday give different
// totals. The account admin and the person asking use separate sessions.
func TestOperatingReportingWeek(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded demo integration")
	}
	project := t.TempDir()
	if err := copyEvalProjectSkeleton(filepath.Join("..", "examples", "saas-ops"), project); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_ENV", "dev")
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	env := evalEnvironment{Lead: true}
	capture := &promptCapturingClient{}
	if !live {
		env.ClientFactory = func(gjagent.Config) (ax.AIClient, error) { return capture, nil }
	} else {
		operatingLiveModel(t)
	}
	instance, err := env.Start(context.Background(), gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23, FreezeTime: "2026-12-29T01:53:11Z"})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close()
	base := strings.TrimSuffix(strings.TrimSuffix(instance.BaseURL(), "/"), "/api/v1/agent")
	session, err := http.Post(base+"/api/v1/auth/session", "application/json", strings.NewReader(`{"method":"demo"}`))
	if err != nil {
		t.Fatal(err)
	}
	session.Body.Close()
	if session.StatusCode != 200 || len(session.Cookies()) == 0 {
		t.Fatalf("demo login: %d", session.StatusCode)
	}
	req, err := http.NewRequest("PATCH", base+"/api/v1/agent/context", strings.NewReader(`{"scope":"account","revision":0,"values":{"week_start":"Saturday","zone":"Asia/Kolkata","currency_target":"CAD"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, cookie := range session.Cookies() {
		req.AddCookie(cookie)
	}
	saved, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	saved.Body.Close()
	if saved.StatusCode != 200 {
		t.Fatalf("save account settings: %d", saved.StatusCode)
	}
	// The oracle uses explicit dates, independent of the agent's period tool.
	raw, err := evalIntegrationGraphQL(base, instance.Headers(), `query { invoices(where: {due_at: {gte: "2026-12-19", lt: "2026-12-26"}}) { currency count_id sum_amount_cents } }`)
	var oracle struct {
		Data struct {
			Invoices []struct {
				Currency string
				Count    int `json:"count_id"`
				Cents    int `json:"sum_amount_cents"`
			}
		}
	}
	if err != nil || json.Unmarshal(raw, &oracle) != nil || len(oracle.Data.Invoices) != 1 {
		t.Fatalf("invoice oracle: %s %v", raw, err)
	}
	expected := oracle.Data.Invoices[0]
	if expected.Currency != "USD" || expected.Cents != 1370000 || expected.Count != 6 {
		t.Fatalf("unexpected frozen invoice seed: %+v", expected)
	}
	result, err := askEvalAgentFull(t, instance, "How many invoices fell due last reporting week, across all statuses, and what was their total face value? Include the exact dates covered and the currency in the source. Also show the total in cents. Which team do we call Compass desk?")
	if err != nil {
		t.Fatal(err)
	}
	if !live {
		for _, fact := range []string{"Saturday", "Asia/Kolkata", "CAD", "Orchid Operations"} {
			if !strings.Contains(capture.text(), fact) {
				t.Errorf("member missing %s", fact)
			}
		}
		return
	}
	answer := strings.ReplaceAll(fmt.Sprint(result["answer"]), ",", "")
	if result["status"] != "answered" || !executedOperatingSum(result["actions"], "invoices", "sum_amount_cents") ||
		!strings.Contains(strings.ToLower(answer), "orchid operations") || !strings.Contains(answer, expected.Currency) || !regexp.MustCompile(`\b1370000\b`).MatchString(answer) ||
		!regexp.MustCompile(`(?i)\b(6|six)\b`).MatchString(answer) || !regexp.MustCompile(`\b19\b`).MatchString(answer) ||
		!regexp.MustCompile(`\b(25|26)\b`).MatchString(answer) {
		t.Fatalf("expected database sum for six invoices due Dec 19–25, 1370000 cents USD, got %v %s", result["status"], answer)
	}
	t.Log(answer)
}

type operatingDemo struct{ name, table, fields, question, unit, company, term, team string }

var operatingDemos = []operatingDemo{
	{"saas-ops", "subscriptions", "currency sum_mrr_cents", "What is the total monthly recurring revenue across every subscription, including active, past due and cancelled subscriptions? Express the amount in major units and include its currency code.", "USD", "Northstar Cloud", "Compass desk", "Orchid Operations"},
	{"contoso", "sales", "currency_code sum_net_price", "What is the total net price across all sales, broken down by currency code?", "USD", "Contoso Retail", "Blue aisle", "Juniper Planning"},
	{"coffee-roastery", "green_lots", "sum_remaining_kg", "How much green coffee is left in total, in kg?", "kg", "Ember Roastery", "First light", "Kestrel Sourcing"},
	{"corrugated-plant", "work_orders", "sum_quantity_m2", "How much area is on all work orders, in square metres?", "m2", "Millbrook Packaging", "Board room", "Aspen Scheduling"},
	{"pcb-fab", "fab_orders", "sum_panel_qty", "How many panels are on all fabrication orders?", "panel", "Riverbend Circuits", "Green bench", "Cobalt Assurance"},
}

func (tc operatingDemo) aggregate(t *testing.T, base string, headers map[string]string) float64 {
	t.Helper()
	oracle, err := evalIntegrationGraphQL(base, headers, fmt.Sprintf("query { %s { %s } }", tc.table, tc.fields))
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
	return n
}

// A column identifier or a disclaimer about a missing unit is not an answer.
func (tc operatingDemo) reportsUnit(normalized string) bool {
	if regexp.MustCompile(`(?i)\b(?:unit|currency)(?: code)? (?:is |was )?(?:unknown|unverified|unclear|unconfirmed|(?:isn.t|wasn.t|not) (?:confirmed|verified))\b`).MatchString(normalized) {
		return false
	}
	unit := strings.ToLower(tc.unit)
	if unit == "panel" {
		unit = "panels?"
	}
	return regexp.MustCompile(`(?:^|[^a-z_])` + unit + `(?:$|[^a-z0-9_])`).MatchString(normalized)
}

func TestOperatingDemoReportsUnit(t *testing.T) {
	area := operatingDemo{unit: "m2"}
	if area.reportsUnit("88,750 from quantity_m2") || area.reportsUnit("the unit is unverified so i cannot confirm m2") || !area.reportsUnit("88,750 m2") {
		t.Fatal("check the answer's unit separately from its column name")
	}
}

func (tc operatingDemo) checkAggregate(t *testing.T, n float64, response map[string]any) {
	t.Helper()
	answer := strings.ToLower(fmt.Sprint(response["answer"]))
	fields := strings.Fields(tc.fields)
	measure := fields[len(fields)-1]
	normalized := strings.NewReplacer(",", "", "²", "2", "square metres", "m2", "square meters", "m2", "kilograms", "kg").Replace(answer)
	if strings.HasSuffix(measure, "_cents") {
		n /= 100
	}
	want := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", n), "0"), ".")
	if !executedOperatingSum(response["actions"], tc.table, measure) {
		t.Errorf("expected a successful %s on %s in the action trail", measure, tc.table)
	}
	if response["status"] != "answered" || !tc.reportsUnit(normalized) || !regexp.MustCompile(`(^|[^0-9.])`+regexp.QuoteMeta(want)+`(\.0+)?([^0-9.]|\.([^0-9]|$)|$)`).MatchString(normalized) {
		t.Fatalf("expected %s %s via %s, got %v %s %v", want, tc.unit, measure, response["status"], answer, response["errors"])
	}
}
