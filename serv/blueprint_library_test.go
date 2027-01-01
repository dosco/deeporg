package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func blueprintInstallation(t *testing.T, schema string) *graphjinService {
	t.Helper()
	s, _, _ := newMetricFixture(t, workMetricConfig, schema)
	db, kind, _, _ := s.artifactDB()
	st, err := initSQLAuthStore(t.Context(), db, kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	return s
}

func TestBlueprintFileExchange(t *testing.T) {
	runner := &scriptedAgentRunner{}
	withScriptedAgentRunner(t, runner)
	author := contextWithUserRole(metricMember("alice-private", "org", "Finance"), "admin")
	source := blueprintInstallation(t, `CREATE TABLE receivables(id INTEGER PRIMARY KEY, payable DATE, state TEXT);
 INSERT INTO receivables VALUES (83,'2026-01-01','outstanding'),(97,'2026-01-10','settled');`)
	orgTeamDefault(t, source, "Finance", "count receivables where state = outstanding")
	bind := func(s *graphjinService, ctx context.Context, name, release, date string) blueprintMapping {
		t.Helper()
		m := blueprintBot(t, s, ctx)
		pubs, err := s.blueprintPublications(ctx, "")
		if err != nil || len(pubs) != 1 {
			t.Fatal(pubs, err)
		}
		m.Publication = blueprintPublicationID(pubs[0])
		m.Name, m.Release, m.Before, m.Date = name, release, "2026-02-04", date
		return m
	}
	m := bind(source, author, "overdue-invoices", "", "payable")
	preview, err := source.runBlueprint(author, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil || preview.Value != "1" {
		t.Fatal(preview, err)
	}
	saved, err := source.runBlueprint(author, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	lesson := blueprintCommand{Action: "teach", Name: "collections-check", Task: saved.Task, Expected: "999", Maximum: &zero}
	if _, err := source.blueprintTransfer(author, "", lesson); !errors.Is(err, errBlueprintLesson) {
		t.Fatal("accepted wrong example", err)
	}
	lesson.Expected = "1"
	trial, err := source.blueprintTransfer(author, "", lesson)
	if err != nil || trial.Passed || trial.Review == "" {
		t.Fatal(trial, err)
	}
	lesson.Action, lesson.Review = "save", trial.Review
	changed := lesson
	changed.Name = "another-name"
	if _, err := source.blueprintTransfer(author, "", changed); err == nil {
		t.Fatal("changed lesson saved")
	}
	if _, err := source.blueprintTransfer(author, "", lesson); err != nil {
		t.Fatal(err)
	}
	export := blueprintCommand{Action: "export", Name: lesson.Name}
	if _, err := source.blueprintTransfer(author, "", export); err == nil {
		t.Fatal("exported without review")
	}
	export.Action = "review"
	review, err := source.blueprintTransfer(author, "", export)
	if err != nil {
		t.Fatal(err)
	}
	export.Action, export.Review = "export", review.Review
	release, err := source.blueprintTransfer(author, "", export)
	if err != nil || review.File != release.File {
		t.Fatal(err)
	}
	for _, private := range []string{"alice-private", "receivables", "payable", "outstanding", "Finance", "MRR", "2026-", "Check records", m.Skill, m.Profile, m.Publication, saved.Thread, saved.Task, preview.Review, "Clerk", "Never include"} {
		if strings.Contains(release.File, private) {
			t.Fatalf("leaked %q", private)
		}
	}
	file, err := inspectBlueprintFile([]byte(release.File))
	if err != nil || file.Maximum != 0 || file.rehearse() != nil {
		t.Fatal(err)
	}
	target := blueprintInstallation(t, `CREATE TABLE bills(id INTEGER PRIMARY KEY, deadline DATE, status TEXT);
 INSERT INTO bills VALUES(1,'2026-02-01','open'),(2,'2026-02-03','open'),(3,'2026-02-04','open'),(4,'2026-01-22','paid');`)
	owner := metricMember("bob-private", "org", "Finance")
	h := &HttpService{}
	h.Store(target)
	post := func(cmd blueprintCommand, want int) blueprintTransferResult {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(cmd))).WithContext(owner)
		h.apiV1AgentProfiles("").ServeHTTP(w, req)
		var result blueprintTransferResult
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	noWork := func() {
		t.Helper()
		for _, table := range []string{"tasks", "threads", "messages"} {
			rows, err := target.internalStoreAllRows(owner, target.storeQuery(table, "id"))
			if err != nil || len(rows) != 0 {
				t.Fatal("unexpected work", table, rows, err)
			}
		}
	}
	install := blueprintCommand{Action: "inspect", File: release.File}
	inspected := post(install, 200)
	if inspected.Review == "" || inspected.File != release.File {
		t.Fatal(inspected)
	}
	if lib, err := target.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 0 {
		t.Fatal("inspection saved a draft", err)
	}
	install.Action = "install"
	post(install, 409)
	foreign, err := source.blueprintTransfer(owner, "", blueprintCommand{Action: "inspect", File: release.File})
	if err != nil || foreign.Review == "" {
		t.Fatal(err)
	}
	install.Review = foreign.Review
	post(install, 409)
	noWork()
	install.Review = inspected.Review
	if post(install, 200).Existing || !post(install, 200).Existing {
		t.Fatal("duplicate installation")
	}
	conflict, err := makeBlueprintFile(file.Template, file.Blueprint.Name, 5)
	if err != nil {
		t.Fatal(err)
	}
	clash := blueprintCommand{Action: "inspect", File: conflict.text()}
	check := post(clash, 200)
	clash.Action, clash.Review = "install", check.Review
	post(clash, 409)
	if _, err := target.blueprintTransfer(owner, "", export); !errors.Is(err, errBlueprintExport) {
		t.Fatal(err)
	}
	for _, other := range []context.Context{metricMember("bob-private", "other", "Finance"), metricMember("eve", "org", "Finance")} {
		if _, _, ok := target.localBlueprint(other, "", lesson.Name); ok {
			t.Fatal("draft escaped owner scope")
		}
	}
	if _, err := target.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m}); err == nil {
		t.Fatal("sender binding used on recipient")
	}
	if _, _, ok := target.localBlueprint(owner, "", lesson.Name); !ok {
		t.Fatal("draft missing")
	}
	noWork()
	orgTeamDefault(t, target, "Finance", "count bills where status = open")
	local := bind(target, owner, lesson.Name, file.Digest, "deadline")
	local.Maximum = file.Maximum
	invalid := local
	invalid.Release = ""
	if _, err := target.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: invalid}); err == nil {
		t.Fatal("unpinned file ran")
	}
	result, err := target.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: local})
	if err != nil || result.Value != "2" || result.Passed {
		t.Fatal(result, err)
	}
	activate := blueprintCommand{Action: "activate", Mapping: local, Review: result.Review}
	target.conf().Core.Tasks.SnapshotMaxBytes = 1
	if _, err := target.runBlueprint(owner, "", activate); err == nil {
		t.Fatal("expected snapshot limit")
	}
	noWork()
	target.conf().Core.Tasks.SnapshotMaxBytes = 32768
	done, err := target.runBlueprint(owner, "", activate)
	if err != nil || done.Value != "2" || done.Thread == "" || done.Task == "" {
		t.Fatal(done, err)
	}
	if _, err := target.runBlueprint(owner, "", blueprintCommand{Action: "run", Task: done.Task}); err != nil || runner.ctx != nil {
		t.Fatal(err, runner.ctx)
	}
}

