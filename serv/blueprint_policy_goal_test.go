package serv

import (
	"errors"
	"slices"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func ticketPolicy() permissionCommand {
	c := queuePolicy(false, 2, 4)
	c.Name = "West support escalation"
	c.Scope = &recordScope{Source: "app", Table: "tickets", Fields: []string{"priority"}, From: "normal", To: "high"}
	c.ActionPolicy.Equals = "west"
	c.ActionPolicy.And = []policyCondition{{Field: "queue", Equals: "support"}}
	c.ActionPolicy.Then = []policyChange{{Field: "status", From: "open", To: "escalated"}}
	return c
}

func TestBlueprintPolicyGoal(t *testing.T) {
	for _, mode := range []string{"apply", "stale filter", "wrong order", "shortcut", "interrupted", "revoked between steps", "scope changed between steps", "count recovered between steps"} {
		t.Run(mode, func(t *testing.T) {
			f, w, m := countActionWithFixture(t, actionFixture(t, mode == "shortcut"))
			s := f.s
			a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
			c := ticketPolicy()
			if mode == "wrong order" {
				c.Scope.Fields[0], c.Scope.From, c.Scope.To = "status", "open", "escalated"
				c.ActionPolicy.Then[0] = policyChange{"priority", "normal", "high"}
			}
			p := applyPermission(t, s, f.ship, a, c)
			f.db.SetMaxOpenConns(1)
			v := f.startPolicy(t, w, m, p)
			if mode == "wrong order" || mode == "shortcut" {
				if v.Policy.Used != 0 || v.Outcomes[0].Requests != 0 {
					t.Fatal("unapproved route", v.Policy)
				}
				return
			}
			if v.Policy.Used != 1 || v.Policy.Pending != 1 || v.Outcomes[0].Requests != 1 {
				t.Fatalf("expected one reserved plan: %+v", v.Policy)
			}
			row := f.policyRow(t, w, p, "41")
			if !isGoalApproval(row) || !storedApprovalWatchLease(row).policyGoal() {
				t.Fatal("not a goal")
			}
			if mode == "stale filter" {
				f.change(t, "tickets", 41, gql.Values{"queue": "other"})
			}
			if mode == "scope changed between steps" {
				revenueSQL(t, f.db, "CREATE TRIGGER move AFTER UPDATE OF priority ON tickets BEGIN UPDATE tickets SET queue='other' WHERE id=NEW.id; END")
			}
			if mode == "count recovered between steps" {
				revenueSQL(t, f.db, "CREATE TRIGGER recover AFTER UPDATE OF priority ON tickets BEGIN UPDATE dispatches SET status='held' WHERE id=7001; END")
			}
			if mode == "revoked between steps" {
				revenueSQL(t, f.db, "CREATE TRIGGER revoke AFTER UPDATE OF priority ON tickets BEGIN UPDATE _graphjin_workspace_permissions SET data=json_set(data,'$.revoked',json('true')) WHERE permission_id='"+p.ID+"'; END")
			}
			if mode == "interrupted" {
				revenueSQL(t, f.db, "CREATE TRIGGER pause BEFORE UPDATE OF status ON tickets BEGIN SELECT RAISE(ABORT,'interrupted'); END")
			}
			result, err := f.decide(row)
			snapshot := func(priority, status string) {
				t.Helper()
				data, err := s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "tickets", Record: "41", Fields: []string{"priority", "status"}}})
				if err != nil || data["priority"] != priority || data["status"] != status {
					t.Fatal(data, err)
				}
			}
			switch mode {
			case "stale filter":
				if err == nil && result["status"] == approvalStatusExecuted {
					t.Fatal(result)
				}
				snapshot("normal", "open")
				return
			case "revoked between steps", "scope changed between steps", "count recovered between steps", "interrupted":
				if err != nil || result["status"] != approvalStatusFailed {
					t.Fatal("unexpected partial result", err, result)
				}
				snapshot("high", "open")
				id, hash := stringMapValue(row, "id"), stringMapValue(row, "hash")
				if mode != "interrupted" {
					// Recovery may inspect existing receipts, but may never run another step.
					if resumed, e := s.decideApproval(f.ship, id, "resume", hash); e == nil && resumed["status"] != approvalStatusFailed {
						t.Fatal("continued outside delegation")
					}
					snapshot("high", "open")
					return
				}
				current, _, errLoad := s.loadStanding(f.ship, w)
				var status standingView
				s.describeCountAction(f.ship, current, &status)
				if errLoad != nil || status.Policy == nil || status.Policy.Interrupted != 1 || status.Policy.Verified != 0 {
					t.Fatal("interrupted plan outcome", status.Policy, errLoad)
				}
				failed := f.policyRow(t, w, p, "41")
				public := approvalPublicResult(failed).(map[string]any)
				if public["canResume"] != true || public["canRepair"] != nil || public["run"] != nil {
					t.Fatal("expected only original route recovery", public)
				}
				if _, e := s.decideApproval(f.ship, id, "repair", hash); !errors.Is(e, errApprovalDecided) {
					t.Fatal("unexpected permission to replace a policy route", e)
				}
				revenueSQL(t, f.db, "DROP TRIGGER pause")
				cmd := reviewCommand{ID: "approval_" + id, Action: "resume", Version: hash}
				inbox, e := s.nativeReviews(f.ship, "", cmd.ID)
				if e != nil || len(inbox) != 1 || !slices.Equal(inbox[0]["actions"].([]string), []string{"resume"}) {
					t.Fatal("expected only resume in Inbox", e, inbox)
				}
				review, e := s.nativeReviewDecision(f.ship, "", cmd)
				result, err = mapFromAny(review["detail"]), e
			}
			if err != nil || result["status"] != approvalStatusExecuted {
				t.Fatal("goal execution", err, result)
			}
			snapshot("high", "escalated")
			next := f.policyCommand(t, w, blueprintCommand{Action: "check", Expected: v.Revision})
			if next.Policy.Used != 1 || next.Policy.Verified != 1 || next.Policy.Interrupted != 0 || next.Case != v.Case {
				t.Fatal("goal did not settle", next)
			}
		})
	}
}

