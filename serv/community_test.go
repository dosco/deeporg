package serv

import (
	"context"
	"errors"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestGuidedSetupMetadata(t *testing.T) {
	service := newSQLiteThreadService(t)
	service.setMetadataDB("")
	f := newShareFixtureWithService(t, service)
	s, owner, peer := f.svc, f.scoped(t, f.manager), f.scoped(t, f.reader)
	if _, err := s.saveUserArtifact(owner, artifactKindSavedQuery, "local_roster", `query local_roster {orders { id status updated_at }}`, nil); err != nil {
		t.Fatal(err)
	}
	cmd := orderDocument()
	cmd.Patch.Title = "Community report"
	cmd.Patch.Put[0].Text = "ConfidentialBody"
	if _, err := s.documentCommand(owner, "", cmd); err != nil {
		t.Fatal(err)
	}
	if err := s.saveOperating(owner, "personal", operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{"zone": "Asia/Tokyo"}, Events: []gjagent.CalendarEvent{{Name: "PrivateDay", Date: "2026-06-02"}}}}); err != nil {
		t.Fatal(err)
	}
	sample := func(ctx context.Context, titles bool) guideView {
		t.Helper()
		v, err := s.guideSample(ctx, titles)
		if err != nil {
			t.Fatal(err)
		}
		raw := jsonText(v.Preview)
		for _, private := range []string{"PrivateDay", "Asia/Tokyo", "ConfidentialBody", "query local_roster", "count_id"} {
			if strings.Contains(raw, private) {
				t.Fatalf("found %q in preview", private)
			}
		}
		return v
	}
	plain := sample(owner, false)
	opt := sample(owner, true)
	other := sample(peer, true)
	if len(plain.Preview.Documents)+len(plain.Preview.Queries) != 0 || len(plain.Preview.Tables) == 0 || plain.Basis == opt.Basis || opt.Basis == other.Basis {
		t.Fatal("preview was not scoped", plain, opt, other)
	}
	for _, title := range []string{"Community report", "local_roster"} {
		if !strings.Contains(jsonText(opt.Preview), title) || strings.Contains(jsonText(other.Preview), title) {
			t.Fatal("title ownership", title, opt.Preview, other.Preview)
		}
	}
	if err := s.deleteUserArtifact(owner, artifactKindSavedQuery, "local_roster"); err != nil {
		t.Fatal(err)
	}
	if sample(owner, true).Basis == opt.Basis {
		t.Fatal("stale preview accepted")
	}
}

