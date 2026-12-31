# Mutations that require exactly one matching row

Add `require_one: true` to an update or delete by `id` or `where`. GraphJin checks the mutation's filter together with its write permissions. A filter that matches zero rows or more than one row in that scope fails with `core.ErrMatchCount` and the GraphQL error code `PRECONDITION_FAILED`. A failed match check changes no rows. A same-value update succeeds when it matches one row.

```graphql
mutation ApproveInvoice($number: String!) {
  invoices(
    where: { number: { eq: $number }, state: { eq: "pending" } }
    require_one: true
    update: { state: "approved" }
  ) {
    id
    number
    state
  }
}
```

The check uses the source directly. It counts before pagination or projection and uses the write role. The requested fields are returned under the read role. Successful cache invalidation follows commit.

Use `require: {state: {eq: $expected}}` to supply a condition for this request. It uses the same inline filter syntax as `where` and implies `require_one`. The caller supplies an `id` or `where` selector, and the compiler also applies any table preconditions. Use `Require(...)` or `RequireOne()` in the Go fluent builder. [Core data features](DATA_FEATURES.md)

| Source | Supported shape |
| --- | --- |
| SQLite, PostgreSQL, SQL Server, Oracle, Snowflake, legacy SQL Redshift | Update or delete using the database's transaction and statement visibility rules. |
| MySQL and MariaDB | Update or delete on InnoDB, with a serializable transaction that locks the matching range. |
| BigQuery | Update or delete in one transaction script. |
| MongoDB replica set or sharded cluster | Update or delete in a transaction using a numeric, string or ObjectId key. The key must identify a single document across all shards. |
| Standalone MongoDB | Update or delete by exact numeric, string or ObjectId equality on MongoDB 6.0+. Older servers support numeric IDs. |
| Cassandra | Update or delete by complete primary key. A key-only write uses `IF EXISTS`. If the write compares field values, at least one non-NULL comparison must use a regular column. Static partition values and NULL checks alone can match without a target row. |
| ClickHouse | Rejected before any write. Its mutation path has no atomic match-count check. |

Use a single root and a single flat patch. GraphJin owns the transaction. Revision-protected tables continue to use `if_revision` and `undo`. On standalone MongoDB 6.0+, the driver captures the returned document image in the atomic write. Cassandra guards the captured delete image with equality checks. Its update response is read after the conditional write.
