package serv

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

const workspaceAccessTable = "workspace_access"

var workspaceAccessTables = []struct{ key, name, columns string }{
	{"access", workspaceAccessTable, "account_id BIGINT PRIMARY KEY REFERENCES {accounts}(id), version VARCHAR(40) NOT NULL, restricted INTEGER NOT NULL, capped INTEGER NOT NULL"},
	{"accountSources", "workspace_account_sources", "account_id BIGINT NOT NULL REFERENCES {accounts}(id), source_name VARCHAR(191) NOT NULL, can_write INTEGER NOT NULL, PRIMARY KEY(account_id,source_name)"},
	{"labelRoles", "workspace_label_roles", "account_id BIGINT NOT NULL REFERENCES {accounts}(id), role_name VARCHAR(191) NOT NULL, PRIMARY KEY(account_id,role_name)"},
	{"labels", "workspace_labels", "account_id BIGINT NOT NULL REFERENCES {accounts}(id), label_id VARCHAR(48) NOT NULL, name VARCHAR(120) NOT NULL, description TEXT NOT NULL, role_name VARCHAR(191) NOT NULL, PRIMARY KEY(account_id,label_id)"},
	{"defaultLabel", "workspace_default_labels", "account_id BIGINT PRIMARY KEY REFERENCES {accounts}(id), label_id VARCHAR(48) NOT NULL, FOREIGN KEY(account_id,label_id) REFERENCES {labels}(account_id,label_id) ON DELETE CASCADE"},
	{"labelSources", "workspace_label_sources", "account_id BIGINT NOT NULL, label_id VARCHAR(48) NOT NULL, source_name VARCHAR(191) NOT NULL, can_write INTEGER NOT NULL, PRIMARY KEY(account_id,label_id,source_name), FOREIGN KEY(account_id,label_id) REFERENCES {labels}(account_id,label_id) ON DELETE CASCADE"},
	{"assign", "workspace_label_assignments", "account_id BIGINT NOT NULL, membership_id BIGINT NOT NULL, label_id VARCHAR(48) NOT NULL, PRIMARY KEY(account_id,membership_id), FOREIGN KEY(account_id,membership_id) REFERENCES {members}(account_id,id), FOREIGN KEY(account_id,label_id) REFERENCES {labels}(account_id,label_id) ON DELETE CASCADE"},
	{"skillAudiences", "workspace_skill_audiences", "account_id BIGINT NOT NULL REFERENCES {accounts}(id), label_id VARCHAR(48) NOT NULL, skill_id VARCHAR(191) NOT NULL, revision BIGINT NOT NULL, PRIMARY KEY(account_id,label_id,skill_id)"},
	{"teams", "workspace_teams", "account_id BIGINT NOT NULL REFERENCES {accounts}(id), team_id VARCHAR(48) NOT NULL, name VARCHAR(120) NOT NULL, description TEXT NOT NULL, archived INTEGER NOT NULL, PRIMARY KEY(account_id,team_id)"},
	{"teamTopics", "workspace_team_topics", "account_id BIGINT NOT NULL, team_id VARCHAR(48) NOT NULL, position INTEGER NOT NULL, topic VARCHAR(160) NOT NULL, PRIMARY KEY(account_id,team_id,position), FOREIGN KEY(account_id,team_id) REFERENCES {teams}(account_id,team_id)"},
	{"teamGrants", "workspace_team_grants", "account_id BIGINT NOT NULL, team_id VARCHAR(48) NOT NULL, membership_id BIGINT NOT NULL, can_review INTEGER NOT NULL, can_publish INTEGER NOT NULL, PRIMARY KEY(account_id,team_id,membership_id), FOREIGN KEY(account_id,team_id) REFERENCES {teams}(account_id,team_id), FOREIGN KEY(account_id,membership_id) REFERENCES {members}(account_id,id)"},
	{"invites", "workspace_invites", "id VARCHAR(32) PRIMARY KEY, account_id BIGINT NOT NULL REFERENCES {accounts}(id), email VARCHAR(254) NOT NULL, token_hash VARCHAR(64) NOT NULL UNIQUE, issuer_membership_id BIGINT NOT NULL, expires_at BIGINT NOT NULL, data TEXT NOT NULL, UNIQUE(account_id,email)"},
	{"accessAudit", "workspace_access_events", "id {serial}, account_id BIGINT NOT NULL REFERENCES {accounts}(id), version VARCHAR(40) NOT NULL, user_id BIGINT, membership_id BIGINT, action VARCHAR(48) NOT NULL, comment TEXT NOT NULL, change_count INTEGER NOT NULL, created_at VARCHAR(40) NOT NULL"},
	{"auditChanges", "workspace_access_event_changes", "event_id BIGINT NOT NULL REFERENCES {accessAudit}(id), position INTEGER NOT NULL, resource VARCHAR(48) NOT NULL, resource_key VARCHAR(384) NOT NULL, before_value TEXT NOT NULL, after_value TEXT NOT NULL, PRIMARY KEY(event_id,position)"},
}

