package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func knowledgeFixture(t *testing.T) (*shareFixture, context.Context, context.Context) {
	t.Helper()
	s, _, _ := newMetricService(t)
	f := newShareFixtureWithService(t, s)
	p, err := s.workspaceDirectory.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]workspaceTeamRights{f.owner.owner(): {Review: true, Publish: true}, f.member.owner(): {Review: true, Publish: true}}
	p.Teams = []workspaceTeam{
		{ID: "welcome", Name: "Welcome circle", Subjects: []string{"welcoming new volunteers and orientation meetings"}, Members: members},
		{ID: "archive", Name: "Archives", Subjects: []string{"records retention and historical manuscripts"}, Members: members},
		{ID: "solo", Name: "Private planning", Subjects: []string{"platinum secret"}, Members: map[string]workspaceTeamRights{f.owner.owner(): {Review: true}}},
	}
	if _, err = s.workspaceDirectory.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
	owner, peer := f.scoped(t, f.manager), f.scoped(t, f.reader)
	if routes := s.knowledgeRoutes(owner, f.owner.owner()); len(routes) != 2 || slices.Contains(routes, "team:solo") {
		t.Fatalf("eligible teams %v", routes)
	}
	return f, owner, peer
}

func TestKnowledgeQuestion(t *testing.T) {
	live := os.Getenv("GJ_REVIEW_LIVE") == "1"
	f, owner, peer := knowledgeFixture(t)
	s := f.svc
	const question = "What is our local name for the first gathering for new volunteers?"
	if live {
		liveReviewConfig(s.conf())
	} else {
		withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "I need the local name.", Review: &gjagent.ReviewProposal{Knowledge: true, Question: question}}})
	}
	hs := &HttpService{}
	hs.Store(s)
	body := jsonText(map[string]string{"thread_id": f.tid, "instruction": "I need our local term for the first gathering where new volunteers are introduced to our community. I can’t finish the invitation without it. If it’s missing from our shared knowledge, draft a private factual question for the right team."})
	w := postThreadTurn(t, hs, owner, body, false)
	var turn threadAgentResponse
	if json.Unmarshal(w.Body.Bytes(), &turn) != nil || turn.Review == nil || !turn.Review.Knowledge || turn.Review.Question == "" {
		t.Fatalf("draft HTTP %d status %s answer %.220s proposal %+v errors %+v", w.Code, turn.Status, turn.Answer, turn.Review, turn.Errors)
	}
	draft := turn.Review
	t.Logf("question %s suggestion %s %s", draft.Question, draft.Route, draft.Reason)
	if live && os.Getenv("GJ_REVIEW_SELECTOR") != "lead" && draft.Route != "team:welcome" {
		t.Fatal("missing decision model routing")
	}
	if !s.conf().Agent.Selection.Reviews && draft.Route != "" {
		t.Fatal("unexpected automatic model selection")
	}
	if rows, e := s.questionRows(peer, "", "", ""); e != nil || len(rows) != 0 {
		t.Fatal("draft leaked", e)
	}
	cmd := reviewCommand{Action: "send", Target: "knowledge", ID: draft.ID, Question: draft.Question, Route: "team:solo", MessageID: f.tid + "-00000002"}
	if _, err := s.reviewDecision(owner, "", cmd); err == nil {
		t.Fatal("no peer")
	}
	cmd.Route = "team:archive"
	if _, err := s.reviewDecision(owner, "", cmd); err != nil {
		t.Fatal("send", err)
	}
	read := func() humanReview {
		q, e := s.loadReview(owner, draft.ID)
		if e != nil || q == nil || !q.Knowledge {
			t.Fatal("question", e)
		}
		return *q
	}
	q := read()
	if id, e := s.openKnowledgeQuestion(owner, "", "  "+strings.ToUpper(draft.Question)); e != nil || id != q.ID {
		t.Fatal("duplicate", id, e)
	}
	if id, _ := s.openKnowledgeQuestion(peer, "", draft.Question); id != "" {
		t.Fatal("peer can link private thread")
	}
	incoming := s.reviewView(peer, q, time.Now())
	if incoming == nil || !slices.Contains(s.reviewActions(peer, q, time.Now()), "redirect") || strings.Contains(jsonText(incoming), f.tid) {
		t.Fatal("reviewer view", incoming)
	}
	if _, err := s.reviewDecision(peer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "redirect", Route: "team:welcome"}); err != nil {
		t.Fatal("redirect", err)
	}
	q = read()
	if _, err := s.reviewDecision(peer, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "answer", Value: "Silverfen. Private note."}); err != nil {
		t.Fatal("answer", err)
	}
	q = read()
	if !s.canSuggestAnswer(owner, q) || s.canSuggestAnswer(peer, q) {
		t.Fatal("promotion authorization")
	}
	target, _ := activeLabel(owner)
	b, err := s.definitionBook(owner, target.key, -1)
	if err != nil {
		t.Fatal(err)
	}
	c := definitionCommand{Action: "propose", AccessRevision: workspaceScope(owner).version, Team: "team:welcome", Question: &knowledgeReference{q.ID, "wrong"}, Entry: &gjagent.BusinessDefinition{Name: "Gathering", Meaning: "Silverfen", Category: "Local term"}, Citation: "Volunteer handbook"}
	if _, e := s.changeDefinition(owner, "", &b, nil, c); !errors.Is(e, errDefinitionAccess) {
		t.Fatal("stale answer", e)
	}
	c.Question.Version = q.Version
	apply := func(ctx context.Context, cmd definitionCommand) {
		t.Helper()
		cmd.Revision = b.Revision
		cmd.AccessRevision = workspaceScope(ctx).version
		if _, e := s.changeDefinition(ctx, "", &b, nil, cmd); e != nil {
			t.Fatal(cmd.Action, e)
		}
		if e := s.saveDefinitionBook(ctx, target.key, b); e != nil {
			t.Fatal(e)
		}
		b.Revision++
	}
	apply(owner, c)
	key := metricKey(c.Entry.Name)
	if len(b.Published) != 0 || b.Pending[key].Expert != q.Decider || strings.Contains(jsonText(b), "Private note") {
		t.Fatal("copied answer or published early")
	}
	for _, action := range []string{"review", "publish"} {
		rows, e := s.nativeReviews(peer, "", "knowledge_"+b.Pending[key].Version)
		if e != nil || len(rows) != 1 || strings.Contains(jsonText(rows), "Silverfen") {
			t.Fatalf("publication inbox %v %v", rows, e)
		}
		apply(peer, definitionCommand{Action: action, Version: b.Pending[key].Version})
	}
	v := s.definitionList(owner, "", b, nil, true)
	if len(v.Items) != 1 || v.Items[0].Provenance.Expert == "" || v.Items[0].Provenance.Reviewed.IsZero() {
		t.Fatal("provenance")
	}
	p := &gjagent.ReviewProposal{Question: "What does Gathering mean here?", Knowledge: true}
	s.recommendReview(owner, "", p, false)
	if p.Route != "team:welcome" {
		t.Fatal("published team", p)
	}
	policy, _ := s.workspaceDirectory.currentPolicy(t.Context(), f.owner.ID)
	policy.Labels = append(policy.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: policy.SourceCeiling})
	policy.Assignments[f.member.owner()] = "other"
	if _, err = s.workspaceDirectory.savePolicy(t.Context(), f.owner.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	owner, peer = f.scoped(t, f.manager), f.scoped(t, f.reader)
	if s.canSuggestAnswer(owner, q) || s.canResumeReview(owner, q) || len(s.knowledgeRoutes(owner, f.owner.owner())) != 0 || s.reviewer(peer, q) {
		t.Fatal("grant remained valid after label change")
	}
	if err = s.publicationHistory(peer, nil, target.key, "", b, url.Values{"history": {"Gathering"}}, &v); err == nil {
		t.Fatal("foreign history")
	}
}

