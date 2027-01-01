package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

type gstate struct {
	journal operationJournal
	gj      *graphjinEngine
	r       GraphqlReq
	cs      *cstate
	audit   *ExecutionAudit
	vmap    map[string]json.RawMessage
	data    []byte
	dhash   [sha256.Size]byte
	role    string
	// trustedReservedRole is true only when a service-installed authorizer
	// allowed a reserved role for this exact request context.
	trustedReservedRole bool
	management          bool
	verrs               []qcode.ValidErr
	// database is the target database name for multi-database support.
	// Empty selects the default database source.
	database string
	// multiDB is true when the query spans multiple databases and requires
	// parallel execution with result merging.
	multiDB bool
	// Keep the root indices, since aliases of one table can target different databases.
	dbGroups       map[string][]int32
	databaseJoins  *databaseJoinTree
	joinMemo       *sync.Map
	sourceWrites   []SourceWriteOutcome
	dataExtensions *ResultExtensions
	freshRead      bool
	writeStatus    SourceWriteStatus
	// Per-request visibility checks for projected managed roots, by select ID.
	nanoFilters map[int32]func(NanoRow) bool

	// Cache-related fields
	cacheKey       string    // Cache key for this query
	queryStarted   time.Time // When query started (for race condition detection)
	cacheHit       bool      // True if response was served from cache
	skipCache      bool      // True if caching should be skipped for this query
	fragmentHits   atomic.Int64
	fragmentMisses atomic.Int64
}

type cstate struct {
	st stmt
}

type stmt struct {
	revision *psql.RevisionPlan
	match    *psql.MatchPlan
	role     string
	roc      *Role
	qc       *qcode.QCode
	md       psql.Metadata
	sql      string
}

func newGState(c context.Context, gj *graphjinEngine, r GraphqlReq) (s gstate, err error) {
	s.gj = gj
	s.r = r

	s.role, s.trustedReservedRole = gj.initialRequestRole(c)
	if role := s.requestManagementRole(c); role != "" {
		s.role, s.management = role, true
	}

	// convert variable json to a go map also decrypted encrypted values
	if len(r.vars) != 0 {
		var vars json.RawMessage
		vars, err = decryptValues(r.vars, decPrefix, s.gj.encryptionKey)
		if err != nil {
			return
		}

		s.vmap = make(map[string]json.RawMessage, 5)
		if err = json.Unmarshal(vars, &s.vmap); err != nil {
			return
		}
	}
	return
}

func (gj *graphjinEngine) initialRequestRole(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "anon", false
	}
	if gj != nil && gj.conf != nil {
		candidates := contextIdentityRoles(ctx)
		if len(candidates) != 0 {
			resolve := gj.firstConfiguredRole
			if gj.conf.roleUnionEnabled() {
				resolve = gj.unionConfiguredRoles
			}
			if role, trusted := resolve(ctx, candidates); role != "" {
				return role, trusted
			}
		}
	}
	if v, ok := ctx.Value(UserRoleKey).(string); ok && strings.TrimSpace(v) != "" {
		if role, trusted := gj.requestRole(ctx, v); role != "" {
			return role, trusted
		}
	}
	switch ctx.Value(UserIDKey).(type) {
	case string, int, int64:
		return "user", false
	default:
		return "anon", false
	}
}

func contextIdentityRoles(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	switch roles := ctx.Value(IdentityRolesKey).(type) {
	case []string:
		return roles
	case []interface{}:
		out := make([]string, 0, len(roles))
		for _, role := range roles {
			if s, ok := role.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(roles) == "" {
			return nil
		}
		return []string{roles}
	default:
		return nil
	}
}

func (gj *graphjinEngine) firstConfiguredRole(ctx context.Context, candidates []string) (string, bool) {
	if gj == nil || gj.conf == nil || len(candidates) == 0 {
		return "", false
	}
	trusted := make(map[string]bool, len(candidates))
	cset := make(map[string]struct{}, len(candidates))
	for _, role := range candidates {
		role, ok := gj.requestRole(ctx, role)
		if role != "" {
			key := strings.ToLower(role)
			cset[key] = struct{}{}
			trusted[key] = ok
		}
	}
	for _, role := range gj.conf.Roles {
		name := strings.ToLower(strings.TrimSpace(role.Name))
		if _, ok := cset[name]; ok {
			return role.Name, trusted[name]
		}
	}
	for _, name := range []string{"user", "anon"} {
		if _, ok := cset[name]; ok {
			return name, false
		}
	}
	return "", false
}

// IsReservedRoleName reports whether a role name is reserved for GraphJin
// internals and must not be accepted from request-controlled identity data.
func IsReservedRoleName(role string) bool {
	return isReservedRoleName(role)
}

func isReservedRoleName(role string) bool {
	return strings.HasPrefix(strings.TrimSpace(role), "__")
}

func (gj *graphjinEngine) requestRole(ctx context.Context, role string) (string, bool) {
	role = strings.TrimSpace(role)
	if role == "" {
		return "", false
	}
	if !isReservedRoleName(role) {
		return role, false
	}
	if gj != nil && gj.reservedRoleAuthorizer != nil && gj.reservedRoleAuthorizer(ctx, role) {
		return role, true
	}
	return "", false
}

func (gj *graphjinEngine) requestRoleOrDefault(ctx context.Context, role, fallback string) (string, bool) {
	if role, trusted := gj.requestRole(ctx, role); role != "" {
		return role, trusted
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" || isReservedRoleName(fallback) {
		fallback = "user"
	}
	return fallback, false
}

func (s *gstate) cloneForDatabaseRoot(dbName string) gstate {
	return gstate{
		gj:                  s.gj,
		r:                   cloneGraphqlReq(s.r),
		vmap:                cloneRawMessageMap(s.vmap),
		role:                s.role,
		trustedReservedRole: s.trustedReservedRole,
		database:            dbName,
		skipCache:           s.skipCache,
	}
}

func (s *gstate) pollGState(vmap map[string]json.RawMessage) gstate {
	return gstate{
		gj:                  s.gj,
		r:                   cloneGraphqlReq(s.r),
		cs:                  s.cs,
		vmap:                cloneRawMessageMap(vmap),
		role:                s.role,
		trustedReservedRole: s.trustedReservedRole,
		database:            s.database,
		skipCache:           true,
	}
}

func cloneGraphqlReq(r GraphqlReq) GraphqlReq {
	out := r
	out.query = cloneBytes(r.query)
	out.vars = json.RawMessage(cloneBytes(r.vars))
	out.aschema = cloneRawMessageMap(r.aschema)
	out.requestconfig = cloneRequestConfig(r.requestconfig)
	return out
}

func cloneRequestConfig(rc *RequestConfig) *RequestConfig {
	if rc == nil {
		return nil
	}
	out := *rc
	if rc.ns != nil {
		ns := *rc.ns
		out.ns = &ns
	}
	if rc.Vars != nil {
		out.Vars = make(map[string]interface{}, len(rc.Vars))
		for k, v := range rc.Vars {
			out.Vars[k] = v
		}
	}
	return &out
}

func cloneRawMessageMap(in map[string]json.RawMessage) map[string]json.RawMessage {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = json.RawMessage(cloneBytes(v))
	}
	return out
}

