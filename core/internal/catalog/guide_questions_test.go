package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGuideQuestions(t *testing.T) {
	for id, questions := range guideQuestions {
		t.Run(id, func(t *testing.T) {
			g, ok := LookupGuide(id)
			if !ok || len(g.Questions) == 0 || len(g.Questions) != len(questions) {
				t.Fatalf("missing questions for %s", id)
			}
			data, err := json.Marshal(g)
			if err != nil || !strings.Contains(string(data), `"questions":`) {
				t.Fatal("structured questions", err)
			}
			for _, q := range questions {
				if strings.TrimSpace(q) == "" || !strings.Contains(g.Markdown(), q) {
					t.Fatal("missing question in Markdown", q)
				}
				if hits := SearchGuides(q, 1); len(hits) != 1 || hits[0].ID != id {
					t.Errorf("question %q led to %v", q, hits)
				}
			}
			g.Questions[0] = "changed"
			next, _ := LookupGuide(id)
			if next.Questions[0] == "changed" {
				t.Fatal("mutable question registry")
			}
		})
	}
}

func TestGuideTaskParaphrases(t *testing.T) {
	for q, want := range map[string]string{
		"Which option keeps revenue above our minimum?":     "go:scenarios",
		"Is my recovery still pending?":                     "go:scenarios",
		"Find my recovery approval":                         "go:scenarios",
		"Did the owner approve it?":                         "go:scenarios",
		"why did the owner approve":                         "go:scenarios",
		"which change meets both limits":                    "go:scenarios",
		"check a linked recovery status":                    "go:scenarios",
		"how do I monitor a change and propose a recovery?": "go:scenarios",
		"what caused the shortfall":                         "go:scenarios",
		"Why did revenue drop?":                             "language:directive.outcome",
		"How did our totals change between periods?":        "language:directive.outcome",
		"preview the impact of an edit":                     "go:impact",
		"recover an interrupted goal":                       "go:recover_goal",
		"repair a stale plan":                               "go:repair_goal",
		"rolling average":                                   "language:directive.moving",
		"history of an audited value":                       "language:directive.history",
		"limit database calls":                              "language:directive.budget",
		"compare scenarios":                                 "go:scenarios",
		"@outcome":                                          "language:directive.outcome",
	} {
		if hits := SearchGuides(q, 4); len(hits) == 0 || hits[0].ID != want {
			t.Errorf("%q want %q got %v", q, want, hits)
		}
	}
}
