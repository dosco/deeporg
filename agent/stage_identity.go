package agent

import (
	"context"
	"encoding/json"

	ax "github.com/ax-llm/ax/packages/go"
)

// Stage identity and turn records from Ax.
//
// Ax attaches a stage identity to the calls a pipeline stage makes
// (options["stageIdentity"]): the agent's distiller, executor and responder,
// and any AxGen forward given a "stage" option, which is how GraphJin's own
// finalize and selection programs name themselves. Given onTurnRecord, it also
// hands over a record of every such call: the exact prompt, the reply, whether
// Ax accepted it, the correction it sent back and what the code returned.

// StageOf names the stage a model call belongs to. The identity Ax attached
// is the answer when there is one. The prompt-sentence markers
// (StageOfChatRequest) remain for a call that carries none — a program run
// without a stage, or an Ax older than the identity.
func StageOf(request, options map[string]ax.Value) string {
	if identity := StageIdentity(options); identity != nil {
		if stage, _ := identity["stage"].(string); stage != "" {
			return stage
		}
	}
	return StageOfChatRequest(request)
}

// StageIdentity is the identity Ax attached to a model call, as plain data,
// or nil when the call carries none.
func StageIdentity(options map[string]ax.Value) map[string]any {
	raw := options["stageIdentity"]
	if raw == nil {
		raw = options["stage_identity"]
	}
	if raw == nil {
		return nil
	}
	identity, _ := plainValue(raw).(map[string]any)
	if len(identity) == 0 {
		return nil
	}
	return identity
}

// plainValue turns an Ax value into plain JSON data, without the "__order"
// bookkeeping Ax's ordered maps carry.
func plainValue(value ax.Value) any {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	return dropOrderKeys(out)
}

func dropOrderKeys(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if key != "__order" {
				out[key] = dropOrderKeys(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = dropOrderKeys(item)
		}
		return out
	default:
		return value
	}
}

// TurnRecorder is a client that wants Ax's turn record for every stage call a
// run makes through it. Other clients incur no recording cost.
type TurnRecorder interface {
	RecordTurn(record map[string]ax.Value) error
}

type trainingKey struct{}
type trainingRun struct {
	client  ax.AIClient
	options map[string]ax.Value
}

// WithTrainingRun binds one in-process evaluation request. No model credentials,
// callback handles or optimizer state cross the HTTP wire.
func WithTrainingRun(ctx context.Context, client ax.AIClient, options map[string]ax.Value) context.Context {
	return context.WithValue(ctx, trainingKey{}, &trainingRun{client, options})
}

func (a *Agent) runClient(ctx context.Context, cfg Config) (ax.AIClient, error) {
	if run, ok := ctx.Value(trainingKey{}).(*trainingRun); ok {
		return run.client, nil
	}
	return a.newClient(cfg)
}

// TrainingProgram describes the worker before caller-specific tools are bound.
func TrainingProgram() *ax.AxAgent {
	return ax.NewAgent(agentSignature, map[string]any{"contextFields": []any{"context"}, "directResponse": "off", "runtime": map[string]any{"language": "JavaScript"}})
}

type turnRecorderKey struct{}

// withTurnRecorder remembers the run's recorder, when its client is one, for
// the programs the run builds after the client has been wrapped.
func withTurnRecorder(ctx context.Context, client ax.AIClient) context.Context {
	if recorder, ok := client.(TurnRecorder); ok {
		return context.WithValue(ctx, turnRecorderKey{}, recorder)
	}
	return ctx
}

func turnRecorderFrom(ctx context.Context) TurnRecorder {
	if ctx == nil {
		return nil
	}
	recorder, _ := ctx.Value(turnRecorderKey{}).(TurnRecorder)
	return recorder
}

// withStage names a GraphJin-owned program's calls and, when the run has a
// recorder, asks Ax for their turn records. An agent forward passes no stage:
// its stages name themselves.
func withStage(ctx context.Context, options map[string]ax.Value, stage string) map[string]ax.Value {
	if stage != "" {
		options["stage"] = stage
	}
	if recorder := turnRecorderFrom(ctx); recorder != nil {
		options["onTurnRecord"] = ax.AxTurnRecordFn(recorder.RecordTurn)
	}
	if run, ok := ctx.Value(trainingKey{}).(*trainingRun); ok {
		for key, value := range run.options {
			if key == "usageContext" {
				merged := map[string]any{}
				for _, raw := range []any{options[key], value} {
					fields, _ := raw.(map[string]any)
					for k, v := range fields {
						merged[k] = v
					}
				}
				value = merged
			}
			options[key] = value
		}
	}
	return options
}

// ReplyContractSink is a TurnRecorder that also wants the executor's and
// distiller's reply contracts, read from the agent a run builds. A step server
// describes them in /step/info without having to build an agent itself.
type ReplyContractSink interface {
	ReplyContracts(contracts map[string]any)
}

// reportReplyContracts hands the run's recorder the reply contracts of the
// agent it built.
func reportReplyContracts(ctx context.Context, program Program) {
	sink, ok := turnRecorderFrom(ctx).(ReplyContractSink)
	if !ok {
		return
	}
	contracter, ok := program.(interface {
		GetReplyContract(stage string) (map[string]ax.Value, error)
	})
	if !ok {
		return
	}
	contracts := map[string]any{}
	for _, stage := range []string{StageExecutor, StageDistiller} {
		if contract, err := contracter.GetReplyContract(stage); err == nil {
			contracts[stage] = plainValue(contract)
		}
	}
	sink.ReplyContracts(contracts)
}
