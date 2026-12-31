package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

type matchConnection interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *gstate) executeMongoMatch(ctx context.Context, bindings map[string]any) (err error) {
	db, qc := s.getTargetDBCtx(), s.qcode()
	defer func() { s.audit.plan(db.name, "database", qc, false, err) }()
	if tx := s.tx(); tx != nil {
		return s.applyMongoMatch(ctx, tx, bindings, false)
	}
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var standalone bool
	err = databaseRaw(ctx, conn, func(raw any) error {
		topology, ok := raw.(interface {
			StandaloneRevisions(context.Context) (bool, error)
		})
		if !ok {
			return errors.New("MongoDB driver does not report its transaction capability")
		}
		var e error
		standalone, e = topology.StandaloneRevisions(ctx)
		return e
	})
	if err != nil {
		return err
	}
	if standalone {
		filter := qc.Selects[qc.Mutates[0].SelID].Where.Exp
		if !s.mongoScalarKey(ctx, filter, true) {
			return errors.New("standalone MongoDB require_one needs equality on a scalar id")
		}
		supported, err := mongoDocumentImageSupported(ctx, conn)
		if err != nil {
			return err
		}
		if supported {
			return s.applyStandaloneMongoMatch(ctx, conn, bindings)
		}
		if qc.SoftDelete != nil || !s.mongoScalarKey(ctx, filter, false) {
			return errors.New("MongoDB 6.0 or newer is required for atomic document images")
		}
		return s.applyMongoMatch(ctx, conn, bindings, true)
	} else {
		tx, err := databaseBegin(ctx, conn, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck
		if err := s.applyMongoMatch(ctx, tx, bindings, false); err != nil {
			return err
		}
		err = databaseCommit(ctx, tx)
		s.trackCacheWrite(ctx, db.name, qc)()
		if err != nil {
			s.data, s.dhash = nil, [32]byte{}
		}
		return err
	}
}

func (s *gstate) bindMongoCandidate(ctx context.Context, exec matchConnection, bindings map[string]any) error {
	plan := s.cs.st.match
	find, args, err := s.bindMutationStatement(ctx, plan.Find)
	if err != nil {
		return err
	}
	var candidates []byte
	if err := databaseQueryRow(ctx, exec, find, args...).Scan(&candidates); err != nil {
		return err
	}
	var matched struct {
		Matches []struct {
			ID   json.RawMessage
			Type string `json:"key_type"`
		}
	}
	if err := json.Unmarshal(candidates, &matched); err != nil {
		return err
	}
	if len(matched.Matches) != 1 {
		return ErrMatchCount
	}
	row := matched.Matches[0]
	switch row.Type {
	case "int", "long", "double", "string", "objectId":
		if len(row.ID) == 0 || string(row.ID) == "null" {
			return errors.New("MongoDB require_one returned an empty id")
		}
		bindings[psql.MatchKeyName(0)] = parseVarVal(row.ID)
		bindings["@match_bson_type"] = row.Type
	default:
		return fmt.Errorf("MongoDB require_one cannot bind BSON id type %s", row.Type)
	}
	return nil
}

func mongoDocumentImageSupported(ctx context.Context, conn *sql.Conn) (supported bool, err error) {
	err = databaseRaw(ctx, conn, func(raw any) error {
		driver, ok := raw.(interface {
			DocumentMatchImageSupported(context.Context) (bool, error)
		})
		if !ok {
			return nil
		}
		var e error
		supported, e = driver.DocumentMatchImageSupported(ctx)
		return e
	})
	return
}

func (s *gstate) applyStandaloneMongoMatch(ctx context.Context, conn *sql.Conn, bindings map[string]any) error {
	if err := s.bindMongoCandidate(ctx, conn, bindings); err != nil {
		return err
	}
	qc := s.qcode()
	plan := s.cs.st.match
	write, writeArgs, err := s.bindMutationStatement(ctx, plan.Write)
	if err != nil {
		return err
	}
	read, readArgs, err := s.bindMutationStatement(ctx, plan.Result)
	if err != nil {
		return err
	}
	if !SourceAccessStillCurrent(ctx) {
		return errUnavailableSourceTable
	}
	var data []byte
	var applied bool
	before := qc.SType == qcode.QTDelete && (qc.SoftDelete == nil || !qc.SoftDelete.Restore)
	err = databaseRaw(ctx, conn, func(raw any) error {
		driver, ok := raw.(interface {
			ApplyDocumentMatch(context.Context, string, []any, string, []any, bool) ([]byte, bool, error)
		})
		if !ok {
			return errors.New("MongoDB driver does not support conditional document images")
		}
		var e error
		data, applied, e = driver.ApplyDocumentMatch(ctx, write, writeArgs, read, readArgs, before)
		return e
	})
	if applied || err != nil {
		s.trackCacheWrite(ctx, s.getTargetDBCtx().name, qc)()
	}
	if err != nil {
		return err
	}
	if !applied {
		return ErrMatchCount
	}
	s.data, s.dhash, err = encryptResultFragment(data, s.gj.printFormat, s.gj.encryptionKey)
	return err
}

func (s *gstate) applyMongoMatch(ctx context.Context, exec matchConnection, bindings map[string]any, standalone bool) error {
	db, qc := s.getTargetDBCtx(), s.qcode()
	m := qc.Mutates[0]
	plan := s.cs.st.match
	if err := s.bindMongoCandidate(ctx, exec, bindings); err != nil {
		return err
	}
	write, writeArgs, err := s.bindMutationStatement(ctx, plan.Write)
	if err != nil {
		return err
	}
	read, readArgs, err := s.bindMutationStatement(ctx, plan.Result)
	if err != nil {
		return err
	}
	var raw []byte
	restore := qc.SoftDelete != nil && qc.SoftDelete.Restore
	if m.Type == qcode.MTDelete && !restore {
		if err := databaseQueryRow(ctx, exec, read, readArgs...).Scan(&raw); err != nil {
			return err
		}
	}
	result, err := databaseExec(ctx, exec, write, writeArgs...)
	if err != nil {
		if standalone {
			s.trackCacheWrite(ctx, db.name, qc)()
		}
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrMatchCount
	}
	if standalone {
		s.trackCacheWrite(ctx, db.name, qc)()
	}
	if m.Type == qcode.MTUpdate || restore {
		if err := databaseQueryRow(ctx, exec, read, readArgs...).Scan(&raw); err != nil {
			return err
		}
	}
	data, hash, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
	if err != nil {
		return err
	}
	if !standalone && s.tx() != nil {
		s.trackCacheWrite(ctx, db.name, qc)()
	}
	s.data, s.dhash = data, hash
	return nil
}

func (s *gstate) mongoScalarKey(ctx context.Context, ex *qcode.Exp, allowString bool) bool {
	if ex == nil {
		return false
	}
	if ex.Op == qcode.OpAnd {
		for _, child := range ex.Children {
			if s.mongoScalarKey(ctx, child, allowString) {
				return true
			}
		}
		return false
	}
	if ex.Op != qcode.OpEquals || len(ex.Joins) != 0 || len(ex.Left.Path) != 0 || ex.CastType != "" ||
		!ex.Left.Col.PrimaryKey || (ex.Left.Col.Name != "id" && ex.Left.Col.Name != "_id") {
		return false
	}
	if ex.Right.ValType == qcode.ValNum || allowString && ex.Right.ValType == qcode.ValStr {
		return true
	}
	if ex.Right.ValType != qcode.ValVar {
		return false
	}
	raw, err := s.rowRevisionValue(ctx, ex.Right.Val)
	if err != nil {
		return false
	}
	switch parseVarVal(raw).(type) {
	case int64, float64:
		return true
	case string:
		return allowString
	default:
		return false
	}
}

func (s *gstate) executeCassandraMatch(ctx context.Context) (err error) {
	db, qc := s.getTargetDBCtx(), s.qcode()
	defer func() { s.audit.plan(db.name, "database", qc, false, err) }()
	m := qc.Mutates[0]
	compare := make(map[string]string)
	if err := s.rowRevisionFilter(ctx, qc.Selects[m.SelID].Where.Exp, compare); err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return ErrMatchCount
		}
		return fmt.Errorf("Cassandra require_one: %w", err)
	}
	key := make(map[string]string)
	bindings := make(map[string]any)
	for i, column := range m.Ti.PrimaryCols {
		value, found := compare[column.Name]
		if !found {
			return errors.New("Cassandra require_one needs equality on every primary key column")
		}
		key[column.Name] = value
		bindings[psql.MatchKeyName(i)] = parseVarVal(json.RawMessage(value))
		delete(compare, column.Name)
	}
	ctx = context.WithValue(ctx, mutationBindingsKey{}, bindings)
	plan := s.cs.st.match
	read, args, err := s.bindMutationStatement(ctx, plan.Result)
	if err != nil {
		return err
	}
	set := make(map[string]string)
	hardDelete := m.Type == qcode.MTDelete && qc.SoftDelete == nil
	if soft := qc.SoftDelete; soft != nil {
		set[soft.Column.Name] = fmt.Sprint(!soft.Restore)
	} else if !hardDelete {
		assignments, err := s.rowAssignments(ctx, m)
		if err != nil {
			return err
		}
		for k, v := range assignments {
			set[k] = string(v)
		}
	}
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var raw []byte
	if plan.ReadBefore != nil {
		if err := databaseQueryRow(ctx, conn, read, args...).Scan(&raw); err != nil {
			return err
		}
		if err := s.guardCassandraPreimage(ctx, plan.ReadBefore, raw, key, compare); err != nil {
			return err
		}
	}
	if !SourceAccessStillCurrent(ctx) {
		return errUnavailableSourceTable
	}
	attempted := false
	err = databaseRaw(ctx, conn, func(raw any) error {
		driver, ok := raw.(revisionRowConn)
		if !ok {
			return errors.New("Cassandra driver does not implement conditional row writes")
		}
		var applied bool
		var err error
		if hardDelete {
			deleter, ok := raw.(interface {
				DeleteRevisionRow(context.Context, string, string, map[string]string, map[string]string) (bool, error)
			})
			if !ok {
				return errors.New("Cassandra driver does not implement conditional deletes")
			}
			attempted = true
			applied, err = deleter.DeleteRevisionRow(ctx, m.Ti.SQLSchema(), m.Ti.SQLName(), key, compare)
		} else {
			attempted = true
			applied, err = driver.ApplyRevisionRow(ctx, m.Ti.SQLSchema(), m.Ti.SQLName(), key, compare, set, "", "")
		}
		if err != nil {
			return err
		}
		if !applied {
			return ErrMatchCount
		}
		return nil
	})
	if attempted && !errors.Is(err, ErrMatchCount) {
		s.trackCacheWrite(ctx, db.name, qc)()
	}
	if err != nil {
		return err
	}
	if plan.ReadBefore == nil {
		if err := databaseQueryRow(ctx, conn, read, args...).Scan(&raw); err != nil {
			return err
		}
	}
	s.data, s.dhash, err = encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
	return err
}

