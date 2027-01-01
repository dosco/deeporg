package serv

import (
	"strings"
	"testing"
)

func checkStandingRequirements(t *testing.T, w standingWorkflow, m standingMapping, v standingView) {
	t.Helper()
	n := len(w.Inputs)
	want := n + 1
	if m.Mode == "approval" {
		want++
	}
	if len(v.Requirements) != want || v.Requirements[n].Operation != "schedule" || v.Requirements[n].Status != "available" {
		t.Fatalf("wrong requirements %+v", v.Requirements)
	}
	for i, slot := range w.Inputs {
		req := v.Requirements[i]
		if req.Operation != "read" || req.Target != slot.Name || strings.Join(req.Fields, " ") != slot.Fields || req.Status == "available" && !v.Reading.known() {
			t.Fatal("wrong read", req)
		}
	}
	if m.Mode == "approval" {
		req := v.Requirements[n+1]
		if req.Target != w.Tool || req.Status != "needs_approval" || req.Limit != m.Limit {
			t.Fatal("connector scope", req)
		}
	}
}
