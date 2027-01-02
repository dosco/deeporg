package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const revenueKind = "blueprint_revenue_v1"

// One private portfolio per membership in the default namespace. Keep
// amounts, evidence and proposals out of the watch, its event and the bot's
// history. A saved observation is never sufficient to authorize delivery.
type standingOutcome struct {
	// Retain a private link to this exact case after closeCase clears Case.
	// Older closures with no link must never be matched by date or position.
	CaseKey  string     `json:"case_key,omitempty"`
	Number   int        `json:"number"`
	Opened   time.Time  `json:"opened"`
	Closed   *time.Time `json:"closed,omitempty"`
	Payments int        `json:"payments"`
	Requests int        `json:"requests"`
	// This release uses no inference for its checks or templates.
	ModelCalls int `json:"model_calls"`
	ModelCost  int `json:"model_cost_usd"`
}

var errReportAudience = errors.New("Each participant needs the bot and the same published count. Review the conversation and try again.")

type standingMonitor struct {
	Destinations               []reportDestination `json:",omitempty"`
	PolicyAction               bool                `json:",omitempty"`
	CountApproval              string              `json:",omitempty"`
	CountBreach                bool                `json:",omitempty"`
	LastCount                  string              `json:",omitempty"`
	Report                     *workMetric         `json:",omitempty"`
	RecoveryChecks             int                 `json:",omitempty"`
	Outcomes                   []standingOutcome
	Blueprint                  *standingBlueprintBinding `json:",omitempty"`
	Unknown                    bool
	Blocked                    int
	Checks                     int
	BlockReason                string
	Mapping                    standingMapping
	Pin                        string
	Active                     bool
	Started, Checked           time.Time
	LastEvent                  time.Time
	Case                       string
	Debts                      map[string]standingObligation
	Requests                   map[string]standingRequest
	Cases, Recovered, Verified int
	BudgetDay                  string
	Used                       int
}

type standingRequest struct {
	ID, Evidence string
}

type standingView struct {
	Policy         *policyUsage                    `json:"policy,omitempty"`
	ActionStatus   string                          `json:"action_status,omitempty"`
	RecoveryChecks int                             `json:"recovery_checks,omitempty"`
	Requirements   []standingPermissionRequirement `json:"requirements,omitempty"`
	Clock          string                          `json:"clock,omitempty"`
	Outcomes       []standingOutcome               `json:"outcomes,omitempty"`
	Release        string                          `json:"release"`
	Blueprint      *standingBlueprintBinding       `json:"blueprint,omitempty"`
	NextCheck      string                          `json:"next_check,omitempty"`
	Blocked        int                             `json:"blocked,omitempty"`
	Checks         int                             `json:"checks"`
	BlockReason    string                          `json:"block_reason,omitempty"`
	Mapping        *standingMapping                `json:"mapping,omitempty"`
	Active         bool                            `json:"active"`
	State          string                          `json:"state"`
	Revision       string                          `json:"revision"`
	Review         string                          `json:"review,omitempty"`
	Case           string                          `json:"incident,omitempty"`
	Checked        time.Time                       `json:"checked"`
	Cases          int                             `json:"cases"`
	Recovered      int                             `json:"recovered"`
	Verified       int                             `json:"verified"`
	Pending        int                             `json:"unpaid"`
	Used           int                             `json:"used"`
	Reading        *standingReading                `json:"reading,omitempty"`
}

func standingMonitorKey(ctx context.Context, w standingWorkflow) string {
	owner, _ := artifactUserID(ctx)
	if w.ReportTask != "" {
		return documentHash(w.Release, workAccountID(ctx), owner, w.ReportTask)
	}
	return documentHash(w.Release, workAccountID(ctx), owner)
}

func (s *graphjinService) standingAllowed(ctx context.Context) bool {
	return s.protocolsAllowed(ctx) && s.metricsEnabled(ctx) && s.canUseStandingClock(ctx)
}

func (s *graphjinService) canUseStandingClock(ctx context.Context) bool {
	return s.blueprintStore() != nil && s.watchesEnabled() && !s.conf().Agent.ReadOnly &&
		s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionUpdate)
}

func (s *graphjinService) revenueOptions(ctx context.Context) (map[string]any, error) {
	w, _ := standingWorkflowFor(revenueRelease)
	return s.standingOptions(ctx, w)
}

