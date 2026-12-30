package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/jsn"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// execDatabaseJoins fetches data from other databases for cross-database relationships.
// This is similar to execRemoteJoin but for in-process database calls rather than HTTP.
func (s *gstate) execDatabaseJoins(c context.Context) (err error) {
	// Find fields that need cross-database joins
	fids, sfmap, err := s.databaseJoinFieldIds()
	if err != nil {
		return
	}

	if len(fids) == 0 {
		return nil
	}

	// Extract the parent IDs from the result data
	from := jsn.Get(s.data, fids)
	if len(from) == 0 {
		return nil // No IDs to join on
	}

	// Execute queries against target databases and get replacement data
	to, err := s.resolveDatabaseJoins(c, from, sfmap)
	if err != nil {
		return
	}

	// Replace placeholders in the result with actual data
	var ob bytes.Buffer
	if err = jsn.Replace(&ob, s.data, from, to); err != nil {
		return
	}
	s.data = ob.Bytes()
	return
}

// resolveDatabaseJoins executes queries against target databases for cross-DB relationships.
func (s *gstate) resolveDatabaseJoins(
	ctx context.Context,
	from []jsn.Field,
	sfmap map[string]*qcode.Select,
) ([]jsn.Field, error) {
	selects := s.cs.st.qc.Selects

	// Replacement data for the marked insertion points
	to := make([]jsn.Field, len(from))

	var wg sync.WaitGroup
	wg.Add(len(from))

	var cerr error
	var cerrMutex sync.Mutex
	audits := s.audit.joins(s.cs.st.qc)

	for i, id := range from {
		// Use the json key to find the related Select object
		sel, ok := sfmap[string(id.Key)]
		if !ok {
			return nil, fmt.Errorf("invalid database join field key")
		}
		p := selects[sel.ParentID]

		// Get the target database context
		targetDB := sel.Database
		if targetDB == "" {
			targetDB = sel.Ti.Database
		}

		dbCtx, ok := s.gj.databases[targetDB]
		if !ok {
			return nil, fmt.Errorf("database not found: %s", targetDB)
		}

		// Extract parent ID value. Keep the raw JSON token around so a string
		// primary key like "null" is not confused with a JSON null.
		rawIDVal := bytes.TrimSpace(id.Value)
		idVal := jsn.Value(rawIDVal)

		go func(n int, idVal, rawIDVal []byte, sel *qcode.Select, dbCtx *dbContext, parentTable string) {
			defer wg.Done()

			// Handle null/empty parent IDs gracefully
			if len(idVal) == 0 || bytes.Equal(rawIDVal, []byte("null")) {
				to[n] = jsn.Field{Key: []byte(sel.FieldName), Value: []byte("null")}
				return
			}

			ctx1, span := s.gj.spanStart(ctx, "Execute Database Join")
			if span.IsRecording() {
				span.SetAttributesString(
					StringAttr{"join.database", dbCtx.name},
					StringAttr{"join.table", sel.Table},
					StringAttr{"join.parent_table", parentTable},
				)
			}

			b, err := s.executeDatabaseJoinQuery(ctx1, dbCtx, sel, idVal, audits.slot(sel))
			if err != nil {
				cerrMutex.Lock()
				cerr = fmt.Errorf("database join %s.%s: %w", dbCtx.name, sel.Table, err)
				spanErr := cerr
				cerrMutex.Unlock()
				span.Error(spanErr)
			}
			span.End()

			if err != nil {
				return
			}

			// Unwrap root JSON object: {"orders": [...]} -> [...]
			b = jsn.Strip(b, [][]byte{[]byte(sel.Table)})

			to[n] = jsn.Field{Key: []byte(sel.FieldName), Value: b}
		}(i, idVal, rawIDVal, sel, dbCtx, p.Table)
	}

	wg.Wait()
	audits.merge(s.audit)
	return to, cerr
}

