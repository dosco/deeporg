package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

const teamReportGrant = "team_report"
const maxGrantBatch = 50

type permissionBatchRecipient struct {
	Member string `json:"membership_id"`
	permissionWindow
}

type permissionBatchCommand struct {
	Batch      string                     `json:"batch_id,omitempty"`
	Section    *sectionPermissionTarget   `json:"section,omitempty"`
	Request    string                     `json:"request_id"`
	Review     string                     `json:"review,omitempty"`
	Report     string                     `json:"report_id"`
	Team       string                     `json:"team_id"`
	Purpose    string                     `json:"purpose"`
	Recipients []permissionBatchRecipient `json:"recipients"`
}

type permissionBatchResult struct {
	Batch     string           `json:"batch_id"`
	Grants    []permissionView `json:"grants,omitempty"`
	Review    string           `json:"review,omitempty"`
	Duplicate bool             `json:"duplicate,omitempty"`
}

var permissionTeamSeat = mustStoreRows(gql.Rows(colWSTeamGrants).As("g").
	Join("inner", colWSTeams, "t", gql.At("t",
		gql.Match(colWSTeams.AccountID, "eq", gql.Ref("g", colWSTeamGrants.AccountID)),
		gql.Match(colWSTeams.TeamID, "eq", gql.Ref("g", colWSTeamGrants.TeamID)),
		gql.Match(colWSTeams.Archived, "eq", 0))).
	Where(gql.At("g", gql.Match(colWSTeamGrants.AccountID, "eq", gql.Param("v1")),
		gql.Match(colWSTeamGrants.TeamID, "eq", gql.Param("v2")),
		gql.Match(colWSTeamGrants.MembershipID, "eq", gql.Param("v3")))).
	Select(rowField("g", colWSTeamGrants.MembershipID)))

func (d *workspaceDirectory) permissionTeamCurrent(ctx context.Context, db accessQueryer, account int64, p permission) bool {
	var member int64
	return p.Team != "" && d.statement(permissionTeamSeat).Row(ctx, db, account, p.Team, p.Recipient).Scan(&member) == nil
}

func (s *graphjinService) changePermissionBatch(ctx context.Context, a permissionActor, c permissionBatchCommand, preview bool) (permissionBatchResult, error) {
	var empty permissionBatchResult
	if !a.manage || a.membership == 0 || isAgentCaller(ctx) {
		return empty, errAccessResourceUnavailable
	}
	if c.Batch != "" {
		return s.revokePermissionBatch(ctx, a, c, preview)
	}
	if !s.conf().PermissionWorkflows.TeamReports || c.Section != nil && !s.conf().PermissionWorkflows.ReportSections {
		return empty, errAccessResourceUnavailable
	}
	c.Purpose = strings.TrimSpace(c.Purpose)
	if !documentRequestID.MatchString(c.Request) || c.Report != "" && c.Section != nil ||
		c.Section == nil && !documentRequestID.MatchString(c.Report) ||
		c.Purpose == "" || len(c.Purpose) > 500 || len(c.Recipients) == 0 || len(c.Recipients) > maxGrantBatch ||
		preview != (c.Review == "") {
		return empty, errPermissionInput
	}
	c.Recipients = slices.Clone(c.Recipients)
	slices.SortFunc(c.Recipients, func(a, b permissionBatchRecipient) int { return strings.Compare(a.Member, b.Member) })
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, a.account)
	if err != nil {
		return empty, err
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return empty, err
	}
	batch := a.operation(c.Request)
	fp := documentHash("team-report-batch/v1", c)
	out := permissionBatchResult{Batch: batch}
	if id, err := d.permissionReplay(ctx, d.db, a, batch, fp); err != nil || id != "" {
		out.Duplicate = id != ""
		return out, err
	}
	var roster map[string]workspaceTeamRights
	for _, team := range policy.Teams {
		if team.ID == c.Team && !team.Archived {
			roster = team.Members
			break
		}
	}
	if c.Team != "" && len(roster) != len(c.Recipients) {
		return empty, errPermissionInput
	}
	now := time.Now()
	children := make([]permission, 0, len(c.Recipients))
	for i, recipient := range c.Recipients {
		if _, ok := roster[recipient.Member]; c.Team != "" && !ok || i > 0 && recipient.Member == c.Recipients[i-1].Member {
			return empty, errPermissionInput
		}
		r := reportGrantRequest{Report: c.Report, Recipient: recipient.Member, Purpose: c.Purpose, Expires: recipient.End, Limit: recipient.Limit}
		issuer := a
		command := r.command(documentHash(batch, recipient.Member))
		if c.Section != nil {
			issuer.manage = false
			command.Action, command.Section = "issue_section", c.Section
		}
		p, err := s.planPermission(ctx, issuer, command, policy.Version, config, now)
		if err != nil {
			return empty, err
		}
		if recipient.Start <= 0 || !recipient.permissionWindow.valid(now, p.MaxHours) {
			return empty, errPermissionInput
		}
		p.Team, p.Batch, p.Starts = c.Team, batch, recipient.Start
		if c.Section == nil {
			p.Kind = teamReportGrant
		}
		children = append(children, p)
	}
	token := c.Review
	c.Review = ""
	out.Review = documentHash("team-report-review/v1", batch, c, children)
	if !preview {
		if out.Review != token {
			return empty, errWorkspacePolicyConflict
		}
		err := s.permissionTx(ctx, a, policy.Version, config, func(ctx context.Context, tx *sql.Tx) error {
			if id, err := d.permissionReplay(ctx, tx, a, batch, fp); err != nil || id != "" {
				out.Duplicate = id != ""
				return err
			}
			now := time.Now()
			for _, child := range children {
				state := s.permissionActive(ctx, tx, a.account, child, config, now)
				if (state != "active" && state != "scheduled") || !(permissionWindow{child.Starts, child.Expires, child.Limit}).valid(now, child.MaxHours) {
					return errPermissionEnded
				}
				if err := d.savePermission(ctx, tx, a, child, child.ID, documentHash(child), "issue", now); err != nil {
					return err
				}
			}
			ids := make([]string, 0, len(children))
			for _, child := range children {
				ids = append(ids, child.ID)
			}
			_, err := d.statement(permissionEventInsert).Exec(ctx, tx, a.account, batch, batch, a.membership, "issue_batch", now.Unix(), fp, mustMarshalString(ids))
			return err
		})
		if err != nil {
			return empty, err
		}
		out.Review = ""
		if !out.Duplicate {
			for _, child := range children {
				s.notifyPermissionChange(ctx, a.account, child, "issue", child.ID)
			}
		}
	}
	if !out.Duplicate {
		for _, child := range children {
			out.Grants = append(out.Grants, s.viewPermission(ctx, a, child, config, time.Now()))
		}
	}
	return out, nil
}

