package serv

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// A recurring report is an existing assignment with a local monitoring
// policy. Its task pins the release, bot, skill, publication and date filter.
// There is no catalog entry or executable operation per count.
const (
	reportMonitorKind    = "blueprint_report_monitor_v1"
	reportMonitorRelease = "report/1"
)

type standingCountRule struct {
	Grant     blueprintGrant `json:"grant,omitzero"`
	Direction string         `json:"direction"`
	Threshold int            `json:"threshold"`
	Recovery  int            `json:"recovery"`
	Checks    int            `json:"checks"`
}

func (c standingCountRule) valid() bool {
	if c.Grant != (blueprintGrant{}) && (c.Grant.ID == "" || c.Grant.Authority <= 0) {
		return false
	}
	if c.Checks < 1 || c.Checks > 30 || c.Threshold < 0 || c.Threshold > maxBlueprintMaximum || c.Recovery < 0 || c.Recovery > maxBlueprintMaximum {
		return false
	}
	switch c.Direction {
	case "above":
		return c.Recovery <= c.Threshold
	case "below":
		return c.Threshold > 0 && c.Recovery >= c.Threshold
	}
	return false
}

// Read-only reports have no connector or team handoff. Their owner needs
// the normal report and clock permissions, plus a private Inbox.
func (s *graphjinService) canScheduleBlueprintReport(ctx context.Context) bool {
	return s.blueprintsAllowed(ctx) && s.workspaceDirectory != nil && workspaceScope(ctx).membership != "" &&
		s.notificationsEnabled() && s.canUseStandingClock(ctx) && s.reviewNamespace(ctx) == ""
}

func (w standingWorkflow) allowed(s *graphjinService, ctx context.Context) bool {
	if w.ReportTask != "" {
		return s.canScheduleBlueprintReport(ctx)
	}
	return s.standingAllowed(ctx)
}

func reportMonitor(task string) standingWorkflow {
	return standingWorkflow{Release: reportMonitorRelease, Kind: reportMonitorKind, ReportTask: task,
		Title: "Blueprint count", Cron: "0 9 * * *", Inputs: []standingBlueprintSlot{{ID: "count", Name: "Saved published count"}}}
}

func (s *graphjinService) reportAssignment(ctx context.Context, task string) (blueprintBinding, error) {
	if !strings.HasPrefix(task, "task:bp_") || len(task) != len("task:bp_")+32 || !s.blueprintsAllowed(ctx) {
		return blueprintBinding{}, errBlueprintStale
	}
	row, err := s.internalTaskStoreRow(ctx, task)
	a, ok := blueprintAssignment(ctx, "", row)
	if err != nil || !ok || a.id(ctx, "") != task {
		return blueprintBinding{}, errBlueprintStale
	}
	return a, nil
}

type standingInput struct {
	source      approvalSource
	scheduled   bool
	pin         string
	mapping     blueprintMapping
	publication workPublication
}

// Always resolve both sides of a read. A clock event may use only the
// exact formula explicitly reviewed by the member at activation. Interactive
// requests still require a visible publication in the member's current teams.
func (s *graphjinService) standingInput(ctx context.Context, w standingWorkflow, m standingMonitor, scheduled bool) (standingInput, error) {
	return s.resolveStandingInput(ctx, w, m, scheduled, w.ReportTask)
}