func cloneBytes(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

func (s *gstate) compile() (err error) {
	if err = s.compileQueryForRole(); err != nil {
		return err
	}
	qc := s.qcode()
	if err := s.validateSavedMutation(qc); err != nil {
		return err
	}
	if qc != nil && qc.InlineMutationVariables {
		// Keep the cached template immutable. Only statements that embed
		// variable values need a request-local copy.
		db := s.getTargetDBCtx()
		st := stmt{role: s.role, roc: s.cs.st.roc}
		s.cs = nil
		return s.compileWithCompilers(st, s.vmap, db.qcodeCompiler, db.psqlCompiler, s.database)
	}
	return nil
}

func (s *gstate) validateSavedMutation(qc *qcode.QCode) error {
	if qc != nil && qc.Type == qcode.QTMutation && len(s.r.aschema) != 0 {
		return qc.ValidateMutationInput(s.vmap)
	}
	return nil
}

func (s *gstate) compileQueryForRole() (err error) {
	if isReservedRoleName(s.role) && !s.trustedReservedRole {
		return fmt.Errorf(`role '%s' is reserved`, s.role)
	}

	st := stmt{role: s.role}

	var ok bool
	if st.roc, ok = s.gj.roleByName(s.role); !ok {
		err = fmt.Errorf(`roles '%s' not defined in c.gj.config`, s.role)
		return
	}

	var vars map[string]json.RawMessage
	if len(s.r.aschema) != 0 {
		vars = s.r.aschema
	} else {
		vars = s.vmap
	}

	if err := s.routeOperation(); err != nil {
		return err
	}
	if s.multiDB {
		// Execution and Explain compile the selected roots per database.
		s.cs = &cstate{st: st}
		return nil
	}
	if s.database != "" && s.database != s.gj.defaultDB {
		db, found := s.gj.GetDatabase(s.database)
		if !found {
			return fmt.Errorf("database not found: %s", s.database)
		}
		return s.compileForDatabase(st, vars, db)
	}

	// Default path: compile with default (primary) database's compilers
	pdb := s.gj.primaryDB()
	if pdb == nil {
		return errors.New("no database source is configured")
	}
	return s.compileWithCompilers(st, vars, pdb.qcodeCompiler, pdb.psqlCompiler, "")
}

// compileForDatabase compiles the query using a specific database's compilers.
func (s *gstate) compileForDatabase(st stmt, vars map[string]json.RawMessage, dbCtx *dbContext) (err error) {
	s.database = dbCtx.name
	return s.compileWithCompilers(st, vars, dbCtx.qcodeCompiler, dbCtx.psqlCompiler, dbCtx.name)
}

// compileWithCompilers performs the actual compilation with the given compilers.
func (s *gstate) compileWithCompilers(st stmt, vars map[string]json.RawMessage, qcc *qcode.Compiler, pc *psql.Compiler, dbName string) (err error) {
	if qcc == nil || pc == nil {
		return errors.New("database source has no initialized schema")
	}
	if s.r.prepared != nil {
		if cached, ok := s.preparedRead(dbName, qcc, pc); ok {
			s.database = dbName
			s.cs = &cstate{st: cached}
			return nil
		}
	}
	op, err := s.parsedOperation()
	if err != nil {
		return err
	}
	st.qc, err = qcc.CompileOperation(op, vars, s.role, s.r.namespace)
	if err != nil {
		return err
	}
	if operationRequiresOne(op) && !st.qc.RequireOne {
		return errors.New("require_one needs one active mutation root")
	}
	dbCtx, _ := s.gj.GetDatabase(dbName)
	if st.qc.Revision != nil {
		if err = compileRevision(&st, op, vars, s.role, s.r.namespace, qcc, pc); err != nil {
			return err
		}
	} else if st.qc.RequireOne {
		if err = s.compileMatch(&st, op, vars, qcc, pc, dbCtx); err != nil {
			return err
		}
	} else if st.qc.SType != qcode.QTOpenAPICall && (dbCtx == nil || dbCtx.nano == nil) {
		var w bytes.Buffer
		if st.md, err = pc.Compile(&w, st.qc); err != nil {
			return err
		}
		st.sql = w.String()
	}
	if s.r.prepared != nil {
		s.rememberRead(dbName, qcc, pc, st)
	}
	s.database = dbName
	if s.cs == nil {
		s.cs = &cstate{st: st}
	} else {
		s.cs.st = st
	}
	return nil
}

// The request owns one immutable operation, including when routing splits it
// across databases or a saved mutation needs a second compilation.
func (s *gstate) parsedOperation() (*graph.Operation, error) {
	if s.r.document == nil && s.r.parseErr == nil {
		s.r.document, s.r.parseErr = qcode.ParseOperation(s.r.query)
	}
	return s.r.document, s.r.parseErr
}

func (s *gstate) routeOperation() error {
	if !s.gj.isMultiDB() || s.dbGroups != nil {
		return nil
	}
	op, err := s.parsedOperation()
	if err != nil {
		return err
	}
	groups := make(map[string][]int32)
	for i := range op.Fields {
		f := &op.Fields[i]
		if f.ParentID != -1 || f.Type == graph.FieldKeyword {
			continue
		}
		db, err := qcode.DatabaseDirective(f.Directives)
		if err != nil {
			return err
		}
		if db == "" {
			db = s.rootDatabase(f.Name)
		} else if _, ok := s.gj.GetDatabase(db); !ok {
			return errUnavailableSourceTable
		}
		groups[db] = append(groups[db], int32(i))
	}
	s.dbGroups = groups
	s.multiDB = len(groups) > 1
	if len(groups) == 1 {
		for name := range groups {
			s.database = name
		}
	}
	return nil
}

// Only unqualified roots use the configured or discovered table route.
func (s *gstate) rootDatabase(root string) string {
	for _, t := range s.gj.conf.Tables {
		if t.Name == root && t.Database != "" {
			return t.Database
		}
	}
	return s.gj.defaultDB
}

// getTargetDBCtx returns the dbContext for the target database.
// If s.database is set, returns that database's context.
// Otherwise returns the default database context.
func (s *gstate) getTargetDBCtx() *dbContext {
	name := s.database
	if name == "" {
		name = s.gj.defaultDB
	}
	ctx, _ := s.gj.GetDatabase(name)
	return ctx
}

// getTargetPsqlCompiler returns the psql compiler for the target database.
func (s *gstate) getTargetPsqlCompiler() *psql.Compiler {
	return s.getTargetDBCtx().psqlCompiler
}

// getTargetDB returns the *sql.DB for the target database.
// If s.database is set (non-default database), returns that database's connection.
// Otherwise returns the default database connection.
func (s *gstate) getTargetDB() *sql.DB {
	return s.getTargetDBCtx().db
}

func (s *gstate) compileAndExecuteWrapper(c context.Context) (err error) {
	// Only the root operation may classify itself. A database read inside a
	// workflow, remote selector or mixed plan cannot vouch for its parent.
	observer, observing := c.Value(operationJournalKey{}).(operationJournal)
	if observing {
		c = context.WithValue(c, operationJournalKey{}, nil)
	}
	if record := s.startAudit(c); record != nil {
		defer func() {
			s.audit.Failed = err != nil
			if len(s.audit.Fragments) == 0 && err == nil {
				s.audit.Partial = true
			}
			if !s.audit.Failed && !s.audit.Partial && s.audit.Operation == "query" && sourceAccessFixesRole(c) {
				s.gj.auditReadScopes(c, s.role, s.audit)
			}
			record(c, *s.audit)
		}()
	}
	// Record query start time for cache race condition detection
	s.queryStarted = time.Now()

	if err := s.routeOperation(); err != nil {
		return err
	}
	if s.multiDB && operationRequiresOne(s.r.document) {
		return errors.New("require_one needs one database table mutation")
	}
	if s.multiDB && s.r.operation == qcode.QTMutation {
		for source := range s.dbGroups {
			if s.gj.mutationEventSources[source] {
				return errors.New("a mutation recorded in the durable change feed must write to one source")
			}
		}
	}
	if c.Value(reportSourceKey{}) != nil {
		if s.multiDB {
			return errReportRead
		}
		s.skipCache = true
	}
	if observing && (s.multiDB || observer.query != string(s.r.query)) {
		if err := observer.reserve(); err != nil {
			return err
		}
	}
	if s.multiDB {
		return s.executeParallelRoots(c)
	}

	// Single database execution path (handles compilation internally)
	if observing && observer.query == string(s.r.query) {
		s.journal = observer
	}
	if err = s.compileAndExecute(c); err != nil {
		return
	}
	// The SQL root has finished, including any event transaction. A later
	// error while assembling the cross-source response cannot undo it.
	if s.writeStatus == SourceWriteUnknown {
		s.writeStatus = SourceWriteApplied
	}

	if s.gj.conf.Debug {
		s.debugLogStmt()
	}

	if len(s.data) == 0 {
		return
	}

	cs := s.cs

	// Handle remote joins (HTTP calls to external APIs)
	if cs.st.qc.Remotes != 0 {
		if err = s.execRemoteJoin(c); err != nil {
			return
		}
	}

	// Handle cross-database joins (in-process calls to other databases)
	if s.gj.isMultiDB() && countDatabaseJoins(cs.st.qc) > 0 {
		if err = s.execDatabaseJoins(c); err != nil {
			return
		}
	}

	if len(cs.st.qc.HasuraAggregates) != 0 {
		if s.data, err = reshapeHasuraAggregateData(s.data, cs.st.qc.HasuraAggregates); err != nil {
			return fmt.Errorf("reshape Hasura-compatible aggregate response: %w", err)
		}
	}

	if len(cs.st.qc.HasuraMutations) != 0 {
		if s.data, err = reshapeHasuraMutationData(s.data, cs.st.qc.HasuraMutations); err != nil {
			return fmt.Errorf("reshape Hasura-compatible mutation response: %w", err)
		}
	}

	return
}

// readOnlyDatabaseMutationError returns the blocking error when a mutation
// targets a database configured read-only. routed reports whether the target
// database is settled: compile resolves multi-database routing, so before it
// runs the target is only known when the request names one or a single
// database is configured — otherwise this defers to the post-compile call.
func (s *gstate) readOnlyDatabaseMutationError(routed bool) error {
	if s.r.operation != qcode.QTMutation {
		return nil
	}
	dbName := s.database
	if dbName == "" {
		if !routed && len(s.gj.databases) > 1 {
			return nil
		}
		dbName = s.gj.defaultDB
	}
	// A database with a managed-mutation handler is read-only only to SQL;
	// its gj_* mutations have their own authority and their own errors. On
	// the compile-failure path especially, "read-only" must not mask a more
	// specific managed rejection (a workflow-shape error, a locked kind).
	if !routed && s.gj.managedMutationHandlers[dbName] != nil {
		return nil
	}
	if dbConf, ok := s.gj.conf.Resolved.Databases[dbName]; ok && dbConf.ReadOnly {
		return fmt.Errorf("mutations blocked: database %s is read-only", dbName)
	}
	return nil
}

var errCrossDatabaseTx = errors.New("a SQL transaction can only cover one database: split the cross-database request")

func (s *gstate) authorizeDataRole(c context.Context) error {
	if !s.trustedReservedRole && !SourceAccessStillCurrent(c) {
		return fmt.Errorf("account source access changed; retry with current access")
	}
	// Resolve permissions before compiling. The role query uses the caller's
	// transaction when present, otherwise it borrows its own connection.
	if !s.management && s.role == "user" && s.gj.abacEnabled && !sourceAccessFixesRole(c) {
		if err := s.executeRoleQuery(c, nil); err != nil {
			return err
		}
	}
	if !s.management && !s.trustedReservedRole && !requestDataRoleAllowed(c, s.role) {
		return fmt.Errorf("data role is unavailable in the selected account")
	}
	return nil
}

func (s *gstate) compileAndAuthorize(c context.Context) (err error) {
	if err = s.authorizeDataRole(c); err != nil {
		return err
	}

	// Compile query for the role (this also determines target database for multi-DB)
	if err = s.compile(); err != nil {
		// A mutation that cannot compile against a read-only database is
		// refused for being read-only, not for whatever the compiler happened
		// to notice first — an unknown column says more about the schema than
		// a refused caller needs and less about why the write was impossible.
		// Only failed compiles are reconsidered here: managed-root mutations
		// compile cleanly and are dispatched further down, which is why the
		// authoritative check stays after them rather than moving up here.
		if roErr := s.readOnlyDatabaseMutationError(false); roErr != nil {
			err = roErr
			return
		}
		err = s.sourceModeAuthorizeCompileError(err)
		return
	}
	if qc := s.qcode(); qc != nil && qc.Revision != nil {
		if countDatabaseJoins(qc) != 0 || qc.Remotes != 0 || s.getTargetDBCtx().nano != nil {
			return errors.New("revision updates require a single SQL source")
		}
		if table, ok := s.readOnlyMutationRoot(); ok {
			return fmt.Errorf("table %s is read-only", table)
		}
		if err = s.readOnlyDatabaseMutationError(true); err != nil {
			return err
		}
	}
	if err = s.sourceModeBlockedRootError(); err != nil {
		return
	}
	if s.management {
		target := s.getTargetDBCtx()
		if target == nil || (target.nano == nil && s.gj.managedQueryHandlers[s.database] == nil) {
			return fmt.Errorf("installation authority applies only to installation management roots")
		}
		for _, sel := range s.qcode().Selects {
			if sel.ParentID != -1 || len(sel.Joins) != 0 || !installationManagementRoot(sel.Ti.Name) {
				return fmt.Errorf("installation authority applies only to installation management roots")
			}
		}
		for _, target := range s.qcode().Mutates {
			if target.ParentID != -1 || !installationManagementRoot(target.Ti.Name) {
				return fmt.Errorf("installation authority applies only to installation management roots")
			}
		}
	}
	if err = s.gj.checkRequestSources(c, s.database, s.qcode()); err != nil {
		return
	}
	if db := s.getTargetDBCtx(); db != nil {
		if err = s.gj.checkStateWrites(c, db.name, s.qcode(), s.vmap); err != nil {
			return
		}
	}
	// A nested cross-database join also needs another connection. Check the
	// compiled selection before executing even the parent mutation.
	if qc := s.qcode(); s.tx() != nil && qc != nil && countDatabaseJoins(qc) != 0 {
		return errCrossDatabaseTx
	}
	return nil
}

func (s *gstate) compileAndExecute(c context.Context) (err error) {
	if err = s.compileAndAuthorize(c); err != nil {
		return err
	}
	switch scope := c.Value(reportSourceKey{}).(type) {
	case string:
		if !s.reportRead(c, scope) {
			return errReportRead
		}
	case sharedReadAudience:
		if !s.audienceRead(c, scope) {
			return errReportRead
		}
	}
	if s.databaseJoins, err = s.planDatabaseJoins(c, s.qcode()); err != nil {
		return err
	}
	if s.databaseJoins != nil {
		s.setDefaultVars()
		if err = s.databaseJoins.bind(c, s); err != nil {
			if s.r.operation == qcode.QTMutation {
				s.writeStatus = SourceWriteNotRun
			}
			return err
		}
	}
	markJournaledExecution(c)

	// Only a direct mutation can reach journalMutation. Reserve before
	// remote, managed query, OpenAPI or NanoDB execution. Managed writes
	// reserve at their handler boundary, after table ownership is known.
	if s.journal.fallback != nil {
		qc, db := s.qcode(), s.getTargetDBCtx()
		if s.r.operation != qcode.QTMutation || qc == nil || qc.Remotes != 0 || qc.SType == qcode.QTOpenAPICall || db == nil || db.nano != nil {
			if err := s.journal.reserve(); err != nil {
				return err
			}
		}
	}

	// All-remote shortcut: skip SQL when every root is a remote select.
	// qc.Remotes counts every remote in the tree (incl. row-join children),
	// so we check root selects specifically.
	if qc := s.cs.st.qc; qc != nil && len(qc.Roots) > 0 {
		allRemote := true
		for _, rid := range qc.Roots {
			if qc.Selects[rid].SkipRender != qcode.SkipTypeRemote {
				allRemote = false
				break
			}
		}
		if allRemote {
			s.setDefaultVars()
			s.data = seedRemotePlaceholders(qc)
			return
		}
	}

	if handled, err1 := s.executeManagedQuery(c); handled {
		err = err1
		return
	}

	if handled, err1 := s.executeOpenAPIMutation(c); handled {
		err = err1
		return
	}

	if s.r.operation == qcode.QTMutation {
		if table, ok := s.readOnlyMutationRoot(); ok {
			err = fmt.Errorf("mutations blocked: table %s is read-only", table)
			return
		}
	}

	if handled, err1 := s.executeManagedMutation(c); handled {
		err = err1
		return
	}

	// Block mutations on read-only databases (absolute, independent of roles)
	if err = s.readOnlyDatabaseMutationError(true); err != nil {
		return
	}

	// set default variables
	s.setDefaultVars()

	if dbCtx := s.getTargetDBCtx(); dbCtx != nil && dbCtx.nano != nil {
		err = s.executeNanoDB(c, dbCtx)
		return
	}

	if s.journal.read != nil && s.plainTableRead(c) {
		if err := s.journal.read(); err != nil {
			return err
		}
	}
	if s.journal.mutation != nil && (s.cs.st.match == nil || s.journal.guardedMatch) {
		if handled, err := s.journalMutation(c); handled || err != nil {
			return err
		}
	}
	if err := s.journal.reserve(); err != nil {
		return err
	}
	return s.executeSQL(c)
}

func (s *gstate) executeSQL(c context.Context) error {
	if db := s.getTargetDBCtx(); s.r.operation == qcode.QTMutation && db != nil && db.mutationEvents != nil {
		return s.executeEventMutation(c, db)
	}
	return s.executeSQLBody(c)
}

func (s *gstate) executeSQLBody(c context.Context) error {
	if s.cs.st.revision != nil {
		return s.executeRevision(c)
	}
	if s.cs.st.match != nil {
		return s.executeMatch(c)
	}
	if err := s.execute(c); err != nil {
		return err
	}
	// SQL output has only real-table roots. Mark top-level remote roots
	// so execRemoteJoin can resolve them.
	if qc := s.cs.st.qc; qc != nil && qc.Remotes > 0 {
		s.data = injectRemoteMarkers(s.data, qc)
	}
	return nil
}

func (s *gstate) openSQLConnection(ctx context.Context) (conn *sql.Conn, err error) {
	if s.tx() == nil {
		c, span := s.gj.spanStart(ctx, "Get Connection")
		defer span.End()
		err = retryOperation(c, func() error {
			var e error
			conn, e = s.getTargetDB().Conn(c)
			return e
		})
		if err != nil {
			return nil, err
		}
	}
	if s.gj.conf.SetUserID {
		c, span := s.gj.spanStart(ctx, "Set Local User ID")
		defer span.End()
		if err = retryOperation(c, func() error { return s.setLocalUserID(c, conn) }); err != nil {
			if conn != nil {
				_ = conn.Close()
			}
			return nil, err
		}
	}
	return conn, nil
}

func (s *gstate) sourceModeAuthorizeCompileError(err error) error {
	if err == nil || s == nil || s.gj == nil || s.gj.conf == nil {
		return err
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, " blocked") || strings.Contains(msg, "blocked:") {
		return fmt.Errorf("unauthorized: %w", err)
	}
	return err
}

func (s *gstate) sourceModeBlockedRootError() error {
	if s == nil || s.gj == nil || s.gj.conf == nil || s.cs == nil || s.cs.st.qc == nil {
		return nil
	}
	qc := s.cs.st.qc
	if qc.Type != qcode.QTQuery {
		return nil
	}
	for _, rid := range qc.Roots {
		sel := qc.Selects[rid]
		if sel.Ti.Name == "" || strings.HasPrefix(strings.ToLower(sel.Ti.Name), "gj_") {
			continue
		}
		// A table the role may not read never gets here: the compiler
		// reports it as not found, so the caller cannot tell it exists.
		if sel.SkipRender == qcode.SkipTypeUserNeeded {
			return fmt.Errorf("unauthorized: table %s requires authenticated access", sel.Ti.Name)
		}
	}
	return nil
}

func (s *gstate) setDefaultVars() {
	s.applyDefaultVars(s.cs.st.qc.Vars)
}

// Defaults fill missing inputs. Explicit values, including null, take precedence.
func (s *gstate) applyDefaultVars(defaults []qcode.Var) {
	if len(defaults) != 0 && s.vmap == nil {
		s.vmap = make(map[string]json.RawMessage, len(defaults))
	}
	for _, v := range defaults {
		if _, provided := s.vmap[v.Name]; !provided {
			s.vmap[v.Name] = v.Val
		}
	}
}

func (s *gstate) execute(c context.Context) (err error) {
	if s.r.operation == qcode.QTMutation && s.databaseJoins != nil {
		s.writeStatus = SourceWriteNotRun
	}
	if err = s.validateDatabaseInputs(s.qcode()); err != nil {
		return err
	}

	var args args
	if args, err = s.argList(c); err != nil {
		return
	}

	// Request variables can run application code. Check the grant again
	// after binding and before handing a write to the driver.
	if s.r.operation == qcode.QTMutation && !s.trustedReservedRole && !SourceAccessStillCurrent(c) {
		return errors.New("account source access changed before mutation")
	}
	cs := s.cs
	dbType := s.getTargetDBCtx().dbtype
	if dbType == "sqlite" && cs.st.qc.InsertConflictFallback {
		s.gj.sqliteConflictGetMu.Lock()
		defer s.gj.sqliteConflictGetMu.Unlock()
	}

	// Use Dialect to check for multi-statement scripts (e.g., SQLite)
	dialect := s.getTargetPsqlCompiler().GetDialect()
	parts := dialect.SplitQuery(cs.st.sql)

	if len(parts) > 1 {
		if databaseBudgetFrom(c) != nil && s.r.operation == qcode.QTMutation && s.tx() == nil {
			return errors.New("database call budgets require a transaction for multi-statement mutations")
		}
		conn, openErr := s.openSQLConnection(c)
		if openErr != nil {
			return openErr
		}
		if conn != nil {
			defer conn.Close() //nolint:errcheck
		}
		defer s.trackCacheWrite(c, s.getTargetDBCtx().name, cs.st.qc)()
		if s.writeStatus == SourceWriteNotRun {
			s.writeStatus = SourceWriteUnknown
		}
		s.data, err = s.executeScript(c, conn, s.tx(), dbType, parts, args.values, cs.st.qc)
		if err == nil {
			s.dhash = sha256.Sum256(s.data)
			s.data, err = encryptValues(s.data,
				s.gj.printFormat, decPrefix, s.dhash[:], s.gj.encryptionKey)
		}
		return
	}

	// Standard Single-Statement Execution
	c1, span := s.gj.spanStart(c, "Execute Query")
	defer span.End()

	querySQL, queryArgs, err := prepareQueryArgsForDB(s.getTargetDBCtx().dbtype, cs.st.sql, args.values)
	if err != nil {
		span.Error(err)
		return err
	}

	dbCtx := s.getTargetDBCtx()
	dbName := dbCtx.name
	cacheKey := s.dbFragmentKey(c1, fragmentKindDBRoot, dbName, querySQL, queryArgs, cs.st.qc)
	produce := func(ctx context.Context, useConn *sql.Conn) ([]byte, [sha256.Size]byte, error) {
		raw, err := scanJSONRow(ctx, dbType, useConn, s.tx(), querySQL, queryArgs)
		if err == sql.ErrNoRows {
			return nil, [sha256.Size]byte{}, nil
		}
		if err != nil {
			return nil, [sha256.Size]byte{}, err
		}
		if cs.st.qc.InsertConflictAction == qcode.ConflictGet && insertConflictGetResultEmpty(raw, cs.st.qc) {
			if cs.st.qc.InsertConflictFallback && !singleAttemptExecution(ctx) {
				raw, err = scanJSONRow(ctx, dbType, useConn, s.tx(), querySQL, queryArgs)
				if err != nil {
					return nil, [sha256.Size]byte{}, err
				}
			}
			if insertConflictGetResultEmpty(raw, cs.st.qc) {
				return nil, [sha256.Size]byte{}, insertConflictGetUnavailableError(cs.st.qc)
			}
		}
		encrypted, dhash, err := encryptResultFragment(raw, s.gj.printFormat, s.gj.encryptionKey)
		return encrypted, dhash, err
	}

	if cached, ok := s.fragmentCacheGet(c1, cacheKey, func() ([]byte, []RowRef, CacheEntryOptions, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c), swrRefreshTimeout)
		defer cancel()
		refreshConn, err := s.openSQLConnection(ctx)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		defer refreshConn.Close() //nolint:errcheck
		data, _, err := produce(ctx, refreshConn)
		if err != nil {
			return nil, nil, CacheEntryOptions{}, err
		}
		cachedData, refs, err := s.processDBFragmentForCache(dbName, cs.st.qc, data)
		return cachedData, refs, CacheEntryOptions{}, err
	}); ok {
		s.audit.plan(dbName, "database", cs.st.qc, true, nil)
		s.data = cached
		s.dhash = sha256.Sum256(cached)
		err = nil
	} else {
		conn, openErr := s.openSQLConnection(c1)
		if openErr != nil {
			return openErr
		}
		if conn != nil {
			defer conn.Close() //nolint:errcheck
		}
		defer s.trackCacheWrite(c, dbName, cs.st.qc)()
		fillCtx := s.beginFragmentFill(c1, cacheKey)
		start := time.Now()
		if s.writeStatus == SourceWriteNotRun {
			s.writeStatus = SourceWriteUnknown
		}
		s.data, s.dhash, err = produce(c1, conn)
		s.audit.plan(dbName, "database", cs.st.qc, false, err)
		if err == nil {
			cachedData, refs, perr := s.processDBFragmentForCache(dbName, cs.st.qc, s.data)
			if perr == nil {
				s.fragmentCacheSet(fillCtx, cacheKey, cachedData, refs, start, CacheEntryOptions{})
			}
		}
	}

	if err != nil && err != sql.ErrNoRows {
		span.Error(err)
	}

	if span.IsRecording() {
		attrs := []StringAttr{
			{"query.namespace", s.r.namespace},
			{"query.operation", cs.st.qc.Type.String()},
			{"query.name", cs.st.qc.Name},
			{"query.role", cs.st.role},
		}
		// Add database attribute for multi-database observability
		if s.database != "" {
			attrs = append(attrs, StringAttr{"query.database", s.database})
		}
		span.SetAttributesString(attrs...)
	}

	if err != nil {
		return
	}

	return
}

