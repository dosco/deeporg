package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/google/uuid"
)

// RevisionPolicy requires the last-seen revision on single-row updates.
// HistoryColumns also enables transactional snapshots and undo. The fields
// enumerate the restorable surface; install the private history table first.
type RevisionPolicy struct {
	Column         string   `json:"column" yaml:"column" mapstructure:"column"`
	HistoryColumns []string `json:"history_columns,omitempty" yaml:"history_columns,omitempty" mapstructure:"history_columns"`
}

// ErrRevisionConflict indicates that a guarded update did not affect the expected revision.
var ErrRevisionConflict = errors.New("revision precondition failed")
var revisionIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func (gj *graphjinEngine) revisionPolicies(db *dbContext) (map[[2]string]qcode.RevisionPolicy, error) {
	var result map[[2]string]qcode.RevisionPolicy
	for _, t := range gj.conf.Tables {
		if t.Revision == nil || t.Database != db.name {
			continue
		}
		p := t.Revision
		if t.Table != "" || t.Type != "" {
			return nil, errors.New("configure revisions on physical tables")
		}
		ti, err := db.schema.Find(t.Schema, t.Name)
		if err != nil {
			return nil, err
		}
		if (t.Schema != "" && t.Schema != ti.Schema) || ti.Name != t.Name {
			return nil, fmt.Errorf("revision table %s.%s must match the configured physical table", t.Schema, t.Name)
		}
		key := [2]string{ti.Schema, ti.Name}
		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("duplicate revision policy for %s.%s", ti.Schema, ti.Name)
		}
		if handler := gj.managedMutationHandlers[db.name]; handler != nil && slices.ContainsFunc(handler.ManagedMutationTables(), func(n string) bool { return strings.EqualFold(n, ti.Name) }) {
			return nil, fmt.Errorf("revision policy requires a database-owned table: %s", t.Name)
		}
		if len(ti.PrimaryCols) == 0 || db.db == nil || ti.Type != "" || db.nano != nil {
			return nil, fmt.Errorf("revision policy on %s needs a SQL table with a primary key", t.Name)
		}
		if db.dbtype == "redshift" && db.dbinfo.Version == 1 {
			return nil, errors.New("the native Redshift connector is read-only")
		}
		if _, ok := dialect.RevisionSQLFor(db.dbtype); !ok && db.dbtype != "mongodb" && !wideRevisionDB(db.dbtype) {
			return nil, fmt.Errorf("revision updates are unavailable for %s", db.dbtype)
		}
		if ti.SQLSchema() != "" && !revisionIdentifier.MatchString(ti.SQLSchema()) || !revisionIdentifier.MatchString(ti.SQLName()) || strings.HasPrefix(strings.ToLower(ti.SQLName()), "_gj_") {
			return nil, fmt.Errorf("invalid revision table %s", t.Name)
		}
		rev, ok := ti.ColumnExists(p.Column)
		if !ok || rev.Blocked || rev.MergeOnUpdate || strings.HasPrefix(strings.ToLower(rev.SQLName()), "_gj_") || rev.PrimaryKey || (!rev.NotNull && db.dbtype != "mongodb" && db.dbtype != "cassandra") || !revisionIdentifier.MatchString(rev.SQLName()) || !(strings.Contains(strings.ToLower(rev.Type), "char") || strings.Contains(rev.Type, "text") || rev.Type == "uuid" || strings.EqualFold(rev.Type, "string")) {
			return nil, fmt.Errorf("%s needs a non-null text or UUID revision column", t.Name)
		}
		var shape []string
		for i, name := range p.HistoryColumns {
			col, ok := ti.ColumnExists(name)
			if !ok || col.Blocked || col.PrimaryKey || col.MergeOnUpdate || name == p.Column || !revisionIdentifier.MatchString(col.SQLName()) || strings.HasPrefix(strings.ToLower(col.SQLName()), "gj_") || strings.HasPrefix(strings.ToLower(col.SQLName()), "_gj_") || col.CodeSQLVirtual != "" || slices.Contains(p.HistoryColumns[:i], name) {
				return nil, fmt.Errorf("invalid history column %s.%s", t.Name, name)
			}
			shape = append(shape, col.SQLName()+":"+col.Type)
		}
		slices.Sort(shape)
		if err := validateRevisionStorage(db, ti, p); err != nil {
			return nil, fmt.Errorf("%s revision storage: %w", t.Name, err)
		}
		if result == nil {
			result = make(map[[2]string]qcode.RevisionPolicy)
		}
		result[key] = qcode.RevisionPolicy{Shape: fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(shape, ";")))), Column: p.Column, HistoryColumns: p.HistoryColumns}
	}
	return result, nil
}

