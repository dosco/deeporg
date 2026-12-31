# Core data features

These features are opt-in on a GraphJin engine or table. Always use the current caller's identity and source permissions for queries and mutations. The database remains responsible for constraints that must also apply to writers outside GraphJin.

## Conditional mutations

Configure `Table.WritePreconditions.Update` and `Table.WritePreconditions.Delete` using the same filter strings used by role rules. GraphJin combines them with the role and mutation filters. These rules evaluate the stored row. A table with an update rule rejects upserts because their conflict branches cannot uniformly enforce it.

For a single request, use `require` to add an inline filter with the same syntax as `where`. Supply an `id` or `where` to select the target. The mutation returns `ErrMatchCount` if zero or multiple eligible rows match. Use `require_one: true` when the existing filters already express the condition. The caller can bind filter values without changing the query document.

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

Use `RequireOne()` for the count check on its own. `IfRevision(token)` and `Undo(token)` build the existing revision operations by key. `Restore()` builds the soft-delete restore operation. `RunWithReceipt()` runs a fluent mutation with a retry key. `Build` returns the GraphQL document and bound variables for the other Go APIs below.

## Receipts, previews and events

- **Retry-safe mutations.** Run the migration from `MutationReceiptDDL` on a SQL source. On transactional MongoDB, provision a private `_graphjin_mutation_receipts` collection with its default unique `_id` index. Call `GraphQLWithReceipt` with an application key. A successful first call returns its normal result and a receipt. A retry returns the receipt acknowledgment. Reusing the key for a different document or variables returns `ErrIdempotencyConflict`. For a result that can be recovered later, use an application-assigned row ID and read it again under the current permissions.
- **Previewing impact.** `PreviewMutation` runs the normal authorized mutation against a transaction in one source. It returns the mutation result, affected tables and the caller's selected data before and after the write, then rolls back. Enable it only where all effects are transactional. Sequence allocations can survive rollback, and trigger or function calls to other systems can take effect.
- **Confirming reviewed data.** Pass the preview to `ApplyReviewedMutation` under the same identity. Core rereads the selected data and applies the write inside the same transaction. Include every dependency that the caller intends to review and order list selections explicitly. The preview is an in-process value and can be applied again if its reviewed data still match. A backend can return a transaction error under contention.
- **Durable change events.** Run the statements from `MutationEventDDL` on SQL databases. On transactional MongoDB, create private `_graphjin_change_head` and `_graphjin_change_events` collections and seed the head with `{_id: "changes", seq: NumberLong(0)}`. Then enable `OptionSetMutationEvents` for the source. Each event commits with the write and lists its operation and target tables. A trusted consumer calls `ReadMutationEvents` and saves the last processed position. `event.CacheRefs()` maps the targets to cache dependencies. A write involving multiple sources is refused if any source requires an event.

## Row history, merging and lifecycle

- **Row history.** For a revision-enabled table with history columns, `ReadRowRevision` reads the before and after snapshots for one revision token. Supply a normal point query for the currently visible row. The snapshots include the requested recorded fields. The starting token can be read from the first edit's before-image.
- **Three-way merge.** `MergeRow` compares an older revision with current values for the fields being patched and any supplied dependent field groups. It returns the conflicting fields and uses the current revision as the final atomic write check. Select the revision and compared fields by their original field names. An overlapping edit requires caller resolution.
- **Soft delete and restore.** Configure `Table.SoftDelete` with a non-null Boolean marker that defaults to false. The compiler hides archived rows from ordinary reads. A keyed delete sets the marker and restore clears it using delete permission. This policy currently applies to a table without a revision policy. The application owns retention and purge.

## Read-side helpers

- **Query synchronization.** `SyncQuery` reruns an authorized list query, bypassing the cache. Supply a selected unique scalar key for each root and pass the returned checkpoint with the next call. `WatchQueryChanges` polls for changes. Apply the returned insertions and updates, removals and complete order. Clear the local view on reset. A checkpoint is an opaque Go value. This mechanism can span sources, with each source evaluated at its own read time.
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
