package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v3"
)

// Letting a trainer supply the model's side of an episode.
//
// The usual arrangement points GraphJin at an inference endpoint and lets it
// call out. A training loop often cannot work that way: the weights it is
// updating live inside its own process, and standing up an HTTP server in front
// of them just to be called back is a lot of machinery to get a completion
// across a function boundary.
//
// So this inverts it. The episode runs exactly as it always does — same reset,
// same setup, same grading — but when the agent needs a completion the call is
// parked and handed out as an observation. The trainer sends the completion
// back and the episode resumes. Nothing about how it is scored changes, which
// is the point: a policy trained this way is measured by the same contract as
// one measured over the network.

// mailboxRequest is one parked model call.
type mailboxRequest struct {
	Stage string
	// Identity is the stage identity Ax attached to the call, with the stage
	// filled in from the prompt when Ax attached none (ax-step/1's
	// observation.identity).
	Identity map[string]any
	Values   map[string]ax.Value
	Options  map[string]ax.Value
	Reply    chan mailboxReply
}

// trainedStages are the stages a trainer is taught. A support model, when
// there is one, answers gjagent.IsSupportStage (distiller, responder and ax's
// summarizer helpers). Every other call goes to the trainer even with a
// support model — GraphJin's selection and calls with no stage — and is
// reported as not trained: an unplaceable call is
// credited to the policy rather than handed to a model that would make it look
// better (see routingClient.clientFor). Ax's own step servers send every
// untrained call to the support model instead.
var (
	trainedStages = map[string]bool{gjagent.StageExecutor: true, gjagent.StageFinalize: true}
)

// stepCall is one model call of the current episode, in call order, as a
// step server reports it: which stage, who answered, and enough of the call
// to stand in for its turn record if Ax did not record it.
type stepCall struct {
	identity    map[string]any
	stage       string
	fromTrainer bool
	messages    []stepMessage
	reply       string
}

// mailboxReply is the trainer's answer. The token counts are optional and are
// reported rather than trusted: efficiency is a term in the reward, and a
// trainer that omitted them would otherwise silently score as free.
type mailboxReply struct {
	Completion string
	// FinishReason is "stop", or "length" for a reply the engine cut off.
	FinishReason     string
	PromptTokens     int64
	CompletionTokens int64
}

// stepMailbox hands parked calls to whoever is driving the episode.
//
// One mailbox belongs to one world, and a world serves one episode at a time,
// so a parked call belongs unambiguously to the episode holding that world. No
// correlation identifiers, and no way for two episodes to answer each other's
// calls.
type stepMailbox struct {
	requests chan *mailboxRequest
	// support optionally answers the stages the trainer is not teaching, so a
	// loop can drive only the executor and let a fixed model condense and phrase.
	support ax.AIClient

	mu        sync.Mutex
	calls     []stepCall
	records   []map[string]ax.Value
	contracts map[string]any
	// runID is the client's run_id from /step/reset. Ax's own step server
	// carries it into every stage identity through usageContext; this one
	// stamps it onto each call's identity and turn record instead, so a batch
	// client can tell which run an observation belongs to.
	runID string
}

// startRun forgets the last episode and remembers the new one's run id.
func (m *stepMailbox) startRun(runID string) {
	m.reset()
	m.mu.Lock()
	m.runID = strings.TrimSpace(runID)
	m.mu.Unlock()
}

func (m *stepMailbox) withRunID(identity map[string]any) map[string]any {
	m.mu.Lock()
	runID := m.runID
	m.mu.Unlock()
	if runID != "" && identity != nil {
		if _, ok := identity["runId"]; !ok {
			identity["runId"] = runID
		}
	}
	return identity
}

func newStepMailbox(support ax.AIClient) *stepMailbox {
	return &stepMailbox{requests: make(chan *mailboxRequest), support: support}
}

// reset drops anything left parked from an episode that ended badly, so the
// next episode does not receive the last one's question, and forgets the last
// episode's calls and turn records.
func (m *stepMailbox) reset() {
	m.mu.Lock()
	m.calls, m.records = nil, nil
	m.mu.Unlock()
	for {
		select {
		case parked := <-m.requests:
			close(parked.Reply)
		default:
			return
		}
	}
}

// RecordTurn receives Ax's turn record for each stage call (gjagent.TurnRecorder).
func (m *stepMailbox) RecordTurn(record map[string]ax.Value) error {
	m.mu.Lock()
	m.records = append(m.records, record)
	m.mu.Unlock()
	return nil
}

// ReplyContracts keeps the reply contracts of the agent the last run built
// (gjagent.ReplyContractSink), for /step/info.
func (m *stepMailbox) ReplyContracts(contracts map[string]any) {
	m.mu.Lock()
	m.contracts = contracts
	m.mu.Unlock()
}

