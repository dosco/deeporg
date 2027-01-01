package core

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
)

// SourceUse is deliberately smaller than ExecutionAudit. It contains no
// operation, field, argument or result data. A cache hit is still a read.
type SourceUse struct {
	Source string
	Write  bool
	Cached bool
}

type sourceUsageKey struct{}

// WithSourceUsage observes successful data access independently of an
// execution audit (for example, a conversation's sharing proof). Passing nil
// suppresses observation for internal checks. For caller-owned transactions
// use RunCacheTransaction so the observer can wait for a confirmed commit.
func WithSourceUsage(ctx context.Context, observe func(context.Context, []SourceUse)) context.Context {
	return context.WithValue(ctx, sourceUsageKey{}, observe)
}

func sourceUsageObserver(ctx context.Context) func(context.Context, []SourceUse) {
	observe, _ := ctx.Value(sourceUsageKey{}).(func(context.Context, []SourceUse))
	return observe
}

// Follow aliases through objects and arrays. Only a populated path counts.
// A parent row by itself is not evidence of a read from a joined source.
func populatedPath(raw json.RawMessage, path []string) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false
	}
	if raw[0] == '[' {
		if len(path) == 0 {
			rest := bytes.TrimSpace(raw[1:])
			if len(rest) == 0 || rest[0] == ']' {
				return false
			}
			if rest[0] != 'n' {
				return true
			}
		}
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) == nil {
			for _, v := range values {
				if populatedPath(v, path) {
					return true
				}
			}
		}
		return false
	}
	if len(path) == 0 {
		return true
	}
	var fields map[string]json.RawMessage
	return raw[0] == '{' && json.Unmarshal(raw, &fields) == nil && populatedPath(fields[path[0]], path[1:])
}

func resultSourceUses(a *ExecutionAudit, res *Result) []SourceUse {
	if a == nil || a.Failed || res == nil || len(res.Errors) != 0 || len(res.Validation) != 0 || res.Extensions != nil &&
		(res.Extensions.Plan != nil || res.Extensions.Receipt != nil && res.Extensions.Receipt.Replay) {
		return nil
	}
	var roots map[string]json.RawMessage
	if json.Unmarshal(res.Data, &roots) != nil {
		return nil
	}
	var uses []SourceUse
	for _, f := range a.Fragments {
		// Managed roots are service objects, not reads of their hosting DB.
		// An opaque operation may still have known, attributable fragments.
		if f.Kind == "managed" || f.Source == "" || f.Failed != 0 || f.Direct+f.Cached == 0 {
			continue
		}
		for _, t := range f.Uses {
			if len(t.Path) == 0 || t.Mode != "read" && t.Mode != "write" {
				continue
			}
			for _, cached := range []bool{false, true} {
				if cached && f.Cached == 0 || !cached && f.Direct == 0 {
					continue
				}
				use := SourceUse{Source: f.Source, Write: t.Mode == "write", Cached: cached}
				if !slices.Contains(uses, use) && populatedPath(roots[t.Path[0]], t.Path[1:]) {
					uses = append(uses, use)
				}
			}
		}
	}
	return uses
}

// A failed multi-source request can still contain a committed write. Trust
// only explicit acknowledgements, never the fact that a plan was dispatched.
func confirmedSourceWrites(ext *ResultExtensions) []SourceUse {
	if ext == nil || ext.Receipt != nil && ext.Receipt.Replay {
		return nil
	}
	var uses []SourceUse
	add := func(source string) {
		use := SourceUse{Source: source, Write: true}
		if source != "" && !slices.Contains(uses, use) {
			uses = append(uses, use)
		}
	}
	for _, w := range ext.ChangeSetWrites {
		if w.Status == SourceWriteApplied && !w.Replay || w.Compensation == SourceWriteApplied && !w.CompensationReplay {
			add(w.Source)
		}
	}
	if len(ext.ChangeSetWrites) == 0 {
		for _, w := range ext.SourceWrites {
			if w.Status == SourceWriteApplied {
				add(w.Source)
			}
		}
	}
	return uses
}

func (s *gstate) publishSourceUsage(ctx context.Context, res *Result, err error) {
	if s.management || s.trustedReservedRole || s.audit == nil {
		return
	}
	observe := sourceUsageObserver(ctx)
	if observe == nil {
		return
	}
	var uses []SourceUse
	if err == nil {
		uses = resultSourceUses(s.audit, res)
	} else if res != nil && s.audit.Operation == "mutation" {
		uses = confirmedSourceWrites(res.Extensions)
	}
	if len(uses) == 0 {
		return
	}
	if tx := s.tx(); tx != nil {
		// An unmanaged transaction may still roll back. Its owner must
		// report the final outcome at its own commit boundary.
		if v, ok := cacheTransactions.Load(tx); ok {
			p := v.(*cacheTransaction)
			p.mu.Lock()
			p.onCommit = append(p.onCommit, func() { observe(ctx, uses) })
			p.mu.Unlock()
		}
		return
	}
	observe(ctx, uses)
}

// ObserveDelivery records only results accepted by a subscription consumer.
// Validation subscriptions, polling and discarded buffers are not deliveries.
func (m *Member) ObserveDelivery(ctx context.Context, res *Result) {
	observe := sourceUsageObserver(ctx)
	if observe == nil || m == nil || res == nil || len(res.Errors) != 0 {
		return
	}
	if m.sub != nil && m.sub.kind == subscriptionSystem {
		if db := m.sub.s.getTargetDBCtx(); db == nil || db.nano == nil {
			return
		}
	}
	var roots map[string]json.RawMessage
	if json.Unmarshal(res.Data, &roots) != nil {
		return
	}
	var uses []SourceUse
	for _, root := range m.roots {
		if root.Database == "" || !populatedPath(roots[root.FieldName], nil) {
			continue
		}
		use := SourceUse{Source: root.Database}
		if !slices.Contains(uses, use) {
			uses = append(uses, use)
		}
	}
	if len(uses) > 0 {
		observe(ctx, uses)
	}
}