// An existing assignment may replay its historical pin. Skill authoring
// passes an empty replayTask so only today's exact revision can qualify.
func (s *graphjinService) resolveStandingInput(ctx context.Context, w standingWorkflow, m standingMonitor, scheduled bool, replayTask string) (standingInput, error) {
	pin, err := s.standingPin(ctx, w, m.Mapping)
	if err != nil || w.ReportTask == "" {
		return standingInput{pin: pin}, err
	}
	a, err := s.reportAssignment(ctx, w.ReportTask)
	if err != nil {
		return standingInput{}, err
	}
	b, digest, _, ok := s.blueprintRelease(ctx, "", a.Mapping.Name, a.Mapping.Release)
	if !ok || digest != a.Mapping.Release {
		return standingInput{}, errBlueprintStale
	}
	var grant *workMetric
	if scheduled {
		if m.Report == nil || m.Report.ID != w.ReportTask {
			return standingInput{}, errBlueprintStale
		}
		grant = m.Report
	}
	binding, pub, err := s.resolveBlueprintMetric(ctx, "", a.Mapping, b, grant, replayTask, a.Origin)
	if err != nil || binding != a || !core.SourceAccessStillCurrent(ctx) {
		return standingInput{}, errBlueprintStale
	}
	// Built-ins have no installed release ID. Use the same definition
	// digest that pins the assignment, never the current catalog at read time.
	source := approvalSource{bot: participantBotID(ctx, a.Mapping.Profile), blueprint: a.Mapping.Name, revision: digest}
	if a.Origin.ID != "" {
		source.blueprint, source.revision = a.Origin.ID, a.Origin.Digest
	} else if digest == "" {
		source.revision = b.digest()
	}
	return standingInput{scheduled: scheduled, pin: documentHash(pin, w.ReportTask, binding), mapping: a.Mapping, publication: pub, source: source}, nil
}

func (s *graphjinService) readStanding(ctx context.Context, w standingWorkflow, m standingMonitor, in standingInput, now time.Time) (standingReading, error) {
	if w.ReportTask == "" {
		return w.measure(s, ctx, m, now)
	}
	value, description, err := s.readBlueprintCount(ctx, "", in.publication, in.mapping)
	if err != nil {
		return standingReading{}, err
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return standingReading{}, errBlueprintStale
	}
	loc, err := time.LoadLocation(m.Mapping.Zone)
	if err != nil {
		return standingReading{}, errBlueprintStale
	}
	rule := m.Mapping.Count
	r := standingReading{Day: now.In(loc).Format(time.DateOnly), Count: value, Calculation: in.publication.Rule.Name + " · " + description}
	r.Breach, r.MeetsRecovery = rule.evaluate(n)
	r.Evidence = documentHash(in.pin, r.Day, value)
	return r, nil
}

func (rule standingCountRule) evaluate(n int64) (bool, bool) {
	if rule.Direction == "above" {
		return n > int64(rule.Threshold), n <= int64(rule.Recovery)
	}
	return n < int64(rule.Threshold), n >= int64(rule.Recovery)
}

func reportMonitorOwner(ctx context.Context) string {
	owner, _ := artifactUserID(ctx)
	return documentHash(reportMonitorRelease, workAccountID(ctx), owner)
}

// Use the installation store's existing owner lookup and keyset paging.
// The watch worker and Running enumerate assignments. Pulse reads one
// bounded page and reports incomplete coverage if more may be present.
// The worker reloads each record under its own revision before observing it.
func (s *graphjinService) activeReportMonitors(ctx context.Context) ([]standingMonitor, error) {
	out, _, err := s.reportMonitors(ctx, false)
	return out, err
}

func (s *graphjinService) reportMonitors(ctx context.Context, firstPage bool) ([]standingMonitor, bool, error) {
	st := s.blueprintStore()
	if st == nil || !s.canScheduleBlueprintReport(ctx) {
		return nil, false, nil
	}
	var out []standingMonitor
	after := ""
	for {
		rows, err := st.statement(blueprintRowsAfter).Query(ctx, st.configConnection(ctx), reportMonitorKind, reportMonitorOwner(ctx), after)
		if err != nil {
			return nil, false, err
		}
		n := 0
		for rows.Next() {
			row, err := st.scanRow(rows)
			var m standingMonitor
			if err != nil || row == nil || json.Unmarshal(row.data, &m) != nil || m.Report == nil ||
				row.id != standingMonitorKey(ctx, reportMonitor(m.Report.ID)) {
				rows.Close()
				return nil, false, errBlueprintStale
			}
			if m.Active {
				out = append(out, m)
			}
			after = row.id
			n++
		}
		if err := rows.Close(); err != nil {
			return nil, false, err
		}
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		if n < 51 || firstPage {
			return out, n == 51, nil
		}
	}
}
