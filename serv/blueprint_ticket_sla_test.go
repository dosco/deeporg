package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBlueprintTicketSLA(t *testing.T) {
	s, db, owner, revenue := revenueFixture(t, "bills", `
CREATE TABLE support_tickets(id INTEGER PRIMARY KEY, opened_at TEXT, sla_due_at TEXT, status TEXT, resolved_at TEXT);
WITH RECURSIVE history(id) AS (SELECT 3 UNION ALL SELECT id+1 FROM history WHERE id < 503)
INSERT INTO support_tickets SELECT id,'2024-01-01T00:00:00Z','2024-01-02T00:00:00Z','resolved','2024-01-01T12:00:00Z' FROM history;`)
	workflow, _ := standingWorkflowFor(ticketSLARelease)
	_ = scopedMetricMember(t, s, "support-east", "org")
	owner, connector, calls := standingApprovalFixture(t, s, owner, workflow)

	now := time.Now().UTC().Truncate(time.Second)
	opened, firstDue, nextDue := now.Add(-time.Hour), now.Add(-10*time.Minute), now.Add(-time.Minute)
	stamp := func(t time.Time) string { return t.Format(time.RFC3339) }
	revenueSQL(t, db, fmt.Sprintf("INSERT INTO support_tickets VALUES (1,'%s','%s','open',NULL),(2,'%s','%s','open',NULL)",
		stamp(opened), stamp(firstDue), stamp(opened), stamp(nextDue)))
	revenueSQL(t, db, "UPDATE bills SET currency='USD',due_date='2000-01-01'")
	start := now.Add(-2 * time.Minute)
	revenueActivate(t, s, owner, revenue, start)

	activate := func(ctx context.Context, mapping standingMapping, offer *blueprintTeamAction) standingView {
		t.Helper()
		cmd := blueprintCommand{Action: "preview", Monitor: &mapping, TeamShare: offer}
		trial, err := s.standingCommand(ctx, workflow, cmd, start, time.Time{})
		if err != nil || trial.Reading.Tickets == nil || trial.Reading.Tickets.Breached != 1 || trial.Review == "" {
			t.Fatal(trial, err)
		}
		checkStandingRequirements(t, workflow, mapping, trial)
		cmd.Action, cmd.Review = "activate", trial.Review
		result, err := s.standingCommand(ctx, workflow, cmd, start, time.Time{})
		if err != nil || !result.Active || result.Case == "" {
			t.Fatal(result, err)
		}
		return result
	}

	mapping := standingMapping{Support: revenue.Collections, Tickets: "app.support_tickets", Minimum: 1,
		Watch: revenue.Watch, Zone: "UTC", Mode: "approval", Connector: connector, Limit: 1}
	monitor := activate(owner, mapping, nil)
	offer := publishStandingTestRelease(t, s, owner, workflow.define(mapping), blueprintAudience{AccountWide: true})
	adopter := scopedMetricMember(t, s, "support-east", "org")
	localSetup := standingRevenueMapping(t, s, adopter, revenue, "*/15 * * * *", "America/Toronto")
	local := standingMapping{Support: localSetup.Billing, Tickets: mapping.Tickets, Minimum: 1,
		Watch: localSetup.Watch, Zone: localSetup.Zone, Mode: "draft"}
	selection := &blueprintTeamAction{ID: offer.ID, Version: offer.Version}
	adopted := activate(adopter, local, selection)
	if *adopted.Blueprint.Origin != offer || adopted.Case == monitor.Case || adopted.Mapping.Mode != "draft" {
		t.Fatal("shared setup did not preserve local bindings", adopted)
	}
	if _, err := s.standingCommand(adopter, workflow, blueprintCommand{Action: "request", Expected: adopted.Revision, Review: adopted.Review, Name: "1"}, start, time.Time{}); err == nil {
		t.Fatal("draft-only adoption could request an escalation")
	}
	audit, err := s.blueprintTeamHistory(owner, "", offer.ID, offer.Version, "")
	if err != nil || len(audit.Adopters) != 1 {
		t.Fatal(audit, err)
	}

	row, err := s.internalWatchStoreRow(owner, mapping.Watch)
	if err != nil {
		t.Fatal(err)
	}
	def := watchScheduleDefinition(s, row)
	schedule, _ := parseWatchSchedule("*/5 * * * *", "UTC")
	due := now.Truncate(5 * time.Minute)
	inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, time.Now().UTC(), nil, nil)
	if err != nil || !inserted {
		t.Fatal("schedule event", err)
	}
	eventID, _ := watchScheduleEventID(def.ID, due)
	event, err := s.internalWatchEventStoreRow(owner, eventID)
	if err != nil || event == nil {
		t.Fatal(err)
	}
	if err := s.processWatchDeliveryRow(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	run, rev, err := s.loadStanding(owner, workflow)
	revRun, _, revErr := s.loadRevenue(owner)
	if err != nil || revErr != nil || run.Checks != 2 || revRun.Checks != 2 || len(run.Debts) != 2 || run.Case != monitor.Case {
		t.Fatal("both monitors must use the same scheduled delivery", run, revRun, err, revErr)
	}
	if err := s.runStandingWatches(t.Context(), row, watchDeliveryEventFromRow(event)); err != nil {
		t.Fatal(err)
	}
	if _, again, err := s.loadStanding(owner, workflow); err != nil || again != rev {
		t.Fatal("duplicate schedule event", again, err)
	}

	check := func(expected string) standingView {
		t.Helper()
		r := httptest.NewRequest("POST", "/profiles/blueprints?view=standing&workflow=ticket-sla%2F1",
			strings.NewReader(mustMarshalString(blueprintCommand{Action: "check", Expected: expected})))
		w := httptest.NewRecorder()
		s.serveBlueprints(owner, "", w, r)
		var result standingView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return result
	}
	monitor = check(run.view(rev, nil).Revision)
	if monitor.Reading.Tickets.Breached != 2 || monitor.Reading.Drafts[0].Ticket != "1" {
		t.Fatal(monitor.Reading)
	}
	proposed, err := s.standingCommand(owner, workflow, blueprintCommand{Action: "request", Expected: monitor.Revision, Review: monitor.Review, Name: "1"}, time.Now().UTC(), time.Time{})
	if err != nil || *calls != 0 || proposed.Used != 1 || proposed.Reading.Drafts[0].Approval == "" {
		t.Fatal(proposed, err, *calls)
	}
	approval := proposed.Reading.Drafts[0].Approval
	request, err := s.approvalRow(owner, approval)
	if err != nil || request == nil {
		t.Fatal(err, request)
	}
	decide := func() (map[string]any, error) {
		return s.decideApproval(owner, approval, "approve", stringMapValue(request, "hash"))
	}
	revenueSQL(t, db, fmt.Sprintf("UPDATE support_tickets SET sla_due_at='%s' WHERE id=1", stamp(now.Add(time.Hour))))
	if _, err := decide(); err == nil || *calls != 0 {
		t.Fatal("changed deadline allowed escalation", err, *calls)
	}
	revenueSQL(t, db, fmt.Sprintf("UPDATE support_tickets SET sla_due_at='%s' WHERE id=1", stamp(firstDue)))
	approved, err := decide()
	if err != nil || approved["status"] != approvalStatusExecuted || *calls != 1 {
		t.Fatal(approved, err, *calls)
	}
	if _, err := decide(); err == nil || *calls != 1 {
		t.Fatal("approval replayed the escalation", err, *calls)
	}

	revenueSQL(t, db, "UPDATE support_tickets SET status='resolved' WHERE id=1")
	unverified := check(proposed.Revision)
	if unverified.Case == "" || unverified.Verified != 0 || unverified.Recovered != 0 {
		t.Fatal("delivery or missing resolution timestamp counted as recovery", unverified)
	}
	revenueSQL(t, db, fmt.Sprintf("UPDATE support_tickets SET status='resolved', resolved_at='%s'", stamp(time.Now().UTC())))
	resolved := check(unverified.Revision)
	if resolved.Case != "" || resolved.Verified != 2 || resolved.Recovered != 1 || resolved.Reading.Tickets.Breached != 0 {
		t.Fatal("verified resolution did not recover the case", resolved)
	}
	if empty := check(resolved.Revision); empty.Case != "" || empty.Reading.Tickets.Open != 0 || empty.Recovered != 1 {
		t.Fatal("empty queue changed a verified outcome", empty)
	}
	// Do not let the history filter turn an incomplete read into success.
	for _, status := range []string{"NULL", "'unknown'"} {
		revenueSQL(t, db, "UPDATE support_tickets SET status="+status+" WHERE id=1")
		if _, err := s.measureTicketSLA(owner, standingMonitor{Mapping: mapping}, time.Now().UTC()); err == nil {
			t.Fatal("unrecognized ticket status excluded from the check", status)
		}
	}
	revenueSQL(t, db, "UPDATE support_tickets SET status='open', resolved_at=NULL WHERE id<=500")
	if full, err := s.measureTicketSLA(owner, standingMonitor{Mapping: mapping}, time.Now().UTC()); err != nil || full.Tickets.Open != 500 {
		t.Fatal("valid queue at the limit", err)
	}
	revenueSQL(t, db, "UPDATE support_tickets SET status='open', resolved_at=NULL WHERE id=501")
	if _, err := s.measureTicketSLA(owner, standingMonitor{Mapping: mapping}, time.Now().UTC()); err == nil {
		t.Fatal("accepted a partial queue")
	}
}