func TestBlueprintPolicyGoalValidation(t *testing.T) {
	f, _, _ := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	for _, change := range []func(*recordActionPolicy){
		func(p *recordActionPolicy) { p.Automatic = true }, func(p *recordActionPolicy) { p.And[0].Field = "region" },
		func(p *recordActionPolicy) { p.And[0].Field = "priority" }, func(p *recordActionPolicy) { p.Then[0].Field = "id" },
		func(p *recordActionPolicy) { p.Then[0].Field = "priority" }, func(p *recordActionPolicy) { p.Then[0].To = "open" },
		func(p *recordActionPolicy) { p.Then = append(p.Then, policyChange{"status", "escalated", "open"}) },
	} {
		c := ticketPolicy()
		change(c.ActionPolicy)
		if _, err := f.s.changePermission(f.ship, a, c, true); !errors.Is(err, errPolicyFields) && !errors.Is(err, errPolicyPlan) {
			t.Fatal(c.ActionPolicy, err)
		}
	}
}

func TestBlueprintPolicyGoalDelivery(t *testing.T) {
	f, w, m := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, ticketPolicy())
	f.change(t, "tickets", 41, gql.Values{"queue": "billing"})
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Used != 0 || v.Case == "" {
		t.Fatal("wrong filter", v.Policy)
	}
	tick := f.scheduledCountTick(t, w, m)
	f.change(t, "tickets", 41, gql.Values{"queue": "support"})
	first := tick()
	if len(first.Requests) != 1 {
		t.Fatal("scheduled goal not reserved", first)
	}
	row := f.policyRow(t, w, p, "41")
	summary := approvalAPIRow(row, time.Now())["summary"].(map[string]any)
	if _, ok := summary["watch_lease"].(map[string]any)["count"]; ok {
		t.Fatal("private policy binding exposed in Inbox")
	}
	if _, err := f.s.decideApproval(f.finance, stringMapValue(row, "id"), "approve", stringMapValue(row, "hash")); !errors.Is(err, errApprovalNotFound) {
		t.Fatal("wrong owner", err)
	}
	if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	if next := tick(); next.Outcomes[0].Requests != 1 || next.Case != v.Case {
		t.Fatal(next)
	}
}

