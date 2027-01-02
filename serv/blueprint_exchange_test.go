package serv

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func exchangeCall(t *testing.T, s *graphjinService, ctx context.Context, cmd exchangeCommand, want int) exchangeResult {
	t.Helper()
	h := &HttpService{}
	h.Store(s)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints?view=exchange", strings.NewReader(mustMarshalString(cmd))).WithContext(ctx)
	h.apiV1AgentProfiles("").ServeHTTP(w, req)
	var result exchangeResult
	if w.Code != want || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatal(cmd.Action, w.Code, w.Body.String())
	}
	return result
}

func exchangeConfirm(t *testing.T, s *graphjinService, ctx context.Context, cmd exchangeCommand) exchangeResult {
	t.Helper()
	v := exchangeCall(t, s, ctx, cmd, 200)
	if v.Applied || v.Review == "" || v.File != "" {
		t.Fatal("unexpected effect during preview", cmd.Action)
	}
	cmd.Review = v.Review
	v = exchangeCall(t, s, ctx, cmd, 200)
	if !v.Applied {
		t.Fatal("missing confirmation", cmd.Action)
	}
	return v
}

func TestBlueprintExchangeThreeInstallations(t *testing.T) {
	source := blueprintInstallation(t, "")
	source.conf().storeSealKey = "source-install-secret"
	curator := blueprintInstallation(t, "")
	target := blueprintInstallation(t, `CREATE TABLE tickets(id INTEGER PRIMARY KEY,status TEXT); INSERT INTO tickets VALUES(1,'open'),(2,'open'),(3,'closed');`)
	author := contextWithUserRole(metricMember("author-private", "author-account", "Finance"), "admin")
	admin := contextWithUserRole(metricMember("operator", "org", "Finance"), "admin")
	member := metricMember("adopter-private", "org", "Finance")
	f, e := makeBlueprintFile("ticket-backlog", "support-check", 3)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := source.saveBlueprintDraft(author, "", blueprintDraft{File: f}); e != nil {
		t.Fatal(e)
	}
	pub := exchangeCommand{Action: "publish", Name: f.Blueprint.Name, Publisher: "northwind"}
	exchangeCall(t, source, member, pub, 403)
	rawReview, e := source.blueprintTransfer(author, "", blueprintCommand{Name: pub.Name, Action: "review"})
	if e != nil {
		t.Fatal(e)
	}
	pub.Review = rawReview.Review
	exchangeCall(t, source, author, pub, 409)
	pub.Review = ""
	p := exchangeCall(t, source, author, pub, 200)
	if p.Release.Signature != "" || p.File != "" {
		t.Fatal("preview is externally usable")
	}
	key := p.Release.Key
	signed := exchangeConfirm(t, source, author, pub)
	if signed.Release.Version != 1 || signed.Release.Key != key || signed.Release.Signature == "" {
		t.Fatal("unsigned")
	}
	for _, str := range []string{"author-private", "author-account", "Finance", "operator", "adopter-private", "source-install-secret", "ticket_id", "owner_id", "reporter", "usage", "approval", "task:"} {
		if strings.Contains(signed.File, str) {
			t.Fatal("private data exported", str)
		}
	}
	id := signed.Release.origin().ID
	curate := exchangeCommand{Action: "curate", File: signed.File, Publisher: pub.Publisher}
	exchangeCall(t, curator, admin, curate, 409)
	curate.Key = strings.Repeat("a", 64)
	exchangeCall(t, curator, admin, curate, 409)
	curate.Key = key
	exchangeCall(t, curator, member, curate, 403)
	exchangeConfirm(t, curator, admin, curate)
	relay := exchangeCall(t, curator, admin, exchangeCommand{Action: "download", ID: id}, 200)
	if relay.File != signed.File {
		t.Fatal("curator changed the original file")
	}
	curate.File = relay.File
	exchangeConfirm(t, target, admin, curate)
	exchangeCall(t, target, admin, curate, 409)
	h := &HttpService{}
	h.Store(target)
	w := httptest.NewRecorder()
	h.apiV1AgentProfiles("").ServeHTTP(w, httptest.NewRequest("GET", routeAgentProfiles+"/blueprints?view=exchange", nil).WithContext(member))
	if w.Code != 200 || !strings.Contains(w.Body.String(), id) || strings.Contains(w.Body.String(), "operator") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal(w.Code, w.Body.String())
	}
	inspect := exchangeCommand{Action: "inspect", ID: id}
	trial := exchangeCall(t, target, member, inspect, 200)
	if trial.Release.Report.rehearse() != nil || len(trial.Release.Report.Examples) != 3 {
		t.Fatal("rehearsal")
	}
	adopt := exchangeCommand{Action: "adopt", ID: id, Review: trial.Review}
	exchangeCall(t, target, admin, adopt, 409)
	exchangeCall(t, target, member, adopt, 200)
	for _, table := range []string{"tasks", "watches", "messages", "approvals"} {
		rows, err := target.internalStoreAllRows(member, target.storeQuery(table, "id"))
		if err != nil || len(rows) != 0 {
			t.Fatal("remote activation", table, err)
		}
	}
	orgTeamDefault(t, target, "Finance", "count tickets where status = open")
	m := blueprintBot(t, target, member)
	pubs, err := target.blueprintPublications(member, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(err)
	}
	m.Name, m.Publication, m.Release = pub.Name, blueprintPublicationID(pubs[0]), f.Digest
	tried, err := target.runBlueprint(member, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil || tried.Value != "2" {
		t.Fatal(err, tried)
	}
	task, err := target.runBlueprint(member, "", blueprintCommand{Action: "activate", Mapping: m, Review: tried.Review})
	if err != nil {
		t.Fatal(err)
	}
	maximum := 4
	custom := blueprintCommand{Name: m.Name, Maximum: &maximum, Change: &blueprintChange{Operation: "customize"}}
	applyRelease(t, target, member, custom)
	maximum = 6
	applyRelease(t, source, author, custom)
	update := exchangeConfirm(t, source, author, pub)
	if update.Release.Version != 2 || update.Release.Key != key {
		t.Fatal("publisher identity changed")
	}
	curate.File = update.File
	exchangeConfirm(t, target, admin, curate)
	if lib, _ := target.blueprintLibrary(member, ""); lib.Drafts[0].File.Maximum != 4 {
		t.Fatal("remote update")
	}
	upgrade := blueprintCommand{Action: "compare", Name: m.Name, Change: &blueprintChange{Operation: "update"}, File: update.Release.Report.text()}
	if _, err := target.changeBlueprint(member, "", upgrade); err == nil {
		t.Fatal("unsigned downgrade")
	}
	newID := update.Release.origin().ID
	upgrade.File, upgrade.Expected = "", newID
	conflict, err := target.changeBlueprint(member, "", upgrade)
	if err != nil || !conflict.Conflict || conflict.Review != "" || *conflict.Incoming != 6 {
		t.Fatal(conflict, err)
	}
	upgrade.Change.Resolution = "local"
	applyRelease(t, target, member, upgrade)
	lib, _ := target.blueprintLibrary(member, "")
	d, _ := lib.find(m.Name)
	if d.File.Maximum != 4 || d.Origin.Version != 2 || len(d.History) != 2 || d.History[1].Origin.Version != 1 {
		t.Fatal("source audit lost", d)
	}
	report := exchangeCommand{Action: "report", ID: newID, Reason: "unsafe"}
	exchangeCall(t, target, member, report, 200)
	exchangeCall(t, target, member, report, 200)
	public, _ := target.exchangeDirectory(member, "")
	private, _ := target.exchangeDirectory(admin, "")
	if strings.Contains(mustMarshalString(public), "unsafe") || strings.Count(mustMarshalString(private), "unsafe") != 1 {
		t.Fatal("incorrect report visibility")
	}
	pending := exchangeCall(t, target, admin, exchangeCommand{Action: "inspect", ID: newID}, 200)
	notice := exchangeConfirm(t, source, author, exchangeCommand{Action: "withdraw", ID: newID})
	curate.File = notice.File
	exchangeConfirm(t, target, admin, curate)
	exchangeCall(t, target, admin, exchangeCommand{Action: "adopt", ID: newID, Review: pending.Review}, 409)
	exchangeCall(t, target, member, inspect, 409)
	curate.File = update.File
	exchangeCall(t, target, admin, curate, 409)
	directory, _ := target.exchangeDirectory(member, "")
	if !strings.Contains(mustMarshalString(directory), `"withdrawn":true`) {
		t.Fatal(directory)
	}
	if _, err := target.runBlueprint(member, "", blueprintCommand{Action: "run", Task: task.Task}); err != nil {
		t.Fatal("delisting changed active work", err)
	}
	exchangeConfirm(t, curator, admin, exchangeCommand{Action: "hide", ID: id})
	exchangeCall(t, curator, member, inspect, 409)
}

