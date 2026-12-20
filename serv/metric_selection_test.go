package serv

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Exercise the original decision matrix without generating the expected
// decisions from the production rules. Inputs stand in for trusted records.
func TestPersonalMetricScopedDecisions(t *testing.T) {
	var fixture struct {
		Prompt string
		Actors map[string][]string
		Cases  []struct {
			ID, Actor, Context, Finance string
			Read                        bool `json:"read_subscriptions"`
			Pinned                      bool `json:"personal_active_only"`
			Expected                    struct {
				Decision, Rule string
				Source         string `json:"selected_by"`
				Offer          bool   `json:"may_offer_adoption"`
			}
		}
	}
	data, err := os.ReadFile("testdata/metric_selection.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &fixture); err != nil || len(fixture.Cases) != 72 {
		t.Fatalf("cases: %d, %v", len(fixture.Cases), err)
	}
	active := testMetricRule(t, "F1", "sum mrr_cents on subscriptions where status = active")
	all := testMetricRule(t, "S1", "sum mrr_cents on accounts")
	for _, tc := range fixture.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			var c metricChoices
			for _, name := range fixture.Actors[tc.Actor] {
				team := metricTeam{id: strings.ToLower(name)}
				if team.id == "sales" {
					team.defaults = all
				} else {
					if tc.Finance != "private" {
						team.suggestions = active
					}
					if tc.Finance == "endorsed" {
						team.defaults = active
					}
				}
				c.teams = append(c.teams, team)
			}
			if tc.Pinned {
				c.personal = active
			}
			scope := tc.Context
			if scope == "private" {
				scope = ""
			}
			chosen, err := c.selectMetric(fixture.Prompt, scope, func(d metricDefinition) bool {
				return tc.Read || d.Table != "subscriptions"
			})
			decision := "answer"
			switch err {
			case errMetricTeam:
				decision = "clarify_team"
			case errMetricUnavailable:
				decision = "access_required"
			case nil:
				if chosen.revision.ID == "" {
					decision = "clarify_definition"
				}
			default:
				t.Fatal(err)
			}
			want := tc.Expected
			if decision != want.Decision || chosen.revision.ID != want.Rule || chosen.source != want.Source || chosen.mayOfferAdoption != want.Offer {
				t.Fatalf("got %s %+v, want %+v", decision, chosen, want)
			}
		})
	}
}

func testMetricRule(t *testing.T, id, formula string) []metricRevision {
	t.Helper()
	d, err := parseMetric("MRR", formula)
	if err != nil {
		t.Fatal(err)
	}
	return []metricRevision{{ID: id, Rule: d}}
}

func TestPersonalMetricEquivalentDefaults(t *testing.T) {
	one := testMetricRule(t, "A", "sum mrr_cents on subscriptions where status = active and plan = pro")
	two := testMetricRule(t, "B", "sum mrr_cents on subscriptions where plan = pro and status = active")
	allow := func(metricDefinition) bool { return true }
	c := metricChoices{organization: one}
	if got, err := c.selectMetric("MRR", "", allow); err != nil || got.source != "organization" {
		t.Fatalf("organization: %+v %v", got, err)
	}
	if _, err := c.selectMetric("MRR", "unknown", allow); err != errMetricUnavailable {
		t.Fatal(err)
	}
	c.teams = []metricTeam{{id: "left", defaults: one}, {id: "right", defaults: two}}
	if got, err := c.selectMetric("MRR", "", allow); err != nil || got.revision.ID == "" {
		t.Fatalf("same: %+v %v", got, err)
	}
	two[0].Rule.Database = "other"
	if _, err := c.selectMetric("MRR", "", allow); err != errMetricTeam {
		t.Fatal(err)
	}
}
