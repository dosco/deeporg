package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// ErrMatchCount indicates that a require_one mutation did not uniquely match
// a row the caller was allowed to change.
var ErrMatchCount = errors.New("require_one precondition failed")

func operationRequiresOne(op *graph.Operation) bool {
	return op != nil && slices.ContainsFunc(op.Fields, func(f graph.Field) bool {
		return slices.ContainsFunc(f.Args, func(a graph.Arg) bool { return a.Name == "require_one" || a.Name == "require" })
	})
}

func (s *gstate) compileMatch(st *stmt, op *graph.Operation, vars map[string]json.RawMessage, qcc *qcode.Compiler, pc *psql.Compiler, db *dbContext) error {
	if db == nil || db.db == nil || db.nano != nil || st.qc.Remotes != 0 || countDatabaseJoins(st.qc) != 0 {
		return errors.New("require_one needs one database table mutation")
	}
	mode, supported := dialect.MatchSQLFor(db.dbtype)
	mongo := db.dbtype == "mongodb"
	cassandra := db.dbtype == "cassandra"
	if !supported && !mongo && !cassandra {
		return fmt.Errorf("%s cannot enforce the require_one match count", db.dbtype)
	}
	m := &st.qc.Mutates[0]
	read := *op
	read.Type = graph.OpQuery
	read.Fields = slices.Clone(op.Fields)
	for i := range read.Fields {
		f := &read.Fields[i]
		if f.ParentID != -1 {
			continue
		}
		if slices.ContainsFunc(f.Directives, func(d graph.Directive) bool { return d.Name != "schema" && d.Name != "database" }) {
			return errors.New("require_one accepts only schema and database root directives")
		}
		if !slices.ContainsFunc(f.Args, func(a graph.Arg) bool { return a.Name == "id" || a.Name == "where" }) {
			return errors.New("require_one needs an id or where argument")
		}
		for _, arg := range f.Args {
			switch arg.Name {
			case "id", "where", "require_one", "require", "update", "delete", "restore":
			default:
				return fmt.Errorf("require_one does not accept %s on the mutation root", arg.Name)
			}
		}
		// Read back by the matched key and the caller's current read policy.
		// The old write filter need not match the new values.
		f.Args = slices.DeleteFunc(slices.Clone(f.Args), func(a graph.Arg) bool { return cassandra || a.Name != "id" })
	}
	if len(m.Cols) == 0 && m.Type == qcode.MTUpdate {
		return errors.New("require_one update needs an assignment")
	}
	selection, err := qcc.CompileOperation(&read, vars, s.role, s.r.namespace)
	if err != nil {
		return err
	}
	root := &selection.Selects[selection.Roots[0]]
	if cassandra {
		// CQL rejects two equality relations on the same key column. The
		// bound match key replaces the original id in the response query.
		root.Singular = st.qc.Selects[m.SelID].Singular
	}
	var readBefore *qcode.Select
	if cassandra && m.Type == qcode.MTDelete && (st.qc.SoftDelete == nil || !st.qc.SoftDelete.Restore) {
		if len(selection.Selects) != 1 || slices.ContainsFunc(root.Fields, func(f qcode.Field) bool {
			return f.Type != qcode.FieldTypeCol || f.FieldFilter.Exp != nil
		}) {
			return errors.New("Cassandra guarded delete needs a flat preimage projection")
		}
		before := *root
		readBefore = &before
	}
	keys := root.Ti.PrimaryCols
	if mongo {
		// MongoDB discovers both id and _id. They refer to the same key.
		keys = keys[:1]
	}
	psql.AddMatchKey(root, keys)
	if cassandra {
		root.Ti.AllowFiltering = true
	}
	md, query, err := pc.CompileEx(selection)
	if err != nil {
		return err
	}
	plan := new(psql.MatchPlan)
	switch {
	case mongo:
		plan, err = pc.CompileMongoMatch(st.qc)
	case !cassandra:
		plan, err = pc.CompileMatch(st.qc, mode)
	}
	if err != nil {
		return err
	}
	plan.Result = psql.MutationStatement{SQL: string(query), Metadata: md}
	plan.ReadBefore = readBefore
	st.match = plan
	st.sql, st.md = plan.Write.SQL, plan.Write.Metadata
	return nil
}

type matchRowReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type matchTransactionKey struct{}
type matchTransactionRequiredKey struct{}

func matchTransactionOptions(kind string) *sql.TxOptions {
	mode, _ := dialect.MatchSQLFor(kind)
	if mode.Serializable {
		return &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	return nil
}

func (s *gstate) bindMatchCandidate(ctx context.Context, conn matchRowReader, bindings map[string]any) error {
	step := s.cs.st.match.Find
	query, args, err := s.bindMutationStatement(ctx, step)
	if err != nil {
		return err
	}
	rows, err := databaseQuery(ctx, conn, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return ErrMatchCount
	}
	cols := s.qcode().Mutates[0].Ti.PrimaryCols
	values, destinations := make([]any, len(cols)), make([]any, len(cols))
	for i := range destinations {
		destinations[i] = &values[i]
	}
	if err := rows.Scan(destinations...); err != nil {
		return err
	}
	if rows.Next() {
		return ErrMatchCount
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i, value := range values {
		switch v := value.(type) {
		case nil:
			return ErrMatchCount
		case []byte:
			switch strings.ToLower(cols[i].Type) {
			case "blob", "bytea", "binary", "varbinary", "raw", "bytes":
				value = v
			default:
				value = string(v)
			}
		}
		bindings[psql.MatchKeyName(i)] = value
	}
	return rows.Close()
}

func (s *gstate) executeMatch(ctx context.Context) (err error) {
	owned, _ := ctx.Value(matchTransactionKey{}).(*sql.Tx)
	if tx := s.tx(); tx != nil && tx != owned {
		return errors.New("require_one needs an owned transaction")
	}
	if err := s.validateDatabaseInputs(s.qcode()); err != nil {
		return err
	}
	qc := s.qcode()
	for _, sel := range qc.Selects {
		if sel.PartitionFilterRequired != "" {
			return errors.New(sel.PartitionFilterRequired)
		}
	}
	db := s.getTargetDBCtx()
	if db.dbtype == "cassandra" {
		return s.executeCassandraMatch(ctx)
	}
	if db.dbtype == "redshift" && db.dbinfo.Version == 1 {
		return errors.New("the native Redshift connector is read-only")
	}
	bindings := make(map[string]any)
	if err := s.bindMatchPatch(bindings); err != nil {
		return err
	}
	ctx = context.WithValue(ctx, mutationBindingsKey{}, bindings)
	if db.dbtype == "mongodb" {
		return s.executeMongoMatch(ctx, bindings)
	}
	plan := s.cs.st.match
	if db.dbtype == "bigquery" && owned == nil {
		if err := s.bindMatchCandidate(ctx, db.db, bindings); err != nil {
			return err
		}
		return s.executeBigQueryGuarded(ctx, &psql.RevisionPlan{
			KeyCount: plan.Count, Update: plan.Write, Result: plan.Result,
		}, ErrMatchCount, qc.SType == qcode.QTDelete && (qc.SoftDelete == nil || !qc.SoftDelete.Restore))
	}
	defer func() { s.audit.plan(db.name, "database", qc, false, err) }()
	if owned != nil {
		return s.applyMatchStatements(ctx, db, owned, plan, bindings)
	}
	tx, err := databaseBegin(ctx, db.db, matchTransactionOptions(db.dbtype))
	if err != nil {
		return err
	}
	original := s.r.requestconfig
	rc := cloneRequestConfig(original)
	if rc == nil {
		rc = &RequestConfig{}
	}
	rc.Tx, s.r.requestconfig = tx, rc
	defer func() { s.r.requestconfig = original }()
	err = RunCacheTransaction(ctx, tx, func(ctx context.Context) error {
		return s.applyMatchStatements(ctx, db, tx, plan, bindings)
	})
	if err != nil {
		s.data, s.dhash = nil, [32]byte{}
	}
	return err
}

func (s *gstate) applyMatchStatements(ctx context.Context, db *dbContext, tx *sql.Tx, plan *psql.MatchPlan, bindings map[string]any) error {
	qc := s.qcode()
	mode, _ := dialect.MatchSQLFor(db.dbtype)
	if s.gj.conf.SetUserID {
		if err := s.setLocalUserID(ctx, nil); err != nil {
			return err
		}
	}
	if err := s.bindMatchCandidate(ctx, tx, bindings); err != nil {
		return err
	}
	m := qc.Mutates[0]
	if mode.LockRange {
		// The SELECT holds a table metadata lock through commit. A storage
		// engine change cannot invalidate this check before the write.
		var engine string
		err := databaseQueryRow(ctx, tx, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=?", m.Ti.SQLSchema(), m.Ti.SQLName()).Scan(&engine)
		if err != nil || !strings.EqualFold(engine, "InnoDB") {
			return errors.New("require_one needs an InnoDB table")
		}
	}
	writeSQL, writeArgs, err := s.bindMutationStatement(ctx, plan.Write)
	if err != nil {
		return err
	}
	readSQL, readArgs, err := s.bindMutationStatement(ctx, plan.Result)
	if err != nil {
		return err
	}
	var raw []byte
	restore := qc.SoftDelete != nil && qc.SoftDelete.Restore
	if m.Type == qcode.MTDelete && !restore {
		if err := databaseQueryRow(ctx, tx, readSQL, readArgs...).Scan(&raw); err != nil {
			return err
		}
	}
	result, err := databaseExec(ctx, tx, writeSQL, writeArgs...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 && !(mode.LockRange && m.Type == qcode.MTUpdate && n == 0) {
		return ErrMatchCount
	}
	if n == 0 {
		query, args, err := s.bindMutationStatement(ctx, plan.Count)
		if err != nil {
			return err
		}
		var stillMatches int
		if err := databaseQueryRow(ctx, tx, query, args...).Scan(&stillMatches); err != nil {
			return err
		}
		if stillMatches != 1 {
			return ErrMatchCount
		}
	}
	if m.Type == qcode.MTUpdate || restore {
		if err := databaseQueryRow(ctx, tx, readSQL, readArgs...).Scan(&raw); err != nil {
			return err
		}
	}
	data, hash, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
	if err != nil {
		return err
	}
	if !s.trustedReservedRole && !SourceAccessStillCurrent(ctx) {
		return errors.New("account source access changed before mutation commit")
	}
	s.trackCacheWrite(ctx, db.name, qc)()
	s.data, s.dhash = data, hash
	return nil
}

func (s *gstate) bindMatchPatch(bindings map[string]any) error {
	qc := s.qcode()
	m := qc.Mutates[0]
	if !m.IsJSON {
		return nil
	}
	var patch map[string]json.RawMessage
	if err := json.Unmarshal(s.vmap[qc.ActionVar], &patch); err != nil {
		return err
	}
	for _, col := range m.Cols {
		if col.Set {
			continue
		}
		raw, ok := patch[col.FieldName]
		if !ok {
			return fmt.Errorf("missing update field %s", col.FieldName)
		}
		value, err := revisionFieldValue(raw)
		if err != nil {
			return err
		}
		if s.getTargetDBCtx().dbtype == "mongodb" {
			value = parseVarVal(raw)
		} else {
			switch strings.ToLower(col.Col.Type) {
			case "json", "jsonb", "variant", "object":
				if value != nil {
					value = string(raw)
				}
			}
		}
		bindings["@field:"+col.FieldName] = value
	}
	return nil
}
