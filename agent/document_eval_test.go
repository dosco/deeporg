package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func docEvalFixture() WorkDocument {
	d := WorkDocument{DocumentRef: DocumentRef{"example", 2}, Title: "Business review"}
	for i, title := range []string{"Sales pipeline", "Warehouse coverage", "Regional outlook", "Subscription churn", "Delivery risks", "Return rates", "Marketing costs", "Hiring forecast"} {
		d.Blocks = append(d.Blocks, DocumentBlock{ID: fmt.Sprintf("b%d", i), Kind: "markdown", Title: title, Text: strings.Repeat("Preserve the original analysis and supporting detail. ", 9)})
	}
	return d
}

func TestDocumentPatch(t *testing.T) {
	d := docEvalFixture()
	rename := DocumentPatch{Rename: map[string]string{"b2": "Sales outlook"}}
	renamed, err := d.Apply(rename, nil)
	if err != nil || !rename.targetsOnly("b2") || rename.targetsOnly("b1") || renamed.Blocks[2].Text != d.Blocks[2].Text || renamed.Blocks[2].Title != "Sales outlook" {
		t.Fatal(renamed, err)
	}
	for _, p := range []DocumentPatch{
		{Remove: []string{"absent"}}, {Put: []DocumentBlock{d.Blocks[0], d.Blocks[0]}}, {Order: []string{"b1"}},
		{Put: []DocumentBlock{{ID: "a", Kind: "metric", Source: "fake", Field: "id"}}},
		{Put: []DocumentBlock{{ID: "a", Kind: "markdown", Text: "x", Mark: "line"}}},
	} {
		if _, err := d.Apply(p, nil); err == nil {
			t.Fatal("accepted malformed patch", p)
		}
	}
	if _, err := decodeDocumentPatch(`{"id":"x"}`); err == nil {
		t.Fatal("accepted unknown property")
	}
	q := DocumentDefinition{"sales", "query { sales(order_by:{day:asc},limit:15){day sum_amount} }"}
	next, err := d.Apply(DocumentPatch{Put: []DocumentBlock{{ID: "trend", Kind: "chart", Mark: "line", X: "day", Y: "sum_amount", Source: "sales"}, {ID: "table", Kind: "table", Fields: []string{"day", "sum_amount"}, Source: "sales"}}}, []DocumentDefinition{q})
	if err != nil || len(next.Definitions) != 1 || next.Revision != 3 || !reflect.DeepEqual(d, docEvalFixture()) {
		t.Fatal(next, err)
	}
}

func TestDocumentPrefetch(t *testing.T) {
	for _, mode := range []string{"off", "selected", "ranked", "miss", "named", "no_match", "error"} {
		t.Run(mode, func(t *testing.T) {
			g := DocumentGoal{Document: docEvalFixture(), Instruction: "change regional outlook"}
			if mode == "miss" {
				g.Instruction = "change the outlook for the region"
			}
			if mode == "named" {
				g.Instruction = "update Warehouse coverage, then change REGIONAL outlook. Keep the other blocks."
			}
			if mode == "selected" {
				g.Selected = "b2"
			}
			cfg := Config{Selection: SelectionConfig{Documents: mode != "off", Provider: "openai", APIKeyEnv: "TEST_KEY", Model: "test"}}
			want := g.Document.Blocks[2]
			want.Text = "Changed"
			factory := func(sig string, _ map[string]ax.Value) Program {
				if strings.Contains(sig, "slot0") {
					if mode == "error" {
						return &fakeProgram{err: errors.New("timeout")}
					}
					scores := map[string]ax.Value{}
					for i := range g.Document.Blocks {
						scores[fmt.Sprintf("slot%d", i)] = ax.Object("value", 0)
					}
					k := "slot2"
					if mode == "miss" || mode == "named" {
						k = "slot1"
					}
					if mode != "no_match" {
						scores[k] = ax.Object("value", 3)
					}
					return &fakeProgram{output: scores, onForward: func(p *fakeProgram) {
						if strings.Contains(stringify(p.forwardValues), "original analysis") {
							t.Fatal("leaked full content to selector")
						}
					}}
				}
				return &fakeProgram{output: map[string]ax.Value{"patch": stringify(DocumentPatch{Put: []DocumentBlock{want}})}}
			}
			d, stats, err := DraftDocument(context.Background(), cfg, g, WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }), WithSelectionProgramFactory(factory))
			if err != nil || d.Blocks[2].Text != "Changed" || stats.Fallback != (mode == "error") || stats.NoMatch != (mode == "no_match") || (stats.DecisionCalls == 0) != (mode == "off" || mode == "selected") || (stats.AuthorCalls == 2) != (mode == "miss") {
				t.Fatalf("%+v %v", stats, err)
			}
			if mode == "named" {
				if !slices.Equal(stats.Loaded, []string{"b1", "b2"}) {
					t.Fatal(stats)
				}
			} else if mode == "selected" || mode == "ranked" {
				if !slices.Equal(stats.Loaded, []string{"b2"}) {
					t.Fatal(stats)
				}
			} else if len(stats.Loaded) != len(g.Document.Blocks) {
				t.Fatal(stats)
			}
		})
	}
}

