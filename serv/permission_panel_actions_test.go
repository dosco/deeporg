package serv

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestPermissionPanelPrivateActions(t *testing.T) {
	for _, test := range []struct{ task, input string }{
		{"Invite", `{"kind":"invite","person":"casey@example.test","profile":"Support"}`},
		{"Open", `{"kind":"open","grant":"Ticket status report"}`},
		{"Follow up", `{"kind":"follow_up","person":"Casey","grant":"Ticket status report"}`},
		{"Decide in Inbox", `{"kind":"inbox"}`},
	} {
		t.Run(test.task, func(t *testing.T) {
			a := newTrialAccount(t, gjagent.Config{}, test.task)
			s := a.f.service
			ctx := a.f.scope(t.Context(), a.f.ops)
			tools := permissionPanelTools{permissionsAgent: permissionsAgent{s: s}}
			input := json.RawMessage(test.input)
			if _, _, err := tools.permissionsAgent.PermissionTool(withAgentCaller(ctx), "prepare_access", input); err == nil {
				t.Fatal("ordinary lead gained a private action")
			}
			model, card, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", input)
			if err != nil || card == nil || card.PanelAction == "" || card.Review != "" || card.CanDecide {
				t.Fatalf("expected a separate console action: %+v %v", card, err)
			}
			if strings.Contains(jsonText(model), "Pending") || strings.Contains(jsonText(model), "authority") || strings.Contains(jsonText(model), "request_id") || strings.Contains(jsonText(model), "apr_access_") {
				t.Fatal("private payload in model response")
			}
			before, err := a.grade(ctx, test.task)
			if err != nil || before.Saved || before.Incorrect {
				t.Fatal("tool performed an action", before, err)
			}
			switch test.task {
			case "Invite":
				tools.instruction = "Check Escalations reviewers. Invite casey@example.test as a member with Support and no team."
				for _, team := range []string{"No team", "none", "Escalations", "Support"} {
					raw := jsonText(map[string]string{"kind": "invite", "person": "casey@example.test", "profile": "Support", "team": team})
					_, empty, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", json.RawMessage(raw))
					if err != nil || empty == nil || string(empty.Draft) != string(card.Draft) {
						t.Fatal("explicit no team changed the invitation", err)
					}
				}
				withTeam := json.RawMessage(`{"kind":"invite","person":"casey@example.test","profile":"Support","team":"Support"}`)
				tools.instruction += "\nActually add Support as the team too."
				if _, changed, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", withTeam); err == nil || changed != nil {
					t.Fatal("conflicting team instructions produced a draft")
				}
				tools.instruction = "Invite casey@example.test with the Support profile and Support team"
				_, explicit, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", withTeam)
				if err != nil || explicit == nil || !strings.Contains(string(explicit.Draft), `"team_id":"support"`) {
					t.Fatal("explicit team lost", err)
				}
				tools.instruction = "Invite casey@example.test to Support and the Missing team"
				if _, missing, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", json.RawMessage(`{"kind":"invite","person":"casey@example.test","profile":"Support","team":"Missing"}`)); err == nil || missing != nil {
					t.Fatal("unresolved team silently dropped")
				}
				var draft struct{ Version string }
				if json.Unmarshal(card.Draft, &draft) != nil || draft.Version == "" {
					t.Fatal("missing account revision")
				}
				policy := a.policy
				policy.Labels[0].Sources["ops"] = false
				if _, err := s.workspaceDirectory.savePolicy(ctx, a.f.ops.ID, 0, policy); err != nil {
					t.Fatal(err)
				}
				w := shareRequest(a.h.workspaceInvitesHTTP(nil), a.login, routeWorkspaceInvites, string(card.Draft))
				if w.Code != 409 {
					t.Fatalf("stale invitation: %d", w.Code)
				}
			case "Open":
				for _, raw := range []string{`{"kind":"invite","person":"bad@example.test","profile":"Support"}`, `{"kind":"open","person":"casey"}`, `{"kind":"inbox","action":"approve"}`, `{"kind":"follow_up","person":"Casey","grant":"Ticket status","purpose":"test"}`} {
					if _, _, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", json.RawMessage(raw)); err == nil {
						t.Fatalf("accepted %s", raw)
					}
				}
				adminCtx := s.workspaceContext(t.Context(), a.admin.principal, a.admin.member)
				applyPermission(t, s, adminCtx, managedPermissionActor(a.admin), permissionCommand{Action: "issue", Report: a.report.ID, Recipient: a.f.ops.owner(), Limit: 1, Expires: time.Now().Add(time.Hour).Unix()})
				if _, _, err := tools.PermissionTool(withAgentCaller(ctx), "prepare_access", input); err == nil {
					t.Fatal("ambiguous grant")
				}
			case "Follow up":
				if !strings.Contains(string(card.Draft), "No uses of this grant in the past 30 days.") {
					t.Fatal("missing evidence for follow-up")
				}
				w := shareRequest(a.h.permissionHTTP(nil), a.login, routeManagePermissions, string(card.Draft))
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
				facts, err := a.grade(ctx, test.task)
				if err != nil || !facts.Saved {
					t.Fatal(facts, err)
				}
			}
		})
	}
}

