package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBlueprintRecurringCount(t *testing.T) {
	s, db, _, cfg := revenueFixture(t, "bills", `
CREATE TABLE queue_entries(id INTEGER PRIMARY KEY, state TEXT);
INSERT INTO queue_entries VALUES(1,'waiting'),(2,'waiting'),(3,'ready');`)
	s.conf().Core.Identity.GroupClaims = []string{"departments"}
	publication := orgTeamDefault(t, s, "Finance", "count queue_entries where state = waiting")
	peer := scopedMetricMember(t, s, "other", "org", "Finance")
	owner := scopedMetricMember(t, s, "billing", "org", "Finance")
	sources, err := s.blueprintCountSources(owner, "", "")
	if err != nil || len(sources) != 1 {
		t.Fatal(sources, err)
	}
	maximum := 1
	lesson := blueprintCommand{Action: "teach", Source: sources[0].ID, Name: "waiting-orders", Maximum: &maximum, Expected: "2"}
	trial, err := s.blueprintTransfer(owner, "", lesson)
	if err != nil {
		t.Fatal(err)
	}
	lesson.Action, lesson.Review = "save", trial.Review
	if _, err = s.blueprintTransfer(owner, "", lesson); err != nil {
		t.Fatal(err)
	}
	_, digest, ok := s.localBlueprint(owner, "", lesson.Name)
	if !ok {
		t.Fatal("missing release")
	}
	save := func(limit int) string {
		t.Helper()
		m := blueprintMapping{Name: lesson.Name, Release: digest, Profile: cfg.Billing.Profile, Skill: cfg.Billing.Skill, Maximum: limit, Publication: blueprintPublicationID(sources[0].publication)}
		preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
		if err != nil || preview.Value != "2" {
			t.Fatal(preview, err)
		}
		report, err := s.runBlueprint(owner, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
		if err != nil || report.Task == "" {
			t.Fatal(report, err)
		}
		return report.Task
	}
	one, two := save(1), save(4)
	post := func(ctx context.Context, task string, cmd blueprintCommand, want int) standingView {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/profiles/blueprints?view=standing&task="+task, strings.NewReader(mustMarshalString(cmd)))
		s.serveBlueprints(ctx, "", w, r)
		var view standingView
		if w.Code != want || want == 200 && json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("%s status %d %s", cmd.Action, w.Code, w.Body.String())
		}
		return view
	}
	clock := blueprintCommand{Action: "clock", Name: "America/Toronto", Cron: "0 8 * * 1-5"}
	post(peer, one, clock, 409)
	created := post(owner, one, clock, 200)
	custom, err := s.internalWatchStoreRow(owner, created.Clock)
	if err != nil || !permissionClock(custom) || stringMapValue(custom, "schedule_cron") != clock.Cron || stringMapValue(custom, "schedule_tz") != clock.Name {
		t.Fatal(custom, err)
	}
	clock.Cron = "bad schedule"
	post(owner, one, clock, 409)
	setup := standingMapping{Zone: "UTC", Watch: cfg.Watch, Mode: "draft", Count: standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 2}}
	cmd := blueprintCommand{Action: "preview", Monitor: &setup}
	post(peer, one, cmd, 409)
	bad := setup
	bad.Count.Recovery = 2
	post(owner, one, blueprintCommand{Action: "preview", Monitor: &bad}, 409)
	bad = setup
	bad.Mode = "approval"
	post(owner, one, blueprintCommand{Action: "preview", Monitor: &bad}, 409)
	preview := post(owner, one, cmd, 200)
	if preview.Reading.Count != "2" || !preview.Reading.Breach || preview.Active || preview.Review == "" {
		t.Fatal(preview)
	}
	cmd.Action, cmd.Review = "activate", preview.Review
	post(owner, two, cmd, 409)
	setup.Count.Checks = 1
	post(owner, one, cmd, 409)
	setup.Count.Checks = 2
	revenueSQL(t, db, "UPDATE queue_entries SET state='ready' WHERE id=1")
	post(owner, one, cmd, 409)
	revenueSQL(t, db, "UPDATE queue_entries SET state='waiting' WHERE id=1")
	first := post(owner, one, cmd, 200)
	if first.Case == "" || first.Cases != 1 || first.Checks != 1 {
		t.Fatal(first)
	}
	post(owner, one, cmd, 409)
	setup.Count = standingCountRule{Direction: "below", Threshold: 2, Recovery: 3, Checks: 1}
	cmd.Action = "preview"
	second := post(owner, two, cmd, 200)
	if second.Reading.Breach {
		t.Fatal("opened on equality")
	}
	cmd.Action, cmd.Review = "activate", second.Review
	post(owner, two, cmd, 200)
	runs, err := s.runningBlueprints(owner, "")
	if err != nil || len(runs) != 2 || !runs[0].Monitoring || !runs[1].Monitoring {
		t.Fatal(runs, err)
	}

	tick := reportWatchTick(t, s, owner, cfg.Watch, two)
	read := func(task string) standingView {
		t.Helper()
		w := httptest.NewRecorder()
		s.serveBlueprints(owner, "", w, httptest.NewRequest("GET", "/profiles/blueprints?view=standing&task="+task, nil))
		var out struct{ Monitor standingView }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return out.Monitor
	}
	// An edit of the draft must leave both scheduled assignments on their
	// original release, including across reopening the private store.
	updated := 7
	applyRelease(t, s, owner, blueprintCommand{Name: lesson.Name, Maximum: &updated, Change: &blueprintChange{Operation: "customize"}})
	store, kind, _, _ := s.artifactDB()
	s.accounts = &accountService{store: newSQLAuthStore(store, kind, s.conf().Core.EffectiveArtifactsConfig().Schema)}
	if runs, err := s.runningBlueprints(owner, ""); err != nil || len(runs) != 2 || runs[0].LocalDigest != digest || runs[1].LocalDigest != digest {
		t.Fatal("updated draft changed scheduled pins", runs, err)
	}
	revenueSQL(t, db, "UPDATE queue_entries SET state='ready'")
	tick()
	first, second = read(one), read(two)
	if first.Reading == nil || first.Reading.Count != "0" || first.Reading.Calculation == "" {
		t.Fatal("reopening the monitor lost the last authorized reading", first)
	}
	if first.RecoveryChecks != 1 || first.Checks != 2 || first.Case == "" || second.Case == "" || second.Checks != 2 {
		t.Fatal(first, second)
	}
	first = post(owner, one, blueprintCommand{Action: "check", Expected: first.Revision}, 200)
	if first.RecoveryChecks != 1 || first.Reading.Count != "0" || first.Case == "" {
		t.Fatal("manual check added a sample", first)
	}
	revenueSQL(t, db, "UPDATE queue_entries SET state='waiting' WHERE id=1")
	tick()
	if got := read(one); got.RecoveryChecks != 0 || got.Case != first.Case || got.Cases != 1 {
		t.Fatal("did not reset streak in the gap", got)
	}
	revenueSQL(t, db, "UPDATE queue_entries SET state='ready'")
	tick()
	tick()
	first = read(one)
	if first.Case != "" || first.Recovered != 1 || first.Verified != 1 || first.Outcomes[0].Closed == nil {
		t.Fatal(first)
	}
	post(owner, one, blueprintCommand{Action: "stop", Expected: first.Revision}, 200)
	revenueSQL(t, db, "UPDATE queue_entries SET state='waiting'")
	tick()
	second = read(two)
	if second.Case != "" || second.Recovered != 1 || read(one).Checks != first.Checks {
		t.Fatal("monitors interfered", first, second)
	}
	// Two cases opened and recovered on the same watch. The owner should
	// see each transition once, even after a replay, and the peer sees none.
	for _, who := range []struct {
		ctx  context.Context
		want int
	}{{owner, 2}, {peer, 0}} {
		rows, err := s.listNotifications(who.ctx, false, 100, "")
		if err != nil {
			t.Fatal(err)
		}
		var opened, recovered int
		for _, notice := range rows {
			if stringMapValue(notice, "title") != reportMonitor(one).Title {
				continue
			}
			body := stringMapValue(notice, "body")
			switch {
			case strings.Contains(body, "open case"):
				opened++
			case strings.Contains(body, "recovery target"):
				recovered++
			}
		}
		if opened != who.want || recovered != who.want {
			t.Fatalf("Inbox has %d openings, %d recoveries, want %d each", opened, recovered, who.want)
		}
	}
	revenueSQL(t, db, "UPDATE queue_entries SET state='ready'")
	tick()
	open := read(two)
	if open.Case == "" {
		t.Fatal("new breach did not open another case", open)
	}
	publicationStep(t, s, orgPublisher(t, s, "Finance"), "Finance", "unpublish", publication["id"], publication["version"])
	revenueSQL(t, db, "UPDATE queue_entries SET state='waiting'")
	tick()
	paused := read(two)
	if paused.State != "paused" || paused.Case != open.Case || paused.Recovered != open.Recovered || paused.Reading != nil || paused.Mapping != nil {
		t.Fatal("a withdrawn count could close a case or reveal the calculation", paused)
	}
	post(owner, two, blueprintCommand{Action: "stop", Expected: open.Revision}, 409)
	post(owner, two, blueprintCommand{Action: "stop", Expected: paused.Revision}, 200)
	if rows, err := s.activeReportMonitors(owner); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	member := owner.Value(workspaceContextKey{}).(workspaceMembership)
	principal, _, err := s.workspaceMemberships(owner)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.workspaceDirectory.setMember(t.Context(), member.ID, principal.id, "", 0); err != nil || !ok {
		t.Fatal("could not remove owner", err)
	}
	returned := scopedMetricMember(t, s, "billing", "org", "Finance")
	if _, rev, err := s.loadStanding(returned, reportMonitor(two)); err != nil || rev != -1 {
		t.Fatal("a new membership inherited a previous monitor", rev, err)
	}
	post(returned, two, blueprintCommand{Action: "clock", Name: "UTC"}, 409)
}