func (m *stepMailbox) replyContracts() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.contracts
}

func (m *stepMailbox) logCall(call stepCall) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	m.mu.Unlock()
}

var errStepEpisodeGone = errors.New("the episode this call belonged to has ended")

// callIdentity is the call's stage identity. Ax attaches one to every stage
// call; when it is missing (an Ax program run without a stage) the prompt's
// role sentence names the stage instead. A helper call has no stage, and its
// identity says so by leaving it out.
func callIdentity(values, options map[string]ax.Value) (map[string]any, string) {
	identity := gjagent.StageIdentity(options)
	if identity == nil {
		identity = map[string]any{}
	}
	stage := gjagent.StageOf(values, options)
	if stage != gjagent.StageUnknown {
		if _, ok := identity["stage"]; !ok {
			identity["stage"] = stage
		}
	} else {
		stage = ""
	}
	if stage == gjagent.StageSummarizer {
		// Ax's own summarizers are helper calls: no stage, no turn. The
		// support model answers them all the same (see Chat).
		delete(identity, "stage")
		stage = ""
	}
	return identity, stage
}

func (m *stepMailbox) Chat(ctx context.Context, values map[string]ax.Value, options map[string]ax.Value) (ax.Value, error) {
	identity, stage := callIdentity(values, options)
	identity = m.withRunID(identity)
	if m.support != nil && gjagent.IsSupportStage(gjagent.StageOf(values, options)) {
		response, err := m.support.Chat(ctx, values, options)
		if err == nil {
			// A failed call has no turn record, and no turn.
			m.logCall(stepCall{identity: identity, stage: stage, messages: stepMessagesFromRequest(values),
				reply: replyContent(response)})
		}
		return response, err
	}
	request := &mailboxRequest{Stage: stage, Identity: identity, Values: values, Options: options,
		Reply: make(chan mailboxReply, 1)}
	select {
	case m.requests <- request:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case reply, ok := <-request.Reply:
		if !ok {
			return nil, errStepEpisodeGone
		}
		m.logCall(stepCall{identity: identity, stage: stage, fromTrainer: true,
			messages: stepMessagesFromRequest(values), reply: reply.Completion})
		return completionValue(reply), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func replyContent(response ax.Value) string {
	shaped, _ := plainStepValue(response).(map[string]any)
	results, _ := shaped["results"].([]any)
	if len(results) == 0 {
		return ""
	}
	first, _ := results[0].(map[string]any)
	content, _ := first["content"].(string)
	return content
}

// stepTurn is one stage call of a finished episode, as ax-step/1 reports it.
type stepTurn struct {
	Trained     bool `json:"trained"`
	FromTrainer bool `json:"from_trainer"`
	Record      any  `json:"record"`
}

// turns pairs each stage call with the turn record Ax made for it.
//
// Records arrive as Ax finishes them, which is not always call order: a
// program's records are handed over when its forward ends. So each call takes
// the first unused record with the same identity. A call Ax did not record
// (a program given no stage) keeps its place with a record built from the
// call itself, because ax-step/1 clients pair the trainer's completions with
// these turns by position.
func (m *stepMailbox) turns() []stepTurn {
	m.mu.Lock()
	calls := append([]stepCall(nil), m.calls...)
	records := make([]any, len(m.records))
	for i, record := range m.records {
		records[i] = plainStepValue(record)
		if plain, ok := records[i].(map[string]any); ok && m.runID != "" {
			if identity, ok := plain["identity"].(map[string]any); ok {
				if _, has := identity["runId"]; !has {
					identity["runId"] = m.runID
				}
			}
		}
	}
	m.mu.Unlock()

	used := make([]bool, len(records))
	out := make([]stepTurn, 0, len(calls))
	for _, call := range calls {
		if call.stage == "" {
			continue // a helper call: no turn
		}
		var record any
		for i, candidate := range records {
			if used[i] {
				continue
			}
			plain, _ := candidate.(map[string]any)
			if sameIdentity(plain["identity"], call.identity) {
				used[i], record = true, candidate
				break
			}
		}
		if record == nil {
			record = map[string]any{"identity": call.identity, "messages": call.messages, "reply": call.reply,
				"accepted": nil}
		}
		out = append(out, stepTurn{Trained: trainedStages[call.stage], FromTrainer: call.fromTrainer, Record: record})
	}
	return out
}

func sameIdentity(recorded any, called map[string]any) bool {
	identity, _ := recorded.(map[string]any)
	if identity == nil {
		return false
	}
	for _, key := range []string{"agentId", "stage", "componentId", "turn", "runId"} {
		if fmt.Sprint(identity[key]) != fmt.Sprint(called[key]) {
			return false
		}
	}
	return true
}

// GetFeatures forwards the support model's capability report when there is one.
//
// The stages the trainer answers have no provider to describe: the trainer is
// the model, and it decides its own output format. The support-served stages
// do have one, and ax needs its report to pick a structured-output mechanism
// that model actually accepts.
func (m *stepMailbox) GetFeatures(model string) map[string]ax.Value {
	if inner, ok := m.support.(interface {
		GetFeatures(string) map[string]ax.Value
	}); ok {
		return inner.GetFeatures(model)
	}
	return nil
}

func (m *stepMailbox) Embed(context.Context, map[string]ax.Value, map[string]ax.Value) (ax.Value, error) {
	return nil, fmt.Errorf("embedding is not available while an episode is driven step by step")
}

func (m *stepMailbox) Stream(context.Context, map[string]ax.Value, map[string]ax.Value) ([]ax.Value, error) {
	return nil, fmt.Errorf("streaming is not available while an episode is driven step by step")
}

// completionValue wraps a trainer's completion in the shape a provider would
// have returned, so nothing downstream can tell the difference.
//
// The usage keys are the ones ax's own providers write. An earlier version
// wrote "prompt" and "completion", which nothing reads: the call was counted
// and every token it reported was dropped, so a step-driven policy scored on
// efficiency as though it were free.
func completionValue(reply mailboxReply) ax.Value {
	return map[string]ax.Value{
		"results": []ax.Value{map[string]ax.Value{"content": reply.Completion, "finishReason": finishReason(reply)}},
		"model_usage": map[string]ax.Value{"ai": "step", "model": "step", "tokens": map[string]ax.Value{
			"promptTokens":     reply.PromptTokens,
			"completionTokens": reply.CompletionTokens,
			"totalTokens":      reply.PromptTokens + reply.CompletionTokens,
		}},
	}
}

// finishReason is the reply's finish reason as a provider reports it, so ax
// treats a cut-off reply as cut off rather than as one it could not parse.
func finishReason(reply mailboxReply) string {
	if reply.FinishReason == "" {
		return "stop"
	}
	return reply.FinishReason
}

// stepMessage is one rendered turn as the trainer sees it.
type stepMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// stepMessagesFromRequest renders the parked call as chat messages.
//
// Content is not always a string. A message ax adds itself — the correction it
// appends after a reply it could not parse — can arrive in another shape, and
// reading only strings handed the trainer an empty turn exactly where the
// pipeline was telling it what went wrong.
func stepMessagesFromRequest(values map[string]ax.Value) []stepMessage {
	var prompt []ax.Value
	switch value := values["chat_prompt"].(type) {
	case []ax.Value:
		prompt = value
	case *ax.AxArray:
		if value != nil {
			prompt = value.Items
		}
	}
	messages := make([]stepMessage, 0, len(prompt))
	for _, entry := range prompt {
		message, ok := entry.(map[string]ax.Value)
		if !ok {
			continue
		}
		role, _ := message["role"].(string)
		messages = append(messages, stepMessage{Role: role, Content: stepMessageContent(message["content"])})
	}
	return messages
}

// stepMessageContent reads one message's content as text: a string as it is, a
// list of parts as their text joined, anything else as JSON.
func stepMessageContent(raw ax.Value) string {
	if text, ok := raw.(string); ok {
		return text
	}
	plain := plainStepValue(raw)
	switch value := plain.(type) {
	case nil:
		return ""
	case string:
		return value
	case []any:
		var parts []string
		for _, item := range value {
			switch part := item.(type) {
			case string:
				parts = append(parts, part)
			case map[string]any:
				if text, ok := part["text"].(string); ok {
					parts = append(parts, text)
					continue
				}
				encoded, _ := json.Marshal(part)
				parts = append(parts, string(encoded))
			}
		}
		return strings.Join(parts, "\n")
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Sprint(value)
		}
		return string(encoded)
	}
}

// plainStepValue turns an ax value into plain JSON data, without ax's
// "__order" bookkeeping.
//
// The bookkeeping matters most in response_format. Left in, it sits inside a
// JSON schema's "properties" as though "__order" were a field whose schema is
// an array, which a constrained decoder rejects — or worse, obeys.
func plainStepValue(value ax.Value) any {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return value
	}
	return withoutOrderKeys(out)
}

func withoutOrderKeys(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key == "__order" {
				continue
			}
			out[key] = withoutOrderKeys(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = withoutOrderKeys(item)
		}
		return out
	default:
		return value
	}
}
