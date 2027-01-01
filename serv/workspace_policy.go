package serv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/dosco/graphjin/core/v4"
)

type workspaceAccessLabel struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Role        string          `json:"role"`
	Sources     map[string]bool `json:"sources"`
}

type workspaceTeamRights struct {
	Review  bool `json:"review,omitempty"`
	Publish bool `json:"publish,omitempty"`
}

type workspaceTeam struct {
	Archived                  bool   `json:"archived,omitempty"`
	ID                        string `json:"id"`
	Name                      string `json:"name"`
	Description               string `json:"description"`
	hasReviewer, hasPublisher bool
	Subjects                  []string                       `json:"subjects,omitempty"`
	Members                   map[string]workspaceTeamRights `json:"members"`
}

type workspacePolicy struct {
	Version       string                 `json:"version"`
	Description   string                 `json:"description"`
	SourceCeiling map[string]bool        `json:"source_ceiling"`
	LabelRoles    []string               `json:"label_roles"`
	DefaultLabel  string                 `json:"default_label"`
	Labels        []workspaceAccessLabel `json:"labels"`
	Assignments   map[string]string      `json:"assignments"`
	Teams         []workspaceTeam        `json:"teams"`
}

type workspacePolicyKey struct{}

// A single-connection installation can also host the business tables.
// Recheck through the transaction only when it owns this exact pool. The
// delivery check runs on the original context after the transaction ends.
type accessTxKey struct{ db *sql.DB }

func withAccessTx(ctx context.Context, db *sql.DB, tx *sql.Tx) context.Context {
	return context.WithValue(ctx, accessTxKey{db}, tx)
}

func accessConnection(ctx context.Context, db *sql.DB) accessQueryer {
	if tx, ok := ctx.Value(accessTxKey{db}).(*sql.Tx); ok {
		return tx
	}
	if tx := core.SourceAccessTransaction(ctx, db); tx != nil {
		return tx
	}
	return db
}

type workspacePolicyScope struct {
	serviceIdentity bool
	operatingLabel  func(context.Context) (labelTarget, error)
	version         string
	membership      string
	label           string
	role            string
	sources         map[string]bool
	teams           func(context.Context) []workspaceTeam
}

func emptyWorkspacePolicy() workspacePolicy {
	return workspacePolicy{
		Version: "0", SourceCeiling: map[string]bool{}, Labels: []workspaceAccessLabel{}, Assignments: map[string]string{}, Teams: []workspaceTeam{},
	}
}

func (d *workspaceDirectory) currentPolicy(ctx context.Context, account int64) (workspacePolicy, error) {
	return storeWithBusyRetry(ctx, d.dbType, func() (workspacePolicy, error) {
		return d.loadPolicy(ctx, d.db, account)
	})
}

var errWorkspacePolicyConflict = errors.New("account access changed; refresh and try again")
var errWorkspaceTeamArchived = errors.New("archive a team to retire it; team IDs cannot be reused")
var errWorkspacePolicyCeiling = errors.New("an installation admin must set the account source ceiling and allowed data roles")
var errWorkspaceLabelCeiling = errors.New("a label must stay within the account's allowed sources and data roles")

func (d *workspaceDirectory) savePolicy(ctx context.Context, account, actor int64, p workspacePolicy) (workspacePolicy, error) {
	return d.editAccess(ctx, account, accessAuditActor{membershipID: actor}, p.Version, func(_ *sql.Tx, _ workspacePolicy) (workspacePolicy, []accessChange, error) { return p, nil, nil })
}

func (d *workspaceDirectory) editAccess(ctx context.Context, account int64, actor accessAuditActor, version string, edit func(*sql.Tx, workspacePolicy) (workspacePolicy, []accessChange, error)) (workspacePolicy, error) {
	return d.editAccessWith(ctx, account, actor, version, d.loadPolicy, edit)
}

