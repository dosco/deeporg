package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
	lru "github.com/hashicorp/golang-lru/v2"
)

const graphjinInternalStoreRole = "__graphjin_internal_store"

const (
	internalStoreSQLiteBusyMaxAttempts = 8
	internalStoreSQLiteBusyBaseDelay   = 5 * time.Millisecond
	internalStoreSQLiteBusyMaxDelay    = 100 * time.Millisecond
)

// internalStorePageSize is mutable so tests can exercise multi-page reads
// without creating hundreds of physical store rows.
var internalStorePageSize = 500

type internalStoreContextKey struct{}
type internalStoreTxKey struct{}

// Only the store helpers consume this value. A nested user query must never
// borrow the installation transaction or its private role.
func withStoreTx(ctx context.Context, tx *sql.Tx) context.Context {
	return context.WithValue(ctx, internalStoreTxKey{}, tx)
}

func (s *graphjinService) insertStoreRow(ctx context.Context, table string, input map[string]any) error {
	_, err := s.internalStoreRows(ctx, s.storeQuery(table, "id").Insert(input))
	return err
}

func (s *graphjinService) internalStoreRoot(table string) (string, string, bool) {
	if s == nil || s.conf() == nil {
		return "", "", false
	}
	_, dbType, _, ok := s.artifactDB()
	if !ok {
		return "", "", false
	}
	cfg := s.conf().Core.EffectiveArtifactsConfig()
	if dbType == "postgres" || dbType == "" {
		return table, cfg.Schema, true
	}
	prefix := strings.TrimSpace(cfg.Schema)
	if prefix == "" {
		prefix = "_graphjin"
	}
	return prefix + "_" + table, "", true
}

// Resolve the private namespace before building an operation. Only the store
// execution helpers grant the reserved role and join a store transaction.
func (s *graphjinService) storeQuery(table, fields string) gql.Query {
	return s.storeTable(table).Select(strings.Fields(fields))
}