func TestBlueprintPolicyAutomaticConditions(t *testing.T) {
	f, w, m := countActionFixture(t)
	f.s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "dispatches", Level: gjagent.AutonomyNotify, MaxRows: 1}}
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	c := queuePolicy(true, 2, 4)
	c.ActionPolicy.And = []policyCondition{{"packing", "packed"}}
	f.addQueue(t, 7003)
	p := applyPermission(t, f.s, f.ship, a, c)
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Verified != 1 || v.Policy.Used != 1 || f.queueState(t, 7001) != "held" || f.queueState(t, 7003) != "queued" {
		t.Fatal("only one eligible record", v.Policy)
	}
}

func TestBlueprintPolicyMultipleConditions(t *testing.T) {
	f, w, m := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	c := queuePolicy(false, 2, 4)
	c.ActionPolicy.And = []policyCondition{{"packing", "packed"}}
	f.addQueue(t, 7003)
	p := applyPermission(t, f.s, f.ship, a, c)
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Pending != 1 {
		t.Fatal("extra match", v.Policy)
	}
	row := f.policyRow(t, w, p, "7001")
	f.change(t, "dispatches", 7001, gql.Values{"packing": "pending"})
	if result, err := f.decide(row); err == nil && result["status"] == approvalStatusExecuted || f.queueState(t, 7001) != "queued" {
		t.Fatal("stale condition", result)
	}
}

func TestBlueprintPolicyGoalPerRecordLimit(t *testing.T) {
	f, w, m := countActionFixture(t)
	f.s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "tickets", Level: gjagent.AutonomyAuto, MaxRows: 1}}
	for _, id := range []int{42, 43, 44} {
		queue := "support"
		if id == 42 {
			queue = "billing"
		}
		res, err := gql.From("tickets").Insert(gql.Values{"id": id, "region": "west", "queue": queue,
			"priority": "normal", "status": "open"}).Returning("id").Run(f.ship, f.s.gj())
		if err != nil || len(res.Errors) != 0 {
			t.Fatal(err, res)
		}
	}
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, ticketPolicy())
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Pending != 2 || v.Policy.Used != 2 || v.ActionStatus != "daily_limit" {
		t.Fatal("expected two owner approvals for four steps", v.Policy)
	}
	one, two := f.policyRow(t, w, p, "41"), f.policyRow(t, w, p, "43")
	if one["id"] == two["id"] {
		t.Fatal("distinct records shared an approval")
	}
	if result, err := f.decide(two); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	for _, key := range []string{"41", "42", "43", "44"} {
		want := "open"
		if key == "43" {
			want = "escalated"
		}
		row, err := f.s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "tickets", Record: key, Fields: []string{"status"}}})
		if err != nil || row["status"] != want {
			t.Fatal("unexpected record change", key, row, err)
		}
	}
	next := f.policyCommand(t, w, blueprintCommand{Action: "check", Expected: v.Revision})
	if next.Policy.Verified != 1 || next.Policy.Pending != 1 || next.Policy.Used != 2 {
		t.Fatal("lost the pending approval or spent another use", next.Policy)
	}
}

func TestBlueprintPolicySequentialValues(t *testing.T) {
	c := ticketPolicy()
	c.ActionPolicy.Then = append(c.ActionPolicy.Then, policyChange{"priority", "high", "urgent"})
	p := permission{Scope: *c.Scope, ActionPolicy: c.ActionPolicy}
	if !p.validPolicyFields("id") {
		t.Fatal("valid chain rejected")
	}
	for n, want := range []string{"normal", "high", "high", "urgent"} {
		state := p.policyState(n)
		if state["priority"] != want || state["queue"] != "support" || state["region"] != "west" {
			t.Fatal("wrong intermediate values", n, state)
		}
	}
	c.ActionPolicy.Then[1].From = "normal"
	if p.validPolicyFields("id") {
		t.Fatal("accepted a disconnected sequence")
	}
}
