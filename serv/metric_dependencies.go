package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only owner-visible predicates on active metric revisions belong in an
// impact preview. Never give the model the underlying approval or watch.
func (s *graphjinService) analysisDependencies(ctx context.Context, scope *analysisScope) error {
	const maxRows = 64
	owner := workOwnerScope(ctx, scope.Owner)
	now := time.Now().UTC()
	add := func(kind, ref, id, op string, raw any) {
		target, e := metricTarget(raw)
		if e != nil || ref == "" || id == "" {
			return
		}
		switch op {
		case "gte", "lte", "gt", "lt", "eq":
		default:
			return
		}
		for source, reg := range scope.Registries {
			for _, m := range reg.Measures {
				if m.MetricID != id {
					continue
				}
				reg.Dependencies = append(reg.Dependencies, core.MetricDependency{Measure: m.Name, Kind: kind, Ref: ref, Operator: op, Target: target})
				scope.Registries[source] = reg
			}
		}
	}
	objectives := map[string]map[string]any{}
	addObjective := func(kind, ref string, v watchMetric) {
		add(kind, ref, v.MetricID, v.Op, v.Threshold)
		for _, c := range v.Objective.Constraints {
			add(kind, ref, c.MetricID, c.Op, c.Threshold)
		}
	}
	if s.watchesEnabled() && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		rows, e := s.internalStoreRows(ctx, s.storeQuery("watches", watchStoreFields).Where(owner, gql.Eq("enabled", true), gql.Eq("status", "active")).OrderBy(gql.Asc("id")).Limit(maxRows+1))
		if e != nil || len(rows) > maxRows {
			return errAnalysisUnavailable
		}
		for _, row := range rows {
			if !matchesThreadOwner(row, scope.Owner, scope.Account) || !watchRowRunnableAt(row, now) {
				continue
			}
			v, ok := parseWatchMetricJSON(jsonMapString(row, "metric_json"))
			if !ok || v.grouped() || v.MetricID == "" {
				continue
			}
			ref := stringMapValue(row, "name")
			if v.Objective == nil {
				add("watch", ref, v.MetricID, v.Op, v.Threshold)
				continue
			}
			if _, err := s.resolveObjective(ctx, v); err != nil {
				continue
			}
			objectives[stringMapValue(row, "id")] = row
			addObjective("objective", ref, v)
		}
	}
	if s.approvalsEnabled() && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) {
		rows, e := s.internalStoreRows(ctx, s.storeQuery("approvals", approvalStoreFields).Where(owner, gql.Eq("status", approvalStatusPending), gql.Or(gql.Eq("expect_json", metricExpectationRef), gql.Eq("origin", "objective"))).OrderBy(gql.Asc("id")).Limit(maxRows+1))
		if e != nil || len(rows) > maxRows {
			return errAnalysisUnavailable
		}
		for _, row := range rows {
			if !matchesThreadOwner(row, scope.Owner, scope.Account) || stringMapValue(row, "namespace") != "" || approvalStatus(row, now) != approvalStatusPending || !s.permissionApprovalReadable(ctx, row) || storedApprovalHash(row) != stringMapValue(row, "hash") {
				continue
			}
			if isObjectiveApproval(row) {
				var detail struct {
					Objective objectiveBinding `json:"objective"`
				}
				if json.Unmarshal([]byte(jsonMapString(row, "summary_json")), &detail) != nil {
					continue
				}
				current := objectives[detail.Objective.Watch]
				if !detail.Objective.matchesWatch(row, current) {
					continue
				}
				if v, ok := parseWatchMetricJSON(jsonMapString(current, "metric_json")); ok && v.Objective != nil {
					addObjective("decision", stringMapValue(row, "id"), v)
				}
				continue
			}
			exp := expectationFromRow(row)
			if exp == nil || exp.Metric == nil {
				continue
			}
			m := exp.Metric
			if _, err := s.currentMetricRead(ctx, "", exp); err != nil {
				continue
			}
			if m.Scenario != nil && s.scenarioHistory(ctx, row, now) == nil {
				continue
			}
			ref := stringMapValue(row, "id")
			add("decision", ref, m.ID, exp.Op, m.Target)
			if m.Scenario != nil {
				for _, c := range m.Scenario.Request.Constraints {
					add("decision", ref, c.ID, c.Op, c.Value)
				}
			}
		}
	}
	return nil
}

func analysisAnswer(a core.MetricAnalysis, edit string) string {
	var b strings.Builder
	if a.Window != nil {
		fmt.Fprintf(&b, "Recorded change from %s to %s using today's definitions and access.", a.Window.From, a.Window.To)
	} else {
		fmt.Fprintf(&b, "Projected impact of %s. The preview was rolled back.", edit)
	}
	labels := map[string]string{}
	for _, m := range a.Metrics {
		labels[m.Name] = m.Label
		report := m.Report
		unit := ""
		if m.Unit != "" && m.Unit != "number" {
			unit = " " + m.Unit
		}
		verb := "would go"
		if a.Window != nil {
			verb = "went"
		}
		fmt.Fprintf(&b, "\n• %s %s from %s to %s%s (net %s).", m.Label, verb, report.Baseline.Total, report.Current.Total, unit, report.Delta)
		if len(report.Contributions) == 0 {
			b.WriteString(" No contributions changed.")
			continue
		}
		if len(report.Contributions) > 8 {
			for _, g := range m.Groups {
				fmt.Fprintf(&b, " %d %s (net %s).", g.Rows, g.Kind, g.Delta)
			}
		}
		for _, c := range report.Contributions[:min(8, len(report.Contributions))] {
			if c.Kind == "changed" {
				fmt.Fprintf(&b, " ID %s changed from %s to %s.", c.ID, c.Before, c.After)
			} else {
				fmt.Fprintf(&b, " ID %s %s (%s).", c.ID, c.Kind, c.Delta)
			}
		}
		if n := len(report.Contributions) - 8; n > 0 {
			fmt.Fprintf(&b, " %d additional keys included in totals.", n)
		}
	}
	if a.Window != nil {
		b.WriteString("\nThese rows explain the arithmetic. They cannot establish the cause or who made a change.")
	} else {
		decisions := map[string]int{}
		for _, d := range a.Dependencies {
			matches := [2]string{"missed", "met"}
			if d.Kind == "watch" {
				matches = [2]string{"clear", "matched"}
			}
			status := func(v bool) string {
				if v {
					return matches[1]
				}
				return matches[0]
			}
			op := map[string]string{"gt": ">", "lt": "<", "eq": "=", "gte": "≥", "lte": "≤"}[d.Operator]
			ref := fmt.Sprintf("%s %q", d.Kind, d.Ref)
			if d.Kind == "decision" {
				if decisions[d.Ref] == 0 {
					decisions[d.Ref] = len(decisions) + 1
				}
				ref = fmt.Sprintf("Pending decision %d", decisions[d.Ref])
			}
			fmt.Fprintf(&b, "\n• %s checks %s %s %s. Previously %s, projected %s.", ref, labels[d.Measure], op, d.Target, status(d.Before), status(d.After))
		}
		b.WriteString("\nOnly the listed metrics and linked conditions were checked. No alert was sent or decision made.")
	}
	return b.String()
}