func insertConflictGetResultEmpty(data []byte, qc *qcode.QCode) bool {
	if qc == nil || len(qc.Roots) != 1 {
		return false
	}
	var root map[string]json.RawMessage
	if len(data) == 0 || json.Unmarshal(data, &root) != nil {
		return len(data) == 0
	}
	selID := qc.Roots[0]
	if selID < 0 || int(selID) >= len(qc.Selects) {
		return false
	}
	v, ok := root[qc.Selects[selID].FieldName]
	if !ok {
		return true
	}
	v = bytes.TrimSpace(v)
	return bytes.Equal(v, []byte("null")) || bytes.Equal(v, []byte("[]")) || bytes.Equal(v, []byte("{}"))
}

func insertConflictGetUnavailableError(qc *qcode.QCode) error {
	if qc != nil && qc.InsertConflictReadFiltered {
		return errors.New("authorization error: on_conflict: get cannot return an existing row hidden by the active role policy")
	}
	return errors.New("retryable concurrency error: on_conflict: get could not return the row after one complete-statement retry")
}

// executeScript runs a multi-statement script, the shape SQLite, MySQL and
// Snowflake mutations compile to, one statement at a time on conn, or on tx
// when the request carries one. It returns the JSON the script selected,
// unencrypted, and returns whatever was selected so far alongside an error.
//
// A script must never reach the driver as one string. The pure-Go SQLite
// driver steps each statement in turn and, when a later one fails, drops the
// rows an earlier one left open without finalizing them. A mutation script
// always sets that up: its teardown drops _gj_ids while the script's own final
// SELECT is still reading it. The abandoned SELECT then keeps its table locks
// for as long as the process lives, because closing the pool cannot close a
// connection that still has a statement open, and in shared-cache mode every
// later write to those tables waits on it with no timeout.
func (s *gstate) executeScript(
	c context.Context,
	conn *sql.Conn,
	tx *sql.Tx,
	dbType string,
	parts []string,
	argValues []interface{},
	qc *qcode.QCode,
) (data []byte, err error) {
	c1, span := s.gj.spanStart(c, "Execute Script")
	defer span.End()

	attempts := 1
	if qc.InsertConflictFallback && !singleAttemptExecution(c) {
		attempts = 2
	}
	for attempt := 0; attempt < attempts; attempt++ {
		data = nil
		argIdx := 0
		for i, stmt := range parts {
			// Count parameters (?) in this statement to slice arguments
			nParams := strings.Count(stmt, "?")
			var stmtArgs []interface{}

			if nParams > 0 {
				if argIdx+nParams > len(argValues) {
					span.Error(fmt.Errorf("script: not enough arguments for statement %d", i))
					return data, fmt.Errorf("script: not enough arguments")
				}
				stmtArgs = argValues[argIdx : argIdx+nParams]
				argIdx += nParams
			}

			stmt, stmtArgs, err = prepareQueryArgsForDB(dbType, stmt, stmtArgs)
			if err != nil {
				span.Error(err)
				return data, err
			}

			if s.audit != nil && i == 0 && attempt == 0 {
				defer func() { s.audit.plan(s.getTargetDBCtx().name, "database", qc, false, err) }()
			}
			upperStmt := strings.ToUpper(strings.TrimSpace(stmt))

			isReturning := strings.Contains(upperStmt, "RETURNING")
			isSelect := (strings.HasPrefix(upperStmt, "SELECT") && !strings.Contains(upperStmt, " INTO ")) || strings.HasPrefix(upperStmt, "WITH")

			// Check for @gj_ids hint
			gjIdsHint := strings.Index(stmt, "-- @gj_ids=")
			var gjIdsKey string
			if gjIdsHint != -1 {
				// Parse key: -- @gj_ids=users_0;
				remainder := stmt[gjIdsHint+11:]
				if idx := strings.Index(remainder, ";"); idx != -1 {
					gjIdsKey = strings.TrimSpace(remainder[:idx])
				} else {
					gjIdsKey = strings.TrimSpace(remainder)
				}
			}

			if gjIdsKey != "" {
				// Bulk Capture Path for SQLite (handles RETURNING and SELECT)
				var rows *sql.Rows
				var err1 error
				if tx != nil {
					rows, err1 = databaseQuery(c1, tx, stmt, stmtArgs...)
				} else {
					err1 = retryOperationForDB(c1, dbType, func() (err2 error) {
						rows, err2 = databaseQuery(c1, conn, stmt, stmtArgs...)
						return
					})
				}
				if err1 != nil {
					err = err1 // Propagate error
				} else {
					defer rows.Close() //nolint:errcheck

					var ids []string

					for rows.Next() {
						var b []byte
						if err = rows.Scan(&b); err != nil {
							return data, err
						}
						// b is JSON object from RETURNING json_object(...)

						// Parse ID from JSON
						rowMap, decodeErr := decodeJSONObject(b)
						if decodeErr != nil {
							return data, decodeErr
						}

						if idVal, ok := rowMap["id"]; ok {
							ids = append(ids, fmt.Sprintf("%v", idVal))
						}
					}

					if err = rows.Err(); err != nil {
						return data, err
					}

					// Note: We do NOT set data here - the final SELECT will set the response
					// We only capture IDs into _gj_ids for the scoping CTE

					// Insert captured IDs into _gj_ids
					if len(ids) > 0 {
						var ib strings.Builder
						ib.WriteString(`INSERT OR IGNORE INTO _gj_ids (k, id) VALUES `)
						for k, id := range ids {
							if k > 0 {
								ib.WriteString(", ")
							}
							ib.WriteString(fmt.Sprintf("('%s', '%s')",
								strings.ReplaceAll(gjIdsKey, "'", "''"),
								strings.ReplaceAll(id, "'", "''")))
						}
						insertSQL := ib.String()

						if tx != nil {
							_, err = databaseExec(c1, tx, insertSQL)
						} else {
							_, err = databaseExec(c1, conn, insertSQL)
						}
					}
				}
			} else if isReturning || isSelect {
				// Statement returns data (e.g. INSERT ... RETURNING or SELECT ...)
				var row rowScanner
				if tx != nil {
					row = databaseQueryRow(c1, tx, stmt, stmtArgs...)
					err = row.Scan(&data)
				} else {
					err = retryOperationForDB(c1, dbType, func() (err1 error) {
						row = databaseQueryRow(c1, conn, stmt, stmtArgs...)
						return row.Scan(&data)
					})
				}

			} else {
				// Intermediate statement: Use Exec
				if tx != nil {
					_, err = databaseExec(c1, tx, stmt, stmtArgs...)
				} else {
					err = retryOperationForDB(c1, dbType, func() (err1 error) {
						_, err1 = databaseExec(c1, conn, stmt, stmtArgs...)
						return
					})
				}
			}

			if err != nil {
				if qc.InsertConflictFallback && dbType == "sqlite" && attempt+1 < attempts && isSQLiteLockError(err) {
					err = nil
					break
				}
				if dbType == "snowflake" {
					err = wrapSnowflakeScriptError(i, stmt, isReturning || isSelect || gjIdsKey != "", err)
				}
				if err != sql.ErrNoRows {
					span.Error(err)
				}
				return data, err
			}
		}

		if qc.InsertConflictFallback && insertConflictGetResultEmpty(data, qc) {
			if attempt+1 < attempts {
				continue
			}
			return data, insertConflictGetUnavailableError(qc)
		}
		return data, err
	}
	return data, err

}

