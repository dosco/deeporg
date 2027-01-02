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

func installedReport(t *testing.T, s *graphjinService, owner context.Context, name string, maximum int) blueprintFile {
	t.Helper()
	f, err := makeBlueprintFile("ticket-backlog", name, maximum)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.saveBlueprintDraft(owner, "", blueprintDraft{File: f, Imported: true}); err != nil {
		t.Fatal(err)
	}
	return f
}

func reviewRelease(t *testing.T, s *graphjinService, owner context.Context, cmd blueprintCommand) blueprintCommand {
	t.Helper()
	cmd.Action = "compare"
	result, err := s.changeBlueprint(owner, "", cmd)
	if err != nil || result.Review == "" || result.Applied {
		t.Fatal(result, err)
	}
	cmd.Action, cmd.Review = "apply", result.Review
	return cmd
}

func applyRelease(t *testing.T, s *graphjinService, owner context.Context, cmd blueprintCommand) blueprintComparison {
	t.Helper()
	result, err := s.changeBlueprint(owner, "", reviewRelease(t, s, owner, cmd))
	if err != nil || !result.Applied {
		t.Fatal(result, err)
	}
	return result
}

func TestBlueprintReleaseLifecycle(t *testing.T) {
	s := blueprintInstallation(t, `CREATE TABLE tickets(id INTEGER PRIMARY KEY,status TEXT); INSERT INTO tickets VALUES(1,'open'),(2,'closed');`)
	owner := metricMember("owner", "org", "Finance")
	published := orgTeamDefault(t, s, "Finance", "count tickets where status = open")
	f := installedReport(t, s, owner, "open-work", 3)
	m := blueprintBot(t, s, owner)
	pubs, err := s.blueprintPublications(owner, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(err)
	}
	m.Publication, m.Name, m.Release, m.Maximum = blueprintPublicationID(pubs[0]), f.Blueprint.Name, f.Digest, 0
	preview := blueprintCommand{Action: "preview", Mapping: m}
	r, err := s.runBlueprint(owner, "", preview)
	if err != nil {
		t.Fatal(err)
	}
	save := blueprintCommand{Action: "activate", Mapping: m, Review: r.Review}
	job, err := s.runBlueprint(owner, "", save)
	if err != nil || job.Passed {
		t.Fatal(job, err)
	}
	run := blueprintCommand{Action: "run", Task: job.Task}
	update, _ := makeBlueprintFile(f.Template, m.Name, 9)
	cmd := reviewRelease(t, s, owner, blueprintCommand{Name: m.Name, File: update.text(), Change: &blueprintChange{Operation: "update"}})
	if _, err = s.changeBlueprint(owner, "other", cmd); err == nil {
		t.Fatal("cross namespace")
	}
	if _, err = s.changeBlueprint(metricMember("peer", "org", "Finance"), "", cmd); err == nil {
		t.Fatal("cross owner")
	}
	bad := cmd
	bad.File = f.text()
	if _, err = s.changeBlueprint(owner, "", bad); err == nil {
		t.Fatal("swapped file")
	}
	if _, digest, ok := s.localBlueprint(owner, "", m.Name); !ok || digest != f.Digest {
		t.Fatal("preview changed head")
	}
	if _, err = s.changeBlueprint(owner, "", cmd); err != nil {
		t.Fatal(err)
	}
	// Lost response after the CAS. Re-open the store and replay the exact request.
	db, kind, _, _ := s.artifactDB()
	st := newSQLAuthStore(db, kind, s.conf().Core.EffectiveArtifactsConfig().Schema)
	s.accounts = &accountService{store: st}
	if retry, err := s.changeBlueprint(owner, "", cmd); err != nil || !retry.Applied || retry.Digest != update.Digest {
		t.Fatal(retry, err)
	}
	lib, _ := s.blueprintLibrary(owner, "")
	d, _ := lib.find(m.Name)
	if len(d.History) != 1 || d.History[0].Digest != f.Digest {
		t.Fatal(d)
	}
	if _, err = s.runBlueprint(owner, "", preview); err == nil {
		t.Fatal("new job on historical release")
	}
	if replay, err := s.runBlueprint(owner, "", run); err != nil || replay.Task != job.Task || replay.Passed {
		t.Fatal("local mapping changed", replay, err)
	}
	reuse := blueprintCommand{Action: "reuse", Name: m.Name, Task: job.Task, Expected: update.Digest}
	copied, e := s.runBlueprint(owner, "", reuse)
	expected := m
	expected.Release = update.Digest
	if e != nil || copied.Reused == nil || *copied.Reused != expected || copied.Review == "" || copied.Task != "" {
		t.Fatal("reuse", copied, e)
	}
	newJob := preview
	newJob.Mapping.Release = update.Digest
	if _, err = s.runBlueprint(owner, "", newJob); err != nil {
		t.Fatal(err)
	}
	applyRelease(t, s, owner, blueprintCommand{Name: m.Name, Change: &blueprintChange{Operation: "rollback", Revision: 1}})
	if _, err := s.changeBlueprint(owner, "", blueprintCommand{Action: "compare", Name: m.Name, Change: &blueprintChange{Operation: "rollback", Revision: 1}}); err == nil {
		t.Fatal("same rollback would consume history space")
	}
	if _, err = s.runBlueprint(owner, "", save); err == nil {
		t.Fatal("rollback revived a stale preview")
	}
	if _, err = s.changeBlueprint(owner, "", cmd); err == nil {
		t.Fatal("old review overwrote rollback")
	}
	if _, digest, ok := s.localBlueprint(owner, "", m.Name); !ok || digest != f.Digest {
		t.Fatal(digest)
	}
	applyRelease(t, s, owner, blueprintCommand{Name: m.Name, Change: &blueprintChange{Operation: "retire"}})
	if _, err = s.runBlueprint(owner, "", run); err == nil {
		t.Fatal("retired job ran")
	}
	if _, err = s.saveBlueprintDraft(owner, "", blueprintDraft{File: f, Imported: true}); err == nil {
		t.Fatal("import reactivated a retired release")
	}
	if row, err := s.internalTaskStoreRow(owner, job.Task); err != nil || row == nil {
		t.Fatal(err)
	}
	if bot, _, _ := s.blueprintActor(owner, m.Profile, m.Skill); bot == nil {
		t.Fatal("shared skill removed")
	}
	applyRelease(t, s, owner, blueprintCommand{Name: m.Name, Change: &blueprintChange{Operation: "restore"}})
	if _, err = s.runBlueprint(owner, "", run); err != nil {
		t.Fatal(err)
	}
	publicationStep(t, s, orgPublisher(t, s, "Finance"), "Finance", "unpublish", published["id"], published["version"])
	if _, err = s.runBlueprint(owner, "", run); err == nil {
		t.Fatal("revoked metric used")
	}
	for table, want := range map[string]int{"tasks": 1, "messages": 3, "watches": 0} {
		rows, e := s.internalStoreAllRows(owner, s.storeQuery(table, "id"))
		if e != nil || len(rows) != want {
			t.Fatal(table, len(rows), e)
		}
	}
}

