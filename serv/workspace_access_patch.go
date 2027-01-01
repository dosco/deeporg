package serv

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"

	"github.com/dosco/graphjin/core/v4/gql"
)

type workspaceAccessCeiling struct {
	SourceCeiling map[string]bool `json:"source_ceiling"`
	LabelRoles    []string        `json:"label_roles"`
}

type workspaceTeamMemberEdit struct {
	Team       string               `json:"team_id"`
	Membership string               `json:"membership_id"`
	Rights     *workspaceTeamRights `json:"rights"`
}

type workspaceMembershipEdit struct {
	User  string  `json:"user_id"`
	Role  string  `json:"role"`
	Label *string `json:"label_id,omitempty"`
}

type workspaceAccessPatch struct {
	FirstGrant   bool                      `json:"first_grant,omitempty"`
	Memberships  []workspaceMembershipEdit `json:"memberships,omitempty"`
	Version      string                    `json:"version"`
	Review       string                    `json:"review,omitempty"`
	Comment      string                    `json:"comment"`
	Description  *string                   `json:"description,omitempty"`
	DefaultLabel *string                   `json:"default_label,omitempty"`
	Ceiling      *workspaceAccessCeiling   `json:"ceiling,omitempty"`
	Labels       []workspaceAccessLabel    `json:"labels,omitempty"`
	RemoveLabels []string                  `json:"remove_labels,omitempty"`
	Assignments  map[string]*string        `json:"assignments,omitempty"`
	Teams        []workspaceTeam           `json:"teams,omitempty"`
	TeamMembers  []workspaceTeamMemberEdit `json:"team_members,omitempty"`
}

func (patch workspaceAccessPatch) apply(current workspacePolicy) (workspacePolicy, error) {
	next := current
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if patch.Ceiling != nil {
		next.SourceCeiling = map[string]bool{}
		maps.Copy(next.SourceCeiling, patch.Ceiling.SourceCeiling)
		next.LabelRoles = slices.Clone(patch.Ceiling.LabelRoles)
		slices.Sort(next.LabelRoles)
	}
	next.Labels = slices.Clone(current.Labels)
	next.Assignments = maps.Clone(current.Assignments)
	labels := map[string]bool{}
	for _, id := range patch.RemoveLabels {
		if id == "" || labels[id] {
			return next, errors.New("identify each changed label once")
		}
		labels[id] = true
		if next.DefaultLabel == id {
			next.DefaultLabel = ""
		}
		next.Labels = slices.DeleteFunc(next.Labels, func(l workspaceAccessLabel) bool { return l.ID == id })
		for member, label := range next.Assignments {
			if label == id {
				delete(next.Assignments, member)
			}
		}
	}
	for _, label := range patch.Labels {
		if labels[label.ID] {
			return next, errors.New("identify each changed label once")
		}
		labels[label.ID] = true
		i := slices.IndexFunc(next.Labels, func(l workspaceAccessLabel) bool { return l.ID == label.ID })
		if i < 0 {
			next.Labels = append(next.Labels, label)
		} else {
			next.Labels[i] = label
		}
	}
	for member, label := range patch.Assignments {
		if label == nil {
			delete(next.Assignments, member)
		} else {
			next.Assignments[member] = *label
		}
	}
	if patch.DefaultLabel != nil {
		next.DefaultLabel = *patch.DefaultLabel
	}
	next.Teams = slices.Clone(current.Teams)
	teams := map[string]bool{}
	for _, team := range patch.Teams {
		if teams[team.ID] || team.Members != nil {
			return next, errors.New("edit each team once and send membership changes separately")
		}
		teams[team.ID] = true
		i := slices.IndexFunc(next.Teams, func(t workspaceTeam) bool { return t.ID == team.ID })
		if i < 0 {
			team.Members = map[string]workspaceTeamRights{}
			next.Teams = append(next.Teams, team)
		} else {
			team.Members = next.Teams[i].Members
			if team.Archived {
				team.Members = map[string]workspaceTeamRights{}
			}
			next.Teams[i] = team
		}
	}
	touched := map[string]bool{}
	for _, grant := range patch.TeamMembers {
		i := slices.IndexFunc(next.Teams, func(t workspaceTeam) bool { return t.ID == grant.Team })
		if i < 0 || next.Teams[i].Archived && grant.Rights != nil {
			return next, errors.New("choose an active team and membership")
		}
		t := &next.Teams[i]
		if !touched[t.ID] {
			t.Members = maps.Clone(t.Members)
			touched[t.ID] = true
		}
		if grant.Rights == nil {
			delete(t.Members, grant.Membership)
		} else {
			t.Members[grant.Membership] = *grant.Rights
		}
	}
	return next, nil
}

