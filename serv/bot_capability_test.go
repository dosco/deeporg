package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestBotCapabilityAssignment(t *testing.T) {
	s, _, base := newMetricServiceWithConfig(t, func(c *Config) { c.Memory.Enabled = true })
	s.workspaceDirectory = nil
	member := func(account, id int64, role string) context.Context {
		return context.WithValue(contextWithUserRole(base, "user"), workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: id, Role: role})
	}
	admin, user, peer, foreign := member(3, 4, "admin"), member(3, 5, "member"), member(3, 6, "member"), member(4, 7, "member")
	setup := contextWithUserRole(approvalUserCtx("admin"), "admin")
	command := func(ctx context.Context, in extensionCommand, want int) extensionDirectory {
		t.Helper()
		method, path := "POST", routeAgentProfiles+"/extensions"
		if in.Action == "" {
			method = "GET"
		}
		if ctx == setup {
			path = setupExtensions
		}
		raw, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		s.serveExtensions(ctx, w, httptest.NewRequest(method, path, strings.NewReader(string(raw))), connectorHTTP)
		if w.Code != want {
			t.Fatalf("%s: got %d want %d %s", in.Action, w.Code, want, w.Body)
		}
		var d extensionDirectory
		if method == "GET" && json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatal(w.Body)
		}
		return d
	}
	find := func(ctx context.Context, name string) extensionView {
		t.Helper()
		for _, v := range command(ctx, extensionCommand{}, 200).Extensions {
			if v.Name == name {
				return v
			}
		}
		t.Fatal("missing from capability library", name)
		return extensionView{}
	}
	check := func(ctx context.Context, id string, want bool) {
		t.Helper()
		profiles, err := s.visibleProfileRows(ctx)
		if err != nil || slices.ContainsFunc(profiles, func(row map[string]any) bool { return stringMapValue(row, "id") == id }) != want {
			t.Fatal("picker", profiles, err)
		}
		if got := s.selectableProfile(ctx, id); (got == nil) != want {
			t.Fatal("selection", got)
		}
		if _, err := s.profileHomeThread(ctx, id); (err == nil) != want {
			t.Fatal("home thread", err)
		}
	}
	guidance := extensionDefinition{Kind: "instruction", Name: "Case rules", Target: "selected", Content: "Check deadlines."}
	command(admin, extensionCommand{Action: "create", Scope: "account", extensionDefinition: guidance}, 201)
	pin := find(user, guidance.Name)
	def := extensionDefinition{Kind: "bot", Bot: &botConfig{ExtensionIDs: []string{pin.ID}}, Name: "Case handler", Content: "Check the case timeline.", Target: "available"}
	command(admin, extensionCommand{Action: "create", Scope: "account", extensionDefinition: def}, 201)
	bot := find(user, def.Name)
	check(user, bot.ID, false)
	change := func(actor context.Context, v extensionView, action, target string, want int) {
		t.Helper()
		in := extensionCommand{Action: action, ID: v.ID, Version: v.Version}
		in.Target = target
		if v.Rule != nil {
			in.RuleVersion = v.Rule.Version
		}
		command(actor, in, want)
	}
	change(user, bot, "assign", "", 204)
	check(user, bot.ID, true)
	check(peer, bot.ID, false)
	check(foreign, bot.ID, false)
	reqBot := gjagent.Request{Profile: s.requestProfile(user, map[string]any{"profile": bot.ID})}
	runner := leadRunner{service: s}
	if reqBot.Profile == nil || runner.attachExtensions(user, &gjagent.Lead{Store: s.leadStore()}, &reqBot) != nil || !strings.Contains(reqBot.Profile.Instructions, guidance.Content) {
		t.Fatal("selected instruction missing", reqBot.Profile)
	}
	invalid := def
	invalid.Name, invalid.Bot = "Nested", &botConfig{ExtensionIDs: []string{bot.ID}}
	command(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: invalid}, 400)
	if s.validateExtensionPins(user, []string{bot.ID}) == nil {
		t.Fatal("bot can delegate to another bot")
	}
	if _, err := s.saveBotMemory(user, bot.ID, "Private preference"); err != nil {
		t.Fatal(err)
	}
	change(admin, find(admin, def.Name), "suspend", "", 204)
	check(user, bot.ID, false)
	if _, err := s.botMemories(user, bot.ID); err == nil {
		t.Fatal("suspended bot still recalls notes")
	}
	change(admin, find(admin, def.Name), "resume", "", 204)
	change(user, bot, "unassign", "", 204)
	check(user, bot.ID, false)
	change(admin, find(admin, def.Name), "retarget", "required", 204)
	check(user, bot.ID, true)
	check(peer, bot.ID, true)
	change(user, find(user, def.Name), "unassign", "", 403)
	if notes, err := s.botMemories(peer, bot.ID); err != nil || len(notes) != 0 {
		t.Fatal(notes, err)
	}
	if notes, err := s.botMemories(user, bot.ID); err != nil || len(notes) != 1 {
		t.Fatal(notes, err)
	}
	// A bot is never injected as instructions into the primary agent.
	r := leadRunner{service: s}
	req := gjagent.Request{}
	if err := r.attachExtensions(user, &gjagent.Lead{Store: s.leadStore()}, &req); err != nil || req.Profile != nil {
		t.Fatal(req.Profile, err)
	}
	def.Target = "default"
	def.Bot = nil
	command(setup, extensionCommand{Action: "create", Scope: "installation", extensionDefinition: def}, 201)
	check(user, bot.ID, false)
	global := find(setup, def.Name)
	check(user, global.ID, true)
	check(foreign, global.ID, true)
	change(user, find(user, def.Name), "unassign", "", 204)
	check(user, global.ID, false)
	check(peer, global.ID, true)
	rich := addProfile(t, newArtifactControlPlane(s), user, "Queues", "Check queue history.")
	v := find(user, "Queues")
	if !v.ProfileBacked || v.ID != rich["id"] || !v.Assigned {
		t.Fatal(v)
	}
	change(user, v, "unassign", "", 204)
	check(user, v.ID, false)
	change(user, v, "assign", "", 204)
	check(user, v.ID, true)

	// A published profile reserves the same normalized name in either editor.
	personal := extensionDefinition{Kind: "bot", Name: "Order checks", Target: "default", Content: "Check orders."}
	command(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: personal}, 201)
	own := find(user, personal.Name)
	check(user, own.ID, true)
	publisher := contextWithUserRole(admin, "admin")
	shared, err := newArtifactControlPlane(s).upsertAgentProfile(publisher, core.ManagedMutationRoot{
		Operation: "insert", Input: map[string]any{"name": "ORDER CHECKS", "tier": "approved", "instructions": "Check all open orders."},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	check(user, stringMapValue(shared, "id"), true)
	check(user, own.ID, false)
}

func TestBotMemorySharing(t *testing.T) {
	s := newSQLiteThreadService(t)
	s.conf().Memory.Enabled = true
	ctx := profileUserCtx("alice", "acct_1")
	store := graphLeadStore{s: s}
	cp := newArtifactControlPlane(s)
	bot := stringMapValue(addProfile(t, cp, ctx, "Finance", "Check invoices."), "id")
	other := stringMapValue(addProfile(t, cp, ctx, "Other", "Review."), "id")
	scoped := func(id string) context.Context {
		return withThreadBot(ctx, map[string]any{"profile": id}, &gjagent.ProfileInstructions{}, false)
	}
	run := context.WithValue(scoped(bot), connectorAccessKey{}, connectorWebChat)
	remember := func(c context.Context, text string) gjagent.MemoryDoc {
		t.Helper()
		doc, err := store.Remember(c, text)
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	recall := func(c context.Context, want ...string) {
		t.Helper()
		docs, err := store.RecallMemories(c, "", 10)
		if err != nil || len(docs) != len(want) {
			t.Fatalf("got %+v %v want %v", docs, err, want)
		}
		for _, doc := range docs {
			if !slices.Contains(want, doc.Content) {
				t.Fatal("unexpected memory", doc)
			}
		}
	}
	first := remember(ctx, "Pacific time")
	remember(ctx, "Personal plans")
	remember(run, "Private note")
	recall(run, "Private note")
	recall(scoped(other))
	notes, err := s.personalBotNotes(ctx)
	if err != nil || len(notes) != 2 {
		t.Fatal(notes, err)
	}
	var selection string
	for _, note := range notes {
		if note["id"] == first.ID {
			selection = stringMapValue(note, "selection")
		}
	}
	if err := s.changeBotMemory(ctx, bot, "selected", []string{"unknown"}); err == nil {
		t.Fatal("invalid selection")
	}
	if err := s.changeBotMemory(ctx, bot, "selected", []string{selection}); err != nil {
		t.Fatal(err)
	}
	recall(run, "Private note", "Pacific time")
	recall(scoped(bot), "Private note") // No web chat origin.
	recall(withRunOrigin(run, runOrigin{Origin: approvalOriginRoutine}), "Private note")
	recall(botTestContext(ctx, map[string]any{}))
	existing, err := s.internalArtifactStoreRow(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp.upsertMemory(ctx, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "Changed note"}}, existing); err != nil {
		t.Fatal(err)
	}
	recall(run, "Private note")
	if err := s.changeBotMemory(ctx, bot, "personal", nil); err != nil {
		t.Fatal(err)
	}
	recall(run, "Private note", "Changed note", "Personal plans")
	remember(run, "Another private note")
	recall(ctx, "Changed note", "Personal plans")
	recall(scoped(other))
	if rows, err := s.visibleMemoryRows(run); err != nil || len(rows) != 0 {
		t.Fatal("general memory exposed to bot tools", rows, err)
	}
	if err := s.changeBotMemory(ctx, bot, "off", nil); err != nil {
		t.Fatal(err)
	}
	recall(run)
	if _, err := store.Remember(run, "Blocked"); err == nil {
		t.Fatal("off allowed saving")
	}
	if err := s.changeBotMemory(ctx, bot, "private", nil); err != nil {
		t.Fatal(err)
	}
	recall(run, "Private note", "Another private note")
}

func TestBotMemoryBusyCommitRetriesChoice(t *testing.T) {
	s := newSQLiteThreadService(t)
	ctx := profileUserCtx("alice", "acct_1")
	bot := stringMapValue(addProfile(t, newArtifactControlPlane(s), ctx, "Dispatch", "Check orders."), "id")
	st, err := s.extensionStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.db.SetMaxOpenConns(2)
	// The first connection lets the writer insert, but holds the read
	// lock until the writer has rolled back and retried the whole change.
	reader, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback() //nolint:errcheck
	if _, err = st.choice(ctx, reader, bot); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	err = st.updateChoice(ctx, bot, func(c *botChoice) {
		attempts++
		if attempts == 2 {
			if err := reader.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
		if c.version != "" {
			t.Error("uncommitted memory choice survived rollback")
		}
		c.Mode = "off"
	})
	if err != nil || attempts != 2 {
		t.Fatalf("attempts=%d, err=%v", attempts, err)
	}
	if choice, err := st.choice(ctx, st.db, bot); err != nil || choice.Mode != "off" {
		t.Fatal(choice, err)
	}
}