// executeDatabaseJoinQuery executes a query against a target database for a cross-DB join.
// It builds a GraphQL sub-query for the child table filtered by the parent ID,
// compiles it using the target database's compilers, and executes it.
func (s *gstate) executeDatabaseJoinQuery(
	ctx context.Context,
	dbCtx *dbContext,
	sel *qcode.Select,
	parentID []byte,
	audit *auditJoin,
) ([]byte, error) {
	selects := s.cs.st.qc.Selects

	// Build a GraphQL sub-query for the child table
	fkCol := sel.Rel.Left.Col
	subQuery := buildChildGraphQLQuery(sel, selects, fkCol, parentID)

	// Compile QCode using the target database's compiler
	qc, err := dbCtx.qcodeCompiler.Compile(subQuery, nil, s.role, s.r.namespace)
	if err != nil {
		return nil, fmt.Errorf("qcode compile failed: %w", err)
	}

	if err := s.gj.checkRequestSources(ctx, dbCtx.name, qc); err != nil {
		return nil, err
	}

	if dbCtx.nano != nil {
		raw, err := s.renderNanoDBQuery(ctx, dbCtx, qc)
		audit.database(s.cs.st.qc, qc, sel, dbCtx, false, err)
		if err == nil && len(raw) == 0 {
			if sel.Singular {
				raw = []byte(`{"` + sel.Table + `": null}`)
			} else {
				raw = []byte(`{"` + sel.Table + `": []}`)
			}
		}
		return raw, err
	}

	// Compile to SQL using the target database's SQL compiler
	var sqlBuf bytes.Buffer
	md, err := dbCtx.psqlCompiler.Compile(&sqlBuf, qc)
	if err != nil {
		return nil, fmt.Errorf("sql compile failed: %w", err)
	}

	// Get a connection from the target database pool
	conn, err := dbCtx.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection: %w", err)
	}
	defer conn.Close() //nolint:errcheck

	// Build argument list
	args, err := s.gj.argList(ctx, md, nil, s.r.requestconfig, false, dbCtx.psqlCompiler)
	if err != nil {
		return nil, fmt.Errorf("failed to build args: %w", err)
	}

	// Execute the query
	var data []byte
	querySQL, queryArgs, err := prepareQueryArgsForDB(dbCtx.dbtype, sqlBuf.String(), args.values)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare query args: %w", err)
	}

	cacheKey := s.dbFragmentKey(ctx, fragmentKindDBJoin, dbCtx.name, querySQL, queryArgs, qc)
	produce := func(c context.Context, useConn *sql.Conn) ([]byte, error) {
		raw, err := scanJSONRow(c, dbCtx.dbtype, useConn, nil, querySQL, queryArgs)
		if err == sql.ErrNoRows {
			if sel.Singular {
				raw = []byte(`{"` + sel.Table + `": null}`)
			} else {
				raw = []byte(`{"` + sel.Table + `": []}`)
			}
		} else if err != nil {
			return nil, fmt.Errorf("query execution failed: %w", err)
		}
		return raw, nil
	}

	if cached, ok := s.fragmentCacheGet(ctx, cacheKey, func() ([]byte, []RowRef, CacheEntryOptions, error) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), swrRefreshTimeout)
		defer cancel()
		refreshConn, err := dbCtx.db.Conn(c)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		defer refreshConn.Close() //nolint:errcheck
		data, err := produce(c, refreshConn)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		cachedData, refs, err := s.processDBFragmentForCache(dbCtx.name, qc, data)
		return cachedData, refs, CacheEntryOptions{}, err
	}); ok {
		audit.database(s.cs.st.qc, qc, sel, dbCtx, true, nil)
		return cached, nil
	}

	fillCtx := s.beginFragmentFill(ctx, cacheKey)
	start := time.Now()
	data, err = produce(ctx, conn)
	audit.database(s.cs.st.qc, qc, sel, dbCtx, false, err)
	if err != nil {
		return nil, err
	}
	if cachedData, refs, perr := s.processDBFragmentForCache(dbCtx.name, qc, data); perr == nil {
		s.fragmentCacheSet(fillCtx, cacheKey, cachedData, refs, start, CacheEntryOptions{})
	}

	return data, nil
}

