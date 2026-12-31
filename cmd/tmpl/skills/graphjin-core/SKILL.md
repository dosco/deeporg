---
name: graphjin-core
description: Use when developing with GraphJin v4 or DeepORG GraphQL, embedding the Go compiler, or choosing fluent Go queries, cache behavior, cross-source operations, guarded mutations, audit and undo, retry receipts, previews, synchronization or change events. Check the installed version, caller permissions and source guarantees before choosing an API.
---

# Build with GraphJin

## Establish the available surface

1. Identify the entry point. A remote GraphQL client can send documents and variables. An embedding with a Go engine also controls transactions, policy, caches and trusted consumers. Retain the caller's verified identity, account and source scope. Never accept those values from GraphQL variables as authorization.
2. Check the project's installed version. In Go, locate the module with `go list -m -f '{{.Dir}}' github.com/dosco/graphjin/core/v4`. Read its `DATA_FEATURES.md` for the support matrix, `REVISIONS.md` for history storage and `REQUIRE_ONE.md` for match checks. Use `go doc github.com/dosco/graphjin/core/v4/gql.Query` to verify builders. In a source checkout use `core/`.
3. Look up the actual table, keys, relationships, writable columns and source. With MCP use `graphql_help(for: "mutations")` and `query_catalog(id: "language:mutation.revision")` or `query_catalog(id: "language:directive.merge")`. Check introspection and the deployment's table policies and migrations. Syntax help alone cannot confirm permission, transaction support or installed storage. If an older version lacks a guard, report the gap. Never drop a guard to get a write through.
4. Use variables for request values. In Go import `github.com/dosco/graphjin/core/v4/gql`, use `gql.Param("id")` for a variable, and call `.Run(ctx, engine, gql.Vars{"id": id})`. Use `.Build()` to inspect the generated document and variables separately. Do not log sensitive values.

## Choose the smallest operation that preserves the guarantee

| Goal | GraphQL | Fluent Go or embedding |
| --- | --- | --- |
| Cache repeated reads | Give a stable query a name. Use `query Latest @fresh` for a fresh read. | `.Named("Orders")`, `.Fresh()`. Configure the engine with `CacheTrackingEnabled` and `OptionSetResponseCache`. |
| Route a root | `west: orders @database(name: "west")` | `gql.From("orders").As("west").Database("west")`. Combine with `gql.Roots`. |
| Change exactly one eligible row | Add `require_one: true` to an update or delete. | `.RequireOne()` |
| Test stored values in that write | Add `require: {status: {eq: $expected}}` alongside `id` or `where`. | `.Require(gql.Eq("status", gql.Param("expected")))`. For mandatory rules configure `Table.WritePreconditions`. |
| Detect another editor | Read the revision, then send `if_revision: $seen, update: $patch` by ID. | `.ByID(id).IfRevision(seen).Update(patch).Returning("revision")` |
| Inspect or undo a recorded edit | `query View @history(revision: $seen)` returns `extensions.history`. Use `undo: $seen` on the current edit. | `.History(seen)`, `.Undo(seen)`. Preserve the new token. |
| Merge independent edits | `mutation Edit @merge(base: $seen)` with `id` and `update`. | `.MergeFrom(seen, []string{"price","currency"})`. Select revision, patched fields and dependencies without aliases. Resolve overlaps explicitly. |
| Retry after a lost response | `mutation Save @receipt(key: $key)` | `.Receipt(key)`, `.RunWithReceipt(...)` or `GraphQLWithReceipt`. Use one method per request. Reuse the original identity, key, document and variables. Read the row again on replay. |
| Show available edits | `query Actions @permissions` on one row by ID returns `extensions.permissions`. | `.Permissions()`. Check the write result even when the UI allowed the action. |
| Archive or restore | On a soft-delete table use `delete: true` or `restore: true` by ID. | `.Delete()`, `.Restore()`. Verify the policy first. An ordinary delete can permanently remove data. |

For example, this write rejects both an already-shipped order and a missing order.

```graphql
mutation Ship {
  orders(id: $id, require: {status: {eq: $expected}}, update: {status: "shipped"}) { id status }
}
```

```go
ship := gql.From("orders").ByID(gql.Param("id")).
    Require(gql.Eq("status", gql.Param("expected"))).
    Update(gql.Values{"status": "shipped"}).Returning("id", "status")
result, err := ship.Run(ctx, engine, gql.Vars{"id": id, "expected": "paid"})
```

## Keep trusted state in the host

- Use `core.WithoutDataCache(ctx)` for every dynamic worker query. It also covers joined reads. Use `core.RunCacheTransaction` for caller-owned transactions. External writers need explicit invalidation. An HTTP cache header does not enable engine caching.
- Preview only when all effects are transactional. Call `write.PreviewMutation(ctx, engine, review, vars, rc)`, show the changes and retain the original proof server-side. After approval pass it to `engine.ApplyReviewedMutation`. Reread and review again if stale. Include every dependency in the ordered review selection.
- For list deltas use `.SyncQuery` or `.WatchQueryChanges` with one selected unique key per root alias. Keep checkpoints per caller, clear the view on reset and apply the full order. Use a single-source subscription for a full live result.
- For durable events provision `MutationEventDDL`, enable `OptionSetMutationEvents` and consume `ReadMutationEvents` in trusted Go. Save the position after processing. Keep private history, receipt and event tables out of client queries.

## Discover reusable operations

Read core/DATA_OPERATIONS.md for the versioned guarantees. Use @atomic for all-or-nothing writes on one source. Use @action for a mutation the application registered with known arguments. Preserve the original @recover document, identity, coordinator, key and variables. Inspect extensions.changeSetWrites even on errors. Use @contract and @explain to inspect permissions and the plan. The as_of argument requires a configured validity-range table.

## Verify before shipping

In a GraphJin source checkout, use `./scripts/test-data-stress.sh` to check all 12 mutation drivers and 66 pairs with memory and Redis. Use `GJ_STRESS_QUICK=1` for a smaller workload or `GJ_STRESS_DBS=postgres,mongodb` to isolate a pair. The runner uses Docker and strict simulators for BigQuery, Snowflake and legacy SQL Redshift. Check live warehouse behavior separately.

For the installation store, run `go test -count=1 -v ./serv -run '^TestDataFeaturesLoad$'`. Set `GJ_DATA_STRESS=1` for the full local workload, and also set `GJ_TEST_MIXED_SOURCES=1` to test all four installation databases and six source pairs. The larger run requires Redis or Valkey. The database matrix requires Docker. See the stress testing section of `core/DATA_FEATURES.md` for the expected results and limits.

Use disposable data with real role restrictions. Check zero, one and many matches, two concurrent writes with the same revision, stale undo, receipt replay and a failed audit. Test a cold read, warm read, mutation, fresh read, rollback and another caller. Test the actual driver and cache backend. ClickHouse lacks atomic general match counts. Cassandra needs a complete key. MongoDB transaction support depends on deployment. Check warehouse limits in the versioned matrix.

Across sources, give repeated table names distinct aliases. Each source commits independently. Even on errors inspect `extensions.sourceWrites` or `result.Extensions.SourceWrites` when available. Acknowledge `applied` even with `responseFailed`, reconcile `unknown` before retrying and distinguish `not_run`. Keep receipts, revision writes, reviews and durable event writes on one source. Never retry a partial multi-source write wholesale.