// The normal query compiler applies the current read role to the response,
// independently of the write-role predicate in the UPDATE.
func compileRevision(st *stmt, op *graph.Operation, vars map[string]json.RawMessage, role, ns string, qcc *qcode.Compiler, pc *psql.Compiler) error {
	if validator, ok := pc.GetDialect().(dialect.QueryValidator); ok {
		if err := validator.ValidateQuery(st.qc); err != nil {
			return err
		}
	}
	p := new(psql.RevisionPlan)
	var err error
	if !wideRevisionDB(pc.GetDialect().Name()) {
		p, err = pc.CompileRevision(st.qc)
	}
	if err != nil {
		return err
	}
	read := *op
	read.Type = graph.OpQuery
	read.Fields = slices.Clone(op.Fields)
	for i, f := range read.Fields {
		if f.ParentID != -1 {
			continue
		}
		if slices.ContainsFunc(f.Directives, func(d graph.Directive) bool { return d.Name != "schema" && d.Name != "database" }) {
			return errors.New("revision updates accept only schema and database root directives")
		}
		read.Fields[i].Args = slices.DeleteFunc(slices.Clone(f.Args), func(a graph.Arg) bool { return a.Name != "id" })
	}
	qc, err := qcc.CompileOperation(&read, vars, role, ns)
	if err != nil {
		return err
	}
	caps, _ := dialect.RevisionSQLFor(pc.GetDialect().Name())
	if wideRevisionDB(pc.GetDialect().Name()) || pc.GetDialect().Name() == "mongodb" || caps.CheckKeyCount {
		// Scope the result to our write when reading after a native CAS or
		// reading a warehouse table with informational keys.
		sel := &qc.Selects[qc.Roots[0]]
		// The independent id predicate includes every partition and clustering
		// key. Cassandra can therefore check non-key guards on this one row.
		if pc.GetDialect().Name() == "cassandra" {
			sel.Ti.AllowFiltering = true
		}
		revision, _ := sel.Ti.ColumnExists(st.qc.Revision.Policy.Column)
		guard := &qcode.Exp{Op: qcode.OpEquals}
		guard.Left.ID = -1
		guard.Right.ID = -1
		guard.Left.Col = revision
		guard.Right.ValType = qcode.ValVar
		guard.Right.Val = "@next"
		sel.Where.Exp = &qcode.Exp{Op: qcode.OpAnd, Children: []*qcode.Exp{sel.Where.Exp, guard}}
	}
	md, b, err := pc.CompileEx(qc)
	if err != nil {
		return err
	}
	p.Result = psql.MutationStatement{SQL: string(b), Metadata: md}
	st.revision = p
	st.sql = p.Update.SQL
	st.md = p.Update.Metadata
	return nil
}

type mutationBindingsKey struct{}

// Keep an absent account distinct from an invalid account on every source.
// Oracle stores an empty string as NULL, and embedded receipts omit empty scopes.
func revisionAccountScope(ctx context.Context) (string, error) {
	v, present := identityContextVar(ctx, "account_id")
	if !present {
		return "", nil
	}
	switch id := v.(type) {
	case string:
		if strings.TrimSpace(id) != "" {
			return id, nil
		}
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(id), nil
	case json.Number:
		if n, err := id.Int64(); err == nil {
			return strconv.FormatInt(n, 10), nil
		}
		if n, err := strconv.ParseUint(string(id), 10, 64); err == nil {
			return strconv.FormatUint(n, 10), nil
		}
	case float64: // Default encoding/json decoding of numeric claims.
		if math.Abs(id) < 1<<53 && math.Trunc(id) == id {
			return strconv.FormatInt(int64(id), 10), nil
		}
	}
	return "", errors.New("revision history requires a non-empty string or integer account_id")
}

