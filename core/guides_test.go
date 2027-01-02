package core

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

func TestGuideSearch(t *testing.T) {
	for search, id := range map[string]string{
		"AnalyzeImpact":        "go:impact_analysis",
		"ExplainMetricHistory": "go:metric_history",
		"Which saved metrics, alerts or pending decisions would this change affect?": "go:impact_analysis",
		"Why did the matched balance change between two dates?":                      "go:metric_history",
		"retry a lost write":         "language:directive.receipt",
		"@outcome":                   "language:directive.outcome",
		"explain a metric":           "language:directive.outcome",
		"CompareScenarios":           "go:scenarios",
		"optimize scenarios":         "go:scenarios",
		"PreviewImpact":              "go:impact",
		"WithGoalPolicy":             "go:goal_policy",
		"@goal":                      "language:directive.goal",
		"query @goal across sources": "language:directive.goal",
		"prepare a goal query":       "go:prepare_goal",
		"ResolveGoalTargets":         "go:prepare_goal",
		"ApplyReviewedGoal":          "go:review_goal",
		"ResumeGoal":                 "go:recover_goal",
		"PlanGoalRepair":             "go:repair_goal",
		"PrepareGoalRepair":          "go:repair_goal",
		"repair a stale goal":        "go:repair_goal",
		"resume an interrupted goal": "go:recover_goal",
		"How do I prevent duplicate writes after a timeout?": "language:directive.receipt",
		"what was the past value of an audited field":        "language:directive.history",
		"cross database compensation":                        "language:directive.recover",
		"transaction all or nothing":                         "language:directive.atomic",
		"calculate a rolling average":                        "language:directive.moving",
		"group by account":                                   "language:pattern.grouped_summary",
		"group by customer":                                  "language:pattern.grouped_summary",
		"group_by":                                           "language:pattern.grouped_summary",
		"what actions can achieve a goal?":                   "go:planning",
		"max_db_calls":                                       "language:directive.budget",
		"filter on a computed field":                         "language:query_pattern.computed_filter",
		"cheapest sequence of actions to reach a goal":       "go:planning",
		"plan a state transition":                            "go:state_route",
		"preview a mutation":                                 "go:preview",
		"@history":                                           "language:directive.history",
		"cursor pagination next page":                        "language:pattern.cursor",
		"sort highest price":                                 "language:pattern.order",
		"nested relationship":                                "language:pattern.nested",
	} {
		hits := SearchGuides(search, 3)
		if len(hits) == 0 || len(hits) > 3 || hits[0].ID != id {
			t.Errorf("%s want %s got %v", search, id, hits)
		}
		if !reflect.DeepEqual(hits, SearchGuides(search, 3)) {
			t.Fatal("unstable guide order")
		}
	}
	if hits := SearchGuides("unknownxyz", 3); len(hits) > 0 {
		t.Fatalf("unexpected fallback %v", hits)
	}
	if _, ok := LookupGuide("table:users"); ok {
		t.Fatal("schema ID treated as a guide")
	}
}

func TestGuideCoverage(t *testing.T) {
	param := regexp.MustCompile(`\$([a-zA-Z_][a-zA-Z0-9_]*)`)
	snap := BuildCatalogSnapshot(nil, nil)
	for _, f := range LanguageFeatures() {
		id := "language:" + f.ID
		g, ok := LookupGuide(id)
		if !ok || len(g.Examples) != len(f.Examples) {
			t.Errorf("feature missing guide %s", id)
			continue
		}
		for i, ex := range g.Examples {
			if ex.Code != f.Examples[i] {
				t.Errorf("guide drift %s", id)
			}
		}
		var usage bool
		for _, d := range snap.CardDetails(id) {
			if d.Section != "usage" {
				continue
			}
			var item Guide
			if err := json.Unmarshal([]byte(d.DataJSON), &item); err != nil || item.When != g.When || item.Outcome != g.Outcome {
				t.Errorf("usage drift for %s", id)
			}
			usage = true
		}
		if !usage {
			t.Errorf("catalog detail missing guide for %s", id)
		}
	}
	for _, hit := range SearchGuides("", 0) {
		t.Run(hit.ID, func(t *testing.T) {
			g, ok := LookupGuide(hit.ID)
			if !ok || g.When == "" || g.Outcome == "" || len(g.Examples) == 0 || len(g.Limits) == 0 || len(g.Related) == 0 {
				t.Fatalf("incomplete %+v", g)
			}
			if found := SearchGuides(g.ID, 1); len(found) != 1 || found[0] != hit {
				t.Fatalf("roundtrip %v", found)
			}
			for _, id := range g.Related {
				if _, ok := LookupGuide(id); !ok {
					t.Errorf("broken link %s", id)
				}
			}
			for _, example := range g.Examples {
				ex := example.Code
				var vars map[string]any
				if len(example.Variables) > 0 {
					if err := json.Unmarshal(example.Variables, &vars); err != nil {
						t.Fatal(err)
					}
				}
				for _, match := range param.FindAllStringSubmatch(ex, -1) {
					if _, ok := vars[match[1]]; !ok {
						t.Errorf("missing sample variable %s", match[1])
					}
				}
				for k := range vars {
					if !strings.Contains(ex, "$"+k) {
						t.Errorf("unused variable %s", k)
					}
				}
				if !strings.Contains(g.Markdown(), ex) {
					t.Errorf("markdown omitted example")
				}
				var err error
				switch {
				case g.Language == "go":
					_, err = parser.ParseFile(token.NewFileSet(), "example.go", "package example\nfunc example(){\n"+ex+"\n}", 0)
				case strings.HasPrefix(ex, "type "):
					_, err = qcode.ParseSchema([]byte("# dbinfo:postgres,140000,public\n" + ex + "\n"))
				default:
					if strings.HasPrefix(ex, "where:") {
						ex = "{ products(" + ex + ") { id } }"
					}
					if strings.HasPrefix(ex, "running_total:") {
						ex = "{ orders { " + ex + " } }"
					}
					_, err = ParseDocument(ex)
				}
				if err != nil {
					t.Errorf("%s failed to parse: %v", ex, err)
				}
			}
		})
	}
}

func TestGuideCopies(t *testing.T) {
	const id = "language:directive.running"
	g, _ := LookupGuide(id)
	before := g.Markdown()
	g.Arguments[0].Values[0] = "changed"
	g.Limits[0] = "changed"
	g.Examples[0].Code = "changed"
	g.Related[0] = "changed"
	for _, f := range LanguageFeatures() {
		if f.ID == "directive.running" {
			f.Arguments[0].Values[0] = "changed"
		}
	}
	g, _ = LookupGuide(id)
	if g.Markdown() != before {
		t.Fatalf("mutable guide registry")
	}
}