// buildChildGraphQLQuery constructs a GraphQL query for a cross-database child table.
// For example: query { orders(where: {user_id: {eq: 42}}) { id total items { name qty } } }
func buildChildGraphQLQuery(sel *qcode.Select, selects []qcode.Select, fkCol sdata.DBColumn, parentID []byte) []byte {
	return buildDatabaseJoinQuery(sel, selects, fkCol, parentID, false)
}

func buildDatabaseJoinQuery(sel *qcode.Select, selects []qcode.Select, fkCol sdata.DBColumn, parentID []byte, planOnly bool) []byte {
	var buf bytes.Buffer

	buf.WriteString("query { ")
	buf.WriteString(sel.Table)

	// Add WHERE filter on the FK column matching the parent ID
	buf.WriteString("(where: {")
	buf.WriteString(fkCol.Name)
	buf.WriteString(": {eq: ")
	if planOnly {
		buf.WriteString("$gj_dependency_key")
	} else {
		writeGraphQLLiteral(&buf, fkCol, parentID)
	}
	buf.WriteString("}})")

	// Write the requested fields
	buf.WriteString(" { ")
	writeSelectFields(&buf, sel, selects)
	buf.WriteString(" }")

	buf.WriteString(" }")
	return buf.Bytes()
}

func writeGraphQLLiteral(buf *bytes.Buffer, col sdata.DBColumn, val []byte) {
	s := strings.TrimSpace(string(val))
	if s == "" {
		buf.WriteString("null")
		return
	}

	if isGraphQLStringColumnType(col.Type) {
		writeGraphQLStringLiteral(buf, s)
		return
	}

	if isJSONStringLiteral(s) || isBareGraphQLLiteral(s) {
		buf.WriteString(s)
		return
	}

	writeGraphQLStringLiteral(buf, s)
}

func writeGraphQLStringLiteral(buf *bytes.Buffer, s string) {
	if isJSONStringLiteral(s) {
		buf.WriteString(s)
		return
	}

	b, err := json.Marshal(s)
	if err != nil {
		buf.WriteString("null")
		return
	}
	buf.Write(b)
}

func isJSONStringLiteral(s string) bool {
	if len(s) < 2 || s[0] != '"' {
		return false
	}

	var v string
	return json.Unmarshal([]byte(s), &v) == nil
}

func isBareGraphQLLiteral(s string) bool {
	switch s {
	case "null", "true", "false":
		return true
	}

	return isGraphQLNumberLiteral(s)
}

func isGraphQLNumberLiteral(s string) bool {
	if s == "" || strings.HasPrefix(s, "+") {
		return false
	}

	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case i == 0 && r == '-':
		case r == '.' || r == 'e' || r == 'E' || r == '+':
		default:
			return false
		}
	}

	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

func isGraphQLStringColumnType(typ string) bool {
	t := strings.ToLower(strings.TrimSpace(typ))
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}

	switch t {
	case "text", "varchar", "char", "character", "character varying",
		"uuid", "uniqueidentifier", "citext", "bpchar", "clob", "nclob",
		"date", "time", "timetz", "timestamp", "timestamptz", "datetime",
		"json", "jsonb", "xml",
		"string":
		return true
	}

	return strings.HasPrefix(t, "varchar") ||
		strings.HasPrefix(t, "nvarchar") ||
		strings.HasPrefix(t, "char") ||
		strings.HasPrefix(t, "nchar") ||
		strings.HasPrefix(t, "text") ||
		strings.HasPrefix(t, "ntext") ||
		strings.HasSuffix(t, "text") ||
		strings.HasPrefix(t, "time") ||
		strings.HasPrefix(t, "timestamp") ||
		strings.HasPrefix(t, "datetime")
}