func (s *graphjinService) standingOptions(ctx context.Context, workflow standingWorkflow) (map[string]any, error) {
	owner, _ := artifactUserID(ctx)
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("watches", watchStoreFields).Where(workOwnerScope(ctx, owner), gql.Eq("lifecycle", "ephemeral")))
	if err != nil {
		return nil, errRevenue
	}
	var clocks []blueprintChoice
	for _, w := range rows {
		if permissionClock(w) && matchesThreadOwner(w, owner, workAccountID(ctx)) {
			cron, zone, until := stringMapValue(w, "schedule_cron"), stringMapValue(w, "schedule_tz"), stringMapValue(w, "lease_expires_at")
			choice := blueprintChoice{ID: stringMapValue(w, "id"), Name: stringMapValue(w, "name")}
			if workflow.ReportTask != "" {
				choice.Cron, choice.Zone, choice.ExpiresAt = cron, zone, until
			} else {
				choice.Name += " · " + cron + " " + zone + " · until " + until
			}
			clocks = append(clocks, choice)
		}
	}
	connectors := s.standingConnectors(ctx, workflow)
	mon, rev, err := s.loadStanding(ctx, workflow)
	if err != nil {
		return nil, err
	}
	view := mon.view(rev, nil)
	view.Release = workflow.Release
	var actions []countActionOption
	if workflow.ReportTask != "" && !mon.Active {
		assignment, err := s.reportAssignment(ctx, workflow.ReportTask)
		if err != nil {
			return nil, err
		}
		actions, err = s.countActionOptions(ctx)
		if err != nil {
			return nil, err
		}
		if len(actions) != 0 && !s.countActionSource(ctx, assignment.Mapping.Publication) {
			actions = nil
		}
	}
	var rooms []reportRoom
	var shareable *standingBlueprint
	if mon.Active {
		if input, e := s.standingInput(ctx, workflow, mon, false); e != nil || input.pin != mon.Pin {
			view.State = "paused"
			view.BlockReason = "binding_changed"
			view.Mapping = nil
		} else {
			view.NextCheck = s.standingNextCheck(ctx, mon)
			if workflow.ReportTask != "" && input.mapping.Before == "" {
				rooms = s.reportRooms(ctx, mon, input.mapping.Profile)
			}
			// Only return the last measured count after revalidating the
			// owner's current publication, role, assignment and schedule.
			if workflow.ReportTask != "" && !mon.Unknown && mon.LastCount != "" {
				view.Reading = &standingReading{Count: mon.LastCount, Calculation: input.publication.Rule.Name, Breach: mon.CountBreach}
			}
			s.describeCountAction(ctx, mon, &view)
			if workflow.ReportTask == "" {
				definition := workflow.define(mon.Mapping)
				shareable = &definition
			}
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errRevenue
	}
	view.Requirements = workflow.permissionRequirements(view, mon.Mapping)
	return map[string]any{
		"watches": clocks, "connectors": connectors, "can_create": s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert),
		"rooms": rooms, "monitor": view, "shareable": shareable, "roles": workflow.Roles, "inputs": workflow.Inputs, "actions": actions,
	}, nil
}

func (s *graphjinService) standingConnectors(ctx context.Context, workflow standingWorkflow) []blueprintChoice {
	if workflow.Tool == "" || !s.connectorWritesEnabled(ctx) {
		return nil
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return nil
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return nil
	}
	var connectors []blueprintChoice
	for _, v := range defs {
		if v.Kind != "mcp" || v.Scope == "personal" || v.WriteMode != "approval" || v.Inactive != "" || !v.allows(workspaceScope(ctx).label) || v.Target == "default" {
			continue
		}
		g, e := st.grant(ctx, &v)
		if _, ok := standingTool(workflow, v, g); e == nil && ok {
			connectors = append(connectors, blueprintChoice{ID: v.ID, Name: v.Name + " · " + v.URL})
		}
	}
	return connectors
}

func (s *graphjinService) standingNextCheck(ctx context.Context, m standingMonitor) string {
	owner, _ := artifactUserID(ctx)
	w, err := s.internalWatchStoreRow(ctx, m.Mapping.Watch)
	if err != nil || !matchesThreadOwner(w, owner, workAccountID(ctx)) || !permissionClock(w) {
		return ""
	}
	return stringMapValue(w, "next_fire_at")
}