func TestBlueprintReleaseFork(t *testing.T) {
	s := blueprintInstallation(t, "")
	owner := contextWithUserRole(metricMember("author", "org", "Finance"), "admin")
	f := installedReport(t, s, owner, "open-work", 3)
	fork := blueprintCommand{Name: f.Blueprint.Name, Change: &blueprintChange{Operation: "fork", Fork: "my-work"}}
	result := applyRelease(t, s, owner, fork)
	if result.Name != "my-work" {
		t.Fatal(result)
	}
	lib, _ := s.blueprintLibrary(owner, "")
	d, _ := lib.find(result.Name)
	if d.Parent != fork.Name || d.ForkedFrom != f.Digest || d.File.Maximum != 3 {
		t.Fatal(d)
	}
	if _, err := s.blueprintTransfer(owner, "", blueprintCommand{Action: "review", Name: result.Name}); !errors.Is(err, errBlueprintExport) {
		t.Fatal("fork escaped", err)
	}
	n := 5
	applyRelease(t, s, owner, blueprintCommand{Name: result.Name, Maximum: &n, Change: &blueprintChange{Operation: "customize"}})
	incompatible, _ := makeBlueprintFile("overdue-invoices", fork.Name, 7)
	update := blueprintCommand{Action: "compare", Name: fork.Name, File: incompatible.text(), Change: &blueprintChange{Operation: "update"}}
	if _, err := s.changeBlueprint(owner, "", update); !errors.Is(err, errBlueprintContract) {
		t.Fatal(err)
	}
	next, _ := makeBlueprintFile(f.Template, fork.Name, 7)
	update.File = next.text()
	applyRelease(t, s, owner, update)
	sync := blueprintCommand{Action: "compare", Name: result.Name, Change: &blueprintChange{Operation: "sync"}}
	conflict, err := s.changeBlueprint(owner, "", sync)
	if err != nil || !conflict.Conflict || conflict.Review != "" || conflict.Current != 5 || *conflict.Incoming != 7 || *conflict.Base != 3 {
		t.Fatal(conflict, err)
	}
	sync.Action = "apply"
	if _, err := s.changeBlueprint(owner, "", sync); err == nil {
		t.Fatal("implicit resolution")
	}
	sync.Change.Resolution = "local"
	keep := reviewRelease(t, s, owner, sync)
	sync.Change.Resolution = "incoming"
	if _, err := s.changeBlueprint(owner, "", keep); err == nil {
		t.Fatal("swapped choice")
	}
	sync.Change.Resolution = "local"
	if v := applyRelease(t, s, owner, sync); v.Proposed != 5 {
		t.Fatal(v)
	}
	next, _ = makeBlueprintFile(f.Template, fork.Name, 8)
	update.File = next.text()
	applyRelease(t, s, owner, update)
	sync.Change.Resolution = "incoming"
	if v := applyRelease(t, s, owner, sync); v.Proposed != 8 {
		t.Fatal(v)
	}
}

