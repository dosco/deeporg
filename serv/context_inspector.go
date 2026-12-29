package serv

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// A run's inspector is owner-only. Keep structured settings and matched
// references, excluding conversation, query results and hidden source data.
type contextInspectorKey struct{}
type inspectedContext struct {
	Agent       string            `json:"agent"`
	Delegate    *int              `json:"delegate,omitempty"`
	Role        string            `json:"role"`
	Sources     map[string]bool   `json:"sources,omitempty"`
	Facts       map[string]any    `json:"facts"`
	Origins     map[string]string `json:"origins,omitempty"`
	Revisions   map[string]int64  `json:"revisions,omitempty"`
	Definitions []string          `json:"definitions,omitempty"`
}

func inspectOperating(ctx context.Context, op *gjagent.OperatingContext, agent, question string) {
	recorder, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder)
	if recorder == nil || op == nil {
		return
	}
	scope := workspaceScope(ctx)
	// Community entries are reauthorized by name below. Do not persist
	// their text a second time in organization matches.
	projected := *op
	projected.Community = nil
	view := inspectedContext{Agent: agent, Role: runtimeRoleClass(ctx), Sources: maps.Clone(scope.sources), Origins: maps.Clone(op.Origins), Revisions: maps.Clone(op.Revisions), Facts: projected.PromptFor(question)}
	delete(view.Facts, "business_definitions")
	delete(view.Facts, "verified_calculations")
	// Keep the entries that were matched, never the full hidden register.
	for _, d := range op.Definitions {
		view.Definitions = append(view.Definitions, d.Name)
	}
	if idx, ok := ctx.Value(auditDelegateKey{}).(int); ok {
		view.Delegate = &idx
	}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.closed {
		return
	}
	if view.Origins == nil && agent == "worker" {
		view.Origins = map[string]string{}
		for _, prior := range recorder.audit.Context {
			if prior.Agent == "lead" {
				for k, v := range prior.Origins {
					if !strings.HasPrefix(k, "personal.") {
						view.Origins[k] = v
					}
				}
				break
			}
		}
	}
	if len(recorder.audit.Context) >= 12 {
		recorder.audit.ContextPartial = true
		return
	}
	next := append(recorder.audit.Context, view)
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > 14<<10 {
		recorder.audit.ContextPartial = true
		return
	}
	recorder.audit.Context = next
}

func (s *graphjinService) inspectRun(ctx context.Context, row map[string]any, a *threadAudit) {
	owner, ok := artifactUserID(ctx)
	if !ok || !matchesThreadOwner(row, owner, workAccountID(ctx)) || a.Policy != workspaceScope(ctx).version || isAgentCaller(ctx) || !labelMatches(ctx, stringMapValue(row, "label_scope")) {
		a.Context = nil
		a.ContextPartial = false
		return
	}
	// Source grants can also narrow independently of the stored policy.
	current := workspaceScope(ctx)
	for i := range a.Context {
		v := &a.Context[i]
		if v.Role != runtimeRoleClass(ctx) {
			a.Context = nil
			a.ContextPartial = true
			return
		}
		for name, write := range v.Sources {
			if now, ok := current.sources[name]; !ok || write && !now {
				a.Context = nil
				a.ContextPartial = true
				return
			}
		}
		if len(v.Definitions) > 0 {
			if !s.canReadCommunity(ctx) {
				v.Definitions = nil
				continue
			}
			book, err := s.definitionBook(ctx, stringMapValue(row, "label_scope"), v.Revisions["definitions"])
			if err != nil {
				v.Definitions = nil
				continue
			}
			var snap *core.CatalogSnapshot
			v.Definitions = slices.DeleteFunc(v.Definitions, func(name string) bool {
				r, ok := book.Published[metricKey(name)]
				if ok && r.Entry.CardID != "" && snap == nil {
					snap = s.metricCatalog(ctx)
				}
				return !ok || s.bindDefinition(ctx, snap, &r) != nil
			})
		}
	}
}