func isSQLiteLockError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func wrapSnowflakeScriptError(stmtIdx int, stmt string, usesQueryPath bool, err error) error {
	kind := "exec"
	if usesQueryPath {
		kind = "query"
	}

	preview := strings.Join(strings.Fields(strings.TrimSpace(stmt)), " ")
	const maxPreview = 180
	if len(preview) > maxPreview {
		preview = preview[:maxPreview-3] + "..."
	}

	msg := fmt.Sprintf("snowflake script statement %d (%s) failed", stmtIdx+1, kind)
	if qid := snowflakeQueryID(err); qid != "" {
		msg += fmt.Sprintf(" [query_id=%s]", qid)
	}
	if preview != "" {
		msg += fmt.Sprintf(": %s", preview)
	}

	return fmt.Errorf("%s: %w", msg, err)
}

func (s *gstate) executeRoleQuery(c context.Context, conn *sql.Conn) (err error) {
	s.role, s.trustedReservedRole, err = s.gj.executeRoleQuery(c, conn, s.vmap, s.r.requestconfig)
	return
}

func (s *gstate) argList(c context.Context) (args args, err error) {
	args, err = s.gj.argList(c, s.cs.st.md, s.vmap, s.r.requestconfig, false, s.getTargetPsqlCompiler())
	return
}