func (s *graphjinService) storeTable(table string) gql.Query {
	root, schema, ok := s.internalStoreRoot(table)
	if !ok {
		return gql.Query{}
	}
	return gql.From(root).Schema(schema)
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (s *graphjinService) injectInternalStoreRole() {
	if s == nil || s.conf() == nil {
		return
	}
	coreConf := &s.conf().Core
	if s.runtimeCore() != nil {
		coreConf = s.runtimeCore()
	}
	s.injectInternalStoreRoleInto(coreConf)
}

// injectInternalStoreRoleInto adds the internal store role's rules, and the
// blocks every other role gets on the store's tables, to coreConf. A config
// update that reloads the engine builds a fresh copy of the config, so it
// calls this on that copy too: without it the reloaded engine has no
// internal role, and tasks, threads and watches stop working.
func (s *graphjinService) injectInternalStoreRoleInto(coreConf *core.Config) {
	if s == nil || s.conf() == nil || coreConf == nil || !s.conf().Core.Artifacts.Enabled {
		return
	}
	dbType := ""
	if _, resolvedType, _, ok := s.artifactDB(); ok {
		dbType = resolvedType
	}
	cfg := s.conf().Core.EffectiveArtifactsConfig()
	dbName := cfg.Source
	if s.managedArtifactDB() != "" {
		dbName = s.managedArtifactDB()
	}
	if dbName == "" {
		dbName = core.DefaultDBName
	}
	// Raw store tables are reachable ONLY through the internal role. They are
	// discovered like any table (schema _graphjin on postgres, _graphjin_*
	// prefix elsewhere), so every other role gets an explicit fail-closed
	// block — otherwise a public/authenticated source access mode would let
	// callers read the raw rows and bypass owner scoping.
	blockRoles := sourceModeSystemRoleNames(s.conf())
	for _, role := range coreConf.Roles {
		blockRoles = append(blockRoles, role.Name)
	}
	blockRoles = append(blockRoles, s.conf().Core.EffectiveIdentityConfig().AdminRoles...)
	blockRoles = uniqueInternalStoreRoles(blockRoles)
	add := func(table, schema string) {
		rt := core.RoleTable{
			Name:     table,
			Schema:   schema,
			Database: dbName,
			Query:    &core.Query{Block: false},
			Insert:   &core.Insert{Block: false},
			Update:   &core.Update{Block: false},
			Upsert:   &core.Upsert{Block: false},
			Delete:   &core.Delete{Block: false},
		}
		appendRuntimeRoleTable(coreConf, graphjinInternalStoreRole, rt)
		for _, role := range blockRoles {
			if role == graphjinInternalStoreRole {
				continue
			}
			appendRuntimeRoleTable(coreConf, role, core.RoleTable{
				Name:     table,
				Schema:   schema,
				Database: dbName,
				Query:    &core.Query{Block: true},
				Insert:   &core.Insert{Block: true},
				Update:   &core.Update{Block: true},
				Upsert:   &core.Upsert{Block: true},
				Delete:   &core.Delete{Block: true},
			})
		}
	}
	addRevisionSignal := func() {
		database := s.metadataDB()
		if database == "" {
			database = core.DefaultDBName
		}
		rt := core.RoleTable{
			Name:     revisionSignalRootTable,
			Database: database,
			Query:    &core.Query{Block: false},
		}
		setPrivateRuntimeRoleTable(coreConf, graphjinInternalStoreRole, rt)
		for _, role := range blockRoles {
			if role == graphjinInternalStoreRole {
				continue
			}
			setPrivateRuntimeRoleTable(coreConf, role, core.RoleTable{
				Name:     revisionSignalRootTable,
				Database: database,
				Query:    &core.Query{Block: true},
			})
		}
	}
	// The keyed table holds sign-in state and, with local accounts, password
	// hashes. Only the private store compiler can read it, so it is blocked for every
	// role including the internal one.
	blockAll := func(table, schema string) {
		for _, role := range append([]string{graphjinInternalStoreRole}, blockRoles...) {
			appendRuntimeRoleTable(coreConf, role, core.RoleTable{
				Name:     table,
				Schema:   schema,
				Database: dbName,
				Query:    &core.Query{Block: true},
				Insert:   &core.Insert{Block: true},
				Update:   &core.Update{Block: true},
				Upsert:   &core.Upsert{Block: true},
				Delete:   &core.Delete{Block: true},
			})
		}
	}
	addRevisionSignal()
	if s.keyedStoreInUse() {
		if root, schema, ok := s.internalStoreRoot(authStoreTable); ok {
			blockAll(root, schema)
		}
	}
	privateTables := []string{}
	if workspaceDirectoryEnabled(s.conf()) {
		privateTables = append(privateTables, workspaceUsers, workspaceAccounts, workspaceMembers)
		for _, entry := range workspaceAccessTables {
			privateTables = append(privateTables, entry.name)
		}
	}
	if db, kind, _, ok := s.artifactDB(); ok {
		directory := workspaceDirectory{db: db, dbType: kind, schema: cfg.Schema}
		// The retired query dependency index can still exist in upgraded stores.
		candidates := []string{storedCompilerRulesTable, storedSourcesTable, ddl.HistoryTable, "query_dependencies", "installation_config_revisions"}
		if !s.watchesEnabled() {
			// Disabling watches must not expose private definitions left on disk.
			candidates = append(candidates, "watches", "watch_events", "metric_definitions")
		}
		if !s.threadsEnabled() {
			// Thread and conversation tables may remain after disabling chat.
			// Fresh stores omit them, so block existing tables only.
			candidates = append(candidates, threadStoreTables...)
		}
		for _, private := range candidates {
			if _, err := storeColumns(context.Background(), db, directory.table(private)); err == nil {
				privateTables = append(privateTables, private)
			}
		}
	}
	for _, table := range privateTables {
		if root, schema, ok := s.internalStoreRoot(table); ok {
			blockAll(root, schema)
		}
	}

	prefix := strings.TrimSpace(cfg.Schema)
	if prefix == "" {
		prefix = "_graphjin"
	}
	// A staged reload can resolve the managed installation database twice.
	// Replace the generated policy with the final binding on the second pass.
	policy := func(t core.Table) {
		for i, existing := range coreConf.Tables {
			if existing.Generated && existing.Name == t.Name && existing.Schema == t.Schema {
				coreConf.Tables[i] = t
				return
			}
		}
		coreConf.Tables = append(coreConf.Tables, t)
	}
	for _, table := range s.storeTableNames() {
		name, schema := table, cfg.Schema
		if dbType != "postgres" && dbType != "" {
			name, schema = prefix+"_"+table, ""
		}
		add(name, schema)
		t := core.Table{Name: name, Schema: schema, Database: dbName, Generated: true}
		switch table {
		case "approvals":
			t.Temporal = &core.TemporalPolicy{From: "wait_from_us", To: "wait_until_us"}
		case "documents":
			t.SoftDelete = &core.SoftDeletePolicy{Column: "archived"}
		case "runs":
			t.Computed = map[string]string{"total_tokens": "{add: [tokens_in, tokens_out]}"}
		case "metric_definitions":
			t.Revision = &core.RevisionPolicy{Column: "revision", HistoryColumns: storeschema.MetricDefinitionFields}
		default:
			continue
		}
		policy(t)
	}
}

func uniqueInternalStoreRoles(roles []string) []string {
	seen := make(map[string]struct{}, len(roles))
	out := make([]string, 0, len(roles))
	for _, role := range roles {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		key := strings.ToLower(role)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, role)
	}
	return out
}

