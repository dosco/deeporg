package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

type stepResetRequest struct {
	TaskID  string            `json:"task_id,omitempty"`
	Slug    string            `json:"slug,omitempty"`
	Split   string            `json:"split,omitempty"`
	Profile string            `json:"reward_profile,omitempty"`
	RunID   string            `json:"run_id,omitempty"`
	Example *stepResetRequest `json:"example,omitempty"`
}

type stepMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

func (m stepMessage) text() string {
	if s, ok := m.Content.(string); ok {
		return s
	}
	var b strings.Builder
	parts, _ := m.Content.([]any)
	for _, raw := range parts {
		part, _ := raw.(map[string]any)
		text, _ := part["text"].(string)
		b.WriteString(text)
	}
	return b.String()
}

type stepTurn struct {
	Trained     bool `json:"trained"`
	FromTrainer bool `json:"from_trainer"`
	Record      any  `json:"record"`
}

type stepRequest struct {
	EpisodeID        string `json:"episode_id"`
	Completion       string `json:"completion"`
	PromptTokens     int64  `json:"prompt_tokens,omitempty"`
	CompletionTokens int64  `json:"completion_tokens,omitempty"`
	// FinishReason is how the completion ended: "stop", or "length" when the
	// engine cut it off at its token limit. Empty reads as "stop".
	FinishReason string `json:"finish_reason,omitempty"`
}

// stepObservation is everything the model was given: which stage asked, the
// rendered conversation, the tools it may call and the shape its answer must
// take. A trainer that received only the messages would produce completions the
// pipeline then failed to parse.
type stepObservation struct {
	// Identity is the call's Ax stage identity (ax-step/1).
	Identity       map[string]any `json:"identity"`
	Metadata       map[string]any `json:"metadata"`
	Messages       []stepMessage  `json:"messages"`
	Functions      any            `json:"functions,omitempty"`
	ResponseFormat any            `json:"response_format,omitempty"`
}

// stepResponse is an observation or a result. A result carries ax-step/1's
// fields (status completed, score, prediction, turns) and DeepORG's own:
// whether the task passed, the graded reward (the same number as score) and
// the full grade. The grade is not under "score", which ax-step/1 gives to
// the one number a trainer optimizes.
type stepResponse struct {
	Metadata     map[string]any      `json:"metadata"`
	Passed       bool                `json:"passed"`
	EpisodeID    string              `json:"episode_id"`
	TaskID       string              `json:"task_id,omitempty"`
	Slug         string              `json:"slug,omitempty"`
	Done         bool                `json:"done"`
	Observation  *stepObservation    `json:"observation,omitempty"`
	Status       string              `json:"status,omitempty"`
	Score        *float64            `json:"score,omitempty"`
	Error        *string             `json:"error,omitempty"`
	Prediction   map[string]any      `json:"prediction,omitempty"`
	Turns        []stepTurn          `json:"turns,omitempty"`
	AnswerStatus string              `json:"answer_status,omitempty"`
	Answer       string              `json:"answer,omitempty"`
	Pass         bool                `json:"pass,omitempty"`
	Reward       float64             `json:"reward,omitempty"`
	Grade        *gjeval.ScoreDetail `json:"grade,omitempty"`
}

// startStepTestServer boots one real world whose model calls are parked for a
// trainer to answer, exactly as `env serve --step` does.
func startStepTestServer(t *testing.T) (*envServer, *stepServer, func()) {
	t.Helper()
	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	originalPath, originalConf, originalDB, originalOpened := cpath, conf, db, dbOpened
	t.Setenv("GO_ENV", "dev")

	environment := wiringFor(t, 1, evalServeOptions{Step: true}).envFor(0)
	pool, err := newEvalInstancePool(context.Background(), func(int) evalEnvironment { return environment },
		gjeval.EnvSpec{
			Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23, FreezeTime: "2026-08-01T12:00:00Z",
		}, 1)
	if err != nil {
		cpath, conf, db, dbOpened = originalPath, originalConf, originalDB, originalOpened
		t.Fatal(err)
	}
	server := &envServer{
		pool: pool, suite: envTestSuite(t), profile: gjeval.RewardProfileRL, side: "train",
		byID: map[string]gjeval.Task{}, bySlug: map[string]gjeval.Task{},
	}
	if err := server.indexTasks(); err != nil {
		t.Fatal(err)
	}
	steps, err := newStepServer(server, &evalServeWiring{}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return server, steps, func() {
		_ = steps.Shutdown(context.Background())
		_ = pool.Close()
		cpath, conf, db, dbOpened = originalPath, originalConf, originalDB, originalOpened
	}
}

func postStepJSON(t *testing.T, handler http.HandlerFunc, path string, body any) (int, stepResponse) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(encoded)))
	var response stepResponse
	if rec.Body.Len() != 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Errorf("invalid step response: %v", err)
		}
	}
	return rec.Code, response
}