func salesDocFixture() WorkDocument {
	d := docEvalFixture()
	d.Definitions = []DocumentDefinition{{"daily", "query { sales(order_by:{day:asc},limit:31){day sum_amount} }"}}
	d.Blocks = append(d.Blocks, DocumentBlock{ID: "salesChart", Title: "Daily sales", Kind: "chart", Source: "daily", Mark: "line", X: "day", Y: "sum_amount"},
		DocumentBlock{ID: "salesTable", Title: "Daily sales details", Kind: "table", Source: "daily", Fields: []string{"day", "sum_amount"}})
	return d
}

func TestDocumentPrefetchSharedDefinition(t *testing.T) {
	d := salesDocFixture()
	groups := documentCandidates(d.Blocks)
	if len(groups) != 9 || !strings.Contains(groups[8].summary, "line chart") || !strings.Contains(groups[8].summary, "table") {
		t.Fatal(groups)
	}
	for _, index := range []int{8, 9} {
		got := documentDependencies(d, []DocumentBlock{d.Blocks[index]})
		if !reflect.DeepEqual(got, d.Blocks[8:]) {
			t.Fatal(got)
		}
	}
}

func TestDocumentAuthorSourceReferences(t *testing.T) {
	// The author sees typed bindings and local names only. The stored IDs
	// survive a repair and remain authoritative, even if a name collides.
	old := DocumentDefinition{"s2", `query { sales { count_id } }`}
	fresh := DocumentDefinition{"qb685ba21036de0f0", `query Report($filter_zone:String!){sales(where:{zone:{eq:$filter_zone}}){count_id}}`}
	g := DocumentGoal{
		Instruction: "Add a zone input and filter the order count.",
		Document: WorkDocument{Title: "Pulse", Definitions: []DocumentDefinition{old}, Blocks: []DocumentBlock{
			{ID: "orders", Title: "Orders", Kind: "metric", Source: old.ID, Field: "count_id"},
			{ID: "notes", Kind: "markdown", Text: "Initial analysis"},
		}},
		Available: []DocumentDefinition{fresh}, Defaults: map[string]map[string]any{fresh.ID: {"filter_zone": "East"}},
	}
	count := g.Document.Blocks[0]
	count.Source = "s2"
	ctrl := DocumentBlock{Kind: "control", ID: "area", Title: "Zone", Control: &DocumentControl{Type: "text", Variable: "filter_zone", Default: "East"}}
	calls := 0
	factory := func(sig string, _ map[string]ax.Value) Program {
		calls++
		if sig != documentSignature {
			t.Fatal("unexpected selector or author")
		}
		p := DocumentPatch{Put: []DocumentBlock{ctrl, count}}
		if calls == 1 {
			p.Put[1].Source = "s9"
		}
		return &fakeProgram{output: map[string]ax.Value{"patch": stringify(p)}, onForward: func(p *fakeProgram) {
			projection := stringify(p.forwardValues["document"])
			if strings.Contains(projection, fresh.ID) || strings.Contains(projection, "query Report") || !strings.Contains(projection, `"source":"s1"`) || !strings.Contains(projection, `"observed":"East"`) || !strings.Contains(projection, `"variable":"filter_zone"`) {
				t.Fatal(projection)
			}
		}}
	}
	next, stats, err := DraftDocument(t.Context(), Config{}, g, WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }), WithSelectionProgramFactory(factory))
	if err != nil || calls != 2 || stats.Author != DocumentAuthorGen || stats.DecisionCalls != 0 || !slices.Equal(next.Definitions, []DocumentDefinition{fresh}) || next.Blocks[0].Source != fresh.ID || g.Document.Blocks[0].Source != old.ID {
		t.Fatal(next, stats, err)
	}
}

func TestDocumentRepairGroupedMetric(t *testing.T) {
	g := DocumentGoal{Document: salesDocFixture(), Instruction: "Add a total sales amount", Available: []DocumentDefinition{{ID: "total", Query: `query { sales { sum_amount } }`}}}
	count := 0
	factory := func(sig string, _ map[string]ax.Value) Program {
		count++
		metric := DocumentBlock{ID: "sum", Kind: "metric", Field: "sum_amount", Source: fmt.Sprintf("s%d", count)}
		return &fakeProgram{output: map[string]ax.Value{"patch": stringify(DocumentPatch{Put: []DocumentBlock{metric}})}, onForward: func(p *fakeProgram) {
			if count == 2 && !strings.Contains(stringify(p.forwardValues), "source s1 is grouped") {
				t.Fatal("missing correction")
			}
		}}
	}
	next, stats, err := DraftDocument(t.Context(), Config{}, g, WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }), WithSelectionProgramFactory(factory))
	if err != nil || stats.AuthorCalls != 2 || next.Blocks[len(next.Blocks)-1].Source != "total" {
		t.Fatal(next, stats, err)
	}
}

