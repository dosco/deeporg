package serv

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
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
	Memberships  []workspaceMembershipEdit `json:"memberships,omitempty"`
	Version      string                    `json:"version"`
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

func (patch workspaceAccessPatch) applyMembers(ctx context.Context, d *workspaceDirectory, tx *sql.Tx, account int64, next *workspacePolicy) ([]accessChange, error) {
	seen := map[int64]bool{}
	var changes []accessChange
	for _, edit := range patch.Memberships {
		user, ok := positiveWorkspaceID(edit.User)
		if !ok || seen[user] || (edit.Role != "admin" && edit.Role != "member" && edit.Role != "") || (edit.Role == "" && edit.Label != nil) {
			return nil, &workspacePatchError{errors.New("provide one valid membership edit for each user")}
		}
		seen[user] = true
		membership, change, err := d.changeMembership(ctx, tx, account, user, edit.Role)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &workspacePatchError{errors.New("user has not signed in to this DeepORG installation")}
		}
		if err != nil {
			return nil, err
		}
		if change.Resource != "" {
			changes = append(changes, change)
		}
		ref := strconv.FormatInt(membership, 10)
		if edit.Role == "" && membership != 0 {
			delete(next.Assignments, ref)
			for i := range next.Teams {
				if _, assigned := next.Teams[i].Members[ref]; assigned {
					next.Teams[i].Members = maps.Clone(next.Teams[i].Members)
					delete(next.Teams[i].Members, ref)
				}
			}
		} else if edit.Label != nil {
			if *edit.Label == "" {
				delete(next.Assignments, ref)
			} else {
				next.Assignments[ref] = *edit.Label
			}
		} else if change.Before == nil && change.After != nil && next.DefaultLabel != "" {
			next.Assignments[ref] = next.DefaultLabel
		}
	}
	return changes, nil
}

func (patch workspaceAccessPatch) labelOnly() bool {
	return len(patch.Labels) > 0 && patch.Ceiling == nil && patch.Description == nil && patch.DefaultLabel == nil &&
		len(patch.RemoveLabels) == 0 && len(patch.Assignments) == 0 && len(patch.Memberships) == 0 &&
		len(patch.Teams) == 0 && len(patch.TeamMembers) == 0
}

func (s *graphjinService) applyAccessPatch(ctx context.Context, account int64, actor accessAuditActor, patch workspaceAccessPatch) (workspacePolicy, error) {
	d := s.workspaceDirectory
	load := d.loadPolicy
	if patch.labelOnly() {
		load = func(ctx context.Context, db accessQueryer, account int64) (workspacePolicy, error) {
			return d.loadLabelDraft(ctx, db, account, patch.Labels)
		}
	}
	return d.editAccessWith(ctx, account, actor, patch.Version, load, func(tx *sql.Tx, current workspacePolicy) (workspacePolicy, []accessChange, error) {
		next, err := patch.apply(current)
		if err != nil {
			return next, nil, &workspacePatchError{err}
		}
		if patch.labelOnly() {
			// Label editing never revokes an existing assignment implicitly.
			// The full ceiling operation can deliberately retire labels.
			for _, label := range next.Labels {
				if !next.allowsLabel(label) {
					return next, nil, errWorkspaceLabelCeiling
				}
			}
			var count int
			if err := d.gql(`query { workspace_labels(where: {account_id: {eq: $v1}}) { value0(expr: {count: "*"}) } }`).Row(ctx, tx, account).Scan(&count); err != nil {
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
		changes, err := patch.applyMembers(ctx, d, tx, account, &next)
		if err != nil {
			return next, nil, err
		}
		active, err := d.membersFrom(ctx, tx, account)
		if err != nil {
			return next, nil, err
		}
		if patch.Ceiling != nil && actor.membershipID == 0 {
			next.clampLabels()
		}
		if err := s.validateWorkspacePolicy(next, active); err != nil {
			return next, nil, &workspacePatchError{err}
		}
		return next, changes, nil
	})
}
