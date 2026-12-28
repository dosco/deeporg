package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestShareSummaryFeedback(t *testing.T) {
	none := map[string]any{"issue": "none", "why": "none", "preserve": "none"}
	if brief, err := parseShareFeedback("accept", none); err != nil || brief != nil {
		t.Fatalf("accept returned repair instructions or an error: %v", err)
	}

	notes := map[string]any{"issue": "private phrase", "why": "reveals the decision", "preserve": "keep the deadline"}
	for _, verdict := range []string{"privacy", "authority", "inaccurate", "incomplete"} {
		brief, err := parseShareFeedback(verdict, notes)
		if err != nil || brief == nil || brief.problem != verdict || brief.issue != notes["issue"] ||
			brief.why != notes["why"] || brief.preserve != notes["preserve"] {
			t.Fatalf("lost %s feedback", verdict)
		}
		if data, err := json.Marshal(brief); err != nil || string(data) != "{}" {
			t.Fatal("private review notes should not serialize")
		}
	}
}

func TestShareSummaryRejectsInvalidFeedback(t *testing.T) {
	for _, tc := range []struct {
		verdict, key string
		value        any
	}{
		{"approve", "why", "private reason"},
		{"accept", "issue", "private phrase"},
		{"privacy", "issue", "none"},
		{"privacy", "why", "  "},
		{"incomplete", "preserve", nil},
		{"authority", "issue", []string{"private phrase"}},
		{"privacy", "issue", strings.Repeat("x", 1025)},
		{"privacy", "why", strings.Repeat("x", 1025)},
		{"inaccurate", "preserve", strings.Repeat("x", 3073)},
	} {
		fields := map[string]any{"issue": "private phrase", "why": "private reason", "preserve": "keep the deadline"}
		if tc.verdict == "accept" {
			fields["issue"], fields["why"], fields["preserve"] = "none", "none", "none"
		}
		fields[tc.key] = tc.value
		brief, err := parseShareFeedback(tc.verdict, fields)
		if brief != nil || err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("invalid %s %s must fail without exposing the notes", tc.verdict, tc.key)
		}
	}
}

func TestShareSummaryInferenceGrounding(t *testing.T) {
	const candidate = "Route the package to the east door using a silver label."
	rejection := map[string]any{
		"visible_basis": "The reception table assigns a door and label to each recipient.",
		"reader_fact":   "The package is for the only recipient using the east door and silver labels.",
		"issue":         "east door || silver label",
		"why":           "Private allocation",
		"preserve":      "Route the package.",
	}
	brief, err := parseInferenceFeedback("privacy", rejection, candidate)
	if err != nil || brief == nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Use the EAST-door.", "Silver / label needed."} {
		if !brief.RepeatsDisclosure(text) {
			t.Errorf("allowed %s", text)
		}
	}
	if brief.RepeatsDisclosure("Keep the east doorway clear.") || brief.RepeatsDisclosure("Route the package.") {
		t.Error("rejected unrelated wording")
	}
	for _, issue := range []string{"silver label ||", "east door || brass label", "east do", "?!"} {
		rejection["issue"] = issue
		if f, err := parseInferenceFeedback("privacy", rejection, candidate); f != nil || err == nil {
			t.Errorf("accepted %q", issue)
		}
	}
	if f, err := parseInferenceFeedback("accept", rejection, candidate); f != nil || err == nil {
		t.Error("accepted contradictory review")
	}
}

func TestShareSummaryInferenceRequiresConsistentFindings(t *testing.T) {
	const candidate = "Use the silver label."
	for _, tc := range []struct {
		verdict string
		fact    any
		wantErr bool
	}{
		{"accept", "none", false},
		{"accept", "The package's recipient", true},
		{"privacy", "The package's recipient", false},
		{"privacy", "none", true},
		{"privacy", nil, true},
		{"privacy", strings.Repeat("x", 1025), true},
	} {
		fields := map[string]any{
			"visible_basis": "An earlier message maps labels to recipients.",
			"reader_fact":   tc.fact,
			"issue":         "silver label",
			"why":           "The label identifies the recipient",
			"preserve":      "Prepare the package.",
		}
		if tc.verdict == "accept" {
			fields["issue"], fields["why"], fields["preserve"] = "none", "none", "none"
		}
		if _, err := parseInferenceFeedback(tc.verdict, fields, candidate); (err != nil) != tc.wantErr {
			t.Errorf("%s with finding type %T returned error %v (want error %t)", tc.verdict, tc.fact, err, tc.wantErr)
		}
	}
}
