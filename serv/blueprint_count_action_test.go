package serv

import (
	"context"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

func countActionFixture(t *testing.T) (*protocolFixture, standingWorkflow, standingMapping) {
	t.Helper()
	return countActionWithFixture(t, actionFixture(t, false))
}

func countActionWithFixture(t *testing.T, f *protocolFixture) (*protocolFixture, standingWorkflow, standingMapping) {
	t.Helper()
	s := f.s
	s.conf().Core.Identity.GroupClaims = []string{"departments"}
	store, kind, _, _ := s.artifactDB()
	st, err := initSQLAuthStore(t.Context(), store, kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
	policy, err := s.workspaceDirectory.currentPolicy(f.ship, member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels[0].Role = "user"
	if _, err = s.workspaceDirectory.savePolicy(f.ship, member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	orgTeamDefault(t, s, "Finance", "count dispatches where status = queued")
	f.ship = scopedMetricMember(t, s, "shipping", "org", "Finance")
	sources, err := s.blueprintCountSources(f.ship, "", "")
	if err != nil || len(sources) != 1 {
		t.Fatal(sources, err)
	}
	m := blueprintMapping{Name: "ticket-backlog", Profile: f.request.Profile, Skill: f.request.Skill, Maximum: 1, Publication: blueprintPublicationID(sources[0].publication)}
	cmd := blueprintCommand{Action: "preview", Mapping: m}
	preview, err := s.runBlueprint(f.ship, "", cmd)
	if err != nil || preview.Value != "2" {
		t.Fatal(preview, err)
	}
	cmd.Action, cmd.Review = "activate", preview.Review
	report, err := s.runBlueprint(f.ship, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	w := reportMonitor(report.Task)
	clock, err := s.standingCommand(f.ship, w, blueprintCommand{Action: "clock", Name: "UTC"}, time.Now(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	grant := f.grant(t, ticketEscalation[0], "41")
	rule := standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 2, Grant: grant}
	return f, w, standingMapping{Mode: "draft", Watch: clock.Clock, Zone: "UTC", Count: rule}
}

func TestBlueprintRecurringAction(t *testing.T) {
	for _, mode := range []string{"apply", "recovered", "stopped", "revoked", "rejected", "changed record"} {
		t.Run(mode, func(t *testing.T) {
			f, w, m := countActionFixture(t)
			s := f.s
			command := func(cmd blueprintCommand) standingView {
				t.Helper()
				v, err := s.standingCommand(f.ship, w, cmd, time.Now().UTC(), time.Time{})
				if err != nil {
					t.Fatal(cmd.Action, err)
				}
				return v
			}
			choices, err := s.countActionOptions(f.ship)
			if err != nil || len(choices) != 1 || choices[0].blueprintGrant != m.Count.Grant {
				t.Fatal(choices, err)
			}
			if choices, err := s.countActionOptions(f.finance); err != nil || len(choices) != 0 {
				t.Fatal("another member could see the change", choices, err)
			}
			options, err := s.standingOptions(f.ship, w)
			if err != nil || len(options["actions"].([]countActionOption)) != 1 {
				t.Fatal("monitor setup missing the grant", err)
			}
			key := m.Count.Grant
			cmd := blueprintCommand{Action: "preview", Monitor: &m}
			m.Count.Grant.Authority++
			if _, err := s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{}); err == nil {
				t.Fatal("accepted wrong permission version")
			}
			m.Count.Grant = key
			preview := command(cmd)
			if len(preview.Requirements) != 3 || preview.Requirements[2].Status != "needs_approval" {
				t.Fatal(preview)
			}
			if p, err := s.unclaimedCountGrant(f.ship, key); err != nil || p.Used != 0 {
				t.Fatal("preview spent the permission", err)
			}
			cmd.Action, cmd.Review = "activate", preview.Review
			m.Count.Grant = blueprintGrant{}
			if _, err := s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{}); err == nil {
				t.Fatal("accepted changed setup")
			}
			m.Count.Grant = key
			view := command(cmd)
			if view.Case == "" || view.ActionStatus != "pending" || view.Outcomes[0].Requests != 1 {
				t.Fatalf("expected pending approval, got %+v", view)
			}
			check := func() { view = command(blueprintCommand{Action: "check", Expected: view.Revision}) }
			check()
			saved, _, _ := s.loadStanding(f.ship, w)
			row, err := s.approvalRow(f.ship, saved.CountApproval)
			if err != nil || row == nil || approvalStatus(row, time.Now()) != approvalStatusPending || view.Outcomes[0].Requests != 1 {
				t.Fatal("missing or repeated approval", view, err)
			}
			priority := func() string {
				t.Helper()
				data, err := s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "tickets", Record: "41", Fields: []string{"priority"}}})
				if err != nil {
					t.Fatal(err)
				}
				return stringMapValue(data, "priority")
			}
			if priority() != "normal" {
				t.Fatal("changed the record without approval")
			}
			want := "normal"
			switch mode {
			case "apply":
				f.db.SetMaxOpenConns(1)
				want = "high"
			case "recovered":
				// No intervening tick. The count is now below the breach
				// threshold but still above the case's recovery target.
				f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
				// Exercise the transactional guard independently of decision
				// preflight, as if the count changed between the two.
				exec := context.WithValue(withAgentCaller(f.ship), countApprovalOwner{}, f.ship)
				if _, err := s.executeApprovalData(exec, row); err == nil {
					t.Fatal("the transaction accepted an old breach")
				}
			case "stopped":
				command(blueprintCommand{Action: "stop", Expected: view.Revision})
			case "revoked":
				member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
				p, err := s.workspaceDirectory.permission(f.ship, s.workspaceDirectory.db, member.ID, key.ID)
				if err != nil {
					t.Fatal(err)
				}
				applyPermission(t, s, f.ship, permissionMember(member), permissionCommand{Action: "revoke", ID: p.ID, Revision: p.Revision})
			case "rejected":
				if _, err := s.decideApproval(f.ship, saved.CountApproval, "reject", stringMapValue(row, "hash")); err != nil {
					t.Fatal(err)
				}
				check()
				if view.ActionStatus != "rejected" || view.Outcomes[0].Requests != 1 {
					t.Fatal(view)
				}
			case "changed record":
				f.change(t, "tickets", 41, gql.Values{"priority": "urgent"})
				want = "urgent"
			}
			settled, err := f.decide(row)
			if mode == "apply" {
				if err != nil || settled["status"] != approvalStatusExecuted {
					t.Fatal("approval", err, settled)
				}
				check()
				if view.ActionStatus != "executed" || view.Case == "" || view.Recovered != 0 || view.Outcomes[0].Requests != 1 {
					t.Fatal("verified write must not close a case", view)
				}
			} else if err == nil && settled["status"] == approvalStatusExecuted {
				t.Fatal("stale approval executed")
			}
			if got := priority(); got != want {
				t.Fatalf("got %q want %q", got, want)
			}
		})
	}
}

func TestBlueprintRecurringActionDelivery(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
	cmd := blueprintCommand{Action: "preview", Monitor: &m}
	preview, err := s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{})
	if err != nil || preview.Reading.Breach {
		t.Fatal("equality must not request a change", err)
	}
	cmd.Action, cmd.Review = "activate", preview.Review
	view, err := s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{})
	if err != nil || view.ActionStatus != "ready" || view.Case != "" {
		t.Fatal(view, err)
	}
	tick := f.scheduledCountTick(t, w, m)
	f.change(t, "dispatches", 7002, gql.Values{"status": "queued"})
	// Force the private approval insert to fail after the grant and monitor
	// updates. Neither may survive the rollback.
	revenueSQL(t, f.db, "CREATE TRIGGER stop_approval BEFORE INSERT ON _graphjin_approvals BEGIN SELECT RAISE(ABORT,'interrupted'); END")
	first := tick()
	if s.countActionStatus(f.ship, first) != "blocked" {
		t.Fatal("interrupted proposal was not shown as blocked")
	}
	if p, err := s.unclaimedCountGrant(f.ship, m.Count.Grant); err != nil || p.Used != 0 ||
		first.Case == "" || first.CountApproval != "" || first.Outcomes[0].Requests != 0 {
		t.Fatal("stranded a grant or approval", first, err)
	}
	revenueSQL(t, f.db, "DROP TRIGGER stop_approval")
	second := tick()
	if second.CountApproval == "" || second.Case != first.Case || second.Outcomes[0].Requests != 1 {
		t.Fatal("next watch event failed to request the change", second)
	}
	if next := tick(); next.CountApproval != second.CountApproval || next.Outcomes[0].Requests != 1 {
		t.Fatal("the same breach spent the permission twice")
	}
	approval, err := s.approvalRow(f.ship, second.CountApproval)
	if err != nil || approval == nil {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(f.finance, second.CountApproval, "approve", stringMapValue(approval, "hash")); err == nil {
		t.Fatal("another member approved the change")
	}
	if result, err := f.decide(approval); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("scheduled approval", result, err)
	}
	f.change(t, "dispatches", 7001, gql.Values{"status": "held"})
	f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
	if next := tick(); next.Case != first.Case || next.RecoveryChecks != 1 {
		t.Fatal("premature case closure")
	}
	if next := tick(); next.Case != "" || next.Verified != 1 || next.Recovered != 1 {
		t.Fatal("unverified recovery", next)
	}
	f.change(t, "dispatches", 7001, gql.Values{"status": "queued"})
	f.change(t, "dispatches", 7002, gql.Values{"status": "queued"})
	if next := tick(); next.Cases != 2 || next.Outcomes[1].Requests != 0 || next.CountApproval != second.CountApproval {
		t.Fatal("a new case reused spent permission", next)
	}
}

