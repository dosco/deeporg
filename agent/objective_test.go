package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestObjectiveDelegation(t *testing.T) {
	var calls []DelegateRequest
	r := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{delegate: func(_ context.Context, d DelegateRequest) (Response, error) {
		calls = append(calls, d)
		return Response{Status: StatusAnswered, Answer: "Created"}, nil
	}}}
	try := func(q string, keep bool) error {
		_, err := r.ask(t.Context(), map[string]ax.Value{"mode": "objective", "questions": ax.Array(q), "keep_open": keep})
		return err
	}
	if try("keep queue low", false) == nil {
		t.Fatal("objectives disabled")
	}
	r.lead.Objectives = true
	r.readOnly = true
	if try("keep queue low", false) == nil {
		t.Fatal("read-only setup")
	}
	r.readOnly = false
	if try("keep queue low", true) == nil {
		t.Fatal("retained a write")
	}
	if err := try("keep queue low", false); err != nil {
		t.Fatal(err)
	}
	if err := try("keep queue low", false); err != nil {
		t.Fatal(err)
	}
	if try("second setup", false) == nil {
		t.Fatal("duplicate setup")
	}
	if len(calls) != 1 || !calls[0].Objective || calls[0].ReadOnly || calls[0].Proposal || calls[0].Compare {
		t.Fatalf("%+v", calls)
	}
	askSpecialist(t, r, "", "read current value", "", false)
	if len(calls) != 2 || !calls[1].ReadOnly {
		t.Fatal("continued with write access")
	}
}
func TestObjectiveGuide(t *testing.T) {
	if !strings.Contains(watchWriteInstruction, "go:objectives") {
		t.Fatal("missing worker guidance")
	}
	for _, question := range []string{"standing objectives", "Keep inspection backlog below 45 panels", "find opportunities to improve roast capacity", "maintain review workload and flag drift", "watch matched balance and propose corrections"} {
		hits, err := GuideHelp(map[string]any{"search": question})
		if err != nil || len(hits.Matches) == 0 || hits.Matches[0].ID != "go:objectives" {
			t.Fatal(question, hits, err)
		}
	}
	guide, err := GuideHelp(map[string]any{"id": "go:objectives"})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"metric_name", "on_drift", "even_when_healthy", "approval", "DiscoverOpportunities"} {
		if !strings.Contains(guide.Guide.Markdown(), token) {
			t.Error(token)
		}
	}
}

// The activity reader consumes these paired entries, including after journal
// replay. A repeated tool call must not count the same assignment twice.
func TestObjectiveDelegationRecords(t *testing.T) {
	for _, status := range []string{StatusAnswered, StatusError} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			run := &leadRun{answered: map[string]leadDelegation{}, lead: &Lead{Objectives: true, delegate: func(ctx context.Context, d DelegateRequest) (Response, error) {
				calls++
				return Response{Status: status, Answer: "private result", TraceID: "private trace", Actions: []any{"first", "second"}}, nil
			}}}
			for range 2 {
				if _, err := run.ask(t.Context(), map[string]ax.Value{"mode": "objective", "questions": ax.Array("private request")}); err != nil {
					t.Fatal(err)
				}
			}
			result := run.finish(Response{Status: StatusAnswered}, nil)
			raw, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			var replay Response
			if err := dec.Decode(&replay); err != nil {
				t.Fatal(err)
			}
			for _, response := range []Response{result, replay} {
				items := response.Data.(map[string]any)["delegations"].([]any)
				refs := response.Evidence.(map[string]any)["delegations"].([]any)
				if calls != 1 || len(items) != 1 || len(refs) != 1 || items[0].(map[string]any)["status"] != status {
					t.Fatalf("calls %d, results %d, references %d", calls, len(items), len(refs))
				}
				id := refs[0].(map[string]any)["delegate"]
				if id != 1 && id != json.Number("1") {
					t.Fatal("invalid delegation index")
				}
			}
			run.permissionsUsed = true
			protected := run.finish(Response{Status: StatusAnswered}, nil)
			if protected.Data != nil || protected.Evidence != nil || protected.Actions != nil {
				t.Fatal("protected turn exposed a worker breakdown")
			}
		})
	}
}
