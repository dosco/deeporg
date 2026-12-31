package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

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
	writeStatus    SourceWriteStatus
	responseFailed bool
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
func (s *gstate) databaseOperation(roots []int32) (*graph.Operation, error) {
	op, err := s.parsedOperation()
	if err != nil {
		return nil, err
	}
	allowed := make(map[int32]bool, len(roots))
	for _, root := range roots {
		allowed[root] = true
	}
	part := *op
	part.Fields = nil
	ids := make([]int32, len(op.Fields))
	for i, field := range op.Fields {
		ids[i] = -1
		if field.ParentID == -1 {
			if !allowed[int32(i)] {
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
	sql    string
	md     psql.Metadata
	parts  []string
	values []any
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

	// Scope names in the outcome to sources available to the caller.
	if s.r.operation == qcode.QTMutation {
		for _, name := range names {
			if HasSourceAccessRestriction(c) && !SourceAccessAllowed(c, name, true) {
				break
			}
			s.sourceWrites = append(s.sourceWrites, SourceWriteOutcome{Source: name, Status: SourceWriteNotRun})
		}
		if len(s.sourceWrites) != len(names) {
			s.sourceWrites = nil
		}
	}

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
		// Once split by database the compiler cannot see alias collisions
		// between roots. Reject those before either source commits.
		op, err := s.parsedOperation()
		if err != nil {
			return err
		}
		if err := qcode.CheckDuplicateSelections(op); err != nil {
			return err
		}
		for i, name := range names {
			plan, err := states[i].planDatabaseRoots(c, name, s.dbGroups[name])
			if err != nil {
				return fmt.Errorf("database %s: %w", name, err)
			}
			plans[i] = plan
		}
		for i, plan := range plans {
			if err := states[i].bindDatabaseRoots(c, plan); err != nil {
				s.verrs = states[i].verrs
				return fmt.Errorf("database %s: %w", plan.dbName, err)
			}
		}
		// Do this once for the whole group after all binding callbacks,
		// before any source is allowed to commit independently.
		if !s.trustedReservedRole && !SourceAccessStillCurrent(c) {
			return fmt.Errorf("account source access changed before mutation")
		}
	}

	write := s.r.operation == qcode.QTMutation
	var wg sync.WaitGroup
	results := make([]dbResult, len(names))

	for i, name := range names {
		wg.Add(1)
		go func(idx int, db string) {
			defer wg.Done()
			rootState := &states[idx]
			rootState.writeStatus = SourceWriteNotRun

			ctx1, span := s.gj.spanStart(c, "Execute Parallel Root")
			span.SetAttributesString(StringAttr{"query.database", db})
			defer span.End()

			var data json.RawMessage
			var err error
			plan := plans[idx]
			if plan == nil {
				plan, err = rootState.planDatabaseRoots(ctx1, db, s.dbGroups[db])
				if err == nil {
					err = rootState.bindDatabaseRoots(ctx1, plan)
				}
			}
			if err == nil {
				data, err = rootState.runDatabaseRoots(ctx1, plan)
			}
			responseFailed := err != nil && rootState.writeStatus == SourceWriteApplied
			if err == nil && !write {
				// The root's connection has been released. Parallel roots can
				// now join each other even when pools have one connection.
				data, err = rootState.resolveDatabaseRootJoins(ctx1, plan.qc, data)
			}
			if err != nil {
				span.Error(err)
			}

			results[idx] = dbResult{
				database:       db,
				data:           data,
				writeStatus:    rootState.writeStatus,
				responseFailed: responseFailed,
				err:            err,
			}
		}(i, name)
	}

	wg.Wait()
	if write {
		// Hydrate response joins after all dispatched writes finish. A join
		// can read a row changed by another root in this same operation.
		for i := range results {
			if results[i].err != nil {
				continue
			}
			wg.Go(func() {
				rootState, result := &states[i], &results[i]
				result.data, result.err = rootState.resolveDatabaseRootJoins(c, plans[i].qc, result.data)
				result.responseFailed = result.err != nil
			})
		}
		wg.Wait()
	}
	if s.audit != nil {
		for i := range states {
			a := states[i].audit
			s.audit.Fragments = append(s.audit.Fragments, a.Fragments...)
			s.audit.Partial = s.audit.Partial || a.Partial || (len(a.Fragments) == 0 && results[i].err == nil)
		}
	}
	for i := range states {
		s.fragmentHits.Add(states[i].fragmentHits.Load())
		s.fragmentMisses.Add(states[i].fragmentMisses.Load())
	}
	for i := range s.sourceWrites {
		s.sourceWrites[i].Status = results[i].writeStatus
		s.sourceWrites[i].ResponseFailed = results[i].responseFailed
	}

	if write {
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
		if results[i].writeStatus == SourceWriteApplied {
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
func (s *gstate) planDatabaseRoots(ctx context.Context, dbName string, rootFields []int32) (*databaseRoots, error) {
	dbCtx, ok := s.gj.GetDatabase(dbName)
	if !ok || dbCtx.qcodeCompiler == nil || (dbCtx.nano == nil && dbCtx.psqlCompiler == nil) {
		return nil, fmt.Errorf("database %s has no initialized schema", dbName)
	}

	// Block mutations on read-only databases (absolute, independent of roles)
	if s.r.operation == qcode.QTMutation {
		if dbConf, ok := s.gj.conf.Resolved.Databases[dbName]; ok && dbConf.ReadOnly {
			return nil, fmt.Errorf("mutations blocked: database %s is read-only", dbName)
		}
	}

	if s.r.prepared != nil {
		if st, ok := s.preparedRead(dbName, dbCtx.qcodeCompiler, dbCtx.psqlCompiler); ok {
			if st.qc.Revision != nil {
				return nil, errCrossDatabaseTx
			}
			if err := s.gj.checkRequestSources(ctx, dbName, st.qc); err != nil {
				return nil, err
			}
			var err error
			s.databaseJoins, err = s.planDatabaseJoins(ctx, st.qc)
			return &databaseRoots{dbName: dbName, dbCtx: dbCtx, qc: st.qc, md: st.md, sql: st.sql}, err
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

	if qc.Revision != nil || qc.RequireOne {
		return nil, errCrossDatabaseTx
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
	if err := s.gj.checkStateWrites(ctx, dbName, qc, s.vmap); err != nil {
		return nil, err
	}
	s.databaseJoins, err = s.planDatabaseJoins(ctx, qc)
	if err != nil {
		return nil, err
	}
	plan := &databaseRoots{dbName: dbName, dbCtx: dbCtx, qc: qc}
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

// Bind only at execution, after Prepare. For writes, finish every source's
// validation and resolve all request variables before dispatching any root.
func (s *gstate) bindDatabaseRoots(ctx context.Context, plan *databaseRoots) error {
	qc := plan.qc
	s.applyDefaultVars(qc.Vars)
	if err := s.validateDatabaseInputs(qc); err != nil {
		return err
	}
	if err := s.databaseJoins.bind(ctx, s); err != nil {
		return err
	}
	if plan.dbCtx.nano != nil {
		return nil
	}
	pc := plan.dbCtx.psqlCompiler
	args, err := s.gj.argList(ctx, plan.md, s.vmap, s.r.requestconfig, false, pc)
	if err != nil {
		return fmt.Errorf("failed to build args for %s: %w", plan.dbName, err)
	}
	plan.parts = pc.GetDialect().SplitQuery(plan.sql)
	plan.values = args.values
	if len(plan.parts) <= 1 {
		plan.sql, plan.values, err = prepareQueryArgsForDB(plan.dbCtx.dbtype, plan.sql, plan.values)
		if err != nil {
			return fmt.Errorf("failed to prepare query args for %s: %w", plan.dbName, err)
		}
	}
	return nil
}

// runDatabaseRoots executes the bound request.
func (s *gstate) runDatabaseRoots(ctx context.Context, plan *databaseRoots) (json.RawMessage, error) {
	dbName, dbCtx, qc := plan.dbName, plan.dbCtx, plan.qc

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

	// A script runs one statement at a time, as it does for a request that
	// names one database. Handing the whole script to the driver as a single
	// string is what executeScript exists to prevent: it left a statement open
	// on a pooled connection, and with it a table lock nothing could release.
	if parts := plan.parts; len(parts) > 1 {
		conn, err := s.openSQLConnection(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get connection for %s: %w", dbName, err)
		}
		defer conn.Close() //nolint:errcheck
		defer s.trackCacheWrite(ctx, dbName, qc)()
		if dbCtx.dbtype == "sqlite" && qc.InsertConflictFallback {
			s.gj.sqliteConflictGetMu.Lock()
			defer s.gj.sqliteConflictGetMu.Unlock()
		}
		if qc.Type == qcode.QTMutation {
			s.writeStatus = SourceWriteUnknown
		}
		raw, err := s.executeScript(ctx, conn, nil, dbCtx.dbtype, parts, plan.values, qc)
		if qc.Type == qcode.QTMutation && err == nil {
			s.writeStatus = SourceWriteApplied
		}
		if err == sql.ErrNoRows {
			// An empty intermediate result stops the script before later
			// writes. Preserve the empty response and the uncertain outcome.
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
	querySQL, queryArgs := plan.sql, plan.values

	cacheKey := s.dbFragmentKey(ctx, fragmentKindDBRoot, dbName, querySQL, queryArgs, qc)
	produce := func(c context.Context, useConn *sql.Conn) ([]byte, error) {
		if qc.Type == qcode.QTMutation {
			s.writeStatus = SourceWriteUnknown
		}
		raw, err := scanJSONRow(c, dbCtx.dbtype, useConn, nil, querySQL, queryArgs)
		if qc.Type == qcode.QTMutation && (err == nil || err == sql.ErrNoRows) {
			s.writeStatus = SourceWriteApplied
		}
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
		refreshConn, err := s.openSQLConnection(c)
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

	conn, err := s.openSQLConnection(ctx)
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
