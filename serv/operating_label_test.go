package serv

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestOperatingLabelIsolation(t *testing.T) {
	s := newSQLiteThreadService(t)
	s.setMetadataDB("")
	s.conf().Memory.Enabled = true
	s.conf().Auth.Type = "jwt"
	s.conf().Auth.JWT.Secret = accountsTestSecret
	db, kind, _, _ := s.artifactDB()
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	d := &workspaceDirectory{db: db, dbType: kind, schema: schema}
	if err := d.init(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.workspaceDirectory = d
	login := func(name string) (context.Context, workspacePrincipal) {
		c := externalWorkspaceContext(t, s, map[string]any{"iss": "https://id.example", "sub": name})
		p, _, err := s.workspaceMemberships(c)
		if err != nil {
			t.Fatal(err)
		}
		return c, p
	}
	admin, a := login("admin")
	user, u := login("member")
	id, err := d.createWithDetails(admin, a, "Alpine", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.setMember(admin, id, u.id, "member", a.id); err != nil {
		t.Fatal(err)
	}
	grants, err := d.memberships(user, u)
	if err != nil || len(grants) != 1 {
		t.Fatal(err, grants)
	}
	g := grants[0]
	hs := &HttpService{}
	hs.Store(s)
	request := func(c context.Context, label, body string, want int) string {
		t.Helper()
		method, path := "GET", routeOperating
		if body != "" {
			method = "PATCH"
		}
		if label != "" {
			path += "?label_id=" + label
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		hs.operatingHTTP(nil, false).ServeHTTP(w, r.WithContext(context.WithValue(c, workspaceRequestedKey{}, id)))
		if w.Code != want {
			t.Fatalf("%s %s returned %d: %s", method, label, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	p, err := d.currentPolicy(admin, id)
	if err != nil {
		t.Fatal(err)
	}
	p.LabelRoles = []string{"user"}
	p.SourceCeiling = map[string]bool{"app": false}
	east := workspaceAccessLabel{ID: "east", Name: "East", Description: "Dawn group", Role: "user", Sources: p.SourceCeiling}
	west := workspaceAccessLabel{ID: "west", Name: "West", Description: "Dusk group", Role: "user", Sources: p.SourceCeiling}
	p.Labels = []workspaceAccessLabel{east, west}
	assign := func(label string) context.Context {
		t.Helper()
		p.Assignments = map[string]string{}
		if label != "" {
			p.Assignments[g.owner()] = label
		}
		p, err = d.savePolicy(admin, id, 0, p)
		if err != nil {
			t.Fatal(err)
		}
		return s.workspaceContext(user, u, g)
	}
	ctx := assign("east")
	request(admin, "", `{"scope":"organization","revision":0,"values":{"industry":"Community research network","business_model":"Volunteer field teams and online review"},"sections":{"teams":[{"name":"QA","description":"shared"},{"name":"HR","description":"common"}]}}`, 200)
	request(user, "", `{"scope":"personal","revision":0,"values":{"zone":"Asia/Tokyo"}}`, 200)
	edit := func(zone string) string {
		event := "Stonewell"
		if zone == "America/Toronto" {
			event = "Daybrook"
		}
		return fmt.Sprintf(`{"scope":"label","access_revision":%q,"revision":0,"values":{"zone":%q},"events":[{"name":%q,"date":"2020-01-01","repeat":"daily","kind":"Gathering"}]}`, p.Version, zone, event)
	}
	for k, v := range map[string][2]string{"east": {"Europe/Paris", "Flintcrest"}, "west": {"America/Toronto", "Violetbay"}} {
		request(admin, k, edit(v[0]), 200)
		request(admin, k, fmt.Sprintf(`{"scope":"label_profile","access_revision":%q,"revision":0,"values":{},"sections":{"teams":[{"name":"qa","description":%q}]}}`, p.Version, v[1]), 200)
	}
	request(user, "west", "", 403)
	request(user, "east", edit("UTC"), 403)
	request(user, "", edit("UTC"), 403)
	request(admin, "east", edit("UTC"), 409)
	request(admin, "missing", "", 404)
	if view := request(user, "", "", 200); strings.Contains(view, "Violetbay") || strings.Contains(view, "Dusk group") || strings.Contains(view, `"labels"`) || !strings.Contains(view, "Flintcrest") {
		t.Fatalf("member view %s", view)
	}
	if view := request(admin, "west", "", 200); strings.Contains(view, "Flintcrest") || !strings.Contains(view, "Violetbay") {
		t.Fatalf("admin preview %s", view)
	}
	var first gjagent.Request
	if err := s.ensureOperating(ctx, &first); err != nil {
		t.Fatal(err)
	}
	op := first.Operating
	worker := op.Worker()
	teams := worker.Organization.Sections["teams"]
	if worker.Label.Name != "East" || worker.Reporting.Zone != "Europe/Paris" || op.Personal["zone"] != "Asia/Tokyo" || len(worker.Personal) > 0 || len(teams) != 2 || teams[0].Description != "Flintcrest" || teams[1].Description != "common" || strings.Contains(mustMarshalString(op.Prompt()), "Flintcrest") {
		t.Fatalf("unexpected profile %+v %+v", worker, teams)
	}
	// An identical label ID on a different account must not resolve this profile.
	otherID, err := d.createWithDetails(admin, a, "Valley", "", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.currentPolicy(admin, otherID)
	if err != nil {
		t.Fatal(err)
	}
	other.SourceCeiling, other.LabelRoles, other.Labels = p.SourceCeiling, p.LabelRoles, []workspaceAccessLabel{east}
	if _, err = d.savePolicy(admin, otherID, 0, other); err != nil {
		t.Fatal(err)
	}
	target, err := d.operatingLabel(admin, workspaceMembership{ID: otherID}, east.ID)
	if err != nil || target.key == op.LabelKey {
		t.Fatal("label scope crossed accounts", err)
	}
	layers := operatingLayers{}
	if err := s.labelLayers(admin, layers, target); err != nil || layers["label_profile"].Revision != 0 {
		t.Fatal("another account inherited the profile", err)
	}

	store := newArtifactControlPlane(s)
	var hidden []string
	for _, input := range []map[string]any{
		{"kind": "saved_query", "name": "status", "content": "query { orders { id } }"},
		{"kind": "memory", "content": "Flintcrest is a private initiative."},
		{"kind": "agent_profile", "name": "Planning", "content": "Focus on Flintcrest."},
	} {
		result, e := store.upsertArtifact(ctx, core.ManagedMutationRoot{Operation: "insert", Table: artifactsRootTable, Input: input})
		if e != nil {
			t.Fatal(input["kind"], e)
		}
		key := stringMapValue(result, "id")
		raw, e := s.internalArtifactStoreRow(ctx, key)
		if e != nil || stringMapValue(raw, "label_scope") != op.LabelKey {
			t.Fatal("missing private label", input["kind"], e)
		}
		if _, exposed := result["label_scope"]; exposed {
			t.Fatal("internal scope exposed")
		}
		hidden = append(hidden, key)
	}
	checkGraph := func(c context.Context, want bool) {
		t.Helper()
		result, e := s.gj().GraphQL(c, `query { gj_artifacts(where: { kind: { eq: "memory" } }) { id content } }`, nil, nil)
		if e != nil || result == nil || len(result.Errors) != 0 {
			t.Fatal("memory graph failed", e, result)
		}
		if strings.Contains(string(result.Data), "Flintcrest") != want {
			t.Fatal("wrong label for memory graph", string(result.Data))
		}
	}
	checkGraph(ctx, true)
	bot := hidden[2]
	if _, e := s.saveBotMemory(ctx, bot, "Private Flintcrest note."); e != nil {
		t.Fatal(e)
	}
	if notes, e := s.botMemories(ctx, bot); e != nil || len(notes) != 1 {
		t.Fatal(notes, e)
	}
	oldOrg, oldTeam := organizationScope(ctx, ""), metricTeamScope(ctx, "", "team:editors")
	verifyIsolation := func(c context.Context) {
		t.Helper()
		checkGraph(c, false)
		if organizationScope(c, "") == oldOrg || metricTeamScope(c, "", "team:editors") == oldTeam {
			t.Fatal("shared metric scope")
		}
		for _, key := range hidden {
			if raw, e := s.internalArtifactStoreRow(c, key); e != nil || raw != nil {
				t.Fatal("private artifact by ID", key, e)
			}
		}
		if rows, e := store.dbArtifactRows(c); e != nil || strings.Contains(fmt.Sprint(rows), "Flintcrest") {
			t.Fatal("private artifact listed", e)
		}
		if notes, e := s.botMemories(c, bot); e == nil || len(notes) > 0 {
			t.Fatal("private bot notes visible", e)
		}
		if raw, _ := s.visibleProfileRow(c, bot); raw != nil {
			t.Fatal("private bot visible")
		}
	}
	// Seed a published term. The review and publication steps are covered
	// separately by TestBusinessDefinitionLifecycle.
	snap := s.metricCatalog(ctx)
	if snap == nil {
		t.Fatal("missing catalog")
	}
	var cardID string
	for _, card := range snap.Cards {
		if card.Kind == "table" && card.TableName == "orders" {
			cardID = card.ID
		}
	}
	if cardID == "" {
		t.Fatal("missing orders")
	}
	record := definitionRecord{Entry: gjagent.BusinessDefinition{CardID: cardID, Name: "Shipping register", Meaning: "The internal reference is Birchhaven."}, Version: "initial", Publisher: "publisher", ReviewedAt: s.operatingNow()}
	term := definitionRecord{Entry: gjagent.BusinessDefinition{Category: "Local practices", Name: "Welcome circle", Meaning: "The local name is Silverfen."}, Version: "practice", Publisher: "publisher", ReviewedAt: s.operatingNow(), Citation: "Handbook-73"}
	pending := definitionRecord{Entry: gjagent.BusinessDefinition{Category: "Local practices", Name: "Welcome circle", Meaning: "The proposed name is Unreviewedhill."}, Version: "correction", Citation: "Private-88", Author: g.owner()}
	if err := s.saveDefinitionBook(ctx, op.LabelKey, definitionBook{Published: map[string]definitionRecord{"shipping register": record, "welcome circle": term}, Pending: map[string]definitionRecord{"welcome circle": pending}}); err != nil {
		t.Fatal(err)
	}
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: "answered", Answer: "Flintcrest Birchhaven Stonewell Silverfen Handbook-73"}}
	live := os.Getenv("GJ_OPERATING_LIVE") == "1"
	if live {
		s.conf().Agent.Provider = "openai"
		s.conf().Agent.APIKeyEnv = "OPENAI_API_KEY"
		s.conf().Agent.Model = "gpt-6-luna"
	} else {
		withScriptedAgentRunner(t, runner)
	}
	setOpenOrders(t, s.dbs()["app"], 1)
	row, err := newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
		"name": "label_routine", "schedule": map[string]any{"cron": "*/5 * * * *", "timezone": "Asia/Tokyo"},
		"query":         `query { orders(where: { status: { eq: "open" } }) { count_id } }`,
		"metric":        map[string]any{"path": "orders.0.count_id", "op": "gt", "threshold": 1},
		"delivery_json": map[string]any{"kind": "agent", "prompt": "Report my access label name and the exact description of the QA team from our organization profile. Include the internal reference for Shipping register if it is defined. Name today’s gathering on the calendar. Give the local name of our Welcome circle and its supporting reference if recorded."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	watch := stringFromAny(row["id"])
	due := time.Now().UTC().Truncate(5 * time.Minute)
	fire := func(at time.Time, n, want int) {
		t.Helper()
		if _, err := db.Exec(`UPDATE "_graphjin_watches" SET next_fire_at = ? WHERE id = ?`, formatWatchFireTime(at), watch); err != nil {
			t.Fatal(err)
		}
		setOpenOrders(t, s.dbs()["app"], n)
		if sweep, err := s.sweepWatchSchedules(t.Context(), at.Add(time.Second)); err != nil || sweep.Fired != want {
			t.Fatalf("sweep %+v %v", sweep, err)
		}
		if err := s.processPendingWatchDeliveries(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	fire(due, 3, 1)
	if !live && (runner.req.Operating == nil || runner.req.Operating.LabelKey != op.LabelKey) {
		t.Fatalf("scheduled request %+v", runner.req.Operating)
	}
	thread := watchRoutineThreadID(g.owner(), watch)
	msgs, err := s.threadMessages(ctx, thread)
	if err != nil || len(msgs) != 2 {
		t.Fatal(msgs, err)
	}
	checkAnswer := func(messages []map[string]any, want, deny string) {
		t.Helper()
		if len(messages) != 2 {
			t.Fatalf("expected one visible turn, got %d", len(messages))
		}
		answer := stringMapValue(messages[1], "content")
		if !strings.Contains(answer, want) || strings.Contains(answer, deny) {
			t.Fatalf("scheduled answer %q, expected %s only", answer, want)
		}
		if live {
			t.Log(answer)
		}
	}
	checkAnswer(msgs, "Flintcrest", "Violetbay")
	checkAnswer(msgs, "Birchhaven", "Violetbay")
	checkAnswer(msgs, "Stonewell", "Daybrook")
	checkAnswer(msgs, "Silverfen", "Unreviewedhill")
	checkAnswer(msgs, "Handbook-73", "Private-88")
	if !live && runner.req.Operating.Revisions["definitions"] != 1 {
		t.Fatal("scheduled definition revision missing")
	}
	report, err := s.feedbackReport(ctx, g.owner(), stringMapValue(msgs[1], "id"))
	if err != nil || strings.Contains(mustMarshalString(report), "Flintcrest") {
		t.Fatal("feedback exported private label content", err)
	}
	oldRun := stringFromAny(msgs[1]["run_id"])
	inspect := func(c context.Context, run, want, deny string) {
		t.Helper()
		if !live {
			return
		} // The scripted runner bypasses the actual agent boundary.
		out, msg := threadGraphQL(t, s, c, fmt.Sprintf(`query { gj_thread_run(where:{thread_id:{eq:%q},id:{eq:%q}}){id execution_audit} }`, thread, run))
		if msg != "" {
			t.Fatal(msg)
		}
		rows := threadRows(t, out["gj_thread_run"])
		raw := jsonText(rows)
		if strings.Contains(raw, deny) || want != "" && (!strings.Contains(raw, want) || !strings.Contains(raw, `"context"`)) {
			t.Fatalf("unexpected run inspector for %s: %s", want, raw)
		}
	}
	inspect(ctx, oldRun, "Stonewell", "Daybrook")
	if _, err := s.runForCaller(ctx, oldRun); err != nil {
		t.Fatal(err)
	}
	stale := edit("UTC")
	var next context.Context
	// Revoke while the worker is producing its answer, including live callbacks.
	leaked := false
	req := first
	req.Observer = func(gjagent.ActionEvent) { leaked = true }
	req.OnAnswer = func(string, bool) { leaked = true }
	inFlight := agentCallerRunner{service: s, inner: runnerFunc(func(_ context.Context, req gjagent.Request) (gjagent.Response, error) {
		next = assign("west")
		req.Observer(gjagent.ActionEvent{})
		req.OnAnswer("Flintcrest", false)
		return gjagent.Response{Answer: "Flintcrest"}, nil
	})}
	if resp, err := inFlight.Run(ctx, req); err == nil || leaked || resp.Answer != "" {
		t.Fatal("worker delivered after reassignment")
	}

	verifyIsolation(next)
	inspect(next, oldRun, "", "Stonewell")
	if err := s.ensureOperating(ctx, &first); err == nil {
		t.Fatal("old grant still accepted")
	}
	request(admin, "west", stale, 409)
	if s.ensureOperating(next, &first) == nil {
		t.Fatal("reused previous label snapshot")
	}
	if _, err := s.runForCaller(next, oldRun); err == nil {
		t.Fatal("old run visible")
	}
	if msgs, err := s.threadMessages(next, thread); err != nil || len(msgs) != 0 {
		t.Fatal("old messages visible", msgs, err)
	}
	if hist, err := s.threadHistoryBefore(next, &auditInputs{}, thread, 10, threadHistoryOptions{recurring: true}); err != nil || len(hist) != 0 {
		t.Fatal("old history", hist, err)
	}
	runner.resp.Answer = "Violetbay Daybrook"
	fire(due.Add(5*time.Minute), 1, 0) // Rearm the threshold.
	fire(due.Add(10*time.Minute), 4, 1)
	second := runner.req.Operating
	msgs, err = s.threadMessages(next, thread)
	if err != nil {
		t.Fatal(err)
	}
	checkAnswer(msgs, "Violetbay", "Flintcrest")
	checkAnswer(msgs, "Violetbay", "Birchhaven")
	checkAnswer(msgs, "Daybrook", "Stonewell")
	checkAnswer(msgs, "Daybrook", "Silverfen")
	checkAnswer(msgs, "Daybrook", "Handbook-73")
	inspect(next, stringFromAny(msgs[1]["run_id"]), "Daybrook", "Stonewell")
	if !live && (second.Label.Name != "West" || second.Worker().Organization.Sections["teams"][0].Description != "Violetbay" || strings.Contains(fmt.Sprint(runner.req), "Flintcrest")) {
		t.Fatalf("stale scheduled profile %+v", second)
	}
	p.Labels = []workspaceAccessLabel{west}
	assign("")
	if view := request(user, "", "", 200); strings.Contains(view, "Violetbay") || strings.Contains(view, "Flintcrest") || strings.Contains(view, "Dusk group") {
		t.Fatal(view)
	}
	p.Labels = []workspaceAccessLabel{east, west}
	fresh := assign("east")
	verifyIsolation(fresh)
	var newReq gjagent.Request
	if err := s.ensureOperating(fresh, &newReq); err != nil || newReq.Operating.LabelKey == op.LabelKey || strings.Contains(mustMarshalString(newReq.Operating), "Flintcrest") {
		t.Fatalf("recreated label inherited data %+v %v", newReq.Operating, err)
	}
}

func TestLabelProfileSharedThread(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	target, err := activeLabel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.svc.saveOperating(context.WithValue(ctx, labelTargetKey{}, target), "label_profile", operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{"customers": "Flintcrest"}}}); err != nil {
		t.Fatal(err)
	}
	f.plainTurn(t, "Who do we serve?", "Flintcrest")
	path := f.invite(t, 2)
	if w := shareRequest(f.api, f.reader, path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Flintcrest") {
		t.Fatal(w.Code, w.Body.String())
	}
	d := f.svc.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: p.SourceCeiling})
	p.Assignments[f.member.owner()] = "other"
	if _, err = d.savePolicy(t.Context(), f.member.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	if w := shareRequest(f.api, f.reader, path, ""); w.Code == 200 || strings.Contains(w.Body.String(), "Flintcrest") {
		t.Fatal(w.Code, w.Body.String())
	}
	version := f.action(t, threadShareChange{}, 200)["version"].(string)
	for _, action := range []string{"preview", "analyze"} {
		f.action(t, threadShareChange{Action: action, Recipient: f.member.owner(), Through: 2, Version: version}, 422)
	}
}
