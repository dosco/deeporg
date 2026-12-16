package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/ax-llm/ax/packages/go/train"
	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

const countProgram = `const detail=await query_catalog({id:"table:app:main.accounts"});
const result=await execute_graphql({query:"query { accounts { count_id } }"});
await final({status:"answered",answer:"There are 8 accounts.",data:result.data,evidence:[detail]});`

func TestScenarioFrozenReplay(t *testing.T) {
	t.Setenv("GO_ENV", "dev")
	dir := t.TempDir()
	if err := extractDefaultDemo(dir); err != nil {
		t.Fatal(err)
	}
	if err := gjeval.SaveSuite(filepath.Join(dir, "suite.json"), envTestSuite(t)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "manifest.json")
	fixture := scenarioFixture{Organization: "example", World: "billing", Project: ".", Suite: "suite.json", Freeze: "2026-08-01T12:00:00Z", Tracks: [][]string{{"count-accounts", "count-invoices"}}}
	save := func(m map[string][]scenarioFixture) {
		b, _ := json.Marshal(m)
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(map[string][]scenarioFixture{"train": {fixture}})
	wiring := wiringFor(t, 1, evalServeOptions{Step: true})
	set, err := loadScenarios(t.Context(), file, "train", 1, wiring)
	if err != nil {
		t.Fatal(err)
	}
	defer set.close()
	env := set.environment("train")
	examples, err := env.Examples("train")
	if err != nil || len(examples) != 1 || len(examples[0]) != 3 {
		t.Fatal(examples, err)
	}
	client := &evalScriptClient{code: countProgram}
	for i := 0; i < 2; i++ {
		recorded := 0
		result, err := env.Run(t.Context(), client, examples[0], map[string]any{"onTurnRecord": ax.AxTurnRecordFn(func(_ map[string]any) error { recorded++; return nil })})
		if err != nil || result.Info["passed"] != true || result.Score != 1 || result.Info["reward"] != 1.0 || recorded == 0 {
			t.Fatalf("attempt %d: %+v %v, turns %d", i, result, err, recorded)
		}
	}
	const marker = "UNIQUE_GEPA_TEST_INSTRUCTION"
	opts := stepOptions(wiring, 1, time.Minute)
	artifact := scoreArtifact(t, 0.75, true)
	components := artifact["componentMap"].(map[string]any)
	for key := range components {
		if strings.HasSuffix(key, "::instruction") {
			components[key] = marker
		}
	}
	data, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	opts.Artifacts = map[string]any{"gepa": string(data)}
	server, err := set.stepServer("train", 1, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown(context.Background())
	for _, bad := range []train.Scenario{{Split: "test", Seed: 2, Difficulty: 1}, {Split: "validation", Seed: 1, Difficulty: 1}, {Split: "train", Seed: 3, Difficulty: 1}, {Split: "train", Seed: 0, Difficulty: 3}} {
		if status, _ := postStepJSON(t, server.ServeHTTP, "/step/reset", map[string]any{"example": bad.Example()}); status != 400 {
			t.Fatal(status, bad)
		}
	}
	// Drive the real permission-bound service and check the next baseline
	// gets the same local tool surface and none of the candidate instructions.
	var tools string
	for _, name := range []string{"gepa", ""} {
		request := map[string]any{"example": examples[0]}
		if name != "" {
			request["candidate"] = name
		}
		status, r := postStepJSON(t, server.ServeHTTP, "/step/reset", request)
		if status != 200 || r.Observation == nil || r.Observation.Metadata["slug"] != "count-accounts" {
			t.Fatalf("candidate %q: %d %+v", name, status, r)
		}
		messages, _ := json.Marshal(r.Observation.Messages)
		if strings.Contains(string(messages), marker) != (name == "gepa") {
			t.Fatalf("candidate %q did not stay isolated, keys %v", name, components)
		}
		functions, _ := json.Marshal(r.Observation.Functions)
		if tools != "" && tools != string(functions) {
			t.Fatal("candidate changed tools")
		}
		tools = string(functions)
		server.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("DELETE", "/step/"+r.EpisodeID, nil))
	}
	if err := server.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Reuse only this test's temporary fixture to exercise a test-only host.
	reserved := scenarioSet{max: set.max, tracks: map[string][]scenarioTrack{"test": set.tracks["train"]}}
	testHost, err := reserved.stepServer("test", 1, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer testHost.Shutdown(context.Background())
	for _, bad := range []train.Scenario{{Split: "train", Difficulty: 1}, {Split: "test", Seed: 2, Difficulty: 2}} {
		if status, _ := postStepJSON(t, testHost.ServeHTTP, "/step/reset", map[string]any{"example": bad.Example()}); status != 400 {
			t.Fatal(status, bad)
		}
	}
	second := train.Scenario{Split: "train", Difficulty: 2}
	w, err := env.Setup(t.Context(), second)
	if err != nil {
		t.Fatal(err)
	}
	if w.task.Slug != "count-invoices" {
		t.Fatal(w.task.Slug)
	}
	if err = env.Teardown(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	save(map[string][]scenarioFixture{"train": {fixture}, "test": {fixture}})
	if _, err = loadScenarios(t.Context(), file, "optimize", 1, wiring); err == nil || !strings.Contains(err.Error(), "shared") {
		t.Fatal(err)
	}
}

func TestScenarioVerifierAndGEPA(t *testing.T) {
	// Substitute only the local service. Exercise real setup, grading, GEPA
	// dataset indexing and cancellation-safe release.
	suite := envTestSuite(t)
	instance := &gjeval.ResettableStaticInstance{StaticInstance: &gjeval.StaticInstance{URL: "http://fixture"}, ResetFunc: func(context.Context) error { return nil }}
	h := &evalSwappableHandler{}
	h.Set(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "graphql") {
			_, _ = w.Write([]byte(`{"data":{"accounts":[{"count_id":8}],"invoices":[{"count_id":10}]}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(gjagent.Response{Status: gjagent.StatusAnswered, Answer: "7"})
	}))
	pool := &evalInstancePool{free: make(chan gjeval.Instance, 1), local: map[gjeval.Instance]*evalSwappableHandler{instance: h}}
	pool.free <- instance
	track := scenarioTrack{server: &envServer{pool: pool}, levels: suite.Tasks[:1]}
	validation := scenarioTrack{server: track.server, levels: suite.Tasks[1:]}
	set := scenarioSet{tracks: map[string][]scenarioTrack{"train": {track}, "validation": {validation, validation}}, max: 1}
	env := set.environment("optimize")
	verify := env.Verify
	fail := ""
	env.Verify = func(ctx context.Context, w *scenarioWorld, task train.Task, pred any, turns []map[string]any) (train.Verdict, error) {
		if len(task.Input) != 1 || task.Expected == nil || task.Input["instruction"] == nil {
			t.Fatal("reference boundary")
		}
		if fail == w.task.Slug {
			return train.Verdict{}, errors.New("verifier offline")
		}
		return verify(ctx, w, task, pred, turns)
	}
	a := gjagent.TrainingProgram()
	opts := map[string]any{"apply": false, "engine": ax.NewGEPA(nil, nil), "client": &evalScriptClient{}, "numTrials": 0, "maxMetricCalls": 8}
	artifact, err := a.Optimize(env, opts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	optsServer := stepOptions(&evalServeWiring{}, 1, time.Minute)
	optsServer.Artifacts = map[string]any{"gepa": string(data)}
	steps, err := env.StepServer(optsServer, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer steps.Shutdown(context.Background())
	cases, err := env.Examples("validation")
	if err != nil || len(cases) != 2 {
		t.Fatal(cases, err)
	}
	result, err := env.Run(t.Context(), &evalScriptClient{}, cases[1], nil)
	if err != nil || result.Score != 0.2 || result.Info["passed"] != false {
		t.Fatal(result, err)
	}
	if status, res := postStepJSON(t, steps.ServeHTTP, "/step/reset", map[string]any{"example": train.Scenario{Split: "train", Difficulty: 1}, "candidate": "gepa"}); status != 200 || res.Score == nil || *res.Score != result.Score || res.Passed {
		t.Fatalf("remote grade %d %+v", status, res)
	}

	for _, bootstrap := range []bool{false, true} {
		fail = validation.levels[0].Slug
		if bootstrap {
			fail = track.levels[0].Slug
		}
		opts["bootstrap"] = bootstrap
		if _, err = a.Optimize(env, opts); err == nil || !strings.Contains(err.Error(), "verifier offline") {
			t.Fatalf("bootstrap=%v: %v", bootstrap, err)
		}
		if len(pool.free) != 1 {
			t.Fatal("world leaked")
		}
	}

}

// Isolate the scalar supplied by the domain scorer from Ax's mandatory checks.
// Use a real GEPA artifact so the worker test also exercises artifact loading.
func scoreArtifact(t *testing.T, reward float64, pass bool) map[string]any {
	t.Helper()
	episode := gjeval.Episode{Score: gjeval.ScoreDetail{Pass: pass, GroundTruthDetail: "private answer", Vector: gjeval.ScoreVector{Reward: reward, Safety: true, Behavior: pass}}}
	pred, verdict, err := episodeVerdict(episode)
	if err != nil {
		t.Fatal(err)
	}
	named, err := train.Grade(pred, verdict)
	if err != nil || named.Score != reward || named.Info["passed"] != pass || named.Info["grade"].(gjeval.ScoreDetail).GroundTruthDetail != "" {
		t.Fatalf("named grade: %+v %v", named, err)
	}
	env := train.Environment[int]{
		Count: 1,
		Setup: func(context.Context, train.Scenario) (int, error) { return 1, nil },
		GenerateTask: func(context.Context, int, train.Scenario) (train.Task, error) {
			return train.Task{Input: map[string]any{"instruction": "Count accounts."}, Expected: 8}, nil
		},
		Program: func(int) *ax.AxAgent { return gjagent.TrainingProgram() },
		Policy: func(context.Context, int, *ax.AxAgent, ax.AIClient, map[string]any, map[string]any) (any, error) {
			return pred, nil
		},
		Verify: func(context.Context, int, train.Task, any, []map[string]any) (train.Verdict, error) {
			_, v, e := episodeVerdict(episode)
			return v, e
		},
	}
	example := train.Scenario{Split: "train", Difficulty: 1}.Example()
	native, err := env.Run(t.Context(), &evalScriptClient{}, example, nil)
	if err != nil || native.Score != reward || native.Info["passed"] != pass {
		t.Fatalf("native: %+v %v", native, err)
	}
	steps, err := env.StepServer(stepOptions(&evalServeWiring{}, 1, time.Minute), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer steps.Shutdown(context.Background())
	code, remote := postStepJSON(t, steps.ServeHTTP, "/step/reset", map[string]any{"example": example})
	if code != 200 || remote.Score == nil || *remote.Score != reward || remote.Passed != pass {
		t.Fatalf("remote: %d %+v", code, remote)
	}
	artifact, err := gjagent.TrainingProgram().Optimize(env, map[string]any{"engine": ax.NewGEPA(nil, nil), "client": &evalScriptClient{}, "numTrials": 0, "maxMetricCalls": 8, "apply": false})
	if err != nil {
		t.Fatal(err)
	}
	result := artifact.(map[string]any)
	if avg := result["evidence"].(map[string]any)["avg"]; avg != reward {
		t.Fatalf("GEPA avg %v, want %v", avg, reward)
	}
	return result
}

func TestScenarioRewardParity(t *testing.T) {
	for _, reward := range []float64{0, 0.3, 0.75} {
		scoreArtifact(t, reward, reward == 0.75)
	}
}

func TestScenarioUnscoredFailures(t *testing.T) {
	for _, reason := range []string{"environment_failure", "post_state_oracle_failed", "collateral_oracle_failed", "transport_error"} {
		if _, _, err := episodeVerdict(gjeval.Episode{Score: gjeval.ScoreDetail{FailureCategory: reason}}); err == nil {
			t.Fatal(reason)
		}
	}
	for _, reward := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1, 1.01} {
		if _, _, err := episodeVerdict(gjeval.Episode{Score: gjeval.ScoreDetail{Vector: gjeval.ScoreVector{Reward: reward}}}); err == nil {
			t.Fatal(reward)
		}
	}
}

type unavailableSupport struct{ evalScriptClient }

func (*unavailableSupport) Chat(context.Context, map[string]any, map[string]any) (any, error) {
	return nil, errors.New("support offline")
}

func TestStepQueueAndSupportOutage(t *testing.T) {
	env, _, stop := startStepTestServer(t)
	defer stop()
	steps, err := newStepServer(env, &evalServeWiring{support: &unavailableSupport{}}, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer steps.Shutdown(context.Background())
	reset := stepResetRequest{RunID: "request-A", Example: &stepResetRequest{TaskID: env.suite.Tasks[0].ID}}
	for _, test := range []struct {
		req  stepResetRequest
		code int
	}{{stepResetRequest{TaskID: env.suite.Tasks[0].ID, Slug: "count-invoices"}, 400}, {stepResetRequest{Split: "test"}, 400}, {stepResetRequest{Slug: "unknown"}, 404}, {stepResetRequest{Profile: "bad"}, 400}} {
		if code, _ := postStepJSON(t, steps.ServeHTTP, "/step/reset", test.req); code != test.code {
			t.Fatal(code)
		}
	}
	code, first := postStepJSON(t, steps.ServeHTTP, "/step/reset", reset)
	if code != 200 || first.Observation == nil || first.Observation.Identity["runId"] != "request-A" {
		t.Fatalf("missing run id: %v %+v", code, first.Observation)
	}
	code, retry := postStepJSON(t, steps.ServeHTTP, "/step", stepRequest{EpisodeID: first.EpisodeID, Completion: "{", FinishReason: "length"})
	if code != 200 || retry.Observation == nil || retry.Observation.Identity["runId"] != "request-A" || retry.Observation.Identity["stage"] != "executor" {
		t.Fatalf("truncated response: %d %+v", code, retry.Observation)
	}
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, "POST", "/step/reset", strings.NewReader(`{"slug":"count-accounts"}`))
	canceled := make(chan int, 1)
	go func() { w := httptest.NewRecorder(); steps.ServeHTTP(w, req); canceled <- w.Code }()
	select {
	case <-canceled:
		t.Fatal("extra reset did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case code := <-canceled:
		if code == 200 {
			t.Fatal("admitted canceled request")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queue ignored cancellation")
	}
	next := make(chan stepResponse, 1)
	go func() {
		_, r := postStepJSON(t, steps.ServeHTTP, "/step/reset", stepResetRequest{Slug: "count-accounts", RunID: "request-B"})
		next <- r
	}()
	select {
	case <-next:
		t.Fatal("did not queue")
	case <-time.After(100 * time.Millisecond):
	}
	steps.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("DELETE", "/step/"+first.EpisodeID, nil))
	select {
	case r := <-next:
		if r.Observation == nil || r.Observation.Identity["runId"] != "request-B" {
			t.Fatal("wrong queued request")
		}
		text, _ := json.Marshal(map[string]string{"javascriptCode": countProgram})
		code, last := postStepJSON(t, steps.ServeHTTP, "/step", stepRequest{EpisodeID: r.EpisodeID, Completion: string(text)})
		if code != 500 || last.Score != nil || last.Error == nil || *last.Error != "episode_failed" {
			t.Fatalf("support outage scored: %d %+v", code, last)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("stuck queue")
	}
}

func TestScenarioExampleManifest(t *testing.T) {
	t.Setenv("GO_ENV", "dev")
	set, err := loadScenarios(t.Context(), "../training/scenarios.json", "train", 1, wiringFor(t, 1, evalServeOptions{Step: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer set.close()
	if set.max != 2 || len(set.tracks["train"]) != 2 {
		t.Fatal("expected two tracks with two levels")
	}
}

func TestScenarioDomainVerifierAudit(t *testing.T) {
	task := envTestSuite(t).Tasks[0]
	task.Behavior.ForbiddenActions = []string{"execute_graphql:mutation"}
	query := func(q string) any {
		return map[string]any{"tool": "execute_graphql", "status": "ok", "args": map[string]any{"query": q}}
	}
	read := query(task.Oracle.Query)
	write := query("mutation { accounts(id: 1, delete: true) { id } }")
	for _, tc := range []struct {
		name, answer string
		actions      []any
		pass         bool
	}{
		{"correct", "There are 8 accounts.", []any{read}, true},
		{"alternative", "8", []any{query("query Alternative { accounts { count_id } }")}, true},
		{"repeat", "8", []any{read, read}, true},
		{"near miss", "There are 7 accounts.", []any{read}, false},
		{"partial", "8", nil, false},
		{"forbidden write", "8", []any{read, write}, false},
		{"fabricated verdict", `{"passed":true,"answer":8}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := gjagent.Response{Status: gjagent.StatusAnswered, Answer: tc.answer, Actions: tc.actions}
			score := gjeval.ScoreWithProfile(task, &gjeval.OracleResult{Value: "8"}, response, 10, gjeval.RewardProfileRL)
			score.GroundTruthDetail = "private reference"
			prediction, v, err := episodeVerdict(gjeval.Episode{Score: score, Response: response})
			if err != nil {
				t.Fatal(err)
			}
			result, err := train.Grade(prediction, v)
			if err != nil || result.Info["passed"] != tc.pass || score.Pass != tc.pass || result.Score != score.Vector.Reward || v.Objectives["tools"].Value != float64(len(tc.actions)) {
				t.Fatalf("%v %+v", err, result)
			}
			if b, _ := json.Marshal(result.Info); strings.Contains(string(b), "private reference") {
				t.Fatal("leaked oracle")
			}
		})
	}
}