func TestBlueprintFileRejectsChanges(t *testing.T) {
	for _, b := range blueprintCatalog {
		f, err := makeBlueprintFile(b.Name, "my-report", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inspectBlueprintFile([]byte(f.text())); err != nil {
			t.Fatal(err)
		}
		for _, input := range []string{
			strings.Replace(f.text(), `"maximum": 0`, `"maximum": 1`, 1),
			strings.Replace(f.text(), `"digest":`, `"digest":"hidden","digest":`, 1),
			strings.Replace(f.text(), `"dependencies":`, `"credential":"secret","dependencies":`, 1),
			strings.Replace(f.text(), `"passed": true`, `"passed": false`, 1),
			strings.Replace(f.text(), "skill/", "unknown/", 1),
			strings.Replace(f.text(), b.Role.Skill, "another-skill", 1),
			strings.Repeat(" ", maxBlueprintBytes) + f.text(),
		} {
			if _, err := inspectBlueprintFile([]byte(input)); err == nil {
				t.Fatal("altered file accepted")
			}
		}
	}
}

func TestBlueprintOwnerReviewAndConcurrentActivation(t *testing.T) {
	s := blueprintInstallation(t, `CREATE TABLE tickets(id INTEGER PRIMARY KEY,status TEXT);
    INSERT INTO tickets VALUES (1,'open'),(2,'closed');`)
	owner := metricMember("agent-owner", "org", "Finance")
	orgTeamDefault(t, s, "Finance", "count tickets where status = open")
	m := blueprintBot(t, s, owner)
	pubs, err := s.blueprintPublications(owner, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	m.Name, m.Publication = "ticket-backlog", blueprintPublicationID(pubs[0])
	p, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil {
		t.Fatal(err)
	}
	cmd := blueprintCommand{Action: "activate", Mapping: m, Review: p.Review}
	type result struct {
		report blueprintReport
		err    error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() { r, err := s.runBlueprint(owner, "", cmd); results <- result{r, err} }()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.report.Task != second.report.Task || first.report.Existing == second.report.Existing {
		t.Fatal(first, second)
	}
	rows, err := s.internalStoreAllRows(owner, s.storeQuery("messages", "id"))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	max := 0
	lesson := blueprintCommand{Action: "teach", Name: "support-load", Task: first.report.Task, Expected: "1", Maximum: &max}
	trial, err := s.blueprintTransfer(owner, "", lesson)
	if err != nil || trial.File != "" {
		t.Fatal(trial, err)
	}
	lesson.Action, lesson.Review = "save", trial.Review
	if _, err = s.blueprintTransfer(owner, "", lesson); err != nil {
		t.Fatal(err)
	}
	if _, err = s.blueprintTransfer(owner, "", blueprintCommand{Action: "review", Name: lesson.Name}); !errors.Is(err, errBlueprintExport) {
		t.Fatal("ordinary owner exported a draft", err)
	}
	f, err := makeBlueprintFile("ticket-backlog", "second-draft", 3)
	if err != nil {
		t.Fatal(err)
	}
	inspect, err := s.blueprintTransfer(owner, "", blueprintCommand{Action: "inspect", File: f.text()})
	if err != nil {
		t.Fatal(err)
	}
	install := blueprintCommand{Action: "install", File: f.text(), Review: inspect.Review}
	if _, err = s.blueprintTransfer(owner, "different", install); err == nil {
		t.Fatal("inspection crossed namespaces")
	}
	if _, err = s.blueprintTransfer(owner, "", install); err != nil {
		t.Fatal(err)
	}
	lib, err := s.blueprintLibrary(owner, "")
	if err != nil || len(lib.Drafts) != 2 {
		t.Fatal(lib, err)
	}
}