func (s *graphjinService) revenuePin(ctx context.Context, m standingMapping) (string, error) {
	w, _ := standingWorkflowFor(revenueRelease)
	return s.standingPin(ctx, w, m)
}

func (s *graphjinService) standingPin(ctx context.Context, workflow standingWorkflow, m standingMapping) (string, error) {
	if !workflow.allowed(s, ctx) || m.Watch == "" || s.reviewNamespace(ctx) != "" {
		return "", errRevenue
	}
	if workflow.ReportTask != "" {
		if !m.Count.valid() || !validZone(m.Zone) || m != (standingMapping{Mode: "draft", Watch: m.Watch, Zone: m.Zone, Count: m.Count}) {
			return "", errBlueprintStale
		}
	} else if m.Count != (standingCountRule{}) {
		return "", errBlueprintStale
	}
	owner, _ := artifactUserID(ctx)
	w, e := s.internalWatchStoreRow(ctx, m.Watch)
	if e != nil || !matchesThreadOwner(w, owner, workAccountID(ctx)) || !permissionClock(w) {
		return "", errRevenue
	}
	pins := []string{watchReviewPin(w, ""), workflow.Release, s.gj().RequestRole(ctx)}
	for _, a := range workflow.actors(m) {
		p := s.protocolAuthority(ctx, "", a)
		if p == "" {
			return "", errRevenue
		}
		pins = append(pins, p)
	}
	switch m.Mode {
	case "draft":
		if m.Limit != 0 || m.Connector != "" {
			return "", errRevenue
		}
	case "approval":
		if m.Limit < 1 || m.Limit > 50 || m.Connector == "" {
			return "", errRevenue
		}
		intent, err := s.standingConnector(ctx, workflow, m)
		if err != nil {
			return "", errRevenue
		}
		pins = append(pins, documentHash(intent))
	default:
		return "", errRevenue
	}
	return documentHash(pins, m), nil
}

func (s *graphjinService) loadRevenue(ctx context.Context) (standingMonitor, int64, error) {
	w, _ := standingWorkflowFor(revenueRelease)
	return s.loadStanding(ctx, w)
}

func (s *graphjinService) loadStanding(ctx context.Context, w standingWorkflow) (standingMonitor, int64, error) {
	var m standingMonitor
	st := s.blueprintStore()
	if st == nil {
		return m, -1, errRevenue
	}
	row, err := st.scanRow(st.statement(authGet).Row(ctx, st.configConnection(ctx), w.Kind, standingMonitorKey(ctx, w)))
	if err != nil {
		return m, -1, err
	}
	if row == nil {
		return m, -1, nil
	}
	if json.Unmarshal(row.data, &m) != nil {
		return m, -1, errRevenue
	}
	return m, row.version, nil
}

func (s *graphjinService) saveRevenue(ctx context.Context, m standingMonitor, rev int64) error {
	w, _ := standingWorkflowFor(revenueRelease)
	return saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev)
}

func saveStandingMonitor(ctx context.Context, st *sqlAuthStore, w standingWorkflow, m standingMonitor, rev int64) error {
	key := standingMonitorKey(ctx, w)
	if st == nil || !core.SourceAccessStillCurrent(ctx) {
		return errRevenue
	}
	var ok bool
	var err error
	if rev < 0 && w.ReportTask != "" {
		result, err := st.insertAuthRow(ctx, authInsertIfAbsent, w.Kind, key, reportMonitorOwner(ctx), m, time.Time{})
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			return errRevenueChanged
		}
		return nil
	} else if rev < 0 {
		ok, err = st.insertIfAbsent(ctx, w.Kind, key, m, time.Time{})
	} else {
		ok, err = st.updateIfVersion(ctx, w.Kind, key, m, rev, time.Time{})
	}
	if err != nil || !ok {
		return errRevenueChanged
	}
	return nil
}

