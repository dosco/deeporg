package serv

import (
	"context"
	"sync"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// The lead resolves the opaque handle. The service independently owns the
// read-only runner under the corresponding delegation number. The registry
// lives for one Run, including when several questions run in parallel.
type turnWorkers struct {
	mu   sync.Mutex
	open map[int]openWorker
}

type openWorker struct {
	runner graphjinAgentRunner
	scope  string
}

func (w *turnWorkers) retain(ctx context.Context, ns string, d gjagent.DelegateRequest, runner graphjinAgentRunner, resp gjagent.Response) {
	if !d.KeepOpen || !d.ReadOnly || d.Proposal || d.StatedChange || d.Compare || d.Goal ||
		resp.Approval != nil || resp.PermissionContext || resp.Refusal != nil || len(resp.Errors) > 0 ||
		(resp.Status != gjagent.StatusAnswered && resp.Status != gjagent.StatusNeedsClarification) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.open == nil {
		w.open = make(map[int]openWorker)
	}
	w.open[d.Index] = openWorker{runner, proposalScope(ctx, "", "", ns)}
}

func (w *turnWorkers) resume(ctx context.Context, ns string, d gjagent.DelegateRequest) (graphjinAgentRunner, error) {
	prev := d.ReplyTo
	if prev == nil || !d.ReadOnly || d.Goal || d.StatedChange || d.Proposal || prev.Index <= 0 || prev.Index >= d.Index || !core.SourceAccessStillCurrent(ctx) {
		return nil, errAccessResourceUnavailable
	}
	w.mu.Lock()
	worker := w.open[prev.Index]
	delete(w.open, prev.Index)
	w.mu.Unlock()
	if worker.runner == nil || worker.scope != proposalScope(ctx, "", "", ns) {
		return nil, errAccessResourceUnavailable
	}
	return worker.runner, nil
}

func priorExchange(d gjagent.DelegateRequest) map[string]any {
	prior := map[string]any{"question": d.ReplyTo.Question, "answer": d.ReplyTo.Answer}
	if d.Compare && d.ComparisonData != nil {
		prior["data"] = d.ComparisonData
	}
	return prior
}
