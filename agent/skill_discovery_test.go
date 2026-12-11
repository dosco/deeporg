package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

// The watch_read guide's own shapes, as a model copies them.
const (
	watchReadInboxQuery = `query { gj_watch { id name } gj_watch_event(where: { seen: { eq: false } }, order_by: { created_at: desc }, limit: 20) { id watch_id data_json seen created_at } }`
	watchReadMarkSeen   = `mutation { gj_watch_event(where: { id: { eq: "we:1" } }, update: { seen: true }) { id seen } }`
)

func skillDiscoveryState(skills ...string) *discoveryState {
	state := newDiscoveryState("review the unseen payments watch event and mark it seen")
	state.seedOK = true
	state.noteSkillsInPrompt(skills...)
	return state
}

func finalizeAnswered(state *discoveryState) Response {
	return state.finalize(Response{Status: StatusAnswered, Answer: "One unseen event was reviewed and marked seen."})
}

func hasViolation(state *discoveryState, code string) bool {
	for _, violation := range state.violations {
		if violation.Code == code {
			return true
		}
	}
	return false
}

// A run that loads watch_read and runs the shapes it gives has done the
// discovery that guide promises. Until 2026-12-11 the finalize guard refused it
// for skipping a lookup the guide said it did not need.
func TestWatchReadSkillShapesSatisfyModelDiscovery(t *testing.T) {
	for name, queries := range map[string][]string{
		"guide shapes": {watchReadInboxQuery, watchReadMarkSeen},
		// Commas between fields and arguments are optional, and models
		// write the multi-line form.
		"comma-free multi-line": {
			"query {\n  gj_watch { id name }\n  gj_watch_event(\n    where: { seen: { eq: false } }\n    order_by: { created_at: desc }\n    limit: 20\n  ) { id watch_id data_json seen created_at }\n}",
			"mutation {\n  gj_watch_event(\n    where: { id: { eq: \"we:1\" } }\n    update: { seen: true }\n  ) { id seen }\n}",
		},
		"aliased system roots": {`query { watches: gj_watch { id name } inbox: gj_watch_event(where: { seen: { eq: false } }) { id data_json } }`},
	} {
		t.Run(name, func(t *testing.T) {
			state := skillDiscoveryState(skillWatchRead)
			for _, query := range queries {
				state.recordExecutedRoots(query)
			}
			resp := finalizeAnswered(state)
			if resp.Status != StatusAnswered || hasViolation(state, "model_discovery_required") {
				t.Fatalf("status = %s, violations = %+v; a run that followed watch_read must not be refused for skipping a lookup", resp.Status, state.violations)
			}
			evidence := responseProtocolEvidence(resp)
			if got := evidenceStringSlice(evidence["discovery_by_skill"]); len(got) != 1 || got[0] != skillWatchRead {
				t.Fatalf("discovery_by_skill = %v, want [watch_read]", evidence["discovery_by_skill"])
			}
		})
	}
}

// The guard still holds wherever the guide's shapes do not cover the work.
func TestModelDiscoveryStillRequiredOutsideSkillShapes(t *testing.T) {
	cases := map[string]struct {
		skills  []string
		queries []string
	}{
		// Neither the guide nor a lookup: the run guessed the shapes.
		"no guide, no lookup": {queries: []string{watchReadInboxQuery, watchReadMarkSeen}},
		// An application table is never covered by a system guide.
		"guide plus an application table": {
			skills:  []string{skillWatchRead},
			queries: []string{watchReadInboxQuery, `query { payments(where: { id: { eq: 990004 } }) { id amount_cents } }`},
		},
		"application root behind a system-root alias": {
			skills:  []string{skillWatchRead},
			queries: []string{`query { gj_watch: payments { id } }`},
		},
		"comma-free application table beside the inbox": {
			skills:  []string{skillWatchRead},
			queries: []string{"query {\n  gj_watch_event(where: { seen: { eq: false } }) { id }\n  payments(limit: 1) { id }\n}"},
		},
		// watch_write sends the model to help:watches for its shapes; it
		// promises nothing complete, so the lookup stays required.
		"guide without complete shapes": {
			skills:  []string{skillWatchWrite},
			queries: []string{`mutation { gj_watch(insert: { name: "x" }) { id } }`},
		},
		// Loading the guide is not work: nothing executed.
		"guide but no execution": {skills: []string{skillWatchRead}},
		"unparseable operation": {
			skills:  []string{skillWatchRead},
			queries: []string{`{`},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			state := skillDiscoveryState(tc.skills...)
			for _, query := range tc.queries {
				state.recordExecutedRoots(query)
			}
			resp := finalizeAnswered(state)
			if resp.Status != StatusBlocked || !hasViolation(state, "model_discovery_required") {
				t.Fatalf("status = %s, violations = %+v; want model_discovery_required", resp.Status, state.violations)
			}
			if _, ok := responseProtocolEvidence(resp)["discovery_by_skill"]; ok {
				t.Fatal("a refused run must not record discovery_by_skill")
			}
		})
	}
}

// The discharge sits at the guard; the guard is still registered as blocking.
func TestModelDiscoveryRequiredStaysRegistered(t *testing.T) {
	if !IsBlockingGuardViolationCode("model_discovery_required") {
		t.Fatal("model_discovery_required must stay in blockingGuardViolationCodes")
	}
	if got := skillCompleteShapeRoots(skillWatchRead); len(got) != 2 {
		t.Fatalf("watch_read complete-shape roots = %v", got)
	}
	for _, skill := range builtinSkills {
		for _, root := range skill.completeShapeRoots {
			system := false
			for _, fixed := range fixedSystemRoots {
				system = system || root == fixed
			}
			if !system {
				t.Fatalf("%s lists %q: only gj_* system roots may skip discovery", skill.id, root)
			}
		}
		if len(skill.completeShapeRoots) != 0 && !strings.Contains(skill.content, "shapes here are complete") {
			t.Fatalf("%s lists complete-shape roots but its content does not promise complete shapes", skill.id)
		}
	}
}

