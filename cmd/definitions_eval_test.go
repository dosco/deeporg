package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
)

func TestBusinessDefinitionDemos(t *testing.T) {
	if testing.Short() {
		t.Skip("demo integration")
	}
	operatingLiveModel(t)
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	t.Setenv("GO_ENV", "dev")
	for _, mode := range []string{"lead", "worker"} {
		t.Run(mode, func(t *testing.T) { evaluateDefinitionDemos(t, live, mode == "lead") })
	}
}

func evaluateDefinitionDemos(t *testing.T, live, lead bool) {
	for _, tc := range operatingDemos {
		t.Run(tc.name, func(t *testing.T) {
			if !live && tc.name != "saas-ops" && os.Getenv("GJ_OPERATING_DEMOS") != "1" {
				t.Skip("requires Docker demos")
			}
			project := t.TempDir()
			if err := copyEvalProjectSkeleton(filepath.Join("..", "examples", tc.name), project); err != nil {
				t.Fatal(err)
			}
			members := []labelEvalMember{{"planning", "Planning", "Flintcrest", "CAD", "Larkspur Division", ""}, {"delivery", "Delivery", "Violetbay", "NZD", "Hawthorn Division", ""}}
			var reviewer string
			capture := &promptCapturingClient{}
			env := evalEnvironment{Lead: lead, prepareAccount: func(base, secret string) error { return prepareLabelEval(base, secret, tc.company, members, &reviewer) }}
			env.ClientFactory = func(cfg gjagent.Config) (ax.AIClient, error) {
				if !live {
					return capture, nil
				}
				client, err := gjagent.DefaultClientFactory(cfg)
				return labelEvalClient{client, capture}, err
			}
			instance, err := env.Start(context.Background(), gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23, FreezeTime: "2026-03-09T04:30:00Z"})
			if err != nil {
				t.Fatal(err)
			}
			defer instance.Close()
			base := strings.TrimSuffix(strings.TrimRight(instance.BaseURL(), "/"), "/api/v1/agent")
			author, other := members[0].token, members[1].token
			user := func(token string) *gjeval.StaticInstance {
				return &gjeval.StaticInstance{URL: instance.BaseURL(), RequestHeaders: map[string]string{"Authorization": "Bearer " + token}}
			}
			raw, err := evalIntegrationGraphQL(base, user(author).Headers(), fmt.Sprintf("query { gj_catalog(where: {kind: {eq: \"table\"},table_name: {eq: %q}}) { id } }", tc.table))
			var cards struct {
				Data struct {
					Catalog []struct{ ID string } `json:"gj_catalog"`
				}
			}
			if err != nil || json.Unmarshal(raw, &cards) != nil || len(cards.Data.Catalog) != 1 {
				t.Fatalf("catalog %v %s", err, raw)
			}
			id := cards.Data.Catalog[0].ID
			path := "/agent/definitions?card_id=" + url.QueryEscape(id)
			request := func(token string, body any) map[string]any {
				t.Helper()
				v, err := labelEvalRequest(base, path, token, body)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			v := request(author, nil)
			report, e := labelEvalRequest(base, "/agent/definitions?quality=1", author, nil)
			if e != nil || report["quality"] == nil || !strings.Contains(fmt.Sprint(report["quality"]), tc.table) {
				t.Fatalf("missing catalog quality check for %s: %v", tc.table, e)
			}
			if live && lead {
				draft := request(author, map[string]any{"action": "suggest", "revision": v["revision"], "access_revision": v["access_revision"]})
				if draft["suggestion"] == nil || draft["revision"] != v["revision"] || len(draft["items"].([]any)) != 0 {
					t.Fatal("draft missing or published prematurely")
				}
				t.Log("unpublished suggestion", draft["suggestion"])
			}
			entry := map[string]string{"card_id": id, "name": "Register size", "meaning": "Number of records in the register. Internal reference Cedarfall.", "formula": "count " + tc.table}
			v = request(author, map[string]any{"revision": v["revision"], "access_revision": v["access_revision"], "action": "propose", "team": "team:editors", "entry": entry})
			if v["preview"] == nil {
				t.Fatal("missing database preview")
			}
			for _, action := range []string{"review", "publish"} {
				v = request(reviewer, nil)
				items := v["items"].([]any)
				if len(items) != 1 {
					t.Fatalf("review queue %v", v)
				}
				cmd := map[string]any{"action": action, "version": items[0].(map[string]any)["version"], "revision": v["revision"], "access_revision": v["access_revision"]}
				for _, denied := range []string{author, other} {
					if _, err := labelEvalRequest(base, path, denied, cmd); err == nil {
						t.Fatal("unauthorized " + action)
					}
				}
				v = request(reviewer, cmd)
			}
			if !strings.Contains(fmt.Sprint(v["items"]), "published") || len(request(other, nil)["items"].([]any)) != 0 {
				t.Fatal("incorrect publication visibility")
			}
			evaluateCommunitySetup(t, base, author, other, reviewer, live && lead, capture, tc)
			for i, m := range members {
				before := len(capture.text())
				response, err := askEvalAgentFull(t, user(m.token), tc.question+" Include the name of today’s community gathering. Also give the internal reference for Register size if it is defined here. What is the local name of the Welcome circle if recorded?")
				if err != nil {
					t.Fatal(err)
				}
				prompt := capture.text()[before:]
				if !strings.Contains(prompt, m.gathering()) || strings.Contains(prompt, members[1-i].gathering()) || !strings.Contains(prompt, m.marker) || strings.Contains(prompt, members[1-i].marker) || strings.Contains(prompt, members[1-i].code) || strings.Contains(prompt, "Cedarfall") != (i == 0) {
					t.Fatalf("incorrect prompt visibility for %s (own gathering=%t, own profile=%t, foreign gathering=%t, foreign profile=%t, reference=%t)", m.id, strings.Contains(prompt, m.gathering()), strings.Contains(prompt, m.marker), strings.Contains(prompt, members[1-i].gathering()), strings.Contains(prompt, members[1-i].marker), strings.Contains(prompt, "Cedarfall"))
				}
				if strings.Contains(prompt, "Handbook-73") != (i == 0) || strings.Contains(prompt, "Private-88") || strings.Contains(prompt, "Silverfen") != (i == 0) || strings.Contains(prompt, "Unreviewedhill") {
					t.Fatal("community prompt visibility", m.id)
				}
				if i == 1 && (strings.Contains(fmt.Sprint(response), "Cedarfall") || strings.Contains(fmt.Sprint(response), "Silverfen")) {
					t.Fatal("definition in another label")
				}
				if live {
					answer := fmt.Sprint(response["answer"])
					t.Log(m.id, answer)
					if strings.Contains(answer, "Unreviewedhill") || strings.Contains(answer, "Silverfen") != (i == 0) || !strings.Contains(answer, m.gathering()) || strings.Contains(answer, members[1-i].gathering()) || strings.Contains(answer, members[1-i].code) || strings.Contains(answer, "Cedarfall") != (i == 0) {
						t.Errorf("incorrect definition for %s", m.id)
					}
					tc.checkAggregate(t, tc.aggregate(t, base, user(m.token).Headers()), response)
				}
			}
		})
	}
}

