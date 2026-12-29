package agent

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func documentStageResponse(content string) ax.Value {
	return ax.Object("results", ax.Array(ax.Object("content", content, "function_calls", ax.Array())),
		"model_usage", ax.Object("tokens", ax.Object("promptTokens", 100, "completionTokens", 10, "totalTokens", 110)))
}

// Run the actual AxAgent dispatch, replacing only the model transport. The
// executor deliberately proposes the wrong title in its handoff. The response
// should depend only on the patch the responder actually generated.
func TestDocumentAxAgentResponder(t *testing.T) {
	g := DocumentGoal{Document: salesDocFixture(), Instruction: "Rename the selected graph to Sales trend.", Selected: "salesChart"}
	task := documentStageResponse(`{"completion":"Retitle salesChart"}`)
	plan := documentStageResponse(`{"completion":"Rename salesChart to actor output"}`)
	patch := func(id string) ax.Value {
		return documentStageResponse(stringify(map[string]any{"patch": stringify(DocumentPatch{Rename: map[string]string{id: "Sales trend"}})}))
	}
	for _, mode := range []string{"first", "repair", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			client := &scriptedLeadClient{}
			if mode != "first" {
				client.responses = append(client.responses, task, plan, patch("salesTable"))
			}
			target := "salesChart"
			if mode == "rejected" {
				target = "salesTable"
			}
			client.responses = append(client.responses, task, plan, patch(target))
			cfg := Config{DocumentAuthor: DocumentAuthorAgent, Lead: LeadConfig{Model: "author-model"}, Selection: SelectionConfig{Documents: true}}
			d, s, err := DraftDocument(t.Context(), cfg, g, WithClientFactory(func(c Config) (ax.AIClient, error) {
				if c.Model != "author-model" {
					t.Fatalf("wrong model %q", c.Model)
				}
				return client, nil
			}))
			wantCalls := 1
			if mode != "first" {
				wantCalls++
			}
			if s.AuthorCalls != wantCalls || s.DistillerCalls != wantCalls || s.ExecutorCalls != wantCalls || s.ResponderCalls != wantCalls || s.Usage.LLMCalls != int64(3*wantCalls) || s.Usage.TotalTokens != int64(330*wantCalls) || s.DecisionCalls != 0 {
				t.Fatalf("stages: %+v error %v", s, err)
			}
			if !slices.Equal(s.Loaded, []string{"salesChart", "salesTable"}) {
				t.Fatal(s.Loaded)
			}
			if len(client.requests) != 3*wantCalls || !strings.Contains(client.requests[2], "actor output") || !strings.Contains(client.requests[2], "Return a single JSON object as patch") {
				t.Fatal("missing responder contract or handoff")
			}
			for _, request := range client.requests {
				if strings.Contains(request, "original analysis") || strings.Contains(request, "query { sales") || strings.Contains(request, "inspect_block") {
					t.Fatal("selected edit exposed unrelated content, a raw query or inspection tools")
				}
			}
			if mode == "rejected" {
				if err == nil || d.Revision != 0 {
					t.Fatal("accepted edit outside selection", d)
				}
				return
			}
			want := salesDocFixture()
			want.Revision++
			want.Blocks[8].Title = "Sales trend"
			if err != nil || !reflect.DeepEqual(d, want) {
				t.Fatal("wrong responder edit", err, d)
			}
		})
	}
}

func TestDocumentInspectionScope(t *testing.T) {
	g := salesDocFixture()
	s := DocumentStats{Loaded: []string{"b1"}}
	tool := documentInspectTool(g.Blocks, &s, 0)
	read := func(id string) string {
		v, err := tool.Handler(ax.Object("id", id))
		if err != nil {
			t.Fatal(err)
		}
		return v.(string)
	}
	denied := read("unknown")
	if read("b1") != denied {
		t.Fatal("repeated load")
	}
	body := read("salesChart")
	if !strings.Contains(body, "Daily sales") || strings.Contains(body, "query") || read("salesChart") != denied || s.Inspections != 1 || s.ContextBytes != len(body) {
		t.Fatal(body, s)
	}
	tool = documentInspectTool(g.Blocks, &s, 96*1024-1)
	if read("b3") != denied || s.Inspections != 1 {
		t.Fatal("exceeded budget", s)
	}
}

func TestDocumentInvalidAuthor(t *testing.T) {
	_, s, err := DraftDocument(context.Background(), Config{DocumentAuthor: "other"}, DocumentGoal{Instruction: "create"})
	if err == nil || s.AuthorCalls != 0 {
		t.Fatal(err, s)
	}
}

