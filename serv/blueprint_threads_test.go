package serv

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestBlueprintConversationReport(t *testing.T) {
	s, _, billing, cfg := revenueFixture(t, "bills")
	// Shared reads require a fixed role that can be rechecked offline.
	d := s.workspaceDirectory
	account := billing.Value(workspaceContextKey{}).(workspaceMembership).ID
	policy, err := d.currentPolicy(billing, account)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels[0].Role = "user"
	if _, err = d.savePolicy(billing, account, 0, policy); err != nil {
		t.Fatal(err)
	}
	if !s.sharingEnabled() {
		if err := s.accounts.store.insert(t.Context(), storedConfigKind, storedConfigID, "", map[string]any{"test": true}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		s.conf().SetStoreVersion("0")
	}
	s.conf().Core.Identity.GroupClaims = []string{"departments"}
	orgTeamDefault(t, s, "Finance", "count bills where status = open")
	orgTeamDefault(t, s, "Sales", "count bills where status = open")
	publishOrganization(t, s)
	peer := scopedMetricMember(t, s, "other", "org")
	owner := scopedMetricMember(t, s, "billing", "org")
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

	m := blueprintMapping{Name: lesson.Name, Release: digest, Profile: "default", Skill: cfg.Billing.Skill, Maximum: 1, Publication: blueprintPublicationID(sources[0].publication)}
	preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.runBlueprint(owner, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.currentTaskPin(owner, workspaceScope(owner).membership, workAccountID(owner), saved.Task, cfg.Billing.Profile); err == nil {
		t.Fatal("another bot claimed this Blueprint")
	}
	if _, err = s.currentTaskPin(owner, workspaceScope(owner).membership, workAccountID(owner), saved.Task, participantBotID(owner, "default")); err != nil {
		t.Fatal(err)
	}
	w := reportMonitor(saved.Task)
	setup := standingMapping{Zone: "UTC", Watch: cfg.Watch, Mode: "draft", Count: standingCountRule{Direction: "above", Threshold: 1, Recovery: 0, Checks: 1}}
	now := time.Now().UTC()
	command := func(c blueprintCommand) standingView {
		t.Helper()
		v, err := s.standingCommand(owner, w, c, now, time.Time{})
		if err != nil {
			t.Fatal(c.Action, err)
		}
		return v
	}
	c := blueprintCommand{Action: "preview", Monitor: &setup}
	pv := command(c)
	c.Action, c.Review = "activate", pv.Review
	v := command(c)
	bot := primaryBotID(workAccountID(owner), workspaceScope(owner).membership)
	other := s.ownerContext(owner, workspaceScope(peer).membership, accountRoleUser, workAccountID(owner))
	if !s.collaborationParticipant(owner, other) || !s.canReadReportMetric(other, m.Publication) {
		t.Fatalf("peer scope: collaboration %v, published count %v", s.collaborationParticipant(owner, other), s.canReadReportMetric(other, m.Publication))
	}
	connect := func(title string) conversationView {
		t.Helper()
		room, err := s.createConversation(owner, title, []string{workspaceScope(peer).membership})
		if err != nil {
			t.Fatal(err)
		}
		missing := blueprintCommand{Action: "link", Expected: v.Revision, Destination: &reportDestination{room.ID, room.Version}}
		if _, err := s.standingCommand(owner, w, missing, now, time.Time{}); err != errReportAudience {
			t.Fatal("missing participant", err)
		}
		room = joinConversationBot(t, s, owner, room, bot)
		cmd := blueprintCommand{Action: "link", Expected: v.Revision, Destination: &reportDestination{room.ID, room.Version}}
		if _, err := s.standingCommand(peer, w, cmd, now, time.Time{}); err == nil {
			t.Fatal("peer linked another person's report")
		}
		v = command(cmd)
		if _, err := s.standingCommand(owner, w, cmd, now, time.Time{}); err == nil {
			t.Fatal("stale link replayed")
		}
		return room
	}
	a, b := connect("Finance"), connect("Sales")
	// A stale worker cannot append even if it can still read the metric.
	prior, revision, err := s.loadStanding(owner, w)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.standingInput(owner, w, prior, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, recorder := s.countAudit(owner, prior)
	if _, err = s.readStanding(ctx, w, prior, in, now); err != nil {
		t.Fatal(err)
	}
	check := func(room conversationView, want int) {
		t.Helper()
		r, err := s.readConversation(peer, room.ID, -1, 0, "", -1)
		if err != nil || len(r.Messages) != want {
			t.Fatal(room.Title, r.Messages, err)
		}
		for _, msg := range r.Messages {
			if msg.BotID != bot || msg.Content != sources[0].publication.Rule.Name+" · 2" {
				t.Fatal(msg)
			}
		}
	}
	check(a, 0)
	command(blueprintCommand{Action: "check", Expected: v.Revision})
	if err := s.saveCountAndPosts(owner, w, prior, revision, in, recorder); err == nil {
		t.Fatal("stale check committed")
	}
	check(a, 1)
	check(b, 1)
	if err := s.changeConversationBot(owner, b.ID, conversationBotChange{Version: b.Version, Bot: bot, Action: "pause"}); err != nil {
		t.Fatal(err)
	}
	tick := reportWatchTick(t, s, owner, cfg.Watch, saved.Task)
	tick()
	check(a, 2)
	check(b, 1)
	for _, user := range []context.Context{owner, peer} {
		notices, err := s.listNotifications(user, false, 20, "")
		if err != nil || strings.Contains(jsonText(notices), "could not be shared") != (user == owner) {
			t.Fatal("delivery notice audience", notices, err)
		}
	}
	options, err := s.standingOptions(owner, w)
	if err != nil {
		t.Fatal(err)
	}
	rooms := options["rooms"].([]reportRoom)
	if len(rooms) != 1 || !rooms[0].Linked || rooms[0].Room != a.ID {
		t.Fatal("stale audience retained", rooms)
	}
	v = options["monitor"].(standingView)
	command(blueprintCommand{Action: "unlink", Expected: v.Revision, Destination: &reportDestination{a.ID, a.Version}})
	tick()
	check(a, 2)
}
