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

	"github.com/dosco/graphjin/core/v4/gql"
)

type accessChange struct {
	InviteStatus string         `json:"invite_status,omitempty"`
	Resource     string         `json:"resource"`
	Key          string         `json:"key"`
	Before       map[string]any `json:"before,omitempty"`
	After        map[string]any `json:"after,omitempty"`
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
	*accessSection
	rows map[string]accessRecord
}

func (section *accessSection) records() accessRecords {
	return accessRecords{section, make(map[string]accessRecord)}
}

func (s accessRecords) add(keys []any, fields ...any) {
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprint(k)
	}
	s.rows[strings.Join(parts, "/")] = accessRecord{keys, fields}
}

func workspaceAccessRecords(p workspacePolicy) []accessRecords {
	grants := colWSAccountSourcesSection.records()
	roles := colWSLabelRolesSection.records()
	labels := colWSLabelsSection.records()
	sources := colWSLabelSourcesSection.records()
	assign := colWSLabelAssignmentsSection.records()
	teams := colWSTeamsSection.records()
	topics := colWSTeamTopicsSection.records()
	members := colWSTeamGrantsSection.records()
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
		if _, err := d.statement(wsDeleteDefaultLabel).Exec(ctx, tx, account); err != nil {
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
			if s.accessSection == colWSLabelsSection {
				if _, err := d.statement(wsDeleteLabelAudiences).Exec(ctx, tx, account, record.key[0]); err != nil {
					return nil, err
				}
			}
			if _, err := d.statement(s.remove).Exec(ctx, tx, append([]any{account}, record.key...)...); err != nil {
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
			args := append(append([]any{account}, next.key...), next.fields...)
			if _, err := d.statement(s.insert).Exec(ctx, tx, args...); err != nil {
				return nil, err
			}
			change := accessChange{Resource: s.resource, Key: key, After: s.describe(next)}
			if exists {
				change.Before = s.describe(prev)
				args := append(append(slices.Clone(next.fields), account), next.key...)
				if _, err := d.statement(s.update).Exec(ctx, tx, args...); err != nil {
					return nil, err
				}
			}
			changes = append(changes, change)
		}
	}
	if previous.Description != next.Description {
		if _, err := d.statement(wsUpdateDescription).Exec(ctx, tx, next.Description, account); err != nil {
			return nil, err
		}
		changes = append(changes, accessChange{Resource: "account", Before: map[string]any{"description": previous.Description}, After: map[string]any{"description": next.Description}})
	}
	if previous.DefaultLabel != next.DefaultLabel {
		if next.DefaultLabel != "" {
			if _, err := d.statement(wsInsertDefaultLabel).Exec(ctx, tx, account, next.DefaultLabel); err != nil {
				return nil, err
			}
		}
		changes = append(changes, accessChange{Resource: "default_label", Before: map[string]any{"label_id": previous.DefaultLabel}, After: map[string]any{"label_id": next.DefaultLabel}})
	}
	return changes, d.setAccessHeader(ctx, tx, account, next.Version)
}

func (d *workspaceDirectory) setAccessHeader(ctx context.Context, tx *sql.Tx, account int64, version string) error {
	if _, err := d.statement(wsInsertAccess).Exec(ctx, tx, account, version); err != nil {
		return err
	}
	_, err := d.statement(wsUpdateAccess).Exec(ctx, tx, version, account)
	return err
}

func (d *workspaceDirectory) appendAccessAudit(ctx context.Context, tx *sql.Tx, account int64, version, action string, actor accessAuditActor, changes []accessChange) error {
	args := []any{account, version, nullableAccessID(actor.userID), nullableAccessID(actor.membershipID), action, actor.comment, len(changes), storeNow()}
	var event int64
	if d.dbType == "mysql" || d.dbType == "mariadb" {
		result, err := d.statement(wsAuditExec).Exec(ctx, tx, args...)
		if err != nil {
			return err
		}
		event, err = result.LastInsertId()
		if err != nil {
			return err
		}
	} else if err := d.statement(wsAuditReturning).Row(ctx, tx, args...).Scan(&event); err != nil {
		return err
	}
	const batchSize = 128
	for start := 0; start < len(changes); start += batchSize {
		last := min(start+batchSize, len(changes))
		args := make([]any, 0, (last-start)*6)
		for position, change := range changes[start:last] {
			args = append(args, event, start+position, change.Resource, change.Key, mustMarshalString(change.Before), mustMarshalString(change.After))
		}
		c := colWSAccessEventChanges
		doc, err := gql.Rows(c).InsertBatch(last-start, c.EventID, c.Position, c.Resource, c.ResourceKey, c.BeforeValue, c.AfterValue).Build()
		if err != nil {
			return err
		}
		if _, err := d.statement(doc).Exec(ctx, tx, args...); err != nil {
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

func (d *workspaceDirectory) accessHistory(ctx context.Context, account, before int64, limit int, invitesOnly ...bool) ([]workspaceAccessEvent, error) {
	doc := wsHistoryFirst
	args := []any{account}
	if before != 0 {
		doc = wsHistoryBefore
		args = append(args, before)
	}
	if len(invitesOnly) > 0 && invitesOnly[0] {
		doc = wsInviteHistoryFirst
		if before != 0 {
			doc = wsInviteHistoryBefore
		}
	}
	return accessRows(ctx, d.db, d.statement(doc), func(row *sql.Rows) (workspaceAccessEvent, error) {
		var event workspaceAccessEvent
		var user, member sql.NullInt64
		err := row.Scan(&event.ID, &event.Version, &user, &member, &event.Action, &event.Comment, &event.ChangeCount, &event.CreatedAt)
		event.UserID, event.MembershipID = scanAccessID(user), scanAccessID(member)
		return event, err
	}, append(args, limit)...)
}

func (d *workspaceDirectory) accessChanges(ctx context.Context, account, event, start int64, limit int) ([]accessChange, error) {
	var exists int
	if err := d.statement(wsAuditExists).Row(ctx, d.db, account, event).Scan(&exists); err != nil {
		return nil, err
	}
	return accessRows(ctx, d.db, d.statement(wsAuditChanges), func(row *sql.Rows) (accessChange, error) {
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
