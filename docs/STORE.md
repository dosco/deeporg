# Installation store operations

DeepORG uses one installation database. See [startup settings](../CONFIG.md) for SQLite, PostgreSQL, MySQL and MariaDB. Redis or Valkey coordinates background delivery when enabled. Run checkpoints and pending receipt cleanup live in the installation database.

## Picking a GraphQL entry point

Start with the existing domain helper. For tables available to the reserved internal role, build the operation with `s.storeQuery` and run it through `s.internalStoreRows`. Use `withStoreTx` to carry a transaction through these helpers. The service keeps a bounded cache of prepared reads per engine. Owner and account values come from each invocation. Use `internalStoreAllRows` when the operation needs every page.

For [typed columns](GO.md#generating-typed-columns), use `s.storeTable(n.TableName()).Select(n.ID, n.Title)` with `n := storecols.Notifications`. This resolves the installation schema or table prefix before compilation. Regenerate bindings for all store tables with `go generate ./serv/store_graphql.go` from the repository root after changing the schema. Run `go test ./serv/internal/storecols` to check the generated file. The generator reads logical types, so a boolean stored as an integer still has a `gql.Column[bool]` binding.

Use private row mode when an operation needs a typed scan, bootstrap before discovery, private identity tables, transaction-bound locks, or a database command result. It uses GraphJin's DDL column metadata, expression compiler, SQL renderer, parameter binding and dialects. The fluent table definitions supply the table names and keys.

Build fixed statements once at package initialization using generated columns. Wrap `gql.From` queries in `mustStoreDocument` and `gql.Rows` statements in `mustStoreRows`. Both return an immutable `core.Document`. The private compiler takes its operation tree directly through `PrepareDocument`. Keep row data out of the document and pass it separately at execution time.

Use `st.statement` for the auth store, `d.statement` for the workspace directory and `storeStatement` when supplying the database kind and schema directly. For a standalone write that needs SQLite busy retries, pass the document to `s.internalStoreExec`. Inside a transaction, execute on the existing transaction and retry the whole transaction at its outer boundary.

**Only trusted service code can use row mode.** It has no request authorization or role filters. Resolve accounts, memberships and permissions before execution and put the appropriate scope in the document. Never accept a document, table name or expression from an API caller through this path.

## Config revisions and polling

The config watcher checks `configGetVersion` every five seconds. It selects only `version` for the config key. A missing row returns `none`. The watcher loads the full configuration when it detects a changed revision.

The active revision names the settings a replica is serving. A failed reload leaves that revision in place. A replica with an older active revision rejects settings changes until it has loaded the current one. The database also compares the editor's base revision in the write transaction. If another writer commits first, the edit is rejected. Model setup commits the provider settings and encrypted key together.

When the server uses a data cache, it can reuse a sealed copy of the reconstructed configuration. Every load first reads the current record from the installation database. The cache key includes its revision and a digest of the sealed record, so a CLI write or a restore can select a different snapshot even if the writer never contacted the cache. A server write invalidates its config entries after the transaction commits. Version polling and authorization continue to use live reads.

For a file you intend to edit, use `deeporg config export --with-revision > settings.yml`. Keep the revision from the YAML header and pass it to `deeporg config apply --expect REVISION < settings.yml`. Without `--expect`, apply uses the revision it reads when apply starts.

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

The compiler caches SQL and variable positions per dialect, schema and document. Bind Go values in numeric order. The compiler orders placeholders for the target driver. `Row` and `Query` return columns in projection order. `Exec` runs one mutation on the supplied pool or transaction. A conditional update must change a value on success because MySQL reports changed rows by default.

## Fluent row operations

Use `gql.Rows` when a command needs a row lock, a join, a batch or an expression. For example, the [revision update](../serv/store_commands.go) assigns the timestamp and increments the stored revision in a single statement. The arguments to `Exec` are the timestamp followed by the domain.

```go
var revisionCols = storecols.Revisions
var revisionIncrement = mustStoreRows(gql.Rows(revisionCols).
    Where(gql.Match(revisionCols.Domain, "eq", gql.Param("v2"))).
    Update(gql.Set(revisionCols.UpdatedAt, gql.Param("v1"))).
    UpdateExpr(gql.Set(revisionCols.Revision,
        gql.Object(gql.Arg("add", gql.List(revisionCols.Revision, 1))))))
```

- Use `Where` with `Match`, `AllOf` and `AnyOf`. Updates and deletes require a filter. Only the [SQLite metadata mirror](../serv/store_metadata_documents.go) uses `DeleteAll` to clear a table before repopulating it.
- `insertColumns` assigns positional parameters in column order. `IgnoreConflict` takes a declared key. MySQL and MariaDB can match any unique key on a table. For an upsert with calculated fields, see `authUpsert` in [auth_store.go](../serv/auth_store.go).
- For a variable number of rows, call `InsertBatch(count, columns...).Build()` and handle the error. Pass values for the first row in column order, then the second row, and so on. See [access audit writes](../serv/workspace_access_write.go).
- Use `Join`, `At` and `Ref` for comparisons between aliases, `Exists` for correlated predicates and `InsertFrom` for a write from a selection. See [workspace documents](../serv/store_workspace_documents.go).
- `LockForUpdate` requires a transaction and a database with row locks. On SQLite acquire a write lock inside the transaction before reading shared state.

- For a separate business database, commit the final receipt proof in the same transaction as the authorized mutation. When the source grants UPDATE on the proof column, claim the previously committed random marker before issuing the mutation. Only a conditional write that locks the original marker can prove a prepared transaction rolled back. Use `exact` on both the verified step ID and proof during cleanup, even on case-insensitive tables. Pair it with `eq` on the ID so the database can use the existing index. See `chatMutation.execute` and `deleteChatReceipt`.

## Changing the schema

Define tables with `ddl.Table` in `serv/internal/storeschema`. Register new groups in `schema.go` and list referenced tables before their dependents. The migration planner, the private GraphQL compiler and the typed-column generator all read this registry. `ddl.MigrationHistory()` provides the shared history table definition. Use `storeMigration` in `serv/store_ddl.go` to assemble the [fluent migration](GO.md#planning-database-migrations) and `migrateStore` to apply it. Receipt provisioning uses only the receipt table's creation plan so a conflicting object in a business database stays untouched.

[Backfills](../core/ddl/backfill.go) select batches in primary key order, then build a filtered `UpdateExpr` with one predicate group per key. The update checks the target for NULL again. Full batches reuse one compiled statement and the final partial batch binds only its own keys.

The planner inspects only the named tables. It checks physical types, defaults, nullability, generated keys, foreign keys and ordered index columns before writing. A conflicting index, duplicate data for a new unique index, or an incompatible existing column stops the group. Resolve the reported conflict before restarting. Extra objects survive so an older replica can share a store with a newer one.

`threads_last_seen_v1` in `serv/store_ddl.go` is a repeatable backfill. It preserves existing read timestamps and fills only missing values, including those left by older writers. The private `schema_migrations` table records the transformation checksum before it runs and the completion time after verification. Keep previously issued steps unchanged. A new transformation needs a new ID.

SQLite takes an immediate write transaction. PostgreSQL takes a transaction-scoped advisory lock. A crash before commit rolls back both schema and data changes on those backends. MySQL and MariaDB hold a session lock while applying the plan. Their DDL and completed batches can persist after interruption. Restart with the same definitions and migration IDs. Startup inspects the live schema, retries remaining NULL rows and verifies the result before marking completion. The lock serializes migrators. Application traffic can still conflict with a new constraint, so coordinate incompatible changes with writers and keep a tested backup.

Run `go test ./cmd -run '^TestInstallationStoreBackends$' -count=1 -v` with Docker for all four backends. Run `go test ./core ./serv -run '^TestStoreGraphQL|^TestFluentStoreBoundary|^TestControlStore|^TestInstallationStore|^TestStoreMigrationSIGKILL|^TestChatSIGKILL' -count=1` for compiler, migration, concurrency and process recovery checks.

`TestStoreGraphQLDocuments` compiles fixed statements for the applicable databases. `TestFluentStoreBoundary` checks the private compiler entry points. These checks complement the upgrade and recovery tests below.

## Metric watch editor revisions

The console keeps the `edit_revision` it read with a metric watch and passes it in the update for that watch ID. The private compiler checks the previous revision, owner and account in the same statement that writes the new definition and revision. A conflict returns `PRECONDITION_FAILED` and the console keeps the draft until the user decides to load the latest definition. Scheduled readings can advance without changing the editor revision.

The additive migration gives existing watches an initial token derived from their row lifetime. The next definition write issues a stored token. All instances that can change watch definitions need the pilot build for this guarantee. The pilot has no change history or undo.

## Query dependency pilot

To observe one existing durable metric watch, set `GJ_DEPENDENCY_PILOT_WATCH_ID` to its watch ID on one service replica that runs watches. The installation store keeps logical query dependencies for that watch and for saved reads run by their owners on the pilot replica. Each entry is tied to the account, owner, definition, access revision and active catalog. Ordinary queries and agent queries do not create index entries.

A successful configuration preview exposes `dependency_impact` on the preview response. Request that field from `gj_config` or inspect the JSON returned by the configuration tool. The counts cover indexed work in the caller's account. `affected` counts work that uses a changed source. `unknown` includes stale or incomplete plans and plans whose impact cannot be resolved for a global reload. The preview checks up to 100 entries and sets `truncated` when more are available. The index covers only work observed by the pilot.

The watch runner coalesces table-level write hints from GraphJin on the pilot replica and reruns a measurement when the watch has a complete plan that references a changed table. The measurement uses the watch owner's current access. It reads directly from the source and records the observation time and whether the value would have crossed the threshold. The scheduled tick handles actual state changes and deliveries. This is a best-effort observation pilot. Scheduled checks still cover external writes and any missed hints.

To reproduce the database and cache checks, run:

```sh
GJ_TEST_DEPENDENCY_DATABASES=1 GJ_TEST_MIXED_SOURCES=1 \
  go test ./serv -run '^(TestQueryDependencyPilotMatrix|TestCrossSourceCacheMatrix)$' -count=1 -v
```

## Reproducing migration recovery checks

The Build workflow runs the same migration and process recovery tests on SQLite, PostgreSQL 15, MySQL 8.0 and MariaDB 10.11. Install `redis-server` or `valkey-server` on your path. The three server backends also need local Docker. From the repository root, run

```sh
for db in sqlite postgres mysql mariadb; do
  GJ_TEST_CHAT_DB="$db" go test -race -count=1 -parallel 3 -timeout 10m -v \
    -run '^(TestChatSIGKILL|TestChatRedisRecoveryLoad|TestChatUsageCheckpointCommitsWithLedger|TestBackgroundTaskHandoff|TestInstallationStoreMigrations|TestStoreDefinitionComparison|TestStoreMigrationPlanning|TestStoreVersionedMigration|TestStoreMigrationSIGKILL)$' ./serv || exit 1
done
```

`TestInstallationStoreMigrations/config_revisions` checks version polling, source and rule ordering, empty lists, stale revisions and subsequent writes after an upgrade.

The migration recovery test kills a child after adding a column, creating an index, updating the first batch of 260 legacy threads, and recording completion in four separate runs. It reopens each database and checks the committed state, two restarts, preserved indexes, unrelated data and a subsequent write by an older replica.

## Chat recovery checks

The `TestChatRedisRecoveryLoad` test starts six service processes and distributes HTTP chats across them. Each client disconnects after receiving its run ID. The parent kills three randomly selected processes, one before, one during and one after a Redis outage. Redis restarts on the same address with persistence disabled. The last quarter of the chats start while Redis is unavailable. No client resubmits a turn. The three survivors must finish every chat, leaving one order, one usage entry, one assistant reply and one completion event per accepted run. The order table allows duplicates so the test can detect them. Both receipt tables must drain.

CI runs 32 chats per backend. For a larger run set `GJ_TEST_CHAT_LOAD=200` (32 to 500) before running the loop above. Set `GJ_TEST_CHAT_SEED` to the logged value to repeat the selection of victims and timing offsets. Concurrent execution order can vary. The model decisions and worker delay are scripted. The databases, dispatcher, client disconnects and process kills are real. SQLite processes use the same database files. The server databases use separate installation and sales databases with no shared directory.

The `before-commit` case stops the worker after the installation store records the proposed result, immediately before the source driver receives COMMIT. The parent checks that the sale rolled back. Recovery must prove that the original marker is intact, make the sale once, and clean up the final proof. A missing or altered proof still stops the run.

The `live-lead`, `live-worker` and `live-cleanup` cases start three service processes before submitting the HTTP request. The processes have separate working directories and runtime caches. Redis uses TCP. Only the SQLite case shares database files. The harness scripts model decisions and records progress separately from the queue. It kills the lead after a worker finishes, the worker after the source commits, or the cleanup consumer between the destination delete and its acknowledgement. No process starts after the kill. Both survivors must replay the same answer, with one order, one assistant message and one completion event. To run these cases alone, use `GJ_TEST_CHAT_DB=postgres go test -race -count=1 -v -run '^TestChatSIGKILL$/^live-' ./serv`.

The `remote-worker` and `worker-kill` scenarios run a producer with zero consumers, a separate worker and a replacement process. They kill the producer after a completed delegate or kill the delegate after the source transaction commits. `TestBackgroundTaskHandoff` restarts Redis after enqueue and before delivery for watch schedules, watch delivery, approvals, routines, verification and outcome checks. The second service reconstructs each delivery from the installation store.

For one chat crash scenario, use `GJ_TEST_CHAT_DB=mysql go test -race -count=1 -v -run '^TestChatSIGKILL$/^cleanup$' ./serv`. An explicit backend requires the queue server. Without `GJ_TEST_CHAT_DB`, ordinary package tests use SQLite and skip the process tests if Redis and Valkey are both absent.

The restart cases create isolated databases and a local queue. The test kills the first replica at a known point, inspects the committed rows, and starts a second replica. It checks that the order was written once, completed worker results survive, and the reconnecting client sees one terminal event. Missing or mismatched receipts must stop replay. The cleanup scenario kills the first replica after the source receipt is deleted and before the installation store acknowledges it. The replacement must finish cleanup without calling the model again.

### Running recovery checks with a live model

`TestChatRedisRecoveryLive` makes billable calls for the lead and both workers in each chat. It runs only when explicitly enabled. Export the provider key in your shell first. This example uses OpenAI for all three agents.

```sh
export GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY
for db in sqlite postgres mysql mariadb; do
  GJ_TEST_CHAT_LIVE=1 GJ_TEST_CHAT_DB="$db" go test -race -count=1 -timeout 10m -v \
    -run '^TestChatRedisRecoveryLive$' ./serv || exit 1
done
```

The default is eight chats per database. Set `GJ_TEST_CHAT_LIVE_COUNT` to a value from 4 to 32 to change it. Only synthetic orders and a disposable installation are used. The fixture permits direct inserts without approval. Each chat requests two independent writes with different order references. The order references have no uniqueness constraint.

The test kills two randomly selected replicas around a cold Redis restart. It admits the last quarter of the chats during the outage. After Redis restarts it chooses a third victim from the leads with a completed worker. The replacement must finish under a new lease and return the original worker's trace ID. The test checks each reference against the sales database and requires two distinct worker results, a successful mutation per worker, one reply, one usage entry and one completion per chat. Both receipt tables must drain. A model refusal or provider error can fail this test even when delivery succeeds. Interrupted model requests can incur additional provider charges.
