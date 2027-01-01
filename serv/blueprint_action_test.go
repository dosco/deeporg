package serv

import (
	"errors"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func actionFixture(t *testing.T, shortcut bool) *protocolFixture {
	t.Helper()
	return newProtocolFixture(t, false, false, func(c *Config) {
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations = true
		c.MCP.AllowRawQueries = true
		c.MCP.IncludeToolsWithAgent = true
		action := func(name string, require, set map[string]any) {
			c.GoalPlanning.Actions = append(c.GoalPlanning.Actions, GoalActionConfig{Name: name, GoalTableConfig: GoalTableConfig{Table: "tickets", Source: "app"}, Require: require, Set: set})
		}
		action("prioritizeTicket", map[string]any{"priority": "normal", "status": "open"}, map[string]any{"priority": "high"})
		action("escalateTicket", map[string]any{"priority": "high", "status": "open"}, map[string]any{"status": "escalated"})
		if shortcut {
			action("takeShortcut", map[string]any{"status": "open"}, map[string]any{"priority": "high", "status": "escalated"})
		}
	})
}

func (f *protocolFixture) grant(t *testing.T, transition blueprintTransition, record string) blueprintGrant {
	t.Helper()
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, permissionCommand{Action: "delegate", Name: transition.field + " change", Scope: &recordScope{Source: "app", Table: transition.table, Record: record, Fields: []string{transition.field}, From: transition.from, To: transition.to}, Expires: time.Now().Add(time.Hour).Unix(), Limit: 1})
	return blueprintGrant{p.ID, p.Authority}
}
func (f *protocolFixture) ticket(t *testing.T) protocolInput {
	t.Helper()
	row, err := newTaskControlPlane(f.s).saveTask(f.ship, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"goal": "Escalate ticket 41"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	in := protocolInput{protocolRequest: protocolRequest{protocolActor: f.request.protocolActor, Subject: "41"}, Task: stringMapValue(row, "id")}
	for _, tr := range ticketEscalation {
		in.Grants = append(in.Grants, f.grant(t, tr, "41"))
	}
	return in
}
func (f *protocolFixture) hold(t *testing.T) protocolInput {
	t.Helper()
	f.ask(t)
	f.response.Reference, f.response.Confirmed = "8111", true
	f.answer(t, "cleared")
	return protocolInput{protocolRequest: protocolRequest{Subject: "7001"}, ID: f.response.ID, Version: f.response.Version, Grants: []blueprintGrant{f.grant(t, dispatchHold, "7001")}}
}
func (f *protocolFixture) propose(t *testing.T, action string, in protocolInput) map[string]any {
	t.Helper()
	out := f.call(t, f.ship, action, "", in)
	if out.Decision != "held" || out.ID == "" {
		t.Fatal(out)
	}
	if next := f.call(t, f.ship, action, "", in); next.ID != out.ID {
		t.Fatal(next)
	}
	row, err := f.s.approvalRow(f.ship, out.ID)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	return row
}
func (f *protocolFixture) decide(row map[string]any) (map[string]any, error) {
	return f.s.decideApproval(f.ship, stringMapValue(row, "id"), "approve", stringMapValue(row, "hash"))
}
func (f *protocolFixture) change(t *testing.T, table string, id int, values gql.Values) {
	t.Helper()
	res, err := gql.From(table).ByID(id).Update(values).Returning("id").Run(f.ship, f.s.gj())
	if err != nil || len(res.Errors) != 0 {
		t.Fatal(res, err)
	}
}
func TestBlueprintDispatchApproval(t *testing.T) { exerciseDispatch(t) }

func exerciseDispatch(t *testing.T) {
	t.Helper()
	for _, mode := range []string{"apply", "changed invoice", "region changed", "queue recovered", "withdrawn", "still high"} {
		t.Run(mode, func(t *testing.T) {
			f := actionFixture(t, false)
			in := f.hold(t)
			if mode == "apply" {
				f.db.SetMaxOpenConns(1)
			}
			row := f.propose(t, "propose_hold", in)
			if visible := mustMarshalString(approvalAPIRow(row, time.Now())); privateInvoiceRef.MatchString(visible) {
				t.Fatal("invoice reference leaked", visible)
			}
			want := "queued"
			switch mode {
			case "changed invoice":
				f.change(t, "invoices", 8111, gql.Values{"status": "unpaid"})
			case "region changed":
				f.change(t, "dispatches", 7001, gql.Values{"region": "east"})
			case "queue recovered":
				f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
			case "withdrawn":
				f.call(t, f.finance, "withdraw", "", f.response)
			case "still high":
				res, err := gql.From("dispatches").Insert(gql.Values{"id": 7003, "region": "west", "status": "queued"}).Returning("id").Run(f.ship, f.s.gj())
				if err != nil || len(res.Errors) > 0 {
					t.Fatal(err, res)
				}
				want = "held"
			default:
				want = "held"
			}
			settled, err := f.decide(row)
			if want == "held" && (err != nil || settled["status"] != approvalStatusExecuted) {
				t.Fatal(err, settled)
			}
			actual, e := f.s.permissionData(f.ship, permission{Scope: dispatchScope("app", "7001")})
			if e != nil || actual["status"] != want {
				t.Fatal(err, e, actual)
			}
			if mode == "still high" {
				task, _ := f.s.internalTaskStoreRow(f.ship, goalTaskFromApproval(row).ID)
				entries, _ := f.s.internalStoreAllRows(f.ship, f.s.storeQuery("task_entries", "body"))
				if task["status"] != "open" || !strings.Contains(mustMarshalString(entries), "still queued") {
					t.Fatal(entries)
				}
			}
		})
	}
}
func TestBlueprintTicketOptions(t *testing.T) {
	f := actionFixture(t, false)
	in := f.ticket(t)
	options, err := f.s.blueprintActionOptions(f.ship, "ticket")
	if err != nil || len(options["grants"].([]map[string]any)) != 2 || len(options["tasks"].([]blueprintChoice)) != 1 {
		t.Fatal(err, options)
	}
	other, err := f.s.blueprintActionOptions(f.finance, "ticket")
	if err == nil && (len(other["grants"].([]map[string]any)) != 0 || len(other["tasks"].([]blueprintChoice)) != 0) {
		t.Fatal("shared another owner's work", other)
	}
	f.change(t, "tickets", 41, gql.Values{"priority": "high", "status": "escalated"})
	result := f.call(t, f.ship, "propose_escalation", "", in)
	if result.ID != "" || result.Decision != "satisfied" {
		t.Fatal(result)
	}
	options, err = f.s.blueprintActionOptions(f.ship, "ticket")
	if err != nil || len(options["grants"].([]map[string]any)) != 2 {
		t.Fatal("used a permission without an approval", err, options)
	}
}

func TestBlueprintEscalate(t *testing.T) { exerciseEscalation(t) }

func exerciseEscalation(t *testing.T) {
	t.Helper()
	for _, mode := range []string{"apply", "forbidden", "revoke", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			f := actionFixture(t, mode == "forbidden")
			in := f.ticket(t)
			if mode == "forbidden" {
				if _, err := f.s.coordinateBlueprint(f.ship, "", "propose_escalation", "", in); !errors.Is(err, errBlueprintRoute) {
					t.Fatal(err)
				}
				return
			}
			if mode == "rollback" {
				// Fail the approval insert after permission claims. The transaction must roll back both uses.
				if _, err := f.db.Exec("CREATE TRIGGER stop_approval BEFORE INSERT ON _graphjin_approvals BEGIN SELECT RAISE(ABORT,'interrupted'); END"); err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.coordinateBlueprint(f.ship, "", "propose_escalation", "", in); err == nil {
					t.Fatal("expected interrupted insert")
				}
				if _, err := f.db.Exec("DROP TRIGGER stop_approval"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "apply" {
				f.db.SetMaxOpenConns(1)
			}
			row := f.propose(t, "propose_escalation", in)
			if mode == "revoke" {
				a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
				applyPermission(t, f.s, f.ship, a, permissionCommand{Action: "revoke", ID: in.Grants[1].ID, Revision: 2})
			}
			settled, err := f.decide(row)
			if mode == "revoke" {
				if err == nil {
					t.Fatal(settled)
				}
				return
			}
			if err != nil || settled["status"] != approvalStatusExecuted {
				t.Fatal(err, settled)
			}
			data, e := f.s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "tickets", Record: "41", Fields: []string{"priority", "status"}}})
			if e != nil || data["priority"] != "high" || data["status"] != "escalated" {
				t.Fatal(data, e)
			}
			if _, err := f.decide(row); err == nil {
				t.Fatal("replayed decision")
			}
		})
	}
}