// writeSelectFields writes the field list for a Select, recursing into children.
func writeSelectFields(buf *bytes.Buffer, sel *qcode.Select, selects []qcode.Select) {
	first := true
	for _, f := range sel.Fields {
		if !first {
			buf.WriteString(" ")
		}
		first = false
		writeDatabaseJoinFieldName(buf, &f)
	}

	// Recurse into child selects (nested relationships within the same target DB)
	for _, cid := range sel.Children {
		csel := &selects[cid]
		// Skip independent cross-database join children. When the parent is
		// already a database-join select, its children are passthrough fields for
		// the target database subquery and must be preserved.
		if sel.SkipRender != qcode.SkipTypeDatabaseJoin &&
			(csel.SkipRender == qcode.SkipTypeDatabaseJoin || csel.SkipRender == qcode.SkipTypeRemote) {
			continue
		}
		if !first {
			buf.WriteString(" ")
		}
		first = false
		writeDatabaseJoinFieldName(buf, &csel.Field)
		buf.WriteString(" { ")
		writeSelectFields(buf, csel, selects)
		buf.WriteString(" }")
	}
}

func writeDatabaseJoinFieldName(buf *bytes.Buffer, field *qcode.Field) {
	buf.WriteString(field.FieldName)
	if field.SourceName != "" {
		buf.WriteString(": ")
		buf.WriteString(field.SourceName)
	}
}

// databaseJoinFieldIds finds fields that require cross-database joins.
func (s *gstate) databaseJoinFieldIds() ([][]byte, map[string]*qcode.Select, error) {
	if s.cs == nil || s.cs.st.qc == nil {
		return nil, nil, nil
	}

	selects := s.cs.st.qc.Selects

	// List of keys to extract from the db json response
	fm := make([][]byte, 0)

	// Mapping between extracted key and Select object
	sm := make(map[string]*qcode.Select)

	for i, sel := range selects {
		if sel.SkipRender != qcode.SkipTypeDatabaseJoin {
			continue
		}

		// The placeholder field name that was inserted during SQL generation
		placeholderKey := fmt.Sprintf("__%s_db_join", sel.FieldName)
		fm = append(fm, []byte(placeholderKey))
		sm[placeholderKey] = &selects[i]
	}

	return fm, sm, nil
}

// countDatabaseJoins returns the number of cross-database joins in a QCode.
func countDatabaseJoins(qc *qcode.QCode) int32 {
	var count int32
	for _, sel := range qc.Selects {
		if sel.SkipRender == qcode.SkipTypeDatabaseJoin {
			count++
		}
	}
	return count
}

// groupSelectsByDatabase groups root-level selects by their target database.
// This is used for parallel execution of queries to different databases.
type dbGroup struct {
	database string
	selects  []int32 // Indices into QCode.Selects
}

func (s *gstate) groupSelectsByDatabase() []dbGroup {
	if s.cs == nil || s.cs.st.qc == nil {
		return nil
	}

	qc := s.cs.st.qc
	byDB := make(map[string][]int32)

	// Group root selects by database
	for _, rootID := range qc.Roots {
		sel := qc.Selects[rootID]
		db := sel.Database
		if db == "" {
			db = sel.Ti.Database
		}
		if db == "" {
			db = s.gj.defaultDB
		}
		byDB[db] = append(byDB[db], rootID)
	}

	// Convert map to slice
	groups := make([]dbGroup, 0, len(byDB))
	for db, sels := range byDB {
		groups = append(groups, dbGroup{database: db, selects: sels})
	}

	return groups
}

// dbResult holds the result from executing a query against one database.
type dbResult struct {
	database       string
	data           json.RawMessage
	fragmentHits   int64
	fragmentMisses int64
	applied        bool
	err            error
}