func TestKnowledgeRoutine(t *testing.T) {
	f, owner, peer := knowledgeFixture(t)
	s := f.svc
	live := os.Getenv("GJ_REVIEW_LIVE") == "1"
	if live {
		liveReviewConfig(s.conf())
	} else {
		withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "The retention period is missing.", Review: &gjagent.ReviewProposal{Knowledge: true, Question: "What is our retention period for historical manuscripts?"}}})
	}
	watch := workWatch(t, s, owner, "", "Report our local retention period for the original handwritten records of our community. If our published guidance does not specify it, draft a private factual question for the right team. Never guess.")
	first := workTick(t, s, owner, watch)
	id := stringMapValue(first, "review_id")
	q, err := s.loadReview(owner, id)
	if err != nil || q == nil || !q.Knowledge || q.Status != reviewDraft || q.WatchID != watch || q.Question == "" {
		t.Fatalf("private routine draft missing %v %v", err, first)
	}
	t.Log(q.Question, q.Route)
	if live && os.Getenv("GJ_REVIEW_SELECTOR") != "lead" && q.Route != "team:archive" {
		t.Fatal("wrong team", q.Route)
	}
	if got := workTick(t, s, owner, watch); got["review_id"] != id {
		t.Fatal("duplicate draft")
	}
	if s.reviewView(peer, *q, time.Now()) != nil {
		t.Fatal("draft leaked")
	}
	cmd := reviewCommand{Action: "send", Target: "knowledge", ID: id, Question: q.Question, Route: "team:archive", MessageID: q.Thread + "-00000002"}
	if _, err = s.reviewDecision(owner, "", cmd); err != nil {
		t.Fatal(err)
	}
	if got := workTick(t, s, owner, watch); got["review_id"] != id {
		t.Fatal("duplicate request")
	}
}

