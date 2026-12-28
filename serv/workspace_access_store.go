package serv

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dosco/graphjin/core/v4"
	"strconv"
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
	err := d.gql(`query { workspace_access(where: {account_id: {eq: $v1}}) { version } }`).Row(ctx, db, account).Scan(&h.version)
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
	if err := d.gql(`query { workspace_accounts(where: {id: {eq: $v1}}) { value0(expr: {coalesce: [description, ""]}) } }`).Row(ctx, db, account).Scan(&p.Description); err != nil {
		return p, err
	}
	if h.version == "0" {
		return p, nil
	}
	grants, err := accessRows(ctx, db, d.gql(`query { workspace_account_sources(where: {account_id: {eq: $v1}}) { source_name can_write } }`), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	if err := d.gql(`query { workspace_default_labels(where: {account_id: {eq: $v1}}) { label_id } }`).Row(ctx, db, account).Scan(&p.DefaultLabel); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	p.LabelRoles, err = accessRows(ctx, db, d.gql(`query { workspace_label_roles(where: {account_id: {eq: $v1}}, order_by: [{col: "role_name", dir: asc}]) { role_name } }`), scanAccessText, account)
	if err != nil {
		return p, err
	}
	p.Labels, err = accessRows(ctx, db, d.gql(`query { workspace_labels(where: {account_id: {eq: $v1}}, order_by: [{col: "label_id", dir: asc}]) { label_id name description role_name } }`), func(row *sql.Rows) (workspaceAccessLabel, error) {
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
	labelSources, err := accessRows(ctx, db, d.gql(`query { workspace_label_sources(where: {account_id: {eq: $v1}}) { label_id source_name can_write } }`), func(row *sql.Rows) (workspaceSourceRow, error) {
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
	where, args := memberRange(window, account)
	assignments, err := accessRows(ctx, db, d.gql(`query { workspace_label_assignments(
    as: a,
    join: [{table: workspace_members, as: m, kind: inner, on: {m: {id: {eq: {col: "a.membership_id"}}, account_id: {eq: {col: "a.account_id"}}}}}],
    where: {a: {account_id: {eq: $v1}}, m: {active: {eq: 1}`+where+`}}
  ) { membership_id(from: a) label_id(from: a) } }`), scanAccessPair, args...)
	if err != nil {
		return p, err
	}
	for _, r := range assignments {
		p.Assignments[r[0]] = r[1]
	}
	p.Teams, err = d.loadAccountTeams(ctx, db, account, window)
	return p, err
}

func memberRange(window *memberWindow, account int64) (string, []any) {
	if window == nil {
		return "", []any{account}
	}
	return ", user_id: {gt: $v2, lte: $v3}", []any{account, window.after, window.through}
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
	teams, err := accessRows(ctx, db, d.gql(`query { workspace_teams(where: {account_id: {eq: $v1}}, order_by: [{col: "team_id", dir: asc}]) { team_id name description archived } }`),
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
	where, args := memberRange(window, account)
	grants, err := accessRows(ctx, db, d.gql(`query { workspace_team_grants(
    as: g,
    join: [{table: workspace_members, as: m, kind: inner, on: {m: {id: {eq: {col: "g.membership_id"}}, account_id: {eq: {col: "g.account_id"}}}}}],
    where: {g: {account_id: {eq: $v1}}, m: {active: {eq: 1}`+where+`}}
  ) { team_id(from: g) membership_id(from: g) can_review(from: g) can_publish(from: g) } }`),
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
	rows, err := accessRows(ctx, db, d.gql(`query { workspace_team_topics(
    where: {account_id: {eq: $v1}},
    order_by: [{col: "team_id", dir: asc}, {col: "position", dir: asc}]
  ) { team_id topic } }`), scanAccessPair, account)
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
	err := d.gql(`query { workspace_members(
    as: m,
    join: [{table: workspace_access, as: p, kind: left, on: {p: {account_id: {eq: {col: "m.account_id"}}}}},
    {table: workspace_label_assignments, as: a, kind: left, on: {a: {account_id: {eq: {col: "m.account_id"}}, membership_id: {eq: {col: "m.id"}}}}},
    {table: workspace_labels, as: l, kind: left, on: {l: {account_id: {eq: {col: "a.account_id"}}, label_id: {eq: {col: "a.label_id"}}}, exists: {table: workspace_label_roles, as: r,
    where: {r: {account_id: {eq: {col: "l.account_id"}}, role_name: {eq: {col: "l.role_name"}}}}}}}],
    where: {m: {id: {eq: $v1}, account_id: {eq: $v2}, active: {eq: 1}, role: {eq: $v3}}}
  ) { value0(expr: {coalesce: [{col: "p.version"}, "0"]}) value1(expr: {coalesce: [{col: "l.label_id"}, ""]}) value2(expr: {coalesce: [{col: "l.role_name"}, ""]}) } }`).Row(ctx, db, member.MembershipID, member.ID, member.Role).
		Scan(&h.version, &label, &role)
	return h, label, role, err
}

func (d *workspaceDirectory) memberSources(ctx context.Context, member workspaceMembership, label string) (map[string]bool, error) {
	if label == "" {
		return map[string]bool{}, nil
	}
	rows, err := accessRows(ctx, d.db, d.gql(`query { workspace_label_sources(
    as: l,
    join: [{table: workspace_account_sources, as: g, kind: inner, on: {g: {account_id: {eq: {col: "l.account_id"}}, source_name: {eq: {col: "l.source_name"}}}}}],
    where: {l: {account_id: {eq: $v1}, label_id: {eq: $v2}}}
  ) { source_name(from: l) value1(expr: {case: {when: {l: {can_write: {eq: 1}}, g: {can_write: {eq: 1}}}, then: 1, else: 0}}) } }`), scanAccountSource, member.ID, label)
	if err != nil {
		return nil, err
	}
	return sourceMap(rows), nil
}

func (d *workspaceDirectory) callerTeams(ctx context.Context, member workspaceMembership) ([]workspaceTeam, error) {
	teams, err := accessRows(ctx, d.db, d.gql(`query { workspace_teams(
    as: t,
    join: [{table: workspace_team_grants, as: g, kind: left, on: {g: {account_id: {eq: {col: "t.account_id"}}, team_id: {eq: {col: "t.team_id"}}, membership_id: {eq: $v1}}}}],
    where: {t: {account_id: {eq: $v2}, archived: {eq: 0}}},
    order_by: [{col: "t.team_id", dir: asc}]
  ) { team_id(from: t) name(from: t) value2(expr: {case: {when: {g: {membership_id: {is_null: true}}}, then: 0, else: 1}}) value3(expr: {coalesce: [{col: "g.can_review"}, 0]}) value4(expr: {coalesce: [{col: "g.can_publish"}, 0]}) value5(expr: {case: {when: {exists: {table: workspace_team_grants, as: r, join: [{table: workspace_members, as: m, kind: inner, on: {m: {id: {eq: {col: "r.membership_id"}}, active: {eq: 1}}}}], where: {r: {account_id: {eq: {col: "t.account_id"}}, team_id: {eq: {col: "t.team_id"}}, can_review: {eq: 1}}}}}, then: 1, else: 0}}) value6(expr: {case: {when: {exists: {table: workspace_team_grants, as: r, join: [{table: workspace_members, as: m, kind: inner, on: {m: {id: {eq: {col: "r.membership_id"}}, active: {eq: 1}}}}], where: {r: {account_id: {eq: {col: "t.account_id"}}, team_id: {eq: {col: "t.team_id"}}, can_publish: {eq: 1}}}}}, then: 1, else: 0}}) } }`), func(row *sql.Rows) (workspaceTeam, error) {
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
	topics, err := d.accountTopics(ctx, d.db, member.ID)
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
	err := d.gql(`query { workspace_team_grants(
    as: g,
    join: [{table: workspace_members, as: m, kind: inner, on: {m: {id: {eq: {col: "g.membership_id"}}, account_id: {eq: {col: "g.account_id"}}, active: {eq: 1}}}},
    {table: workspace_teams, as: t, kind: inner, on: {t: {account_id: {eq: {col: "g.account_id"}}, team_id: {eq: {col: "g.team_id"}}, archived: {eq: 0}}}}],
    where: {g: {account_id: {eq: $v1}, membership_id: {eq: $v2}, team_id: {eq: $v3}}}
  ) { can_review(from: g) } }`).Row(ctx, d.db, aid, mid, team).Scan(&reviewed)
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
	grants, err := accessRows(ctx, db, d.gql(`query { workspace_account_sources(where: {account_id: {eq: $v1}}) { source_name can_write } }`), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	p.LabelRoles, err = accessRows(ctx, db, d.gql(`query { workspace_label_roles(where: {account_id: {eq: $v1}}, order_by: [{col: "role_name", dir: asc}]) { role_name } }`), scanAccessText, account)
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
		err := d.gql(`query { workspace_labels(where: {account_id: {eq: $v1}, label_id: {eq: $v2}}) { name description role_name } }`).Row(ctx, db, account, edit.ID).
			Scan(&l.Name, &l.Description, &l.Role)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return p, err
		}
		rows, err := accessRows(ctx, db, d.gql(`query { workspace_label_sources(where: {account_id: {eq: $v1}, label_id: {eq: $v2}}) { source_name can_write } }`), scanAccountSource, account, l.ID)
		if err != nil {
			return p, err
		}
		l.Sources = sourceMap(rows)
		p.Labels = append(p.Labels, l)
	}
	return p, nil
}
