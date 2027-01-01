package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func shareWorkflowFixture(t *testing.T, f *protocolFixture, definition workflowBlueprint) *blueprintTeamAction {
	t.Helper()
	s, d := f.s, f.s.workspaceDirectory
	st, err := initSQLAuthStore(t.Context(), d.db, d.dbType, d.schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	ship := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
	finance := f.finance.Value(workspaceContextKey{}).(workspaceMembership)
	p, err := d.currentPolicy(t.Context(), ship.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Teams[0].Members[ship.owner()] = workspaceTeamRights{}
	p.Teams[0].Members[finance.owner()] = workspaceTeamRights{Publish: true, Review: true}
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "shipping", Name: "Shipping", Role: "limited", Sources: map[string]bool{"app": true}})
	p.Assignments[ship.owner()] = "shipping"
	if _, err := d.savePolicy(t.Context(), ship.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	f.ship = s.ownerContext(t.Context(), ship.owner(), accountRoleUser, ship.account())
	f.finance = s.ownerContext(t.Context(), finance.owner(), accountRoleUser, finance.account())
	actor := blueprintBot(t, s, f.ship)
	f.request.protocolActor = protocolActor{actor.Profile, actor.Skill}
	cmd := blueprintCommand{Action: "review_team_share", Name: definition.Name, Workflow: &definition,
		TeamShare: &blueprintTeamAction{blueprintAudience: blueprintAudience{Team: "team:checks"}}}
	review, err := s.blueprintTeamCommand(f.finance, "", cmd)
	if err != nil || review.Workflow == nil || review.Review == "" {
		t.Fatal(review, err)
	}
	cmd.Action, cmd.Review = "share_team", review.Review
	if result, err := s.blueprintTeamCommand(f.finance, "", cmd); err != nil || !result.Saved {
		t.Fatal(result, err)
	}
	catalog, err := s.blueprintTeamView(f.ship, "")
	if err != nil || len(catalog.Releases) != 1 || catalog.Releases[0].Workflow == nil {
		t.Fatal(catalog, err)
	}
	release := catalog.Releases[0]
	for _, private := range []string{f.request.Profile, f.response.Profile, f.request.Subject, "8111"} {
		if strings.Contains(mustMarshalString(catalog), mustMarshalString(private)) {
			t.Fatalf("shared workflow exposed %q", private)
		}
	}
	return &blueprintTeamAction{ID: release.ID, Version: release.Version}
}

func askWorkflowFixture(t *testing.T, f *protocolFixture, selection *blueprintTeamAction) {
	t.Helper()
	h := &HttpService{}
	h.Store(f.s)
	call := func(cmd blueprintCommand) protocolResult {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints?view=protocols", strings.NewReader(mustMarshalString(cmd))).WithContext(f.ship)
		h.apiV1AgentProfiles("").ServeHTTP(w, r)
		var result protocolResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: %d %s", cmd.Action, w.Code, w.Body.String())
		}
		return result
	}
	cmd := blueprintCommand{Action: "prepare", TeamShare: selection, Protocol: &f.request}
	trial := call(cmd)
	cmd.Action, cmd.Review = "ask", trial.Review
	result := call(cmd)
	if result.Decision != "sent" || call(cmd).ID != result.ID {
		t.Fatal(result)
	}
	q, err := f.s.loadReview(f.ship, result.ID)
	if err != nil || q == nil || q.Blueprint.Workflow == nil || q.Blueprint.Workflow.Origin.ID != selection.ID {
		t.Fatal(q, err)
	}
	f.response.ID, f.response.Version = q.ID, q.Version
}

func TestBlueprintWorkflowReport(t *testing.T) {
	f := actionFixture(t, false)
	definition := workflowBlueprint{Name: "payment-verdict", Check: "payment", Outcome: "report"}
	share := shareWorkflowFixture(t, f, definition)
	askWorkflowFixture(t, f, share)
	f.response.Reference, f.response.Confirmed = "8111", true
	f.answer(t, "cleared")
	if _, err := f.s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "invoices", Record: "8111", Fields: []string{"status"}}}); err == nil {
		t.Fatal("the report granted the recipient access to Finance’s invoice")
	}
	q, err := f.s.loadReview(f.ship, f.response.ID)
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	view := mustMarshalString(f.s.blueprintReviewView(f.ship, *q, time.Now()))
	if strings.Contains(view, "propose_hold") || privateInvoiceRef.MatchString(view) || strings.Contains(view, "propose_escalation") {
		t.Fatal(view)
	}
	in := protocolInput{protocolRequest: protocolRequest{Subject: "7001"}, ID: q.ID, Version: q.Version}
	if _, err := f.s.coordinateBlueprint(f.ship, "", "propose_hold", "", in); err == nil {
		t.Fatal("report-only workflow enabled a hold")
	}
}