func (m standingMonitor) view(rev int64, r *standingReading) standingView {
	v := standingView{Outcomes: slices.Clone(m.Outcomes), Release: revenueRelease, Blueprint: m.Blueprint, Active: m.Active, Checked: m.Checked,
		Revision: documentHash(rev, m.Pin), Reading: r, Case: m.Case, Cases: m.Cases, Recovered: m.Recovered, Verified: m.Verified,
		Used: m.Used, Pending: len(m.Debts), Blocked: m.Blocked, Checks: m.Checks, BlockReason: m.BlockReason, State: "monitoring"}
	for i := range v.Outcomes {
		v.Outcomes[i].CaseKey = ""
	}
	if m.Report != nil {
		v.Release = reportMonitorRelease
		v.RecoveryChecks = m.RecoveryChecks
	}
	if m.Blueprint != nil {
		v.Release = m.Blueprint.Definition.Workflow
	}
	if m.Case != "" && len(m.Outcomes) > 0 {
		v.Pending -= m.Outcomes[len(m.Outcomes)-1].Payments
	}
	if m.Pin != "" {
		v.Mapping = &m.Mapping
	}
	switch {
	case !m.Active:
		v.State = "stopped"
	case m.Unknown || r != nil && !r.known():
		v.State = "unknown"
	case m.Case != "":
		v.State = "investigating"
	}
	return v
}

// Reconcile the whole authorized population on every wakeup. A missing
// invoice, a changed customer, a write-off or a successful reminder does
// not count as a settled balance.
func (m *standingMonitor) observe(r standingReading, now time.Time) error {
	if now.Before(m.Checked) || r.Day < m.BudgetDay {
		return errRevenueChanged
	}
	if r.Day > m.BudgetDay {
		m.BudgetDay = r.Day
		m.Used = 0
	}
	m.Checked = now
	m.Checks++
	m.Unknown = !r.known()
	m.Blocked, m.BlockReason = r.Blocked, ""
	if m.Unknown {
		m.BlockReason = "no_balance"
	}
	if r.Breach && m.Case == "" {
		m.Case = taskRandomHex()
		m.Cases++
		m.Outcomes = append(m.Outcomes, standingOutcome{Number: m.Cases, Opened: now})
		if len(m.Outcomes) > 20 {
			m.Outcomes = m.Outcomes[1:]
		}
		m.Debts = map[string]standingObligation{}
		m.Requests = map[string]standingRequest{}
	}
	if m.Case == "" {
		return nil
	}
	if len(m.Outcomes) == 0 {
		return errRevenue
	}
	outcome := &m.Outcomes[len(m.Outcomes)-1]
	if m.Report != nil {
		// A manual refresh cannot manufacture a series of scheduled samples.
		if r.Count == "" || !r.MeetsRecovery {
			m.RecoveryChecks = 0
		} else if r.scheduled || m.Mapping.Count.Checks == 1 {
			m.RecoveryChecks++
		}
		if m.RecoveryChecks >= m.Mapping.Count.Checks {
			m.Verified++
			m.RecoveryChecks = 0
			m.closeCase(outcome, now)
		}
		return nil
	}
	// Keep the original obligations through recovery. A settlement can be
	// reversed while other invoices are outstanding. Reconcile the open
	// case from this check instead of accumulating historical credit.
	m.Verified -= outcome.Payments
	outcome.Payments = 0
	for id, debt := range m.Debts {
		if current, ok := r.unresolved[id]; ok && current.matches(debt) {
			debt.EvidenceAt = now.UTC().Truncate(time.Second)
			m.Debts[id] = debt
		}
		if proof, ok := r.paid[id]; ok && proof.proves(debt) {
			m.Verified++
			outcome.Payments++
		}
	}
	if r.Breach {
		for id, debt := range r.pastDue {
			prior, ok := m.Debts[id]
			if ok && !prior.matches(debt) {
				return errRevenue
			}
			if !ok || prior.Cents < debt.Cents {
				if r.unresolved[id].Opened != "" {
					debt.EvidenceAt = now.UTC().Truncate(time.Second)
				}
				m.Debts[id] = debt
			}
		}
		if len(m.Debts) > standingRowLimit {
			return errRevenue
		}
	} else if r.known() && len(m.Debts) == outcome.Payments {
		m.closeCase(outcome, now)
	}
	return nil
}

func (m *standingMonitor) closeCase(outcome *standingOutcome, now time.Time) {
	outcome.CaseKey = reviewKey(m.Case)
	m.Debts = nil
	m.Recovered++
	outcome.Closed = &now
	m.Case = ""
	if !m.PolicyAction {
		m.Requests = nil
	}
}