func (s *gstate) executeRevision(ctx context.Context) error {
	if err := s.validateDatabaseInputs(s.qcode()); err != nil {
		return err
	}
	qc := s.qcode()
	r := qc.Revision
	n := r.Expected
	seen := n.Val
	if n.Type == graph.NodeVar {
		if err := json.Unmarshal(s.vmap[n.Val], &seen); err != nil || string(s.vmap[n.Val]) == "null" {
			return errors.New("if_revision requires a revision string")
		}
	}
	if seen == "" {
		return errors.New("empty revision")
	}
	next, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	var account string
	if len(r.Policy.HistoryColumns) > 0 {
		account, err = revisionAccountScope(ctx)
		if err != nil {
			return err
		}
	}
	if wideRevisionDB(s.getTargetDBCtx().dbtype) {
		return s.executeRowRevision(context.WithValue(ctx, mutationBindingsKey{}, map[string]any{"@next": next.String()}), seen, next.String(), account)
	}
	var scope any
	unscoped := 0
	if account == "" {
		unscoped = 1
	} else {
		scope = account
	}
	var actor any
	if id := ctx.Value(UserIDKey); id != nil {
		actor = fmt.Sprint(id)
	}
	bindings := map[string]any{"@unscoped": unscoped, "@shape": r.Policy.Shape, "@seen": seen, "@next": next.String(), "@match_seen": seen, "@match_next": next.String(), "@actor": actor, "@role": s.role, "@scope": scope}
	if qc.Mutates[0].IsJSON {
		var patch map[string]json.RawMessage
		if err := json.Unmarshal(s.vmap[qc.ActionVar], &patch); err != nil {
			return err
		}
		for _, col := range qc.Mutates[0].Cols {
			if col.Set {
				continue
			}
			raw, ok := patch[col.FieldName]
			if !ok {
				return fmt.Errorf("missing update field %s", col.FieldName)
			}
			if col.Col.Array && raw[0] != '[' && string(raw) != "null" {
				return fmt.Errorf("update field %s requires an array", col.FieldName)
			}
			if s.getTargetDBCtx().dbtype == "bigquery" && strings.HasPrefix(strings.ToUpper(col.Col.Type), "ARRAY<") && string(raw) != "null" {
				var elements []json.RawMessage
				if err := json.Unmarshal(raw, &elements); err != nil {
					return err
				}
				for _, item := range elements {
					if item[0] == '{' || item[0] == '[' || string(item) == "null" {
						return fmt.Errorf("BigQuery update field %s requires non-null scalar array elements", col.FieldName)
					}
				}
			}
			v, err := revisionFieldValue(raw)
			if err != nil {
				return err
			}
			// JSON columns must retain the quotes on a JSON string. MongoDB
			// decodes all patch values as BSON, including a literal null.
			typ := strings.ToLower(col.Col.Type)
			if s.getTargetDBCtx().dbtype == "mongodb" || v != nil && (typ == "json" || typ == "jsonb" || typ == "variant" || typ == "object") {
				v = string(raw)
			}
			bindings["@field:"+col.FieldName] = v
		}
	}
	ctx = context.WithValue(ctx, mutationBindingsKey{}, bindings)
	if tx := s.tx(); tx != nil {
		kind := s.getTargetDBCtx().dbtype
		if owned, _ := ctx.Value(matchTransactionKey{}).(*sql.Tx); owned == tx && (kind == "mongodb" || warehouseMutationJournal(kind)) {
			if err := s.applyRevision(ctx, tx); err != nil {
				return err
			}
			s.trackCacheWrite(ctx, s.getTargetDBCtx().name, qc)()
			return nil
		}
		caps, ok := dialect.RevisionSQLFor(s.getTargetDBCtx().dbtype)
		if !ok || caps.Save == "" {
			return errors.New("revision update requires an owned transaction on this database")
		}
		name := "gj_rev_" + strings.ReplaceAll(next.String(), "-", "")[:22]
		if _, err = databaseExec(ctx, tx, caps.Save+name); err != nil {
			return err
		}
		if err = s.applyRevision(ctx, tx); err != nil {
			clean := context.WithoutCancel(ctx)
			if _, rb := tx.ExecContext(clean, caps.Rollback+name); rb != nil {
				_ = tx.Rollback()
				return errors.Join(err, rb)
			}
			if caps.Release == "" {
				return err
			}
			_, release := tx.ExecContext(clean, caps.Release+name)
			return errors.Join(err, release)
		}
		if caps.Release != "" {
			_, err = databaseExec(ctx, tx, caps.Release+name)
		}
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		s.trackCacheWrite(ctx, s.getTargetDBCtx().name, qc)()
		return nil
	}
	db := s.getTargetDBCtx()
	if db.singleDocumentRevisions {
		err := s.runRevisionStatements(ctx, db.db)
		s.audit.plan(db.name, "database", qc, false, err)
		if !errors.Is(err, ErrRevisionConflict) {
			s.trackCacheWrite(ctx, db.name, qc)()
		}
		return err
	}
	if db.dbtype == "bigquery" {
		return s.executeBigQueryRevision(ctx)
	}
	for attempt := 0; ; attempt++ {
		var retry, committing bool
		_, err := db.runWriteTransaction(ctx, nil, func(ctx context.Context, tx *sql.Tx) error {
			err := s.applyRevision(ctx, tx)
			committing = err == nil
			// Only a transient statement failure permits a new attempt. A
			// commit error can leave the outcome of the first write unknown.
			var temporary interface{ HasErrorLabel(string) bool }
			retry = attempt < 3 && errors.As(err, &temporary) && temporary.HasErrorLabel("TransientTransactionError")
			return err
		})
		if retry {
			continue
		}
		if committing {
			s.trackCacheWrite(ctx, db.name, qc)()
		}
		return err
	}
}

