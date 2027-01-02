package serv

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// A policy edit and its revocations share the account lock and transaction.
// Compare only the authority consumed by the grant. Rechecking the current
// policy at open alone would let a later restoration revive a withdrawn grant.
type permissionImpact struct {
	Tasks     int            `json:"tasks"`
	Temporary int            `json:"temporary"`
	Reports   int            `json:"reports"`
	Reasons   map[string]int `json:"reasons,omitempty"`
	digest    string
}

// The same reason controls retirement and tells the reviewing admin why
// work would stop. Return one reason per grant, in policy check order.
func (p permission) authorityLoss(before, after workspacePolicy, roles map[string]string) string {
	if role, changed := roles[p.recipient()]; changed && role == "" {
		return "recipient_removed"
	}
	if role, changed := roles[p.issuer()]; changed && (role == "" || p.reportAccess() && role != "admin") {
		return "issuer_authority_lost"
	}
	if before.Version == "" { // Membership-only edit.
		return ""
	}
	if p.Team != "" && !teamHasMember(after.Teams, p.Team, p.recipient()) {
		return "team_access_lost"
	}
	if p.sectionAccess() {
		// Frozen text uses its cumulative read evidence at release.
		// A role reassignment retires this share even if it is later restored.
		if before.label(p.issuer()).Role != after.label(p.issuer()).Role ||
			before.label(p.recipient()).Role != after.label(p.recipient()).Role {
			return "data_role_changed"
		}
		return ""
	}
	source := p.Scope.Source
	if p.reportAccess() || p.Kind == "report" {
		// Fixed reports supply their own read grant. A recipient does not
		// need the source on their profile, but cannot override its role.
		label := after.label(p.recipient())
		if !slices.Contains(after.LabelRoles, p.Role) || p.reportAccess() && label.ID != "" && label.Role != p.Role {
			return "data_role_changed"
		}
		if sourceLimit(after.SourceCeiling, source) == workspaceSourceExcluded {
			return "source_access_lost"
		}
		return ""
	}
	lost := func(member string, write bool) string {
		old, next := before.label(member), after.label(member)
		if old.Role != next.Role {
			return "data_role_changed"
		}
		needed := workspaceSourceRead
		if write {
			needed = workspaceSourceWriteEligible
		}
		has := func(policy workspacePolicy, label workspaceAccessLabel) bool {
			return min(sourceLimit(policy.SourceCeiling, source), sourceLimit(label.Sources, source)) >= needed
		}
		if has(before, old) && !has(after, next) {
			if write && min(sourceLimit(after.SourceCeiling, source), sourceLimit(next.Sources, source)) >= workspaceSourceRead {
				return "write_access_lost"
			}
			return "source_access_lost"
		}
		return ""
	}
	if p.IdentityRole != "" {
		for _, role := range strings.Split(p.IdentityRole, core.UnionRoleSeparator) {
			if slices.Contains(before.LabelRoles, role) && !slices.Contains(after.LabelRoles, role) {
				return "data_role_changed"
			}
		}
	}
	if reason := lost(p.issuer(), p.Scope.To != ""); reason != "" {
		return reason
	}
	if p.Issuer != p.Recipient {
		return lost(p.recipient(), false)
	}
	return ""
}

func teamHasMember(teams []workspaceTeam, id, member string) bool {
	for _, team := range teams {
		if team.ID == id && !team.Archived {
			_, ok := team.Members[member]
			return ok
		}
	}
	return false
}

// A team addition or change of review rights leaves existing grants intact.
func sameGrantPolicy(before, after workspacePolicy) bool {
	if !maps.Equal(before.SourceCeiling, after.SourceCeiling) || !slices.Equal(before.LabelRoles, after.LabelRoles) || !maps.Equal(before.Assignments, after.Assignments) {
		return false
	}
	for _, team := range before.Teams {
		if !team.Archived {
			for member := range team.Members {
				if !teamHasMember(after.Teams, team.ID, member) {
					return false
				}
			}
		}
	}
	profiles := workspaceProfilesByID(after)
	for _, old := range before.Labels {
		next := profiles[old.ID]
		if old.Role != next.Role || !maps.Equal(old.Sources, next.Sources) {
			return false
		}
	}
	return true
}

func (d *workspaceDirectory) permissionImpact(ctx context.Context, db accessQueryer, account int64, before, after workspacePolicy,
	members []workspaceMembershipChange, stop func(permission) error) (permissionImpact, error) {
	var out permissionImpact
	if len(members) == 0 && sameGrantPolicy(before, after) {
		return out, nil
	}
	roles := make(map[string]string, len(members))
	for _, m := range members {
		roles[m.id] = m.role
	}
	now := time.Now()
	// Keyset pages keep the scan bounded. Close the rows before writing on
	// the same connection. Bind the preview to authority, not the use counter.
	for cursor := ""; ; {
		rows, err := accessRows(ctx, db, d.statement(permissionAccount), scanPermission, account, cursor)
		if err != nil {
			return out, err
		}
		for _, p := range rows {
			if p.ID == "" || p.Revision < 1 {
				return out, errAccessInspection
			}
			cursor = p.ID
			if p.Revoked || p.Invalidated || p.state(now) == "expired" || p.state(now) == "exhausted" && p.Proposal == "" && len(p.Claims) == 0 {
				continue
			}
			reason := p.authorityLoss(before, after, roles)
			if reason == "" {
				continue
			}
			switch p.Kind {
			case "record", recordPolicyGrant, botCheckGrant:
				out.Tasks++
			case sectionPreviewGrant, sectionReadGrant:
				out.Temporary++
			case "temporary", teamReportGrant:
				parent, err := d.permission(ctx, db, account, p.Report)
				if err != nil {
					return out, err
				}
				if parent.Revoked {
					continue
				}
				out.Temporary++
			case "report":
				out.Reports++
			default:
				return out, errAccessInspection
			}
			if out.Reasons == nil {
				out.Reasons = make(map[string]int)
			}
			out.Reasons[reason]++
			out.digest = documentHash(out.digest, p.ID, p.Authority)
			if stop != nil {
				if err := stop(p); err != nil {
					return out, err
				}
			}
		}
		if len(rows) < 51 {
			return out, nil
		}
	}
}

func (d *workspaceDirectory) invalidatePermissions(ctx context.Context, tx *sql.Tx, account int64, actor accessAuditActor, before, after workspacePolicy, changes []accessChange) error {
	var members []workspaceMembershipChange
	for _, change := range changes {
		if change.Resource == "membership" && change.Before != nil {
			role, _ := change.After["role"].(string)
			members = append(members, workspaceMembershipChange{id: change.Key, role: role})
		}
	}
	a := permissionActor{workspaceAdministration: workspaceAdministration{account: account, membership: actor.membershipID, user: actor.userID}}
	_, err := d.permissionImpact(ctx, tx, account, before, after, members, func(p permission) error {
		p.Invalidated = true
		p.Revision++
		p.Authority++
		p.Decision = nil
		op := documentHash("permission-policy", after.Version, p.ID)
		return d.savePermission(ctx, tx, a, p, op, op, "policy_changed", time.Now())
	})
	return err
}