func (s *gstate) argListForSub(c context.Context,
	vmap map[string]json.RawMessage,
) (args args, err error) {
	args, err = s.gj.argList(c, s.cs.st.md, vmap, s.r.requestconfig, true, s.getTargetPsqlCompiler())
	return
}

func (s *gstate) setLocalUserID(c context.Context, conn *sql.Conn) error {
	q := s.getTargetPsqlCompiler().GetDialect().SessionUserIDSQL()
	if q == "" {
		return nil
	}
	// Always bind a value, including NULL to clear the previous borrower's
	// identity on a pooled connection.
	var id any
	switch v := c.Value(UserIDKey).(type) {
	case string:
		id = v
	case int:
		id = strconv.Itoa(v)
	case int64:
		id = strconv.FormatInt(v, 10)
	}
	if tx := s.tx(); tx != nil {
		_, err := databaseExec(c, tx, q, id)
		return err
	}
	_, err := databaseExec(c, conn, q, id)
	return err
}

var errValidationFailed = errors.New("validation failed")

func (s *gstate) validateDatabaseInputs(qc *qcode.QCode) error {
	if qc == nil {
		return nil
	}
	for i := range qc.Selects {
		if msg := qc.Selects[i].PartitionFilterRequired; msg != "" {
			return errors.New(msg)
		}
	}
	if len(qc.Consts) != 0 {
		s.verrs = qc.ProcessConstraints(s.vmap)
		if len(s.verrs) != 0 {
			return errValidationFailed
		}
	}
	return nil
}