// mergeRootResults merges results from multiple databases into a single JSON response.
// Root-level results are JSON objects that need to be combined.
func (s *gstate) mergeRootResults(results []dbResult) error {
	// Check for errors first
	for _, r := range results {
		if r.err != nil {
			return fmt.Errorf("database %s: %w", r.database, r.err)
		}
	}

	if len(results) == 0 {
		return nil
	}

	if len(results) == 1 {
		s.data = results[0].data
		return nil
	}

	// Merge multiple JSON objects into one
	// Each result is a JSON object like {"users": [...]}
	// We want to combine them into {"users": [...], "orders": [...], ...}
	merged := make(map[string]json.RawMessage)

	for _, r := range results {
		if len(r.data) == 0 {
			continue
		}

		var obj map[string]json.RawMessage
		if err := json.Unmarshal(r.data, &obj); err != nil {
			return fmt.Errorf("failed to parse result from %s: %w", r.database, err)
		}

		for k, v := range obj {
			if _, exists := merged[k]; exists {
				return fmt.Errorf("duplicate key '%s' in multi-database result", k)
			}
			merged[k] = v
		}
	}

	data, err := json.Marshal(merged)
	if err != nil {
		return fmt.Errorf("failed to marshal merged result: %w", err)
	}

	s.data = data
	return nil
}

// isMultiDB returns true if the engine is configured for multiple databases.
func (gj *graphjinEngine) isMultiDB() bool {
	return len(gj.databases) > 1
}

// databaseOperation keeps directives, variables and expanded fragments intact.
// Fields arrive parent first. Rebuild the indices for each database without
// serializing the tree or modifying the request shared by parallel readers.
func (s *gstate) databaseOperation(roots []string) (*graph.Operation, error) {
	op, err := s.parsedOperation()
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(roots))
	for _, root := range roots {
		allowed[root] = true
	}
	part := *op
	part.Fields = nil
	ids := make([]int32, len(op.Fields))
	for i, field := range op.Fields {
		ids[i] = -1
		if field.ParentID == -1 {
			if !allowed[field.Name] {
				continue
			}
		} else {
			field.ParentID = ids[field.ParentID]
			if field.ParentID == -1 {
				continue
			}
			parent := &part.Fields[field.ParentID]
			parent.Children = append(parent.Children, int32(len(part.Fields)))
		}
		field.ID = int32(len(part.Fields))
		field.Children = nil
		ids[i] = field.ID
		part.Fields = append(part.Fields, field)
	}
	return &part, nil
}

// databaseRoots is one database's share of a request that names several: its
// roots compiled and cleared to run, with nothing sent to the database yet.
type databaseRoots struct {
	dbName string
	dbCtx  *dbContext
	qc     *qcode.QCode
	vars   map[string]json.RawMessage
	sql    string
	md     psql.Metadata
}

func (s *gstate) authorizeParallelRoots(c context.Context) error {
	if s.management {
		return fmt.Errorf("installation authority applies only to installation management roots")
	}
	if err := s.authorizeDataRole(c); err != nil {
		return err
	}
	// Each root gets a different connection. None can participate in the
	// caller's transaction, so reject the whole request before dispatch.
	if s.tx() != nil {
		return errCrossDatabaseTx
	}
	if !s.multiDB || len(s.dbGroups) == 0 {
		return fmt.Errorf("executeParallelRoots called without multi-DB configuration")
	}

	return nil
}