func revisionFieldValue(raw json.RawMessage) (any, error) {
	switch raw[0] {
	case '"':
		var v string
		err := json.Unmarshal(raw, &v)
		return v, err
	case '{', '[':
		return string(raw), nil
	case 'n':
		return nil, nil
	case 't', 'f':
		return raw[0] == 't', nil
	default:
		return string(raw), nil // preserve decimal and big integer precision
	}
}

func (s *gstate) applyRevision(ctx context.Context, tx *sql.Tx) (err error) {
	db := s.getTargetDBCtx()
	defer func() { s.audit.plan(db.name, "database", s.qcode(), false, err) }()
	if s.gj.conf.SetUserID {
		local := RequestConfig{}
		if s.r.requestconfig != nil {
			local = *s.r.requestconfig
		}
		local.Tx = tx
		old := s.r.requestconfig
		s.r.requestconfig = &local
		err = s.setLocalUserID(ctx, nil)
		s.r.requestconfig = old
		if err != nil {
			return err
		}
	}
	return s.runRevisionStatements(ctx, tx)
}

func (s *gstate) runRevisionStatements(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	p := s.cs.st.revision
	if p.KeyCount.SQL != "" {
		q, args, err := s.bindMutationStatement(ctx, p.KeyCount)
		if err != nil {
			return err
		}
		var n int64
		if err := databaseQueryRow(ctx, exec, q, args...).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return ErrRevisionConflict
		}
	}
	for _, step := range []psql.MutationStatement{p.Before, p.Update, p.After} {
		if step.SQL == "" {
			continue
		}
		query, args, err := s.bindMutationStatement(ctx, step)
		if err != nil {
			return err
		}
		res, err := databaseExec(ctx, exec, query, args...)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrRevisionConflict
		}
	}
	if p.Verify.SQL != "" {
		query, args, err := s.bindMutationStatement(ctx, p.Verify)
		if err != nil {
			return err
		}
		var count int64
		if err := databaseQueryRow(ctx, exec, query, args...).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return errors.New("source did not persist the new revision")
		}
	}
	query, args, err := s.bindMutationStatement(ctx, p.Result)
	if err != nil {
		return err
	}
	var raw []byte
	if err = databaseQueryRow(ctx, exec, query, args...).Scan(&raw); err != nil {
		return err
	}
	s.data, s.dhash, err = encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
	return err
}