func (s *gstate) sql() (sql string) {
	if s.cs != nil && s.cs.st.qc != nil {
		sql = s.cs.st.sql
	}
	return
}

func (s *gstate) cacheHeader() (ch string) {
	if s.freshRead {
		return "private, no-store"
	}
	if s.cs != nil && s.cs.st.qc != nil {
		ch = s.cs.st.qc.Cache.Header
	}
	return
}

func (s *gstate) qcode() (qc *qcode.QCode) {
	if s.cs != nil {
		qc = s.cs.st.qc
	}
	return
}

func (s *gstate) tx() (tx *sql.Tx) {
	if s.r.requestconfig != nil {
		tx = s.r.requestconfig.Tx
	}
	return
}

// tryCacheGet attempts to retrieve the response from cache.
// Returns true if cache hit (s.data is populated), false otherwise.
func (s *gstate) tryCacheGet(c context.Context) bool {
	if s.gj.responseCache == nil || s.gj.cacheKeyBuilder == nil {
		return false
	}

	// Build cache key
	s.cacheKey = s.gj.cacheKeyBuilder.Build(c, s.r.name, s.r.query, s.r.vars, s.role, s.cacheDatabaseScope())

	// Skip if anonymous query (no operation name)
	if s.cacheKey == "" || !s.gj.cacheKeyBuilder.ShouldCache(s.r.name) {
		s.skipCache = true
		return false
	}

	// Try to get from cache
	data, isStale, found := s.gj.responseCache.Get(c, s.cacheKey)
	if !found {
		return false
	}

	// Cache hit - populate response data
	s.data = data
	s.cacheHit = true

	// Stale-while-revalidate: serve the cached payload immediately and
	// dispatch a background refresh when the provider supports it.
	if isStale {
		s.submitSWRRefresh(c)
	}

	return true
}