func (d *workspaceDirectory) editAccessWith(ctx context.Context, account int64, actor accessAuditActor, version string,
	load func(context.Context, accessQueryer, int64) (workspacePolicy, error),
	edit func(*sql.Tx, workspacePolicy) (workspacePolicy, []accessChange, error)) (workspacePolicy, error) {

	return storeWithBusyRetry(ctx, d.dbType, func() (workspacePolicy, error) {
		var saved workspacePolicy
		err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
			if err := d.lockMembershipChange(ctx, tx, account, actor.membershipID); err != nil {
				return err
			}
			current, err := load(ctx, tx, account)
			if err != nil {
				return err
			}
			if current.Version != version {
				return errWorkspacePolicyConflict
			}
			candidate, membershipChanges, err := edit(tx, current)
			if err != nil {
				return err
			}
			if err := checkWorkspacePolicyTransition(current, &candidate, actor); err != nil {
				return err
			}
			candidate.Version, err = randomURLToken(18)
			if err != nil {
				return err
			}
			changes, err := d.diffAccessRows(ctx, tx, account, current, candidate)
			if err != nil {
				return err
			}
			changes = append(membershipChanges, changes...)
			if len(changes) == 0 {
				// Preserve the revision and avoid adding history for a no-op.
				if err := d.setAccessHeader(ctx, tx, account, current.Version); err != nil {
					return err
				}
				saved = current
				return nil
			}
			if err := d.invalidatePermissions(ctx, tx, account, actor, current, candidate, membershipChanges); err != nil {
				return err
			}
			if err := d.appendAccessAudit(ctx, tx, account, candidate.Version, "policy_changed", actor, changes); err != nil {
				return err
			}
			saved = candidate
			return nil
		})
		if err == nil && saved.Version != version {
			d.accessChanged(ctx)
		}
		return saved, err
	})
}

func checkWorkspacePolicyTransition(current workspacePolicy, candidate *workspacePolicy, actor accessAuditActor) error {
	if actor.membershipID != 0 {
		if !maps.Equal(candidate.SourceCeiling, current.SourceCeiling) || !slices.Equal(candidate.LabelRoles, current.LabelRoles) {
			return errWorkspacePolicyCeiling
		}
		for _, label := range candidate.Labels {
			if !candidate.allowsLabel(label) {
				return errWorkspaceLabelCeiling
			}
		}
	}
	candidate.clampLabels()
	for _, team := range current.Teams {
		i := slices.IndexFunc(candidate.Teams, func(t workspaceTeam) bool { return t.ID == team.ID })
		if i < 0 || team.Archived && !candidate.Teams[i].Archived {
			return errWorkspaceTeamArchived
		}
	}
	return nil
}

func (s *graphjinService) validAccessRole(role string) bool {
	if role == workspaceIdentityRole {
		return true
	}
	if role == "user" {
		return !s.configuredAdminRole(role)
	}
	return slices.Contains(s.customRoles(), role)
}

