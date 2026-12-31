# Reusable data operations

GraphJin Core can run named mutations with the caller's role, execute several roots in one transaction, and resume a sequence of receipt-backed writes. These APIs reuse the schema, filters and permissions of ordinary operations. Register trusted definitions with the Go engine. GraphQL clients supply parameter values.

The Core catalog embeds this guide. Where the low-level tools are available, request `graphql_help(for: "data_operations")` or look up `help:data_operations` with `query_catalog`. Check the client’s tool list first. An agent-only endpoint handles a request through its agent.

| Need | GraphQL | Go |
| --- | --- | --- |
| Commit a set of mutations together | @atomic | gql.ChangeSet(first, second) |
| Invoke an application-defined mutation | @action | gql.Action, core.OptionSetActions, gql.Call |
| Enforce conditions before or after writing | Invoke the registered action | core.Action.Checks, gql.ActionCheck |
| Enforce a state transition | Invoke the registered transition with @action | core.OptionSetStateMachines, gql.Call |
| Follow an authorized list | Use an ordinary GraphQL read document | engine.LiveQuery, query.Live |
| Select or filter by a reusable computation | Select the configured field or use it in `where` | `core.Table.Computed`, `.Select("total")`, `.Where(gql.Gte("total", 100))` |
| Get the current row's data contract | @contract | .Contract() |
| Inspect a plan or set a budget | `@explain`, `@budget(max_roots: 2, timeout_ms: 500, max_db_calls: 8)` | `.Explain(...)`, `.BudgetWithDatabaseCalls(2, 500, 8)` |
| Read versions valid at a point | rates(as_of: $instant) | core.Table.Temporal, .AsOf(instant) |
| Reconstruct an audited row | `@history(as_of: $instant)` | `.HistoryAt(instant)`, `engine.ReadRowRevisionAt(...)` |
| Resume a partially applied operation | @recover(key: $key, coordinator: "east") | gql.Roots(first, second).Recoverable("east", key) |
| Reverse writes after a recorded rejection | Invoke a registered action with `@action` | `gql.CompensatingAction`, `core.Action.Compensations` |
| Find a sequence of actions that reaches a goal | Go only | `plan.Solve`, `plan.StateRoute` |

## Find an example by task

Use `graphql_help(search: "retry a lost write")` to find a technique even when you don't know its name. The tool returns up to four short matches. Open one with `graphql_help(id: "language:directive.receipt")`. A guide explains when to choose the technique, shows code and sample variables, describes the result, and links to related guides. In a single call use one of `search`, `id` or the existing `for` topic.

The same guides work in Go without a connection or model. A client can show just the titles and use cases until someone selects an entry.

```go
hits := core.SearchGuides("retry a lost write", 4)
if len(hits) > 0 {
    if guide, ok := core.LookupGuide(hits[0].ID); ok {
        fmt.Print(guide.Markdown())
        // A tool can read guide.Examples[0].Code and .Variables directly.
    }
}
```

`core.SearchGuides("", 0)` lists all guides by ID. Use `core.GuidePrompt` as a short routing hint for clients that expose `graphql_help`. IDs beginning with `language:` also identify catalog cards. IDs beginning with `go:` describe Go APIs. Names, keys and revision tokens in examples are illustrative. Discover real tables and permissions under the caller's identity before using any example.

## Plan a sequence of actions

Use `github.com/dosco/graphjin/core/v4/plan` when a caller knows the desired state and has a choice of actions. For example, a warehouse can reserve stock cheaply after arranging a slot, or pay more to use a different warehouse. A host can derive the available quantities from authorized Core reads and offer only eligible choices.

```go
result, err := plan.Solve(ctx, plan.Problem{
    Capacity: plan.Facts{"free": 50, "slot": 1, "reserved": 40},
    Initial:  plan.Facts{"free": 50},
    Preserve: plan.Facts{"free": 10},
    Goal:     plan.Facts{"reserved": 40},
    Actions: []plan.Action{
        {Name: "holdSlot", Produce: plan.Facts{"slot": 1}, Cost: 12},
        {Name: "reserveLocal", Require: plan.Facts{"slot": 1},
            Consume: plan.Facts{"free": 40}, Produce: plan.Facts{"reserved": 40}, Cost: 80},
        {Name: "reserveElsewhere", Produce: plan.Facts{"reserved": 40}, Cost: 120},
    },
})
```