func (s *gstate) bindMutationStatement(ctx context.Context, step psql.MutationStatement) (string, []any, error) {
	db := s.getTargetDBCtx()
	ar, err := s.gj.argList(ctx, step.Metadata, s.vmap, s.r.requestconfig, false, db.psqlCompiler)
	if err != nil {
		return "", nil, err
	}
	// Use driver binds for all guarded DML, including Snowflake.
	return step.SQL, ar.values, nil
}

// BigQuery accepts a transaction spanning multiple statements in one query
// job. LEAVE reaches the final SELECT with a NULL result on a failed guard.
// A failed statement aborts the script and BigQuery rolls its transaction back.
func (s *gstate) executeBigQueryRevision(ctx context.Context) (err error) {
	return s.executeBigQueryGuarded(ctx, s.cs.st.revision, ErrRevisionConflict, false)
}

func (s *gstate) executeBigQueryGuarded(ctx context.Context, p *psql.RevisionPlan, precondition error, resultBeforeWrite bool) (err error) {
	db := s.getTargetDBCtx()
	defer func() { s.audit.plan(db.name, "database", s.qcode(), false, err) }()
	var script strings.Builder
	var params []any
	script.WriteString("DECLARE gj_result STRING; BEGIN TRANSACTION; gj_edit: BEGIN\n")
	rollback := "ROLLBACK TRANSACTION; LEAVE gj_edit; END IF;\n"
	if resultBeforeWrite {
		rollback = "ROLLBACK TRANSACTION; SET gj_result = NULL; LEAVE gj_edit; END IF;\n"
	}
	writeResult := func() error {
		q, args, err := s.bindMutationStatement(ctx, p.Result)
		if err != nil {
			return err
		}
		script.WriteString("SET gj_result = (" + q + ");\n")
		params = append(params, args...)
		return nil
	}
	writeCountGuard := func(step psql.MutationStatement) error {
		if step.SQL == "" {
			return nil
		}
		q, args, err := s.bindMutationStatement(ctx, step)
		if err != nil {
			return err
		}
		script.WriteString("IF (" + q + ") != 1 THEN " + rollback)
		params = append(params, args...)
		return nil
	}
	if err := writeCountGuard(p.KeyCount); err != nil {
		return err
	}
	if resultBeforeWrite {
		if err := writeResult(); err != nil {
			return err
		}
	}
	for _, step := range []psql.MutationStatement{p.Before, p.Update, p.After} {
		if step.SQL == "" {
			continue
		}
		q, args, err := s.bindMutationStatement(ctx, step)
		if err != nil {
			return err
		}
		script.WriteString(q)
		script.WriteString(";\nIF @@row_count != 1 THEN " + rollback)
		params = append(params, args...)
	}
	if err := writeCountGuard(p.Verify); err != nil {
		return err
	}
	if !resultBeforeWrite {
		if err := writeResult(); err != nil {
			return err
		}
	}
	script.WriteString("COMMIT TRANSACTION; END gj_edit; SELECT gj_result;")
	var raw sql.NullString
	for attempt := 0; ; attempt++ {
		err = databaseQueryRow(ctx, db.db, script.String(), params...).Scan(&raw)
		if err == nil {
			break
		}
		// BigQuery explicitly aborted this transaction before commit.
		if attempt < 3 && bigQueryWriteConflict(err) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After((25 * time.Millisecond) << attempt):
			}
			continue
		}
		s.trackCacheWrite(ctx, db.name, s.qcode())()
		return err
	}
	if !raw.Valid {
		return precondition
	}
	s.trackCacheWrite(ctx, db.name, s.qcode())()
	s.data, s.dhash, err = encryptResultFragment([]byte(raw.String), s.gj.printFormat, s.gj.encryptionKey)
	return err
}

func bigQueryWriteConflict(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "transaction is aborted due to concurrent update against table")
}