func TestDocumentAxAgentInspection(t *testing.T) {
	g := DocumentGoal{Document: docEvalFixture(), Instruction: "Replace the section about prospects for the region with Regional update."}
	g.Document.Blocks[2].Text = "Regional original"
	replacement := g.Document.Blocks[2]
	replacement.Text = "Regional update."
	fetch := ax.Object("id", "read", "type", "function", "function", ax.Object("name", "inspect_block", "params", ax.Object("id", "b2")))
	client := &scriptedLeadClient{responses: []ax.Value{
		documentStageResponse(`{"completion":"Update regional outlook"}`),
		ax.Object("results", ax.Array(ax.Object("function_calls", ax.Array(fetch)))),
		documentStageResponse(`{"completion":"Change b2. Its heading is Regional outlook and body is Regional original."}`),
		documentStageResponse(stringify(map[string]any{"patch": stringify(DocumentPatch{Put: []DocumentBlock{replacement}})})),
	}}
	cfg := Config{DocumentAuthor: DocumentAuthorAgent, Selection: SelectionConfig{Documents: true, Provider: "typesafe", APIKeyEnv: "TEST_KEY"}}
	d, s, err := DraftDocument(t.Context(), cfg, g, WithClientFactory(func(Config) (ax.AIClient, error) { return client, nil }), WithSelectionProgramFactory(func(_ string, _ map[string]ax.Value) Program {
		scores := map[string]ax.Value{}
		for i := range g.Document.Blocks {
			scores[fmt.Sprintf("slot%d", i)] = ax.Object("value", 0)
		}
		scores["slot0"] = ax.Object("value", 3)
		return &fakeProgram{output: scores}
	}))
	if err != nil || s.AuthorCalls != 1 || s.Inspections != 1 || d.Blocks[2].Text != replacement.Text || len(client.requests) != 4 || !strings.Contains(client.requests[1], "inspect_block") || strings.Contains(client.requests[1], "Regional original") || !strings.Contains(client.requests[2], "Regional original") {
		t.Fatalf("missing block retrieval: %+v, err=%v requests=%d", s, err, len(client.requests))
	}
}

func TestDocumentAxAgentLargeSheetProjection(t *testing.T) {
	c := spreadsheetCases()[5]
	c.goal.Document.Blocks[0].Text = strings.Repeat("Keep the budget notes. ", 290)
	client := &scriptedLeadClient{responses: []ax.Value{
		documentStageResponse(`{"completion":"Adjust the scenario"}`),
		documentStageResponse(`{"completion":"Apply the requested changes"}`),
		documentStageResponse(stringify(map[string]any{"patch": stringify(c.want)})),
	}}
	got, stats, err := DraftDocument(t.Context(), Config{DocumentAuthor: DocumentAuthorAgent}, c.goal, WithClientFactory(func(Config) (ax.AIClient, error) { return client, nil }))
	if err != nil || c.check(got) != nil || stats.ContextBytes <= 8000 || len(client.requests) != 3 {
		t.Fatal(stats, err)
	}
	if !strings.Contains(client.requests[2], "=MAX(B2:D2)-MIN(B2:D2)") || !strings.Contains(client.requests[2], "spreadsheet_contract") {
		t.Fatal("responder lost the sheet or its edit contract")
	}
}

// A mixed request previously reached the responder as two spreadsheets,
// with the shared-source metrics collapsed into an empty sheet.
func TestDocumentAxAgentMixedCreation(t *testing.T) {
	var c documentCase
	for _, candidate := range rollingCases() {
		if candidate.name == "rolling-create-scenario" {
			c = candidate
			break
		}
	}
	if len(c.want.Put) != 3 {
		t.Fatal("missing mixed creation case")
	}
	patch := c.want
	patch.Period = nil // The service supplies the reviewed dates.
	patch.Put = slices.Clone(patch.Put)
	patch.Put[0].Source, patch.Put[1].Source = "s1", "s1"
	client := &scriptedLeadClient{responses: []ax.Value{
		documentStageResponse(`{"completion":"Make two sales metrics and a local spreadsheet"}`),
		documentStageResponse(`{"completion":"Revenue metric, Orders metric, Sensitivity spreadsheet"}`),
		documentStageResponse(stringify(map[string]any{"patch": stringify(patch)})),
	}}
	got, _, err := DraftDocument(t.Context(), Config{DocumentAuthor: DocumentAuthorAgent}, c.goal, WithClientFactory(func(Config) (ax.AIClient, error) { return client, nil }))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.checkCalculatedSheets(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	if len(client.requests) != 3 || !strings.Contains(client.requests[1], "its own metric block") || !strings.Contains(client.requests[2], "Revenue metric, Orders metric, Sensitivity spreadsheet") {
		t.Fatal("mixed block constraints missing from the executor or handoff")
	}
}
