package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestOrganizationValidation(t *testing.T) {
	s, _, ctx := newMetricService(t)
	for _, bad := range []string{
		`{"values":{"name":" "}}`, `{"values":{"zone":"UTC"}}`, `{"values":{"teams":"foo"}}`,
		`{"values":{"industry":"foo\tbar"}}`, `{"values":{"industry":"` + strings.Repeat("界", 101) + `"}}`,
		`{"values":{},"measures":[{}]}`, `{"values":{},"sections":{"teams":[]}}`,
		`{"values":{},"sections":{"name":[{"name":"x","description":"y"}]}}`,
		`{"values":{},"sections":{"locations":[{"name":"x","description":"a"},{"name":"X","description":"b"}]}}`,
		`{"values":{},"sections":{"teams":[{"name":"a"}]}}`,
	} {
		var doc operatingSettings
		if err := json.Unmarshal([]byte(bad), &doc); err != nil {
			t.Fatal(err)
		}
		if err := validateOrganization(doc, false); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	good := operatingSettings{Values: map[string]string{}, Sections: map[string][]gjagent.OrganizationEntry{"teams": {{Name: "x", Description: "y"}}}}
	if err := validateOrganization(good, true); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"installation", "account", "personal"} {
		if s.validateOperating(ctx, scope, good) == nil {
			t.Errorf("organization sections accepted in %s", scope)
		}
	}
	good.Values["name"] = "Other"
	if validateOrganization(good, true) == nil {
		t.Error("overrode directory name")
	}
}

func TestOrganizationDirectory(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) { c.Auth.Type = "jwt"; c.Auth.JWT.Secret = accountsTestSecret })
	d := testWorkspaceDirectory(t).workspaceDirectory
	s.workspaceDirectory = d
	ctx := externalWorkspaceContext(t, s, map[string]any{"iss": "https://id.example", "sub": "lead"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	memberCtx := externalWorkspaceContext(t, s, map[string]any{"iss": "https://id.example", "sub": "analyst"})
	member, _, err := s.workspaceMemberships(memberCtx)
	if err != nil {
		t.Fatal(err)
	}
	id, err := d.createWithDetails(ctx, p, "Alpine", "Private admin note", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.setMember(ctx, id, member.id, "member", p.id); err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	request := func(login context.Context, method, body string, want int) operatingView {
		t.Helper()
		r := httptest.NewRequest(method, routeOperating, strings.NewReader(body))
		w := httptest.NewRecorder()
		hs.operatingHTTP(nil, false).ServeHTTP(w, r.WithContext(context.WithValue(login, workspaceRequestedKey{}, id)))
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		var view operatingView
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
		}
		return view
	}
	admin := request(ctx, "GET", "", 200)
	if admin.AccountDescription != "Private admin note" || admin.AccountName != "Alpine" {
		t.Fatalf("admin preview: %+v", admin)
	}
	const publish = `{"scope":"organization","revision":0,"values":{"description":"Public summary"}}`
	request(memberCtx, "PATCH", publish, 403)
	request(ctx, "PATCH", publish, 200)
	checkMember := func() {
		t.Helper()
		view := request(memberCtx, "GET", "", 200)
		if view.AccountDescription != "" || view.AccountName != "Alpine" || view.Layers["organization"].Values["description"] != "Public summary" || strings.Contains(mustMarshalString(view), "Private admin note") {
			t.Fatalf("member view: %+v", view)
		}
	}
	checkMember()
	// Scheduled grants can omit the display name. Resolve it from the directory.
	grants, err := d.memberships(memberCtx, member)
	if err != nil || len(grants) != 1 {
		t.Fatalf("membership: %+v %v", grants, err)
	}
	grant := grants[0]
	grant.Name = ""
	owner := context.WithValue(memberCtx, workspaceContextKey{}, grant)
	var req gjagent.Request
	if err := s.ensureOperating(owner, &req); err != nil || req.Operating.Organization == nil || req.Operating.Organization.Summary["name"] != "Alpine" || req.Operating.Organization.Summary["description"] != "Public summary" || strings.Contains(mustMarshalString(req.Operating), "Private admin note") {
		t.Fatalf("invalid profile %+v %v", req.Operating, err)
	}
	if _, err := d.setMember(ctx, id, member.id, "", p.id); err != nil {
		t.Fatal(err)
	}
	request(memberCtx, "GET", "", 404)
	if _, err := d.setMember(ctx, id, member.id, "member", p.id); err != nil {
		t.Fatal(err)
	}
	checkMember()
}

func TestOrganizationSnapshotAndDemoClear(t *testing.T) {
	s, _, ctx := newMetricService(t)
	s.workspaceDirectory = nil
	s.demoSignIn = &DemoSignIn{AccountID: workAccountID(ctx)}
	demo := operatingSettings{Values: map[string]string{"name": "Alpine"}, Sections: map[string][]gjagent.OrganizationEntry{"teams": {{Name: "North", Description: "Research"}}}}
	s.fs = &runtimeAssets{organization: &demo}
	var first, next gjagent.Request
	if err := s.ensureOperating(ctx, &first); err != nil {
		t.Fatal(err)
	}
	if err := s.saveOperating(ctx, "organization", operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ensureOperating(ctx, &next); err != nil || next.Operating.Organization != nil {
		t.Fatal("cleared sample returned", err)
	}
	raw, err := json.Marshal(chatInput{Operating: first.Operating})
	if err != nil {
		t.Fatal(err)
	}
	var chat chatInput
	if err := json.Unmarshal(raw, &chat); err != nil {
		t.Fatal(err)
	}
	job, err := json.Marshal(workerInput{Operating: chat.Operating.Worker()})
	if err != nil || !strings.Contains(string(job), "Research") || strings.Contains(mustMarshalString(chat.Operating.Prompt()), "Research") {
		t.Fatalf("lost snapshot or leaked details: %s %v", job, err)
	}
}
