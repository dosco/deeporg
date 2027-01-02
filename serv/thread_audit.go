package serv

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Execution metadata belongs to a run. It is never included in the agent's
// response, events, history, or instructions. Missing records remain unknown.
const maxRunAuditBytes = 32 << 10

// A later answer inherits the evidence for every exchange in its prompt.
type historyDependencies struct {
	NoteKeys []string `json:"note_keys,omitempty"`
	SkillKey string   `json:"skill_key,omitempty"`
}

type auditInputs struct {
	historyDependencies
	Bot               string         `json:"bot,omitempty"`
	BotKey            string         `json:"bot_key,omitempty"`
	Initiator         string         `json:"initiator,omitempty"`
	Isolated          bool           `json:"isolated,omitempty"`
	PermissionHistory bool           `json:"permission_history,omitempty"`
	LabelKey          string         `json:"label_scope,omitempty"`
	Operating         map[string]any `json:"operating,omitempty"`
	ReviewedInputs    bool           `json:"checked,omitempty"`
	PriorRuns         []string       `json:"prior_runs,omitempty"`
	OtherHistory      bool           `json:"other_history,omitempty"`
	Supplied          bool           `json:"supplied,omitempty"`
}

func (i *auditInputs) inherit(d historyDependencies) {
	i.notes(d.NoteKeys)
	if d.SkillKey != "" {
		if i.SkillKey != "" && i.SkillKey != d.SkillKey {
			i.Isolated = true
		}
		i.SkillKey = d.SkillKey
	}
}

func (i *auditInputs) notes(keys []string) {
	for _, key := range keys {
		if slices.Contains(i.NoteKeys, key) {
			continue
		}
		if len(i.NoteKeys) >= 64 {
			i.Isolated = true
			return
		}
		i.NoteKeys = append(i.NoteKeys, key)
	}
}

func (i *auditInputs) history(run string) {
	if run == "" || len(run) > 256 || len(i.PriorRuns) >= 64 {
		i.OtherHistory = true
		return
	}
	if !slices.Contains(i.PriorRuns, run) {
		i.PriorRuns = append(i.PriorRuns, run)
	}
}

