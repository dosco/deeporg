package serv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

type permissionActor struct {
	workspaceAdministration
	manage bool
}

// Only the installation administrator can define a temporary report. The
// recipient may invoke that sealed projection, never choose a role or document.
type recordScope struct {
	Source string   `json:"source"`
	Table  string   `json:"table"`
	Record string   `json:"record"`
	Fields []string `json:"fields"`
	From   string   `json:"from,omitempty"`
	To     string   `json:"to,omitempty"`
}

type permission struct {
	// Older grants treated removal of a workflow setting as a withdrawal.
	// Preserve that history even after the installation defaults change.
	WorkflowsDefaultOn bool `json:"workflows_default_on,omitempty"`

	ActionPolicy *recordActionPolicy      `json:"action_policy,omitempty"`
	DayUsed      int                      `json:"day_used,omitempty"`
	Claims       map[string]string        `json:"claims,omitempty"`
	Section      *sectionPermissionTarget `json:"section,omitempty"`
	BotCheck     *botPermissionTarget     `json:"bot_check,omitempty"`
	Parent       string                   `json:"parent_grant,omitempty"`
	Pin          string                   `json:"operation_pin,omitempty"`
	Team         string                   `json:"team_id,omitempty"`
	Batch        string                   `json:"batch_id,omitempty"`
	Trigger      string                   `json:"trigger,omitempty"`
	TriggerPin   string                   `json:"trigger_pin,omitempty"`
	Reading      string                   `json:"reading,omitempty"`

	ID            string              `json:"id"`
	Kind          string              `json:"kind"`
	Name          string              `json:"name"`
	Purpose       string              `json:"purpose,omitempty"`
	Revision      int64               `json:"revision"`
	Authority     int64               `json:"authority"`
	Issuer        int64               `json:"issuer_id,string"`
	Recipient     int64               `json:"recipient_id,string"`
	Scope         recordScope         `json:"scope"`
	Role          string              `json:"role,omitempty"`
	Report        string              `json:"report_id,omitempty"`
	MaxHours      int                 `json:"max_hours,omitempty"`
	Policy        string              `json:"policy,omitempty"`
	Config        string              `json:"config,omitempty"`
	Starts        int64               `json:"starts_at"`
	Expires       int64               `json:"expires_at,omitempty"`
	Limit         int                 `json:"limit,omitempty"`
	Used          int                 `json:"used"`
	LastUsed      int64               `json:"last_used,omitempty"`
	Invalidated   bool                `json:"invalidated,omitempty"`
	IdentityRole  string              `json:"identity_role,omitempty"`
	RecipientRole string              `json:"recipient_role,omitempty"`
	Revoked       bool                `json:"revoked,omitempty"`
	Proposal      string              `json:"proposal,omitempty"`
	Decision      *permissionDecision `json:"decision,omitempty"`
}

type permissionDecision struct {
	Choice string `json:"choice"`
	Reason string `json:"reason"`
	Until  int64  `json:"until,omitempty"`
	By     int64  `json:"by,string,omitempty"`
}

type permissionCommand struct {
	ActionPolicy *recordActionPolicy      `json:"action_policy,omitempty"`
	Section      *sectionPermissionTarget `json:"section,omitempty"`
	BotCheck     *botPermissionTarget     `json:"bot_check,omitempty"`
	Parent       string                   `json:"parent_grant,omitempty"`
	Trigger      string                   `json:"trigger,omitempty"`
	Action       string                   `json:"action"`
	Request      string                   `json:"request_id"`
	Review       string                   `json:"review,omitempty"`
	ID           string                   `json:"id,omitempty"`
	Revision     int64                    `json:"revision,omitempty"`
	Name         string                   `json:"name,omitempty"`
	Purpose      string                   `json:"purpose,omitempty"`
	Recipient    string                   `json:"recipient_id,omitempty"`
	Scope        *recordScope             `json:"scope,omitempty"`
	Role         string                   `json:"role,omitempty"`
	MaxHours     int                      `json:"max_hours,omitempty"`
	Report       string                   `json:"report_id,omitempty"`
	Expires      int64                    `json:"expires_at,omitempty"`
	Limit        int                      `json:"limit,omitempty"`
	Decision     *permissionDecision      `json:"decision,omitempty"`
}