Here the cheapest plan is `holdSlot` followed by `reserveLocal` at a total cost of 92. Increasing the slot fee to 41 selects `reserveElsewhere`. A fact is a bounded nonnegative integer. Missing counts start at zero. Each named action can repeat while its requirements, consumption, capacity and preserved minimum allow it. Model a one-time choice by consuming a fact initialized to one. Express all costs in the same integer unit. Ties favor fewer steps and then deterministic discovery order.

Check `err` first. For `plan.Found`, `result.Actions` lists the proposal in order. An empty list means the goal already holds. `plan.Impossible` means the supplied model has no solution. `plan.Limited` means the search hit `MaxStates` (default 10,000) and feasibility remains unknown. Use a context deadline for a time limit.

For a single row, reuse the trusted state machine passed to `core.OptionSetStateMachines` and the names and costs of transitions the application allows.

```go
route, err := plan.StateRoute(ctx, engine, machine, 481, "shipped",
    map[string]int{"acceptOrder": 1, "shipOrder": 1})
```

This reads the current state without the data cache and considers visible transitions taking only an ID. Keep the machine definition in sync with registration. The model cannot infer external effects or arbitrary business rules. Both APIs return proposals only. Before any change, recheck permission and the conditions on the actual write. Route reviewed operations through the application's approval path. A sequence of separate action calls has no shared transaction. Verify the goal with a fresh read.

## Atomic change sets

    mutation ResolveBoth @atomic {
      first: tickets(id: $first, require_one: true, update: {state: "closed"}) { id state }
      second: tickets(id: $second, require_one: true, update: {state: "closed"}) { id state }
    }

The roots run in document order. All roots must write to the same source. Use distinct response aliases. A later root observes earlier writes. A mutation error or failed match or revision rolls back the batch. Cache invalidation follows commit. Audits and durable events retain per-root entries in the same transaction.

Add @receipt(key: $key) or .Receipt(key) for one batch receipt. A replay acknowledges the commit and omits the original payload. The batch owns its transaction and uses bound variables. Database role queries require an already fixed role. Cross-source and remote selections cannot take part in the transaction. Allocate IDs in the application when multiple roots need to share one. Root arguments cannot reference previous response fields.

## Actions, invariants and state transitions

    ship := gql.From("orders").ByID(gql.Param("id")).
        Require(gql.Eq("status", "paid")).
        Update(gql.Values{"status": "shipped"}).
        Returning("id", "status")
    action, err := gql.Action("shipOrder", ship, "id")
    if err != nil {
        return err
    }
    engine, err := core.NewGraphJin(cfg, db, core.OptionSetActions(action))

Call gql.Call with the argument map or send the equivalent GraphQL operation.

    mutation Ship @action { shipOrder(id: $id) }

An action has a fixed return selection under its response name. Supply a non-null value for each declared argument. GraphQL variable defaults must be constants. Registered definitions can contain revision, receipt and atomic directives. Set separate role rules for ordinary writes when an action is meant to be the sole way to change data.

An atomic action can declare core.MutationCheck entries using ordinary GraphQL queries. Build them with gql.ActionCheck(query, rootAlias, after, empty). Select one list root. A limit of one suffices for an existence or absence check. For a postcondition that forbids a result, use After and Empty together and select violating rows. The check runs inside the mutation transaction under the current role. Use database constraints for rules that must include rows the caller cannot see or apply to writers outside GraphJin.

Register a table's state column, initial state and named transitions with core.OptionSetStateMachines. Each transition becomes an action taking an ID. List any additional required scalar columns in `StateTransition.Fields`. For example, a completion transition with `Fields: []string{"finished_at"}` takes `id` and `finished_at` and writes the time with the new state. The state column and primary key cannot be inputs to the patch. It compares the prior state and changes exactly one authorized row. Ordinary updates cannot assign the state column. Both @permissions and @contract omit it from editable fields. Inserts must explicitly provide the initial state. Upsert and undo are rejected for a state-controlled table. The transition actions use guarded matches. Composition with a revision-protected state column or arbitrary side effects requires further support.

Use `Action.ReservedRole` or `StateMachine.ReservedRole` for a private host operation. Core omits it from discovery and requires the named role verified by `OptionSetReservedRoleAuthorizer`. Keep the underlying tables private and authorize the caller in the service before running a private operation. DeepORG embeds public business actions with `serv.OptionSetActions` and state transitions with `serv.OptionSetStateMachines`.

## Live lists, computed fields and temporal reads

