package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// Wide-column drivers atomically replace the revision and its history in
// the same row. Values cross this boundary as JSON to preserve numeric
// precision and distinguish SQL/CQL null from an empty string.
type revisionRowConn interface {
	ReadRevisionRow(context.Context, string, string, map[string]string, []string) ([]byte, error)
	ApplyRevisionRow(context.Context, string, string, map[string]string, map[string]string, map[string]string, string, string) (bool, error)
}

const rowHistoryColumn = "_gj_revision_history"

type rowRevisionEntry struct {
	Shape    string                     `json:"shape"`
	Previous string                     `json:"previous"`
	Undo     string                     `json:"undo,omitempty"`
	Actor    any                        `json:"actor,omitempty"`
	Role     string                     `json:"role"`
	Scope    string                     `json:"scope,omitempty"`
	At       time.Time                  `json:"at"`
	Before   map[string]json.RawMessage `json:"before,omitempty"`
	After    map[string]json.RawMessage `json:"after,omitempty"`
}

func wideRevisionDB(kind string) bool { return kind == "cassandra" || kind == "clickhouse" }

func (s *gstate) rowRevisionValue(ctx context.Context, name string) (json.RawMessage, error) {
	if canonical, trusted := s.nanoTrustedVarName(name); trusted {
		var value any
		switch canonical {
		case "user_id":
			value = ctx.Value(UserIDKey)
		case "user_role":
			value = ctx.Value(UserRoleKey)
		default:
			value, _ = identityContextVar(ctx, canonical)
		}
		if !identityValuePresent(value) {
			return nil, fmt.Errorf("missing identity variable %s", name)
		}
		return json.Marshal(value)
	}
	raw := s.vmap[name]
	if len(raw) == 0 {
		return nil, fmt.Errorf("missing variable %s", name)
	}
	return raw, nil
}

func (s *gstate) rowRevisionFilter(ctx context.Context, ex *qcode.Exp, into map[string]string) error {
	return s.rowEqualityFilter(ctx, ex, s.qcode().Mutates[0].Ti.Name, into)
}

func (s *gstate) rowEqualityFilter(ctx context.Context, ex *qcode.Exp, table string, into map[string]string) error {
	if ex == nil {
		return errors.New("revision requires a row predicate")
	}
	if ex.Op == qcode.OpAnd {
		for _, child := range ex.Children {
			if err := s.rowEqualityFilter(ctx, child, table, into); err != nil {
				return err
			}
		}
		return nil
	}
	name := ex.Left.Col.Name
	if ex.Op != qcode.OpEquals || !revisionIdentifier.MatchString(name) || ex.Left.Col.Table != table || len(ex.Left.Path) != 0 || len(ex.Joins) != 0 || ex.CastType != "" {
		return errors.New("wide-column revision predicates must compare scalar columns of the target row for equality")
	}
	var raw json.RawMessage
	var err error
	switch ex.Right.ValType {
	case qcode.ValVar:
		raw, err = s.rowRevisionValue(ctx, ex.Right.Val)
	case qcode.ValStr:
		raw, err = json.Marshal(ex.Right.Val)
	case qcode.ValNum, qcode.ValBool:
		raw = json.RawMessage(ex.Right.Val)
	default:
		return errors.New("unsupported revision comparison")
	}
	if err != nil {
		return err
	}
	if string(raw) == "null" {
		return ErrRevisionConflict
	}
	if old, ok := into[name]; ok && old != string(raw) {
		return ErrRevisionConflict
	}
	into[name] = string(raw)
	return nil
}

func (s *gstate) rowAssignments(ctx context.Context, m qcode.Mutate) (map[string]json.RawMessage, error) {
	patch := make(map[string]json.RawMessage)
	if m.IsJSON {
		if err := json.Unmarshal(s.vmap[s.qcode().ActionVar], &patch); err != nil {
			return nil, err
		}
	}
	values := make(map[string]json.RawMessage, len(m.Cols))
	for _, c := range m.Cols {
		var raw json.RawMessage
		var err error
		switch {
		case c.Set:
			return nil, errors.New("wide-column revision updates do not support presets")
		case m.IsJSON:
			raw = patch[c.FieldName]
		default:
			node := m.Data.CMap[c.FieldName]
			switch node.Type {
			case graph.NodeVar:
				raw, err = s.rowRevisionValue(ctx, node.Val)
			case graph.NodeStr:
				raw, err = json.Marshal(node.Val)
			case graph.NodeNum, graph.NodeBool, graph.NodeLabel:
				raw = json.RawMessage(node.Val)
			default:
				return nil, errors.New("revision updates require scalar assignments")
			}
		}
		if err != nil {
			return nil, err
		}
		if !json.Valid(raw) {
			return nil, fmt.Errorf("invalid update field %s", c.FieldName)
		}
		values[c.Col.Name] = raw
	}
	return values, nil
}