func TestCommunityReview(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	dir := s.workspaceDirectory
	p, err := dir.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Teams = []workspaceTeam{{ID: "local", Name: "Local", Members: map[string]workspaceTeamRights{
		f.owner.owner(): {Review: true, Publish: true}, f.member.owner(): {Review: true, Publish: true},
	}}}
	if p, err = dir.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	author, peer := f.scoped(t, f.manager), f.scoped(t, f.reader)
	target, err := activeLabel(author)
	if err != nil {
		t.Fatal(err)
	}
	entry := gjagent.BusinessDefinition{Name: "Gathering", Category: "Local practice", Meaning: "Monthly meeting"}
	key := metricKey(entry.Name)
	change := func(ctx context.Context, action string, want error) {
		t.Helper()
		b, err := s.definitionBook(ctx, target.key, -1)
		if err != nil {
			t.Fatal(err)
		}
		c := definitionCommand{Revision: b.Revision, AccessRevision: workspaceScope(ctx).version, Action: action, Version: b.Pending[key].Version}
		if action == "propose" {
			c.Team = "team:local"
			c.Entry = &entry
			c.Version = ""
		}
		if action == "retire" {
			c.Version = b.Published[key].Version
		}
		if _, err = s.changeDefinition(ctx, "", &b, nil, c); !errors.Is(err, want) {
			t.Fatalf("%s got %v want %v", action, err, want)
		}
		if err != nil {
			return
		}
		if len(s.definitionView(ctx, "", b, nil).Items) != 0 {
			t.Fatal("community entry in catalog queue")
		}
		if err = s.saveDefinitionBook(ctx, target.key, b); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func(req gjagent.Request, meaning string) gjagent.Request {
		t.Helper()
		req.Instruction = "What is a Gathering?"
		if err := s.ensureOperating(peer, &req); err != nil {
			t.Fatal(err)
		}
		if r, err := s.resolveDefinitions(peer, &req); err != nil || r != nil {
			t.Fatal(r, err)
		}
		for _, entries := range [][]gjagent.BusinessDefinition{req.Operating.Definitions, req.Operating.Community} {
			if meaning == "" && len(entries) != 0 || meaning != "" && (len(entries) != 1 || entries[0].Meaning != meaning) {
				t.Fatal("wrong knowledge", entries)
			}
		}
		return req
	}
	for _, edit := range []func(){func() { entry.Formula = "count orders" }, func() { entry.Unit = "USD" }, func() { entry.RelatedCard = "hidden" }, func() { entry.Category = "" }} {
		saved := entry
		edit()
		change(author, "propose", errDefinitionInput)
		entry = saved
	}
	change(author, "propose", nil)
	change(author, "review", errDefinitionAccess)
	change(peer, "review", nil)
	resolve(gjagent.Request{}, "")
	change(author, "publish", errDefinitionAccess)
	change(peer, "publish", nil)
	pinned := resolve(gjagent.Request{}, entry.Meaning)
	rec := newRunAudit(peer, s.conf().storeVersion, auditInputs{LabelKey: target.key})
	inspectOperating(context.WithValue(peer, contextInspectorKey{}, rec), pinned.Operating, "lead", pinned.Instruction)
	if raw := rec.snapshot(); strings.Contains(raw, entry.Meaning) || !strings.Contains(raw, entry.Name) {
		t.Fatal("inspector should store only a matched name")
	}
	resolve(gjagent.Request{Operating: pinned.Operating.Worker()}, entry.Meaning)
	entry.Meaning = "Weekly gathering"
	change(author, "propose", nil)
	resolve(gjagent.Request{}, "Monthly meeting")
	change(peer, "review", nil)
	change(peer, "publish", nil)
	resolve(gjagent.Request{}, entry.Meaning)
	resolve(pinned, "Monthly meeting")
	change(peer, "retire", nil)
	resolve(gjagent.Request{}, "")
	change(author, "propose", nil)
	change(peer, "review", nil)
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: p.SourceCeiling})
	p.Assignments[f.owner.owner()] = "other"
	if _, err = dir.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	change(f.scoped(t, f.reader), "publish", errDefinitionAccess)
	moved := f.scoped(t, f.manager)
	if _, err = s.resolveDefinitions(moved, &pinned); err == nil || len(pinned.Operating.Community) > 0 || len(pinned.Operating.Definitions) > 0 {
		t.Fatal("old entry survived reassignment")
	}
	preview, err := s.guideSample(moved, false)
	if err != nil || len(preview.Preview.Terms) != 0 {
		t.Fatal("preview after reassignment", err, preview)
	}
}

func TestGuidedSetupDemoMeasures(t *testing.T) {
	s, _, ctx := newMetricService(t)
	source := measureBinding{Database: "app", Schema: "main", Table: "subscriptions", Column: "mrr_cents", Unit: "cents", Scale: 2}
	// The demo integration tests exercise the embedded asset loader.
	// This fixture verifies pinned reads and clearing on the real store.
	s.fs = &runtimeAssets{measures: []measureBinding{source}}
	read := func(revision int64, want int) {
		t.Helper()
		layer, err := s.operatingLayer(ctx, "installation", revision)
		if err != nil || len(layer.Measures) != want || want > 0 && layer.Measures[0] != source {
			t.Fatal(revision, layer.Measures, err)
		}
	}
	read(-1, 1)
	if err := s.saveOperating(ctx, "installation", operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{}}}); err != nil {
		t.Fatal(err)
	}
	read(-1, 0)
	read(0, 1)
}
