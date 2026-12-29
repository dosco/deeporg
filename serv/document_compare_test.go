package serv

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func captureOrders(t *testing.T, s *graphjinService, ctx context.Context, ref gjagent.DocumentRef) documentView {
	t.Helper()
	cmd := documentCommand{Action: "live", DocumentRef: ref}
	if ref.ID == "" {
		cmd = orderDocument()
	}
	result, err := s.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	v := result.(documentView)
	v, err = s.captureDocument(ctx, v, v.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDocumentCompare(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	a := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	ref := a.Document.DocumentRef
	add := func(id int) {
		if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (?,'held','2026-05-10')`, id); err != nil {
			t.Fatal(err)
		}
	}
	add(1)
	b := captureOrders(t, s, ctx, ref)
	add(2)
	cmd := documentCommand{Action: "compare", DocumentRef: ref, Capture: a.Capture}
	check := func(delta string) {
		t.Helper()
		result, err := s.documentCommand(ctx, "", cmd)
		if err != nil {
			t.Fatal(err)
		}
		v := result.(documentView)
		if len(v.Changes) != 3 || v.Changes[0].Delta != delta || v.Changes[0].Before != "0" || v.Changes[1].Added != 1 || v.Changes[2].Added != 1 || !v.Changes[1].Changed {
			t.Fatal(v.Changes)
		}
	}
	check("2")
	cmd.Compare = &gjagent.DocumentReportRef{DocumentRef: ref, Capture: b.Capture}
	check("1")
	if _, err := s.documentCommand(f.scoped(t, f.reader), "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal(err)
	}
	cmd.Compare.Capture = a.Capture
	if _, err := s.documentCommand(ctx, "", cmd); !errors.Is(err, errDocumentAccess) {
		t.Fatal(err)
	}
	alt, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref, Period: &gjagent.DocumentPeriod{From: "2026-05-11", To: "2026-06-01"}})
	if err != nil {
		t.Fatal(err)
	}
	v := alt.(documentView)
	other, err := s.captureDocument(ctx, v, v.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Compare.Capture = other.Capture
	if _, err := s.documentCommand(ctx, "", cmd); !errors.Is(err, errReportInputs) {
		t.Fatal(err)
	}
}

func TestDocumentChangeEvidence(t *testing.T) {
	var c documentChange
	metricChange(&c, "9007199254740993.001", "9007199254740993.010")
	if c.Delta != "0.009" || !c.Changed {
		t.Fatal(c)
	}
	for _, bad := range []string{"null", "1e999999999", "no-data", "1/2", ""} {
		c = documentChange{}
		metricChange(&c, bad, "0")
		if !c.Errors || c.Delta != "" {
			t.Fatal(c)
		}
	}
	snap := func(rows ...string) documentSnapshot {
		result := documentResult{AtLimit: true}
		for _, v := range rows {
			result.Rows = append(result.Rows, map[string]json.RawMessage{"x": json.RawMessage(v)})
		}
		return documentSnapshot{Results: map[string]documentResult{"rows": result}}
	}
	table := gjagent.DocumentBlock{ID: "grid", Kind: "table", Source: "rows", Fields: []string{"x"}}
	a, b := snap("1", "2", "2"), snap("2", "1", "2")
	if c := compareBlock(table, a, b); c.Changed || !c.Partial {
		t.Fatal(c)
	}
	if c := compareBlock(table, a, snap("1", "2", "1")); !c.Changed || c.Added != 1 || c.Removed != 1 {
		t.Fatal(c)
	}
	a.Sheets = map[string]gjagent.SheetResult{"plan": {Values: map[string]any{"A1": 1, "A2": 2}}}
	b.Sheets = map[string]gjagent.SheetResult{"plan": {Values: map[string]any{"A1": 1, "B1": 3}, Errors: map[string]string{"C1": "formula error"}}}
	if c := compareBlock(gjagent.DocumentBlock{ID: "plan", Kind: "spreadsheet"}, a, b); !c.Errors || c.CellCount != 3 || c.Cells[0] != "A2" {
		t.Fatal(c)
	}
}

func TestDocumentInvestigate(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	a := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'private-sample','2026-05-10')`); err != nil {
		t.Fatal(err)
	}
	b := captureOrders(t, s, ctx, a.Document.DocumentRef)
	other := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (2,'later','2026-05-10')`); err != nil {
		t.Fatal(err)
	}
	for _, next := range []gjagent.DocumentReportRef{
		{DocumentRef: b.Document.DocumentRef, Capture: b.Capture},
		{DocumentRef: other.Document.DocumentRef, Capture: other.Capture, BaselineBlock: "metric", Block: "metric"},
	} {
		p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: a.Document.DocumentRef, Capture: a.Capture, Block: "metric", Compare: &next}}
		for _, bad := range []func(*documentChatRequest){
			func(q *documentChatRequest) { q.Edit = true },
			func(q *documentChatRequest) { q.Cell = "A1" },
			func(q *documentChatRequest) { q.Capture = "wrong" },
			func(q *documentChatRequest) { q.Inputs = map[string]any{"x": "forged"} },
		} {
			q := p
			bad(&q)
			if _, err := s.chatDocument(ctx, "", &q); err == nil {
				t.Fatal("unexpected attachment", q)
			}
		}
		req := gjagent.Request{Instruction: "Why did the count change?"}
		run, err := s.prepareThreadRunWith(ctx, f.tid, &req, threadRunOptions{Interactive: true, Document: &p})
		if err != nil {
			t.Fatal(err)
		}
		mock := runnerFunc(func(_ context.Context, r gjagent.Request) (gjagent.Response, error) {
			data := jsonText(r.Context)
			if !strings.Contains(data, `"delta":"1"`) || !strings.Contains(data, `"after":"1"`) || strings.Contains(data, "private-sample") || r.DocumentSelection == nil || r.DocumentSelection.Edit || r.OnAnswer != nil {
				t.Fatal(data)
			}
			return gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Private comparison"}, nil
		})
		resp, err := run.execute(ctx, mock, req, func(_ context.Context, r gjagent.Response, e error) (gjagent.Response, error) { return r, e }, nil)
		if err != nil || resp.DocumentSelection == nil || resp.DocumentSelection.Compare == nil || documentEventResponse(resp).Answer != documentChatPlaceholder {
			t.Fatal(resp, err)
		}
		bound := documentChatRequest{DocumentSelection: *resp.DocumentSelection}
		if _, err := s.chatDocument(f.scoped(t, f.reader), "", &bound); err == nil {
			t.Fatal("other member saw report comparison")
		}
		bound.Compare = &gjagent.DocumentReportRef{DocumentRef: b.Document.DocumentRef, Capture: b.Capture}
		if next.Block != "" {
			if _, err := s.chatDocument(ctx, "", &bound); err == nil {
				t.Fatal("old binding admitted a different comparison")
			}
		}
	}
}

func TestLiveDocumentInvestigation(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.setMetadataDB("")
	a := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'held','2026-05-10'),(2,'open','2026-05-11'),(3,'open','2026-05-12')`); err != nil {
		t.Fatal(err)
	}
	b := captureOrders(t, s, ctx, a.Document.DocumentRef)
	p := documentChatRequest{DocumentSelection: gjagent.DocumentSelection{DocumentRef: a.Document.DocumentRef, Capture: a.Capture, Block: "metric", Compare: &gjagent.DocumentReportRef{DocumentRef: b.Document.DocumentRef, Capture: b.Capture}}}
	req := gjagent.Request{Instruction: "Using just these two saved reports, what was the order count before and after, and can you tell what caused the difference? Use digits.", Capabilities: s.agentCapabilityProfile(ctx)}
	run, err := s.prepareThreadRunWith(ctx, f.tid, &req, threadRunOptions{Interactive: true, Document: &p})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := s.agentRunnerBeforeBudget(readOnlyAgentConfig(gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120}))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
	t.Log(resp.Answer)
	if err != nil || resp.Status != gjagent.StatusAnswered || resp.DocumentSelection == nil || resp.Document != nil || !regexp.MustCompile(`\b0\b`).MatchString(resp.Answer) || !regexp.MustCompile(`\b3\b`).MatchString(resp.Answer) || !regexp.MustCompile(`(?i)\b(no|not|cannot|can.t|unknown|insufficient|isn.t|don.t|doesn.t|unable|lack|neither|couldn.t)\b`).MatchString(resp.Answer) {
		t.Fatal("expected the two captured counts and a limit on causal claims", resp.Status, err)
	}

	s.conf().Agent = gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120}
	review := reportRule{Metric: "metric", Operator: "above", Threshold: "2", Investigate: true}.check(a, b)
	r := documentReportRunner{s: s}
	r.investigate(ctx, a, b, review, b.Capture)
	t.Log(review.Finding)
	if review.Outcome != "matched" || !regexp.MustCompile(`\b3\b`).MatchString(review.Finding) || !regexp.MustCompile(`\b0\b`).MatchString(review.Finding) {
		t.Fatal("expected the scheduled finding to state verified baseline and current counts")
	}
}