query.Live takes a stable, selected unique key per ordered list root. Receive the initial snapshot, then apply row additions, edits, removal keys and current ordering. The Go host owns the stream, cancellation and caller-scoped checkpoint. Local writes wake affected views through cache dependencies even when no response cache is installed. Reconciliation refreshes views periodically to cover external writes and other engine instances. Views can coalesce intermediate updates. Use the existing durable event API when every commit matters.

Configure a numeric SQL projection in `core.Table.Computed`, for example `"{mul: [quantity, unit_price]}"` for the `total` field. Use `where: {total: {gte: $minimum}}` to filter rows in the database. Numeric comparisons and null checks can be combined with the ordinary boolean filters. The compiler checks read access to every input column even when the computed field is absent from the selection. MariaDB and SQL Server support filters on the selected table, including a nested selection with its own `where`. Their related-table filter syntax requires a database-defined column for computations. Grouping, ordering and mutation conditions also require a database-defined column or view.

Use a computed filter when the same rule drives both a list and a displayed value. For example, a billing screen can show only line items worth at least `$minimum` and apply pagination to those matches in the database.

    query BillableLines($minimum: Float!) {
      order_items(where: {total: {gte: $minimum}}, limit: 50) { id total }
    }

Configure `core.Table.Temporal` with `From` and `To` columns. A selector's `as_of` argument applies the half-open interval filter `from <= instant AND (to > instant OR to IS NULL)`. Keep interval values comparable, give stored versions separate keys, and maintain the intervals in the application. Add `as_of` to each selection that needs the same point in time.

For a revision-protected table, run `query Past @history(as_of: $instant) { orders(id: $id) { status } }` to return the latest recorded snapshot at or before the RFC3339 instant. The result data contains the historical projection, and `extensions.history` identifies its revision and audit timestamp. The caller must be able to read the current row and every selected recorded column. The lookup checks the journal's account scope and policy shape. Equal timestamps are resolved by the recorded predecessor chain. An absent or ambiguous snapshot produces an error.

Use the audit timestamp when you know when an event happened and need to check the values GraphJin had recorded by then. For example, a reviewer can look up an order's recorded status at the time a customer inquiry arrived.

The revision journal captures guarded edits and undo. Its coverage starts with the first recorded after-image and follows the source's audit timestamp precision. Reconstruction covers recorded columns on a currently visible row. Reconstructing deleted rows, full historical tables, relationships, or out-of-band writes requires a log that records those changes and the authorization needed to read them.

## Contracts, plans and budgets

Use @contract with a flat query by ID. Read extensions.contract for current permissions and configured revision, history, undo, soft delete, atomic change and event flags. The write still evaluates its own role, filters, policy and storage requirements.

Use `@explain` on an ordinary query or mutation. Read `extensions.plan` for authorized sources, root aliases, tables, cache eligibility and guards. The engine compiles the request without executing its roots. A database role lookup may run. The plan excludes SQL and bound values.

Use `@budget(max_db_calls: 8)` to refuse the ninth database dispatch. The counter is shared by parallel sources and nested operations. It includes role lookups, session statements, generated statements, retries, native driver operations, and transaction begins and commits. Cached reads spend zero calls and suppress background refresh for the budgeted operation. GraphJin can still issue transaction cleanup after reaching the limit. Connections, driver-internal network traffic, and external service calls fall outside the counter. Budgeted multi-statement mutations require a transaction, and a source that already committed keeps its outcome. Managed queries and mutations require their own budget enforcement.

Set an application-side limit with `core.WithDatabaseCallBudget(ctx, maxCalls)`. A GraphQL directive can tighten that limit. `max_roots` still covers registered action roots, and `timeout_ms` sets a deadline. An exhausted call budget returns `DATABASE_CALL_BUDGET_EXCEEDED`.

Use a host-side budget for workloads such as agent tools and public endpoints. A query can have one root and still make many database calls when it joins distinct keys across sources. The call limit bounds that work alongside the deadline.

## Recovery across sources

    mutation Close @recover(key: $key, coordinator: "east") {
      a: orders(id: $left, require_one: true, update: {status: "closed"})
        @database(name: "east") { id }
      b: orders(id: $right, require_one: true, update: {status: "closed"})
        @database(name: "west") { id }
    }