// executeParallelRoots executes root-level queries to different databases in parallel
// and merges the results.
func (s *gstate) executeParallelRoots(c context.Context) error {
	if err := s.authorizeParallelRoots(c); err != nil {
		return err
	}
	// A fixed order, so the same request always reports the same error.
	names := make([]string, 0, len(s.dbGroups))
	for name := range s.dbGroups {
		names = append(names, name)
	}
	sort.Strings(names)

	states := make([]gstate, len(names))
	plans := make([]*databaseRoots, len(names))
	for i, name := range names {
		states[i] = s.cloneForDatabaseRoot(name)
		if s.audit != nil {
			states[i].audit = &ExecutionAudit{}
		}
	}

	// A mutation is checked whole before any of it runs. The databases share
	// no transaction, so a half that is going to be refused (a read-only
	// database or table, a field that does not compile) has to be found while
	// the other halves can still be left unwritten. Running them all at once
	// and reporting afterwards committed the allowed half of a mutation the
	// caller was then told had been blocked.
	if s.r.operation == qcode.QTMutation {
		if err := s.systemRootsMixedError(names); err != nil {
			return err
		}
		for i, name := range names {
			plan, err := states[i].planDatabaseRoots(c, name, s.dbGroups[name])
			if err != nil {
				return fmt.Errorf("database %s: %w", name, err)
			}
			plans[i] = plan
		}
	}

	var wg sync.WaitGroup
	results := make([]dbResult, len(names))

	for i, name := range names {
		wg.Add(1)
		go func(idx int, db string) {
			defer wg.Done()
			rootState := &states[idx]

			ctx1, span := s.gj.spanStart(c, "Execute Parallel Root")
			span.SetAttributesString(StringAttr{"query.database", db})
			defer span.End()

			var data json.RawMessage
			var err error
			plan := plans[idx]
			if plan == nil {
				plan, err = rootState.planDatabaseRoots(ctx1, db, s.dbGroups[db])
			}
			if err == nil {
				data, err = rootState.runDatabaseRoots(ctx1, plan)
			}
			applied := err == nil && s.r.operation == qcode.QTMutation
			if err == nil {
				// Release the root's connection before taking a connection
				// from another pool. Parallel roots can join each other.
				data, err = rootState.resolveDatabaseRootJoins(ctx1, plan.qc, data)
			}
			if err != nil {
				span.Error(err)
			}

			results[idx] = dbResult{
				database:       db,
				data:           data,
				fragmentHits:   rootState.fragmentHits.Load(),
				fragmentMisses: rootState.fragmentMisses.Load(),
				applied:        applied,
				err:            err,
			}
		}(i, name)
	}

	wg.Wait()
	if s.audit != nil {
		for i := range states {
			a := states[i].audit
			s.audit.Fragments = append(s.audit.Fragments, a.Fragments...)
			s.audit.Partial = s.audit.Partial || a.Partial || (len(a.Fragments) == 0 && results[i].err == nil)
		}
	}
	for _, result := range results {
		if result.fragmentHits != 0 {
			s.fragmentHits.Add(result.fragmentHits)
		}
		if result.fragmentMisses != 0 {
			s.fragmentMisses.Add(result.fragmentMisses)
		}
	}
	if s.r.operation == qcode.QTMutation {
		if err := partlyAppliedMutationError(results); err != nil {
			return err
		}
	}
	return s.mergeRootResults(results)
}

// partlyAppliedMutationError reports which writes stand when any source
// fails. A source can also commit before a join needed for its response fails.
func partlyAppliedMutationError(results []dbResult) error {
	var failed *dbResult
	var applied []string
	for i := range results {
		if results[i].applied {
			applied = append(applied, results[i].database)
		}
		if failed == nil && results[i].err != nil {
			failed = &results[i]
		}
	}
	if failed == nil || len(applied) == 0 {
		return nil
	}
	return fmt.Errorf("database %s: %w; the writes this mutation made to database %s were applied and are not rolled back",
		failed.database, failed.err, strings.Join(applied, ", "))
}

