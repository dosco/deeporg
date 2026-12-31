# Revision-checked updates

A table can require callers to supply the revision they last read. Each successful update generates a new UUID. Supplying the same revision twice can change the row only once. Configure `HistoryColumns` to record before and after values and allow undo.

```go
core.Table{
    Name: "items", Source: "app",
    Revision: &core.RevisionPolicy{
        Column: "revision",
        HistoryColumns: []string{"description", "quantity"},
    },
}
```

Read the revision with the data being edited. Supply that token exactly as returned, then retain the new token from the update result. Text revisions and account identifiers are case-sensitive even if the source normally ignores case.

An embedding application can omit `account_id` for unscoped history. If supplied, it must be a non-empty string or an integer.

```graphql
query ReadItem($id: ID!) {
  items(id: $id) { description quantity revision }
}

mutation EditItem($id: ID!, $seen: String!, $patch: JSON!) {
  items(id: $id, if_revision: $seen, update: $patch) {
    description quantity revision
  }
}

mutation UndoEdit($id: ID!, $seen: String!) {
  items(id: $id, undo: $seen) { description quantity revision }
}
```

Undo is a new conditional update. It restores the recorded fields and issues a fresh token. It requires the current write permissions, the same account scope and history configuration, and the revision produced by the change being undone. A stale revision, a missing row, or a row excluded by the write filter produces `core.ErrRevisionConflict` and the GraphQL error code `PRECONDITION_FAILED`. A database or history failure returns its own error.

The Go fluent builder provides `ByID(...).IfRevision(...).Update(...)` and `ByID(...).Undo(...)`. For a snapshot, use `query @history(revision: $seen)` or `History(seen)`. To apply a nonoverlapping edit, use `mutation @merge(base: $seen)` or `MergeFrom(seen)`. Go hosts can also use `ReadRowRevision` and `MergeRow` directly. If the host must validate a combined record before writing, use `CheckRowMerge` with the sparse patch and any groups of related fields. It checks for overlap and returns the current token without writing. Validate the merged fields against that exact head, then use the token in `IfRevision` when saving. A concurrent change invalidates the write. [Core data features](DATA_FEATURES.md)

## Preparing a source

Use an application migration to give each existing row a distinct initial revision and set a default for new rows. Use a non-null text column that can hold a 36-character UUID, or a native UUID on a supported source. Every other writer of the table must also issue a fresh token for every update and every row lifetime. The revision protects against changes made with that protocol.

On SQL sources, create a private history table in the same schema if history is enabled. Use the exact physical names and native types of every primary-key and history column. Include both phases of each change. For example, the following PostgreSQL migration defines history for the policy above.

```sql
CREATE TABLE _gj_revision_items (
    gj_change   varchar(36) NOT NULL,
    gj_phase    varchar(8) NOT NULL,
    gj_previous text NOT NULL,
    gj_undo     text,
    gj_actor    text,
    gj_role     text NOT NULL,
    gj_scope    text,
    gj_shape    varchar(64) NOT NULL,
    gj_at       timestamptz NOT NULL,
    id          bigint NOT NULL,
    description text,
    quantity    integer,
    PRIMARY KEY (gj_change, gj_phase)
);
```

Use the target database's timestamp and string types. Startup checks the history column types, lengths and numeric precision when the driver reports them. On Snowflake, the physical history name starts with `_GJ_REVISION_` and ends with the physical table name. MySQL and MariaDB require InnoDB. On standard Snowflake and BigQuery tables, maintain unique source keys in the data-loading pipeline. GraphJin checks affected-row counts inside the transaction. Give the engine permission to read and insert history and restrict direct access to trusted operators. Operators can read the private table to inspect history. `gj_previous` links to the preceding revision and `gj_undo` identifies the change being reversed.