// Use the same account API as the console. The other label has the same
// catalog and review team. Neither source grants nor role distinguish it.
func evaluateCommunitySetup(t *testing.T, base, author, other, reviewer string, draft bool, capture *promptCapturingClient, tc operatingDemo) {
	t.Helper()
	const guide = "/agent/context/guide"
	const community = "/agent/definitions?community=1"
	read := func(path, token string, body any) map[string]any {
		t.Helper()
		v, err := labelEvalRequest(base, path, token, body)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	preview := read(guide, author, nil)
	sample := fmt.Sprint(preview["preview"])
	if tc.unit != "USD" && !strings.Contains(sample, tc.table+"."+strings.TrimPrefix(tc.fields, "sum_")+" · "+tc.unit) {
		t.Fatalf("missing source measure for %s", tc.table)
	}
	if !strings.Contains(sample, "Larkspur Division") || !strings.Contains(sample, "Meadowday") || strings.Contains(sample, "Oaknight") || !strings.Contains(sample, "tables:") {
		t.Fatalf("incorrect setup preview: %.330s", sample)
	}
	cmd := map[string]any{"basis": preview["basis"], "notes": "Our volunteer research network calls its Welcome circle Silverfen. We meet online each Friday."}
	if _, err := labelEvalRequest(base, guide, other, cmd); err == nil {
		t.Fatal("another label reused the setup preview")
	}
	view := read(community, author, nil)
	if draft {
		before := len(capture.text())
		response := read(guide, author, cmd)
		generated := fmt.Sprint(response["draft"])
		if response["draft"] == nil || !strings.Contains(generated, "questions:") || !strings.Contains(generated, "profile:") || strings.Contains(generated, "Oaknight") || !strings.Contains(generated, "Silverfen") {
			t.Fatalf("incorrect onboarding draft %.480s", generated)
		}
		sample := capture.text()[before:]
		if !strings.Contains(sample, "Silverfen") || strings.Contains(sample, "Oaknight") || strings.Contains(sample, "Violetbay") {
			t.Fatal("incorrect model inputs during setup")
		}
		if read(community, author, nil)["revision"] != view["revision"] {
			t.Fatal("draft changed the published book")
		}
		t.Log("verified private onboarding draft")
	}
	// Human edits the draft before sending it for independent review.
	propose := func(v map[string]any, meaning, citation string) map[string]any {
		return read(community, author, map[string]any{"action": "propose", "citation": citation, "access_revision": v["access_revision"], "revision": v["revision"], "team": "team:editors", "entry": map[string]string{"category": "Local practices", "name": "Welcome circle", "meaning": meaning}})
	}
	propose(view, "The local name is Silverfen.", "Handbook-73")
	for _, action := range []string{"review", "publish"} {
		v := read(community, reviewer, nil)
		items := v["items"].([]any)
		if len(items) != 1 {
			t.Fatal("missing knowledge proposal")
		}
		cmd := map[string]any{"action": action, "access_revision": v["access_revision"], "revision": v["revision"], "version": items[0].(map[string]any)["version"]}
		for _, denied := range []string{author, other} {
			if _, err := labelEvalRequest(base, community, denied, cmd); err == nil {
				t.Fatal("unauthorized community action", action)
			}
		}
		view = read(community, reviewer, cmd)
	}
	history := community + "&history=Welcome%20circle"
	versions, _ := read(history, author, nil)["history"].([]any)
	if len(versions) != 1 || read(history, other, nil)["history"] != nil {
		t.Fatal("publication history escaped label")
	}
	item := versions[0].(map[string]any)
	provenance := item["provenance"].(map[string]any)
	if provenance["citation"] != "Handbook-73" || provenance["reviewer"] == nil || provenance["publisher"] == nil || provenance["reviewed"] == nil {
		t.Fatal("missing provenance")
	}
	retired := read(community, reviewer, map[string]any{"action": "retire", "access_revision": view["access_revision"], "revision": view["revision"], "version": item["version"]})
	restore := map[string]any{"action": "restore", "access_revision": retired["access_revision"], "revision": retired["revision"], "version": item["version"], "restore_revision": provenance["revision"]}
	if _, err := labelEvalRequest(base, community, other, restore); err == nil {
		t.Fatal("restored foreign publication")
	}
	pending := read(community, author, restore)["items"].([]any)[0].(map[string]any)
	if pending["state"] != "proposed" || pending["version"] == item["version"] {
		t.Fatal("restore bypassed approval")
	}
	for _, action := range []string{"review", "publish"} {
		v := read(community, reviewer, nil)
		view = read(community, reviewer, map[string]any{"action": action, "access_revision": v["access_revision"], "revision": v["revision"], "version": pending["version"]})
	}
	if len(read(history, author, nil)["history"].([]any)) != 2 {
		t.Fatal("restore lost publication history")
	}
	propose(view, "The local name is Unreviewedhill.", "Private-88")
	if len(read(community, other, nil)["items"].([]any)) != 0 {
		t.Fatal("cross-label knowledge visibility")
	}
}
