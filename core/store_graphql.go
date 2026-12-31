package core

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/introspection"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// StoreCompiler is for embedded, trusted GraphQL documents only. It has no
// access to discovered application tables and no HTTP or role entry point.
// A compiled document caches only SQL and argument positions, never a result,
// connection, transaction, identity or argument value.
type StoreCompiler struct {
	compiler *psql.Compiler
	tables   map[string]psql.RowTable
	cache    sync.Map
}

func NewStoreCompiler(kind string, plans []StoreTableDDL) *StoreCompiler {
	c := &StoreCompiler{compiler: psql.NewCompiler(psql.Config{DBType: kind}), tables: map[string]psql.RowTable{}}
	for _, p := range plans {
		c.tables[p.Name] = psql.RowTable{Ti: p.ti, Qualified: p.Qualified, Keys: p.keys}
	}
	return c
}

// InspectStoreCompiler builds a trusted row compiler from an existing database
// schema. Call it during setup for tools that do not own the tables' DDL. An
// empty schema selects the connection's default schema. If names are supplied,
// only those tables can appear in prepared statements.
func InspectStoreCompiler(ctx context.Context, db *sql.DB, kind, schema string, names ...string) (*StoreCompiler, error) {
	if db == nil {
		return nil, fmt.Errorf("inspect store schema: no database connection")
	}
	switch kind {
	case "sqlite", "postgres", "mysql", "mariadb":
	default:
		return nil, fmt.Errorf("unsupported inspected store dialect %q", kind)
	}
	info, err := introspection.GetDBInfo(ctx, db, kind, nil)
	if err != nil {
		return nil, fmt.Errorf("inspect store schema: %w", err)
	}
	return storeCompilerFromInfo(info, kind, schema, names)
}

// StoreCompilerForSource reuses discovered metadata for trusted server-owned
// statements on explicitly selected tables. It does not apply request policy.
func (g *GraphJin) StoreCompilerForSource(database, schema string, names ...string) (*StoreCompiler, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("a source row compiler requires named tables")
	}
	engine, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	source, ok := engine.GetDatabase(database)
	if !ok || source == nil || source.dbinfo == nil || source.db == nil {
		return nil, fmt.Errorf("database %q has no discovered SQL schema", database)
	}
	switch source.dbtype {
	case "sqlite", "postgres", "mysql", "mariadb":
		return storeCompilerFromInfo(source.dbinfo, source.dbtype, schema, names)
	default:
		return nil, fmt.Errorf("unsupported source row dialect %q", source.dbtype)
	}
}

func storeCompilerFromInfo(info *sdata.DBInfo, kind, schema string, names []string) (*StoreCompiler, error) {
	if schema == "" {
		schema = info.Schema
	}
	dialect := getDDLDialect(kind)
	delim := dialect.QuoteIdentifier("")[:1]
	quote := func(name string) string {
		return dialect.QuoteIdentifier(strings.ReplaceAll(name, delim, delim+delim))
	}
	var plans []StoreTableDDL
	for _, table := range info.Tables {
		if table.Schema != schema || len(names) != 0 && !slices.Contains(names, table.Name) {
			continue
		}
		qualified := quote(table.SQLName())
		if physicalSchema := table.SQLSchema(); physicalSchema != "" {
			qualified = quote(physicalSchema) + "." + qualified
		}
		var keys []string
		if pk := table.PKColNames(); len(pk) != 0 {
			keys = append(keys, strings.Join(pk, ","))
		}
		for _, col := range table.Columns {
			if col.UniqueKey && !slices.Contains(keys, col.Name) {
				keys = append(keys, col.Name)
			}
		}
		plans = append(plans, StoreTableDDL{Name: table.Name, Qualified: qualified, ti: table, keys: keys})
	}
	for _, name := range names {
		if !slices.ContainsFunc(plans, func(plan StoreTableDDL) bool { return plan.Name == name }) {
			return nil, fmt.Errorf("store table %q not found in schema %q", name, schema)
		}
	}
	return NewStoreCompiler(kind, plans), nil
}

// StoreStatement accepts positional Go arguments bound to $v1, $v2, ...
// in the document. Order and repeated references follow dialect metadata.
type StoreStatement struct {
	query                     string
	indices                   []int
	argc                      int
	mutation, returning, lock bool
	err                       error
}