func (s *gstate) cacheDatabaseScope() string {
	if s.gj != nil && s.dbGroups == nil && s.database == "" {
		if err := s.routeOperation(); err != nil {
			return ""
		}
	}
	if s.multiDB && len(s.dbGroups) > 0 {
		dbs := make([]string, 0, len(s.dbGroups))
		for db := range s.dbGroups {
			dbs = append(dbs, db)
		}
		sort.Strings(dbs)
		return strings.Join(dbs, ",")
	}
	if s.database != "" {
		return s.database
	}
	if s.gj != nil {
		return s.gj.defaultDB
	}
	return ""
}

// swrRefreshTimeout bounds how long a background refresh can run. The
// original request context dies once the response is sent, so the refresh
// uses a fresh context with this timeout instead of inheriting the deadline.
const swrRefreshTimeout = 30 * time.Second

// submitSWRRefresh enqueues a background refresh of a stale cache entry.
// No-op if the cache provider does not implement SWRRefresher or the worker
// pool refuses the job (full / shutdown). Concurrent refreshes for the same
// key are deduplicated by the provider via singleflight.
func (s *gstate) submitSWRRefresh(c context.Context) {
	refresher, ok := s.gj.responseCache.(SWRRefresher)
	if !ok || s.cacheKey == "" {
		return
	}

	// Capture only what the closure needs; do not retain s itself —
	// the request goroutine will mutate it as the response is finalized.
	gj := s.gj
	req := s.r
	role := s.role
	trustedReservedRole := s.trustedReservedRole
	cacheKey := s.cacheKey
	// Keep the auth values from the request context but drop the deadline,
	// so the refresh isn't cancelled when the original response is sent.
	parentCtx := context.WithoutCancel(c)

	refresher.SubmitRefresh(cacheKey, func() (data []byte, refs []RowRef, err error) {
		ctx, cancel := context.WithTimeout(parentCtx, swrRefreshTimeout)
		defer cancel()

		fresh := gstate{gj: gj, r: req, role: role, trustedReservedRole: trustedReservedRole}
		if len(req.vars) != 0 {
			var rawVars json.RawMessage
			rawVars, err = decryptValues(req.vars, decPrefix, gj.encryptionKey)
			if err != nil {
				return
			}
			fresh.vmap = make(map[string]json.RawMessage, 5)
			if err = json.Unmarshal(rawVars, &fresh.vmap); err != nil {
				return
			}
		}
		return fresh.runForRefresh(ctx)
	})
}

