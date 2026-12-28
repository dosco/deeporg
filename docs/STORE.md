# Installation store operations

DeepORG uses one installation database. See [startup settings](../CONFIG.md) for SQLite, PostgreSQL, MySQL and MariaDB.

## Picking a GraphQL entry point

Start with the existing domain helper. For tables available to the reserved internal role, build the operation with `s.storeQuery` and run it through `s.internalStoreRows`. Use `withStoreTx` to carry a transaction through these helpers. The service keeps a bounded cache of prepared reads per engine. Owner and account values come from each invocation. Use `internalStoreAllRows` when the operation needs every page.

For [typed columns](GO.md#generating-typed-columns), use `s.storeTable(n.TableName()).Select(n.ID, n.Title)` with `n := storecols.Notifications`. This resolves the installation schema or table prefix before compilation. Regenerate bindings for all store tables with `go generate ./serv/store_graphql.go` from the repository root after changing the schema. Run `go test ./serv/internal/storecols` to check the generated file. The generator reads logical types, so a boolean stored as an integer still has a `gql.Column[bool]` binding.

Use private row mode when an operation needs a typed scan, bootstrap before discovery, private identity tables, transaction-bound locks, or a database command result. It uses GraphJin's DDL column metadata, expression compiler, SQL renderer, parameter binding and dialects. The fluent table definitions supply the table names and keys.

Build fixed config store operations once at package initialization with `mustStoreDocument`. Pass the resulting document to `st.statement` to compile the operation tree directly. Use `storeBindings` for the mutation values in `Exec` order and `EqParam` for the remaining positional arguments. Use [structured arguments](GO.md#directives-and-arguments) for `on_conflict`, `update_expr` and joins. Keep request data in bound parameters.

**Only trusted service code can use row mode.** It has no request authorization or role filters. Resolve accounts, memberships and permissions before execution and put the appropriate scope in the document. Never accept a document, table name or expression from an API caller through this path.

## Config revisions and polling

The config watcher checks `configGetVersion` every five seconds. It selects only `version` for the config key. A missing row returns `none`. The watcher loads the full configuration when it detects a changed revision.

In [auth_store.go](../serv/auth_store.go), the conditional writes share a version check and increment. The database checks the key and expected version in the same statement that updates the row. For example, the configuration write uses the following bindings.

```go
// At package initialization
var authUpdateIfVersion = mustStoreDocument(authAtVersion.Update(
    storeBindings(authCols.Data, authCols.ExpiresAt, authCols.UpdatedAt)))

// Inside the caller's transaction
result, err := st.statement(authUpdateIfVersion).Exec(ctx, tx,
    string(data), unixMilli(expiresAt), time.Now().UnixMilli(), kind, id, expectedVersion)
if err != nil {
    return false, err
}
n, err := result.RowsAffected()
return n == 1, err
```

`configRowsAtVersion` in [store_config_cas.go](../serv/store_config_cas.go) builds the source and compiler rule reads. Each statement checks the configuration key and version and left joins the requested table. A matching revision with no entries returns one row of NULLs. No rows means the revision changed, so the reader retries the full configuration. Keep the selected columns in scan order and specify the ordering used to reconstruct the original lists.

The compiler caches SQL and variable positions per dialect, schema and document. Bind Go values in numeric order. The compiler orders placeholders for the target driver. `Row` and `Query` return columns in projection order. `Exec` runs one mutation on the supplied pool or transaction. A conditional update must change a value on success because MySQL reports changed rows by default. Use `s.internalStoreExec` for an independent command that should retry SQLite busy errors. Retry an entire transaction at its outer boundary.

## Private GraphQL syntax

These forms are restricted to the service. HTTP, MCP and user queries retain their normal permissions and syntax.

- Each operation has one root. Supply a nonempty `where` for updates and deletes. Use `all: true` for intentional whole-table operations such as replacing the metadata mirror.
- `insert` accepts an object or a list of objects with the same fields in order. `on_conflict: {columns: [kind,id], action: ignore}` names a declared key. For an upsert, use `action: update`, `set` for incoming fields and `update_expr` for calculations using the stored row. MySQL and MariaDB cannot select among multiple matching unique keys.
- `lock: update` requires a transaction and an engine supporting row locks. On SQLite acquire a write lock inside the transaction before reading shared state.
- Use `join` and `on` for composite joins, `{col: "alias.column"}` for column comparisons and `exists` for a correlated predicate. Select an aliased column with `field(from: alias)`. A mutation with `from` maps selected values into the target in one statement. See `workspaceDirectory.changeMembership` and `currentRoleLabel`.

## Changing the schema

Define tables with `ddl.Table` in `serv/internal/storeschema`. Register new groups in `schema.go` and list referenced tables before their dependents. The migration planner, the private GraphQL compiler and the typed-column generator all read this registry. `ddl.MigrationHistory()` provides the shared history table definition. Use `storeMigration` in `serv/store_ddl.go` to assemble the [fluent migration](GO.md#planning-database-migrations) and `migrateStore` to apply it.

The planner inspects only the named tables. It checks physical types, defaults, nullability, generated keys, foreign keys and ordered index columns before writing. A conflicting index, duplicate data for a new unique index, or an incompatible existing column stops the group. Resolve the reported conflict before restarting. Extra objects survive so an older replica can share a store with a newer one.

`threads_last_seen_v1` in `serv/store_ddl.go` is a repeatable backfill. It preserves existing read timestamps and fills only missing values, including those left by older writers. The private `schema_migrations` table records the transformation checksum before it runs and the completion time after verification. Keep previously issued steps unchanged. A new transformation needs a new ID.

SQLite takes an immediate write transaction. PostgreSQL takes a transaction-scoped advisory lock. A crash before commit rolls back both schema and data changes on those backends. MySQL and MariaDB hold a session lock while applying the plan. Their DDL and completed batches can persist after interruption. Restart with the same definitions and migration IDs. Startup inspects the live schema, retries remaining NULL rows and verifies the result before marking completion. The lock serializes migrators. Application traffic can still conflict with a new constraint, so coordinate incompatible changes with writers and keep a tested backup.

Run `go test ./cmd -run '^TestInstallationStoreBackends$' -count=1 -v` with Docker for all four backends. Run `go test ./core ./serv -run '^TestStoreGraphQL|^TestControlStore|^TestInstallationStore|^TestStoreMigrationSIGKILL' -count=1` for compiler, migration, concurrency and process recovery checks.

## Reproducing migration recovery checks

The Build workflow runs the same migration and process recovery tests on SQLite, PostgreSQL 15, MySQL 8.0 and MariaDB 10.11. The three server backends also need local Docker. From the repository root, run

```sh
for db in sqlite postgres mysql mariadb; do
  GJ_TEST_CHAT_DB="$db" go test -race -count=1 -parallel 3 -timeout 10m -v \
    -run '^(TestInstallationStoreMigrations|TestStoreDefinitionComparison|TestStoreMigrationPlanning|TestStoreVersionedMigration|TestStoreMigrationSIGKILL)$' ./serv || exit 1
done
```

`TestInstallationStoreMigrations/config_revisions` checks version polling, source and rule ordering, empty lists, stale revisions and subsequent writes after an upgrade.

The migration recovery test kills a child after adding a column, creating an index, updating the first batch of 260 legacy threads, and recording completion in four separate runs. It reopens each database and checks the committed state, two restarts, preserved indexes, unrelated data and a subsequent write by an older replica.
