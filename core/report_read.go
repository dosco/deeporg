package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

type reportSourceKey struct{}

var errReportRead = errors.New("expected a bounded single-source table report")

// WithReportRead narrows execution to an uncached, flat read of a base table
// on the specified database. Check the authorized plan before any dispatch,
// including managed handlers and multi-source plans.
func WithReportRead(ctx context.Context, source string) context.Context {
	// Never replace a different report restriction or an audience check.
	if prior := ctx.Value(reportSourceKey{}); prior != nil && prior != source {
		return context.WithValue(ctx, reportSourceKey{}, sharedReadAudience(nil))
	}
	return context.WithValue(ctx, reportSourceKey{}, source)
}

func (s *gstate) reportRead(ctx context.Context, source string) bool {
	qc := s.qcode()
	if qc == nil || len(qc.Selects) != 1 || len(qc.Roots) != 1 || s.getTargetDBCtx() == nil || s.getTargetDBCtx().name != source || !s.baseTableRead(ctx) {
		return false
	}
	sel := qc.Selects[0]
	if len(sel.Fields) == 0 || len(sel.Fields) > 32 {
		return false
	}
	aggregateOnly := true
	for _, f := range sel.Fields {
		switch f.Type {
		case qcode.FieldTypeCol:
			aggregateOnly = false
		case qcode.FieldTypeFunc:
			if !isAggregateName(strings.ToLower(f.Func.Name)) {
				return false
			}
		default:
			return false
		}
	}
	limits := rootLimitInfoFromQCode(qc, s.vmap)
	if len(limits) != 1 {
		return false
	}
	l := limits[0]
	return (aggregateOnly && l.Aggregate) || (!l.NoLimit && l.Limit > 0 && l.Limit <= 500)
}

// ExecuteReport bounds ordered groupings that would otherwise have no row
// limit. The compiler still applies tighter role limits. Only the fresh
// operation for this execution is changed, never a caller's prepared plan.
func (g *GraphJin) ExecuteReport(ctx context.Context, source, query string, vars json.RawMessage, rc *RequestConfig) (*Result, error) {
	return g.ExecuteReportPage(ctx, source, query, 0, vars, rc)
}
