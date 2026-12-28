package agent

import (
	"context"
	"encoding/json"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

type checkpointTestProvider struct {
	fakeClient
	opens, pulls int
}

func (p *checkpointTestProvider) StreamEvents(context.Context, map[string]ax.Value, map[string]ax.Value) (ax.AxChatStream, error) {
	p.opens++
	chunks := &checkpointTestChunks{provider: p}
	return chunks, nil
}

type checkpointTestChunks struct {
	provider *checkpointTestProvider
	index    int
}

func (c *checkpointTestChunks) Next() bool      { c.provider.pulls++; c.index++; return c.index <= 2 }
func (c *checkpointTestChunks) Value() ax.Value { return []string{"first", "last"}[c.index-1] }
func (*checkpointTestChunks) Err() error        { return nil }
func (*checkpointTestChunks) Close() error      { return nil }

func TestCheckpointStreamsLiveAndReplaysOnlyCompleteReplies(t *testing.T) {
	var saved json.RawMessage
	provider := new(checkpointTestProvider)
	ctx := WithStepJournal(t.Context(), func(ctx context.Context, _ string, _ any, _ bool, run func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
		if saved != nil {
			return saved, nil
		}
		result, err := run(ctx)
		if err == nil {
			saved = result
		}
		return result, err
	})
	open := func() ax.AxChatStream {
		stream, err := journalClient(ctx, provider).(ax.StreamingAIClient).StreamEvents(ctx, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	partial := open()
	if !partial.Next() || partial.Value() != "first" || provider.pulls != 1 {
		t.Fatal("first chunk was buffered")
	}
	if err := partial.Close(); err != nil || saved != nil {
		t.Fatal("partial stream became a receipt")
	}
	for range 2 {
		stream := open()
		for _, want := range []string{"first", "last"} {
			if !stream.Next() || stream.Value() != want {
				t.Fatalf("wanted chunk %s, got %v", want, stream.Value())
			}
		}
		if stream.Next() || stream.Err() != nil {
			t.Fatalf("terminal stream error: %v", stream.Err())
		}
		_ = stream.Close()
	}
	if provider.opens != 2 || saved == nil {
		t.Fatalf("provider opened %d streams", provider.opens)
	}
}