func TestBlueprintGoalRecovery(t *testing.T) {
	for _, mode := range []string{"resume", "revoked between steps", "expired between steps", "crash", "crash then revoke", "competing", "exhausted", "changed repair", "repair"} {
		t.Run(mode, func(t *testing.T) {
			f := actionFixture(t, false)
			in := f.ticket(t)
			a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
			if mode == "exhausted" {
				k := in.Grants[1]
				if _, err := f.s.usePermission(f.ship, a, permissionUse{k.ID, k.Authority, taskRandomHex(), "open"}); err != nil {
					t.Fatal(err)
				}
				if _, err := f.s.coordinateBlueprint(f.ship, "", "propose_escalation", "", in); err == nil {
					t.Fatal("spent grant")
				}
				return
			}
			row := f.propose(t, "propose_escalation", in)
			id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := f.db.ExecContext(t.Context(), query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`CREATE TABLE effects(prio TEXT,status TEXT);CREATE TRIGGER observe AFTER UPDATE ON tickets BEGIN INSERT INTO effects VALUES(NEW.priority,NEW.status); END`)
			switch mode {
			case "competing":
				if _, err := f.s.decideApproval(f.finance, id, "approve", hash); !errors.Is(err, errApprovalNotFound) {
					t.Fatal("another owner could see the approval", err)
				}
				type decision struct {
					result map[string]any
					err    error
				}
				ch := make(chan decision, 2)
				start := make(chan struct{})
				for range 2 {
					go func() {
						<-start
						result, err := f.decide(row)
						ch <- decision{result, err}
					}()
				}
				close(start)
				win, lose := <-ch, <-ch
				if win.err != nil {
					win, lose = lose, win
				}
				if win.err != nil || lose.err == nil || win.result["status"] != approvalStatusExecuted {
					t.Fatalf("expected one executed claim, got status %v, error %v, competing error %v", win.result["status"], win.err, lose.err)
				}
			case "crash", "crash then revoke":
				exec(`CREATE TRIGGER stop_settlement BEFORE UPDATE ON _graphjin_approvals WHEN NEW.status='executed' BEGIN SELECT RAISE(ABORT,'lost settlement'); END`)
				if _, err := f.decide(row); err == nil {
					t.Fatal("settled")
				}
				exec("DROP TRIGGER stop_settlement")
				if mode == "crash then revoke" {
					applyPermission(t, f.s, f.ship, a, permissionCommand{Action: "revoke", ID: in.Grants[1].ID, Revision: 2})
				}
				exec("UPDATE _graphjin_approvals SET decided_at=? WHERE id=?", time.Now().UTC().Add(-2*goalAttemptLease).Format(time.RFC3339Nano), id)
				result, err := f.s.decideApproval(f.ship, id, "resume", hash)
				if err != nil || result["status"] != approvalStatusExecuted {
					t.Fatal(result, err)
				}
			case "revoked between steps", "expired between steps":
				// Simulate the permission service changing the last grant at commit.
				edit := "'$.revoked',json('true')"
				if mode == "expired between steps" {
					edit = "'$.expires_at',1"
				}
				exec(`CREATE TRIGGER end_grant AFTER UPDATE ON tickets WHEN NEW.priority='high' BEGIN UPDATE _graphjin_workspace_permissions SET data=json_set(data,` + edit + `) WHERE permission_id='` + in.Grants[1].ID + `'; END`)
				result, err := f.decide(row)
				if err != nil || result["status"] != approvalStatusFailed {
					t.Fatal(result, err)
				}
				var status string
				if err := f.db.QueryRow("SELECT status FROM tickets WHERE id=41").Scan(&status); err != nil || status != "open" {
					t.Fatal(status, err)
				}
			case "repair", "changed repair":
				// No receipt was committed. Another person subsequently prioritizes
				// the ticket. Only the remaining escalation can be credited to this run.
				exec("CREATE TRIGGER pause_before BEFORE UPDATE ON tickets BEGIN SELECT RAISE(ABORT,'paused'); END")
				result, err := f.decide(row)
				if err != nil || result["status"] != approvalStatusFailed {
					t.Fatal(result, err)
				}
				exec("DROP TRIGGER pause_before")
				exec("UPDATE tickets SET priority='high' WHERE id=41")
				review, err := f.s.decideApproval(f.ship, id, "repair", hash)
				replacement := mapFromAny(mapFromAny(review["repair"])["replacement"])
				if err != nil || replacement == nil || replacement["id"] == id || replacement["status"] != approvalStatusPending {
					t.Fatal(review, err)
				}
				if mode == "changed repair" {
					exec("UPDATE tickets SET priority='normal' WHERE id=41")
				}
				result, err = f.decide(replacement)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "changed repair" {
					if result["status"] != approvalStatusFailed {
						t.Fatal(result)
					}
				} else if result["status"] != approvalStatusExecuted || len(mapFromAny(result["result"])["completed"].([]any)) != 1 {
					t.Fatal(result)
				}
			default:
				exec(`CREATE TRIGGER block_ticket BEFORE UPDATE ON tickets WHEN NEW.status='escalated' BEGIN SELECT RAISE(ABORT,'paused'); END`)
				result, err := f.decide(row)
				if err != nil || result["status"] != approvalStatusFailed {
					t.Fatal(result, err)
				}
				exec("DROP TRIGGER block_ticket")
				cmd := reviewCommand{ID: "approval_" + id, Action: "repair", Version: hash}
				review, err := f.s.nativeReviewDecision(f.ship, "", cmd)
				if err != nil || mapFromAny(mapFromAny(review["detail"])["repair"])["canResume"] != true {
					t.Fatal(review, err)
				}
				cmd.Action = "resume"
				result, err = f.s.nativeReviewDecision(f.ship, "", cmd)
				if err != nil || mapFromAny(result["detail"])["status"] != approvalStatusExecuted {
					t.Fatal(result, err)
				}
			}
			var n int
			want := 2
			if strings.Contains(mode, "between") {
				want = 1
			}
			if err := f.db.QueryRow("SELECT count(*) FROM effects").Scan(&n); err != nil || n != want {
				t.Fatal(n, err)
			}
		})
	}
}