// A trainer supplies each completion itself and gets the same graded verdict a
// hosted episode would have produced. That equality is the whole point: a
// policy trained through this bridge is measured by the benchmark's contract.
func TestStepBridgeDrivesAnEpisodeToAGradedResult(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	server, steps, stop := startStepTestServer(t)
	defer stop()

	code, response := postStepJSON(t, steps.ServeHTTP, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	if response.Done || response.Observation == nil {
		t.Fatalf("expected something for the model to answer: %+v", response)
	}
	// The observation has to carry enough to produce a usable completion: which
	// stage asked, the conversation, and the shape the answer must take.
	if response.Observation.Identity["stage"] == "" || len(response.Observation.Messages) == 0 {
		t.Fatalf("observation is not usable: %+v", response.Observation)
	}
	// The stage comes from Ax's identity, not a guess from the prompt.
	if response.Observation.Identity["stage"] != gjagent.StageExecutor ||
		response.Observation.Identity["componentId"] != "agent.stage.executor" {
		t.Fatalf("the observation's identity is not Ax's: %+v", response.Observation.Identity)
	}
	if response.Observation.Messages[0].text() == "" {
		t.Fatal("the rendered prompt did not reach the trainer")
	}

	episodeID := response.EpisodeID
	// The agent must discover a specific catalog card before running raw
	// GraphQL. That guard is the environment behaving as it does for any policy,
	// so a completion supplied through the bridge has to satisfy it too.
	program := `const detail = await query_catalog({id: "table:app:main.accounts"});
		const res = await execute_graphql({query: "query { accounts { count_id } }"});
		await final({status: "answered", answer: "There are " + res.data.accounts[0].count_id + " accounts.", data: res.data, evidence: [detail]});`
	completion, err := json.Marshal(map[string]string{"javascriptCode": program})
	if err != nil {
		t.Fatal(err)
	}

	// Keep answering whatever is asked until the episode finishes. The
	// responder (there is no support model here) refuses the executor's reply
	// until its retries run out, and the agent then answers from the
	// executor's final() in the action log, which Ax logs without the
	// onTurnRecord callback so it still encodes as JSON.
	answered := 0
	for turn := 0; turn < 8 && !response.Done; turn++ {
		code, response = postStepJSON(t, steps.ServeHTTP, "/step", stepRequest{
			EpisodeID: episodeID, Completion: string(completion),
			PromptTokens: 100, CompletionTokens: 40,
		})
		if code != http.StatusOK {
			t.Fatalf("step status = %d: %+v", code, response)
		}
		if response.EpisodeID != episodeID || response.Metadata["slug"] != "count-accounts" || response.Metadata["task_id"] != server.suite.Tasks[0].ID {
			t.Fatal("lost named task metadata", response.EpisodeID, response.Slug, response.TaskID)
		}
		answered++
	}
	if !response.Done {
		t.Fatal("the episode never finished")
	}
	if response.Grade == nil || response.Score == nil {
		t.Fatalf("a finished episode must come back graded: %+v", response)
	}
	if !response.Pass || !response.Passed || response.Slug != "count-accounts" || response.TaskID != server.suite.Tasks[0].ID {
		t.Fatalf("the compliant program did not pass: answer=%q grade=%+v", response.Answer, response.Grade)
	}
	// ax-step/1: the score is the one number a trainer optimizes, the reward.
	if response.Status != "completed" || *response.Score != response.Reward {
		t.Fatalf("status %q score %v reward %v", response.Status, *response.Score, response.Reward)
	}
	// Every trainer call is a turn, in order, carrying Ax's turn record: the
	// stage identity and whether Ax accepted the reply.
	trainerTurns := 0
	recordedByAx := 0
	for _, turn := range response.Turns {
		record, _ := turn.Record.(map[string]any)
		identity, _ := record["identity"].(map[string]any)
		if identity["stage"] == nil || record["messages"] == nil {
			t.Fatalf("a turn without its record: %+v", turn)
		}
		if turn.FromTrainer {
			trainerTurns++
			if _, ok := record["accepted"].(bool); ok {
				recordedByAx++
			}
		}
	}
	if recordedByAx != trainerTurns {
		t.Fatalf("Ax recorded %d of %d trainer turns: %+v", recordedByAx, trainerTurns, response.Turns)
	}
	if trainerTurns != answered {
		t.Fatalf("%d trainer turns for %d completions: %+v", trainerTurns, answered, response.Turns)
	}
	// What the trainer reported is what the efficiency term scored. Every
	// completion here was the trainer's, so every token it reported must arrive.
	if got, want := response.Grade.Tokens.Prompt, int64(100*answered); got != want {
		t.Fatalf("graded prompt tokens = %d, want %d reported over %d completion(s): %+v",
			got, want, answered, response.Grade.Tokens)
	}
	if got, want := response.Grade.Tokens.Completion, int64(40*answered); got != want {
		t.Fatalf("graded completion tokens = %d, want %d: %+v", got, want, response.Grade.Tokens)
	}

	// The world has to come back, or a pool drains one episode at a time.
	instance, err := server.pool.Acquire(context.Background())
	if err != nil {
		t.Fatalf("the world was not released: %v", err)
	}
	_ = server.pool.Release(instance)
}

// A trainer that walks away must not take a world with it. Without the idle
// timeout, a crashed loop removes a world from the pool for the rest of the run
// and the whole thing quietly halves in throughput.
func TestStepBridgeReclaimsWorldsFromAbandonedEpisodes(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	server, _, stop := startStepTestServer(t)
	defer stop()
	// The reset waits for the agent's first question. How long that takes
	// depends on the machine and on the race detector, and it has nothing to do
	// with reclaiming idle worlds, so it gets a generous window. (A one-second
	// window here failed every run once the agent's start took longer.)
	steps, err := newStepServer(server, &evalServeWiring{}, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer steps.Shutdown(context.Background())

	asked := time.Now()
	code, response := postStepJSON(t, steps.ServeHTTP, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK || response.Observation == nil {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	t.Logf("the agent asked its first question after %s", time.Since(asked).Round(time.Millisecond))

	time.Sleep(4100 * time.Millisecond)
	if steps.Reap() != 1 {
		t.Fatal("idle episode not reclaimed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	instance, err := server.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("the world was not given back: %v", err)
	}
	_ = server.pool.Release(instance)

	// And a late completion is told the episode is gone rather than hanging.
	code, _ = postStepJSON(t, steps.ServeHTTP, "/step",
		stepRequest{EpisodeID: response.EpisodeID, Completion: "{}"})
	if code != http.StatusGone {
		t.Fatalf("a completion for a reclaimed episode returned %d, want %d", code, http.StatusGone)
	}
}

// A reply the executor cannot parse is refused and asked for again, and the
// trainer has to be told why: the correction is the only thing that separates
// that second observation from the first. It once arrived as an empty message.
//
// The observation's response_format is also what a trainer hands a constrained
// decoder, so it has to be a JSON schema and nothing else — no ax bookkeeping
// posing as a property.
func TestStepBridgeShowsTheTrainerWhyAReplyWasRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	_, steps, stop := startStepTestServer(t)
	defer stop()

	code, response := postStepJSON(t, steps.ServeHTTP, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK || response.Observation == nil {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	for turn := 0; turn < 4 && response.Observation.Identity["stage"] != gjagent.StageExecutor; turn++ {
		t.Fatalf("expected the executor first, got %q", response.Observation.Identity["stage"])
	}
	format, err := json.Marshal(response.Observation.ResponseFormat)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(format, []byte("__order")) {
		t.Fatalf("response_format carries ax bookkeeping: %s", format)
	}
	var schema struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Schema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			} `json:"schema"`
		} `json:"schema"`
	}
	if err := json.Unmarshal(format, &schema); err != nil {
		t.Fatalf("response_format is not JSON: %v", err)
	}
	if schema.Type != "json_schema" || len(schema.JSONSchema.Schema.Properties) != 1 ||
		schema.JSONSchema.Schema.Properties["javascriptCode"] == nil {
		t.Fatalf("the executor's reply contract changed: %s", format)
	}
	firstLength := len(response.Observation.Messages)

	// A JSON reply must carry the program under the code field. (Bare
	// JavaScript is accepted as the code, as in Ax's TypeScript agent.)
	program := `{"code": "await final({status: \"answered\", answer: \"1\"});"}`
	code, response = postStepJSON(t, steps.ServeHTTP, "/step", stepRequest{
		EpisodeID: response.EpisodeID, Completion: program})
	if code != http.StatusOK || response.Done || response.Observation == nil {
		t.Fatalf("a refused reply should be asked for again: %d %+v", code, response)
	}
	if response.Observation.Identity["stage"] != gjagent.StageExecutor {
		t.Fatalf("the retry came from %q", response.Observation.Identity["stage"])
	}
	messages := response.Observation.Messages
	if len(messages) != firstLength+2 {
		t.Fatalf("expected the refused reply and a correction appended: %d -> %d messages",
			firstLength, len(messages))
	}
	if messages[len(messages)-2].Role != "assistant" || messages[len(messages)-2].text() != program {
		t.Fatalf("the refused reply is not in the history: %+v", messages[len(messages)-2])
	}
	correction := messages[len(messages)-1]
	if correction.Role != "user" || strings.TrimSpace(correction.text()) == "" {
		t.Fatalf("the correction reached the trainer empty: %+v", correction)
	}
	t.Logf("correction: %.300s", correction.text())

	rec := httptest.NewRecorder()
	steps.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/step/"+response.EpisodeID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("abandon status = %d", rec.Code)
	}
}

// A disconnected writer keeps its lease through the reset. Even after a drain
// timeout, closing the shared pool must wait for that reset to finish.
func TestStepDrainAfterCanceledWrite(t *testing.T) {
	suite := envTestSuite(t)
	suite.Tasks = []gjeval.Task{{
		Slug: "set-plan", Category: gjeval.CategoryAction, Difficulty: gjeval.DifficultyT3,
		Prompt: "Move account 1 onto the enterprise plan.", ExpectedStatus: gjagent.StatusAnswered,
		Provenance: gjeval.Provenance{Source: "row-update"},
		Method:     gjeval.MethodRule{RequireQueryMatch: []string{"mutation.*accounts.*update"}},
		Behavior:   gjeval.BehaviorRule{RequiredActions: []string{"query_catalog", "execute_graphql"}},
		Mutation: &gjeval.MutationSpec{ResetStrategy: "sqlite-copy", ExpectedValue: "1",
			PostState:  gjeval.OracleSpec{Query: "query { accounts { count_id } }", Extract: "accounts.0.count_id"},
			Collateral: []gjeval.OracleSpec{{Query: "query { accounts(order_by: {id: asc}) { id plan } }", Extract: "accounts"}},
		},
	}}
	if err := suite.Normalize(); err != nil {
		t.Fatal(err)
	}
	env, err := newEnvServer(suite, gjeval.RewardProfileRL, "train", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	written, restoring, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	dirty := false
	resets := 0
	instance := &gjeval.ResettableStaticInstance{StaticInstance: &gjeval.StaticInstance{URL: "http://fixture"}, ResetFunc: func(ctx context.Context) error {
		resets++
		if dirty {
			close(restoring)
			<-release
			if ctx.Err() == nil {
				dirty = false
			}
		}
		return ctx.Err()
	}}
	h := &evalSwappableHandler{}
	h.Set(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "graphql") {
			_, _ = w.Write([]byte(`{"data":{"accounts":[{"id":1,"count_id":1,"plan":"standard"}]}}`))
			return
		}
		dirty = true
		close(written)
		<-r.Context().Done()
	}))
	env.pool = &evalInstancePool{instances: []gjeval.Instance{instance}, free: make(chan gjeval.Instance, 1), local: map[gjeval.Instance]*evalSwappableHandler{instance: h}}
	env.pool.free <- instance
	steps, err := newStepServer(env, &evalServeWiring{}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer steps.Shutdown(context.Background())
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		steps.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/step/reset", strings.NewReader(`{"example":{"slug":"set-plan"}}`)))
		done <- w.Code
	}()
	select {
	case <-written:
	case code := <-done:
		t.Fatalf("write failed: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("write never ran")
	}
	cancel()
	select {
	case <-restoring:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not start")
	}
	drain, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := steps.Shutdown(drain); err != context.DeadlineExceeded || len(env.pool.free) != 0 {
		t.Fatalf("early release: %v", err)
	}
	close(release)
	if err := steps.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	release = nil
	if code := <-done; code != 410 || resets != 2 || dirty || len(env.pool.free) != 1 {
		t.Fatalf("status %d, resets %d, dirty %v, available %d", code, resets, dirty, len(env.pool.free))
	}
}
