# Embedding the Go compiler in version 4

Import `github.com/dosco/graphjin/core/v4`. DeepORG manages sign-in, membership, stored settings and saved artifacts when you use the server. When you embed the compiler in a Go application, your application owns those responsibilities.

The server resolves `gjsecret://` references in a private connector configuration. The Go compiler accepts an in-memory configuration and open connections. Embedded applications must supply their own credentials. The compiler never looks up a reference in an installation database or expands environment variables inside OpenAPI settings.

## Choosing a data feature

Find examples by task with `core.SearchGuides("rolling average", 4)` and open a returned ID with `core.LookupGuide`. The [guide API](../core/DATA_OPERATIONS.md#find-an-example-by-task) supplies structured examples, sample variables and Markdown without a running engine. For keyed rows, [plan from registered actions](../core/DATA_OPERATIONS.md#plan-from-registered-actions) using `gql.Goal` or `query @goal`. See [review and replanning](../core/DATA_OPERATIONS.md#review-apply-and-replan) for the trusted execution path, [goal recovery](../core/DATA_OPERATIONS.md#recover-an-interrupted-goal) for interrupted approvals, and [resource planning](../core/DATA_OPERATIONS.md#plan-a-sequence-of-actions) for custom integer costs and stock limits.

Configure business actions and their approved use in the service with [DeepORG goal planning](GOAL-PLANNING.md).

Use the [GraphQL and fluent API guide](../core/DATA_FEATURES.md) to pick a write guard, review an edit, recover a retry, serve cached reads or synchronize a list. It includes [database limits](../core/DATA_FEATURES.md#database-guarantees) and a [runnable SQLite example](../tests/revision/example_data_features_test.go).

See [reusable data operations](../core/DATA_OPERATIONS.md) for atomic batches, actions, transitions, budgets, computed fields and recovery across sources. The [DeepORG examples](STORE.md#where-deeporg-uses-core-data-operations) show how the service uses these APIs and where it retains domain-specific behavior.

For a coding agent, `deeporg mcp add codex` or `deeporg mcp add claude` configures the MCP connection and installs the bundled skills in the project. Use `all` for both clients or `--global` for the home directory. To install only the core guidance, copy [graphjin-core/SKILL.md](../cmd/tmpl/skills/graphjin-core/SKILL.md) to `.codex/skills/graphjin-core/SKILL.md` or `.claude/skills/graphjin-core/SKILL.md` in the project.

Run the [data feature stress test](../core/DATA_FEATURES.md#stress-testing-data-features) when changing caching, transaction handling or cross-source execution. The guide covers all 12 mutation drivers, 66 cross-source pairs, both caches and a separate workload for the four installation databases.

## Verifying HTTP requests

If you embed the HTTP middleware, use a verified request context or configure `jwt` authentication. The JWT provider can be `generic` (the default), `auth0`, `firebase` or `jwks`. Unknown provider names fail at initialization. Each verified JWT needs a nonblank string subject. An empty auth type relies on the embedding application to authenticate the request. Never copy identity from client-supplied headers into the context.

For subscriptions, request `text/event-stream` over authenticated HTTP. The server rejects WebSocket upgrades.

## Connecting a source

Create an engine once for a set of sources and access rules. The example assumes a connected PostgreSQL pool and an `orders` table with `id`, `account_id` and `total` columns.

```go
package orders

import (
    "context"
    "database/sql"

    "github.com/dosco/graphjin/core/v4"
)

func NewEngine(db *sql.DB) (*core.GraphJin, error) {
    return core.NewGraphJin(&core.Config{
        Sources: []core.SourceConfig{{
            Name: "shop", Kind: "database", Type: "postgres",
            Access: core.SourceAccessConfig{
                Read: core.AccessModeAccount,
                Write: core.AccessModeBlocked,
                Delete: core.AccessModeBlocked,
            },
        }},
    }, db)
}

// The caller authenticates userID and checks current membership in accountID.
func List(ctx context.Context, engine *core.GraphJin, userID, accountID int64) (*core.Result, error) {
    ctx = context.WithValue(ctx, core.UserIDKey, userID)
    ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{
        "account_id": accountID,
    })
    return engine.GraphQL(ctx, `query Orders {
        orders(order_by: { id: asc }, limit: 20) { id total }
    }`, nil, nil)
}
```

Close the engine with `engine.Close()` before closing the database pool. For multiple databases, declare every source, mark one as `Default: true`, and pass the additional pools to `core.OptionSetDatabases` keyed by source name. The `Source` on a configured table names its provider. API sources supply their specifications inline through `Specs` and `SpecConfig.Document`.

## Building queries in Go

Import `github.com/dosco/graphjin/core/v4/gql`. The Go builder constructs the operation tree directly. Both Go and GraphQL use the same schema, permissions, compiler and execution path. Each method returns a new query, so you can keep a base query and add filters for one request.

```go
orders := gql.From("orders").Select("id", "total").
    Where(gql.Gte("total", 100)).
    OrderBy(gql.Desc("id")).Limit(20)
result, err := orders.Run(ctx, engine)
```

Add related fields with `Include(gql.From("customers").Select("name"))`. Repeated `Where` calls combine their conditions with AND. Use `gql.Or` for alternatives. Ordinary filter values and mutation objects are snapshotted and bound separately. Identifiers, sort direction and numeric page sizes are structural. Call `doc, vars, err := orders.Build()` to inspect `doc.String()` or pass the document and variables to `engine.Execute(ctx, doc, vars, rc)`. Treat the variables as sensitive.

```go
change := gql.From("orders").
    Where(gql.Eq("id", orderID)).
    Update(gql.Values{"total": total}).
    Returning("id", "total")
result, err := change.RunWith(ctx, engine, nil, &core.RequestConfig{Tx: tx})
```

Use `Insert`, `Update`, `Upsert` or `Delete` for writes. The builder requires a filter on updates, upserts and deletes. SQLite upserts match the declared primary key and apply the filter on conflict. Dialects without an upsert implementation return an error. For an input with individual named parameters use `gql.Bindings{"total": "amount"}` and supply `gql.Vars{"amount": total}` at execution.

For SQLite, start shared transactions with [`core.RunSQLiteTransaction`](../core/DATA_FEATURES.md#cache-reads-and-invalidate-on-writes). It keeps the connection available for cleanup if a commit fails. For an existing transaction on other databases, call `core.RunCacheTransaction`. Both helpers commit after the callback succeeds, roll back on error and invalidate affected tables after a commit attempt. For a preview, `core.RollbackCacheTransaction` always rolls back. A raw `*sql.Tx` supplies no commit notification, so GraphJin conservatively suspends cache entries for the tables it writes. This suspension lasts for the in-memory cache's lifetime or until the Redis cache namespace is cleared.

Pass `core.WithoutDataCache(ctx)` for reads that must run at the source. Mutations on that context still invalidate cache entries.

### Preparing repeated reads

Build the query with named parameters for values that change. Any ordinary value supplied to the builder stays fixed for the lifetime of this prepared query. Use a fresh verified context on every call.

```go
byID, err := gql.From("orders").Select("id", "total").
    Where(gql.Eq("id", gql.Param("id"))).Prepare(ctx, engine)
if err != nil {
    return nil, err
}
return byID.Run(ctx, gql.Vars{"id": orderID})
```

For handwritten queries use `gql.Prepare(ctx, engine, queryText)`. You can also call `core.ParseDocument(queryText)` and `engine.Prepare(ctx, doc)` to use raw JSON variables. A prepared read can run concurrently. It keeps the latest compiled statement for each database and recompiles when the engine, compiler, namespace or effective role changes. Each call checks current source access and binds its own arguments and transaction. Mutations and subscriptions cannot be prepared.

### Reusing selections and combining roots

Use `gql.Fragment` to name a selection and `Spread` to reuse it. A fragment can include relationships and spread other fragments. Reuse the same definition wherever you need it. Put filters and table directives on each selection that uses the fragment.

```go
details := gql.Fragment("OrderDetails", gql.From("orders").Select(
    "id", "total",
    gql.Field("status").As("state").Directive("include",
        gql.Arg("ifVar", gql.Param("showStatus"))),
))
orders := gql.From("orders").Spread(details)
q := gql.Roots(
    orders.As("openOrders").Where(gql.Eq("status", "open")),
    orders.As("paidOrders").Where(gql.Eq("status", "paid")),
).Named("OrderSummary").Default("showStatus", false)
return q.Run(ctx, engine, gql.Vars{"showStatus": true})
```

`gql.Roots` sends the selections in one operation. Give two selections of the same table distinct aliases. All roots must be reads or all must use the same mutation action. Explicit variables override defaults, including when the caller passes JSON null.

For a polymorphic relationship, `On` creates inline fragments. Each member inherits the relationship's arguments.

```go
subject := gql.From("subject").On(
    gql.From("users").Select("email"),
    gql.From("products").Select("name"),
)
return gql.From("notifications").Select("id").Include(subject).Run(ctx, engine)
```

### Directives and arguments

Use `OperationDirective` on the outer query, `Directive` on a table or relationship, and `gql.Field(...).Directive` on a column. For example, `.Database("sales")` and `.Schema("public")` set `@database` and `@schema`. Use `.Directive("through", gql.Arg("column", "customer_id"))` to choose a relationship. `.Include()` selects related data. Conditional `@include` and `@skip` take `ifVar` or `ifRole`, and a skipped column returns `null`.

```go
rank := gql.Field("total").As("position").Directive("rank",
    gql.Arg("orderBy", gql.Object(gql.Arg("total", gql.Enum("desc")))),
)
q := gql.From("orders").Select("id", "total", rank).
    OperationDirective("cacheControl", gql.Arg("maxAge", 30))
return q.Run(ctx, engine)
```

`Arg` accepts scalar literals, unquoted labels with `gql.Enum`, ordered `gql.Object` values and `gql.List` values. These literals and variable defaults appear in the document. Pass request data with `gql.Param` or `gql.Bind`, which snapshots the value into a separate variable. For example, `.Arg("id", gql.Bind(orderID))` selects a row by primary key. The compiler checks each argument and directive at its use site. Use `gql.Compare` for other GraphJin filter operators, `gql.Related` for related-table predicates and `gql.Not` for negation.

Expressions can use generated columns directly. For example, this aggregate multiplies each purchase's quantity by the related product's price and sums the results.

```go
revenue := gql.Field("sum").As("revenue").Arg("expr", gql.Object(
    gql.Arg("mul", gql.List(tables.Purchases.Quantity, gql.Enum("products.price"))),
))
return gql.From(tables.Purchases).Select(revenue).Run(ctx, engine)
```

### Subscribing to changes

`Subscribe` builds a subscription directly and returns a member of the engine's live query. Read its `Result` channel until cancellation or `Done()`, then unsubscribe. Subscription requests use the caller's identity and source access. They cannot run inside a transaction.

```go
q := gql.From("orders").Select("id", "status").OrderBy(gql.Asc("id")).
    First(10).After("cursor").Cursor().Named("LiveOrders")
member, err := q.Subscribe(ctx, engine, gql.Vars{"cursor": nil})
if err != nil {
    return err
}
defer member.Unsubscribe()
for {
    select {
    case result := <-member.Result:
        if !member.SourceAccessCurrent(ctx) {
            return errors.New("source access changed")
        }
        fmt.Println(string(result.Data))
    case <-member.Done():
        return nil
    case <-ctx.Done():
        return ctx.Err()
    }
}
```

Use `Last` and `Before` to page backwards. `Cursor` requests the sibling cursor field. To build once and subscribe later, call `q.Subscription().Build()` and pass the document and variables to `engine.SubscribeDocument`. Existing text queries continue to work with `engine.GraphQL`, `gql.Prepare` for reads and `engine.Subscribe` for subscriptions.

### Trusted store operations

Use `gql.Rows` only with a trusted `core.StoreCompiler` and a known store schema. It builds a single flat row operation for a typed scan or a database command. `Build()` returns a document and an error. Pass the document to `compiler.PrepareDocument` and supply positional values to `Row`, `Query` or `Exec` on the caller’s connection or transaction.

```go
doc, err := gql.Rows("jobs").
    Where(gql.Match("id", "eq", gql.Param("v1")),
        gql.Match("state", "eq", gql.Param("v2"))).
    Update(gql.Set("state", gql.Param("v3"))).Build()
if err != nil {
    return false, err
}
result, err := compiler.PrepareDocument(doc).Exec(ctx, tx, id, "pending", "running")
if err != nil {
    return false, err
}
n, err := result.RowsAffected()
return n == 1, err
```

The store compiler has no request authorization or role filters. Keep user queries on the regular engine. See [fluent row operations](STORE.md#fluent-row-operations) for joins, batches, expression updates and the guard against unfiltered writes.

The example joins a caller-owned transaction. When Core can own the transaction, use `gql.From("jobs").ByID(id).Require(gql.Eq("state", "pending")).Update(gql.Values{"state": "running"}).Returning("id")` with the authorized engine and handle `core.ErrMatchCount`. For a trusted keyed update that checks and advances a revision, use [`ExecRevision`](STORE.md#config-revisions-and-polling).

For trusted tools using existing tables, use `core.InspectStoreCompiler` during setup or `engine.StoreCompilerForSource` to reuse an engine's discovered schema. Supply table names to restrict the statements the compiler accepts. These entry points support SQLite, PostgreSQL, MySQL and MariaDB.

Use `engine.ExplainDocument` to preflight an ordinary parsed or built GraphQL operation with the caller's current permissions. It returns the sources, roots and guards without executing the operation.

### Generating typed columns

For fluent definitions, pass your `ddl.TableBuilder` values directly to `generate.FromTables("tables", orders, customers)` in `github.com/dosco/graphjin/core/v4/gql/generate`. It returns formatted Go source using the columns’ logical types before database-specific storage overrides.

You can also generate bindings from one or more GraphJin DDL files. For a live database, pass the DDL from `core.GenerateSchema(db, dbType, blocklist)` to `generate.Generate("tables", ddl)` from the `core/v4/gql/generate` package. You can also run the command on a source's generated schema file.

```sh
go run github.com/dosco/graphjin/core/v4/cmd/gqlgen -package tables -o tables.go orders.ddl
```

```go
o := tables.Orders
result, err := gql.From(o).Select(o.ID, o.Total).
    Where(o.ID.Eq(orderID)).OrderBy(o.ID.Desc()).Run(ctx, engine)
```

The generated columns check filter value types in Go. Integers use `int64`, exact decimals and timestamps use strings, and unrecognized types accept any JSON value. Use `IsNull(true)` to check for null. The compiler still resolves columns, relationships and access against the current schema. Regenerate the bindings after changing the DDL.

## Planning database migrations

Import `github.com/dosco/graphjin/core/v4/ddl` in trusted setup code. The Go builder and GraphJin DDL files share a schema compiler. The builder constructs its syntax tree directly. Supply a `*sql.DB` and the dialect name (`postgres`, `mysql`, `mariadb` or `sqlite`). The planner includes creation of a missing named PostgreSQL schema. On the other databases, `Schema("app")` prefixes table names with `app_`.

```go
events := ddl.Table("events").
    Column("id", ddl.Bigint().PrimaryKey().Generated()).
    Column("created_at", ddl.Timestamptz().NotNull()).
    Column("updated_at", ddl.Timestamptz()).
    Column("seen_at", ddl.Timestamptz()).
    Index("events_seen", "seen_at")

fill := ddl.Migration("events_seen_v1").Table("events").
    AddColumn("seen_at").
    Backfill("seen_at", ddl.Coalesce("updated_at", "created_at")).
    ValidateNotNull("seen_at")

m := ddl.Migrate(db, kind).Schema("app").AdditiveOnly().
    Tables(events).With(fill)
plan, err := m.Plan(ctx)
if err != nil {
    return err
}
for _, change := range plan.Changes() {
    log.Printf("%s %s.%s", change.Kind, change.Table, change.Name)
}
return plan.Apply(ctx)
```

Use `FromDDL(raw)` for a trusted definition file, or `Tables(ddl.Table("events").FromDDL(raw))` for one table. Declare referenced keys before their dependents. Use `ddl.Compile(kind, schema, events)` to inspect generated operations offline. `ddl.Compare(ctx, db, kind, schema, raw)` reports physical differences, including extra columns and indexes preserved during upgrades. Store type mappings apply to both entry points. For portable indexed strings and text defaults, use `Varchar(n)`. For a legacy schema, `Text().MySQLVarchar(n)` and `Text().MySQLLongText()` change storage only on MySQL and MariaDB. `Boolean().SQLiteInteger()` keeps the SQLite declaration as `INTEGER`. `IndexWithMySQLPrefix(name, column, columns...)` uses a 191-character prefix for the chosen column on MySQL and MariaDB. MySQL and MariaDB store `Timestamptz` as RFC3339 strings, map the timestamp default to an empty string, and omit defaults on text columns.

`Plan` performs no writes. If it returns a plan with `ddl.ErrUnsafeMigration`, inspect each change's `BlockedReason`. Applying a reviewed plan checks it again under a lock. New operations return `ddl.ErrPlanChanged`. Use `m.Apply(ctx)` to plan and apply in one call. Avoid issuing other database calls from an `AfterStep` callback while the migration holds a connection and locks.

Explicit transformations reserve `schema_migrations` in the chosen namespace. Use a new ID for each change. `Backfill` updates NULL rows in primary-key batches, using `ddl.Value(v)` for a bound literal or `ddl.Coalesce` for compatible columns. `ValidateNotNull` checks data at startup. `RequireNotNull` also requests a physical constraint on a column declared with `NotNull()`. For SQLite, add required columns with a constant default on populated tables. An existing nullable column cannot be tightened in place by this planner.

During a rolling deployment, add nullable fields or compatible defaults first. Use `Repeatable()` when older writers can leave new NULL values. Switch readers and writers before tightening constraints. A rename requires a dedicated `RenameColumn(old, new)` migration and `AllowRenames()` after retiring old readers and writers. The planner never infers renames or deletes extra objects. See [installation upgrades and recovery](STORE.md#changing-the-schema) for transaction and restart behavior.

## How access works

Build a fresh context from trusted identity information after checking membership on every request, including follow-ups. A client-supplied GraphQL variable cannot establish identity. The example selects account-scoped access explicitly. A table without an account column is blocked under this policy by default. Configure `Sources[i].Access.Grants` for narrower column and row permissions, and `Identity.Query` for identity enrichment.

A caller can use the same operation name with different query text. The engine takes the text on every call and evaluates it under current permissions. A saved query is an explicit database artifact. The application must check ownership and visibility before handing its text to the compiler.

## Recording query dependencies

Use `core.WithExecutionAudit` on a verified request context to receive metadata about a foreground execution. Ordinary calls leave collection off. This example uses the `List` function above.

```go
var audit core.ExecutionAudit
ctx = core.WithExecutionAudit(ctx, func(_ context.Context, record core.ExecutionAudit) {
    audit = record
})
result, err := List(ctx, engine, userID, accountID)
```

The callback runs synchronously once for each GraphQL call reaching the execution pipeline. Use a concurrency-safe collector when several workers share a context. Calls rejected before entering that pipeline, trusted store operations, introspection and subscription polling are outside its scope.

Each fragment identifies a source, the tables and columns referenced by its compiled plan, response paths and aliases, and the number of direct calls, cache hits and failures. Failed attempts count toward direct calls. A skipped child lookup contributes no child fragment. `Partial` signals incomplete coverage. Database internals such as reads in triggers and views remain opaque. A write records an execution attempt even if its enclosing transaction rolls back.

Keep these records private. Before displaying them, check the viewer's ownership and current scope. `engine.AuditVisibility(ctx)` returns a predicate that checks fragment metadata under the current discovery role. Suppress queries with hidden dependencies, apply application-specific permissions, and recheck `core.SourceAccessStillCurrent(ctx)` before releasing results. Visibility of metadata cannot authorize disclosure of result values.

## What changed

Version 4 removes the standalone file configuration module, development and production switches, disk query lists, persisted-query lookups, by-name execution and mock-database startup. Use `Sources` to declare database, code, file and API providers. The engine populates `Config.Resolved` during normalization. It is runtime state and cannot be used as input configuration. File sources expose data subject to source permissions. They cannot provide engine configuration or query definitions.

Use `core.DBRowRef` and `core.DBTableRef` for database cache invalidation. Cache references require an explicit source and kind. Restart managed subscriptions with a fresh cursor if you have an unversioned system cursor.

The [SQLite regression test](../core/source_access_test.go) exercises one user switching between accounts, dynamic query text, and a leftover query file.