func (d *workspaceDirectory) initAccessTables(ctx context.Context, serial string) error {
	if err := d.ensureAccessIndex(ctx, workspaceMembers, "idx_workspace_members_account_id", "UNIQUE ", "account_id,id"); err != nil {
		return err
	}
	for _, table := range workspaceAccessTables {
		if _, err := d.db.ExecContext(ctx, d.bind("CREATE TABLE IF NOT EXISTS {"+table.key+"} ("+strings.ReplaceAll(table.columns, "{serial}", serial)+")")); err != nil {
			return err
		}
	}
	if err := d.ensureAccessIndex(ctx, "workspace_access_events", "idx_workspace_events_account", "", "account_id,id"); err != nil {
		return err
	}
	if err := d.ensureAccessIndex(ctx, "workspace_skill_audiences", "idx_workspace_skill_audiences_skill", "", "skill_id"); err != nil {
		return err
	}
	return d.ensureAccessIndex(ctx, "workspace_invites", "idx_workspace_invites_email", "", "email,expires_at")
}

func (d *workspaceDirectory) ensureAccessIndex(ctx context.Context, table, name, unique, columns string) error {
	clause := " IF NOT EXISTS"
	if d.dbType == "mysql" || d.dbType == "mariadb" {
		rows, err := d.db.QueryContext(ctx, "SHOW INDEX FROM "+d.table(table)+" WHERE Key_name = '"+name+"'")
		if err != nil {
			return err
		}
		exists := rows.Next()
		if err := rows.Close(); err != nil {
			return err
		}
		if exists {
			return nil
		}
		clause = ""
	}
	_, err := d.db.ExecContext(ctx, "CREATE "+unique+"INDEX"+clause+" "+quoteStoreIdent(d.dbType, name)+" ON "+d.table(table)+" ("+columns+")")
	return err
}

type accessQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func accessRows[T any](ctx context.Context, db accessQueryer, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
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
	err := db.QueryRowContext(ctx, d.bind(`SELECT version FROM {access} WHERE account_id=?`), account).Scan(&h.version)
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
	if err := db.QueryRowContext(ctx, d.bind(`SELECT COALESCE(description,'') FROM {accounts} WHERE id=?`), account).Scan(&p.Description); err != nil {
		return p, err
	}
	if h.version == "0" {
		return p, nil
	}
	grants, err := accessRows(ctx, db, d.bind(`SELECT source_name,can_write FROM {accountSources} WHERE account_id=?`), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	if err := db.QueryRowContext(ctx, d.bind(`SELECT label_id FROM {defaultLabel} WHERE account_id=?`), account).Scan(&p.DefaultLabel); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return p, err
	}
	p.LabelRoles, err = accessRows(ctx, db, d.bind(`SELECT role_name FROM {labelRoles} WHERE account_id=? ORDER BY role_name`), scanAccessText, account)
	if err != nil {
		return p, err
	}
	p.Labels, err = accessRows(ctx, db, d.bind(`SELECT label_id,name,description,role_name FROM {labels} WHERE account_id=? ORDER BY label_id`), func(row *sql.Rows) (workspaceAccessLabel, error) {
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
	labelSources, err := accessRows(ctx, db, d.bind(`SELECT label_id,source_name,can_write FROM {labelSources} WHERE account_id=?`), func(row *sql.Rows) (workspaceSourceRow, error) {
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
	assignments, err := accessRows(ctx, db, d.bind(`SELECT a.membership_id,a.label_id FROM {assign} a
   JOIN {members} m ON m.id=a.membership_id AND m.account_id=a.account_id WHERE a.account_id=? AND m.active=1`+where), scanAccessPair, args...)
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
	return " AND m.user_id>? AND m.user_id<=?", []any{account, window.after, window.through}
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
	teams, err := accessRows(ctx, db, d.bind(`SELECT team_id,name,description,archived FROM {teams} WHERE account_id=? ORDER BY team_id`),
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
	grants, err := accessRows(ctx, db, d.bind(`SELECT g.team_id,g.membership_id,g.can_review,g.can_publish FROM {teamGrants} g
		JOIN {members} m ON m.id=g.membership_id AND m.account_id=g.account_id WHERE g.account_id=? AND m.active=1`+where),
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
	rows, err := accessRows(ctx, db, d.bind(`SELECT team_id,topic FROM {teamTopics} WHERE account_id=? ORDER BY team_id,position`), scanAccessPair, account)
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
	err := db.QueryRowContext(ctx, d.bind(`SELECT COALESCE(p.version,'0'),
		COALESCE(l.label_id,''),COALESCE(l.role_name,'')
		FROM {members} m LEFT JOIN {access} p ON p.account_id=m.account_id
		LEFT JOIN {assign} a ON a.account_id=m.account_id AND a.membership_id=m.id
		LEFT JOIN {labels} l ON l.account_id=a.account_id AND l.label_id=a.label_id AND EXISTS
			(SELECT 1 FROM {labelRoles} r WHERE r.account_id=l.account_id AND r.role_name=l.role_name)
		WHERE m.id=? AND m.account_id=? AND m.active=1 AND m.role=?`), member.MembershipID, member.ID, member.Role).
		Scan(&h.version, &label, &role)
	return h, label, role, err
}

func (d *workspaceDirectory) memberSources(ctx context.Context, member workspaceMembership, label string) (map[string]bool, error) {
	if label == "" {
		return map[string]bool{}, nil
	}
	rows, err := accessRows(ctx, d.db, d.bind(`SELECT l.source_name, CASE WHEN l.can_write=1 AND g.can_write=1 THEN 1 ELSE 0 END
		FROM {labelSources} l JOIN {accountSources} g ON g.account_id=l.account_id AND g.source_name=l.source_name
		WHERE l.account_id=? AND l.label_id=?`), scanAccountSource, member.ID, label)
	if err != nil {
		return nil, err
	}
	return sourceMap(rows), nil
}

func (d *workspaceDirectory) callerTeams(ctx context.Context, member workspaceMembership) ([]workspaceTeam, error) {
	teams, err := accessRows(ctx, d.db, d.bind(`SELECT t.team_id,t.name,
		CASE WHEN g.membership_id IS NULL THEN 0 ELSE 1 END, COALESCE(g.can_review,0), COALESCE(g.can_publish,0),
		CASE WHEN EXISTS (SELECT 1 FROM {teamGrants} r JOIN {members} m ON m.id=r.membership_id AND m.active=1
			WHERE r.account_id=t.account_id AND r.team_id=t.team_id AND r.can_review=1) THEN 1 ELSE 0 END,
		CASE WHEN EXISTS (SELECT 1 FROM {teamGrants} r JOIN {members} m ON m.id=r.membership_id AND m.active=1
			WHERE r.account_id=t.account_id AND r.team_id=t.team_id AND r.can_publish=1) THEN 1 ELSE 0 END
		FROM {teams} t LEFT JOIN {teamGrants} g ON g.account_id=t.account_id AND g.team_id=t.team_id AND g.membership_id=?
		WHERE t.account_id=? AND t.archived=0 ORDER BY t.team_id`), func(row *sql.Rows) (workspaceTeam, error) {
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
	err := d.db.QueryRowContext(ctx, d.bind(`SELECT g.can_review FROM {teamGrants} g
		JOIN {members} m ON m.id=g.membership_id AND m.account_id=g.account_id AND m.active=1
		JOIN {teams} t ON t.account_id=g.account_id AND t.team_id=g.team_id AND t.archived=0
		WHERE g.account_id=? AND g.membership_id=? AND g.team_id=?`), aid, mid, team).Scan(&reviewed)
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
	grants, err := accessRows(ctx, db, d.bind(`SELECT source_name,can_write FROM {accountSources} WHERE account_id=?`), scanAccountSource, account)
	if err != nil {
		return p, err
	}
	p.SourceCeiling = sourceMap(grants)
	p.LabelRoles, err = accessRows(ctx, db, d.bind(`SELECT role_name FROM {labelRoles} WHERE account_id=? ORDER BY role_name`), scanAccessText, account)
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
		err := db.QueryRowContext(ctx, d.bind(`SELECT name, description, role_name FROM {labels} WHERE account_id=? AND label_id=?`), account, edit.ID).
			Scan(&l.Name, &l.Description, &l.Role)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return p, err
		}
		rows, err := accessRows(ctx, db, d.bind(`SELECT source_name,can_write FROM {labelSources} WHERE account_id=? AND label_id=?`), scanAccountSource, account, l.ID)
		if err != nil {
			return p, err
		}
		l.Sources = sourceMap(rows)
		p.Labels = append(p.Labels, l)
	}
	return p, nil
}
