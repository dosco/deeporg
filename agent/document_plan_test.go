package agent

import (
	"slices"
	"testing"
)

func TestDocumentPlanValidation(t *testing.T) {
	measures := []DocumentPlanMeasure{
		{MetricID: "balance", Op: "gte", Value: "0", Prefer: "min"},
		{MetricID: "time", Op: "lte", Value: "100", Reserve: "20"},
	}
	b := DocumentBlock{Kind: "compare_plans", ID: "plans", Title: "Plan options", Plan: &DocumentPlan{Measures: measures}}
	d, err := (WorkDocument{}).Apply(DocumentPatch{Title: "Shift plan", Put: []DocumentBlock{b}}, nil)
	if err != nil || d.Blocks[0].Plan.Measures[1].Reserve != "20" {
		t.Fatal(d, err)
	}
	for _, bad := range []DocumentPlanMeasure{
		{MetricID: "balance", Op: "lte", Value: "90"}, {MetricID: "time", Op: "lt", Value: "90"},
		{MetricID: "time", Op: "lte", Value: "90.5"}, {MetricID: "time", Op: "lte", Value: "090"},
		{MetricID: "time", Op: "lte", Value: "90", Reserve: "-1"}, {MetricID: "time", Prefer: "max", Reserve: "1"},
		{MetricID: "time", Prefer: "nearest"}, {MetricID: "time"},
	} {
		next := DocumentPlan{Measures: slices.Clone(measures)}
		next.Measures[1] = bad
		if err := next.Validate(); err == nil {
			t.Fatal("invalid criterion accepted", bad)
		}
	}
	b.Kind, b.Text = "markdown", "A note"
	if _, err := (WorkDocument{}).Apply(DocumentPatch{Title: "Shift plan", Put: []DocumentBlock{b}}, nil); err == nil {
		t.Fatal("plan accepted on a note")
	}
}
