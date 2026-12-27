package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

type accessChange struct {
	Resource string         `json:"resource"`
	Key      string         `json:"key"`
	Before   map[string]any `json:"before,omitempty"`
	After    map[string]any `json:"after,omitempty"`
}

type accessAuditActor struct {
	userID, membershipID int64
	comment              string
}

type accessRecord struct {
	key    []any
	fields []any
}

type accessRecords struct {
	table, resource string
	keys, columns   []string
	rows            map[string]accessRecord
}

func accessSection(table, resource, keys, columns string) accessRecords {
	var names []string
	if columns != "" {
		names = strings.Split(columns, ",")
	}
	return accessRecords{table, resource, strings.Split(keys, ","), names, map[string]accessRecord{}}
}

func (s accessRecords) add(keys []any, fields ...any) {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprint(k)
	}
	s.rows[strings.Join(parts, "/")] = accessRecord{keys, fields}
}

func workspaceAccessRecords(p workspacePolicy) []accessRecords {
	grants := accessSection("accountSources", "account_source", "source_name", "can_write")
	roles := accessSection("labelRoles", "delegated_role", "role_name", "")
	labels := accessSection("labels", "label", "label_id", "name,description,role_name")
	sources := accessSection("labelSources", "label_source", "label_id,source_name", "can_write")
	assign := accessSection("assign", "label_assignment", "membership_id", "label_id")
	teams := accessSection("teams", "team", "team_id", "name,description,archived")
	topics := accessSection("teamTopics", "review_topic", "team_id,position", "topic")
	members := accessSection("teamGrants", "team_member", "team_id,membership_id", "can_review,can_publish")
	for source, write := range p.SourceCeiling {
		grants.add([]any{source}, bit(write))
	}
	for _, role := range p.LabelRoles {
		roles.add([]any{role})
	}
	for _, l := range p.Labels {
		labels.add([]any{l.ID}, l.Name, l.Description, l.Role)
		for name, write := range l.Sources {
			sources.add([]any{l.ID, name}, bit(write))
		}
	}
	for id, label := range p.Assignments {
		member, _ := positiveWorkspaceID(id)
		assign.add([]any{member}, label)
	}
	for _, t := range p.Teams {
		teams.add([]any{t.ID}, t.Name, t.Description, bit(t.Archived))
		for i, topic := range t.Subjects {
			topics.add([]any{t.ID, i}, topic)
		}
		for id, rights := range t.Members {
			member, _ := positiveWorkspaceID(id)
			members.add([]any{t.ID, member}, bit(rights.Review), bit(rights.Publish))
		}
	}
	return []accessRecords{grants, roles, labels, sources, assign, teams, topics, members}
}

func (s accessRecords) where() string {
	return "account_id=? AND " + strings.Join(s.keys, "=? AND ") + "=?"
}

func (s accessRecords) describe(v accessRecord) map[string]any {
	out := make(map[string]any, len(s.keys)+len(s.columns))
	for i, name := range s.keys {
		value := v.key[i]
		if id, ok := value.(int64); ok {
			value = strconv.FormatInt(id, 10)
		}
		out[name] = value
	}
	for i, name := range s.columns {
		value := v.fields[i]
		if strings.HasPrefix(name, "can_") || name == "archived" {
			value = value == 1
		}
		out[name] = value
	}
	return out
}

func (d *workspaceDirectory) writeAccessRows(ctx context.Context, tx *sql.Tx, account int64, previous, next workspacePolicy) error {
	_, err := d.diffAccessRows(ctx, tx, account, previous, next)
	return err
}

func (d *workspaceDirectory) diffAccessRows(ctx context.Context, tx *sql.Tx, account int64, previous, next workspacePolicy) ([]accessChange, error) {
	old, current := workspaceAccessRecords(previous), workspaceAccessRecords(next)
	changes := []accessChange{}
	if previous.DefaultLabel != next.DefaultLabel {
		if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {defaultLabel} WHERE account_id=?`), account); err != nil {
			return nil, err
		}
	}
	for i := len(old) - 1; i >= 0; i-- {
		s := old[i]
		for _, key := range slices.Sorted(maps.Keys(s.rows)) {
			record := s.rows[key]
			if _, keep := current[i].rows[key]; keep {
				continue
			}
			if s.table == "labels" {
				if _, err := tx.ExecContext(ctx, d.bind(`DELETE FROM {skillAudiences} WHERE account_id=? AND label_id=?`), account, record.key[0]); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx, d.bind("DELETE FROM {"+s.table+"} WHERE "+s.where()), append([]any{account}, record.key...)...); err != nil {
				return nil, err
			}
			changes = append(changes, accessChange{Resource: s.resource, Key: key, Before: s.describe(record)})
		}
	}
	for i, s := range current {
		for _, key := range slices.Sorted(maps.Keys(s.rows)) {
			next := s.rows[key]
			prev, exists := old[i].rows[key]
			if exists && slices.Equal(prev.fields, next.fields) {
				continue
			}
			columns := append(append([]string{"account_id"}, s.keys...), s.columns...)
			args := append(append([]any{account}, next.key...), next.fields...)
			query := "INSERT INTO {" + s.table + "}(" + strings.Join(columns, ",") + ") VALUES (" + strings.Repeat("?,", len(columns)-1) + "?)"
			if err := d.insertOnce(ctx, tx, query, strings.Join(columns[:len(s.keys)+1], ","), args...); err != nil {
				return nil, err
			}
			change := accessChange{Resource: s.resource, Key: key, After: s.describe(next)}
			if exists {
				change.Before = s.describe(prev)
				set := strings.Join(s.columns, "=?,") + "=?"
				args := append(append(slices.Clone(next.fields), account), next.key...)
				if _, err := tx.ExecContext(ctx, d.bind("UPDATE {"+s.table+"} SET "+set+" WHERE "+s.where()), args...); err != nil {
					return nil, err
				}
			}
			changes = append(changes, change)
		}
	}
	if previous.Description != next.Description {
		if _, err := tx.ExecContext(ctx, d.bind(`UPDATE {accounts} SET description=? WHERE id=?`), next.Description, account); err != nil {
			return nil, err
		}
		changes = append(changes, accessChange{Resource: "account", Before: map[string]any{"description": previous.Description}, After: map[string]any{"description": next.Description}})
	}
	if previous.DefaultLabel != next.DefaultLabel {
		if next.DefaultLabel != "" {
			if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {defaultLabel}(account_id,label_id) VALUES (?,?)`), account, next.DefaultLabel); err != nil {
				return nil, err
			}
		}
		changes = append(changes, accessChange{Resource: "default_label", Before: map[string]any{"label_id": previous.DefaultLabel}, After: map[string]any{"label_id": next.DefaultLabel}})
	}
	return changes, d.setAccessHeader(ctx, tx, account, next.Version)
}