func (s *graphjinService) validateWorkspacePolicy(p workspacePolicy, active []workspaceMember) error {
	if len(p.Description) > 2000 {
		return errors.New("account descriptions can have up to 2000 bytes")
	}
	if len(p.Labels) > 100 || len(p.Teams) > 100 {
		return errors.New("an account can have up to 100 access labels and 100 teams")
	}
	members := make(map[string]bool, len(active))
	for _, m := range active {
		members[m.ID] = true
	}
	if len(p.LabelRoles) > 100 {
		return errors.New("an account can delegate up to 100 data roles")
	}
	roles := make(map[string]bool, len(p.LabelRoles))
	for _, role := range p.LabelRoles {
		if roles[role] || !s.validAccessRole(role) {
			return errors.New("delegate only unique, configured non-admin data roles")
		}
		roles[role] = true
	}
	if err := s.validateWorkspaceSources(p.SourceCeiling); err != nil {
		return err
	}
	labels := make(map[string]bool, len(p.Labels))
	for _, label := range p.Labels {
		if !validWorkspacePolicyName(label.ID, label.Name) || labels[label.ID] || len(label.Description) > 2000 || !s.validAccessRole(label.Role) {
			return errors.New("each access label needs a unique ID, a name and a configured non-admin data role")
		}
		labels[label.ID] = true
		if err := s.validateWorkspaceSources(label.Sources); err != nil {
			return err
		}
	}
	if p.DefaultLabel != "" && !labels[p.DefaultLabel] {
		return errors.New("choose an existing default access label")
	}
	for id, label := range p.Assignments {
		if !members[id] || !labels[label] {
			return errors.New("assign an existing access label to an active member")
		}
	}
	teams := make(map[string]bool, len(p.Teams))
	for _, team := range p.Teams {
		if !validWorkspacePolicyName(team.ID, team.Name) || teams[team.ID] || len(team.Description) > 2000 || len(team.Subjects) > 16 {
			return errors.New("each team needs a unique ID, a name and at most 16 review topics")
		}
		teams[team.ID] = true
		for _, topic := range team.Subjects {
			if strings.TrimSpace(topic) == "" || len(topic) > 160 {
				return errors.New("review topics must be between 1 and 160 characters")
			}
		}
		for member := range team.Members {
			if !members[member] {
				return errors.New("team members must be active members of this account")
			}
		}
	}
	return nil
}

func (s *graphjinService) validateWorkspaceSources(sources map[string]bool) error {
	for name, write := range sources {
		source, ok := s.conf().Core.SourceByName(name)
		if !ok || source.Name != name {
			return fmt.Errorf("source %q is not configured", name)
		}
		if write && source.ReadOnly {
			return fmt.Errorf("source %q is read-only", name)
		}
	}
	return nil
}

func (p workspacePolicy) allowsLabel(label workspaceAccessLabel) bool {
	return slices.Contains(p.LabelRoles, label.Role) && maps.Equal(label.Sources, p.labelSources(label))
}

type workspaceSourceLimit uint8

const (
	workspaceSourceExcluded workspaceSourceLimit = iota
	workspaceSourceRead
	workspaceSourceWriteEligible
)

func sourceLimit(sources map[string]bool, name string) workspaceSourceLimit {
	write, included := sources[name]
	switch {
	case !included:
		return workspaceSourceExcluded
	case write:
		return workspaceSourceWriteEligible
	default:
		return workspaceSourceRead
	}
}

func (p workspacePolicy) labelSources(label workspaceAccessLabel) map[string]bool {
	out := make(map[string]bool, len(label.Sources))
	for source := range label.Sources {
		limit := min(sourceLimit(label.Sources, source), sourceLimit(p.SourceCeiling, source))
		if limit != workspaceSourceExcluded {
			out[source] = limit == workspaceSourceWriteEligible
		}
	}
	return out
}

// A narrower installation ceiling retires grants permanently. Expanding the
// ceiling later shouldn't silently put removed grants back on an old label.
func (p *workspacePolicy) clampLabels() {
	labels := make([]workspaceAccessLabel, 0, len(p.Labels))
	kept := make(map[string]bool, len(p.Labels))
	for _, label := range p.Labels {
		if slices.Contains(p.LabelRoles, label.Role) {
			label.Sources = p.labelSources(label)
			labels = append(labels, label)
			kept[label.ID] = true
		}
	}
	p.Labels = labels
	if !kept[p.DefaultLabel] {
		p.DefaultLabel = ""
	}
	p.Assignments = maps.Clone(p.Assignments)
	for membership, label := range p.Assignments {
		if !kept[label] {
			delete(p.Assignments, membership)
		}
	}
}

func validWorkspacePolicyName(id, name string) bool {
	return len(id) <= 48 && roleNamePattern.MatchString(id) && strings.TrimSpace(name) != "" && len(name) <= 120
}