Provision mutation receipt storage on every write source and on the named coordinator. GraphJin records a manifest binding the key to the immutable request and resolved routes. Each root commits with a distinct durable receipt. Inspect extensions.changeSetWrites on success or error. A root marked applied with replay true was committed on an earlier attempt. A root marked not_run was undispatched or failed a precondition. An unknown root may have an ambiguous outcome. Submit the identical document, inputs, identity, scope, namespace, key and coordinator to resume. Receipt replays omit original row data. Preserve the manifest and receipts for the retry window and keep source mappings stable.

A failed precondition on an ordinary recoverable change set may require a change in the underlying data before the root can proceed. Different requests using the same key conflict, and sources commit independently.

To compensate automatically, register a `gql.CompensatingAction` with a recoverable forward document and one compensating mutation per forward root alias. Each inverse uses the action's inputs and runs on the source of the corresponding forward write. Protect it with a revision check or a `require` predicate and an exactly-one match. For example, release a reservation only if the order is still in the reserved state.

```go
stock := gql.From("orders").Database("east").ByID(gql.Param("orderID"))
billing := gql.From("orders").Database("west").ByID(gql.Param("orderID"))
forward := gql.Roots(
    stock.As("reserve").Require(gql.Eq("status", "open")).
        Update(gql.Values{"status": "reserved"}).Returning("id"),
    billing.As("confirm").Require(gql.Eq("status", "approved")).
        Update(gql.Values{"status": "confirmed"}).Returning("id"),
).Recoverable("east", gql.Param("key"))

action, err := gql.CompensatingAction("confirmOrder", forward, map[string]gql.Query{
    "reserve": stock.Require(gql.Eq("status", "reserved")).
        Update(gql.Values{"status": "open"}).Returning("id"),
    "confirm": billing.Require(gql.Eq("status", "confirmed")).
        Update(gql.Values{"status": "approved"}).Returning("id"),
}, "orderID", "key")
```

Register `action` with `core.OptionSetActions` and invoke `mutation @action { confirmOrder(orderID: $orderID, key: $key) }`. Reuse the key and inputs when retrying.

After a match or revision precondition rejects a forward step, GraphJin rolls back that step to a savepoint and records the rejection with its receipt. It then runs compensation for the earlier committed steps in reverse order. Every compensation commits with a separate receipt. Resend the same action and key after interruption to resume from the recorded decision. The action continues to report the original precondition error, and `extensions.changeSetWrites` reports the compensation outcome for each earlier step. Ambiguous commits and driver failures remain eligible for ordinary recovery. Compensation waits for a durable rejection and stops if an inverse's own authorization or guard fails.

## Database guarantees

- SQLite, PostgreSQL, MySQL, MariaDB, SQL Server and Oracle support atomic batches and recovery with the required storage. MySQL and MariaDB require InnoDB. Action checks use serializable transactions on these drivers. Oracle locks base tables in the check.
- Automatic compensation uses savepoints on SQLite, PostgreSQL, MySQL, MariaDB, SQL Server and Oracle. It uses the same receipt tables as cross-source recovery.
- MongoDB batches and recovery require a replica set or sharded deployment. Use transactional receipt storage. BigQuery, Snowflake and legacy SQL Redshift support guarded and revision roots in batches. Ordinary warehouse plans can use scratch DDL that prevents transaction composition. Multi-row action checks use the six transactional SQL drivers above.
- Cassandra and ClickHouse reject atomic batches and durable recovery. Cassandra transitions require a complete key and supported scalar guards. ClickHouse lacks the general atomic match-count operation for transitions. Cassandra cannot express the general OR predicate for open-ended validity intervals.
- Audit-time reconstruction on MongoDB, Cassandra and ClickHouse projects the configured history columns. Supply the primary key as a lookup argument. SQL history also stores the key columns and can return them in the projection.
- The reusable SQL projection compiler currently excludes Cassandra, ClickHouse and MongoDB. Native Redshift and Databricks are read-only. BigQuery, Snowflake and legacy SQL Redshift tests use strict simulators. Live warehouse concurrency and service limits need separate qualification.

Run the [driver matrix](../scripts/test-data-stress.sh) for twelve mutation drivers, all 66 pairs and memory and Redis. Set `GJ_STRESS_QUICK=1` to shorten the workload. The full run verifies audit reconstruction in the driver contracts, computed filters on supported sources, database budgets for every pair, and compensation and receipt replay for pairs of savepoint-capable sources. It also checks atomic rollback, recovery, contracts, plans, named actions, live reads, concurrent writes, and dynamic-worker cache bypass.

See the [core data feature guide](DATA_FEATURES.md) for storage and permissions and the [Go embedding guide](../docs/GO.md) for document building and bound parameters.
