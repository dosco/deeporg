package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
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
	if live && os.Getenv("GJ_AGENT_SELECTION_REVIEWS") == "true" && draft.Route != "team:welcome" {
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
	if live && os.Getenv("GJ_AGENT_SELECTION_REVIEWS") == "true" && q.Route != "team:archive" {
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

// The optional selector is never needed to make a decision about access.
// A failure cannot spend a turn on the lead, or substitute a different team.
func TestKnowledgeDecisionBoundaries(t *testing.T) {
	f, owner, peer := knowledgeFixture(t)
	s := f.svc
	req := gjagent.Request{}
	s.setReviewDestinations(owner, &req)
	if len(req.ReviewRoutes) != 2 || slices.Contains(req.ReviewRoutes, "team:solo") {
		t.Fatal("ineligible team reached lead", req.ReviewRoutes)
	}
	calls := 0
	s.agentClientFactory = func(cfg gjagent.Config) (ax.AIClient, error) {
		calls++
		if cfg.Provider != "typesafe" || cfg.Model != "jev-latest" {
			t.Fatal("wrong model", cfg.Provider, cfg.Model)
		}
		return nil, errors.New("unavailable")
	}
	p := &gjagent.ReviewProposal{Knowledge: true, Question: "How is an orientation run?"}
	s.recommendReview(owner, "", p, true)
	if calls != 0 || p.Route != "" {
		t.Fatal("selector disabled", calls, p)
	}
	s.conf().Agent.Selection = gjagent.SelectionConfig{Reviews: true, Provider: "typesafe", Model: "jev-latest", APIKeyEnv: "TYPESAFE_API_KEY"}
	s.recommendReview(owner, "", p, true)
	if calls != 1 || p.Route != "" || !strings.Contains(p.Reason, "unavailable") {
		t.Fatal("selector failure", calls, p)
	}
	p.Question = "Is there a policy on records retention and historical manuscripts?"
	s.recommendReview(owner, "", p, true)
	if calls != 1 || p.Route != "team:archive" {
		t.Fatal("literal evidence failed", calls, p)
	}
	q := humanReview{ID: "question_" + taskRandomHex(), Knowledge: true, Owner: f.owner.owner(), Account: f.owner.account(), Thread: f.tid, Route: p.Route, Group: p.Route, Status: reviewWaiting, Question: p.Question, Expires: time.Now().Add(time.Hour)}
	if err := s.saveReview(owner, &q); err != nil {
		t.Fatal(err)
	}
	req.Namespace = ""
	var resp = gjagent.Response{Status: gjagent.StatusNeedsClarification, Review: p}
	s.prepareReviewDraft(withRunThread(owner, f.tid, "next"), req, &resp)
	if resp.Review == nil || !resp.Review.Linked || resp.Review.ID != q.ID || calls != 1 {
		t.Fatal("duplicate should link", resp.Review, calls)
	}
	if !s.reviewer(peer, q) {
		t.Fatal("question unavailable")
	}
	policy, err := s.workspaceDirectory.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels = append(policy.Labels, workspaceAccessLabel{ID: "other", Name: "Other", Role: "user", Sources: policy.SourceCeiling})
	policy.Assignments[f.owner.owner()] = "other"
	if _, err = s.workspaceDirectory.savePolicy(t.Context(), f.owner.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	peer = f.scoped(t, f.reader)
	if s.reviewView(peer, q, time.Now()) != nil {
		t.Fatal("requester moved but expert still sees question")
	}
	s.recommendReview(peer, "", p, true)
	if calls != 1 || p.Route != "" || len(p.Alternatives) != 0 {
		t.Fatal("foreign evidence reached selector", calls, p)
	}
}

func TestKnowledgeHistoryPages(t *testing.T) {
	f, owner, _ := knowledgeFixture(t)
	s := f.svc
	target, err := activeLabel(owner)
	if err != nil {
		t.Fatal(err)
	}
	key := "gathering"
	original := definitionRecord{Entry: gjagent.BusinessDefinition{Name: "Gathering", Category: "Practices", Meaning: "Welcome"}, Version: "original", Team: "team:welcome", Publisher: f.member.owner(), PublishedAt: s.operatingNow(), PublishedRevision: 1}
	b := definitionBook{Published: map[string]definitionRecord{key: original}, Pending: map[string]definitionRecord{}}
	for i := 1; i <= historyPage+2; i++ {
		if i == historyPage+2 {
			delete(b.Published, key)
		}
		if err = s.saveDefinitionBook(owner, target.key, b); err != nil {
			t.Fatal(err)
		}
		b.Revision++
	}
	args := url.Values{"history": {"Gathering"}}
	page := func() definitionView {
		v := s.definitionList(owner, "", b, nil, true)
		if err := s.publicationHistory(owner, nil, target.key, "", b, args, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := page()
	if len(v.History) != 0 || v.Before != 3 {
		t.Fatal("duplicate snapshots", v.Before, v.History)
	}
	args.Set("before", strconv.FormatInt(v.Before, 10))
	v = page()
	if len(v.History) != 1 || v.History[0].Version != original.Version || v.Before != 0 {
		t.Fatal("history", v)
	}
	c := definitionCommand{Action: "restore", AccessRevision: v.AccessRevision, Revision: b.Revision, Version: original.Version, RestoreRevision: 1, Entry: &original.Entry}
	if _, err = s.changeDefinition(owner, "", &b, nil, c); err == nil {
		t.Fatal("restore accepted client supplied content")
	}
	c.Entry = nil
	if _, err = s.changeDefinition(owner, "", &b, nil, c); err != nil {
		t.Fatal(err)
	}
	if r := b.Pending[key]; r.RestoredFrom != 1 || r.Entry != original.Entry || r.Reviewer != "" || r.Publisher != "" || r.Version == original.Version {
		t.Fatal("restore", r)
	}
}
