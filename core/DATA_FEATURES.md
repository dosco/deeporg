# Core data features

These features are opt-in on a GraphJin engine or table. Always use the current caller's identity and source permissions for queries and mutations. The database remains responsible for constraints that must also apply to writers outside GraphJin.

See [reusable data operations](DATA_OPERATIONS.md) for actions, change sets, live views and recovery.

## Choosing a feature

A remote client can send the GraphQL operations below. The Go builder in `github.com/dosco/graphjin/core/v4/gql` produces the same documents. The application supplies database connections, permissions, migrations and any state that needs to survive a request.

| When you need to… | GraphQL | Go |
| --- | --- | --- |
| Reuse frequently read data | Name the query. Use `query Latest @fresh` to bypass the cache. | `.Named("Orders")`, `.Fresh()` or `core.WithoutDataCache(ctx)` |
| Select a source explicitly | `@database(name: "west")` on a root | `.Database("west")` |
| Reject a missing or ambiguous target | `require_one: true` | `.RequireOne()` |
| Require a stored value, such as an open order | `require: {status: {eq: $expected}}` | `.Require(gql.Eq("status", gql.Param("expected")))` |
| Prevent lost edits | Read the revision and use `if_revision: $seen` | `.IfRevision(seen).Update(patch)` |
| Inspect or undo a change | `query View @history(revision: $seen)`, then `undo: $seen` on the latest edit | `.History(seen)`, `.Undo(seen)` |
| Keep nonoverlapping edits | `mutation Edit @merge(base: $seen)` | `.MergeFrom(seen).Update(patch)` |
| Retry an uncertain write | `mutation Save @receipt(key: $key)` | `.Receipt(key)` or `.RunWithReceipt(...)` |
| Show which edits are available | `query Actions @permissions` on a row by ID | `.Permissions()` |
| Hide and recover a row | Keyed `delete: true` and `restore: true` on a soft-delete table | `.Delete()`, `.Restore()` |
| [Explain a total and check an edit against it](DATA_OPERATIONS.md#explain-a-metric-and-verify-a-change) | `query @outcome(at_most: 0)` | `gql.Outcome(...).AtMost(0)`, `write.PreviewImpact(...)`, `engine.ApplyReviewedImpact(...)` |
| [Trace one edit across metrics and explain past changes](../docs/METRIC-ANALYSIS.md) | One current `@outcome` per metric. The host supplies the edit or two validity instants. | `MetricRegistry`, `AnalyzeImpact`, `ExplainMetricHistory` |
| [Verify a plan, vary limits and find essential records](../docs/PLAN-EVIDENCE.md) | Current `@outcome` measures and an optional filtered update | `ExplainObjectives`, `ExplainScenarios`, `VerifyObjectives`, `ExploreObjectives`, `ProjectObjectives` |
| [Plan joint assignments and explain infeasible limits](DATA_OPERATIONS.md#coordinate-objectives-and-explain-feasibility) | Current `@outcome` measures bound by the host | `PlanObjectives`, `ObjectiveSearch` |
| [Find opportunities and maintain standing objectives](../docs/OBJECTIVES.md) | Use a scheduled `gj_watch` with `metric.objective` to ask for a reviewed correction when a limit fails or a better choice is available | `DiscoverOpportunities`, `VerifyOpportunityTx` |
| [Compare scenarios and optimize a choice](../docs/SCENARIOS.md) | One filtered update template plus single-root `@outcome` measures sent to the host | `gql.ScenarioTargets`, `CompareScenarios`, `CompareScenariosWithWinner`, `WithScenarios`, `ScenarioReport.History` |
| [Verify all bounds and plan recovery](../docs/SCENARIOS.md#monitor-every-limit-and-propose-recovery) | Check the approved metrics together, then compare original options again if a bound fails. Each recovery requires a new owner decision. | `VerifyScenario`, `PlanScenarioRecovery`, `DecisionEvidence.Observations` |
| Review a proposed change | Supply a read document and a mutation to a trusted host | `write.PreviewMutation(...)`, then `engine.ApplyReviewedMutation(...)` |
| Keep an ordered list in sync | Supply an ordered list query to the host. For a single-source full view use a subscription. | `list.SyncQuery(...)`, `list.WatchQueryChanges(...)` |
| Process every committed write | A configured source records events automatically | `engine.ReadMutationEvents(...)` for trusted consumers |

Check the [database matrix](#database-guarantees) and the deployed schema before choosing a feature. GraphQL introspection lists operation directives and the mutation arguments available for the table. A directive in the language does not guarantee that a source has the required storage. The [coding-agent skill](../cmd/tmpl/skills/graphjin-core/SKILL.md) also explains how to find these capabilities through the catalog.

Check the [stress test](#stress-testing-data-features) for concurrent writes, replay and invalidation across sources. Run the [SQLite walkthrough](../tests/revision/example_data_features_test.go) from the repository root. It creates a temporary database, installs the private tables, warms and invalidates the cache, retries a write, checks a review, merges, undoes and counts committed events.

```sh
go test -count=1 -v ./tests/revision -run '^Example_dataFeatures$'
```

## Cache reads and invalidate on writes

Use a memory cache for a single process. Use a shared Redis cache when replicas need to observe one another's invalidations. The following uses the providers in `github.com/dosco/graphjin/serv/v4`. A Go embedding can also supply its own `core.ResponseCacheProvider`.

```go
settings := serv.CachingConfig{TTL: 120}
cache, err := serv.NewMemoryCache(settings, 128)
// For Redis, construct the provider with serv.NewRedisCache(redisURL, settings).
if err != nil { return err }
defer cache.Close()
cfg.CacheTrackingEnabled = true
engine, err := core.NewGraphJin(&cfg, db, core.OptionSetResponseCache(cache))
if err != nil { return err }
defer engine.Close()
```

Give repeatable reads a name, use bound variables and retain the caller's verified context. Check `result.CacheHit()` after a successful read. Anonymous queries, transactions and offset pagination skip data caching. Preparing a query reuses its compiled plan. `@cacheControl` sets the HTTP header. Neither step enables data caching.

Use `query Latest @fresh { orders(id: $id) { id status } }` to skip cache lookup and filling for an entire request, including joined sources. Apply `core.WithoutDataCache(ctx)` at the worker entry point for **every dynamic agent query**, even a named or prepared one. This ensures the worker cannot opt itself back into caching. Mutations still invalidate dependencies.

After an external writer commits, call `engine.InvalidateCacheRefs(ctx, []core.RowRef{core.DBTableRef("west", "orders")})` for every affected source and table. A raw database write does not produce a GraphJin event. Include trigger effects and other changes that the compiler cannot infer.

On SQLite, use `core.RunSQLiteTransaction` to run several operations in one transaction. Core reserves the connection before it starts the transaction. A lock or deferred constraint can cause SQLite to leave a transaction open after a failed commit. Core rolls it back on that connection or discards the connection if cleanup cannot be verified. The helper runs the callback at most once.

Pass the callback context and the same `RequestConfig.Tx` to every operation. Return an error to roll back. Operations that require their own transaction, such as a receipt, must run separately.

```go
return core.RunSQLiteTransaction(ctx, db, nil, func(c context.Context, tx *sql.Tx) error {
    _, err := engine.GraphQL(c,
        `mutation { jobs(id: $id, update: {phase: "done"}) { id } }`,
        vars, &core.RequestConfig{Tx: tx})
    return err
})
```

For a transaction you already opened, `core.RunCacheTransaction(ctx, tx, run)` manages commit, rollback and cache invalidation. A bare `*sql.Tx` gives Core no way to reclaim a SQLite connection after a failed commit. Use the pool-based helper above for SQLite.

The installation configuration has its own [revision and polling protocol](../docs/STORE.md#config-revisions-and-polling). It checks the live revision and can reuse a sealed snapshot. Use `deeporg config export` and `deeporg config apply` to edit those settings. Open **Settings history** in Setup to review and restore earlier revisions. Keep the installation tables private.

## Conditional mutations

Configure `Table.WritePreconditions.Update` and `Table.WritePreconditions.Delete` using the same filter strings used by role rules. GraphJin combines them with the role and mutation filters. These rules evaluate the stored row. A table with an update rule rejects upserts because their conflict branches cannot uniformly enforce it.

For example, configure a mandatory guard and a separate archive policy when constructing `core.Config`.

```go
cfg.Tables = append(cfg.Tables,
    core.Table{Name: "jobs", Source: "app",
        WritePreconditions: &core.WritePreconditions{Update: `{phase:{eq:"open"}}`}},
    core.Table{Name: "tickets", Source: "app",
        SoftDelete: &core.SoftDeletePolicy{Column: "archived"}},
)
```

For a single request, use `require` to add an inline filter with the same syntax as `where`. Supply an `id` or `where` to select the target. When zero or multiple eligible rows match, Go returns `ErrMatchCount` and GraphQL sets `errors[].extensions.code` to `PRECONDITION_FAILED`. Reread the target before deciding whether to retry. Use `require_one: true` when the existing filters already express the condition. The caller can bind filter values without changing the query document.

```graphql
mutation ShipOrder {
  orders(id: $id, require: { status: { eq: $expected } }, update: { status: "shipped" }) {
    id
    status
  }
}
```

```go
ship := gql.From("orders").
    ByID(gql.Param("id")).
    Require(gql.Eq("status", gql.Param("expected"))).
    Update(gql.Values{"status": "shipped"}).
    Returning("id", "status")
result, err := ship.Run(ctx, engine, gql.Vars{"id": orderID, "expected": "paid"})
```

Use `RequireOne()` for the count check on its own. See [exactly one row](REQUIRE_ONE.md) for the detailed contract. `IfRevision(token)` and `Undo(token)` build the existing revision operations by key. `Restore()` builds the soft-delete restore operation. `RunWithReceipt()` runs a fluent mutation with a retry key. `Build` returns the GraphQL document and bound variables for the other Go APIs below.

## Edit, compare and undo

To protect edits, configure a revision column, seed a unique token for each row and provision history for the fields you intend to record. Follow the [storage and migration guide](REVISIONS.md). The example assumes the current row has `revision`, `title` and `note`, with both text fields recorded. Send each operation separately.

```graphql
query EditForm @permissions {
  items(id: $id) { id title note revision }
}

mutation Save {
  items(id: $id, if_revision: $seen, update: $patch) { id title note revision }
}

query Compare @history(revision: $seen) {
  items(id: $id) { id title note revision }
}

mutation Merge @merge(base: $seen) {
  items(id: $id, update: $patch) { id title note revision }
}

mutation Undo {
  items(id: $id, undo: $current) { id title note revision }
}
```

1. Read the row and keep its token as `$seen`. `extensions.permissions` includes `visible`, `update`, `delete` and any `editable_fields`. A successful write returns a new token when selected.
2. On `PRECONDITION_FAILED`, reread the row. The compare query returns the current selection in `data` and the recorded `before`, `after`, `revision` and available `previous` in `extensions.history`. The starting revision may have only an after-image. Follow `previous` one revision at a time. Reads require current visibility and the same account scope. Treat metadata and current data as separate observations under concurrent writes.
3. If another editor changed only unrelated fields, send the original base token to `@merge`. Include the revision field, every patched field and every dependent field under its original name. To protect a pair of fields together use `@merge(base: $seen, groups: [["title", "note"]])`. On overlap inspect `errors[].extensions.fields`. A concurrent edit after comparison can still fail the final revision check.
4. To reverse the last edit, pass **the token produced by that edit** as `$current`. A successful undo creates another revision. Never substitute the latest token for a rejected stale undo without reviewing what it would reverse.

```go
row := gql.From("items").ByID(id).Select("id", "title", "note", "revision")
view, err := row.Permissions().History(seen).Run(ctx, engine)
if err != nil { return err }
before, after := view.Extensions.History.Before, view.Extensions.History.After
// Show the difference before deciding whether to issue a new edit.
```

Use `row.IfRevision(seen).Update(patch)` to reject any intervening change, or `row.MergeFrom(seen, []string{"title", "note"}).Update(patch)` to protect a group. Run `row.Undo(current)` to reverse the current edit. Pass bound GraphQL variables for row directives. They reject a nonempty `RequestConfig.Vars` map, including variables supplied by HTTP header mappings. History reads own their transaction.

## Retry a write after a lost response

```graphql
mutation Complete @receipt(key: $key) {
  jobs(id: $id, require: {phase: {eq: "open"}}, update: {phase: "done"}) { id phase }
}
```

Provision the receipt store before starting the engine. Use a new nonempty key of at most 256 bytes for each logical mutation. Retry the identical document and variables with the same authenticated identity, scope, namespace and key. The first success has `extensions.receipt.replay == false`. A replay acknowledges the same receipt ID with `replay == true` and omits the original payload. Fetch the row again to get current data. Reusing a key with different inputs returns `IDEMPOTENCY_CONFLICT`.

In Go, use `write.Receipt(key).Run(ctx, engine)` and inspect `result.Extensions.Receipt`, or call `write.RunWithReceipt(ctx, engine, key, vars, nil)` for a separate receipt. Pick one mechanism. The operation directive owns its transaction and cannot combine with another journal, a caller transaction, a nonempty `RequestConfig.Vars` map or `@merge`.

**Upgrading existing receipts.** Earlier builds used an empty namespace for calls that omitted the request namespace. If your engine has a nonempty default, finish outstanding retries on the old build or reconcile their commits before switching. An old implicit receipt cannot be distinguished from one issued for an explicitly empty namespace.

## Review, synchronize and consume events

Review proofs, synchronization checkpoints and the event stream belong to the embedding. They carry caller-specific state or source-wide information. Keep them on the server. A mutation preview actually runs the write and may contact external systems through a trigger.

```go
review := gql.From("jobs").ByID(id).Select("id", "phase", "note")
write := gql.From("jobs").ByID(id).RequireOne().
    Update(gql.Values{"phase": "done"}).Returning("id", "phase")
preview, err := write.PreviewMutation(ctx, engine, review, nil, nil)
if err != nil { return err }
// Show preview.Before and preview.After. Keep the original preview for approval.
// In the approval handler use engine.ApplyReviewedMutation(ctx, preview).
```

If confirmation returns `ErrReviewedDataChanged`, request a new preview. Supply every dependency the reviewer must check. For ordinary live views, use a list query with one stable unique key per root alias.

```go
list := gql.From("jobs").As("queue").Select("id", "phase").OrderBy(gql.Asc("id"))
keys := map[string]string{"queue": "id"}
changes, next, err := list.SyncQuery(ctx, engine, keys, previous, nil, nil)
```

Start with a nil `previous`. Check the error, clear the view on `changes.Reset`, process `changes.Roots["queue"]` and retain `next` only after applying the full order. For polling use `list.WatchQueryChanges(ctx, engine, keys, next, interval)` and cancel the context when the consumer leaves. This shows the current view and may skip intermediate changes. Use the durable event stream below when every committed mutation matters.

## Source setup and guarantees for receipts, previews and events

- **Retry-safe mutations.** Run the migration from `MutationReceiptDDL` on a SQL source. On transactional MongoDB, provision a private `_graphjin_mutation_receipts` collection with its default unique `_id` index. Call `GraphQLWithReceipt` with an application key. The receipt uses the effective request namespace. Omitting the namespace and explicitly passing the engine default identify the same operation. A successful first call returns its normal result and a receipt. A retry returns the receipt acknowledgment. Reusing the key for a different document or variables returns `ErrIdempotencyConflict`. For a result that can be recovered later, use an application-assigned row ID and read it again under the current permissions. A trusted host can call `InspectMutationReceipt` to check an exact, authorized request without running it or reserving the key. A zero receipt means there is no committed proof at that destination.
- **Previewing impact.** `PreviewMutation` runs the normal authorized mutation against a transaction in one source. It returns the mutation result, affected tables and the caller's selected data before and after the write, then rolls back. Enable it only where all effects are transactional. Sequence allocations can survive rollback, and trigger or function calls to other systems can take effect.
- **Confirming reviewed data.** Pass the preview to `ApplyReviewedMutation` under the same identity. Core rereads the selected data and applies the write inside the same transaction. Include every dependency that the caller intends to review and order list selections explicitly. A preview belongs to one engine generation, caller and access scope. After a reload or a change of membership or source policy, request a new preview. Within its scope, a preview can be applied again if its reviewed data still match. A backend can return a transaction error under contention.
- **Approvals across restarts.** For a single filtered update or delete, `gql.MutationTargets(doc)` builds a read using its parsed predicate, variable defaults and routing. Derive a count and a list of all reviewed columns, including each key, from the same read. Supply both documents and the original variables in `core.RowReview`. The report guard permits up to 32 columns and 500 rows. Core rejects incomplete selections and preserves number precision when computing the order-independent digest.
- **Transaction ownership for stored approvals.** Use `PreviewRowsTx` with a new serializable transaction. It calls the host's preview with the complete rows and rolls back. Store the digest with the exact authorized write, source identity, namespace and access scope. Revalidate the grant and the proposal at decision time. Call `ApplyReviewedRowsTx` inside `RunCacheTransaction` on another serializable transaction. Use the same transaction for the callback's write and return any error so the transaction rolls back. The digest checks selected data only. The host owns authorization, binding the approved operation and preventing a second decision.
- **Receipts for stored approvals.** With receipt storage provisioned on SQLite, PostgreSQL, MySQL or MariaDB, call `GraphQLWithReviewedReceipt` with the exact approved mutation, its `RowReview` and the stored digest. Core checks the selection, applies the mutation and records proof in one serializable transaction. Use `InspectReviewedMutationReceipt` with the original source and digest to check after interruption. A receipt confirms the commit even if the mutation deleted the selected rows or changed which rows match. Inspection returns no data from the mutation and never dispatches it.
- **Durable change events.** Run the statements from `MutationEventDDL` on SQL databases. On transactional MongoDB, create private `_graphjin_change_head` and `_graphjin_change_events` collections and seed the head with `{_id: "changes", seq: NumberLong(0)}`. Then enable `OptionSetMutationEvents` for the source. Each event commits with the write and lists its operation and target tables. A trusted consumer calls `ReadMutationEvents` and saves the last processed position. `event.CacheRefs()` maps the targets to cache dependencies. A write involving multiple sources is refused if any source requires an event.

### Consuming change events

Read up to 100 events per call. Save the last successfully handled position for each source. A crash between handling and saving can cause redelivery, so make the consumer idempotent. Each event identifies an operation and its tables. Read row data under the current caller’s permissions when needed. For example, a trusted process can invalidate another cache after downtime.

```go
for {
    page, err := engine.ReadMutationEvents(ctx, source, position)
    if err != nil { return err }
    if len(page) == 0 { break }
    for _, event := range page {
        if err := replica.InvalidateCacheRefs(ctx, event.CacheRefs()); err != nil { return err }
        if err := savePosition(ctx, source, event.Position); err != nil { return err }
        position = event.Position
    }
}
```

Here `replica` is another GraphJin engine using the same source names and `savePosition` is the application's durable checkpoint writer. The event stream only includes writes that went through an engine with events enabled. Coordinate retention with every consumer.

## Row history, merging and lifecycle

- **Row history.** For a revision-enabled table with history columns, `ReadRowRevision` reads the before and after snapshots for one revision token. Supply a normal point query for the currently visible row. The snapshots include the requested recorded fields. The starting token can be read from the first edit's before-image.
- **Three-way merge.** `MergeRow` compares an older revision with current values for the fields being patched and any supplied dependent field groups. It returns the conflicting fields and uses the current revision as the final atomic write check. Select the revision and compared fields by their original field names. An overlapping edit requires caller resolution.
- **Soft delete and restore.** Configure `Table.SoftDelete` with a non-null Boolean marker that defaults to false. The compiler hides archived rows from ordinary reads. A keyed delete sets the marker and restore clears it using delete permission. This policy currently applies to a table without a revision policy. The application owns retention and purge. Verify the policy before sending a delete. An ordinary delete can remove data permanently.

```graphql
mutation Archive { tickets(id: $id, delete: true) { id } }
```

```graphql
mutation Restore { tickets(id: $id, restore: true) { id } }
```

## Read-side helpers

- **Query synchronization.** `SyncQuery` reruns an authorized list query, bypassing the cache. Supply a selected unique scalar key for each root and pass the returned checkpoint with the next call. `WatchQueryChanges` polls for changes. Apply the returned insertions and updates, removals and complete order. Clear the local view on reset. A checkpoint is an opaque Go value. An engine reload or a change to identity, source scope or resolved role resets the view. This mechanism can span sources, with each source evaluated at its own read time. The single-statement subscription poller rejects cross-source roots and relationships. For those views, use a list query with `WatchQueryChanges`.
- **Computed row permissions.** `InspectRowPermissions` evaluates whether one currently visible row can be updated or deleted and returns its editable fields. The decision reflects compiled policy and current values. The mutation still checks permissions and preconditions at execution.

## Database guarantees

A receipt, preview, audited mutation or change event belongs to one source. MySQL and MariaDB require InnoDB. Oracle review transactions lock the base tables in the reviewed selection. [Oracle table lock modes](https://docs.oracle.com/en/database/oracle/oracle-database/26/adfns/sql-processing-for-application-developers.html)

| Source | Receipts | Atomic `require` | Preview and review | History reads and merge | Change events | Soft delete and restore |
| --- | --- | --- | --- | --- | --- | --- |
| SQLite, PostgreSQL, MySQL, MariaDB, SQL Server, Oracle | Yes | Yes | Yes | Yes | Yes | Yes |
| BigQuery, Snowflake, legacy SQL Redshift | Guarded writes | Yes | Revision-checked point update | Yes | Guarded writes | Yes |
| MongoDB replica set or sharded cluster | Yes | Yes | Revision-checked point update | Yes | Yes | Yes |
| Standalone MongoDB | — | Exact scalar ID | — | Yes | — | Exact ID on 6.0+ |
| Cassandra | — | Update or delete by complete key | — | Yes | — | Complete key |
| ClickHouse | — | — | — | Yes | — | — |

- On BigQuery, Snowflake and legacy SQL Redshift, receipts and events accept single-root `require` / `require_one` and revision mutations. Ordinary warehouse mutation plans still need a transaction-safe way to manage scratch tables. BigQuery prohibits permanent DDL inside a transaction, and Snowflake commits an active transaction before DDL. Keep the provisioned journal tables and their seed rows private. BigQuery and Snowflake tests use strict simulators. Redshift coverage exercises the legacy SQL mode. The native Redshift and Databricks connectors are read-only. [BigQuery transactions](https://docs.cloud.google.com/bigquery/docs/transactions), [Snowflake transactions](https://docs.snowflake.com/en/sql-reference/transactions)
- On MongoDB, sharded data can participate in a receipt or change transaction. Keep the private receipt and outbox collections unsharded with their enforced `_id` indexes. A replica-set or sharded review reads the same revision-checked row that the mutation updates. Standalone servers support per-document atomicity and embedded history. They lack multi-document transactions for receipts, previews and change events. [MongoDB transaction availability](https://www.mongodb.com/docs/manual/core/transactions-production-consideration/)
- Cassandra needs every primary-key column and supports scalar equality predicates in a lightweight transaction. Initialize existing soft-delete markers to `false` and explicitly allow filtering on the table when reading active rows. Cassandra conditional batches are partition-local. A receipt stored in the data partition would have a partition-scoped key. ClickHouse's ordinary MergeTree mutation API lacks an atomic match-count or compare-and-delete outcome for general filters. Revision history and merging use a revision-checked write with an application-maintained unique row key. [Cassandra conditional statements](https://cassandra.apache.org/doc/latest/cassandra/developing/cql/dml.html), [ClickHouse transactional support](https://clickhouse.com/docs/concepts/features/operations/insert/transactions)

The read-side helpers run ordinary authorized queries on all listed sources. Use the source's supported filter operators and query shapes. The database and cache matrix uses the fixtures described in [Reproducing the contract tests](REVISIONS.md#reproducing-the-contract-tests).

## Operations across sources

When the same table exists on two sources, give each root a distinct alias and a literal source name.

```graphql
query Regions {
  east: orders @database(name: "east") { id status }
  west: orders @database(name: "west") { id status }
}
```

```go
orders := gql.From("orders").Select("id", "status")
regions := gql.Roots(orders.As("east").Database("east"),
    orders.As("west").Database("west")).Named("Regions")
```

A cross-source relationship uses a direct scalar foreign key. On the local column, set `ForeignKey: "inventory:products.id"` to use the default schema of the target source, including a target with no schema. Use `"inventory:warehouse.products.id"` to select a specific target schema. Its child query runs under the caller's permissions on the target source and supports the target's filters, variables, aliases, ordering, limit and offset. A nested selection can traverse further sources. GraphJin binds child arguments once per selection and looks up each distinct parent key once per selection within the request. This also applies to prepared reads and queries that use `WithoutDataCache`. Each source is read at its own read time.

Before dispatching a multi-source mutation, GraphJin checks for duplicate response names, compiles the selections and binds the SQL inputs for every root and joined selection. Each source then executes independently. A database error can leave writes committed on other sources. GraphQL returns a source-name-ordered list in `extensions.sourceWrites` when it can report the routed writes. Go callers can read `Result.Extensions.SourceWrites` even when the call returns an error. A SQL mutation that writes one source and selects a relationship on another reports only the source it writes. If the relationship lookup fails after commit, the outcome is `applied` with `responseFailed: true`. Check this field before retrying. For cross-source reads, `Result.Hash` covers the assembled data, so an edit to a child also changes the HTTP ETag.

- `not_run` means the write never reached that source.
- `applied` means the source acknowledged the write under its normal write semantics. `responseFailed` means producing that source's response failed after the acknowledgment.
- `unknown` means execution failed or a script stopped before completion after dispatch. The write may have taken effect. Check the source before retrying.

Revision checks, undo, receipts, reviewed writes and durable change events use one source transaction. A multi-source read or mutation response has no shared snapshot across sources.

## Stress testing data features

### All mutation drivers and all 66 pairs

Run the [driver matrix](../scripts/test-data-stress.sh) for changes to the compiler, cache or database drivers. It tests SQLite, PostgreSQL, MySQL, MariaDB, SQL Server, Oracle, MongoDB, Cassandra, ClickHouse, BigQuery, legacy SQL Redshift and Snowflake. The last three use strict DuckDB-backed simulators. They check generated queries and GraphJin behavior locally. Live warehouse concurrency, service limits, permissions and network behavior need separate verification. The native Redshift and Databricks connectors are read-only.

Run from the repository root with Go, Bash, OpenSSL and Docker. The complete run starts nine disposable containers on loopback ports. It uses SQL Server Developer for Linux AMD64 with `ACCEPT_EULA=Y`. Use a Docker host with enough memory for the servers together. The complete run was tested with 16 GiB assigned to Docker.

```sh
./scripts/test-data-stress.sh
GJ_STRESS_QUICK=1 GOFLAGS=-race ./scripts/test-data-stress.sh
GJ_STRESS_DBS=oracle,mongodb,sqlite ./scripts/test-data-stress.sh
```

The first command runs the [driver contracts](REVISIONS.md#reproducing-the-contract-tests) for each cache, then the [stress test](../tests/revision/load_test.go). The contracts check the applicable features in the [database matrix](#database-guarantees), including audit failures, exact match counts, merge, receipts and change events. The other commands run only the stress test. Quick mode keeps all pairs and reduces the data size. Set `GJ_STRESS_DBS` to at least two comma-separated driver names to start only the required servers. Use `mssql` for SQL Server and `mongodb` for MongoDB.

| Full workload | Checks |
| --- | --- |
| 12 drivers × 2 caches | Two engines have separate pools. They share one memory cache or use separate clients of the same Redis instance. Four writers and four readers start together on each of 16 keys. Exactly one writer wins. Overlapping reads must see the starting row or its winner. Reads started after acknowledgement must see the winner. |
| 4,096 prepared reads per driver and cache | Sixteen clients verify every value and revision. At least half must hit the cache. Verify both audit images, undo each winner, reject stale undo and read the restored rows through both engines. |
| 66 pairs × 2 caches | Each query reads both directions. Check every one of 1,024 parents per direction, eight distinct child lookups per direction, field aliases and the assembled response hash. A missing variable must leave both writes unexecuted. A valid write must report both sources as applied and return distinct updated values through the joins. |
| Dynamic worker and prepared `@fresh` queries | Check the execution audit for zero cached fragments. Run the worker against warm data and again after invalidation. The next normal read must still miss and its repeat must hit. |

The runner compiles once, overlaps compilation with startup, runs independent contracts in parallel and seeds shared fixtures in batches. Each directed relationship has its own child keys. Unrelated Redis writes can cause a concurrent fill to be discarded when the cache generation changes. The test keeps writes outside the intervals used for exact hit assertions. It still races writers and readers on the same key.

The MongoDB fixture uses a replica set. Cassandra explicitly enables filtering on the parent scan and uses complete primary keys for child reads and writes. ClickHouse uses distinct application-assigned keys. Cross-source writes have no distributed rollback. Check [per-source outcomes](#operations-across-sources) after errors. Oracle needs large JSON output for these lists. GraphJin requests CLOB output for rows, arrays and the root object. [Oracle JSON_OBJECT](https://docs.oracle.com/en/database/oracle/oracle-database/19/sqlrf/JSON_OBJECT.html), [Oracle JSON_ARRAYAGG](https://docs.oracle.com/en/database/oracle/oracle-database/19/sqlrf/JSON_ARRAYAGG.html)

### Installation databases and service workloads

From a source checkout, start with the small regression test. It runs in the ordinary service suite and uses disposable SQLite files. Install `redis-server` or `valkey-server` for the Redis case. The small run can skip Redis if neither binary is present. The stress run requires one.

```sh
go test -count=1 -v ./serv -run '^TestDataFeaturesLoad$'
```

For a full local workload, set `GJ_DATA_STRESS=1`. This also runs the cross-source cases with two SQLite databases. To focus on one remote database, set `GJ_TEST_CHAT_DB` to `postgres`, `mysql` or `mariadb`. Each run starts its own disposable databases. Use `-race` to check Go memory access independently of database contention.

```sh
GJ_DATA_STRESS=1 go test -count=1 -timeout=12m -v ./serv -run '^TestDataFeaturesLoad$'
```

For all four installation databases, both caches and all six distinct database pairings, start Docker and run the following command. It reuses the PostgreSQL, MySQL and MariaDB containers with separate fixture databases. Each single-source run has its own connection pools. Each database and cache combination can run in parallel with the cross-source group. Use `-parallel=2` if local resources are limited.

```sh
GJ_DATA_STRESS=1 GJ_TEST_MIXED_SOURCES=1 go test -count=1 -timeout=12m -v ./serv -run '^TestDataFeaturesLoad$'
```

For the race detector, limit parallel subtests so the database servers and Redis still have CPU time. This keeps all 64 clients per workload and runs the same assertions. Check each case for cache hits as well as correct results. A heavily loaded host can spend more time serving reads directly from the database.

```sh
GJ_DATA_STRESS=1 GJ_TEST_MIXED_SOURCES=1 go test -race -parallel=4 -count=1 -timeout=15m -v ./serv -run '^TestDataFeaturesLoad$'
```

### What the service workload checks

Each single-source stress case uses two engines, up to 64 clients and a 16,384-row ordered view. The engines share a memory provider or connect through separate Redis clients. Each engine has its own SQL pool.

| Workload per database and cache | Required result |
| --- | --- |
| Eight writers and eight readers per contested row, across 256 rows | One revision wins per row. Overlapping reads return either the starting revision or that winner. Reads begun after acknowledgement must return the winner. |
| 65,536 prepared reads after the writes | Every result matches the winning row and at least half are cache hits. |
| Failure during audit insertion, grouped and independent merges, stale and current undo | The failed update rolls back. Dependent edits conflict. Undo restores the selected values and creates a fresh token. Both engines and the synchronized view agree. |
| 1,024 attempts with 256 receipt keys | Each key identifies one commit. Replays omit prior data. Reusing a key for a different job fails. |
| Stored conditions, exact match counts, 256 reviews and 256 archive/restore cycles | Zero and multiple matches fail. Permissions follow the stored row. A preview leaves no committed event. A changed review cannot be applied again. |
| Drain the event stream and inspect stored rows | Exactly 1,792 committed events, 1,536 audit images and 256 receipts. Event positions are contiguous in these isolated sources. Shared event streams can have gaps for one source. |
| Four configuration writers per round for 64 rounds | A single edit or undo advances each revision. Both stores see the winning settings and pagination returns the complete history. |

Each source pairing checks 4,096 parents sharing 32 child keys. The test counts lookups, checks every joined value, forces a partial commit and compares the assembled response hash. A prepared `@fresh` query and four dynamic worker queries read the external change without using or replacing the normal cached result.

Use Go subtest names to repeat a failing case. This example runs just MySQL with Redis. The second command isolates the high-volume join on PostgreSQL and MariaDB with the in-memory cache.

```sh
GJ_DATA_STRESS=1 GJ_TEST_CHAT_DB=mysql go test -count=1 -timeout=12m -v ./serv -run '^TestDataFeaturesLoad$/^mysql$/^redis$'
GJ_DATA_STRESS=1 GJ_TEST_MIXED_SOURCES=1 go test -count=1 -timeout=12m -v ./serv -run '^TestDataFeaturesLoad$/^cross$/^postgres_mariadb$/^memory$/^load$'
```

The fixture batches inserts, prepares hot reads once and uses a bounded worker pool. It polls the synchronized view immediately. No test depends on sleeping for cache expiry. Use the phase timings to diagnose regressions. They include local database and scheduling costs and are unsuitable for estimating production throughput.

Configuration history and installation migrations use SQLite, PostgreSQL, MySQL and MariaDB. The [driver matrix](#all-mutation-drivers-and-all-66-pairs) covers the wider set of GraphJin data sources.

## Reproducing cross-source checks

Run `go test -race ./core/...` for compiler, access and execution tests. With Docker and `redis-server` available, run the six pairings of SQLite, PostgreSQL, MySQL and MariaDB with both caches.

```sh
GJ_TEST_MIXED_SOURCES=1 go test -race -count=1 -timeout=15m ./serv \
  -run '^Test(CrossSourceCacheAndRevisions|WorkerDynamicQueriesBypassCache|MultiSourceMutationInvalidatesEachCommit)$'
```

The mixed tests exercise joins, binding, partial writes, independent histories and worker cache bypass. For the installation store, run the following from the repository root.

```sh
for db in sqlite postgres mysql mariadb; do
  GJ_TEST_CHAT_DB="$db" go test -race -count=1 -timeout=15m ./serv \
    -run '^Test(InstallationConfigHistory|StoredConfigDataCache|DataCacheContract|WorkerDynamicQueriesBypassCache)$' || exit 1
done
```