// runForRefresh executes the full query pipeline (single or multi-DB) without
// consulting or writing to the response cache, returning cleaned response
// bytes and row refs suitable for SWR storage.
func (s *gstate) runForRefresh(c context.Context) ([]byte, []RowRef, error) {
	s.skipCache = true
	s.queryStarted = time.Now()

	if err := s.routeOperation(); err != nil {
		return nil, nil, err
	}
	if s.multiDB {
		if err := s.executeParallelRoots(c); err != nil {
			return nil, nil, err
		}
		return s.processRefreshResult()
	}

	if err := s.compileAndExecute(c); err != nil {
		return nil, nil, err
	}
	if len(s.data) == 0 {
		return nil, nil, nil
	}

	cs := s.cs
	if cs.st.qc.Remotes != 0 {
		if err := s.execRemoteJoin(c); err != nil {
			return nil, nil, err
		}
	}
	if s.gj.isMultiDB() && countDatabaseJoins(cs.st.qc) > 0 {
		if err := s.execDatabaseJoins(c); err != nil {
			return nil, nil, err
		}
	}
	return s.processRefreshResult()
}

// processRefreshResult applies the same cacheability gates as tryCacheSet
// (offset pagination, response size) and returns the cleaned payload.
func (s *gstate) processRefreshResult() ([]byte, []RowRef, error) {
	if len(s.data) == 0 || s.cs == nil || s.cs.st.qc == nil {
		return nil, nil, nil
	}
	qc := s.cs.st.qc
	if s.hasOffsetPagination(qc) {
		return nil, nil, nil
	}
	if len(s.data) > maxResponseSize {
		return nil, nil, nil
	}
	return NewResponseProcessor(qc).ProcessForCache(s.data)
}

// tryCacheSet stores the response in cache with row-level indices.
func (s *gstate) tryCacheSet(c context.Context) {
	if s.gj.responseCache == nil || s.cacheKey == "" || len(s.data) == 0 || s.cacheHit {
		return
	}

	cs := s.cs
	if cs == nil || cs.st.qc == nil {
		return
	}

	qc := cs.st.qc

	// Skip caching for offset-based pagination (pages shift on insert/delete)
	if s.hasOffsetPagination(qc) {
		return
	}

	// Skip caching for responses that are too large
	if len(s.data) > maxResponseSize {
		return
	}

	// Process response to extract row refs and clean __gj_id fields
	processor := NewResponseProcessor(qc)
	cleaned, refs, err := processor.ProcessForCache(s.data)
	if err != nil {
		return
	}

	// Store in cache
	_ = s.gj.responseCache.Set(c, s.cacheKey, cleaned, refs, s.queryStarted)
}

// hasOffsetPagination checks if any selection uses offset-based pagination.
// Offset pagination is not cacheable because pages shift on insert/delete.
func (s *gstate) hasOffsetPagination(qc *qcode.QCode) bool {
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.Paging.Type == qcode.PTOffset && sel.Paging.Offset > 0 {
			return true
		}
	}
	return false
}

// maxResponseSize is the maximum response size to cache (1MB)
const maxResponseSize = 1 << 20