type workspaceMembershipChange struct {
	user int64
	id   string
	role string
}

var wsUserExists = mustStoreRows(gql.Rows(colWSUsers).
	Where(gql.Match(colWSUsers.ID, "eq", gql.Param("v1"))).
	Select(colWSUsers.ID))

func (patch workspaceAccessPatch) planMembers(ctx context.Context, d *workspaceDirectory, db accessQueryer, current []workspaceMember, next *workspacePolicy) ([]workspaceMembershipChange, []workspaceMember, error) {
	members := make(map[int64]workspaceMember, len(current))
	for _, member := range current {
		members[member.UserID] = member
	}
	seen := make(map[int64]bool, len(patch.Memberships))
	var changes []workspaceMembershipChange
	for _, edit := range patch.Memberships {
		user, ok := positiveWorkspaceID(edit.User)
		if !ok || seen[user] || (edit.Role != "admin" && edit.Role != "member" && edit.Role != "") || (edit.Role == "" && edit.Label != nil) {
			return nil, nil, &workspacePatchError{errors.New("provide one valid membership edit for each user")}
		}
		seen[user] = true
		member, enrolled := members[user]
		if !enrolled && edit.Role == "" {
			continue
		}
		if !enrolled {
			var id int64
			err := d.statement(wsUserExists).Row(ctx, db, user).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil, &workspacePatchError{errors.New("user has not signed in to this DeepORG installation")}
			}
			if err != nil {
				return nil, nil, err
			}
			member = workspaceMember{ID: "new/" + edit.User, UserID: user}
		}
		ref := member.ID
		if member.Role != edit.Role {
			changes = append(changes, workspaceMembershipChange{user, ref, edit.Role})
		}
		member.Role = edit.Role
		if edit.Role == "" {
			delete(members, user)
			delete(next.Assignments, ref)
			for i := range next.Teams {
				if _, assigned := next.Teams[i].Members[ref]; assigned {
					next.Teams[i].Members = maps.Clone(next.Teams[i].Members)
					delete(next.Teams[i].Members, ref)
				}
			}
			continue
		}
		members[user] = member
		if edit.Label != nil {
			// A direct membership edit wins over an assignment to the same member.
			if *edit.Label == "" {
				delete(next.Assignments, ref)
			} else {
				next.Assignments[ref] = *edit.Label
			}
		} else if !enrolled && next.DefaultLabel != "" {
			next.Assignments[ref] = next.DefaultLabel
		}
	}
	ids := slices.Sorted(maps.Keys(members))
	active := make([]workspaceMember, 0, len(ids))
	for _, id := range ids {
		active = append(active, members[id])
	}
	return changes, active, nil
}

func (patch workspaceAccessPatch) labelOnly() bool {
	return len(patch.Labels) > 0 && patch.Ceiling == nil && patch.Description == nil && patch.DefaultLabel == nil &&
		len(patch.RemoveLabels) == 0 && len(patch.Assignments) == 0 && len(patch.Memberships) == 0 &&
		len(patch.Teams) == 0 && len(patch.TeamMembers) == 0
}