func (s *graphjinService) standingNotice(ctx context.Context, w standingWorkflow, key, body string) {
	owner, _ := artifactUserID(ctx)
	s.notify(ctx, notification{Kind: "permission_check", Link: "/user/blueprints?view=running", Severity: notificationSeverityWarning, OwnerID: owner, AccountID: workAccountID(ctx), Title: w.Title, Body: body, DedupeKey: "revenue:" + standingMonitorKey(ctx, w) + ":" + key})
}

func (s *graphjinService) revenueCommand(ctx context.Context, cmd blueprintCommand, now time.Time, event time.Time) (standingView, error) {
	w, _ := standingWorkflowFor(revenueRelease)
	cmd.Monitor = cmd.Revenue
	return s.standingCommand(ctx, w, cmd, now, event)
}

func standingSetupClockName(ctx context.Context, w standingWorkflow, cron, zone, review string) string {
	return w.Title + " · Setup " + documentHash(workAccountID(ctx), w.ReportTask, cron, zone, review)[:24]
}

func (s *graphjinService) standingCommand(ctx context.Context, w standingWorkflow, cmd blueprintCommand, now time.Time, event time.Time) (standingView, error) {
	var empty standingView
	if !w.allowed(s, ctx) {
		return empty, errRevenue
	}
	m, rev, err := s.loadStanding(ctx, w)
	if err != nil {
		return empty, err
	}
	if w.ReportTask != "" {
		if cmd.TeamShare != nil || cmd.Action == "request" {
			return empty, errBlueprintStale
		}
		if cmd.Action == "clock" {
			if _, err := s.reportAssignment(ctx, w.ReportTask); err != nil {
				return empty, err
			}
		}
	}
	before := m.view(rev, nil)
	before.Release = w.Release
	setup := cmd.Action == "preview" || cmd.Action == "activate"
	switch cmd.Action {
	case "clock":
		if m.Active || !s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert) || !validZone(cmd.Name) {
			return empty, errRevenue
		}
		cron := w.Cron
		if cmd.Cron != "" {
			schedule, err := parseWatchSchedule(cmd.Cron, cmd.Name)
			if err != nil {
				return empty, errRevenue
			}
			cron = schedule.Cron
		}
		name := w.Title + " · " + now.UTC().Format("2006-01-02 15:04:05")
		if w.ReportTask != "" && cmd.Review != "" {
			if len(cmd.Review) > 128 {
				return empty, errRevenue
			}
			// A chat draft can be reopened after losing a response. Bind
			// retries to the same owner, task and exact clock settings.
			name = standingSetupClockName(ctx, w, cron, cmd.Name, cmd.Review)
			ctx = context.WithValue(ctx, standingSetupClockKey{}, true)
		}
		w, e := newWatchControlPlane(s).mutateRow(ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
			"name": name, "schedule": map[string]any{"cron": cron, "timezone": cmd.Name},
			"enabled": true, "lifecycle": "ephemeral", "lease_expires_at": now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)}})
		if e != nil {
			return empty, errRevenue
		}
		before.Clock = stringMapValue(w, "id")
		return before, nil
	case "link", "unlink":
		return s.changeReportRoom(ctx, w, cmd, m, rev)
	case "stop":
		if cmd.Expected != before.Revision || !m.Active {
			return empty, errRevenueChanged
		}
		m.Active = false
		m.Destinations = nil
		if err := saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev); err != nil {
			return empty, err
		}
		return m.view(rev+1, nil), nil
	case "preview", "activate":
		if m.Active || cmd.Monitor == nil {
			return empty, errRevenueChanged
		}
		// A new review may replace a schedule, bot or delivery policy.
		// Keep the same portfolio and obligation until it recovers.
		config := *cmd.Monitor
		if m.Case != "" {
			old := m.Mapping
			old.Count.Grant = config.Count.Grant
			old.Watch = config.Watch
			old.Billing, old.Accounts, old.Collections, old.Support = config.Billing, config.Accounts, config.Collections, config.Support
			old.Mode, old.Connector, old.Limit = config.Mode, config.Connector, config.Limit
			if old != config {
				return empty, errRevenueChanged
			}
		}
		if w.ReportTask == "" {
			binding, err := s.standingBlueprintBinding(ctx, w, cmd)
			if err != nil {
				return empty, err
			}
			m.Blueprint = binding
		} else {
			m.RecoveryChecks = 0
			m.CountApproval = ""
			m.PolicyAction = false
			if config.Count.Grant != m.Mapping.Count.Grant {
				m.Requests = nil
			}
		}
		m.Mapping = config
		m.Started = now
		m.Active = true
	case "check", "request":
		if !m.Active || cmd.Expected != before.Revision {
			return empty, errRevenueChanged
		}
	case "event":
		if !m.Active || event.IsZero() || !event.After(m.Started) || !event.After(m.LastEvent) || m.Mapping.Watch != cmd.Task {
			return empty, nil
		}
		m.LastEvent = event
	default:
		return empty, errRevenue
	}
	scheduled := cmd.Action == "event"
	input, err := s.standingInput(ctx, w, m, scheduled)
	pin := input.pin
	if err != nil || !setup && pin != m.Pin {
		if !setup && m.Report != nil && !now.Before(m.Checked) {
			m.Checked = now
			m.RecoveryChecks, m.Unknown, m.BlockReason = 0, true, "binding_changed"
			if e := saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev); e != nil {
				return empty, e
			}
		}
		return empty, errRevenue
	}
	if setup && w.ReportTask != "" {
		p := input.publication
		if key := m.Mapping.Count.Grant; key.ID != "" {
			grant, err := s.readyCountGrant(ctx, key, input, false)
			if err != nil {
				return empty, err
			}
			m.PolicyAction = grant.Kind == recordPolicyGrant
			if m.PolicyAction {
				if _, err := s.policyRecords(ctx, grant); err != nil {
					return empty, err
				}
			}
		}
		m.Report = &workMetric{ID: w.ReportTask, Team: p.team, Name: p.Rule.Name, Revision: p.ID, Formula: workFormula(p.Rule)}
	}
	m.Pin = pin
	countCtx, audit := s.countAudit(ctx, m)
	r, err := s.readStanding(countCtx, w, m, input, now)
	r.scheduled = scheduled
	if err == nil {
		if current, e := s.standingInput(ctx, w, m, scheduled); e != nil || current.pin != pin {
			if w.ReportTask == "" {
				return empty, errRevenueChanged
			}
			err = errBlueprintStale
		}
	}
	if err != nil {
		// Incomplete evidence must not leave a previous healthy reading
		// on display or alter the open case and payment obligations.
		if !setup && !now.Before(m.Checked) {
			m.Unknown = true
			m.LastCount = ""
			m.RecoveryChecks = 0
			m.Blocked = 0
			m.BlockReason = "evidence_unavailable"
			m.Checked = now
			if e := saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev); e != nil {
				return empty, e
			}
		}
		return empty, errRevenue
	}

	review := s.blueprintProof(ctx, "", "revenue", pin, rev, r.Evidence)
	if setup {
		review = s.blueprintProof(ctx, "", "revenue-setup", pin, rev, r.Evidence, m.Blueprint)
	}
	if cmd.Action == "preview" {
		v := before
		v.Reading = &r
		v.Review = review
		v.State = "preview"
		if m.PolicyAction {
			s.describeCountAction(ctx, m, &v)
		}
		v.Blueprint = m.Blueprint
		v.Requirements = w.permissionRequirements(v, m.Mapping)
		return v, nil
	}
	if (cmd.Action == "activate" || cmd.Action == "request") && cmd.Review != review {
		return empty, errRevenueChanged
	}
	if err := m.observe(r, now); err != nil {
		return empty, err
	}
	m.LastCount = r.Count
	m.CountBreach = m.Report != nil && r.Breach
	if cmd.Action == "request" {
		if m.Mapping.Mode != "approval" || !r.Breach || !protocolNumber(cmd.Name) {
			return empty, errRevenue
		}
		return s.requestStandingApproval(ctx, w, m, rev, r, cmd.Name)
	}
	if setup && cmd.TeamShare != nil {
		err = s.activateSharedStanding(ctx, w, cmd, m, rev)
	} else if audit != nil {
		err = s.saveCountAndPosts(ctx, w, m, rev, input, audit)
	} else {
		err = saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev)
	}
	if err != nil {
		return empty, err
	}
	if before.Case != "" || m.Case != "" {
		owner, _ := artifactUserID(ctx)
		s.consoleChanged(ctx, "watches", workAccountID(ctx), owner)
	}
	if m.Report != nil && m.Recovered > before.Recovered {
		s.standingNotice(ctx, w, "recovered-"+before.Case, "A count returned to its recovery target. Review the outcome in Blueprints → Running.")
	}
	if m.Case != "" {
		s.standingNotice(ctx, w, m.Case, "Review an open case in Blueprints → Running.")
	}
	checkSkill := m.CountBreach && m.Report != nil
	if checkSkill && m.Mapping.Count.Grant.ID != "" && m.CountApproval == "" {
		if err := s.requestCountAction(ctx, w, m, input); err != nil {
			// A single-record check needs its own committed reservation.
			// Leave the check available if the next tick can retry the request.
			checkSkill = m.PolicyAction
			message := "The count crossed its threshold but the change could not be requested. Check the delegated permission in My access."
			if errors.Is(err, errBlueprintRoute) {
				message = "Some matching records have no permitted plan in the selected order. Check the policy and the registered actions in Goal planning."
			}
			s.standingNotice(ctx, w, "action-"+m.Case, message)
		}
	}
	if !r.known() || r.Blocked > 0 {
		s.standingNotice(ctx, w, "evidence-"+m.Case+r.Day, "Some evidence needs a private review. Check your inputs in Blueprints → Running.")
	}
	if cmd.Action == "event" {
		// The reading, case and any posts have committed. Model work
		// belongs to the review queue, never to the delivery transaction.
		if checkSkill {
			s.queueBlueprintSkillCheck(ctx, w, m)
		}
		return empty, nil
	}
	saved, v, err := s.loadStanding(ctx, w)
	if err != nil || saved.Pin != pin || !saved.Checked.Equal(now) || !saved.Active {
		return empty, errRevenueChanged
	}
	out := saved.view(v, &r)
	s.describeCountAction(ctx, saved, &out)
	out.Requirements = w.permissionRequirements(out, saved.Mapping)
	out.NextCheck = s.standingNextCheck(ctx, saved)
	out.Review = s.blueprintProof(ctx, "", "revenue", pin, v, r.Evidence)
	if saved.Report == nil {
		s.standingApprovalStatuses(ctx, saved, &r)
	}
	return out, nil
}

