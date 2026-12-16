package agent

import (
	"context"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

// programRuntime counts the look-ups and queries a run makes, and remembers
// how many model calls had been made when each query ran.
type programRuntime struct {
	fakeRuntime
	client       *recordingClient
	lookups      int
	queries      int
	queryAtCalls []int
	queryErr     error
}

func (r *programRuntime) QueryCatalog(ctx context.Context, args map[string]any) (any, error) {
	if len(detailIDsFromArgs(args)) != 0 {
		r.lookups++
	}
	return r.fakeRuntime.QueryCatalog(ctx, args)
}

func (r *programRuntime) ExecuteGraphQL(_ context.Context, args map[string]any) (any, error) {
	r.queries++
	r.queryAtCalls = append(r.queryAtCalls, len(r.client.calls))
	if r.queryErr != nil {
		err := r.queryErr
		r.queryErr = nil
		return nil, err
	}
	return map[string]any{"data": map[string]any{"accounts": []any{map[string]any{"id": 1, "name": "Meridian Robotics"}}}}, nil
}

const (
	// The program models write: look up, query and finish in one go.
	oneProgram     = `{"javascriptCode":"const d = await query_catalog({id:'table:app:main.accounts'}); const r = await execute_graphql({query:'query { accounts { id name } }'}); await final('Answer from the rows.', {rows: r.data});"}`
	queryAndFinish = `{"javascriptCode":"const r = await execute_graphql({query:'query { accounts { id name } }'}); await final('Answer from the rows.', {rows: r.data});"}`
	reply          = `{"status":"answered","answer":"Meridian Robotics"}`
)

func runOneProgram(t *testing.T, rt *programRuntime, responses ...string) *recordingClient {
	t.Helper()
	rec := &recordingClient{responses: responses}
	rt.client = rec
	runner := newAgent(
		Config{Provider: "openai", APIKeyEnv: "GRAPHJIN_UNUSED", TimeoutSeconds: 50, MaxSteps: 6},
		rt,
		WithClientFactory(func(Config) (ax.AIClient, error) { return rec, nil }),
	)
	if _, err := runner.Run(context.Background(), Request{Instruction: "Which accounts do we have?", Capabilities: profileWithRoleAndRoots("user")}); err != nil {
		t.Fatal(err)
	}
	return rec
}

// The whole program runs in one block: the query is sent in the same model
// call that asked for the table's detail.
func TestAOneProgramRunsTheLookupAndTheQueryTogether(t *testing.T) {
	rt := &programRuntime{}
	rec := runOneProgram(t, rt, oneProgram, reply)
	if rt.lookups != 1 || rt.queries != 1 || rt.queryAtCalls[0] != 1 {
		t.Fatalf("lookups=%d queries=%d ran after %v model calls; want one program doing both", rt.lookups, rt.queries, rt.queryAtCalls)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("%d model calls, want 2", len(rec.calls))
	}
}

// The prompt advertises each function under Ax's qualified name as well as
// the bare one GraphJin's instructions use. The function must be given its
// query by either spelling.
func TestAFunctionGetsItsArgumentsByEitherName(t *testing.T) {
	const query = "query { accounts { id name } }"
	for _, name := range []string{"execute_graphql", axFlatFunctionNamespace + ".execute_graphql"} {
		lookup := `const d = await query_catalog({id:'table:app:main.accounts'});`
		run := ` const r = await ` + name + `({query:'` + query + `'}); await final('Answer from the rows.', {rows: r.data});`
		responses := []string{`{"javascriptCode":"` + lookup + run + `"}`, reply}
		rt := &queryRecordingRuntime{}
		rec := &recordingClient{responses: responses}
		rt.client = rec
		runner := newAgent(
			Config{Provider: "openai", APIKeyEnv: "GRAPHJIN_UNUSED", TimeoutSeconds: 50, MaxSteps: 6},
			rt,
			WithClientFactory(func(Config) (ax.AIClient, error) { return rec, nil }),
		)
		if _, err := runner.Run(context.Background(), Request{Instruction: "Which accounts do we have?", Capabilities: profileWithRoleAndRoots("user")}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(rt.got) != 1 || rt.got[0] != query {
			t.Errorf("called as %s: the function was given %q, want its query", name, rt.got)
		}
	}
}

// Ax writes the standing instructions for the stage that writes code. Ax
// v25.4.14 and v25.4.15 told every run to write one call and end the block:
// every suite here passed, and the data agent took two to three times the
// steps (45 questions on gpt-6-luna, 2026-11-29: 31 to 34 answered in one
// step before, 1 after). So the wording each kind of run is given is checked
// here. A reworded Ax fails this test; read the new wording before changing
// the phrases.
func TestAOneProgramRunIsNotToldToEndTheBlockAfterACall(t *testing.T) {
	const pause, together = "end the block", "can appear alongside other code"
	off := runOneProgram(t, &programRuntime{}, oneProgram, reply)
	prompt := dumpAXValue(off.calls[0].values)
	if strings.Contains(prompt, pause) || !strings.Contains(prompt, together) {
		t.Errorf("one program: told to end the block after a call: %v, told calls can share a block: %v; want false and true",
			strings.Contains(prompt, pause), strings.Contains(prompt, together))
	}
}

// Adaptive context can shorten a large observation. The next request must
// retain both the omission marker and the runtime's recovery advice.
func TestALongStepOutputSaysItWasCutAndHow(t *testing.T) {
	const notice = "log a slice or fewer fields instead"
	long := `{"javascriptCode":"const d = await query_catalog({id:'table:app:main.accounts'}); console.log('x'.repeat(20000));"}`
	rec := runOneProgram(t, &programRuntime{}, long, queryAndFinish, reply)
	if len(rec.calls) < 2 {
		t.Fatalf("model calls: %d, want the step after the long output", len(rec.calls))
	}
	prompt := dumpAXValue(rec.calls[1].values)
	if !strings.Contains(prompt, notice) {
		t.Errorf("the step after a 20,000 character output is not told it was cut (longest run of x: %d)", longestRun(prompt, 'x'))
	}
	if !strings.Contains(prompt, "[... middle omitted ...]") || longestRun(prompt, 'x') == 0 {
		t.Error("compacted output must retain an excerpt and explicitly mark the omission")
	}
}

// queryRecordingRuntime keeps the query each execute_graphql call was given.
type queryRecordingRuntime struct {
	programRuntime
	got []string
}

func (r *queryRecordingRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	r.got = append(r.got, stringFromMap(args, "query"))
	return r.programRuntime.ExecuteGraphQL(ctx, args)
}

func longestRun(s string, c byte) int {
	best, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			run++
			if run > best {
				best = run
			}
			continue
		}
		run = 0
	}
	return best
}