func (d *workspaceDirectory) setAccessHeader(ctx context.Context, tx *sql.Tx, account int64, version string) error {
	if err := d.insertOnce(ctx, tx, `INSERT INTO {access}(account_id,version,restricted,capped) VALUES (?,?,1,1)`, "account_id", account, version); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, d.bind(`UPDATE {access} SET version=?, restricted=1, capped=1 WHERE account_id=?`), version, account)
	return err
}

func (d *workspaceDirectory) appendAccessAudit(ctx context.Context, tx *sql.Tx, account int64, version, action string, actor accessAuditActor, changes []accessChange) error {
	query := `INSERT INTO {accessAudit}(account_id,version,user_id,membership_id,action,comment,change_count,created_at) VALUES (?,?,?,?,?,?,?,?)`
	args := []any{account, version, nullableAccessID(actor.userID), nullableAccessID(actor.membershipID), action, actor.comment, len(changes), storeNow()}
	var event int64
	if d.dbType == "mysql" || d.dbType == "mariadb" {
		result, err := tx.ExecContext(ctx, d.bind(query), args...)
		if err != nil {
			return err
		}
		event, err = result.LastInsertId()
		if err != nil {
			return err
		}
	} else if err := tx.QueryRowContext(ctx, d.bind(query+" RETURNING id"), args...).Scan(&event); err != nil {
		return err
	}
	const batchSize = 128
	for start := 0; start < len(changes); start += batchSize {
		last := min(start+batchSize, len(changes))
		args := make([]any, 0, (last-start)*6)
		for position, change := range changes[start:last] {
			args = append(args, event, start+position, change.Resource, change.Key, mustMarshalString(change.Before), mustMarshalString(change.After))
		}
		values := strings.Repeat("(?,?,?,?,?,?),", last-start)
		if _, err := tx.ExecContext(ctx, d.bind(`INSERT INTO {auditChanges}(event_id,position,resource,resource_key,before_value,after_value) VALUES `+strings.TrimSuffix(values, ",")), args...); err != nil {
			return err
		}
	}

	return nil
}

type workspaceAccessEvent struct {
	ID           int64  `json:"id,string"`
	Version      string `json:"version"`
	UserID       string `json:"user_id,omitempty"`
	MembershipID string `json:"membership_id,omitempty"`
	Action       string `json:"action"`
	Comment      string `json:"comment"`
	ChangeCount  int    `json:"change_count"`
	CreatedAt    string `json:"created_at"`
}

func (d *workspaceDirectory) accessHistory(ctx context.Context, account, before int64, limit int) ([]workspaceAccessEvent, error) {
	where := "account_id=?"
	args := []any{account}
	if before != 0 {
		where += " AND id<?"
		args = append(args, before)
	}
	return accessRows(ctx, d.db, d.bind(`SELECT id,version,user_id,membership_id,action,comment,change_count,created_at
		FROM {accessAudit} WHERE `+where+` ORDER BY id DESC LIMIT ?`), func(row *sql.Rows) (workspaceAccessEvent, error) {
		var event workspaceAccessEvent
		var user, member sql.NullInt64
		err := row.Scan(&event.ID, &event.Version, &user, &member, &event.Action, &event.Comment, &event.ChangeCount, &event.CreatedAt)
		event.UserID, event.MembershipID = scanAccessID(user), scanAccessID(member)
		return event, err
	}, append(args, limit)...)
}

func (d *workspaceDirectory) accessChanges(ctx context.Context, account, event, start int64, limit int) ([]accessChange, error) {
	var exists int
	if err := d.db.QueryRowContext(ctx, d.bind(`SELECT 1 FROM {accessAudit} WHERE account_id=? AND id=?`), account, event).Scan(&exists); err != nil {
		return nil, err
	}
	return accessRows(ctx, d.db, d.bind(`SELECT resource,resource_key,before_value,after_value FROM {auditChanges}
  WHERE event_id=? AND position>=? ORDER BY position LIMIT ?`), func(row *sql.Rows) (accessChange, error) {
		var c accessChange
		var before, after string
		if err := row.Scan(&c.Resource, &c.Key, &before, &after); err != nil {
			return c, err
		}
		if err := json.Unmarshal([]byte(before), &c.Before); err != nil {
			return c, err
		}
		err := json.Unmarshal([]byte(after), &c.After)
		return c, err
	}, event, start, limit)
}
