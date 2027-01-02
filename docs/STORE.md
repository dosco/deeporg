# Installation store operations

DeepORG uses one installation database. See [startup settings](../CONFIG.md) for SQLite, PostgreSQL, MySQL and MariaDB. Redis or Valkey coordinates background delivery when enabled. Run checkpoints and pending receipt cleanup live in the installation database.

## Picking a GraphQL entry point

Start with the existing domain helper. For tables available to the reserved internal role, build the operation with `s.storeQuery` and run it through `s.internalStoreRows`. Use `withStoreTx` to carry a transaction through these helpers. The service keeps a bounded cache of prepared reads per engine. Owner and account values come from each invocation. Use `internalStoreAllRows` when the operation needs every page.

For a state change, use `Require` with the stored conditions or `RequireOne` for an exact row count. Handle `core.ErrMatchCount` before publishing a notification or advancing a worker. Use `gql.ChangeSet` for related writes to physical tables. [Task verification](../serv/tasks_verify.go) commits the guarded status update and its evidence together. A verified internal store operation can pass a managed transaction through `withStoreTx`. [Watch events](../serv/watch_checkpoint.go) use that transaction to commit the change set and delivery revision together.

SQLite can reject a commit while a reader holds a lock. Go then considers the transaction finished even if SQLite still has it open. For guarded approval claims and atomic connector settlements, [Core keeps the connection reserved](../core/write_transaction.go) until it rolls back the failed commit or discards a connection it cannot verify. The service retries the complete store action only for recognized contention errors. After dispatch, only the decision and audit entry may be retried. Never repeat the provider call. [Document reports](../serv/document_read.go) release read-only SQLite snapshots by rolling back. Cache hits open no transaction.