func setPrivateRuntimeRoleTable(conf *core.Config, role string, table core.RoleTable) {
	if conf == nil || strings.TrimSpace(role) == "" {
		return
	}
	table.Generated = true
	for index := range conf.Roles {
		if !strings.EqualFold(conf.Roles[index].Name, role) {
			continue
		}
		for tableIndex, existing := range conf.Roles[index].Tables {
			if existing.Database != "" && table.Database != "" &&
				!strings.EqualFold(existing.Database, table.Database) {
				continue
			}
			if strings.EqualFold(existing.Name, table.Name) {
				conf.Roles[index].Tables[tableIndex] = table
				return
			}
		}
		conf.Roles[index].Tables = append(conf.Roles[index].Tables, table)
		return
	}
	conf.Roles = append(conf.Roles, core.Role{Name: role, Tables: []core.RoleTable{table}})
}

func (s *graphjinService) internalStoreContext(parent context.Context) context.Context {
	ctx := parent
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, internalStoreContextKey{}, true)
	ctx = context.WithValue(ctx, core.UserRoleKey, graphjinInternalStoreRole)
	ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{graphjinInternalStoreRole})
	return ctx
}

func (s *graphjinService) authorizeReservedRole(ctx context.Context, role string) bool {
	return role == graphjinInternalStoreRole && ctx != nil && ctx.Value(internalStoreContextKey{}) == true
}

func (s *graphjinService) internalStoreResult(ctx context.Context, query gql.Query, vars ...gql.Vars) (json.RawMessage, error) {
	if query.TableName() == "" {
		return nil, nil
	}
	results, err := s.internalStoreResults(ctx, query, vars...)
	return results[query.TableName()], err
}