func TestBlueprintExchangeRejectsTampering(t *testing.T) {
	s := blueprintInstallation(t, "")
	s.conf().storeSealKey = "installation"
	ctx := contextWithUserRole(metricMember("admin", "org", "Finance"), "admin")
	k, e := s.exchangeSigner(ctx)
	if e != nil {
		t.Fatal(e)
	}
	f, _ := makeBlueprintFile("ticket-backlog", "support-check", 3)
	r := exchangeRelease{Format: exchangeFormat, Publisher: "northwind", Key: hex.EncodeToString(k.Public().(ed25519.PublicKey)), Version: 1, Tests: exchangeTests, Report: f, Terms: exchangeTerms}
	sign := func() string { r.Signature = hex.EncodeToString(ed25519.Sign(k, r.payload())); return r.text() }
	raw := sign()
	for _, bad := range []string{
		strings.Replace(raw, "northwind", "tampered", 1),
		strings.Replace(raw, `"version": 1`, `"version": 1,"version": 1`, 1),
		strings.Replace(raw, `"withdrawn": false`, `"withdrawn": true`, 1),
		strings.Replace(raw, `"format":`, `"url":"unsafe","format":`, 1),
		strings.Repeat(" ", maxBlueprintBytes) + raw,
	} {
		if _, err := inspectExchangeFile([]byte(bad)); !errors.Is(err, errExchangeFile) {
			t.Fatal("tampered file accepted")
		}
	}
	r.Report.Dependencies[0] = "operation/arbitrary-write"
	if _, err := inspectExchangeFile([]byte(sign())); err == nil {
		t.Fatal("unsupported dependency")
	}
	r.Report, _ = makeBlueprintFile("ticket-backlog", "support-check", 3)
	r.Report.Examples[0].Passed = false
	if _, err := inspectExchangeFile([]byte(sign())); err == nil {
		t.Fatal("fabricated test result")
	}
	f2 := installedReport(t, s, ctx, "imported-report", 1)
	exchangeCall(t, s, ctx, exchangeCommand{Action: "publish", Name: f2.Blueprint.Name, Publisher: "northwind"}, 403)
}