type threadQueryAudit struct {
	core.ExecutionAudit
	EmptyLookup bool `json:"empty_lookup,omitempty"`
	leadLookup  *leadCatalogLookup
	LookupKind  string `json:"lookup_kind,omitempty"`
	Delegate    *int   `json:"delegate,omitempty"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

type threadAudit struct {
	Delegations    *gjagent.DelegationCounts `json:"delegations,omitempty"`
	Context        []inspectedContext        `json:"context,omitempty"`
	ContextPartial bool                      `json:"context_partial,omitempty"`
	Version        int                       `json:"v"`
	Coverage       string                    `json:"coverage"`
	Inputs         auditInputs               `json:"inputs"`
	Queries        []threadQueryAudit        `json:"queries"`
	Truncated      bool                      `json:"truncated,omitempty"`
	Config         string                    `json:"config,omitempty"`
	Policy         string                    `json:"policy,omitempty"`
}

type auditDelegateKey struct{}
type auditDryRunKey struct{}
type leadLookupKey struct{}
type leadCatalogLookup struct {
	kind  string
	empty atomic.Bool
}

type runAuditRecorder struct {
	// A verified document selection can authorize an edit of that exact
	// selection. It remains a private input for every other use of the audit.
	documentBinding string
	mu              sync.Mutex
	audit           threadAudit
	remaining       int
	closed          bool
}

func newRunAudit(ctx context.Context, config string, inputs auditInputs) *runAuditRecorder {
	return &runAuditRecorder{
		remaining: maxRunAuditBytes,
		audit: threadAudit{
			Version: 1, Coverage: "complete", Queries: []threadQueryAudit{},
			Inputs: inputs, Config: config, Policy: workspaceScope(ctx).version,
		},
	}
}

// Bound retained identifiers and slice sizes while workers are running.
// The exact encoded byte limit, including escaping, is checked at settlement.
func auditCost(a core.ExecutionAudit) int {
	cost := 64
	for _, f := range a.Fragments {
		cost += 64 + len(f.Source) + len(f.Mount) + len(f.SchemaKey)
		for _, u := range f.Uses {
			cost += 64 + len(u.Schema) + len(u.Table) + len(u.Scope)
			for _, part := range u.Path {
				cost += 16 + len(part)
			}
			for _, c := range u.Columns {
				cost += 64 + len(c.Name) + len(c.As) + len(c.Via) + len(c.Aggregate)
			}
		}
	}
	return cost
}

func (r *runAuditRecorder) record(ctx context.Context, a core.ExecutionAudit) {
	q := threadQueryAudit{ExecutionAudit: a}
	q.leadLookup, _ = ctx.Value(leadLookupKey{}).(*leadCatalogLookup)
	if index, ok := ctx.Value(auditDelegateKey{}).(int); ok {
		q.Delegate = &index
	}
	q.DryRun, _ = ctx.Value(auditDryRunKey{}).(bool)
	cost := auditCost(a)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.audit.Truncated {
		return
	}
	if cost > r.remaining {
		r.audit.Coverage = "partial"
		r.audit.Truncated = true
		return
	}
	r.remaining -= cost
	if a.Partial {
		r.audit.Coverage = "partial"
	}
	r.audit.Queries = append(r.audit.Queries, q)
}

func (r *runAuditRecorder) snapshot() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	r.closed = true
	a := r.audit
	if r.documentBinding != "" {
		a.Inputs.Supplied = true
	}
	r.audit.Queries = nil
	r.mu.Unlock()
	for i := range a.Queries {
		q := &a.Queries[i]
		if q.leadLookup != nil {
			q.EmptyLookup = q.leadLookup.empty.Load()
			q.LookupKind = q.leadLookup.kind
		}
	}
	for {
		raw, err := json.Marshal(a)
		if err != nil {
			return ""
		}
		if len(raw) <= maxRunAuditBytes {
			return string(raw)
		}
		// Optional counters must never displace evidence used to authorize
		// a later turn or explain an earlier query.
		if a.Delegations != nil {
			a.Delegations = nil
			continue
		}
		if len(a.Context) > 0 {
			a.Context = nil
			a.ContextPartial = true
			continue
		}
		if len(a.Queries) == 0 {
			return ""
		}
		// Drop whole executions. Never cut through JSON or an identifier.
		a.Coverage = "partial"
		a.Truncated = true
		a.Queries = a.Queries[:len(a.Queries)/2]
	}
}

// Resolve current permissions before any managed filtering or projection.
// An alias or a child path can refer to another fragment of the same query,
// so suppress the entire query if any dependency is unavailable.
func (s *graphjinService) threadAuditView(ctx context.Context, row map[string]any) *threadAudit {
	raw := jsonMapString(row, "execution_audit")
	var a threadAudit
	if raw == "" || json.Unmarshal([]byte(raw), &a) != nil || a.Version != 1 || a.Queries == nil || (a.Coverage != "complete" && a.Coverage != "partial") {
		return nil
	}
	if a.Config != s.conf().storeVersion {
		return nil
	}
	if !labelMatches(ctx, a.Inputs.LabelKey) {
		return nil
	}
	s.inspectRun(ctx, row, &a)
	a.Delegations = nil
	a.Inputs.LabelKey, a.Inputs.BotKey = "", ""
	a.Inputs.historyDependencies = historyDependencies{}
	a.Config, a.Policy = "", ""
	a.Inputs.ReviewedInputs = false
	visible := s.gj().AuditVisibility(ctx)
	a.Queries = slices.DeleteFunc(a.Queries, func(q threadQueryAudit) bool {
		if !s.auditQueryVisible(ctx, visible, q) {
			a.Coverage = "partial"
			return true
		}
		return false
	})
	for i := range a.Queries {
		a.Queries[i].EmptyLookup = false
		a.Queries[i].LookupKind = ""
		for j := range a.Queries[i].Fragments {
			f := &a.Queries[i].Fragments[j]
			f.Mount, f.SchemaKey, f.Opaque = "", "", false
			for k := range f.Uses {
				f.Uses[k].Scope = ""
				f.Uses[k].Functions = false
			}
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	return &a
}