func TestPermissionPanelTaskName(t *testing.T) {
	a := newTrialAccount(t, gjagent.Config{}, "Revoke")
	ctx := a.f.scope(t.Context(), a.f.ops)
	tools := permissionPanelTools{permissionsAgent: permissionsAgent{s: a.f.service}}
	for _, name := range []string{"Follow ticket", "Follow ticket task"} {
		_, review, err := tools.PermissionTool(withAgentCaller(ctx), "simulate_permissions", json.RawMessage(jsonText(permissionIntent{Kind: "revoke", Grant: name, Purpose: "Stop future checks"})))
		if err != nil || review == nil || review.Review == "" || !strings.Contains(string(review.Draft), a.grant.ID) {
			t.Fatalf("missing revoke preview for %s: %v", name, err)
		}
	}
}

func TestPermissionSchemaRecordNoun(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	p := permissionsAgent{s: f.service}
	ctx := f.scope(t.Context(), f.ops)
	lookup := func(name string) (any, error) {
		v, _, err := p.PermissionTool(ctx, "inspect_permissions", json.RawMessage(jsonText(permissionIntent{Kind: "schema", Source: "ops", Table: name})))
		return v, err
	}
	for _, name := range []string{"ticket", "tickets"} {
		v, err := lookup(name)
		if err != nil || v.(map[string]any)["table"] != "tickets" || strings.Contains(jsonText(v), "private_note") {
			t.Fatalf("%s: %+v %v", name, v, err)
		}
	}
	for _, name := range []string{"secret", "secrets", "tick", "tiket", "unknown"} {
		if v, err := lookup(name); err == nil || v != nil {
			t.Fatalf("%s: unexpected suggestion %+v", name, v)
		}
	}
}

func TestPermissionRecordNounRequiresRealAccess(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	p := permissionsAgent{s: f.service}
	check := func(m workspaceMembership, id string) (*gjagent.PermissionReview, error) {
		_, r, err := p.PermissionTool(f.scope(t.Context(), m), "plan_permissions", json.RawMessage(jsonText(permissionIntent{Kind: "record", Source: "ops", Table: "ticket", Record: id, Fields: []string{"status"}})))
		return r, err
	}
	r, err := check(f.ops, "42")
	if err != nil || r == nil || !strings.Contains(jsonText(r.Effects), "ops / tickets / 42") || strings.Contains(jsonText(r.Effects), "open") || r.Draft != nil {
		t.Fatal(r, err)
	}
	panel := permissionPanelTools{permissionsAgent: p}
	value, _, err := panel.PermissionTool(f.scope(t.Context(), f.ops), "inspect_permissions", json.RawMessage(`{"kind":"row","source":"ops","table":"ticket","record":"42","action":"update"}`))
	if err != nil || value.(rowAccessAnswer).Status != "allowed" || len(panel.checks) != 1 || panel.checks[0].Table != "tickets" {
		t.Fatalf("unverified row or table: %+v %+v %v", value, panel.checks, err)
	}
	if r, err := check(f.ops, "43"); err == nil || r != nil {
		t.Fatal("row filter ignored")
	}
	if r, err := check(f.finance, "42"); err == nil || r != nil {
		t.Fatal("account scope ignored")
	}
}
