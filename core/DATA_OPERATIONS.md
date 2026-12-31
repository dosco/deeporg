# Reusable data operations

GraphJin Core can run named mutations with the caller's role, execute several roots in one transaction, and resume a sequence of receipt-backed writes. These APIs reuse the schema, filters and permissions of ordinary operations. Register trusted definitions with the Go engine. GraphQL clients supply parameter values.

| Need | GraphQL | Go |
| --- | --- | --- |
| Commit a set of mutations together | @atomic | gql.ChangeSet(first, second) |
| Invoke an application-defined mutation | @action | gql.Action, core.OptionSetActions, gql.Call |
| Enforce conditions before or after writing | Invoke the registered action | core.Action.Checks, gql.ActionCheck |
| Enforce a state transition | Invoke the registered transition with @action | core.OptionSetStateMachines, gql.Call |
| Follow an authorized list | Use an ordinary GraphQL read document | engine.LiveQuery, query.Live |
| Select a reusable computation | Select the configured field | core.Table.Computed, .Select("total") |
| Get the current row's data contract | @contract | .Contract() |
| Inspect a plan or set a budget | @explain, @budget(max_roots: 2, timeout_ms: 500) | .Explain(...), .Budget(2, 500) |
| Read versions valid at a point | rates(as_of: $instant) | core.Table.Temporal, .AsOf(instant) |
| Resume a partially applied operation | @recover(key: $key, coordinator: "east") | gql.Roots(first, second).Recoverable("east", key) |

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

Register a table's state column, initial state and named transitions with core.OptionSetStateMachines. Each transition becomes an action taking an ID. It compares the prior state and changes exactly one authorized row. Ordinary updates cannot assign the state column. Both @permissions and @contract omit it from editable fields. Inserts must explicitly provide the initial state. Upsert and undo are rejected for a state-controlled table. The transition actions use guarded matches. Composition with a revision-protected state column or arbitrary side effects requires further support.

## Live lists, computed fields and temporal reads

query.Live takes a stable, selected unique key per ordered list root. Receive the initial snapshot, then apply row additions, edits, removal keys and current ordering. The Go host owns the stream, cancellation and caller-scoped checkpoint. Local writes wake affected views through cache dependencies even when no response cache is installed. Reconciliation refreshes views periodically to cover external writes and other engine instances. Views can coalesce intermediate updates. Use the existing durable event API when every commit matters.

Configure a numeric SQL projection in core.Table.Computed, for example use "{mul: [quantity, unit_price]}" for the total field. The compiler checks permissions on every referenced local column. Introspection hides computed fields and temporal arguments that would require unreadable columns. Select the field in GraphQL or through .Select. Filtering, grouping, relationships and write conditions over these fields require a database-defined column or view in this implementation.

Configure core.Table.Temporal with From and To columns. An as_of argument applies the half-open interval filter from <= instant and (to > instant or to is null). Keep interval values comparable and use separate keys for stored versions. Applications maintain the intervals. This feature does not reconstruct past tables, deleted rows or relationships from the revision journal. Add as_of to each applicable selection whose versions should use that point.

## Contracts, plans and budgets

Use @contract with a flat query by ID. Read extensions.contract for current permissions and configured revision, history, undo, soft delete, atomic change and event flags. The write still evaluates its own role, filters, policy and storage requirements.

Use @explain on an ordinary query or mutation. Read extensions.plan for authorized sources, root aliases, tables, cache eligibility and guards. The engine compiles the request without executing its roots. A database role lookup may run. The plan excludes SQL and bound values. @budget can reject an operation by root count and set a context deadline. Database calls, returned rows and bytes vary with the plan and data. The root limit also covers the mutation roots inside a registered action. A deadline cannot guarantee rollback of an already dispatched independent write.

## Recovery across sources

    mutation Close @recover(key: $key, coordinator: "east") {
      a: orders(id: $left, require_one: true, update: {status: "closed"})
        @database(name: "east") { id }
      b: orders(id: $right, require_one: true, update: {status: "closed"})
        @database(name: "west") { id }
    }

Provision mutation receipt storage on every write source and on the named coordinator. GraphJin records a manifest binding the key to the immutable request and resolved routes. Each root commits with a distinct durable receipt. Inspect extensions.changeSetWrites on success or error. A root marked applied with replay true was committed on an earlier attempt. A root marked not_run was undispatched or failed a precondition. An unknown root may have an ambiguous outcome. Submit the identical document, inputs, identity, scope, namespace, key and coordinator to resume. Receipt replays omit original row data. Preserve the manifest and receipts for the retry window and keep source mappings stable.

A failed precondition may require a change in the underlying data before the root can proceed. Different requests using the same key conflict. These writes commit independently. Compensation is an application-defined mutation with its own permissions and revision checks.

## Database guarantees

- SQLite, PostgreSQL, MySQL, MariaDB, SQL Server and Oracle support atomic batches and recovery with the required storage. MySQL and MariaDB require InnoDB. Action checks use serializable transactions on these drivers. Oracle locks base tables in the check.
- MongoDB batches and recovery require a replica set or sharded deployment. Use transactional receipt storage. BigQuery, Snowflake and legacy SQL Redshift support guarded and revision roots in batches. Ordinary warehouse plans can use scratch DDL that prevents transaction composition. Multi-row action checks use the six transactional SQL drivers above.
- Cassandra and ClickHouse reject atomic batches and durable recovery. Cassandra transitions require a complete key and supported scalar guards. ClickHouse lacks the general atomic match-count operation for transitions. Cassandra cannot express the general OR predicate for open-ended validity intervals.
- The reusable SQL projection compiler currently excludes Cassandra, ClickHouse and MongoDB. Native Redshift and Databricks are read-only. BigQuery, Snowflake and legacy SQL Redshift tests use strict simulators. Live warehouse concurrency and service limits need separate qualification.

Run the [driver matrix](../scripts/test-data-stress.sh) for twelve mutation drivers, all 66 pairs and memory and Redis. Set GJ_STRESS_QUICK=1 to shorten the workload. The matrix checks atomic rollback, recovery, contracts, plans, named actions and live reads, and retains the concurrent write and dynamic-worker cache-bypass checks.

See the [core data feature guide](DATA_FEATURES.md) for storage and permissions and the [Go embedding guide](../docs/GO.md) for document building and bound parameters.