func TestBlueprintWorkflowStandaloneGoal(t *testing.T) {
	f := actionFixture(t, false)
	share := shareWorkflowFixture(t, f, workflowBlueprint{Name: "priority-queue", Outcome: "escalate"})
	in := f.ticket(t)
	cmd := blueprintCommand{Action: "propose_escalation", TeamShare: share, Protocol: &in}
	result, err := f.s.coordinateWorkflow(f.ship, "", cmd)
	if err != nil || result.Decision != "held" {
		t.Fatal(result, err)
	}
	row, err := f.s.approvalRow(f.ship, result.ID)
	if err != nil || row == nil {
		t.Fatal(row, err)
	}
	if _, err := f.s.blueprintTeamCommand(f.finance, "", blueprintCommand{Action: "withdraw_team", TeamShare: share}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.coordinateWorkflow(f.ship, "", cmd); !errors.Is(err, errBlueprintTeam) {
		t.Fatal("started work from a withdrawn release", err)
	}
	out, err := f.decide(row)
	if err != nil || out["status"] != approvalStatusExecuted {
		t.Fatal(out, err)
	}
}

func TestBlueprintWorkflowHold(t *testing.T) {
	f := actionFixture(t, false)
	share := shareWorkflowFixture(t, f, workflowBlueprint{Name: "verified-hold", Check: "payment", Outcome: "hold"})
	askWorkflowFixture(t, f, share)
	f.response.Reference, f.response.Confirmed = "8111", true
	f.answer(t, "cleared")
	in := protocolInput{protocolRequest: protocolRequest{Subject: "7001"}, ID: f.response.ID,
		Version: f.response.Version, Grants: []blueprintGrant{f.grant(t, dispatchHold, "7001")}}
	row := f.propose(t, "propose_hold", in)
	if privateInvoiceRef.MatchString(mustMarshalString(approvalAPIRow(row, time.Now()))) {
		t.Fatal("the approval disclosed Finance's invoice")
	}
	result, err := f.decide(row)
	if err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	entries, err := f.s.internalStoreAllRows(f.ship, f.s.storeQuery("task_entries", "body"))
	if err != nil || !strings.Contains(mustMarshalString(entries), "queue is now at or below one dispatch") {
		t.Fatal(entries, err)
	}
}

func TestBlueprintWorkflowLinkedGoal(t *testing.T) {
	for _, mode := range []string{"approved", "missing link", "wrong link", "new evidence", "forbidden route", "recover linked goal"} {
		t.Run(mode, func(t *testing.T) {
			f := actionFixture(t, mode == "forbidden route")
			share := shareWorkflowFixture(t, f, workflowBlueprint{Name: "packed-ticket", Check: "packing", Outcome: "escalate"})
			f.request.Check = "packing"
			askWorkflowFixture(t, f, share)
			f.answer(t, "cleared")
			in := protocolInput{protocolRequest: protocolRequest{Subject: "41", protocolActor: f.request.protocolActor},
				ID: f.response.ID, Version: f.response.Version}
			for _, transition := range ticketEscalation {
				in.Grants = append(in.Grants, f.grant(t, transition, "41"))
			}
			exec := func(sql string) {
				t.Helper()
				if _, err := f.db.ExecContext(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "wrong link" {
				exec("UPDATE tickets SET dispatch_id=7002 WHERE id=41")
			}
			if mode == "missing link" {
				exec("UPDATE tickets SET dispatch_id=NULL WHERE id=41")
			}
			if mode == "missing link" || mode == "wrong link" || mode == "forbidden route" {
				_, err := f.s.coordinateBlueprint(f.ship, "", "propose_escalation", "", in)
				want := errBlueprintRoute
				if mode == "wrong link" || mode == "missing link" {
					want = errBlueprintTicketLink
				}
				if !errors.Is(err, want) {
					t.Fatal(err)
				}
				return
			}
			row := f.propose(t, "propose_escalation", in)
			q, err := f.s.loadReview(f.ship, f.response.ID)
			if err != nil || q == nil || goalTaskFromApproval(row).ID != q.TaskID {
				t.Fatal("goal did not use the shipping task", row, err)
			}
			switch mode {
			case "new evidence":
				exec("UPDATE dispatches SET packing='pending' WHERE id=7001")
			case "recover linked goal":
				exec(`CREATE TRIGGER change_ticket_link AFTER UPDATE OF priority ON tickets WHEN NEW.priority='high'
					BEGIN UPDATE tickets SET dispatch_id=7002 WHERE id=NEW.id; END`)
			}
			f.db.SetMaxOpenConns(1)
			result, err := f.decide(row)
			var priority, status string
			if e := f.db.QueryRowContext(context.Background(), "SELECT priority,status FROM tickets WHERE id=41").Scan(&priority, &status); e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "new evidence":
				if priority != "normal" || status != "open" || result["status"] == approvalStatusExecuted {
					t.Fatal(priority, status, result, err)
				}
			case "recover linked goal":
				if err != nil || priority != "high" || status != "open" || result["status"] != approvalStatusFailed {
					t.Fatal(priority, status, result, err)
				}
				exec("DROP TRIGGER change_ticket_link")
				exec("UPDATE tickets SET dispatch_id=7001 WHERE id=41")
				result, err = f.s.decideApproval(f.ship, stringMapValue(row, "id"), "resume", stringMapValue(row, "hash"))
				if err != nil || result["status"] != approvalStatusExecuted {
					t.Fatal(result, err)
				}
			default:
				if err != nil || priority != "high" || status != "escalated" || result["status"] != approvalStatusExecuted {
					t.Fatal(priority, status, result, err)
				}
			}
			runs, err := f.s.runningBlueprints(f.ship, "")
			verified := 1
			if mode == "new evidence" {
				verified = 0
			}
			if err != nil || len(runs) != 1 || runs[0].Task != q.TaskID || runs[0].SharedVersion != share.Version ||
				runs[0].Approvals != 1 || runs[0].Verified != verified {
				t.Fatal(runs, err)
			}
			history, err := f.s.blueprintTeamHistory(f.finance, "", share.ID, share.Version, "")
			if err != nil || len(history.Adopters) != 1 || history.Adopters[0].Member != q.Owner {
				t.Fatal(history, err)
			}
		})
	}
}
