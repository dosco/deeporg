package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// The same membership lock and publication transitions as Skills and Bots.
// No general profile edit, audience choice or access grant comes from the
// reviewer. Both artifacts and the decision advance together or none do.
func (s *graphjinService) publishBlueprintSkill(ctx context.Context, q *humanReview) error {
	d := s.workspaceDirectory
	db, kind, ok := s.threadDB()
	member, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	installation := s.installationAdmin(ctx)
	if q.BotSkill == nil || q.needsSkillSharing() || q.Status != reviewWaiting || !q.BotSkill.Proposal.Passed || q.BotSkill.Proposal.Shared == nil ||
		!ok || d == nil || d.db != db || !scoped || member.account() != q.Account || q.Decider != q.BotSkill.Owner ||
		!s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate) || s.checkArtifactKindWritable(artifactKindSkill) != nil {
		return errReviewAccess
	}
	revision := q.BotSkill.Proposal.Previous != nil
	private := revision && q.BotSkill.Proposal.Shared.Private
	if (private && member.owner() != q.Decider) || (!private && !s.blueprintSkillPublisher(ctx)) ||
		(!revision && s.checkArtifactKindWritable(artifactKindAgentProfile) != nil) {
		return errReviewAccess
	}
	saved, err := storeWithBusyRetry(ctx, kind, func() (humanReview, error) {
		next, review := *q, *q.BotSkill
		next.BotSkill = &review
		err := storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
			c := withAccessTx(withStoreTx(ctx, tx), db, tx)
			if err := d.lockMembershipChange(c, tx, member.ID, 0); err != nil {
				return err
			}
			h, _, _, err := d.currentRoleLabel(c, tx, member)
			if err != nil || h.version != workspaceScope(c).version || !core.SourceAccessStillCurrent(c) || !time.Now().Before(next.Expires) {
				return errReviewStale
			}
			b, err := s.sharedSkillCurrent(c, next)
			if err != nil {
				return err
			}
			owner, err := s.blueprintSkillOwner(c, b)
			if err != nil {
				return err
			}
			p := review.Proposal
			if revision {
				if b.private != private || b.skillRevision != p.Previous.Revision {
					return errReviewStale
				}
				if !private && member.owner() != b.owner {
					if visible, e := s.canReadPublishedArtifact(c, b.row); e != nil || !visible {
						return errReviewAccess
					}
				}
				if err = s.applyBlueprintSkillRevision(c, owner, tx, b, member, &next); err != nil {
					return err
				}
				if !core.SourceAccessStillCurrent(c) || !core.SourceAccessStillCurrent(owner) || !time.Now().Before(next.Expires) {
					return errReviewStale
				}
				return s.persistReview(c, &next)
			}
			input, err := newArtifactControlPlane(s).prepareSkillRow(owner, p.insert(), nil)
			if err != nil || stringMapValue(input, "owner_id") != b.owner {
				return errBlueprintSkill
			}
			input["id"] = p.ID
			// The recorded owner decision is a recommendation when another
			// member has to publish it. Keep it inside this transaction.
			if member.owner() != b.owner {
				status, _, _, err := skillPublicationState("recommend", true, false, stringMapValue(input, "status"), stringMapValue(input, "tier"), b.owner)
				if err != nil {
					return err
				}
				input["status"] = status
			}
			if err = s.insertStoreRow(c, "artifacts", input); err != nil {
				return err
			}
			label, err := activeLabel(c)
			if err != nil {
				return err
			}
			change := skillPublicationChange{Action: "publish", ID: p.ID, Revision: 1, Audiences: b.targets}
			if err = d.setArtifactPublication(c, tx, label.key, member, installation, true, artifactKindSkill, change); err != nil {
				return err
			}
			meta := readProfileMetadata(b.row)
			meta.SkillIDs = append(meta.SkillIDs, p.ID)
			meta, err = s.botMetadata(owner, nil, meta)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(meta)
			if err != nil {
				return err
			}
			if err = d.checkProfileSkillCoverage(c, tx, string(raw), b.targets); err != nil {
				return err
			}
			name, content := stringMapValue(b.row, "name"), stringMapValue(b.row, "content")
			hash := hashString(name + "\x00" + content + "\x00" + string(raw))
			now := time.Now().UTC()
			if err = d.commitPublishedBot(c, tx, p.Shared.Profile, b.revision, name, content, string(raw), hash, member.owner(), now.Format(time.RFC3339Nano), storeRevisionTime(kind), b.targets); err != nil {
				return err
			}
			if !core.SourceAccessStillCurrent(c) || !core.SourceAccessStillCurrent(owner) || !now.Before(next.Expires) {
				return errReviewStale
			}
			next.Status = reviewReady
			review.PublishedRevision = b.revision + 1
			review.ChangedAt = now
			return s.persistReview(c, &next)
		})
		return next, err
	})
	if err != nil {
		return err
	}
	*q = saved
	s.markArtifactChanged("approved Blueprint skill")
	s.extensionsChanged(ctx, "account")
	s.consoleChanged(ctx, "reviews", q.Account, "")
	return nil
}
