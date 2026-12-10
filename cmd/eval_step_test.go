package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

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

	mailbox := newStepMailbox(nil)
	environment := evalEnvironment{
		ClientFactory: func(gjagent.Config) (ax.AIClient, error) { return mailbox, nil },
	}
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
		mailboxes: map[gjeval.Instance]*stepMailbox{pool.instances[0]: mailbox},
	}
	if err := server.indexTasks(); err != nil {
		t.Fatal(err)
	}
	return server, newStepServer(server, 30*time.Second), func() {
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
		_ = json.Unmarshal(rec.Body.Bytes(), &response)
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

	code, response := postStepJSON(t, steps.handleReset, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	if response.Done || response.Observation == nil {
		t.Fatalf("expected something for the model to answer: %+v", response)
	}
	// The observation has to carry enough to produce a usable completion: which
	// stage asked, the conversation, and the shape the answer must take.
	if response.Observation.Stage == "" || len(response.Observation.Messages) == 0 {
		t.Fatalf("observation is not usable: %+v", response.Observation)
	}
	// The stage comes from Ax's identity, not a guess from the prompt.
	if response.Observation.Identity["stage"] != gjagent.StageExecutor ||
		response.Observation.Identity["componentId"] != "agent.stage.executor" {
		t.Fatalf("the observation's identity is not Ax's: %+v", response.Observation.Identity)
	}
	if response.Observation.Messages[0].Content == "" {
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
		code, response = postStepJSON(t, steps.handleStep, "/step", stepRequest{
			EpisodeID: episodeID, Completion: string(completion),
			PromptTokens: 100, CompletionTokens: 40,
		})
		if code != http.StatusOK {
			t.Fatalf("step status = %d: %+v", code, response)
		}
		answered++
	}
	if !response.Done {
		t.Fatal("the episode never finished")
	}
	if response.Grade == nil || response.Score == nil {
		t.Fatalf("a finished episode must come back graded: %+v", response)
	}
	if !response.Pass {
		t.Fatalf("the compliant program did not pass: answer=%q grade=%+v", response.Answer, response.Grade)
	}
	// ax-step/1: the score is the one number a trainer optimizes, the reward.
	if response.Status != "completed" || *response.Score != response.Reward {
		t.Fatalf("status %q score %v reward %v", response.Status, *response.Score, response.Reward)
	}
	// Every trainer call is a turn, in order, carrying Ax's turn record: the
	// stage identity and whether Ax accepted the reply.
	trainerTurns := 0
	//
	// Not every one: the responder here refuses every reply, and Ax keeps no
	// record of the last call, whose refusal ended the stage (no correction is
	// sent back). The server keeps that call's place with a record of its own,
	// whose accepted is null, so the pairing of completions to turns holds.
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
	if recordedByAx < trainerTurns-1 {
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
	steps := newStepServer(server, time.Minute)

	asked := time.Now()
	code, response := postStepJSON(t, steps.handleReset, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK || response.Observation == nil {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	t.Logf("the agent asked its first question after %s", time.Since(asked).Round(time.Millisecond))

	// Handing over the first question must arm the idle deadline. Then bring it
	// forward, so idling past it is quick to observe.
	episode, ok := steps.lookup(response.EpisodeID)
	if !ok {
		t.Fatal("the episode is not registered after its reset")
	}
	episode.mu.Lock()
	armed := episode.deadline.After(time.Now())
	episode.deadline = time.Now().Add(200 * time.Millisecond)
	episode.mu.Unlock()
	if !armed {
		t.Fatal("the first question did not arm the episode's idle deadline")
	}
	time.Sleep(300 * time.Millisecond)

	// Never answer. The reaper should end it and give the world back.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		steps.reap()
		if _, ok := steps.lookup(response.EpisodeID); !ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := steps.lookup(response.EpisodeID); ok {
		t.Fatal("an idle episode was never reclaimed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	instance, err := server.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("the world was not given back: %v", err)
	}
	_ = server.pool.Release(instance)

	// And a late completion is told the episode is gone rather than hanging.
	code, _ = postStepJSON(t, steps.handleStep, "/step",
		stepRequest{EpisodeID: response.EpisodeID, Completion: "{}"})
	if code != http.StatusGone {
		t.Fatalf("a completion for a reclaimed episode returned %d, want %d", code, http.StatusGone)
	}
}

// The mailbox hands out what the model was asked and hands back what the
// trainer answered, in the shape the pipeline expects from a provider.
func TestStepMailboxRoundTripsACompletion(t *testing.T) {
	mailbox := newStepMailbox(nil)
	values := map[string]ax.Value{"chat_prompt": ax.MutableArray(
		map[string]ax.Value{"role": "system", "content": "You (`executor`) write the code."},
		map[string]ax.Value{"role": "user", "content": "count the accounts"},
	)}

	done := make(chan ax.Value, 1)
	go func() {
		result, err := mailbox.Chat(context.Background(), values, nil)
		if err != nil {
			done <- nil
			return
		}
		done <- result
	}()

	parked := <-mailbox.requests
	if parked.Stage != gjagent.StageExecutor {
		t.Fatalf("stage = %q", parked.Stage)
	}
	messages := stepMessagesFromRequest(parked.Values)
	if len(messages) != 2 || messages[1].Content != "count the accounts" {
		t.Fatalf("messages = %+v", messages)
	}
	parked.Reply <- mailboxReply{Completion: `{"javascriptCode":"await final('done', {})"}`,
		PromptTokens: 12, CompletionTokens: 7}

	result := <-done
	shaped, ok := result.(map[string]ax.Value)
	if !ok {
		t.Fatalf("completion was not provider-shaped: %T", result)
	}
	results, _ := shaped["results"].([]ax.Value)
	if len(results) != 1 {
		t.Fatalf("results = %+v", shaped["results"])
	}
	content, _ := results[0].(map[string]ax.Value)["content"].(string)
	if content != `{"javascriptCode":"await final('done', {})"}` {
		t.Fatalf("content = %q", content)
	}
	// Token counts have to survive: efficiency is a term in the reward, and a
	// trainer whose usage vanished would score as though its policy were free.
	// The keys are the ones ax's providers write; the graded path is checked
	// end to end in TestStepBridgeDrivesAnEpisodeToAGradedResult, because a
	// test of the keys alone once pinned names nothing downstream read.
	usage, _ := shaped["model_usage"].(map[string]ax.Value)
	tokens, _ := usage["tokens"].(map[string]ax.Value)
	if fmt.Sprint(tokens["promptTokens"]) != "12" || fmt.Sprint(tokens["completionTokens"]) != "7" {
		t.Fatalf("usage = %+v", tokens)
	}
}

// ax's own summarizer calls are housekeeping, not the policy's work. The first
// Tinker learning run lost a group most steps because they reached the
// trainer as an unplaceable stage; with a support model they never park.
func TestStepMailboxSendsAxHelperCallsToTheSupportModel(t *testing.T) {
	support := &labelledClient{name: "support"}
	mailbox := newStepMailbox(support)
	for _, opening := range []string{
		"You are an internal AxAgent trajectory summarizer. Compress the execution history.",
		"You are an internal AxAgent tombstone summarizer.\n\nWrite the output as exactly one concise line.",
	} {
		values := map[string]ax.Value{"chat_prompt": []ax.Value{
			map[string]ax.Value{"role": "system", "content": opening},
			map[string]ax.Value{"role": "user", "content": "Code:\nawait final(inputs.instruction, {});"},
		}}
		if stage := gjagent.StageOfChatRequest(values); stage != gjagent.StageSummarizer {
			t.Fatalf("%q classified as %q", opening, stage)
		}
		if _, err := mailbox.Chat(context.Background(), values, nil); err != nil {
			t.Fatal(err)
		}
	}
	if support.calls != 2 {
		t.Fatalf("support answered %d of 2 helper calls", support.calls)
	}
	select {
	case parked := <-mailbox.requests:
		t.Fatalf("a helper call was parked for the trainer as %q", parked.Stage)
	default:
	}
	// ax-step/1 pairs the trainer's completions with turns by position, so a
	// helper call must not take a turn's place.
	if turns := mailbox.turns(); len(turns) != 0 {
		t.Fatalf("helper calls became %d turns", len(turns))
	}
}

// The client's run_id from /step/reset reaches every call's identity and turn
// record, as Ax's own step server does through usageContext, so a batch policy
// can tell which run an observation belongs to.
func TestStepMailboxStampsTheRunIDOnEveryCall(t *testing.T) {
	mailbox := newStepMailbox(nil)
	mailbox.startRun("run-9")
	values := map[string]ax.Value{"chat_prompt": ax.MutableArray(
		map[string]ax.Value{"role": "system", "content": "You (`executor`) write the code."},
		map[string]ax.Value{"role": "user", "content": "count the accounts"},
	)}
	done := make(chan error, 1)
	go func() {
		_, err := mailbox.Chat(context.Background(), values, nil)
		done <- err
	}()
	parked := <-mailbox.requests
	if parked.Identity["runId"] != "run-9" {
		t.Fatalf("parked identity = %+v", parked.Identity)
	}
	parked.Reply <- mailboxReply{Completion: `{"javascriptCode":"await final('done', {})"}`}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	turns := mailbox.turns()
	if len(turns) != 1 {
		t.Fatalf("turns = %+v", turns)
	}
	record, _ := turns[0].Record.(map[string]any)
	identity, _ := record["identity"].(map[string]any)
	if identity["runId"] != "run-9" {
		t.Fatalf("turn identity = %+v", identity)
	}

	// The next episode on this world starts clean.
	mailbox.startRun("")
	if mailbox.withRunID(map[string]any{})["runId"] != nil {
		t.Fatal("a run id outlived its episode")
	}
}

// An episode that ends while a call is parked must not leave the agent blocked
// forever holding a world.
func TestStepMailboxUnblocksWhenTheEpisodeEnds(t *testing.T) {
	mailbox := newStepMailbox(nil)
	values := map[string]ax.Value{"chat_prompt": []ax.Value{
		map[string]ax.Value{"role": "system", "content": "You (`executor`) write the code."},
	}}
	errs := make(chan error, 1)
	go func() {
		_, err := mailbox.Chat(context.Background(), values, nil)
		errs <- err
	}()
	parked := <-mailbox.requests
	close(parked.Reply)
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("a call whose episode ended must fail rather than return a completion")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the parked call never unblocked")
	}
}

// The stages a trainer answers have no provider to describe — the trainer is
// the model. The support-served stages do, and ax needs that report to pick an
// output format the support model actually accepts.
func TestStepMailboxForwardsSupportCapabilities(t *testing.T) {
	support := &featureReportingClient{features: map[string]ax.Value{"who": "support"}}
	mailbox := newStepMailbox(support)
	var _ interface {
		GetFeatures(string) map[string]ax.Value
	} = mailbox

	if got := mailbox.GetFeatures("fast-model"); got["who"] != "support" {
		t.Fatalf("the support model's capabilities did not survive: %v", got)
	}
	// Without a support model there is no provider to describe, and inventing
	// capabilities for the trainer would be a guess about someone else's model.
	if newStepMailbox(nil).GetFeatures("anything") != nil {
		t.Fatal("a trainer-driven mailbox must report no capabilities")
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

	code, response := postStepJSON(t, steps.handleReset, "/step/reset",
		stepResetRequest{Slug: "count-accounts"})
	if code != http.StatusOK || response.Observation == nil {
		t.Fatalf("reset status = %d: %+v", code, response)
	}
	for turn := 0; turn < 4 && response.Observation.Stage != gjagent.StageExecutor; turn++ {
		t.Fatalf("expected the executor first, got %q", response.Observation.Stage)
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
	code, response = postStepJSON(t, steps.handleStep, "/step", stepRequest{
		EpisodeID: response.EpisodeID, Completion: program})
	if code != http.StatusOK || response.Done || response.Observation == nil {
		t.Fatalf("a refused reply should be asked for again: %d %+v", code, response)
	}
	if response.Observation.Stage != gjagent.StageExecutor {
		t.Fatalf("the retry came from %q", response.Observation.Stage)
	}
	messages := response.Observation.Messages
	if len(messages) != firstLength+2 {
		t.Fatalf("expected the refused reply and a correction appended: %d -> %d messages",
			firstLength, len(messages))
	}
	if messages[len(messages)-2].Role != "assistant" || messages[len(messages)-2].Content != program {
		t.Fatalf("the refused reply is not in the history: %+v", messages[len(messages)-2])
	}
	correction := messages[len(messages)-1]
	if correction.Role != "user" || strings.TrimSpace(correction.Content) == "" {
		t.Fatalf("the correction reached the trainer empty: %+v", correction)
	}
	t.Logf("correction: %.300s", correction.Content)

	rec := httptest.NewRecorder()
	steps.handleAbandon(rec, httptest.NewRequest(http.MethodDelete, "/step/"+response.EpisodeID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("abandon status = %d", rec.Code)
	}
}
