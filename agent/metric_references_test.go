package agent

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

const (
	primaryMetricRef = "abcb123456789abcdef0123456789abc"
	limitMetricRef   = "763de4bdd9ad504d157efd881a5d65cd"
	typoMetricRef    = "763fe4bdd9ad504d157efd881a5d65cd"
	referenceRequest = "Reduce overdue (saved metric revision " + primaryMetricRef + ") while protecting revenue (saved metric revision " + limitMetricRef + ")."
)

func TestMetricReferencesOnlyUseLabelledLiterals(t *testing.T) {
	for _, tc := range []struct {
		instruction string
		want        []string
	}{
		{referenceRequest, []string{primaryMetricRef, limitMetricRef}},
		{"Metric revision ID: " + limitMetricRef + "; metric_id=" + limitMetricRef, []string{limitMetricRef, limitMetricRef}},
		{`{"metric_id":"` + primaryMetricRef + `"}`, []string{primaryMetricRef}},
		{"approval apr_" + limitMetricRef + " or token " + primaryMetricRef, nil},
		{"parametric id " + primaryMetricRef, nil},
		{"metric revision " + primaryMetricRef + "0", nil},
		{"metric_id=" + limitMetricRef[:31], nil},
		{strings.Repeat("metric id "+limitMetricRef+" ", 9), nil},
	} {
		ctx := map[string]any{metricReferencesKey: []string{"forged"}}
		if ok := bindMetricReferences(ctx, tc.instruction); ok != (tc.want != nil) {
			t.Fatalf("binding for %q = %v", tc.instruction, ok)
		}
		got, _ := ctx[metricReferencesKey].([]string)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("got %v want %v", got, tc.want)
		}
	}
}

func TestMetricReferencesWorkerHandoff(t *testing.T) {
	attached := map[string]any{metricReferencesKey: []string{"forged"}}
	for _, instruction := range []string{referenceRequest, "List the latest subscriptions."} {
		p := &fakeProgram{output: map[string]ax.Value{"status": StatusAnswered, "answer": "ok"}}
		runner := newAgent(Config{TimeoutSeconds: 5}, &fakeRuntime{},
			WithClientFactory(func(Config) (ax.AIClient, error) { return fakeClient{}, nil }),
			WithProgramFactory(func(_ string, options map[string]ax.Value) Program {
				p.options = options
				p.onForward = func(p *fakeProgram) {
					callProgramTool(t, p, toolQueryCatalog, map[string]ax.Value{"id": "help:discovery"})
				}
				return p
			}))
		if _, err := runner.Run(t.Context(), Request{Instruction: instruction, Context: attached}); err != nil {
			t.Fatal(err)
		}
		ctx := mapValue(p.forwardValues["context"])
		_, bound := ctx[metricReferencesKey]
		usage := stringFromMap(mapValue(p.options["runtime"]), "usageInstructions")
		if bound != (instruction == referenceRequest) || strings.Contains(usage, metricReferencesHint) != bound || strings.Contains(usage, limitMetricRef) {
			t.Fatalf("unexpected binding %v or static prompt", bound)
		}
		if !bound {
			continue
		}
		runtime := newGraphJinCodeRuntime(nil, nil, nil)
		session, err := runtime.CreateSession(map[string]ax.Value{"inputs": p.forwardValues}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		session.PatchGlobals(map[string]any{"version": 1, "bindings": map[string]any{}}, nil)
		result := dumpAXValue(session.Execute(`const [primary,limit] = inputs.context._graphjin_metric_ids; console.log(primary + "/" + limit);`, nil))
		if !strings.Contains(result, primaryMetricRef+"/"+limitMetricRef) || strings.Contains(result, "forged") {
			t.Fatalf("missing exact references after handoff: %s", result)
		}
	}
	if attached[metricReferencesKey].([]string)[0] != "forged" {
		t.Fatal("modified caller context")
	}
}

type rejectedComparisonRuntime struct {
	proposingRuntime
	rejected error
}

func (r *rejectedComparisonRuntime) ProposeWrite(_ context.Context, args map[string]any) (any, *Approval, error) {
	r.proposed = append(r.proposed, dumpAXValue(args))
	return nil, nil, r.rejected
}

func TestMetricReferencesFailedComparison(t *testing.T) {
	refusal := errors.New("could not verify this calculation")
	limit := map[string]any{"metric_id": typoMetricRef}
	spec := map[string]any{"constraints": []any{limit}}
	expect := map[string]any{"metric_id": primaryMetricRef, "scenarios": spec}
	base := &rejectedComparisonRuntime{rejected: refusal}
	rt := writeReadyRuntime(base, true)
	rt.state.instruction = referenceRequest
	_, err := rt.ExecuteGraphQL(t.Context(), map[string]any{"query": closeTicket, "expect": expect})
	if !errors.Is(err, refusal) || !strings.Contains(err.Error(), "constraints[0].metric_id") || !strings.Contains(err.Error(), metricReferencesKey) || strings.Contains(err.Error(), limitMetricRef) {
		t.Fatalf("wrong mismatch feedback: %v", err)
	}
	if len(base.proposed) != 1 || !strings.Contains(base.proposed[0], typoMetricRef) || len(base.executed) != 0 || rt.state.pendingApproval != nil {
		t.Fatal("substitution, replay or approval", base)
	}
	if got := comparisonReferenceError(refusal, referenceRequest, dumpAXValue(expect)); got.Error() != err.Error() {
		t.Fatal("JSON form", got)
	}
	limit["metric_id"] = limitMetricRef
	if comparisonReferenceError(refusal, referenceRequest, expect) != refusal {
		t.Fatal("access failure treated as typo")
	}
	expect["metric_id"] = typoMetricRef
	if got := comparisonReferenceError(refusal, referenceRequest, expect); !strings.Contains(got.Error(), "expect.metric_id") {
		t.Fatal(got)
	}
	spec["select"] = "partial"
	if comparisonReferenceError(refusal, referenceRequest, expect) != refusal {
		t.Fatal("guided a submission retry")
	}
	delete(spec, "select")
	if comparisonReferenceError(refusal, "no metric IDs", expect) != refusal {
		t.Fatal("invented reference evidence")
	}
}