| Source | History storage and write behavior |
| --- | --- |
| MongoDB replica set or sharded cluster | The source transaction inserts a BSON document into `_gj_revision_<collection>` under the new revision ID. On a sharded cluster, provision the history collection first and ensure that each source `_id` identifies one document across shards. [MongoDB unique indexes](https://www.mongodb.com/docs/manual/core/index-unique/) |
| Standalone MongoDB | A single document update appends a receipt to the private `_gj_revision_history` array. When promoting the server to a replica set, migrate these receipts into the history collection to keep existing edits undoable. |
| Cassandra | Add a regular text column named `"_gj_revision_history"`. A lightweight transaction checks the revision and writes the row and its history together. |
| ClickHouse | Use a MergeTree or ReplicatedMergeTree table with a unique row key maintained by the application. Add a String column named `_gj_revision_history`. A synchronous mutation records the edit and its receipt together. A revision-only policy retains an empty receipt keyed by the new token. |

History kept in a document or row grows with the number of edits to that row. The database's document or value size limit bounds how much history it can hold.

## Reading history under load

On MySQL and MariaDB, GraphJin checks visibility and selects the requested history inside one read-only InnoDB transaction at `REPEATABLE READ`. Both reads see a consistent snapshot, even while a writer holds uncommitted history changes. A merge still checks the current token at write time. Reviewed writes retain their serializable transaction. [MySQL isolation levels](https://dev.mysql.com/doc/refman/8.0/en/innodb-transaction-isolation-levels.html) [MariaDB transaction isolation](https://mariadb.com/docs/server/reference/sql-statements/administrative-sql-statements/set-commands/set-transaction)

The [data feature stress test](DATA_FEATURES.md#stress-testing-data-features) checks for contention during history reads and verifies that an open writer cannot expose its uncommitted snapshot.

## Execution boundaries

This slice covers the public GraphQL path for updates by complete primary key. A protected table accepts a single update or undo per mutation. History-enabled updates may change fields in the history policy. The engine rejects assignments to key and revision columns, bulk updates, nested writes, and operations that mix sources. Removing a field from the history policy, adding another one, or changing its recorded type prevents restoration from the old shape. Clearing `HistoryColumns` enables revision checks alone. BigQuery JSON patches can assign arrays of non-null scalar elements. Wide-column update policies can compare scalar fields for equality with the required row key. Cassandra records assigned values using their CQL JSON input representation and reads the prior values from the database.

On PostgreSQL, MySQL, MariaDB, SQLite, SQL Server, and Oracle, an update can join a caller-owned transaction. Core rolls back to a savepoint if the operation fails. On SQLite, begin with `core.RunSQLiteTransaction` so Core can clean up a failed commit on the same connection. For the other five databases, use `core.RunCacheTransaction` for cache invalidation at the outer commit.

The remaining drivers need to own the guarded operation. BigQuery executes the update, snapshots and response read in one transaction script. Standalone MongoDB, Cassandra and ClickHouse read the response by key and new revision after the write. A later writer can cause that response to have no matching row.

Data caching remains optional. Guard checks and undo read the source directly. `core.WithoutDataCache(ctx)` bypasses cached query results. An application that issues dynamic queries can use it even when other reads on the same engine use the cache.

With Redis, a mutation during a cache fill can cause that fill to be discarded, even if it touched another table in the same installation. The caller still receives the query result. Existing entries validate only their own dependencies.

Core marks the start of each source read using `CacheFillStarter.BeginCacheFill`. Applications that populate the Redis provider directly can pass the returned context to `Set`. Without that marker, the provider can skip the first fill after it learns of a write from another replica.

## Reproducing the contract tests

Run `./scripts/test-data-stress.sh` for the [disposable driver and cross-source matrix](DATA_FEATURES.md#all-mutation-drivers-and-all-66-pairs) with memory and Redis. For individual contracts or other MongoDB topologies, use the settings below.

`go test -race ./tests/revision` runs the SQLite contract with the memory cache. Set `GJ_REVISION_DB` and `GJ_REVISION_DSN` for a disposable PostgreSQL, MySQL, MariaDB, SQL Server or Oracle schema. Set `GJ_REVISION_DB=snowflake` or `bigquery` for the strict DuckDB-backed simulators. The Snowflake simulator serializes writers and lets other sessions read committed data. The BigQuery simulator implements the transaction scripting statements used by this feature. The `redshift` test exercises the legacy simulator. The native Redshift connector and Databricks are read-only.

For the native driver tests, set `GJ_REVISION_MONGO_URI` to a disposable replica set, `GJ_REVISION_MONGO_STANDALONE_URI` to a standalone server, `GJ_REVISION_MONGO_SHARDED_URI` to a cluster with at least two shards, `GJ_REVISION_CASSANDRA_ADDR` to a test cluster address, or `GJ_REVISION_CLICKHOUSE_ADDR` to a test connection authority. The tests create and clean up their own database or keyspace. Set `GJ_REVISION_REDIS_URL` to a disposable Redis instance to repeat any of these tests with the Redis cache.