type documentRecorder struct {
	last  DocumentRequest
	calls int
	reply DocumentReply
}

func (d *documentRecorder) DocumentTool(_ context.Context, request DocumentRequest) (DocumentReply, error) {
	d.last = request
	d.calls++
	return d.reply, nil
}

func TestDocumentLeadHandoff(t *testing.T) {
	const goal = `Create a separate private document called Dispatch. Include a note "Check dates", an order form and a scrolling orders table.`
	var docs documentRecorder
	var delegated DelegateRequest
	lead := &Lead{Documents: &docs, delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		delegated = d
		return Response{Status: StatusAnswered}, nil
	}}
	run := &leadRun{lead: lead}
	for _, tool := range run.documentTools(t.Context(), nil, goal) {
		if tool.Name == "create_document" {
			if _, err := tool.Handler(map[string]ax.Value{"instruction": "Create an order form."}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if docs.last.Instruction != goal {
		t.Fatalf("lost requested content: %q", docs.last.Instruction)
	}
	const question = "List orders by id."
	run.runOne(t.Context(), 1, question, run.codeOnlyReads())
	if !delegated.ReadOnly || !strings.HasPrefix(delegated.Question, question) || !strings.Contains(delegated.Question, documentReadInstruction) {
		t.Fatal(delegated)
	}
	// Merely mentioning a document or subscription is not an editing turn.
	plain := &leadRun{lead: lead}
	plain.documentTools(t.Context(), nil, "How many subscriptions mention this document?")
	plain.runOne(t.Context(), 1, question, plain.codeOnlyReads())
	if delegated.ReadOnly || delegated.Question != question {
		t.Fatal(delegated)
	}
}

func TestDocumentSelectionRetryKeepsSave(t *testing.T) {
	ref := DocumentRef{ID: "dispatch", Revision: 2}
	saved := DocumentRef{ID: ref.ID, Revision: 3}
	p := &DocumentSelection{DocumentRef: ref, Block: "plan", Cell: "A3", Edit: true}
	target := &DocumentRequest{Tool: "edit_document", DocumentRef: ref, Selected: p.Block, Selection: p}
	const goal = "Change this formula to =(A1-1)*A2 and format it as an integer."
	receipt := map[string]any{"saved": true, "revision": 3}
	docs := &documentRecorder{reply: DocumentReply{Ref: &saved, Value: receipt}}
	run := &leadRun{lead: &Lead{Documents: docs}}
	tool := run.documentTools(t.Context(), target, goal)[0]
	for range 2 {
		result, err := tool.Handler(map[string]ax.Value{"instruction": goal})
		if err != nil || !reflect.DeepEqual(result, receipt) {
			t.Fatalf("lost original receipt: %v, %v", result, err)
		}
	}
	other, err := tool.Handler(map[string]ax.Value{"instruction": "Clear this cell"})
	if err != nil || mapValue(other)["error"] == nil || docs.calls != 1 || docs.last.Instruction != goal {
		t.Fatalf("unexpected second edit: %v, %v, %d calls", other, err, docs.calls)
	}
	resp := Response{Status: StatusBlocked, Answer: "The formula was not saved."}
	run.settleDocumentEdit(&resp)
	resp = run.finish(resp, nil)
	if resp.Document == nil || *resp.Document != saved || resp.Status != StatusAnswered || !strings.Contains(resp.Answer, "Saved revision 3") {
		t.Fatalf("misreported saved revision: %+v", resp)
	}
}

func TestDocumentRefreshHandoff(t *testing.T) {
	ref := DocumentRef{ID: "orders", Revision: 4}
	docs := &documentRecorder{reply: DocumentReply{Ref: &ref, Capture: "week2", Value: map[string]any{"saved": true}}}
	run := &leadRun{lead: &Lead{Documents: docs}}
	for _, tool := range run.documentTools(t.Context(), nil, "Could you update my weekly Orders report?") {
		switch tool.Name {
		case "create_document":
			t.Fatal("a refresh could create another document")
		case "refresh_document":
			for range 2 {
				if _, err := tool.Handler(map[string]ax.Value{"id": ref.ID, "revision": 4, "rolling": "last_week"}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	resp := run.finish(Response{}, nil)
	if !run.readOnly || docs.calls != 1 || docs.last.DocumentRef != ref || docs.last.Rolling != "last_week" || resp.Document == nil || *resp.Document != ref || mapValue(resp.Evidence)["document_capture"] != "week2" {
		t.Fatal(docs, resp)
	}
}