var permissionBatchChildren = mustStoreRows(gql.Rows(permEvent).
	Where(gql.Match(permEvent.AccountID, "eq", gql.Param("v1")),
		gql.Match(permEvent.OperationID, "eq", gql.Param("v2")),
		gql.Match(permEvent.Action, "eq", "issue_batch")).Select(permEvent.Data))

func (s *graphjinService) revokePermissionBatch(ctx context.Context, a permissionActor, c permissionBatchCommand, preview bool) (permissionBatchResult, error) {
	var empty permissionBatchResult
	if !documentRequestID.MatchString(c.Batch) || !documentRequestID.MatchString(c.Request) ||
		preview != (c.Review == "") || c.Report != "" || c.Section != nil || c.Team != "" || len(c.Recipients) != 0 || c.Purpose != "" {
		return empty, errPermissionInput
	}
	d := s.workspaceDirectory
	op, fp := a.operation(c.Request), documentHash("revoke-report-batch/v1", c)
	out := permissionBatchResult{Batch: c.Batch}
	if id, err := d.permissionReplay(ctx, d.db, a, op, fp); err != nil || id != "" {
		out.Duplicate = id != ""
		return out, err
	}
	var raw string
	var ids []string
	if d.statement(permissionBatchChildren).Row(ctx, d.db, a.account, c.Batch).Scan(&raw) != nil ||
		json.Unmarshal([]byte(raw), &ids) != nil || len(ids) == 0 || len(ids) > maxGrantBatch {
		return empty, errAccessResourceUnavailable
	}
	header, err := d.accessHeader(ctx, d.db, a.account)
	if err != nil {
		return empty, err
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return empty, err
	}
	children := make([]permission, 0, len(ids))
	for _, id := range ids {
		p, err := d.permission(ctx, d.db, a.account, id)
		if err != nil || p.Batch != c.Batch || p.Kind != teamReportGrant && (p.Kind != sectionPreviewGrant || p.Issuer != a.membership) {
			return empty, errAccessResourceUnavailable
		}
		if !p.Revoked && !p.Invalidated && p.state(time.Now()) != "expired" {
			children = append(children, p)
		}
	}
	out.Review = documentHash("revoke-report-batch-review/v1", op, header.version, config, children)
	if !preview {
		if out.Review != c.Review {
			return empty, errWorkspacePolicyConflict
		}
		var revoked []permission
		err := s.permissionTx(ctx, a, header.version, config, func(ctx context.Context, tx *sql.Tx) error {
			if id, err := d.permissionReplay(ctx, tx, a, op, fp); err != nil || id != "" {
				out.Duplicate = id != ""
				return err
			}
			revoked = nil
			now := time.Now()
			for _, p := range children {
				p.Revoked, p.Decision = true, nil
				p.Policy = header.version
				p.Authority++
				p.Revision++
				if err := d.savePermission(ctx, tx, a, p, documentHash(op, p.ID), fp, "revoke", now); err != nil {
					return err
				}
				revoked = append(revoked, p)
			}
			_, err := d.statement(permissionEventInsert).Exec(ctx, tx, a.account, op, c.Batch, a.membership, "revoke_batch", now.Unix(), fp, "")
			return err
		})
		if err != nil {
			return empty, err
		}
		if !out.Duplicate {
			children = revoked
			for _, child := range revoked {
				s.notifyPermissionChange(ctx, a.account, child, "revoke", documentHash(op, child.ID))
			}
		}
		out.Review = ""
	}
	for _, child := range children {
		out.Grants = append(out.Grants, s.viewPermission(ctx, a, child, config, time.Now()))
	}
	return out, nil
}