func (f *protocolFixture) scheduledCountTick(t *testing.T, w standingWorkflow, m standingMapping) func() standingMonitor {
	t.Helper()
	s := f.s
	row, err := s.internalWatchStoreRow(f.ship, m.Watch)
	if err != nil {
		t.Fatal(err)
	}
	def := watchScheduleDefinition(s, row)
	schedule := mustWatchSchedule(t, stringMapValue(row, "schedule_cron"), "UTC")
	due := time.Now().UTC().Truncate(time.Hour)
	return func() standingMonitor {
		t.Helper()
		inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, time.Now().UTC(), nil, nil)
		if err != nil || !inserted {
			t.Fatal("tick", err)
		}
		id, _ := watchScheduleEventID(def.ID, due)
		event, err := s.internalWatchEventStoreRow(f.ship, id)
		if err != nil || event == nil {
			t.Fatal("event", err)
		}
		if err = s.processWatchDeliveryRow(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		saved, rev, err := s.loadStanding(f.ship, w)
		if err != nil || saved.LastEvent.IsZero() {
			t.Fatal("clock did not reach the count", err)
		}
		if err = s.runStandingWatches(t.Context(), row, watchDeliveryEventFromRow(event)); err != nil {
			t.Fatal("replay", err)
		}
		if _, next, err := s.loadStanding(f.ship, w); err != nil || next != rev {
			t.Fatal("replay changed the monitor", err)
		}
		due = due.Add(24 * time.Hour)
		return saved
	}
}