For [typed columns](GO.md#generating-typed-columns), use `s.storeTable(n.TableName()).Select(n.ID, n.Title)` with `n := storecols.Notifications`. This resolves the installation schema or table prefix before compilation. Regenerate bindings for all store tables with `go generate ./serv/store_graphql.go` from the repository root after changing the schema. Run `go test ./serv/internal/storecols` to check the generated file. The generator reads logical types, so a boolean stored as an integer still has a `gql.Column[bool]` binding.

Use private row mode when an operation needs a typed scan, bootstrap before discovery, private identity tables, transaction-bound locks, or a database command result. It uses GraphJin's DDL column metadata, expression compiler, SQL renderer, parameter binding and dialects. The fluent table definitions supply the table names and keys.

Build fixed statements once at package initialization using generated columns. Wrap `gql.From` queries in `mustStoreDocument` and `gql.Rows` statements in `mustStoreRows`. Both return an immutable `core.Document`. The private compiler takes its operation tree directly through `PrepareDocument`. Keep row data out of the document and pass it separately at execution time.

Use `st.statement` for the auth store, `d.statement` for the workspace directory and `storeStatement` when supplying the database kind and schema directly. For a standalone write that needs SQLite busy retries, pass the document to `s.internalStoreExec`. Inside a transaction, execute on the existing transaction and retry the whole transaction at its outer boundary.

**Only trusted service code can use row mode.** It has no request authorization or role filters. Resolve accounts, memberships and permissions before execution and put the appropriate scope in the document. Never accept a document, table name or expression from an API caller through this path.

## Where DeepORG uses Core data operations

Check [data features](../core/DATA_FEATURES.md) and [reusable operations](../core/DATA_OPERATIONS.md) for driver support and storage requirements. The following examples distinguish operations that the service builds from those an authorized caller can request on a configured source.

| Operation | DeepORG example |
| --- | --- |
| Write guards and atomic batches | [Tasks](../serv/tasks.go) use `Require` to check stored state and `gql.ChangeSet` to save a note with its parent update. [Threads](../serv/threads.go) guard run claims and use `RequireOne` for the parent of a message. [Report schedules](../serv/document_schedule.go) guard the owner, account, creation time and last update on save. The [watch runner](../serv/watch_checkpoint.go) commits scheduled, absence and subscription events with their guarded checkpoints and delivery revision. |
| Worker claims | [Watch delivery](../serv/watch_delivery.go) uses `Require` for the pending claim, dispatch, recovery and receipt. A worker that loses its claim stops before dispatch. If a send was interrupted, check the destination before retrying. |
| Revision conflicts, history and undo | [Auth and config](../serv/auth_store.go), [documents](../serv/document_store.go) and [reviews](../serv/human_review.go) use `ExecRevision`. Setup keeps encrypted snapshots across several tables. [Metric watches](../serv/metric_watch_history.go) record definition edits in a private Core journal. Undo creates a new revision. |
| Three-way merge and lifecycle | [Document merge](../agent/document_merge.go) reconciles blocks and records. The metric editor uses `CheckRowMerge` before validating and committing a sparse update. [Document archive](../serv/document_archive.go) uses Core soft delete and restore on private document heads. Deleting a saved artifact still follows its existing lifecycle. |
| Receipts and cross-source recovery | The [data worker](../agent/agent.go) and the [CLI data handler](../serv/mcp_tools.go) preserve Core extensions for ordinary execution, including receipt replays and partial outcomes. Callers must provision storage and explicitly request recovery. [Chat](../serv/chat_receipt.go) and [workflow steps](../serv/workflow_receipts.go) also need durable execution evidence. |
| Interrupted goals | [Goal approvals](../serv/goal_approval.go) store a private `core.GoalRun` in `result_json` with the approval claim. `decided_at` guards takeover and settlement. [Resume the original approval](../core/DATA_OPERATIONS.md#recover-an-interrupted-goal) using the owner and original hash. SQLite, PostgreSQL, MySQL and MariaDB use separate goal keys in the private chat receipt table. Provision Core mutation receipts for SQL Server. Retain the receipts through recovery. |
| [Scenario decisions](SCENARIOS.md) | The [service](../serv/scenario.go) pins the scope, metric revisions, alternatives and comparison in the approval's private `summary_json`. The hash covers the original evidence. The conditional claim or rejection saves the owner's reason in the same write. Settlement preserves the source receipt and schedules a primary check or [all-bound monitoring](SCENARIOS.md#monitor-every-limit-and-propose-recovery). The [monitor](../serv/scenario_monitor.go) checks the due time and claim token, appends private observations to the summary, and saves any new pending review in the same store transaction. The next due time identifies a new job. No application write occurs during settlement. The authorized read reconstructs `decision_history` without exposing the other bindings. No additional approval table or independent writer is involved. |
| Mutation preview and approval | [Approval preflight](../serv/approvals.go) uses `ExplainDocument` and `RollbackCacheTransaction`. For updates and deletes, [the service](../serv/approval_targets.go) derives both reads with `gql.MutationTargets` and stores the `PreviewRowsTx` digest with the proposal. On supported SQL sources with Core receipt storage, [ordinary single-source approvals](../serv/approval_receipt.go) commit a receipt with the insert, update or delete. For reviewed updates and deletes, Core verifies the stored digest in the same transaction. **Check if the change committed** inspects the receipt under current permissions. Missing proof leaves the outcome unconfirmed. |
| Cache invalidation and fresh reads | [Store transactions](../serv/control_store_internal.go) use `RunCacheTransaction`. [Metric watches](../serv/metric_watch.go), [verification](../serv/tasks_verify.go) and dynamic agent reads bypass the data cache. [Artifact](../serv/artifacts.go), skill and bot-profile saves commit the catalog revision in the same transaction. |
| Cross-source reads and report pages | The [GraphQL endpoint](../serv/http.go) delegates routing to Core. [Document reads](../serv/document_read.go) use `ExecuteReport` and `ExecuteReportPage` with the reader's scope. [Report subscriptions](../serv/document_views.go) use `SubscribeReport`. [Mission Control task history](../serv/tasks.go) filters and pages the selected task's entries in the installation database. |
| Permissions, contracts, plans and budgets | [Document update forms](../serv/document_action.go) check `Contract` for row access, editable fields and revision requirements before review and again before new submissions. Authorized queries can request `@permissions`, `@contract`, `@explain` and `@budget`. The [metric executor](../serv/metric_store.go) and [data worker](../serv/agent_runtime.go) set host database-call limits on reads. |
| Computed fields and past values | [Agent runs](../serv/threads.go) select `total_tokens`, computed by the store from input and output counts. `as_of` selects valid rows. `@history(as_of: ...)` reconstructs a recorded projection for a currently visible row. Neither selects a Setup revision. |
| Named actions, checks and transitions | [Private actions](../serv/store_actions.go) guard Inbox decisions by state, owner, account and proposal hash. Connector settlement includes its activity insert. Watch deletion checks both tables before commit. Workflow receipts require a registered transition from running to completed or failed, including time and result digest. |
| Live lists | [Document collaboration](../serv/document_presence.go) follows the newest capture ID through `Live` for the owner. Compare the grant and head before emitting a presence frame. [Inbox notices](../serv/inbox_sync.go) use `SyncQuery` on the newest 100 rows across authorized membership pairs. The [console revision reader](../serv/console_events.go) wakes the stream. |
| Durable events | [Cache replay](../serv/cache_mutation_events.go) uses `ReadMutationEvents` and `InvalidateCacheRefs` for explicitly enabled business sources. |
| Compensation | Go hosts can pass a `gql.CompensatingAction` to `serv.OptionSetActions`. The [direct GraphQL handler test](../serv/mcp_test.go) exercises a rejected second source, a guarded inverse and replay. The service never infers an inverse for arbitrary user writes or connector calls. |

To list current fluent Go imports, run `rg -l -g '*.go' -g '!*_test.go' '"github.com/dosco/graphjin/core/v4/gql"' serv agent cmd codesql`. This includes the [console generator](../serv/internal/tools/consolequeries/main.go). Follow `storeQuery` and `internalStoreRows` to find service callers that share a builder.

### Cache recovery from mutation events

Provision the [Core event journal](../core/DATA_FEATURES.md) on each participating business database first. Enable recording on every GraphJin writer that should publish changes. In DeepORG settings, list the exact source names under `caching` and keep response caching enabled.

```yaml
caching:
  mutation_event_sources: [orders]
```

Restart each participating service after changing the list. This setting is opt-in. It adds a journal write in the source transaction and requires a supported source with the necessary privileges. Core rejects ordinary multi-source mutations involving an event-enabled source. Writes made outside GraphJin require separate invalidation. The service never provisions a journal on an application database.

Each reader checks for committed events every two seconds and continues immediately through full pages. Redis replicas share a checkpoint per cache namespace and physical source configuration. The reader advances it after successfully invalidating the page. A failed pass can safely repeat. Each memory cache keeps its own position for the lifetime of the process and replays retained events on startup. Keep the journal available through the longest expected outage. Use a fresh cache namespace if you reset the journal at the same connection address. Use fresh reads where a decision cannot tolerate the replay delay.

## Config revisions and polling

The config watcher checks `configGetVersion` every five seconds. It selects only `version` for the config key. A missing row returns `none`. The watcher loads the full configuration when it detects a changed revision.

The active revision names the settings a replica is serving. A failed reload leaves that revision in place. A replica with an older active revision rejects settings changes until it has loaded the current one. The database also compares the editor's base revision in the write transaction. If another writer commits first, the edit is rejected. Model setup commits the provider settings and encrypted key together.

When the server uses a data cache, it can reuse a sealed copy of the reconstructed configuration. Every load first reads the current record from the installation database. The cache key includes its revision and a digest of the sealed record, so a CLI write or a restore can select a different snapshot even if the writer never contacted the cache. A server write invalidates its config entries after the transaction commits. Version polling and authorization continue to use live reads.

Each successful config write records audit metadata and an encrypted snapshot in the private `installation_config_revisions` table. The config row, source definitions, compiler rules, and history commit together. When upgrading an existing installation, the first successful write also archives the prior current revision as a baseline. The snapshot retains the source credentials and encrypted model key needed to restore that revision. Keep the history and its seal key protected alongside the current configuration.

Installation administrators can open **Settings history** in the web console’s **Setup** page. The list shows when each revision was saved and identifies any revision restored from an earlier one. Select **Restore** on an earlier revision and confirm to save those settings as a new revision. The server rejects the restore if someone else has saved another change since you opened the confirmation. The saved revision takes effect through the usual configuration reload.

In [auth_store.go](../serv/auth_store.go), the database checks the key and expected version in the same statement that updates the row and increments the version. The configuration write uses the following bindings.

```go
// At package initialization
var authUpdateIfVersion = mustStoreDocument(authAtVersion.Update(
    storeBindings(authCols.Data, authCols.ExpiresAt, authCols.UpdatedAt)))

// Inside the caller's transaction
err := st.statement(authUpdateIfVersion).ExecRevision(ctx, tx,
    string(data), unixMilli(expiresAt), time.Now().UnixMilli(), kind, id, expectedVersion)
if errors.Is(err, core.ErrRevisionConflict) {
    return false, nil
}
return err == nil, err
```

Use `s.internalStoreRevision` for a standalone versioned edit. It includes bounded SQLite retries. For a caller-owned transaction, retry the entire transaction. Keep plain `Exec` and check `RowsAffected` when zero rows is an ordinary outcome, such as a duplicate insert with `IgnoreConflict`.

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

The editor reads `edit_revision` and `definition_revision` with the watch. It submits only the fields it changed and sends the original definition token as `merge_from`. If another editor changed a different field, Core checks the recorded base and the service validates the combined definition. A query, its variables and its metric comparison change together. Overlapping edits return `PRECONDITION_FAILED` and the console keeps the draft.

The first definition change seeds `metric_definitions` from the previous watch, including for watches created before the upgrade. The [save path](../serv/metric_watch_history.go) writes the [Core journal](../core/REVISIONS.md) and updates the runnable watch in one transaction. A failed check of the watch ID, owner, account, edit token or timestamps rolls back both. Upgrade all writers together. A scheduler tick leaves the editor token alone. A pause changes the editor token without adding a definition revision.

Owners can open **Edit history** to see the last ten edits. The account-scoped `GET /api/v1/watches/{id}/history` hides variable and delivery values. **Undo latest edit** submits `edit_revision` and `undo_revision` for the reviewed head. The service checks current permissions, runs normal watch validation and approval checks, and saves undo as another revision. The REST editor sends the same sparse patch to `PATCH /api/v1/watches/{id}` and receives HTTP 409 for an overlapping edit or stale undo. It never rewinds readings, approval decisions or delivery results. Deleting the watch removes its definition and journal.

## Private document archive

Owners can archive a private document from Documents and restore the same revision from Archived. Remove sharing, schedules and maintenance first. Saving a report schedule advances the document’s `schedule_version` in the same Core change set. An archive checks the previous token, so a concurrent schedule cannot be stranded on a hidden document. Ordinary reads exclude archived heads. Only the owner can list archived heads within the same account, membership and source scope. The service rechecks evidence before displaying titles or restoring a document. Archive and restore require update and delete access. The existing `restore` operation still saves a past document version. `unarchive` makes an archived document visible again.

### Private plan comparisons

The nullable `messages.plan_checks` field holds a [bounded list of what-if comparisons](PLAN-EVIDENCE.md#rechecking-and-debugging). It is outside the transcript projection. Only the owner's private inspection path reads it, under current thread and source access. A guarded update checks the previous value, so simultaneous comparisons cannot overwrite one another silently. Deleting the message removes its list. No backfill is needed for older messages.

## Reproducing migration recovery checks

The Build workflow runs the same migration and process recovery tests on SQLite, PostgreSQL 15, MySQL 8.0 and MariaDB 10.11. Install `redis-server` or `valkey-server` on your path. The three server backends also need local Docker. From the repository root, run

```sh
for db in sqlite postgres mysql mariadb; do
  GJ_TEST_CHAT_DB="$db" go test -race -count=1 -parallel 3 -timeout 10m -v \
    -run '^(TestChatSIGKILL|TestChatRedisRecoveryLoad|TestChatUsageCheckpointCommitsWithLedger|TestBackgroundTaskHandoff|TestGuardedStoreOperations|TestMetricWatchRevisionStoreUpgrade|TestInstallationStoreMigrations|TestStoreDefinitionComparison|TestStoreMigrationPlanning|TestStoreVersionedMigration|TestStoreMigrationSIGKILL)$' ./serv || exit 1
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
