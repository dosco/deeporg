# Embedding the Go compiler in version 4

Import `github.com/dosco/graphjin/core/v4`. DeepORG manages sign-in, membership, stored settings and saved artifacts when you use the server. When you embed the compiler in a Go application, your application owns those responsibilities.

The server resolves `gjsecret://` references in a private connector configuration. The Go compiler accepts an in-memory configuration and open connections. Embedded applications must supply their own credentials. The compiler never looks up a reference in an installation database or expands environment variables inside OpenAPI settings.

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

## How access works

Build a fresh context from trusted identity information after checking membership on every request, including follow-ups. A client-supplied GraphQL variable cannot establish identity. The example selects account-scoped access explicitly. A table without an account column is blocked under this policy by default. Configure `Sources[i].Access.Grants` for narrower column and row permissions, and `Identity.Query` for identity enrichment.

A caller can use the same operation name with different query text. The engine takes the text on every call and evaluates it under current permissions. A saved query is an explicit database artifact. The application must check ownership and visibility before handing its text to the compiler.

## What changed

Version 4 removes the standalone file configuration module, development and production switches, disk query lists, persisted-query lookups, by-name execution and mock-database startup. Use `Sources` to declare database, code, file and API providers. The engine populates `Config.Resolved` during normalization. It is runtime state and cannot be used as input configuration. File sources expose data subject to source permissions. They cannot provide engine configuration or query definitions.

Use `core.DBRowRef` and `core.DBTableRef` for database cache invalidation. Cache references require an explicit source and kind. Restart managed subscriptions with a fresh cursor if you have an unversioned system cursor.

The [SQLite regression test](../core/source_access_test.go) exercises one user switching between accounts, dynamic query text, and a leftover query file.