type watchInboxRuntime struct {
	fakeRuntime
	executed []string
}

func (r *watchInboxRuntime) ExecuteGraphQL(_ context.Context, args map[string]any) (any, error) {
	query := stringArg(args, "query")
	r.executed = append(r.executed, query)
	if ContainsMutationOperation(query) {
		return map[string]any{"data": map[string]any{"gj_watch_event": map[string]any{"id": "we:1", "seen": true}}}, nil
	}
	return map[string]any{"data": map[string]any{
		"gj_watch": []any{map[string]any{"id": "watch:1", "name": "deeporg_reference_payments_4"}},
		"gj_watch_event": []any{map[string]any{
			"id": "we:1", "watch_id": "watch:1", "seen": false, "created_at": "2026-12-11T07:00:32Z",
			"data_json": map[string]any{"payments": []any{map[string]any{"id": 990004, "amount_cents": 1000}}},
		}},
	}}, nil
}

// Drives the replayed delivery path through real Ax: load watch_read, run its
// read (the engine supplies the system-root contract and asks for a re-run),
// run it again, mark the event seen, final. The same program without the
// guide is still refused.
func TestRealAxWatchReadSkillPathIsNotRefused(t *testing.T) {
	read := `const r = await execute_graphql({query:'` + watchReadInboxQuery + `'}); console.log(JSON.stringify(r.data));`
	mark := `const m = await execute_graphql({query:'mutation { gj_watch_event(where: { id: { eq: \"we:1\" } }, update: { seen: true }) { id seen } }'}); await final('Report the unseen payments-watch event and confirm it was marked seen.', {event: 'we:1', seen: m.data.gj_watch_event.seen});`
	for _, tc := range []struct {
		name        string
		loadGuide   bool
		wantRefusal bool
	}{
		{name: "guide loaded", loadGuide: true},
		{name: "no guide, no lookup", wantRefusal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var responses []string
			if tc.loadGuide {
				responses = append(responses, `{"javascriptCode":"await discover({skills:['watch_read']});"}`)
			}
			responses = append(responses,
				`{"javascriptCode":"`+read+`"}`,
				`{"javascriptCode":"`+read+`"}`,
				`{"javascriptCode":"`+mark+`"}`,
				`{"status":"answered","answer":"Event we:1 on deeporg_reference_payments_4 showed payment 990004 for 1000 cents; it is now marked seen."}`,
			)
			rec := &scriptedClient{responses: responses}
			runtime := &watchInboxRuntime{}
			runner := newAgent(
				Config{Provider: "openai", APIKeyEnv: "GRAPHJIN_UNUSED", TimeoutSeconds: 50, MaxSteps: 8},
				runtime,
				WithClientFactory(func(Config) (ax.AIClient, error) { return rec, nil }),
			)
			resp, err := runner.Run(context.Background(), Request{
				Instruction:  "review the unseen payments watch event and mark it seen",
				Capabilities: profileWithRoleAndRoots("user", systemRootWatch, systemRootWatchEvent),
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			marked := false
			for _, query := range runtime.executed {
				marked = marked || ContainsMutationOperation(query)
			}
			if !marked {
				t.Fatalf("the scripted run never reached the mark-seen mutation; executed %v, status %s, errors %+v", runtime.executed, resp.Status, resp.Errors)
			}
			refused := responseHasProtocolError(resp, "model_discovery_required")
			if tc.wantRefusal {
				if !refused || resp.Status != StatusBlocked {
					t.Fatalf("status = %s, errors = %+v; a run with neither the guide nor a lookup must stay refused", resp.Status, resp.Errors)
				}
				return
			}
			if refused || resp.Status != StatusAnswered {
				t.Fatalf("status = %s, errors = %+v; the guide-following run was refused", resp.Status, resp.Errors)
			}
			if got := evidenceStringSlice(responseProtocolEvidence(resp)["discovery_by_skill"]); len(got) != 1 || got[0] != skillWatchRead {
				t.Fatalf("discovery_by_skill = %v", got)
			}
		})
	}
}

// scriptedClient replays responses in order; past the script it ends the
// stage with final(), and past a cap it fails so a loop cannot hang the test.
type scriptedClient struct {
	calls     int
	responses []string
}

func (c *scriptedClient) Chat(_ context.Context, values map[string]ax.Value, _ map[string]ax.Value) (ax.Value, error) {
	c.calls++
	if c.calls > 16 {
		return nil, fmt.Errorf("scripted client: too many calls")
	}
	content := `{"javascriptCode":"await final('done', {})"}`
	if c.calls-1 < len(c.responses) {
		content = c.responses[c.calls-1]
	}
	return map[string]ax.Value{"results": []ax.Value{map[string]ax.Value{"content": content}}}, nil
}

func (c *scriptedClient) Embed(context.Context, map[string]ax.Value, map[string]ax.Value) (ax.Value, error) {
	return nil, nil
}

func (c *scriptedClient) Stream(context.Context, map[string]ax.Value, map[string]ax.Value) ([]ax.Value, error) {
	return nil, nil
}
