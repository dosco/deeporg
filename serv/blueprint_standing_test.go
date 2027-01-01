package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

func standingRevenueMapping(t *testing.T, s *graphjinService, owner context.Context, m standingMapping, cron, zone string) standingMapping {
	t.Helper()
	bot := blueprintBot(t, s, owner)
	actor := protocolActor{bot.Profile, bot.Skill}
	w, err := newWatchControlPlane(s).mutateRow(owner, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
		"name": "Receivables review", "lifecycle": "ephemeral", "lease_expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		"schedule": map[string]any{"cron": cron, "timezone": zone}, "enabled": true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	m.Billing, m.Accounts, m.Collections = actor, actor, actor
	m.Zone, m.Watch = zone, stringMapValue(w, "id")
	return m
}

func standingRevenueRelease(t *testing.T, s *graphjinService, owner context.Context, m standingMapping, audience blueprintAudience) blueprintTeamOrigin {
	t.Helper()
	return publishStandingTestRelease(t, s, owner, revenueBlueprint(m), audience)
}

func publishStandingTestRelease(t *testing.T, s *graphjinService, owner context.Context, definition standingBlueprint, audience blueprintAudience) blueprintTeamOrigin {
	t.Helper()
	cmd := blueprintCommand{Action: "review_team_share", Standing: true, Name: definition.Name, Expected: definition.Digest,
		TeamShare: &blueprintTeamAction{blueprintAudience: audience}}
	review, err := s.blueprintTeamCommand(owner, "", cmd)
	if err != nil || review.Standing == nil || *review.Standing != definition || review.Review == "" || review.File != nil {
		t.Fatal(review, err)
	}
	cmd.Action, cmd.Review = "share_team", review.Review
	if out, err := s.blueprintTeamCommand(owner, "", cmd); err != nil || !out.Saved {
		t.Fatal(out, err)
	}
	st, _, ok := s.blueprintTeamStore(owner)
	if !ok {
		t.Fatal("missing shared store")
	}
	lib, err := readBlueprintTeamLibrary(owner, st, blueprintTeamKey(owner, ""))
	if err != nil || len(lib.Releases) != 1 {
		t.Fatal(lib, err)
	}
	return lib.Releases[0].blueprintTeamOrigin
}

func TestBlueprintStandingRevenueAdoption(t *testing.T) {
	s, db, publisher, original := revenueFixture(t, "bills", `
		CREATE TABLE eastern_bills(id INTEGER PRIMARY KEY,customer_id INTEGER,due_date DATE,balance_cents INTEGER,currency TEXT,status TEXT);
		INSERT INTO eastern_bills SELECT * FROM bills WHERE id=2;
		INSERT INTO quotes VALUES(4,'EUR','CAD',1.5,'2026-06-08'),(5,'USD','CAD',1.3,'2026-06-08');`)
	member := func(user string) context.Context { return scopedMetricMember(t, s, user, "org") }
	west, east := member("west"), member("east")
	outside := scopedMetricMember(t, s, "billing", "other")
	p := publisher.Value(workspaceContextKey{}).(workspaceMembership)
	w := west.Value(workspaceContextKey{}).(workspaceMembership)
	e := east.Value(workspaceContextKey{}).(workspaceMembership)
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = []workspaceTeam{{ID: "receivables", Name: "Receivables", Members: map[string]workspaceTeamRights{
		p.owner(): {Publish: true}, w.owner(): {}, e.owner(): {},
	}}}
	if _, err := d.savePolicy(t.Context(), p.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	publisher, west, east = member("billing"), member("west"), member("east")
	started := revenueActivate(t, s, publisher, original, billingDate)
	release := standingRevenueRelease(t, s, publisher, original, blueprintAudience{Team: "team:receivables"})
	h := &HttpService{}
	h.Store(s)
	wr := httptest.NewRecorder()
	h.apiV1AgentProfiles("").ServeHTTP(wr, httptest.NewRequest("GET", routeAgentProfiles+"/blueprints?view=team", nil).WithContext(west))
	var library blueprintTeamResponse
	if wr.Code != 200 || json.Unmarshal(wr.Body.Bytes(), &library) != nil || len(library.Releases) != 1 || library.Releases[0].Standing == nil {
		t.Fatal(wr.Code, wr.Body.String())
	}
	for _, private := range []string{original.Invoices, original.Watch, original.Billing.Profile, started.Case, "112.50", "USD", "UTC"} {
		if strings.Contains(wr.Body.String(), private) {
			t.Fatalf("shared definition disclosed %q", private)
		}
	}
	if foreign, err := s.blueprintTeamView(outside, ""); err != nil || len(foreign.Releases) != 0 {
		t.Fatal(foreign, err)
	}
	westMapping := standingRevenueMapping(t, s, west, original, "0 9 * * 1-5", "America/Los_Angeles")
	westMapping.Currency, westMapping.Percent = "CAD", 9
	eastMapping := standingRevenueMapping(t, s, east, original, "*/5 * * * *", "America/Toronto")
	eastMapping.Invoices, eastMapping.Days = "app.eastern_bills", 60
	selection := &blueprintTeamAction{ID: release.ID, Version: release.Version}
	preview := blueprintCommand{Action: "preview", TeamShare: selection, Revenue: &westMapping}
	if _, err := s.revenueCommand(outside, preview, billingDate, time.Time{}); !errors.Is(err, errBlueprintTeam) {
		t.Fatal("cross-account adoption allowed", err)
	}
	alias := westMapping
	alias.Watch = original.Watch
	if _, err := s.revenueCommand(west, blueprintCommand{Action: "preview", TeamShare: selection, Revenue: &alias}, billingDate, time.Time{}); err == nil {
		t.Fatal("adopted publisher's clock")
	}
	for _, tt := range []struct {
		ctx context.Context
		m   standingMapping
	}{
		{west, westMapping}, {east, eastMapping},
	} {
		cmd := blueprintCommand{Action: "preview", TeamShare: selection, Revenue: &tt.m}
		trial, err := s.revenueCommand(tt.ctx, cmd, billingDate, time.Time{})
		if err != nil || trial.Blueprint == nil || *trial.Blueprint.Origin != release || trial.Review == "" {
			t.Fatalf("preview %s: %+v %v", tt.m.Invoices, trial, err)
		}
		if _, rev, err := s.loadRevenue(tt.ctx); err != nil || rev >= 0 {
			t.Fatal("preview wrote a monitor", rev, err)
		}
		cmd.Action, cmd.Review = "activate", trial.Review
		result, err := s.revenueCommand(tt.ctx, cmd, billingDate, time.Time{})
		if err != nil || result.Mapping == nil || *result.Mapping != tt.m || result.Blueprint == nil || *result.Blueprint.Origin != release {
			t.Fatal(result, err)
		}
	}
	history, err := s.blueprintTeamHistory(publisher, "", release.ID, release.Version, "")
	if err != nil || len(history.Adopters) != 2 {
		t.Fatal("standing adoptions", history, err)
	}
	// Exercise the same persisted watch event pipeline used for existing monitors.
	eastWatch, err := s.internalWatchStoreRow(east, eastMapping.Watch)
	if err != nil {
		t.Fatal(err)
	}
	def := watchScheduleDefinition(s, eastWatch)
	schedule, err := parseWatchSchedule("*/5 * * * *", eastMapping.Zone)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	due := now.Truncate(5 * time.Minute)
	inserted, err := s.insertWatchScheduleEvent(t.Context(), &def, watchActionProposal{}, schedule, due, now, nil, nil)
	if err != nil || !inserted {
		t.Fatal(inserted, err)
	}
	eventID, _ := watchScheduleEventID(def.ID, due)
	event, err := s.internalWatchEventStoreRow(east, eventID)
	if err != nil || event == nil {
		t.Fatal(event, err)
	}
	if err := s.processWatchDeliveryRow(t.Context(), event); err != nil {
		t.Fatal(err)
	}
	eastMonitor, eastRevision, err := s.loadRevenue(east)
	if err != nil || eastMonitor.Case == "" || eastMonitor.LastEvent.IsZero() || eastMonitor.Checks != 2 || *eastMonitor.Blueprint.Origin != release {
		t.Fatal("scheduled check did not use the standing Blueprint", eastMonitor, err)
	}
	if err := s.runStandingWatches(t.Context(), eastWatch, watchDeliveryEventFromRow(event)); err != nil {
		t.Fatal(err)
	}
	if _, current, err := s.loadRevenue(east); err != nil || current != eastRevision {
		t.Fatal("duplicate wake changed the monitor", current, err)
	}
	if _, err := s.revenueCommand(east, blueprintCommand{Action: "stop", Expected: eastMonitor.view(eastRevision, nil).Revision}, billingDate, time.Time{}); err != nil {
		t.Fatal(err)
	}
	stale := blueprintCommand{Action: "preview", TeamShare: selection, Revenue: &eastMapping}
	trial, err := s.revenueCommand(east, stale, billingDate, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	// An already-adopted release stays pinned when its offer is withdrawn.
	if _, err := s.blueprintTeamCommand(publisher, "", blueprintCommand{Action: "withdraw_team", TeamShare: selection}); err != nil {
		t.Fatal(err)
	}
	stale.Action, stale.Review = "activate", trial.Review
	if _, err := s.revenueCommand(east, stale, billingDate, time.Time{}); !errors.Is(err, errBlueprintTeam) {
		t.Fatal("activated a preview of a withdrawn release", err)
	}
	revenueSQL(t, db, "UPDATE bills SET balance_cents=0,status='paid' WHERE id=1")
	revenueSQL(t, db, "INSERT INTO balances VALUES(1,1,'EUR','settled',10000)")
	paired, n, err := s.loadRevenue(west)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.revenueCommand(west, blueprintCommand{Action: "check", Expected: paired.view(n, nil).Revision}, billingDate.Add(time.Minute), time.Time{})
	if err != nil || result.Recovered != 1 || result.Verified != 1 || result.Blueprint == nil || *result.Blueprint.Origin != release {
		t.Fatal("pinned outcome verification", result, err)
	}
	unchanged, _, err := s.loadRevenue(publisher)
	if err != nil || unchanged.Case != started.Case || unchanged.Verified != 0 {
		t.Fatal("adopter changed publisher state", unchanged, err)
	}
}

func TestBlueprintStandingRevenueRollbackKeepsMonitor(t *testing.T) {
	s, _, publisher, definition := revenueFixture(t, "bills")
	recipient := scopedMetricMember(t, s, "recipient", "org")
	p := publisher.Value(workspaceContextKey{}).(workspaceMembership)
	member := recipient.Value(workspaceContextKey{}).(workspaceMembership)
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = []workspaceTeam{{ID: "receivables", Name: "Receivables", Members: map[string]workspaceTeamRights{
		p.owner(): {Publish: true}, member.owner(): {},
	}}}
	if _, err := d.savePolicy(t.Context(), p.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	publisher = scopedMetricMember(t, s, "billing", "org")
	recipient = scopedMetricMember(t, s, "recipient", "org")
	definition.Days = 75
	first := revenueActivate(t, s, publisher, definition, billingDate)
	audience := blueprintAudience{Team: "team:receivables"}
	original := standingRevenueRelease(t, s, publisher, definition, audience)
	local := standingRevenueMapping(t, s, recipient, definition, "0 7 * * 1-5", "America/Toronto")
	local.Percent = 10
	cmd := blueprintCommand{Action: "preview", Revenue: &local, TeamShare: &blueprintTeamAction{ID: original.ID, Version: original.Version}}
	preview, err := s.revenueCommand(recipient, cmd, billingDate, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Action, cmd.Review = "activate", preview.Review
	if _, err := s.revenueCommand(recipient, cmd, billingDate, time.Time{}); err != nil {
		t.Fatal(err)
	}
	before, rev, err := s.loadRevenue(recipient)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.revenueCommand(publisher, blueprintCommand{Action: "stop", Expected: first.Revision}, billingDate, time.Time{}); err != nil {
		t.Fatal(err)
	}
	definition.Days = 90
	revenueActivate(t, s, publisher, definition, billingDate)
	latest := standingRevenueRelease(t, s, publisher, definition, audience)
	rollback := blueprintCommand{Action: "review_team_rollback", Expected: original.Version, TeamShare: &blueprintTeamAction{ID: latest.ID, Version: latest.Version}}
	change, err := s.blueprintTeamCommand(publisher, "", rollback)
	if err != nil || len(change.Changes) != 1 || change.Changes[0].After != "75" {
		t.Fatal(change, err)
	}
	rollback.Action, rollback.Review = "rollback_team", change.Review
	if _, err := s.blueprintTeamCommand(publisher, "", rollback); err != nil {
		t.Fatal(err)
	}
	current, err := s.blueprintTeamView(recipient, "")
	if err != nil || len(current.Releases) != 1 || current.Releases[0].Version == original.Version ||
		current.Releases[0].Standing.Digest != original.Digest {
		t.Fatal(current, err)
	}
	after, n, err := s.loadRevenue(recipient)
	if err != nil || n != rev || !reflect.DeepEqual(before, after) || *after.Blueprint.Origin != original {
		t.Fatal("rollback changed the running monitor", after, err)
	}
}
