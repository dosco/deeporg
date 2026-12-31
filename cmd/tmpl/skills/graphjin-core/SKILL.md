---
name: graphjin-core
description: Use for database operations with GraphJin v4 or DeepORG, including fluent Go queries, guarded writes, atomic changes, actions, history, recovery, cross-source reports, budgets, live lists and events. Check the installed version, caller permissions and source guarantees before choosing an API.
---

# Build with GraphJin

Prefer Core's data operations before implementing a guard, retry, history table, polling loop or transaction in application code. Build application-owned queries and mutations with the fluent Go API. Run user and saved GraphQL through the authorized engine with the current caller and namespace.

## Establish the available surface

1. Identify the entry point. A remote GraphQL client can send documents and variables. An embedding with a Go engine also controls transactions, policy, caches and trusted consumers. Retain the caller's verified identity, account and source scope. Never accept those values from GraphQL variables as authorization.
2. Check the project's installed version. In Go, locate the module with `go list -m -f '{{.Dir}}' github.com/dosco/graphjin/core/v4`. Read its `DATA_OPERATIONS.md` for actions and recovery, `DATA_FEATURES.md` for the support matrix, `REVISIONS.md` for history storage and `REQUIRE_ONE.md` for match checks. Use `go doc github.com/dosco/graphjin/core/v4/gql.Query` to verify builders. In a source checkout use `core/`.
3. DeepORG MCP offers only `ask_graphjin_agent`. Send a plain-language goal in `instruction`. The lead delegates data work internally. Use the authenticated account API or CLI for direct data commands. When working directly with Core, check the actual table, keys, relationships, writable columns, source policies and migrations. Syntax help alone cannot confirm permission, transaction support or installed storage. If an older version lacks a guard, report the gap. Never drop a guard to get a write through.
4. Use variables for request values. In Go import `github.com/dosco/graphjin/core/v4/gql`, use `gql.Param("id")` for a variable, and call `.Run(ctx, engine, gql.Vars{"id": id})`. Use `.RunWith` for request settings and `.Build()` to inspect the document and variables separately. Do not log sensitive values.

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
| Show available edits and policies | `@permissions` or `@contract` on one row by ID | `.Permissions()` or `.Contract()`. Check the write result even when the UI allowed the action. |
| Inspect an ordinary operation and bound work | `@explain` returns `extensions.plan`. Use `@budget(max_roots: 2, timeout_ms: 500, max_db_calls: 8)` when executing. | `.Explain()` or `engine.ExplainDocument` with request settings. Use `.BudgetWithDatabaseCalls(2, 500, 8)` or set a host limit with `core.WithDatabaseCallBudget`. |
| Commit writes together on one source | `mutation Save @atomic` with distinct root aliases | `gql.ChangeSet(first, second)` owns its transaction. Bind inputs up front. |
| Invoke a named operation or transition | `mutation Ship @action { shipOrder(id: $id) }` | Register `gql.Action` through `core.OptionSetActions`. Use `gql.ActionCheck` for preconditions and postconditions or `core.OptionSetStateMachines` for transitions. Invoke with `gql.Call`. |
| Share a numeric calculation | Select a configured field or filter it in `where` | Configure `core.Table.Computed`. Use `.Select("total")` or `.Where(gql.Gte("total", 100))`. |
| Read a past value | `as_of: $instant` selects valid intervals. `@history(as_of: $instant)` reads an audit snapshot. | Use `.AsOf(instant)` with `core.Table.Temporal` or `.HistoryAt(instant)` for recorded columns of a currently visible row. |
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
- For stored approvals across replicas derive count and row selections with `gql.MutationTargets`. Use `core.RowReview`, `PreviewRowsTx` and `ApplyReviewedRowsTx` with serializable transactions. Keep the write, caller and scope bound to the stored approval. Recheck current access and run the mutation on the callback's transaction.
- Register private actions and transitions with a verified `ReservedRole`. Declare required accompanying values in `StateTransition.Fields`. Keep service authorization checks before invocation.
- For list deltas use `.Live`, `.SyncQuery` or `.WatchQueryChanges` with one selected unique key per ordered root. Keep checkpoints per caller, clear the view on reset and apply the full order. For authorized report pages use `engine.ExecuteReportPage` with the reader's context and approved source.
- For durable events provision `MutationEventDDL`, enable `OptionSetMutationEvents` and consume `ReadMutationEvents` in trusted Go. Save the position after processing. DeepORG can replay cache invalidations from provisioned business sources listed in `caching.mutation_event_sources`. Keep private history, receipt and event tables out of client queries.
- Reserve `gql.Rows` and `StoreCompiler.PrepareDocument` for trusted store operations. The store compiler has no caller authorization. For a keyed update that checks and advances the revision in one statement, use `ExecRevision` and handle `core.ErrRevisionConflict`. In the DeepORG checkout follow `AGENTS.md` and `docs/STORE.md`.

## Recover across sources

Check deployment requirements in `core/DATA_OPERATIONS.md` or the `help:data_operations` catalog card where available. Preserve Core's result extensions in tool responses, including failures.

- Each source commits independently. For ordinary cross-source writes inspect `extensions.sourceWrites`. Acknowledge `applied` even with `responseFailed`, reconcile `unknown` before retrying and distinguish `not_run`. Never retry an ordinary partial write wholesale.
- With receipt storage on each writer and the coordinator, use `gql.Roots(first, second).Recoverable(coordinator, key)` or `@recover`. Inspect `extensions.changeSetWrites` even on errors. Resume with the same document, variables, identity, namespace, coordinator and key. Replays acknowledge commits and omit the original payload.
- For automatic reversal after a recorded precondition rejection, register `gql.CompensatingAction` with a guarded inverse per root alias. Check each compensation outcome. Keep external effects and durable response replay in the host.

## Verify before shipping

In a GraphJin source checkout, use `./scripts/test-data-stress.sh` to check all 12 mutation drivers and 66 pairs with memory and Redis. Use `GJ_STRESS_QUICK=1` for a smaller workload or `GJ_STRESS_DBS=postgres,mongodb` to isolate a pair. The runner uses Docker and strict simulators for BigQuery, Snowflake and legacy SQL Redshift. Check live warehouse behavior separately.

For the installation store, run `go test -count=1 -v ./serv -run '^TestDataFeaturesLoad$'`. Set `GJ_DATA_STRESS=1` for the full local workload, and also set `GJ_TEST_MIXED_SOURCES=1` to test all four installation databases and six source pairs. The larger run requires Redis or Valkey. The database matrix requires Docker. See the stress testing section of `core/DATA_FEATURES.md` for the expected results and limits.

Use disposable data with real role restrictions. Check zero, one and many matches, two concurrent writes with the same revision, stale undo, receipt replay and a failed audit. Test a cold read, warm read, mutation, fresh read, rollback and another caller. Test the actual driver and cache backend. ClickHouse lacks atomic general match counts. Cassandra needs a complete key. MongoDB transaction support depends on deployment. Check warehouse limits in the versioned matrix.