func (p workspacePolicy) label(member string) workspaceAccessLabel {
	id := p.Assignments[member]
	for _, label := range p.Labels {
		if label.ID == id {
			return label
		}
	}
	return workspaceAccessLabel{}
}

func (s *graphjinService) attachWorkspacePolicy(ctx context.Context, member workspaceMembership) context.Context {
	return s.scopeWorkspacePolicy(ctx, member, false)
}

// A label can explicitly delegate to the compiler's existing identity role
// selector. The account's delegated roles bound the result.
const workspaceIdentityRole = "@identity"

type workspaceRoleSelection struct {
	header accessHeader
	label  string
	role   string
}

// Owner revalidation may run during another member's commit. Retry only
// transient SQLite contention, using the same membership on every attempt.
func (s *graphjinService) workspaceRoleSelection(ctx context.Context, member workspaceMembership) (workspaceRoleSelection, error) {
	d := s.workspaceDirectory
	got, err := storeWithBusyRetry(ctx, d.dbType, func() (workspaceRoleSelection, error) {
		h, label, role, err := d.currentRoleLabel(ctx, accessConnection(ctx, d.db), member)
		return workspaceRoleSelection{h, label, role}, err
	})
	if err != nil {
		return workspaceRoleSelection{role: accountRoleUser}, err
	}
	if got.label == "" || !s.validAccessRole(got.role) {
		got.label, got.role = "", accountRoleUser
	}
	return got, nil
}

func (s *graphjinService) scopeWorkspacePolicy(ctx context.Context, member workspaceMembership, serviceIdentity bool) context.Context {
	d := s.workspaceDirectory
	if d == nil || member.ID == 0 {
		return ctx
	}
	selection, _ := s.workspaceRoleSelection(ctx, member)
	h, label, role := selection.header, selection.label, selection.role
	sources, err := storeWithBusyRetry(ctx, d.dbType, func() (map[string]bool, error) {
		return d.memberSources(ctx, member, label)
	})
	if err != nil {
		h.version = ""
		sources = map[string]bool{}
	}
	fixedRole := role
	var allowedRoles []string
	if serviceIdentity {
		fixedRole, _ = ctx.Value(core.UserRoleKey).(string)
	} else if role == workspaceIdentityRole {
		fixedRole = ""
		allowedRoles, err = storeWithBusyRetry(ctx, d.dbType, func() ([]string, error) {
			return accessRows(ctx, accessConnection(ctx, d.db), d.statement(wsAllowedRoles), scanAccessText, member.ID)
		})
		if err != nil {
			h.version = ""
			sources = map[string]bool{}
			allowedRoles = []string{}
		}
		allowedRoles = slices.DeleteFunc(allowedRoles, func(role string) bool { return role == workspaceIdentityRole || !s.validAccessRole(role) })
	}
	var once sync.Once
	var teams []workspaceTeam
	scope := workspacePolicyScope{serviceIdentity: serviceIdentity, version: h.version, membership: member.owner(), label: label, role: role, sources: sources, teams: func(c context.Context) []workspaceTeam {
		once.Do(func() { teams, _ = d.callerTeams(c, member) })
		return teams
	}}
	if label != "" {
		scope.operatingLabel = d.labelResolver(member, label)
	}
	ctx = context.WithValue(ctx, workspacePolicyKey{}, scope)
	if s.conf().AccessUsageDays > 0 && h.version != "" && member.MembershipID > 0 {
		ctx = core.WithSourceUsage(ctx, s.observeSourceUsage)
	}
	if label != "" || s.skillsEnabled() || s.profilesEnabled() {
		ctx = withPublicationScope(ctx, member, scope)
	}
	configVersion := s.conf().storeVersion
	managementRole, _ := ctx.Value(installationAuthorityKey{}).(string)
	if serviceIdentity {
		managementRole = ""
	}
	return core.WithRequestAccess(ctx, core.RequestAccess{Role: fixedRole, AllowedRoles: allowedRoles, ManagementRole: managementRole, Sources: sources, Version: h.version, Current: func(check context.Context, revision string) bool {
		_, err := storeWithBusyRetry(check, d.dbType, func() (int, error) {
			var active int
			err := d.statement(wsActiveRole).Row(check, accessConnection(check, d.db), member.MembershipID, member.ID, member.Role, revision).Scan(&active)
			return active, err
		})
		if err != nil {
			return false
		}
		if configVersion != "" && s.accounts != nil && s.accounts.store != nil {
			// A concurrent SQLite commit can also lock this second read.
			// Retry transient contention, still failing closed on stale grants.
			currentVersion, err := storeWithBusyRetry(check, d.dbType, func() (string, error) {
				return storedConfigVersion(check, s.accounts.store)
			})
			return err == nil && currentVersion == configVersion
		}
		return true
	}})
}