func TestBlueprintRecurringRecovery(t *testing.T) {
	rule := standingCountRule{Direction: "above", Threshold: 5, Recovery: 3, Checks: 2}
	for _, invalid := range []standingCountRule{
		{Direction: "above", Threshold: 3, Recovery: 4, Checks: 1},
		{Direction: "below", Threshold: 3, Recovery: 2, Checks: 1},
		{Direction: "below", Threshold: 0, Recovery: 1, Checks: 1},
		{Direction: "above", Threshold: 1, Recovery: 0, Checks: 31},
		{Direction: "above", Threshold: 1, Recovery: 0, Checks: 0},
		{Direction: "other", Threshold: 1, Recovery: 0, Checks: 1},
	} {
		if invalid.valid() {
			t.Fatal("invalid rule accepted", invalid)
		}
	}
	m := standingMonitor{Report: &workMetric{}, Mapping: standingMapping{Count: rule}}
	now := time.Now().UTC()
	good := standingReading{Count: "3", MeetsRecovery: true, scheduled: true}
	for _, r := range []standingReading{{Count: "6", Breach: true}, good, {}, good} {
		if err := m.observe(r, now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
	if m.Case == "" || m.Recovered != 0 || m.RecoveryChecks != 1 {
		t.Fatal("unknown evidence must interrupt a recovery streak", m)
	}
}

// Run the actual schedule delivery hook, then replay the same event as
// another replica. Verify the worker reached the specified assignment.
func reportWatchTick(t *testing.T, s *graphjinService, owner context.Context, watch, task string) func() {
	t.Helper()
	row, err := s.internalWatchStoreRow(owner, watch)
	if err != nil {
		t.Fatal(err)
	}
	def := watchScheduleDefinition(s, row)
	schedule, _ := parseWatchSchedule("*/5 * * * *", "UTC")
	due := time.Now().UTC().Truncate(5 * time.Minute)
	return func() {
		t.Helper()
		inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, time.Now().UTC(), nil, nil)
		if err != nil || !inserted {
			t.Fatal(inserted, err)
		}
		id, _ := watchScheduleEventID(def.ID, due)
		event, err := s.internalWatchEventStoreRow(owner, id)
		if err != nil || event == nil {
			t.Fatal(err)
		}
		if err = s.processWatchDeliveryRow(t.Context(), event); err != nil {
			t.Fatal(err)
		}
		// Confirm delivery reached the monitor before replaying the event.
		// A direct replay alone would mask a missing watch delivery hook.
		mon, _, err := s.loadStanding(owner, reportMonitor(task))
		created, ok := parseWatchTime(stringMapValue(event, "created_at"))
		if err != nil || !ok || !mon.LastEvent.Equal(created) {
			t.Fatal("watch delivery skipped the monitor", mon.LastEvent, created, err)
		}
		if err = s.runStandingWatches(t.Context(), row, watchDeliveryEventFromRow(event)); err != nil {
			t.Fatal(err)
		}
		due = due.Add(5 * time.Minute)
	}
}