func (s *graphjinService) applyAccessPatch(ctx context.Context, account int64, actor accessAuditActor, patch workspaceAccessPatch) (workspacePolicy, error) {
	d := s.workspaceDirectory
	load := d.loadPolicy
	narrow := patch.labelOnly() && patch.Review == ""
	if narrow {
		load = func(ctx context.Context, db accessQueryer, account int64) (workspacePolicy, error) {
			// Grant dependencies need assignments from the entire account.
			var data string
			err := d.statement(permissionAccount).Row(ctx, db, account, "").Scan(&data)
			narrow = errors.Is(err, sql.ErrNoRows)
			if narrow {
				return d.loadLabelDraft(ctx, db, account, patch.Labels)
			}
			if err != nil {
				return workspacePolicy{}, err
			}
			return d.loadPolicy(ctx, db, account)
		}
	}
	return d.editAccessWith(ctx, account, actor, patch.Version, load, func(tx *sql.Tx, current workspacePolicy) (workspacePolicy, []accessChange, error) {
		if narrow {
			next, err := patch.apply(current)
			if err != nil {
				return next, nil, &workspacePatchError{err}
			}
			// Label editing never revokes an existing assignment implicitly.
			// The full ceiling operation can deliberately retire labels.
			for _, label := range next.Labels {
				if !next.allowsLabel(label) {
					return next, nil, errWorkspaceLabelCeiling
				}
			}
			var count int
			if err := d.statement(wsLabelCount).Row(ctx, tx, account).Scan(&count); err != nil {
				return next, nil, err
			}
			if count+len(next.Labels)-len(current.Labels) > 100 {
				return next, nil, &workspacePatchError{errors.New("an account can have up to 100 access labels")}
			}
			if err := s.validateWorkspacePolicy(next, nil); err != nil {
				return next, nil, &workspacePatchError{err}
			}
			return next, nil, nil
		}
		active, err := d.membersFrom(ctx, tx, account)
		if err != nil {
			return workspacePolicy{}, nil, err
		}
		next, members, _, err := s.planWorkspaceAccess(ctx, tx, current, active, actor, patch)
		if err != nil {
			return next, nil, err
		}
		if err := s.verifyAccessReview(ctx, tx, account, actor, patch, current, next, active, members); err != nil {
			return next, nil, err
		}
		var changes []accessChange
		for _, edit := range members {
			membership, change, err := d.changeMembership(ctx, tx, account, edit.user, edit.role)
			if err != nil {
				return next, nil, err
			}
			if change.Resource != "" {
				changes = append(changes, change)
			}
			if id := strconv.FormatInt(membership, 10); id != edit.id {
				if label, ok := next.Assignments[edit.id]; ok {
					delete(next.Assignments, edit.id)
					next.Assignments[id] = label
				}
			}
		}
		return next, changes, nil
	})
}

func (s *graphjinService) planWorkspaceAccess(ctx context.Context, db accessQueryer, current workspacePolicy, active []workspaceMember, actor accessAuditActor, patch workspaceAccessPatch) (workspacePolicy, []workspaceMembershipChange, []workspaceMember, error) {
	for membership := range patch.Assignments {
		if _, ok := positiveWorkspaceID(membership); !ok {
			return current, nil, nil, &workspacePatchError{errors.New("assign profiles to active membership IDs")}
		}
	}
	for _, edit := range patch.TeamMembers {
		if _, ok := positiveWorkspaceID(edit.Membership); !ok {
			return current, nil, nil, &workspacePatchError{errors.New("change team rights for active membership IDs")}
		}
	}
	next, err := patch.apply(current)
	if err != nil {
		return next, nil, nil, &workspacePatchError{err}
	}
	if patch.labelOnly() && slices.ContainsFunc(next.Labels, func(label workspaceAccessLabel) bool {
		return !next.allowsLabel(label)
	}) {
		return next, nil, nil, errWorkspaceLabelCeiling
	}
	changes, members, err := patch.planMembers(ctx, s.workspaceDirectory, db, active, &next)
	if err != nil {
		return next, nil, nil, err
	}
	if patch.Ceiling != nil && actor.membershipID == 0 {
		next.clampLabels()
	}
	if err := s.validateWorkspacePolicy(next, members); err != nil {
		return next, nil, nil, &workspacePatchError{err}
	}
	if err := checkWorkspacePolicyTransition(current, &next, actor); err != nil {
		return next, nil, nil, err
	}
	return next, changes, members, nil
}