func (s *gstate) executeRowRevision(ctx context.Context, seen, next, scope string) (err error) {
	if s.tx() != nil {
		return errors.New("wide-column revision update cannot join a SQL transaction")
	}
	qc := s.qcode()
	m := qc.Mutates[0]
	r := qc.Revision
	key := map[string]string{}
	where := map[string]string{}
	if err := s.rowRevisionFilter(ctx, r.Key, key); err != nil {
		return err
	}
	if err := s.rowRevisionFilter(ctx, qc.Selects[m.SelID].Where.Exp, where); err != nil {
		return err
	}
	for k, value := range key {
		if old, ok := where[k]; ok && old != value {
			return ErrRevisionConflict
		}
		delete(where, k)
	}
	column := r.Policy.Column
	want, _ := json.Marshal(seen)
	if old, ok := where[column]; ok && old != string(want) {
		return ErrRevisionConflict
	}
	where[column] = string(want)
	conn, err := s.getTargetDB().Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	db := s.getTargetDBCtx()
	defer func() { s.audit.plan(db.name, "database", qc, false, err) }()
	cols := append(slices.Clone(r.Policy.HistoryColumns), column)
	keepLog := len(r.Policy.HistoryColumns) > 0 || db.dbtype == "clickhouse"
	if keepLog {
		cols = append(cols, rowHistoryColumn)
	}
	err = databaseRaw(ctx, conn, func(rawConn any) error {
		d, ok := rawConn.(revisionRowConn)
		if !ok {
			return errors.New("database driver does not implement conditional row writes")
		}
		data, err := d.ReadRevisionRow(ctx, m.Ti.SQLSchema(), m.Ti.SQLName(), key, cols)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRevisionConflict
		}
		if err != nil {
			return err
		}
		var row map[string]json.RawMessage
		if err = json.Unmarshal(data, &row); err != nil {
			return err
		}
		var actual string
		if err := json.Unmarshal(row[column], &actual); err != nil {
			return err
		}
		if actual != seen {
			return ErrRevisionConflict
		}
		history := map[string]json.RawMessage{}
		if keepLog && len(row[rowHistoryColumn]) != 0 {
			var body string
			if err = json.Unmarshal(row[rowHistoryColumn], &body); err != nil {
				return err
			}
			if body != "" {
				if err = json.Unmarshal([]byte(body), &history); err != nil {
					return fmt.Errorf("invalid revision history: %w", err)
				}
				if history == nil {
					return errors.New("invalid empty revision history")
				}
			}
		}
		var values map[string]json.RawMessage
		entry := rowRevisionEntry{Shape: r.Policy.Shape, Previous: seen, Actor: ctx.Value(UserIDKey), Role: s.role, Scope: scope, At: time.Now().UTC()}
		if r.Undo {
			raw, ok := history[seen]
			if !ok {
				return ErrRevisionConflict
			}
			var original rowRevisionEntry
			if err := json.Unmarshal(raw, &original); err != nil {
				return fmt.Errorf("invalid revision entry: %w", err)
			}
			if original.Shape != r.Policy.Shape || original.Scope != scope {
				return ErrRevisionConflict
			}
			values = original.Before
			if len(values) != len(r.Policy.HistoryColumns) {
				return errors.New("history columns changed since update")
			}
			entry.Undo = seen
		} else {
			values, err = s.rowAssignments(ctx, m)
			if err != nil {
				return err
			}
		}
		set := make(map[string]string, len(values)+2)
		if len(r.Policy.HistoryColumns) > 0 {
			entry.Before = make(map[string]json.RawMessage)
			entry.After = make(map[string]json.RawMessage)
			for _, c := range r.Policy.HistoryColumns {
				old, ok := row[c]
				if !ok {
					return fmt.Errorf("missing snapshot column %s", c)
				}
				entry.Before[c] = old
				entry.After[c] = old
				if v, ok := values[c]; ok {
					entry.After[c] = v
				} else if r.Undo {
					return fmt.Errorf("missing historical column %s", c)
				}
			}
		}
		for k, v := range values {
			if !revisionIdentifier.MatchString(k) || (len(r.Policy.HistoryColumns) > 0 && !slices.Contains(r.Policy.HistoryColumns, k)) {
				return errors.New("invalid revision assignment")
			}
			set[k] = string(v)
		}
		token, _ := json.Marshal(next)
		set[column] = string(token)
		if keepLog {
			// ClickHouse needs a receipt to confirm which synchronous mutation
			// won. Revision-only policies retain just that token.
			receipt := json.RawMessage("{}")
			if len(r.Policy.HistoryColumns) > 0 {
				receipt, err = json.Marshal(entry)
				if err != nil {
					return err
				}
			}
			history[next] = receipt
			body, err := json.Marshal(history)
			if err != nil {
				return err
			}
			v, _ := json.Marshal(string(body))
			set[rowHistoryColumn] = string(v)
		}
		applied, err := d.ApplyRevisionRow(ctx, m.Ti.SQLSchema(), m.Ti.SQLName(), key, where, set, column, next)
		if err != nil {
			return err
		}
		if !applied {
			return ErrRevisionConflict
		}
		return nil
	})
	// A transport error can follow a committed write.
	if !errors.Is(err, ErrRevisionConflict) {
		s.trackCacheWrite(ctx, db.name, qc)()
	}
	if err != nil {
		return err
	}
	step := s.cs.st.revision.Result
	ar, err := s.gj.argList(ctx, step.Metadata, s.vmap, s.r.requestconfig, false, db.psqlCompiler)
	if err != nil {
		return err
	}
	var data []byte
	if err := databaseQueryRow(ctx, conn, step.SQL, ar.values...).Scan(&data); err != nil {
		return err
	}
	s.data, s.dhash, err = encryptResultFragment(data, s.gj.printFormat, s.gj.encryptionKey)
	return err
}
