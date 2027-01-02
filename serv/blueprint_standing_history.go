package serv

import (
	"context"
	"strings"
	"time"
)

// A history binds a stored monitor to the definition that must authorize
// it. Call standingInput with the current caller before projecting cases.
type standingHistory struct {
	workflow standingWorkflow
	monitor  standingMonitor
}

func (s *graphjinService) standingHistories(ctx context.Context) ([]standingHistory, bool, error) {
	var out []standingHistory
	monitors, partial, err := s.reportMonitors(ctx, true)
	if err != nil {
		return nil, false, err
	}
	for _, m := range monitors {
		out = append(out, standingHistory{reportMonitor(m.Report.ID), m})
	}
	for _, w := range standingWorkflows {
		if !w.allowed(s, ctx) {
			continue
		}
		m, _, err := s.loadStanding(ctx, w)
		if err != nil {
			partial = true
			continue
		}
		if m.Active {
			out = append(out, standingHistory{w, m})
		}
	}
	return out, partial, nil
}

// Resolve both kinds of delivery using the saved binding. Matching a task
// or workflow alone could show recovery from an unrelated later incident.
func (s *graphjinService) standingHistoryForApproval(ctx context.Context, row map[string]any) (standingHistory, string) {
	if stringMapValue(row, "namespace") != "" {
		return standingHistory{}, ""
	}
	var w standingWorkflow
	var id, pin string
	var started time.Time
	if l := storedApprovalWatchLease(row); l != nil && l.Count != nil {
		b := l.Count
		w, id, pin, started = reportMonitor(b.Task), b.Case, b.Pin, b.Started
	} else if strings.HasPrefix(stringMapValue(row, "id"), connectorApprovalPrefix) && s.connectorWritesEnabled(ctx) {
		b := standingApprovalDelivery(row)
		if b == nil {
			return standingHistory{}, ""
		}
		var ok bool
		w, ok = standingWorkflowFor(b.Workflow)
		if !ok {
			return standingHistory{}, ""
		}
		id, pin, started = b.Case, b.Pin, b.Started
	}
	if id == "" || !w.allowed(s, ctx) {
		return standingHistory{}, ""
	}
	m, _, err := s.loadStanding(ctx, w)
	if err != nil || pin != m.Pin || !started.Equal(m.Started) {
		return standingHistory{}, ""
	}
	return standingHistory{w, m}, id
}