func TestReportLiveFindingRechecksOwnerAndScope(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	rule := reportRule{Metric: "metric", Operator: "changed", Live: true}
	if rule.valid(v.Document) {
		t.Fatal("live reads require an investigation")
	}
	rule.Investigate = true
	v.Snapshot.Review = &reportReview{Rule: rule, Finding: "private breakdown", Binding: s.reportFindingBinding(ctx, v)}
	saved, err := s.captureDocument(ctx, v, v.Snapshot.Digest)
	if err != nil {
		t.Fatal(err)
	}
	check := func(view documentView, want string) {
		t.Helper()
		opened, err := s.openCapture(ctx, view, saved.Capture)
		if err != nil || opened.Snapshot.Review == nil || opened.Snapshot.Review.Binding != "" || opened.Snapshot.Review.Finding != want {
			t.Fatalf("review %+v err %v", opened.Snapshot.Review, err)
		}
	}
	check(v, "private breakdown")
	changed := v
	changed.Access.Grant += "replacement"
	check(changed, "")
	s.conf().storeVersion += "changed"
	check(v, "")
}

func TestLiveReviewReportBreakdown(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("scripts/agent-review-eval.sh")
	}
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.setMetadataDB("")
	liveReviewConfig(s.conf())
	before := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders (id,status,updated_at) VALUES (1,'held','2026-05-10'),(2,'open','2026-05-11'),(3,'open','2026-05-12')"); err != nil {
		t.Fatal(err)
	}
	after := captureOrders(t, s, ctx, before.Document.DocumentRef)
	if _, err := db.Exec("UPDATE orders SET status='dispatched' WHERE id IN (2,3)"); err != nil {
		t.Fatal(err)
	}
	review := reportRule{Metric: "metric", Operator: "above", Threshold: "2", Investigate: true, Live: true}.check(before, after)
	r := documentReportRunner{s: s}
	r.investigate(ctx, before, after, review, after.Capture)
	t.Log(review.Finding)
	if review.Binding == "" || !strings.Contains(strings.ToLower(review.Finding), "dispatched") || !regexp.MustCompile(`\b3\b`).MatchString(review.Finding) || !regexp.MustCompile(`\b2\b`).MatchString(review.Finding) {
		t.Fatal("expected the captured count and the new status breakdown available only from a live lookup")
	}
}