// planDatabaseRoots builds a sub-query for the specified root fields and
// compiles it with the target database's compilers. It makes every refusal
// that can be made without the database, and sends the database nothing.
func (s *gstate) planDatabaseRoots(ctx context.Context, dbName string, rootFields []string) (*databaseRoots, error) {
	dbCtx, ok := s.gj.GetDatabase(dbName)
	if !ok {
		return nil, fmt.Errorf("database not found: %s", dbName)
	}

	// Block mutations on read-only databases (absolute, independent of roles)
	if s.r.operation == qcode.QTMutation {
		if dbConf, ok := s.gj.conf.Resolved.Databases[dbName]; ok && dbConf.ReadOnly {
			return nil, fmt.Errorf("mutations blocked: database %s is read-only", dbName)
		}
	}

	if s.r.prepared != nil {
		if st, ok := s.preparedRead(dbName, dbCtx.qcodeCompiler, dbCtx.psqlCompiler); ok {
			if err := s.gj.checkRequestSources(ctx, dbName, st.qc); err != nil {
				return nil, err
			}
			return &databaseRoots{dbName: dbName, dbCtx: dbCtx, qc: st.qc, md: st.md, sql: st.sql, vars: s.vmap}, nil
		}
	}
	// Build a sub-query with only this database's root fields
	subQuery, err := s.databaseOperation(rootFields)
	if err != nil {
		return nil, fmt.Errorf("failed to build sub-query for %s: %w", dbName, err)
	}

	// Compile QCode
	var vars map[string]json.RawMessage
	if len(s.r.aschema) != 0 {
		vars = s.r.aschema
	} else {
		vars = s.vmap
	}

	qc, err := dbCtx.qcodeCompiler.CompileOperation(subQuery, vars, s.role, s.r.namespace)
	if err != nil {
		return nil, fmt.Errorf("qcode compile failed for %s: %w", dbName, err)
	}

	// A read-only table is read-only whichever databases the rest of the
	// mutation names.
	if s.r.operation == qcode.QTMutation {
		if table, ok := s.gj.readOnlyRoot(dbName, qc); ok {
			return nil, fmt.Errorf("mutations blocked: table %s is read-only", table)
		}
	}

	// Validate every database's rows during preflight. The saved example
	// determines the SQL shape, but only the request supplies values.
	if err := s.validateSavedMutation(qc); err != nil {
		return nil, err
	}
	if qc.InlineMutationVariables && len(s.r.aschema) != 0 {
		qc, err = dbCtx.qcodeCompiler.CompileOperation(subQuery, s.vmap, s.role, s.r.namespace)
		if err != nil {
			return nil, fmt.Errorf("qcode compile failed for %s: %w", dbName, err)
		}
	}
	if err := s.gj.checkRequestSources(ctx, dbName, qc); err != nil {
		return nil, err
	}
	plan := &databaseRoots{dbName: dbName, dbCtx: dbCtx, qc: qc, vars: s.vmap}
	if dbCtx.nano == nil {
		var sqlBuf bytes.Buffer
		if plan.md, err = dbCtx.psqlCompiler.Compile(&sqlBuf, qc); err != nil {
			return nil, fmt.Errorf("sql compile failed for %s: %w", dbName, err)
		}
		plan.sql = sqlBuf.String()
	}
	if s.r.prepared != nil {
		s.rememberRead(dbName, dbCtx.qcodeCompiler, dbCtx.psqlCompiler, stmt{role: s.role, qc: qc, md: plan.md, sql: plan.sql})
	}
	return plan, nil
}