type permissionView struct {
	permission
	State       string `json:"state"`
	CanPropose  bool   `json:"can_propose,omitempty"`
	CanUse      bool   `json:"can_use,omitempty"`
	CanEdit     bool   `json:"can_edit,omitempty"`
	Coverage    string `json:"coverage,omitempty"`
	Observation string `json:"observation,omitempty"`
	Window      int    `json:"window_days,omitempty"`
	Requested   bool   `json:"review_requested,omitempty"`
}

type permissionResult struct {
	Grant     permissionView `json:"grant"`
	Review    string         `json:"review,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
	Duplicate bool           `json:"duplicate,omitempty"`
}

func (p permission) reportAccess() bool { return p.Kind == "temporary" || p.Kind == teamReportGrant }

func (p permission) recipient() string { return strconv.FormatInt(p.Recipient, 10) }
func (p permission) issuer() string    { return strconv.FormatInt(p.Issuer, 10) }

func (p *permission) claim(now time.Time) {
	if p.ActionPolicy != nil {
		p.DayUsed = p.dailyUses(now) + 1
	}
	p.Used++
	p.LastUsed = now.Unix()
	p.Revision++
	p.Decision = nil
}

func (p permission) state(now time.Time) string {
	switch {
	case p.Revoked:
		return "revoked"
	case p.Invalidated:
		return "changed"
	case now.Unix() < p.Starts:
		return "scheduled"
	case p.Kind == "report":
		return "active"
	case now.Unix() >= p.Expires:
		return "expired"
	case p.Used >= p.Limit:
		return "exhausted"
	}
	return "active"
}
func (a permissionActor) visible(p permission) bool {
	if a.manage {
		return p.Kind == "report" || p.reportAccess()
	}
	return a.membership > 0 && (p.Issuer == a.membership || p.Recipient == a.membership)
}
func (a permissionActor) editable(p permission) bool {
	if a.manage {
		return p.Kind == "report" && a.installation || p.reportAccess()
	}
	return (p.Kind == "record" || p.Kind == recordPolicyGrant || p.sectionAccess() || p.Kind == botCheckGrant) && p.Issuer == a.membership
}

var errPermissionInput = errors.New("check the operation, recipient, fields, end time and use limit")
var errReportScope = errors.New("choose a delegated data role and an account-scoped table. A report cannot replace a different profile role on that source")
var errPermissionEnded = errors.New("this permission has ended or its authority changed")
var errPermissionSelf = errors.New("another account admin must issue temporary access for you")

func (s *graphjinService) permissionActive(ctx context.Context, db accessQueryer, account int64, p permission, config string, now time.Time) string {
	state := p.state(now)
	if state == "revoked" || state == "expired" {
		return state
	}
	if p.Invalidated || !s.conf().PermissionWorkflows.allows(p) || !s.permissionConfigCurrent(ctx, p, config) {
		return "changed"
	}
	if p.Team != "" && !s.workspaceDirectory.permissionTeamCurrent(ctx, db, account, p) {
		return "withdrawn"
	}
	if p.sectionAccess() && !s.sectionParentCurrent(ctx, db, account, p, config, now) {
		return "withdrawn"
	}
	if p.reportAccess() {
		parent, err := s.workspaceDirectory.permission(ctx, db, account, p.Report)
		if err != nil || parent.Kind != "report" || parent.Revoked || parent.Invalidated || !s.permissionConfigCurrent(ctx, parent, config) {
			return "withdrawn"
		}
		var active int
		if s.workspaceDirectory.statement(wsActiveAdmin).Row(ctx, db, p.Issuer, account).Scan(&active) != nil {
			return "changed"
		}
	}
	return state
}

func (s *graphjinService) viewPermission(ctx context.Context, a permissionActor, p permission, config string, now time.Time) permissionView {
	state := s.permissionActive(ctx, s.workspaceDirectory.db, a.account, p, config, now)
	v := permissionView{permission: p, State: state, CanUse: !a.manage && p.Recipient == a.membership && state == "active", CanEdit: a.editable(p)}
	v.Claims = nil
	v.WorkflowsDefaultOn = false
	if p.Kind == recordPolicyGrant {
		v.CanUse = false
		v.DayUsed = p.dailyUses(now)
	}
	if p.Trigger != "" {
		v.CanUse = false
		if state == "active" || state == "exhausted" {
			if _, err := s.checkPermissionClock(ctx, p); err != nil {
				state = "changed"
				v.State = state
			}
		}
	}
	v.Reading, v.TriggerPin, v.Pin, v.Parent = "", "", "", ""
	if p.sectionAccess() {
		v.Section = nil
	}
	if p.Kind == botCheckGrant && p.Issuer != a.membership {
		v.BotCheck = nil
	}
	v.CanPropose = v.CanUse && p.Kind == "record" && p.Scope.To != "" && p.Proposal == ""
	v.Policy, v.Config, v.IdentityRole, v.RecipientRole = "", "", "", ""
	if p.Kind != "report" {
		v.Window = 90
		if days := s.conf().AccessUsageDays; days > 0 && days < 90 {
			v.Window = days
		}
		v.Coverage, v.Observation = permissionUsage(p, state, now, v.Window)
		v.Requested = p.Recipient == a.membership && p.Decision != nil && p.Decision.Choice == "ask" && state == "active"
	}
	if !a.manage {
		v.Decision = nil
		if p.Issuer != a.membership {
			v.Purpose = ""
		}
		if p.reportAccess() || p.Issuer != a.membership {
			// The person's invitation describes a task, never a row value or
			// the privileged report's schema. Only an authorized open returns data.
			v.Scope = recordScope{}
			v.Role, v.Proposal = "", ""
		}
	}
	return v
}

func (s *graphjinService) permittedReport(ctx context.Context, db accessQueryer, account int64, p permission, recipient int64) error {
	d := s.workspaceDirectory
	if !s.validAccessRole(p.Role) || p.Role == workspaceIdentityRole || p.MaxHours < 1 || p.MaxHours > 24*90 || p.Scope.To != "" || p.Scope.From != "" {
		return errReportScope
	}
	roles, err := accessRows(ctx, db, d.statement(wsAllowedRoles), scanAccessText, account)
	if err != nil {
		return err
	}
	sources, err := accessRows(ctx, db, d.statement(wsAccountSources), scanAccountSource, account)
	if err != nil {
		return err
	}
	if !slices.Contains(roles, p.Role) || sourceLimit(sourceMap(sources), p.Scope.Source) == workspaceSourceExcluded {
		return errReportScope
	}
	if recipient == 0 {
		return nil
	}
	var user int64
	var key, local, role string
	if err := d.statement(wsGrantLogin).Row(ctx, db, recipient, account).Scan(&user, &key, &local, &role); err != nil {
		return errAccessResourceUnavailable
	}
	member := workspaceMembership{ID: account, MembershipID: recipient, Role: role}
	_, label, dataRole, err := d.currentRoleLabel(ctx, db, member)
	if err != nil {
		return err
	}
	// A missing assignment can use the designated report role. Never
	// replace an assigned role, including one selected from verified claims.
	if label != "" && dataRole != p.Role {
		return errReportScope
	}
	return nil
}

func (s *graphjinService) planPermission(ctx context.Context, a permissionActor, c permissionCommand, policy, config string, now time.Time) (permission, error) {
	d := s.workspaceDirectory
	p := permission{ID: a.operation(c.Request), Name: strings.TrimSpace(c.Name), Purpose: strings.TrimSpace(c.Purpose), Revision: 1, Authority: 1,
		Issuer: a.membership, Policy: policy, Config: config, Starts: now.Unix(), Expires: c.Expires, Limit: c.Limit, MaxHours: 24 * 90}
	if c.ActionPolicy != nil {
		return s.planRecordPolicy(ctx, a, c, p, now)
	}
	if c.Action == "issue_section" || c.Action == "issue_bot_check" {
		if a.membership == 0 || workspaceScope(ctx).membership != p.issuer() ||
			c.ID != "" || c.Revision != 0 || c.Decision != nil || c.Trigger != "" || p.Purpose == "" {
			return p, errPermissionInput
		}
		if c.Action == "issue_section" {
			return s.planSectionPermission(ctx, a, c, p, now)
		}
		return s.planBotPermission(ctx, a, c, p, now)
	}
	if c.Section != nil || c.BotCheck != nil || c.Parent != "" || c.Trigger != "" && c.Action != "delegate" {
		return p, errPermissionInput
	}
	if c.ID != "" {
		before, err := d.permission(ctx, d.db, a.account, c.ID)
		if err != nil || !a.visible(before) || !(a.editable(before) || !a.manage && before.reportAccess() && before.Recipient == a.membership && c.Action == "respond") {
			return p, errAccessResourceUnavailable
		}
		if c.Revision != before.Revision {
			return p, errWorkspacePolicyConflict
		}
		if c.Scope != nil || c.Role != "" || c.Recipient != "" || c.Report != "" || c.Name != "" || c.Limit != 0 || c.MaxHours != 0 || c.Action != "renew" && c.Expires != 0 || c.Action != "review" && c.Action != "respond" && c.Decision != nil {
			return p, errPermissionInput
		}
		p = before
		p.Policy = policy
		p.Revision++
		p.Decision = nil
		switch c.Action {
		case "revoke":
			if p.Revoked {
				return p, errPermissionEnded
			}
			p.Revoked = true
			p.Authority++
			return p, nil
		case "renew":
			if p.Kind != "record" && p.Kind != "temporary" || p.Issuer != a.membership || p.Revoked || p.Invalidated || !s.permissionConfigCurrent(ctx, p, config) || p.Used >= p.Limit || c.Expires <= p.Expires || p.Proposal != "" {
				return p, errPermissionEnded
			}
			p.Authority++
			if p.Expires <= now.Unix() {
				return p, errPermissionEnded
			}
			p.Expires = c.Expires
		case "respond":
			if a.manage || !p.reportAccess() || p.Recipient != a.membership || before.Decision == nil || before.Decision.Choice != "ask" ||
				c.Decision == nil || c.Decision.By != 0 || c.Decision.Until != 0 || c.Decision.Reason != "" ||
				(c.Decision.Choice != "needed" && c.Decision.Choice != "finished") || s.permissionActive(ctx, d.db, a.account, p, config, now) != "active" {
				return p, errPermissionInput
			}
			p.Decision = &permissionDecision{Choice: c.Decision.Choice, By: a.membership, Reason: "Recipient still needs access"}
			if c.Decision.Choice == "finished" {
				p.Decision.Reason = "Recipient no longer needs access"
			}
			return p, nil
		case "review":
			if !a.manage || !p.reportAccess() || c.Decision == nil || c.Decision.By != 0 || len(c.Decision.Reason) > 500 || strings.TrimSpace(c.Decision.Reason) == "" {
				return p, errPermissionInput
			}
			if s.permissionActive(ctx, d.db, a.account, p, config, now) != "active" {
				return p, errPermissionEnded
			}
			decision := *c.Decision
			switch decision.Choice {
			case "keep":
				if decision.Until <= now.Unix() || decision.Until > p.Expires {
					return p, errPermissionInput
				}
			case "ask", "prepare", "dismiss":
				if decision.Choice == "ask" && p.Recipient == a.membership {
					return p, errPermissionInput
				}
				if decision.Until != 0 {
					return p, errPermissionInput
				}
			default:
				return p, errPermissionInput
			}
			decision.By = a.user
			p.Decision = &decision
			return p, nil
		default:
			return p, errPermissionInput
		}
	} else {
		if c.Revision != 0 || c.Decision != nil || len(p.Name) > 120 {
			return p, errPermissionInput
		}
		switch c.Action {
		case "define":
			if !a.manage || !a.installation || c.Scope == nil || p.Name == "" || c.Recipient != "" || c.Report != "" || c.Limit != 0 || c.Expires != 0 {
				return p, errPermissionInput
			}
			p.Kind, p.Scope, p.Role, p.MaxHours = "report", *c.Scope, c.Role, c.MaxHours
			p.Issuer = 0
			if err := s.permittedReport(ctx, d.db, a.account, p, 0); err != nil {
				return p, err
			}
			// Validate visibility as the actual report role, without reading a row.
			metadata := core.WithRequestAccess(ctx, core.RequestAccess{Role: p.Role, AllowedRoles: []string{p.Role}, Sources: map[string]bool{p.Scope.Source: false}})
			meta, err := s.permissionTable(metadata, p.Scope, true)
			if err != nil {
				return p, err
			}
			if !s.gj().RequiresAccountRead(p.Scope.Source, meta.Schema, p.Scope.Table, p.Role) {
				return p, errReportScope
			}
			return p, nil
		case "issue":
			if !a.manage || c.Scope != nil || c.Name != "" || c.Role != "" || c.MaxHours != 0 || a.membership == 0 {
				return p, errPermissionInput
			}
			def, err := d.permission(ctx, d.db, a.account, c.Report)
			if err != nil || def.Kind != "report" || def.Revoked || def.Invalidated || !s.permissionConfigCurrent(ctx, def, config) {
				return p, errAccessResourceUnavailable
			}
			p.Kind, p.Report, p.Scope, p.Name, p.MaxHours, p.Role = "temporary", def.ID, def.Scope, def.Name, def.MaxHours, def.Role
			p.Recipient, _ = positiveWorkspaceID(c.Recipient)
			if p.Recipient == 0 {
				return p, errPermissionInput
			}
			if p.Recipient == a.membership {
				return p, errPermissionSelf
			}
		case "delegate":
			if a.manage || c.Scope == nil || p.Name == "" || c.Report != "" || c.Role != "" || c.MaxHours != 0 {
				return p, errPermissionInput
			}
			p.Trigger = c.Trigger
			p.Kind, p.Scope, p.Recipient, p.Role = "record", *c.Scope, a.membership, workspaceScope(ctx).role
			if p.Role == workspaceIdentityRole && s.gj() != nil {
				p.IdentityRole = s.gj().RequestRole(ctx)
			}
			if c.Recipient != "" {
				recipient, receiver, err := s.documentRecipient(ctx, c.Recipient, p.issuer())
				if err != nil {
					return p, errAccessResourceUnavailable
				}
				p.Recipient, _ = positiveWorkspaceID(recipient)
				reader := workspaceScope(receiver)
				if p.Recipient == 0 || reader.membership != recipient || reader.version != policy {
					return p, errPermissionInput
				}
				p.RecipientRole = reader.role
			}
		default:
			return p, errPermissionInput
		}
	}
	if !(permissionWindow{p.Starts, p.Expires, p.Limit}).valid(now, p.MaxHours) {
		return p, errPermissionInput
	}
	if p.reportAccess() {
		if err := s.permittedReport(ctx, d.db, a.account, p, p.Recipient); err != nil {
			return p, err
		}
		if state := s.permissionActive(ctx, d.db, a.account, p, config, now); state != "active" && !(p.Kind == teamReportGrant && state == "scheduled") {
			return p, errPermissionEnded
		}
	} else {
		if p.Role == workspaceIdentityRole && p.Issuer != p.Recipient {
			return p, errPermissionInput
		}
		if _, err := d.grant(ctx, p.recipient(), strconv.FormatInt(a.account, 10)); err != nil {
			return p, errAccessResourceUnavailable
		}
		data, err := s.permissionData(ctx, p)
		if err != nil {
			return p, err
		}
		if p.Trigger != "" {
			p.TriggerPin, err = s.checkPermissionClock(ctx, p)
			if err != nil {
				return p, err
			}
			if p.Revision == 1 {
				p.Reading = documentHash(p.ID, data)
			}
		}
	}
	return p, nil
}

func (s *graphjinService) changePermission(ctx context.Context, a permissionActor, c permissionCommand, preview bool) (permissionResult, error) {
	d := s.workspaceDirectory
	var out permissionResult
	if !documentRequestID.MatchString(c.Request) || preview && c.Review != "" || !preview && c.Review == "" ||
		len(c.Purpose) > 500 || (c.Purpose != "" && c.Action != "delegate" && c.Action != "issue" && c.Action != "issue_section" && c.Action != "issue_bot_check") {
		return out, errPermissionInput
	}
	h, err := d.accessHeader(ctx, d.db, a.account)
	if err != nil {
		return out, err
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return out, err
	}
	op, fp := a.operation(c.Request), documentHash(c)
	replay := func() (string, error) { return d.permissionReplay(ctx, d.db, a, op, fp) }
	id, err := replay()
	if err != nil {
		return out, err
	}
	if id != "" {
		p, err := d.permission(ctx, d.db, a.account, id)
		if err != nil || !a.visible(p) {
			return out, errAccessResourceUnavailable
		}
		return permissionResult{Grant: s.viewPermission(ctx, a, p, config, time.Now()), Duplicate: true}, nil
	}
	now := time.Now()
	p, err := s.planPermission(ctx, a, c, h.version, config, now)
	if err != nil {
		return out, err
	}
	token := c.Review
	c.Review = ""
	bound := p
	if p.Revision == 1 {
		bound.Starts = 0
	}
	out.Review = documentHash("permission-v1", op, c, bound, h.version, config)
	if !preview {
		if token != out.Review {
			return permissionResult{}, errWorkspacePolicyConflict
		}
		err = s.permissionTx(ctx, a, h.version, config, func(ctx context.Context, tx *sql.Tx) error {
			if prior, err := d.permissionReplay(ctx, tx, a, op, fp); err != nil || prior != "" {
				out.Duplicate = prior != ""
				return err
			}
			if (p.reportAccess() || p.sectionAccess()) && c.Action != "revoke" {
				if state := s.permissionActive(ctx, tx, a.account, p, config, time.Now()); state != "active" && !(p.Kind == teamReportGrant && state == "scheduled") {
					return errPermissionEnded
				}
			}
			if (p.Kind == "record" || p.Kind == recordPolicyGrant || p.sectionAccess() || p.Kind == botCheckGrant) && c.Action != "revoke" && (!core.SourceAccessStillCurrent(ctx) || p.Expires <= time.Now().Unix()) {
				return errPermissionEnded
			}
			return d.savePermission(ctx, tx, a, p, op, fp, c.Action, now)
		})
		if err != nil {
			return permissionResult{}, fmt.Errorf("permission edit: %w", err)
		}
		out.Review = ""
		if !out.Duplicate {
			s.notifyPermissionChange(ctx, a.account, p, c.Action, op)
		}
	}
	out.Grant = s.viewPermission(ctx, a, p, config, now)
	return out, nil
}

// The review request and response are durable on the permission itself.
// Inbox alerts are advisory and contain neither row data nor the review reason.
func (s *graphjinService) notifyPermissionChange(ctx context.Context, account int64, p permission, action, op string) {
	if p.Kind == "report" || p.Issuer == p.Recipient || !s.notificationsEnabled() {
		return
	}
	owner, title, body := p.recipient(), "", "Open My access to see the details."
	switch action {
	case "issue", "delegate", "issue_section":
		title = "You have new time-limited access"
	case "renew":
		title = "Your access was extended"
	case "revoke":
		title = "Your time-limited access was revoked"
	case "review":
		if p.Decision == nil || p.Decision.Choice != "ask" {
			return
		}
		title = "Do you still need temporary access?"
	case "respond":
		owner, title, body = p.issuer(), "A recipient reviewed temporary access", "Open account access to see their answer."
	default:
		return
	}
	acct := strconv.FormatInt(account, 10)
	if _, err := s.workspaceDirectory.grant(ctx, owner, acct); err != nil {
		return
	}
	s.notify(ctx, notification{Kind: "permission_review", OwnerID: owner, AccountID: acct, Title: title, Body: body, DedupeKey: "permission-review:" + op})
}
