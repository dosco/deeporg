package agent

import (
	"encoding/json"
	"testing"
)

func TestDelegationCountsRequireSettledEvidence(t *testing.T) {
	r := Response{Status: StatusAnswered, Data: map[string]any{"delegations": []any{
		map[string]any{"status": StatusBlocked}, map[string]any{"status": StatusNeedsApproval},
	}}}
	if r.DelegationCounts() != nil {
		t.Fatal("inferred a delegation from query data")
	}
	for _, id := range []any{nil, 0, -1, 2.5, 1, "1", json.Number("2.2")} {
		r.Evidence = map[string]any{"delegations": []any{map[string]any{"delegate": 1}, map[string]any{"delegate": id}}}
		if r.DelegationCounts() != nil {
			t.Fatalf("accepted duplicate or invalid delegate %v", id)
		}
	}
	r.Evidence = map[string]any{"delegations": []any{map[string]any{"delegate": 1}, map[string]any{"delegate": json.Number("2")}}}
	if c := r.DelegationCounts(); c == nil || c.Total != 2 || c.Errors != 0 {
		t.Fatalf("policy stops counted as failures: %+v", c)
	}
	for i := range 3 {
		private := r
		private.PermissionContext, private.DocumentContext, private.ConnectorContext = i == 0, i == 1, i == 2
		if private.DelegationCounts() != nil {
			t.Fatalf("private context %d exposed", i)
		}
	}
	r.Data.(map[string]any)["delegations"].([]any)[1] = map[string]any{"status": "running"}
	if r.DelegationCounts() != nil {
		t.Fatal("intermediate event counted as a settlement")
	}
}
