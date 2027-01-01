package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func installedReport(t *testing.T, s *graphjinService, owner context.Context, name string, maximum int) blueprintFile {
	t.Helper()
	f, err := makeBlueprintFile("ticket-backlog", name, maximum)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.saveBlueprintDraft(owner, "", blueprintDraft{File: f, Imported: true}); err != nil {
		t.Fatal(err)
	}
	return f
}

func reviewRelease(t *testing.T, s *graphjinService, owner context.Context, cmd blueprintCommand) blueprintCommand {
	t.Helper()
	cmd.Action = "compare"
	result, err := s.changeBlueprint(owner, "", cmd)
	if err != nil || result.Review == "" || result.Applied {
		t.Fatal(result, err)
	}
	cmd.Action, cmd.Review = "apply", result.Review
	return cmd
}

func applyRelease(t *testing.T, s *graphjinService, owner context.Context, cmd blueprintCommand) blueprintComparison {
	t.Helper()
	result, err := s.changeBlueprint(owner, "", reviewRelease(t, s, owner, cmd))
	if err != nil || !result.Applied {
		t.Fatal(result, err)
	}
	return result
}

func testPendingRelease(t *testing.T, s *graphjinService, owner context.Context) {
	t.Helper()
	f := installedReport(t, s, owner, "billing-check", 1)
	h := &HttpService{}
	h.Store(s)
	post := func(cmd blueprintCommand, want int) blueprintComparison {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(cmd))).WithContext(owner)
		h.apiV1AgentProfiles("").ServeHTTP(w, req)
		var r blueprintComparison
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return r
	}
	change := blueprintCommand{Action: "compare", Name: f.Blueprint.Name, Change: &blueprintChange{Operation: "retire"}}
	r := post(change, 200)
	change.Action = "apply"
	post(change, 409)
	change.Review = r.Review
	if !post(change, 200).Applied {
		t.Fatal("not retired")
	}
}
