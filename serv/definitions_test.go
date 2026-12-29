package serv

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestBusinessDefinitionLifecycle(t *testing.T) {
	s, db, _ := newMetricService(t)
	f := newShareFixtureWithService(t, s)
	dir := s.workspaceDirectory
	policy, err := dir.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = []workspaceTeam{{ID: "analytics", Name: "Analytics", Members: map[string]workspaceTeamRights{
		f.owner.owner(): {Review: true, Publish: true}, f.member.owner(): {Review: true, Publish: true},
	}}}
	policy, err = dir.savePolicy(t.Context(), f.owner.ID, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	author, reviewer := f.scoped(t, f.manager), f.scoped(t, f.reader)
	target, err := activeLabel(author)
	if err != nil {
		t.Fatal(err)
	}
	snap := s.metricCatalog(author)
	if snap == nil {
		t.Fatal("missing catalog")
	}
	var id, related string
	for _, c := range snap.Cards {
		if c.Kind == "column" && c.TableName == "subscriptions" && c.ColumnName == "mrr_cents" {
			id = c.ID
		}
		if c.Kind == "table" && c.TableName == "accounts" {
			related = c.ID
		}
	}
	if id == "" || related == "" {
		t.Fatal("missing test cards")
	}
	entry := gjagent.BusinessDefinition{CardID: id, Name: "Recurring intake", Meaning: "Confirmed plans", Grain: "One subscription", Unit: "cents", RelatedCard: related, Formula: "sum mrr_cents on subscriptions where status = active"}
	propose := definitionCommand{Action: "propose", Team: "team:analytics", Entry: &entry}
	change := func(c context.Context, cmd definitionCommand, want error) string {
		t.Helper()
		b, e := s.definitionBook(c, target.key, -1)
		if e != nil {
			t.Fatal(e)
		}
		cmd.Revision = b.Revision
		cmd.AccessRevision = workspaceScope(c).version
		if cmd.Action != "propose" {
			cmd.Version = b.Pending[metricKey(entry.Name)].Version
		}
		if cmd.Action == "retire" {
			cmd.Version = b.Published[metricKey(entry.Name)].Version
		}
		preview, e := s.changeDefinition(c, id, &b, s.metricCatalog(c), cmd)
		if !errors.Is(e, want) {
			t.Fatalf("%s: got %v want %v", cmd.Action, e, want)
		}
		if e == nil && cmd.Action != "check" {
			if e = s.saveDefinitionBook(c, target.key, b); e != nil {
				t.Fatal(e)
			}
		}
		return preview
	}
	stale, err := s.definitionBook(author, target.key, -1)
	if err != nil {
		t.Fatal(err)
	}
	entry.RelatedCard = "hidden"
	change(author, propose, errDefinitionAccess)
	entry.RelatedCard = related
	entry.Formula = "sum mrr_cents on accounts"
	change(author, propose, errDefinitionInput)
	entry.Formula = "sum mrr_cents on subscriptions where status = active"
	if preview := change(author, propose, nil); !strings.Contains(preview, "1460000") {
		t.Fatalf("preview %q", preview)
	}
	if err := s.saveDefinitionBook(author, target.key, stale); !errors.Is(err, errOperatingConflict) {
		t.Fatal("stale version overwrote a proposal", err)
	}
	req := gjagent.Request{Instruction: "What is recurring intake?"}
	if err := s.ensureOperating(author, &req); err != nil {
		t.Fatal(err)
	}
	if r, e := s.resolveDefinitions(author, &req); e != nil || r != nil || len(req.Operating.Definitions) != 0 {
		t.Fatal("draft in agent context", e)
	}
	change(author, definitionCommand{Action: "review"}, errDefinitionAccess)
	change(reviewer, definitionCommand{Action: "publish"}, errDefinitionAccess)
	change(reviewer, definitionCommand{Action: "review"}, nil)
	change(author, definitionCommand{Action: "publish"}, errDefinitionAccess)
	change(reviewer, definitionCommand{Action: "publish"}, nil)
	if r, e := s.resolveDefinitions(author, &req); e != nil || r != nil {
		t.Fatal("pinned snapshot changed", e)
	}
	req.Operating = nil
	if err := s.ensureOperating(author, &req); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE subscriptions SET mrr_cents=234567 WHERE status='active'"); err != nil {
		t.Fatal(err)
	}
	for _, runner := range []graphjinAgentRunner{leadRunner{service: s}, agentCallerRunner{service: s}} {
		resp, e := runner.Run(author, req)
		if e != nil || !strings.Contains(resp.Answer, "234567") || !strings.Contains(fmt.Sprint(resp.Evidence), "catalog_metric") {
			t.Fatalf("fresh aggregate %v %+v", e, resp)
		}
	}
	detail, e := s.catalogDefinitions(context.WithValue(author, operatingKey{}, req.Operating), snap, agentCatalogDetailResult(snap, []string{id}))
	if e != nil || !strings.Contains(fmt.Sprint(detail.Details), entry.Meaning) {
		t.Fatal("missing catalog definition", e)
	}
	job := gjagent.Request{Instruction: "Report recurring intake by plan", TaskID: "scheduled", Operating: req.Operating.Worker()}
	if _, ok, e := s.applyDefinitions(author, &job); e != nil || ok || len(job.Operating.Definitions) != 1 {
		t.Fatal("scheduled calculation must preserve the requested breakdown", e)
	}
	change(reviewer, definitionCommand{Action: "retire"}, nil)
	next := gjagent.Request{Instruction: req.Instruction}
	if err := s.ensureOperating(author, &next); err != nil {
		t.Fatal(err)
	}
	if r, e := s.resolveDefinitions(author, &next); e != nil || r != nil {
		t.Fatal("retired definition still selected", e)
	}
	// A recurring run resolves live totals, and a delegated worker
	// independently repeats the calculation with its own permissions.
	id = related
	entry = gjagent.BusinessDefinition{CardID: id, Name: "Participation", Meaning: "Distinct states", Formula: "count distinct status on accounts"}
	change(author, propose, nil)
	change(reviewer, definitionCommand{Action: "review"}, nil)
	change(reviewer, definitionCommand{Action: "publish"}, nil)
	job = gjagent.Request{Instruction: "Report Participation and today's gathering", TaskID: "scheduled"}
	if e := s.ensureOperating(author, &job); e != nil {
		t.Fatal(e)
	}
	for _, role := range []string{"lead", "worker"} {
		if role == "worker" {
			job.Operating = job.Operating.Worker()
			if len(job.Operating.Calculated) > 0 {
				t.Fatal("worker inherited a lead calculation")
			}
		}
		if _, done, e := s.applyDefinitions(author, &job); e != nil || done || job.Operating.Calculated[entry.Name] != "2" {
			t.Fatalf("%s calculation %v %v", role, job.Operating.Calculated, e)
		}
	}
	change(reviewer, definitionCommand{Action: "retire"}, nil)
	change(author, propose, nil)
	change(reviewer, definitionCommand{Action: "review"}, nil)
	policy.Labels = append(policy.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: policy.SourceCeiling})
	policy.Assignments[f.owner.owner()] = "other"
	if _, e = dir.savePolicy(t.Context(), f.owner.ID, 0, policy); e != nil {
		t.Fatal(e)
	}
	change(f.scoped(t, f.reader), definitionCommand{Action: "publish"}, errDefinitionAccess)
	moved := f.scoped(t, f.manager)
	if _, e = s.definitionBook(moved, target.key, -1); !errors.Is(e, errDefinitionAccess) {
		t.Fatal("reassigned member read old definitions", e)
	}
	if _, e = s.resolveDefinitions(moved, &job); e == nil || len(job.Operating.Definitions) > 0 {
		t.Fatal("old scheduled definitions survived reassignment")
	}
}

