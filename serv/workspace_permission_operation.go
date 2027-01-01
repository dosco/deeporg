package serv

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

const (
	sectionPreviewGrant = "section_preview_v1"
	sectionReadGrant    = "section_read_v1"
	botCheckGrant       = "bot_check_v1"
)

type sectionPermissionTarget struct {
	Document string `json:"document_id"`
	Revision int64  `json:"revision"`
	Capture  string `json:"capture_id"`
	Block    string `json:"block_id"`
	Label    string `json:"preview_label,omitempty"`
}

type botPermissionTarget struct {
	Bot    string `json:"bot_id"`
	Task   string `json:"task_id"`
	Source string `json:"source"`
	Ticket string `json:"ticket"`
}

func (p permission) sectionAccess() bool {
	return p.Kind == sectionPreviewGrant || p.Kind == sectionReadGrant
}

func (s *graphjinService) planSectionPermission(ctx context.Context, a permissionActor, c permissionCommand, p permission, now time.Time) (permission, error) {
	if !s.conf().PermissionWorkflows.ReportSections {
		return p, errAccessResourceUnavailable
	}
	if a.manage || c.Recipient == "" || (c.Section == nil) == (c.Parent == "") ||
		c.BotCheck != nil || c.Report != "" || c.Scope != nil || c.Role != "" || c.MaxHours != 0 || c.Name != "" {
		return p, errPermissionInput
	}
	member, _, err := s.documentRecipient(ctx, c.Recipient, p.issuer())
	if err != nil {
		return p, errAccessResourceUnavailable
	}
	p.Recipient, _ = positiveWorkspaceID(member)
	p.MaxHours = 24
	p.Kind, p.Name, p.Section = sectionPreviewGrant, "Report section preview", c.Section
	if c.Section != nil {
		target := *c.Section
		target.Label = strings.TrimSpace(target.Label)
		if len(target.Label) > 120 || strings.ContainsAny(target.Label, "\r\n") {
			return p, errPermissionInput
		}
		p.Section = &target
	}
	if c.Parent != "" {
		parent, err := s.workspaceDirectory.permission(ctx, s.workspaceDirectory.db, a.account, c.Parent)
		if err != nil || parent.Kind != sectionPreviewGrant || parent.Issuer != a.membership || parent.Recipient != p.Recipient ||
			parent.Section == nil || parent.Expires < p.Expires || parent.Starts > p.Starts || p.Expires > now.Add(30*time.Minute).Unix() {
			return p, errAccessResourceUnavailable
		}
		p.Kind, p.Name, p.Section, p.Parent = sectionReadGrant, "Report section", parent.Section, parent.ID
		p.Team = parent.Team
		p.Pin = parent.Pin
	}
	if p.Section.Label != "" {
		p.Name = p.Section.Label
	}
	if !(permissionWindow{p.Starts, p.Expires, p.Limit}).valid(now, p.MaxHours) {
		return p, errPermissionInput
	}
	_, pin, err := s.readBoundSection(ctx, a.account, p)
	if err != nil || p.Pin != "" && p.Pin != pin {
		return p, errAccessResourceUnavailable
	}
	p.Pin = pin
	return p, nil
}

// A spent preview can still support its approved private view. Losing the
// preview itself must stop the view in listings, at claim and at delivery.
func (s *graphjinService) sectionParentCurrent(ctx context.Context, db accessQueryer, account int64, p permission, config string, now time.Time) bool {
	if p.Kind == sectionPreviewGrant {
		return p.Parent == ""
	}
	if p.Kind != sectionReadGrant || p.Parent == "" || p.Section == nil {
		return false
	}
	parent, err := s.workspaceDirectory.permission(ctx, db, account, p.Parent)
	if err != nil || parent.Kind != sectionPreviewGrant || parent.Issuer != p.Issuer || parent.Recipient != p.Recipient ||
		parent.Team != p.Team || parent.Pin != p.Pin || parent.Section == nil || *parent.Section != *p.Section ||
		p.Starts < parent.Starts || p.Expires > parent.Expires {
		return false
	}
	state := s.permissionActive(ctx, db, account, parent, config, now)
	return state == "active" || state == "exhausted"
}

func (s *graphjinService) readBoundSection(ctx context.Context, account int64, p permission) (map[string]any, string, error) {
	if p.Section == nil || p.Section.Revision < 1 || p.Section.Capture == "" || p.Section.Block == "" {
		return nil, "", errPermissionInput
	}
	if !s.sectionParentCurrent(ctx, accessConnection(ctx, s.workspaceDirectory.db), account, p, s.conf().storeVersion, time.Now()) {
		return nil, "", errPermissionEnded
	}
	acct := (workspaceMembership{ID: account}).account()
	owner := s.ownerContext(ctx, p.issuer(), accountRoleUser, acct)
	viewer := s.ownerContext(ctx, p.recipient(), accountRoleUser, acct)
	v, err := s.loadDocument(owner, "", gjagent.DocumentRef{ID: p.Section.Document, Revision: p.Section.Revision})
	if err != nil || owner.Err() != nil || viewer.Err() != nil || v.Access.Role != docOwner || v.Access.owner != p.issuer() ||
		!s.documentShareAllowed(owner, viewer, "", v, true) {
		return nil, "", errDocumentAccess
	}
	v, err = s.openCapture(owner, v, p.Section.Capture)
	if err != nil {
		return nil, "", errDocumentAccess
	}
	at := slices.IndexFunc(v.Document.Blocks, func(b gjagent.DocumentBlock) bool { return b.ID == p.Section.Block })
	if at < 0 {
		return nil, "", errDocumentAccess
	}
	block := v.Document.Blocks[at]
	// Only a self-contained text block. The full document dependency
	// check above also protects text derived from earlier revisions.
	if block.Kind != "markdown" || block.Source != "" || block.Image != nil || block.Sheet != nil || block.Form != nil || block.Records != nil || block.Control != nil {
		return nil, "", errDocumentAccess
	}
	pin := documentHash("frozen-text-section/v1", p.Section, v.Access.version, v.Snapshot.Digest, v.dependencies)
	if p.Pin != "" && p.Pin != pin {
		return nil, "", errPermissionEnded
	}
	if p.Kind == sectionPreviewGrant {
		return map[string]any{"preview": "A report section is available to request."}, pin, nil
	}
	return map[string]any{"text": block.Text}, pin, nil
}