func TestBlueprintReleaseWithActiveMonitor(t *testing.T) {
	s, db, owner, m := revenueFixture(t, "bills")
	revenueSQL(t, db, "UPDATE bills SET currency='USD',due_date='2000-01-01'")
	mon := revenueActivate(t, s, owner, m, time.Now().UTC())
	testPendingRelease(t, s, owner)
	state, _, err := s.loadRevenue(owner)
	if err != nil || state.Case != mon.Case || state.Mapping != m || !state.Active {
		t.Fatal(state, err)
	}
}

func testPendingRelease(t *testing.T, s *graphjinService, owner context.Context) {
	t.Helper()
	f := installedReport(t, s, owner, "billing-check", 1)
	h := &HttpService{}
	h.Store(s)
	post := func(cmd blueprintCommand, want int) blueprintComparison {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(cmd))).WithContext(owner)
		h.apiV1AgentProfiles("").ServeHTTP(w, req)
		var r blueprintComparison
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return r
	}
	change := blueprintCommand{Action: "compare", Name: f.Blueprint.Name, Change: &blueprintChange{Operation: "retire"}}
	r := post(change, 200)
	change.Action = "apply"
	post(change, 409)
	change.Review = r.Review
	if !post(change, 200).Applied {
		t.Fatal("not retired")
	}
}
func TestBlueprintReleaseCompetingChanges(t *testing.T) {
	s := blueprintInstallation(t, "")
	owner := metricMember("owner", "org", "Finance")
	f := installedReport(t, s, owner, "open-work", 1)
	change := func(n int) blueprintCommand {
		return reviewRelease(t, s, owner, blueprintCommand{Name: f.Blueprint.Name, Maximum: &n, Change: &blueprintChange{Operation: "customize"}})
	}
	left, right := change(2), change(3)
	done := make(chan error, 2)
	for _, c := range []blueprintCommand{left, right} {
		go func() { _, err := s.changeBlueprint(owner, "", c); done <- err }()
	}
	a, b := <-done, <-done
	if (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	lib, err := s.blueprintLibrary(owner, "")
	d, ok := lib.find(f.Blueprint.Name)
	if err != nil || !ok || len(d.History) != 1 || d.History[0].Digest != f.Digest || d.Base == nil || *d.Base != 1 {
		t.Fatal("torn update", d, err)
	}
	next, _ := makeBlueprintFile(f.Template, f.Blueprint.Name, 7)
	check := blueprintCommand{Action: "compare", Name: f.Blueprint.Name, File: next.text(), Change: &blueprintChange{Operation: "update"}}
	v, e := s.changeBlueprint(owner, "", check)
	if e != nil || !v.Conflict || v.Review != "" {
		t.Fatal("lost customization", v, e)
	}
}