// Identical SQL, role, source grants and team rights must not make two
// labels interchangeable for a report or a human decision.
func TestLabelReviewAndReportScopes(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	d := s.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Teams = []workspaceTeam{{ID: "quality", Name: "Quality", Members: map[string]workspaceTeamRights{
		f.owner.owner(): {Review: true}, f.member.owner(): {Review: true},
	}}}
	p.Labels = append(p.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: p.SourceCeiling})
	p, err = d.savePolicy(t.Context(), f.owner.ID, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	owner := f.scoped(t, f.manager)
	reviewer := f.scoped(t, f.reader)
	q := humanReview{ID: taskRandomHex(), Owner: f.owner.owner(), Account: f.owner.account(), Thread: f.tid, Route: "team:quality", Group: "team:quality", Status: reviewWaiting, Question: "Private quality issue"}
	if err := s.persistReview(owner, &q); err != nil {
		t.Fatal(err)
	}
	if q.LabelScope == "" || !q.owned(owner) || !s.reviewer(reviewer, q) {
		t.Fatal("same-label review unavailable")
	}
	s.conf().storePath = "test.sqlite3"
	const query = "query { orders { count_id } }"
	rt := s.runtime()
	scope := s.currentReportScope(owner, rt, query)
	if scope == "" || scope != s.currentReportScope(reviewer, rt, query) {
		t.Fatal("same-label report unavailable")
	}
	p.Assignments[f.member.owner()] = "other"
	p, err = d.savePolicy(t.Context(), f.owner.ID, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	moved := f.scoped(t, f.reader)
	if s.reviewer(moved, q) || s.reviewWorkCurrent(moved, q) || s.reviewView(moved, q, s.operatingNow()) != nil {
		t.Fatal("review visible across labels")
	}
	if other := s.currentReportScope(moved, rt, query); other == "" || other == scope {
		t.Fatal("same SQL crossed labels")
	}
	p.Assignments[f.owner.owner()] = "other"
	if _, err = d.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	if q.owned(f.scoped(t, f.manager)) {
		t.Fatal("old review visible after owner reassignment")
	}
}
