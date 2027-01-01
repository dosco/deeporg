package serv

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
)

const workspaceAccessTable = "workspace_access"

var workspaceAccessTables = []struct{ key, name string }{
	{"access", workspaceAccessTable},
	{"accountSources", "workspace_account_sources"},
	{"labelRoles", "workspace_label_roles"},
	{"labels", "workspace_labels"},
	{"defaultLabel", "workspace_default_labels"},
	{"labelSources", "workspace_label_sources"},
	{"assign", "workspace_label_assignments"},
	{"skillAudiences", "workspace_skill_audiences"},
	{"teams", "workspace_teams"},
	{"teamTopics", "workspace_team_topics"},
	{"teamGrants", "workspace_team_grants"},
	{"invites", "workspace_invites"},
	{"permissions", "workspace_permissions"},
	{"permissionEvents", "workspace_permission_events"},
	{"accessUsage", "workspace_access_usage"},
	{"accessAudit", "workspace_access_events"},
	{"auditChanges", "workspace_access_event_changes"},
}

type accessQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func accessRows[T any](ctx context.Context, db accessQueryer, query core.StoreStatement, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := query.Query(ctx, db, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck
	result := []T{}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func bit(value bool) int {
	if value {
		return 1
	}
	return 0
}

type accessHeader struct{ version string }

func (d *workspaceDirectory) accessHeader(ctx context.Context, db accessQueryer, account int64) (accessHeader, error) {
	h := accessHeader{version: "0"}
	err := d.statement(wsAccessVersion).Row(ctx, db, account).Scan(&h.version)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return h, err
}

type workspaceSourceRow struct {
	parent, name string
	write        bool
}

func scanAccountSource(row *sql.Rows) (workspaceSourceRow, error) {
	var v workspaceSourceRow
	var write int
	err := row.Scan(&v.name, &write)
	v.write = write != 0
	return v, err
}

func sourceMap(rows []workspaceSourceRow) map[string]bool {
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		out[r.name] = r.write
	}
	return out
}

func (d *workspaceDirectory) loadPolicy(ctx context.Context, db accessQueryer, account int64) (workspacePolicy, error) {
	return d.loadPolicyView(ctx, db, account, nil)
}

type memberWindow struct{ after, through int64 }

func (d *workspaceDirectory) loadPolicyView(ctx context.Context, db accessQueryer, account int64, window *memberWindow) (workspacePolicy, error) {

	p := emptyWorkspacePolicy()
	h, err := d.accessHeader(ctx, db, account)
	if err != nil {
		return p, err
	}
	p.Version = h.version
	if err := d.statement(wsAccountDescription).Row(ctx, db, account).Scan(&p.Description); err != nil {
		return p, err
	}
	if h.version == "0" {
		return p, nil
	}
	grants, err := accessRows(ctx, db, d.statement(wsAccountSources), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	if err := d.statement(wsDefaultLabel).Row(ctx, db, account).Scan(&p.DefaultLabel); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	p.LabelRoles, err = accessRows(ctx, db, d.statement(wsLabelRoles), scanAccessText, account)
	if err != nil {
		return p, err
	}
	p.Labels, err = accessRows(ctx, db, d.statement(wsLabels), func(row *sql.Rows) (workspaceAccessLabel, error) {
		v := workspaceAccessLabel{Sources: map[string]bool{}}
		err := row.Scan(&v.ID, &v.Name, &v.Description, &v.Role)
		return v, err
	}, account)
	if err != nil {
		return p, err
	}
	labels := make(map[string]*workspaceAccessLabel, len(p.Labels))
	for i := range p.Labels {
		labels[p.Labels[i].ID] = &p.Labels[i]
	}
	labelSources, err := accessRows(ctx, db, d.statement(wsLabelGrants), func(row *sql.Rows) (workspaceSourceRow, error) {
		var v workspaceSourceRow
		var wr int
		err := row.Scan(&v.parent, &v.name, &wr)
		v.write = wr != 0
		return v, err
	}, account)
	if err != nil {
		return p, err
	}
	for _, r := range labelSources {
		if l := labels[r.parent]; l != nil {
			l.Sources[r.name] = r.write
		}
	}
	doc, args := wsAssignmentAll, []any{account}
	if window != nil {
		doc = wsAssignmentWindow
		args = append(args, window.after, window.through)
	}
	assignments, err := accessRows(ctx, db, d.statement(doc), scanAccessPair, args...)
	if err != nil {
		return p, err
	}
	for _, r := range assignments {
		p.Assignments[r[0]] = r[1]
	}
	p.Teams, err = d.loadAccountTeams(ctx, db, account, window)
	return p, err
}

func scanAccessText(row *sql.Rows) (string, error) {
	var v string
	err := row.Scan(&v)
	return v, err
}

func scanAccessPair(row *sql.Rows) ([2]string, error) {
	var v [2]string
	err := row.Scan(&v[0], &v[1])
	return v, err
}

func (d *workspaceDirectory) loadAccountTeams(ctx context.Context, db accessQueryer, account int64, window *memberWindow) ([]workspaceTeam, error) {
	teams, err := accessRows(ctx, db, d.statement(wsTeams),
		func(row *sql.Rows) (workspaceTeam, error) {
			v := workspaceTeam{Members: map[string]workspaceTeamRights{}}
			var archived int
			err := row.Scan(&v.ID, &v.Name, &v.Description, &archived)
			v.Archived = archived != 0
			return v, err
		}, account)
	if err != nil || len(teams) == 0 {
		return teams, err
	}
	topics, err := d.accountTopics(ctx, db, account)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*workspaceTeam, len(teams))
	for i := range teams {
		t := &teams[i]
		t.Subjects = topics[t.ID]
		byID[t.ID] = t
	}
	doc, args := wsGrantAll, []any{account}
	if window != nil {
		doc = wsGrantWindow
		args = append(args, window.after, window.through)
	}
	grants, err := accessRows(ctx, db, d.statement(doc),
		func(row *sql.Rows) (struct {
			team, member string
			role         workspaceTeamRights
		}, error) {
			var v struct {
				team, member string
				role         workspaceTeamRights
			}
			var review, publish int
			err := row.Scan(&v.team, &v.member, &review, &publish)
			v.role = workspaceTeamRights{Review: review != 0, Publish: publish != 0}
			return v, err
		}, args...)
	if err != nil {
		return nil, err
	}
	for _, grant := range grants {
		if t := byID[grant.team]; t != nil {
			t.Members[grant.member] = grant.role
		}
	}
	return teams, nil
}

func (d *workspaceDirectory) accountTopics(ctx context.Context, db accessQueryer, account int64) (map[string][]string, error) {
	rows, err := accessRows(ctx, db, d.statement(wsTeamTopics), scanAccessPair, account)
	if err != nil {
		return nil, err
	}
	topics := map[string][]string{}
	for _, r := range rows {
		topics[r[0]] = append(topics[r[0]], r[1])
	}
	return topics, nil
}

func (d *workspaceDirectory) currentRoleLabel(ctx context.Context, db accessQueryer, member workspaceMembership) (accessHeader, string, string, error) {
	h := accessHeader{version: "0"}
	var label, role string
	err := d.statement(wsMemberRole).Row(ctx, db, member.MembershipID, member.ID, member.Role).
		Scan(&h.version, &label, &role)
	return h, label, role, err
}

func (d *workspaceDirectory) memberSources(ctx context.Context, member workspaceMembership, label string) (map[string]bool, error) {
	if label == "" {
		return map[string]bool{}, nil
	}
	rows, err := accessRows(ctx, accessConnection(ctx, d.db), d.statement(wsMemberSources), scanAccountSource, member.ID, label)
	if err != nil {
		return nil, err
	}
	return sourceMap(rows), nil
}

func (d *workspaceDirectory) callerTeams(ctx context.Context, member workspaceMembership) ([]workspaceTeam, error) {
	conn := accessConnection(ctx, d.db)
	teams, err := accessRows(ctx, conn, d.statement(wsMemberTeams), func(row *sql.Rows) (workspaceTeam, error) {
		var v workspaceTeam
		var assigned, review, publish, hasReview, hasPublish int
		err := row.Scan(&v.ID, &v.Name, &assigned, &review, &publish, &hasReview, &hasPublish)
		if assigned != 0 {
			v.Members = map[string]workspaceTeamRights{member.owner(): {Review: review != 0, Publish: publish != 0}}
		}
		v.hasReviewer, v.hasPublisher = hasReview != 0, hasPublish != 0
		return v, err
	}, member.MembershipID, member.ID)
	if err != nil || len(teams) == 0 {
		return teams, err
	}
	topics, err := d.accountTopics(ctx, conn, member.ID)
	if err != nil {
		return nil, err
	}
	for i := range teams {
		teams[i].Subjects = topics[teams[i].ID]
	}
	return teams, nil
}

func (d *workspaceDirectory) teamReviewer(ctx context.Context, account, membership, team string) bool {
	aid, ok := positiveWorkspaceID(account)
	mid, valid := positiveWorkspaceID(membership)
	if !ok || !valid {
		return false
	}
	var reviewed int
	err := d.statement(wsTeamReviewer).Row(ctx, d.db, aid, mid, team).Scan(&reviewed)
	return err == nil && reviewed != 0
}

func nullableAccessID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func scanAccessID(id sql.NullInt64) string {
	if !id.Valid {
		return ""
	}
	return strconv.FormatInt(id.Int64, 10)
}

// A label-only batch reads the ceiling and the edited labels. The read and
// writes are independent of the account's roster, teams, and other labels.
func (d *workspaceDirectory) loadLabelDraft(ctx context.Context, db accessQueryer, account int64, labels []workspaceAccessLabel) (workspacePolicy, error) {
	p := emptyWorkspacePolicy()
	h, err := d.accessHeader(ctx, db, account)
	if err != nil {
		return p, err
	}
	p.Version = h.version
	grants, err := accessRows(ctx, db, d.statement(wsAccountSources), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	p.LabelRoles, err = accessRows(ctx, db, d.statement(wsLabelRoles), scanAccessText, account)
	if err != nil {
		return p, err
	}
	seen := map[string]bool{}
	for _, edit := range labels {
		if seen[edit.ID] {
			continue
		}
		seen[edit.ID] = true
		l := workspaceAccessLabel{ID: edit.ID}
		err := d.statement(wsLabelDetails).Row(ctx, db, account, edit.ID).
			Scan(&l.Name, &l.Description, &l.Role)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return p, err
		}
		rows, err := accessRows(ctx, db, d.statement(wsLabelSources), scanAccountSource, account, l.ID)
		if err != nil {
			return p, err
		}
		l.Sources = sourceMap(rows)
		p.Labels = append(p.Labels, l)
	}
	return p, nil
}
