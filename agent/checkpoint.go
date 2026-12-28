package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/dosco/graphjin/core/v4"
)

// MarshalMutationResult saves the same tool result the data agent receives.
func MarshalMutationResult(result *core.Result) (json.RawMessage, error) {
	return json.Marshal(executeResultFromCore(result, nil))
}

// StepJournal persists the result of an operation in a single execution lane.
// An effect must be reserved durably before calling it. An unfinished effect
// cannot be executed again by a replacement worker.
type StepJournal func(context.Context, string, any, bool, func(context.Context) (json.RawMessage, error)) (json.RawMessage, error)
type journalKey struct{}

func WithStepJournal(ctx context.Context, journal StepJournal) context.Context {
	return context.WithValue(ctx, journalKey{}, journal)
}

func Checkpoint[T any](ctx context.Context, name string, input any, effect bool, call func() (T, error)) (T, error) {
	return CheckpointContext(ctx, name, input, effect, func(context.Context) (T, error) { return call() })
}

// CheckpointContext also passes the reservation context to a tool that can
// establish a narrower execution guarantee after compiling its request.
func CheckpointContext[T any](ctx context.Context, name string, input any, effect bool, call func(context.Context) (T, error)) (T, error) {
	journal, _ := ctx.Value(journalKey{}).(StepJournal)
	if journal == nil {
		return call(ctx)
	}
	var result T
	called := false
	raw, err := journal(ctx, name, input, effect, func(stepCtx context.Context) (json.RawMessage, error) {
		called = true
		var err error
		result, err = call(stepCtx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	})
	if err == nil && !called {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		err = dec.Decode(&result)
	}
	return result, err
}

// The recorded model decisions reconstruct Ax's control flow, including the
// questions given to parallel workers. Each worker has its own call sequence.
type checkpointClient struct {
	ax.AIClient
	ctx context.Context
}

func journalClient(ctx context.Context, client ax.AIClient) ax.AIClient {
	if j, _ := ctx.Value(journalKey{}).(StepJournal); j != nil {
		c := checkpointClient{client, ctx}
		if streaming, ok := client.(ax.StreamingAIClient); ok {
			return streamingCheckpointClient{c, streaming}
		}
		return c
	}
	return client
}
func (c checkpointClient) GetFeatures(model string) map[string]ax.Value {
	if f, ok := c.AIClient.(interface {
		GetFeatures(string) map[string]ax.Value
	}); ok {
		return f.GetFeatures(model)
	}
	return nil
}

// Ax's runtime preview includes timestamps and a sample of Go map keys.
// The durable lane, ordinal and stage identify a decision. Worker questions
// and actual tool inputs are independently pinned before they execute.
func modelStage(request map[string]ax.Value) any {
	prompt := anySlice(request["chat_prompt"])
	if len(prompt) == 0 {
		return request
	}
	system := mapValue(prompt[0])
	return []any{system, request["model"], request["response_format"], request["function_call"], request["_ax_step_index"]}
}

func (c checkpointClient) Chat(ctx context.Context, request, options map[string]ax.Value) (ax.Value, error) {
	return Checkpoint(c.ctx, "model.chat", modelStage(request), false, func() (ax.Value, error) { return c.AIClient.Chat(ctx, request, options) })
}
func (c checkpointClient) Stream(ctx context.Context, request, options map[string]ax.Value) ([]ax.Value, error) {
	return Checkpoint(c.ctx, "model.stream", modelStage(request), false, func() ([]ax.Value, error) { return c.AIClient.Stream(ctx, request, options) })
}

// Preserve incremental provider streaming. Ax pulls each live chunk before
// asking for the next one. Only a fully consumed stream becomes a receipt.
type streamingCheckpointClient struct {
	checkpointClient
	provider ax.StreamingAIClient
}

func (c streamingCheckpointClient) StreamEvents(ctx context.Context, request, options map[string]ax.Value) (ax.AxChatStream, error) {
	chunks := func(yield func(ax.Value, error) bool) {
		live, closed := false, false
		values, err := Checkpoint(c.ctx, "model.streamEvents", modelStage(request), false, func() ([]ax.Value, error) {
			live = true
			stream, err := c.provider.StreamEvents(ctx, request, options)
			if err != nil {
				return nil, err
			}
			if stream == nil {
				return nil, errors.New("model returned an empty stream")
			}
			defer stream.Close()
			var saved []ax.Value
			for stream.Next() {
				v := stream.Value()
				saved = append(saved, v)
				if !yield(v, nil) {
					closed = true
					return nil, context.Canceled
				}
			}
			return saved, stream.Err()
		})
		if closed {
			return
		}
		if err != nil {
			yield(nil, err)
			return
		}
		if !live {
			for _, v := range values {
				if !yield(v, nil) {
					return
				}
			}
		}
	}
	next, stop := iter.Pull2(chunks)
	return &checkpointStream{next: next, stop: stop}, nil
}

type checkpointStream struct {
	next  func() (ax.Value, error, bool)
	stop  func()
	value ax.Value
	err   error
}

func (s *checkpointStream) Next() bool {
	if s.err != nil {
		return false
	}
	var ok bool
	s.value, s.err, ok = s.next()
	return ok && s.err == nil
}
func (s *checkpointStream) Value() ax.Value { return s.value }
func (s *checkpointStream) Err() error      { return s.err }
func (s *checkpointStream) Close() error    { s.stop(); return nil }