func (s *graphjinService) configuredWorkspaceRole(ctx context.Context, member workspaceMembership) (string, bool) {
	d := s.workspaceDirectory
	if d == nil || member.ID == 0 {
		return "", false
	}
	selection, err := s.workspaceRoleSelection(ctx, member)
	if err != nil {
		return "", true
	}
	if selection.role == workspaceIdentityRole {
		return "", false
	}
	return selection.role, true
}

func (p *workspacePolicy) prune(active []workspaceMember) {
	if len(p.Assignments) == 0 && len(p.Teams) == 0 {
		return
	}
	members := make(map[string]bool, len(active))
	for _, member := range active {
		members[member.ID] = true
	}
	for id := range p.Assignments {
		if !members[id] {
			delete(p.Assignments, id)
		}
	}
	for _, team := range p.Teams {
		for id := range team.Members {
			if !members[id] {
				delete(team.Members, id)
			}
		}
	}
}

const workspaceTeamPrefix = "team:"

func workspaceScope(ctx context.Context) workspacePolicyScope {
	scope, _ := ctx.Value(workspacePolicyKey{}).(workspacePolicyScope)
	return scope
}

func workspaceTeams(ctx context.Context) []workspaceTeam {
	if teams := workspaceScope(ctx).teams; teams != nil {
		return teams(ctx)
	}
	return nil
}

func workspaceTeamMembership(ctx context.Context, ref string) (workspaceTeamRights, bool) {
	id, ok := strings.CutPrefix(ref, workspaceTeamPrefix)
	if !ok {
		return workspaceTeamRights{}, false
	}
	scope := workspaceScope(ctx)
	for _, team := range workspaceTeams(ctx) {
		if team.ID == id && !team.Archived {
			rights, member := team.Members[scope.membership]
			return rights, member
		}
	}
	return workspaceTeamRights{}, false
}

func workspaceReviewRoute(team workspaceTeam) (ReviewRoute, bool) {
	if team.Archived || !team.hasReviewer {
		return ReviewRoute{}, false
	}
	key := workspaceTeamPrefix + team.ID
	return ReviewRoute{Name: key, Group: key, RuleTeam: key, Subjects: team.Subjects}, true
}

// Approvals still have to come from someone who can review for the team
// when an owner schedules a routine or resumes queued work.
func (s *graphjinService) workspaceTeamDecisionCurrent(ctx context.Context, q humanReview) bool {
	id, team := strings.CutPrefix(q.Group, workspaceTeamPrefix)
	if !team || q.Decider == "" {
		return true
	}
	if s.workspaceDirectory == nil || !core.SourceAccessStillCurrent(ctx) {
		return false
	}
	return s.workspaceDirectory.teamReviewer(ctx, q.Account, q.Decider, id)
}

func workspaceTeamNames(ctx context.Context) map[string]string {
	names := map[string]string{}
	for _, team := range workspaceTeams(ctx) {
		if !team.Archived {
			names[workspaceTeamPrefix+team.ID] = team.Name
		}
	}
	return names
}