// runDatabaseRoots executes what planDatabaseRoots compiled.
func (s *gstate) runDatabaseRoots(ctx context.Context, plan *databaseRoots) (json.RawMessage, error) {
	dbName, dbCtx, qc := plan.dbName, plan.dbCtx, plan.qc
	db, psqlCompiler := dbCtx.db, dbCtx.psqlCompiler

	if dbCtx.nano != nil {
		raw, err := s.renderNanoDBQuery(ctx, dbCtx, qc)
		s.audit.plan(dbName, "nanodb", qc, false, err)
		if err != nil {
			return nil, fmt.Errorf("nanodb query failed for %s: %w", dbName, err)
		}
		encrypted, _, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
		if err != nil {
			return nil, fmt.Errorf("encryption failed for %s: %w", dbName, err)
		}
		return encrypted, nil
	}

	// Build argument list
	args, err := s.gj.argList(ctx, plan.md, plan.vars, s.r.requestconfig, false, psqlCompiler)
	if err != nil {
		return nil, fmt.Errorf("failed to build args for %s: %w", dbName, err)
	}

	// A script runs one statement at a time, as it does for a request that
	// names one database. Handing the whole script to the driver as a single
	// string is what executeScript exists to prevent: it left a statement open
	// on a pooled connection, and with it a table lock nothing could release.
	if parts := psqlCompiler.GetDialect().SplitQuery(plan.sql); len(parts) > 1 {
		conn, err := db.Conn(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection for %s: %w", dbName, err)
		}
		defer conn.Close() //nolint:errcheck
		defer s.trackCacheWrite(ctx, dbName, qc)()
		if dbCtx.dbtype == "sqlite" && qc.InsertConflictFallback {
			s.gj.sqliteConflictGetMu.Lock()
			defer s.gj.sqliteConflictGetMu.Unlock()
		}
		raw, err := s.executeScript(ctx, conn, nil, dbCtx.dbtype, parts, args.values, qc)
		if err == sql.ErrNoRows {
			return json.RawMessage(`{}`), nil
		}
		if err != nil {
			return nil, fmt.Errorf("query execution failed for %s: %w", dbName, err)
		}
		encrypted, _, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
		if err != nil {
			return nil, fmt.Errorf("encryption failed for %s: %w", dbName, err)
		}
		return encrypted, nil
	}

	// Execute query
	var data []byte
	querySQL, queryArgs, err := prepareQueryArgsForDB(dbCtx.dbtype, plan.sql, args.values)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare query args for %s: %w", dbName, err)
	}

	cacheKey := s.dbFragmentKey(ctx, fragmentKindDBRoot, dbName, querySQL, queryArgs, qc)
	produce := func(c context.Context, useConn *sql.Conn) ([]byte, error) {
		raw, err := scanJSONRow(c, dbCtx.dbtype, useConn, nil, querySQL, queryArgs)
		if err == sql.ErrNoRows {
			return json.RawMessage(`{}`), nil
		}
		if err != nil {
			return nil, fmt.Errorf("query execution failed for %s: %w", dbName, err)
		}
		encrypted, _, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
		if err != nil {
			return nil, fmt.Errorf("encryption failed for %s: %w", dbName, err)
		}
		return encrypted, nil
	}

	if cached, ok := s.fragmentCacheGet(ctx, cacheKey, func() ([]byte, []RowRef, CacheEntryOptions, error) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), swrRefreshTimeout)
		defer cancel()
		refreshConn, err := db.Conn(c)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		defer refreshConn.Close() //nolint:errcheck
		data, err := produce(c, refreshConn)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		cachedData, refs, err := s.processDBFragmentForCache(dbName, qc, data)
		return cachedData, refs, CacheEntryOptions{}, err
	}); ok {
		s.audit.plan(dbName, "database", qc, true, nil)
		return cached, nil
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get connection for %s: %w", dbName, err)
	}
	defer conn.Close() //nolint:errcheck
	defer s.trackCacheWrite(ctx, dbName, qc)()
	fillCtx := s.beginFragmentFill(ctx, cacheKey)
	start := time.Now()
	data, err = produce(ctx, conn)
	s.audit.plan(dbName, "database", qc, false, err)
	if err != nil {
		return nil, err
	}
	if cachedData, refs, perr := s.processDBFragmentForCache(dbName, qc, data); perr == nil {
		s.fragmentCacheSet(fillCtx, cacheKey, cachedData, refs, start, CacheEntryOptions{})
	}

	return data, nil
}

func (s *gstate) resolveDatabaseRootJoins(
	ctx context.Context,
	qc *qcode.QCode,
	data json.RawMessage,
) (json.RawMessage, error) {
	if qc == nil || len(data) == 0 {
		return data, nil
	}
	joins := countDatabaseJoins(qc) != 0
	if qc.Remotes == 0 && !joins {
		return data, nil
	}
	s.cs = &cstate{st: stmt{qc: qc}}
	s.data = data
	if qc.Remotes != 0 {
		s.data = injectRemoteMarkers(data, qc)
		if err := s.execRemoteJoin(ctx); err != nil {
			return nil, err
		}
	}
	if joins {
		if err := s.execDatabaseJoins(ctx); err != nil {
			return nil, err
		}
	}
	return s.data, nil
}