func (s *gstate) guardCassandraPreimage(ctx context.Context, before *qcode.Select, raw []byte, key, compare map[string]string) error {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return err
	}
	image := bytes.TrimSpace(root[before.FieldName])
	if len(image) == 0 || bytes.Equal(image, []byte("null")) {
		return nil
	}
	if !before.Singular {
		var rows []json.RawMessage
		if err := json.Unmarshal(image, &rows); err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		if len(rows) != 1 {
			return ErrMatchCount
		}
		image = rows[0]
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(image, &row); err != nil {
		return err
	}
	// Recheck the read authorization and every returned value in the same
	// conditional write. A competing edit cannot replace the returned image.
	add := func(col, value string) error {
		if v, ok := key[col]; ok {
			if v != value {
				return ErrMatchCount
			}
			return nil
		}
		if v, ok := compare[col]; ok && v != value {
			return ErrMatchCount
		}
		compare[col] = value
		return nil
	}
	if before.Where.Exp != nil && before.Where.Exp.Op != qcode.OpNop {
		visible := make(map[string]string)
		if err := s.rowRevisionFilter(ctx, before.Where.Exp, visible); err != nil {
			return fmt.Errorf("Cassandra guarded delete read filter: %w", err)
		}
		for col, value := range visible {
			if err := add(col, value); err != nil {
				return err
			}
		}
	}
	for _, f := range before.Fields {
		v := row[f.Col.Name]
		if len(v) == 0 {
			return fmt.Errorf("Cassandra guarded delete did not select %s", f.Col.Name)
		}
		if err := add(f.Col.Name, string(v)); err != nil {
			return err
		}
	}
	return nil
}
