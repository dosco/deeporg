package serv

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

type workspaceInvitePreview struct {
	workspaceInvite
	Version  string                `json:"version"`
	Review   string                `json:"review"`
	Comment  string                `json:"comment,omitempty"`
	Replaces string                `json:"replaces,omitempty"`
	Profile  *workspaceAccessLabel `json:"profile,omitempty"`
}

func (s *graphjinService) prepareWorkspaceInvite(ctx context.Context, admin workspaceAdministration, invite workspaceInvite, comment, version string) (workspaceInvitePreview, error) {
	d := s.workspaceDirectory
	record, replaced, err := s.workspaceInviteFacts(ctx, d.db, admin, invite)
	if err != nil {
		return workspaceInvitePreview{}, err
	}
	review, err := s.workspaceInviteReview(ctx, d.db, admin, record, replaced, comment)
	if err == nil && (version != "" && version != review.Version || !admin.installation && !core.SourceAccessStillCurrent(ctx)) {
		return workspaceInvitePreview{}, errWorkspacePolicyConflict
	}
	return review, err
}

func (s *graphjinService) workspaceInviteReview(ctx context.Context, db accessQueryer, admin workspaceAdministration, record storedWorkspaceInvite, replaced, comment string) (workspaceInvitePreview, error) {
	d := s.workspaceDirectory
	header, err := d.accessHeader(ctx, db, admin.account)
	if err != nil {
		return workspaceInvitePreview{}, err
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return workspaceInvitePreview{}, err
	}
	out := workspaceInvitePreview{workspaceInvite: record.workspaceInvite, Version: header.version, Replaces: replaced, Comment: comment}
	if record.Label != "" {
		policy, err := d.loadLabelDraft(ctx, db, admin.account, []workspaceAccessLabel{{ID: record.Label}})
		if err != nil {
			return out, err
		}
		if len(policy.Labels) != 1 || policy.Version != header.version || workspaceInviteLabelPin(policy.Labels[0]) != record.LabelPin {
			return out, errWorkspacePolicyConflict
		}
		out.Profile = &policy.Labels[0]
	}
	// Generated IDs and deadlines are assigned only when issuing a link.
	record.ID, record.ExpiresAt = "", 0
	raw, err := json.Marshal(struct {
		Record                             storedWorkspaceInvite
		Version, Config, Replaces, Comment string
	}{record, header.version, config, replaced, comment})
	if err == nil {
		out.Review = hashString(string(raw))
	}
	return out, err
}

// Explain the current disposition using the last recorded change for this
// link. An older issuance without an expiry stays labeled Issued.
func (d *workspaceDirectory) describeInviteAudit(ctx context.Context, account int64, change *accessChange, now time.Time) error {
	if change.Resource != "account_invite" {
		return nil
	}
	var action, after string
	err := d.statement(wsInviteLastAuditChange).Row(ctx, d.db, account, change.Key).Scan(&action, &after)
	if err != nil {
		return err
	}
	switch action {
	case "account_invite_revoked":
		change.InviteStatus = "Revoked"
	case "account_invite_accepted":
		change.InviteStatus = "Accepted"
	case "account_invite_issued":
		var issuance struct {
			Expires int64 `json:"expires_at"`
		}
		if after == "null" {
			change.InviteStatus = "Replaced"
		} else if err := json.Unmarshal([]byte(after), &issuance); err != nil {
			return err
		} else if issuance.Expires != 0 && issuance.Expires <= now.Unix() {
			change.InviteStatus = "Expired"
		} else if issuance.Expires != 0 {
			change.InviteStatus = "Pending"
		} else {
			change.InviteStatus = "Issued"
		}
	}
	return nil
}