// Return all named roots of a bounded, application-built store operation.
func (s *graphjinService) internalStoreResults(ctx context.Context, query gql.Query, vars ...gql.Vars) (map[string]json.RawMessage, error) {
	if s == nil || s.gj() == nil {
		return nil, fmt.Errorf("GraphJin core is not initialized")
	}
	doc, raw, err := query.Build(vars...)
	if err != nil {
		return nil, err
	}
	attempts := 1
	if _, dbType, _, ok := s.artifactDB(); ok && dbType == "sqlite" && (ctx == nil || ctx.Value(internalStoreTxKey{}) == nil) {
		// Projection and revision consumers can briefly contend with task or
		// artifact writes when the control store shares an application SQLite
		// database. Retry only SQLite's explicit busy errors; each store mutation
		// carries its server-generated key in raw, so replay preserves identity.
		attempts = internalStoreSQLiteBusyMaxAttempts
	}
	for attempt := 0; attempt < attempts; attempt++ {
		out, err := s.internalStoreGraphQLOnce(ctx, doc, raw)
		if err == nil || !isInternalStoreSQLiteBusyError(err) || attempt == attempts-1 {
			return out, err
		}
		if err := waitInternalStoreSQLiteRetry(ctx, internalStoreSQLiteBusyDelay(attempt)); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("internal store SQLite retry exhausted")
}

// Retry a single autocommit GraphQL command only on SQLite busy.
func (s *graphjinService) internalStoreExec(ctx context.Context, db *sql.DB, dbType string, query core.Document, args ...any) (sql.Result, error) {
	return storeAutocommit(ctx, db, dbType, storeStatement(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema, query), args...)
}

func storeAutocommit(ctx context.Context, db *sql.DB, dbType string, stmt core.StoreStatement, args ...any) (sql.Result, error) {
	return storeWithBusyRetry(ctx, dbType, func() (sql.Result, error) {
		return stmt.Exec(ctx, db, args...)
	})
}

func (s *graphjinService) internalStoreRevision(ctx context.Context, db *sql.DB, dbType string, doc core.Document, args ...any) error {
	stmt := storeStatement(dbType, s.conf().Core.EffectiveArtifactsConfig().Schema, doc)
	return storeAutocommitRevision(ctx, db, dbType, stmt, args...)
}

func storeAutocommitRevision(ctx context.Context, db *sql.DB, dbType string, stmt core.StoreStatement, args ...any) error {
	_, err := storeWithBusyRetry(ctx, dbType, func() (struct{}, error) {
		return struct{}{}, stmt.ExecRevision(ctx, db, args...)
	})
	return err
}

// Preserve the domain's stale-edit response and propagate driver errors.
func storeRevisionError(err, conflict error) error {
	if errors.Is(err, core.ErrRevisionConflict) {
		return conflict
	}
	return err
}

func storeTransaction(ctx context.Context, db *sql.DB, dbType string, change func(*sql.Tx) error) error {
	return storeTransactionWithOptions(ctx, db, dbType, nil, func(_ context.Context, tx *sql.Tx) error {
		return change(tx)
	})
}

func storeTransactionWithOptions(ctx context.Context, db *sql.DB, dbType string, opts *sql.TxOptions, change func(context.Context, *sql.Tx) error) error {
	if dbType == "sqlite" || dbType == "sqlite3" {
		return core.RunSQLiteTransaction(ctx, db, opts, change)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck
	tx, err := conn.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	return core.RunCacheTransaction(ctx, tx, func(txCtx context.Context) error {
		return change(txCtx, tx)
	})
}

// storeWithBusyRetry is only for reads and writes safe to repeat in full.
// Never retry a single statement in the middle of a transaction.
func storeWithBusyRetry[T any](ctx context.Context, dbType string, run func() (T, error)) (T, error) {
	if tx, _ := ctx.Value(internalStoreTxKey{}).(*sql.Tx); tx != nil {
		return run()
	}
	return storeBusyAttempts(ctx, dbType, internalStoreSQLiteBusyMaxAttempts, run)
}

// A zero limit permits retries until the settlement context expires.
func storeBusyAttempts[T any](ctx context.Context, dbType string, limit int, run func() (T, error)) (T, error) {
	if limit == 0 {
		if _, bounded := ctx.Deadline(); !bounded {
			limit = internalStoreSQLiteBusyMaxAttempts
		}
	}
	for attempt := 0; ; attempt++ {
		result, err := run()
		if err == nil || (dbType != "sqlite" && dbType != "sqlite3") || attempt+1 == limit || !isInternalStoreSQLiteBusyError(err) {
			return result, err
		}
		if err := waitInternalStoreSQLiteRetry(ctx, internalStoreSQLiteBusyDelay(attempt)); err != nil {
			var zero T
			return zero, err
		}
	}
}

// Keep a bounded set of parameterized reads for the active service engine.
// The same document can serve different owners. Only its variable references
// and structural literals appear in the key, never the JSON arguments.
type storeReadCache struct {
	mu     sync.Mutex
	engine *core.GraphJin
	cache  *lru.Cache[string, *core.PreparedQuery]
}

func (c *storeReadCache) plan(ctx context.Context, engine *core.GraphJin, doc core.Document) (*core.PreparedQuery, error) {
	c.mu.Lock()
	if c.engine != engine || c.cache == nil {
		c.engine = engine
		c.cache, _ = lru.New[string, *core.PreparedQuery](256)
	}
	cache := c.cache
	c.mu.Unlock()
	key := doc.String()
	if p, ok := cache.Get(key); ok {
		return p, nil
	}
	p, err := engine.Prepare(ctx, doc)
	if err != nil {
		return nil, err
	}
	cache.Add(key, p)
	return p, nil
}

func (s *graphjinService) internalStoreGraphQLOnce(ctx context.Context, doc core.Document, raw json.RawMessage) (map[string]json.RawMessage, error) {
	ctx = s.internalStoreContext(ctx)
	var rc *core.RequestConfig
	if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
		rc = &core.RequestConfig{Tx: tx}
	}
	engine := s.gj()
	var res *core.Result
	var err error
	if doc.IsQuery() {
		plan, planErr := s.storeReads.plan(ctx, engine, doc)
		if planErr != nil {
			return nil, planErr
		}
		res, err = plan.Run(ctx, raw, rc)
	} else {
		res, err = engine.Execute(ctx, doc, raw, rc)
	}
	if err != nil {
		return nil, err
	}
	if len(res.Errors) != 0 {
		return nil, fmt.Errorf("%s", res.Errors[0].Message)
	}
	var out map[string]json.RawMessage
	if len(res.Data) != 0 {
		if err := json.Unmarshal(res.Data, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func isInternalStoreSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked")
}

func internalStoreSQLiteBusyDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	delay := internalStoreSQLiteBusyBaseDelay << min(attempt, 5)
	if delay > internalStoreSQLiteBusyMaxDelay {
		return internalStoreSQLiteBusyMaxDelay
	}
	return delay
}

func waitInternalStoreSQLiteRetry(ctx context.Context, delay time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// internalStoreRows executes a mutation or returns one page of a bounded read.
// Reads requiring every row use internalStoreAllRows to avoid the default limit.
func (s *graphjinService) internalStoreRows(ctx context.Context, query gql.Query) ([]map[string]any, error) {
	raw, err := s.internalStoreResult(ctx, query)
	if err != nil {
		return nil, err
	}
	return decodeInternalStoreRows(raw)
}

func (s *graphjinService) internalStoreAllRows(ctx context.Context, query gql.Query) ([]map[string]any, error) {
	return s.internalStoreAllRowsOrdered(ctx, query, "id")
}

// This helper owns pagination. Callers supply a stable ordering key.
func (s *graphjinService) internalStoreAllRowsOrdered(ctx context.Context, query gql.Query, orderField string) ([]map[string]any, error) {
	page := query.OrderBy(gql.Asc(orderField)).Limit(internalStorePageSize).Offset(gql.Param("pageOffset"))
	var out []map[string]any
	for offset := 0; ; offset += internalStorePageSize {
		raw, err := s.internalStoreResult(ctx, page, gql.Vars{"pageOffset": offset})
		if err != nil {
			return nil, err
		}
		rows, err := decodeInternalStoreRows(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) < internalStorePageSize {
			return out, nil
		}
	}
}

func decodeInternalStoreRows(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	return rows, nil
}