func (s *graphjinService) planBotPermission(ctx context.Context, a permissionActor, c permissionCommand, p permission, now time.Time) (permission, error) {
	if !s.conf().PermissionWorkflows.BotChecks {
		return p, errAccessResourceUnavailable
	}
	b := c.BotCheck
	if a.manage || b == nil || b.Bot == "" || b.Task == "" || b.Source == "" || b.Ticket == "" || c.Limit != 1 ||
		c.Scope != nil || c.Section != nil || c.Parent != "" || c.Report != "" || c.Recipient != "" || c.Role != "" || c.MaxHours != 0 || c.Name != "" {
		return p, errPermissionInput
	}
	p.MaxHours = 1
	if !(permissionWindow{p.Starts, p.Expires, p.Limit}).valid(now, p.MaxHours) {
		return p, errPermissionInput
	}
	target := *b
	target.Bot = participantBotID(ctx, target.Bot)
	p.Kind, p.Name, p.Recipient, p.Role, p.BotCheck = botCheckGrant, "Check overdue ticket", a.membership, workspaceScope(ctx).role, &target
	p.Scope = recordScope{Source: b.Source, Table: "tickets", Record: b.Ticket, Fields: []string{"status", "due_at"}}
	if p.Role == workspaceIdentityRole {
		p.IdentityRole = s.gj().RequestRole(ctx)
	}
	pin, err := s.botPermissionBinding(ctx, p)
	if err != nil {
		return p, err
	}
	p.Pin = pin
	if _, err = s.readBoundBotCheck(ctx, p); err != nil {
		return p, err
	}
	return p, nil
}

func (s *graphjinService) botPermissionBinding(ctx context.Context, p permission) (string, error) {
	b := p.BotCheck
	if b == nil || workAccountID(ctx) == "" || workspaceScope(ctx).membership != p.issuer() || !s.tasksEnabled() ||
		!s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionRead) {
		return "", errAccessResourceUnavailable
	}
	speaker := participantBotID(ctx, b.Bot)
	task, err := s.currentTaskPin(ctx, p.issuer(), workAccountID(ctx), b.Task, speaker)
	if err != nil {
		return "", errAccessResourceUnavailable
	}
	profile := map[string]any{}
	if speaker != primaryBotID(workAccountID(ctx), p.issuer()) {
		profile, err = s.visibleProfileRow(ctx, b.Bot)
		if err != nil || profile == nil || stringMapValue(profile, "id") != speaker || stringMapValue(profile, "target_ref") != "" {
			return "", errAccessResourceUnavailable
		}
		instructions := s.botInstructions(ctx, profile)
		if instructions == nil || readProfileMetadata(profile).RunsAs == "service" {
			return "", errAccessResourceUnavailable
		}
	}
	return documentHash("ticket.overdue/v1", b, task, profile, p.Role, p.IdentityRole), nil
}

func (s *graphjinService) readBoundBotCheck(ctx context.Context, p permission) (map[string]any, error) {
	pin, err := s.botPermissionBinding(ctx, p)
	if err != nil || pin != p.Pin || workspaceScope(ctx).role != p.Role {
		return nil, errPermissionEnded
	}
	data, err := s.permissionData(ctx, p)
	if err != nil {
		return nil, err
	}
	due, err := time.Parse(time.RFC3339Nano, fmt.Sprint(data["due_at"]))
	if err != nil {
		return nil, errAccessResourceUnavailable
	}
	var overdue bool
	switch data["status"] {
	case "open", "pending", "in_progress":
		overdue = time.Now().After(due)
	case "closed", "resolved", "done":
	default:
		return nil, errAccessResourceUnavailable
	}
	return map[string]any{"overdue": overdue}, nil
}

func (s *graphjinService) boundedPermissionCurrent(ctx context.Context, a permissionActor, p permission) error {
	switch {
	case p.sectionAccess():
		_, _, err := s.readBoundSection(ctx, a.account, p)
		if err != nil {
			return errors.Join(errPermissionEnded, errDocumentAccess)
		}
	case p.Kind == botCheckGrant:
		pin, err := s.botPermissionBinding(ctx, p)
		if err != nil || pin != p.Pin {
			return errPermissionEnded
		}
	}
	return nil
}