func TestKnowledgeEvidence(t *testing.T) {
	f, owner, peer := knowledgeFixture(t)
	s := f.svc
	cmd := orderDocument()
	cmd.Patch.Title = "Confidential committee minutes"
	created, err := s.documentCommand(owner, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	ref := created.(documentView).Document.DocumentRef
	r := definitionRecord{Author: f.owner.owner(), Team: "team:welcome", Entry: gjagent.BusinessDefinition{Name: "Cohort", Category: "Research", Meaning: "Current group"}}
	if err = s.attachDefinitionEvidence(owner, &r, definitionCommand{DocumentID: ref.ID, DocumentRevision: ref.Revision}); err != nil {
		t.Fatal(err)
	}
	if s.definitionEvidenceCurrent(peer, nil, r) {
		t.Fatal("unauthorized reviewer could verify")
	}
	if raw := jsonText(s.definitionItem(peer, nil, definitionBook{}, r, "proposed", nil)); strings.Contains(raw, ref.ID) || strings.Contains(raw, cmd.Patch.Title) {
		t.Fatal("document leak")
	}
	docShare(t, f, ref, docViewer, "")
	if !s.definitionEvidenceCurrent(peer, nil, r) {
		t.Fatal("shared document unavailable")
	}
	if _, err = s.documentCommand(owner, "", documentCommand{DocumentRef: ref, Action: "edit", Patch: &gjagent.DocumentPatch{Title: "Updated minutes"}}); err != nil {
		t.Fatal(err)
	}
	if s.definitionEvidenceCurrent(peer, nil, r) {
		t.Fatal("stale document verified")
	}
	r.Publisher = f.member.owner()
	r.ReviewedAt = s.operatingNow().AddDate(0, -7, 0)
	r.Citation = "Handbook"
	op := &gjagent.OperatingContext{Organization: &gjagent.OrganizationProfile{Sections: map[string][]gjagent.OrganizationEntry{"terminology": {{Name: "Cohort", Description: "All participants"}}}}}
	v := s.definitionVerification(context.WithValue(peer, operatingKey{}, op), nil, definitionBook{}, r)
	if !strings.Contains(v.Warning, "different wording") {
		t.Fatal(v)
	}
	if !strings.Contains(v.Warning, "Review due") || !strings.Contains(v.Warning, "evidence changed") || strings.Contains(jsonText(v), ref.ID) {
		t.Fatal(v)
	}
	snap := s.metricCatalog(owner)
	var id string
	for _, c := range snap.Cards {
		if c.Kind == "column" && c.ColumnName == "mrr_cents" {
			id = c.ID
			break
		}
	}
	if id == "" {
		t.Fatal("catalog")
	}
	a := definitionRecord{Entry: gjagent.BusinessDefinition{CardID: id, Name: "Total", Meaning: "Monthly", Unit: "cents"}, SchemaPin: "old", Publisher: r.Publisher, ReviewedAt: s.operatingNow()}
	other := a
	other.Entry.Unit = "dollars"
	b := definitionBook{Published: map[string]definitionRecord{"total": a, "other": other}}
	if v := s.definitionVerification(owner, snap, b, a); !strings.Contains(v.Warning, "schema changed") || !strings.Contains(v.Warning, "units disagree") {
		t.Fatal(v)
	}
}