// Err reports document errors without sending anything to the database.
func (s StoreStatement) Err() error { return s.err }

// Prepare compiles a service-owned GraphQL document once for this schema.
func (c *StoreCompiler) Prepare(doc string) StoreStatement {
	if v, ok := c.cache.Load(doc); ok {
		return v.(StoreStatement)
	}
	op, err := graph.Parse([]byte(doc))
	if err != nil {
		return StoreStatement{err: fmt.Errorf("parse store GraphQL: %w", err)}
	}
	return c.prepareOperation(doc, op)
}

// PrepareDocument compiles a trusted store operation without parsing it again.
// Store statements take positional parameters ($v1, $v2, ...) only.
func (c *StoreCompiler) PrepareDocument(doc Document) StoreStatement {
	op := graph.Unwrap(doc)
	if op == nil {
		return StoreStatement{err: fmt.Errorf("empty store document")}
	}
	key := doc.String()
	if v, ok := c.cache.Load(key); ok {
		return v.(StoreStatement)
	}
	return c.prepareOperation(key, *op)
}

func (c *StoreCompiler) prepareOperation(doc string, op graph.Operation) StoreStatement {
	query, md, err := c.compiler.CompileRows(c.tables, op)
	if err != nil {
		return StoreStatement{err: fmt.Errorf("compile store GraphQL: %w", err)}
	}
	s := StoreStatement{query: query, mutation: op.Type == graph.OpMutate}
	s.returning = s.mutation && op.Fields[1].Name != "affected_rows"
	for _, a := range op.Fields[0].Args {
		if a.Name == "lock" {
			s.lock = true
		}
	}
	seen := map[int]bool{}
	for _, p := range md.Params() {
		i, err := strconv.Atoi(strings.TrimPrefix(p.Name, "v"))
		if err != nil || i < 1 || p.Name != "v"+strconv.Itoa(i) {
			return StoreStatement{err: fmt.Errorf("invalid store variable %q", p.Name)}
		}
		seen[i] = true
		s.argc = max(i, s.argc)
		s.indices = append(s.indices, i-1)
	}
	if len(seen) != s.argc {
		return StoreStatement{err: fmt.Errorf("store variables must be contiguous from $v1")}
	}
	c.cache.Store(doc, s)
	return s
}

func (s StoreStatement) bind(db any, write bool, args []any) ([]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	if write != (s.mutation && !s.returning) {
		return nil, fmt.Errorf("unexpected store result type")
	}
	if _, ok := db.(*sql.Tx); s.lock && !ok {
		return nil, fmt.Errorf("store row lock requires a transaction")
	}
	if len(args) != s.argc {
		return nil, fmt.Errorf("store GraphQL expects %d arguments, got %d", s.argc, len(args))
	}
	bound := make([]any, len(s.indices))
	for i, pos := range s.indices {
		bound[i] = args[pos]
	}
	return bound, nil
}

type storeScannerError struct{ error }

func (e storeScannerError) Scan(...any) error { return e.error }

func (s StoreStatement) Row(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, args ...any) interface{ Scan(...any) error } {
	v, err := s.bind(db, false, args)
	if err != nil {
		return storeScannerError{err}
	}
	return databaseQueryRow(ctx, db, s.query, v...)
}
func (s StoreStatement) Query(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, args ...any) (*sql.Rows, error) {
	v, err := s.bind(db, false, args)
	if err != nil {
		return nil, err
	}
	return databaseQuery(ctx, db, s.query, v...)
}

type storeExecer = interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s StoreStatement) Exec(ctx context.Context, db storeExecer, args ...any) (sql.Result, error) {
	v, err := s.bind(db, true, args)
	if err != nil {
		return nil, err
	}
	return databaseExec(ctx, db, s.query, v...)
}

// ExecRevision runs a trusted single-row update. The document must match the
// primary key and expected revision and assign a fresh revision in the same
// statement. The caller supplies row scope and handles any enclosing transaction.
func (s StoreStatement) ExecRevision(ctx context.Context, db storeExecer, args ...any) error {
	result, err := s.Exec(ctx, db, args...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrRevisionConflict
	}
	return nil
}