func (s *graphjinService) runStandingWatches(ctx context.Context, row map[string]any, event watchDeliveryEvent) error {
	if s.blueprintStore() == nil || !permissionClock(row) || !watchEventLeaseMatches(row, event.EvidenceJSON) || event.WatchID != stringMapValue(row, "id") || !matchesThreadOwner(row, event.OwnerID, event.AccountID) {
		return nil
	}
	created, ok := parseWatchTime(event.CreatedAt)
	if !ok || event.ID == "" {
		return nil
	}
	owner := s.ownerContext(ctx, event.OwnerID, stringMapValue(row, "owner_role"), event.AccountID)
	if owner.Err() != nil {
		return nil
	}
	var errs []error
	reports, err := s.activeReportMonitors(owner)
	if err != nil {
		errs = append(errs, err)
	}
	workflows := make([]standingWorkflow, len(standingWorkflows), len(standingWorkflows)+len(reports))
	copy(workflows, standingWorkflows)
	reportOwner := owner
	for _, report := range reports {
		if report.Mapping.Watch != event.WatchID {
			continue
		}
		if len(workflows) == len(standingWorkflows) {
			// A local task key includes the current login instance. Look
			// it up once per watch, without inheriting any caller claims.
			person, _, e := s.localWorkLogin(owner, event.OwnerID, event.AccountID)
			if e != nil {
				errs = append(errs, e)
				break
			}
			if person != nil {
				reportOwner = context.WithValue(owner, localAccountInstanceKey{}, person.InstanceID)
			}
		}
		workflows = append(workflows, reportMonitor(report.Report.ID))
	}
	for _, w := range workflows {
		runAs := owner
		if w.ReportTask != "" {
			runAs = reportOwner
		}
		mon, _, err := s.loadStanding(runAs, w)
		if err == nil && mon.Active && mon.Mapping.Watch == event.WatchID {
			_, err = s.standingCommand(runAs, w, blueprintCommand{Action: "event", Task: event.WatchID}, time.Now().UTC(), created)
			if err != nil && !errors.Is(err, errRevenueChanged) {
				s.standingNotice(owner, w, "paused-"+mon.Pin, "An automatic check could not verify its inputs. Review your monitor in Blueprints → Running.")
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
