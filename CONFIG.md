# DeepORG 4 configuration

## How configuration works

DeepORG starts a multi-user agent server. Start version 4 with an empty SQLite, PostgreSQL, MySQL or MariaDB database. Keep version 3 and its database separate. There is no migration, file-based project loader, API-only mode or development mode.

See [Accounts](https://deeporg.io/start/accounts/) for what to recreate. Go applications that embed the compiler should use the [version 4 Go API](docs/GO.md).

| Variable | What it does |
| --- | --- |
| `DEEPORG_SECRET_KEY` | Required. Supply the same secret of at least 32 characters on every start and every replica. |
| `DEEPORG_STORE` | A SQLite path or a PostgreSQL, MySQL or MariaDB URL. The default is `~/.deeporg/store.db`. Relative paths start in the process working directory. |
| `DEEPORG_HOME` | Sets the directory for the default SQLite store when `DEEPORG_STORE` is unset. |
| `DEEPORG_LISTEN` | The address and port. The local default is `127.0.0.1:8080`. The server image listens on all interfaces. |
| `DEEPORG_LOG_LEVEL` | Sets the startup log level. The default is `warn`. |
| `DEEPORG_NO_BROWSER` | Set this on a server to skip opening a browser. |

Generate a secret once with `openssl rand -hex 32`. Save the result in a secret manager and have it supply `DEEPORG_SECRET_KEY` to the process. Keep a backup of both the database and the key. Losing the key makes the encrypted settings unreadable.

## Run it on a server

With the secret supplied by your service manager, a single server can use a persistent SQLite volume.

```bash
export DEEPORG_STORE=/var/lib/deeporg/store.db
export DEEPORG_LISTEN=127.0.0.1:8080
deeporg serve
```

For multiple servers, point every instance at the same PostgreSQL, MySQL or MariaDB database and supply the same `DEEPORG_SECRET_KEY`. Use one of the following URL formats in your secret manager.

| Database | Example value for `DEEPORG_STORE` |
| --- | --- |
| PostgreSQL | `postgresql://deeporg:password@db.example.com:5432/installation?sslmode=verify-full` |
| MySQL | `mysql://deeporg:password@db.example.com:3306/installation` |
| MariaDB | `mariadb://deeporg:password@db.example.com:3306/installation` |

Create the database first. DeepORG creates and upgrades its own tables and indexes on startup. The database user needs permission to do this and to read and write the tables. PostgreSQL also needs the `_graphjin` schema or permission to create it. MySQL and MariaDB use InnoDB tables prefixed with `_graphjin_` and a database-specific named lock during startup. Use the scheme that matches the server. Both default to port 3306 and verified TLS. The only URL option for these two drivers is `tls=true` or `tls=false`. Use `tls=false` only for an isolated local test server. Percent-encode reserved characters in credentials.

Enable [background task delivery](#background-task-delivery) for chat takeover across replicas. Put HTTPS in front of the service before inviting your team. Treat the first setup link as a password.

## Administration

Use **Admin → Setup** to connect sources, choose the model and manage people. The installation database holds encrypted settings, source definitions, compiler rules, manual table and relationship overrides, credentials, local accounts, and memberships. DeepORG assembles the running configuration from those records. [Identity and access](docs/IDENTITY.md) covers verified source identities, account grants and revocation.

In **Setup**, stage table-access changes across databases and select **Apply changes**. The installation settings revision and change comment are recorded with the admin in access history. In **Accounts**, assign labels to grant access to data. Accounts that previously inherited source access need explicit labels.

Run `deeporg config export` with the same environment as the server. It prints YAML with `gjsecret://` references for source credentials. Keep the output private. It can still contain internal addresses, access rules and other sensitive settings.

To set a source credential, supply its value through a protected input to `deeporg config apply`. For TLS, provide PEM text in `server_cert`, `client_cert` and `client_key`. Snowflake takes `private_key_pem` and an optional `key_passphrase`. DeepORG encrypts each credential in the installation database and puts a reference in the settings. The connector receives the value when it opens the source.

Keep references unchanged when editing other settings. To rotate a credential, replace its reference with the new value. Changing a source name, destination or connection string requires supplying the associated credentials again. Removed or replaced references stop working. Back up the database and keep `DEEPORG_SECRET_KEY` separately. An export alone cannot restore credentials.

`deeporg config apply` reads a complete replacement from standard input, validates it and checks the store version before writing. If another administrator changes settings during the edit, export the current settings again before retrying. Restart the server to pick up a replacement made from the command line.

A replacement cannot change the installation address, signing credentials, authentication policy or store location. Supplying a partial document can remove settings that you omit. For a single change, use Setup.

## Queries and artifacts

Every installed query runs as a verified member. The account path is `/api/v1/accounts/{account_id}/graphql`. Use the explicit account path for queries. The server compiles the text supplied on each request. A name neither saves the operation nor restricts what can run. Role permissions, source access, row rules and explicit approvals govern access.

Use `gj_artifacts` to explicitly save a personal query or fragment. Workflows, scheduled queries and verification checks use the same account and owner. Removing a membership stops the background work from continuing under that grant. File connectors still read their configured business data. DeepORG does not scan those files for configuration, scripts or query definitions.

## Using this reference

YAML examples show parts of the stored document. A `config apply` replaces the entire document. Set the installation key and address in the process environment. Do not put them in the document. Database connection details may contain secrets.

## Sources

DeepORG uses `sources` for every database, code index, file collection, and API. New installations start with `sources: []`. Setup adds a source when you connect your first database.

DeepORG 4 rejects the former `database`, `databases`, `db_type`, `filesystems`, `openapi`, `metadata`, `catalog` and `roles_query` settings. Use `identity.query` for role lookups and `system.capabilities` for the catalog.

- Every `tables[]` entry must set `source`. DeepORG rejects `tables[].database`, `roles[].tables`, and the old top-level provider settings. Put each connection in `sources` and per-role permissions under `sources[].access.grants`.
- System roots and workflows use mode defaults and require no source entries.
- Use optional top-level `system:` and `workflows:` sections only to override those defaults.
- Use `sources[].capabilities` to enable or block source surfaces; valid capability keys depend on the source kind.
- `tables[].read_only` blocks normal and managed mutations for that root.
- `relationships: [{ from, to, as? }]` adds graph edges; cardinality and reverse traversal are inferred.
- Use absolute paths for local data sources. Relative paths use the installation data directory.

### Source Capabilities

Each external source can define a `capabilities` map. A value of `true` enables the capability for authenticated default users, `false` disables it, and an omitted key uses the secure default for the active mode. Anonymous access is never granted by source capabilities. `read_only: true` still hard-blocks writes, deletes, and watches where applicable.

DeepORG uses the agentic defaults for every source.

| Source kind | Capability keys |
|-------------|-----------------|
| `database` | `data.read`, `data.write`, `schema.read`, `schema.write` |
| `code` | `code.search`, `code.read`, `code.write`, `code.watch`, `code.infer_db_refs` |
| `file` | `files.list`, `files.read`, `files.write`, `files.delete`, `files.watch` |
| `api` | `api.read`, `api.write`, `api.delete` |
System capabilities live under `system.capabilities`: `catalog.read`, `security.read`, `config.read`, `runtime.read`, `pulse.read`, `raw_graphql.query`, `raw_graphql.mutate`, `schema.reload`, `schema.write`, and `dev_tools.read`.

The console opens Personal Pulse after sign-in when the member has access to at least one Pulse source. Direct links keep their destination. Set `system.capabilities."pulse.read": false` to restore the previous landing page and disable Personal Pulse and its console reads. [Pulse](docs/proposals/pulse.md#collection-contract) reuses the caller's existing rights to reviews, decisions, tasks, monitors and thread runs. Worker summaries depend on available private execution audits. Disabling Pulse leaves reviews and background checks running.

Workflow capabilities live under `workflows.capabilities`: `execute`, `read`, and `write`.

```yaml
system:
  capabilities:
    catalog.read: true
    security.read: true
    config.read: false

workflows:
  capabilities:
    execute: true
    read: false
    write: false
```

---

## Service configuration

Set `DEEPORG_LISTEN` and `DEEPORG_LOG_LEVEL` in the process environment. The installation enables the console, requires authentication and rejects development identity headers. Setup and sign-in are available before the first source is connected.

## Database Configuration

The following connection settings belong to individual entries in `sources`.

### Connection Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `type` | string | `postgres` | Database type |
| `connection_string` | string | - | Full connection string (alternative to individual params) |
| `host` | string | `localhost` | Database host |
| `port` | integer | `5432` | Database port |
| `dbname` | string | - | Database name |
| `user` | string | `postgres` | Database user |
| `password` | string | - | Database password |
| `schema` | string | `public` | Database schema (PostgreSQL) |

### Connection Pool Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `pool_size` | integer | `10` | Size of the connection pool |
| `max_connections` | integer | - | Maximum number of active connections |
| `max_connection_idle_time` | duration | - | Max idle time before closing connection |
| `max_connection_life_time` | duration | - | Max lifetime of a connection |
| `ping_timeout` | duration | - | Timeout for health check pings |

### TLS Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `enable_tls` | boolean | `false` | Enable TLS encrypted connection |
| `server_name` | string | - | TLS server name (e.g., GCP project:instance) |
| `server_cert` | string | - | Server certificate in PEM format |
| `client_cert` | string | - | Client certificate in PEM format |
| `client_key` | string | - | Client key in PEM format |

### Supported Database Types

| Type | Single DB | Multi-DB | Notes |
|------|-----------|----------|-------|
| `postgres` | Yes | Yes | PostgreSQL |
| `mysql` | Yes | Yes | Use with MariaDB as well |
| `mariadb` | Yes | Yes | Alias for MySQL driver |
| `sqlite` | Yes | Yes | Set `path` to the SQLite file |
| `oracle` | Yes | Yes | Oracle Database |
| `mssql` | No | Yes | Microsoft SQL Server |
| `mongodb` | No | Yes | MongoDB (multi-db only) |
| `snowflake` | Yes | Yes | Requires `connection_string` |
| `clickhouse` | Yes | Yes | Columnar OLAP, reads-first. No foreign keys (declare relationships in config), async/best-effort mutations, single-table writes only |

Configure repository/code indexes as `sources[].kind: code`.

### Database Configuration Examples

#### PostgreSQL

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    host: localhost
    port: 5432
    dbname: myapp
    user: postgres
    password: secret
    schema: "public"
    pool_size: 15

    # Or use connection string
    # connection_string: postgres://user:password@localhost:5432/myapp?sslmode=disable
```

#### MySQL / MariaDB

```yaml
sources:
  - name: app
    kind: database
    type: mysql
    host: localhost
    port: 3306
    dbname: myapp
    user: root
    password: secret

    # Or use connection string (recommended params included)
    # connection_string: user:password@tcp(localhost:3306)/myapp?multiStatements=true&parseTime=true&interpolateParams=true
```

#### SQLite

```yaml
sources:
  - name: app
    kind: database
    type: sqlite
    # File-based database
    path: /path/to/database.db

    # Or in-memory with shared cache
    # connection_string: file:memdb?mode=memory&cache=shared&_busy_timeout=5000
```

#### Code Source (CodeSQL)

Code indexes are configured as `sources[].kind: code` and backed by CodeSQL internally. Set `path`; GraphJin creates a managed SQLite cache in `config/codesql/<source-name>-<source-root-hash>.sqlite` and reconciles new/changed/deleted files on startup. In development, it also watches the source tree while running; in production, live watching is disabled and the cache updates on restart.

```yaml
sources:
  - name: code
    kind: code
    path: /path/to/source
```

For mixed application-data and code graphs, declare both sources and attach tables to sources:

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    connection_string: postgres://app:secret@db/app
    default: true

  - name: code
    kind: code
    path: /path/to/source
    infer_db_refs: true

tables:
  - name: users
    source: app

  - name: gj_code
    source: code
    read_only: true
```

At runtime GraphJin treats CodeSQL as `sqlite` with `read_only: true`. The public graph exposes one root, `gj_code`, where `kind` selects files, symbols, references, imports, edges, database references, injections, docs, text chunks, parse errors, AST nodes, captures, index status, change sets, and locks. Raw CodeSQL storage tables stay internal by default.

`infer_db_refs` is CodeSQL-only and defaults to `true`. It records best-effort references from SQL files and strings, GraphQL files and strings, GraphJin config/allowlist files, migration references, and common struct/model tags.

#### Oracle

```yaml
sources:
  - name: app
    kind: database
    type: oracle
    host: localhost
    port: 1521
    dbname: FREEPDB1
    user: myuser
    password: secret

    # Or use connection string
    # connection_string: oracle://user:password@localhost:1521/FREEPDB1
```

#### MS SQL Server

```yaml
sources:
  - name: app
    kind: database
    type: mssql
    host: localhost
    port: 1433
    dbname: myapp
    user: sa
    password: YourStrong!Passw0rd

    # Or use connection string
    # connection_string: sqlserver://sa:YourStrong!Passw0rd@localhost:1433?database=myapp
```

#### MongoDB

```yaml
sources:
  - name: app
    kind: database
    type: mongodb
    host: localhost
    port: 27017
    dbname: myapp
    # Note: MongoDB has no foreign keys; relationships must be configured explicitly
```

#### Snowflake

```yaml
sources:
  - name: app
    kind: database
    type: snowflake
    # Snowflake requires a connection string (host/port fields are not used)
    connection_string: user@myaccount/mydb/public?warehouse=compute_wh&account=myaccount
```

##### Key Pair (JWT) Authentication

Snowflake supports key pair authentication using RSA-2048 private keys in PKCS#8 PEM format. The gosnowflake driver handles JWT generation, signing, and the 60-second token expiry internally.

```yaml
sources:
  - name: app
    kind: database
    type: snowflake
    connection_string: user@myaccount/mydb/public?warehouse=compute_wh&account=myaccount

    private_key_pem: |
      -----BEGIN PRIVATE KEY-----
      ...
      -----END PRIVATE KEY-----
    # Optional: passphrase if the key is encrypted
    # key_passphrase: my-passphrase
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `private_key_pem` | string | - | PKCS#8 private key in PEM format |
| `key_passphrase` | string | - | Passphrase for encrypted private keys |

**Setup steps:**

1. Generate an RSA-2048 key pair in PKCS#8 format:
   ```bash
   openssl genrsa 2048 | openssl pkcs8 -topk8 -inform PEM -out rsa_key.p8 -nocrypt
   ```
2. Extract the public key:
   ```bash
   openssl rsa -in rsa_key.p8 -pubout -out rsa_key.pub
   ```
3. Register the public key on your Snowflake user:
   ```sql
   ALTER USER my_user SET RSA_PUBLIC_KEY='MIIBIjANBg...';
   ```

#### BigQuery

```yaml
sources:
  - name: app
    kind: database
    type: bigquery
    # BigQuery has no host, port or password. Name the project and the dataset.
    connection_string: bigquery://my-project/my_dataset
```

BigQuery support is experimental and read-only: schema discovery and queries. Mutations and subscriptions are not supported.

Credentials come from [Application Default Credentials](https://cloud.google.com/docs/authentication/provide-credentials-adc): the `GOOGLE_APPLICATION_CREDENTIALS` environment variable, the attached service account on Google Cloud, or `gcloud auth application-default login` on a workstation. The account needs to run query jobs in the project and read the dataset (for example the BigQuery Job User and BigQuery Data Viewer roles).

To supply a service account directly, set `credentials_json` on the source to the JSON text as a string. DeepORG saves it as an encrypted credential. Connection strings cannot name a key file.

Connection string options:

| Option | Meaning |
| --- | --- |
| `location` | The dataset's location, such as `EU` or `us-central1`. Left out, it is read from the dataset. |
| `max_bytes_billed` | Fail any query that would bill more than this many bytes. |

```yaml
sources:
  - name: app
    kind: database
    type: bigquery
    connection_string: bigquery://my-project/my_dataset?location=EU&max_bytes_billed=10000000000
```

BigQuery limits:
- BigQuery bills by the bytes a query scans. Table profiling (sample rows, value ranges, common values) scans the columns it profiles, so set `max_bytes_billed` on large datasets.
- There are no transactions. A write preview, which depends on rolling a transaction back, fails on a BigQuery source instead of running the write.
- Discovery covers the one dataset in the connection string.
- Table row counts come from `INFORMATION_SCHEMA.TABLE_STORAGE`. Where the project does not let the account read that view, row counts are left out.
- `deeporg serve --demo` does not connect to BigQuery: a `type: bigquery` source there runs on a local simulator.

#### Redshift

Redshift is an experimental, read-only source. Set the source type explicitly so
DeepORG uses the Redshift dialect with the PostgreSQL wire connection. Use a
database login with only the grants needed to read the schemas and tables you
want to expose.

```yaml
sources:
  - name: analytics
    kind: database
    type: redshift
    connection_string: redshift://redshift.example.com:5439/analytics
    read_only: true
```

The URL accepts PostgreSQL connection options. The driver defaults to port 5439
and `sslmode=verify-full`. Supply the source's `user` and `password` through your
deployment's secret configuration, or use the PostgreSQL driver's `PGUSER` and
`PGPASSWORD` environment variables.

Discovery reads columns in the connected database. Add keys and relationships
through table configuration when needed, using `primary: true` and
`related_to: accounts.id`, or a `relationships` override. Keep JSON result
sets small because Redshift's JSON serialization and list aggregation are bounded
by its VARCHAR limit. Use explicit `order_by`, `limit`, and `offset` for pages.
[Redshift correlated subquery limits](https://docs.aws.amazon.com/redshift/latest/dg/r_correlated_subqueries.html)

#### Databricks SQL

Databricks SQL is an experimental, read-only source for a SQL warehouse and
Unity Catalog. It discovers accessible columns and declared single-column keys
in the selected catalog. The schema in the URL is the default schema for
unqualified table names.

```yaml
sources:
  - name: lakehouse
    kind: database
    type: databricks
    connection_string: databricks://workspace.cloud.databricks.com/WAREHOUSE_ID?catalog=main&schema=analytics
    read_only: true
```

Supply an access token in `DATABRICKS_TOKEN` or the source's `password` secret.
The token principal needs permission to use the SQL warehouse and read the
relevant Unity Catalog tables. DeepORG uses the Databricks Statement Execution
API. Use `limit` and `offset` for record pages. The API's inline result-size
limit applies to the compiled statement.

Both warehouses use joined common table expressions for nested reads with scalar
relationship keys. The compiler ranks and pages child rows within each parent
key before assembling the JSON. Nested `distinct` requires an aggregate.
Array-key and polymorphic relationships are unsupported.

Use the seeded DuckDB simulators when changing either dialect. Run
`make test-db DB=redshift` or `make test-db DB=databricks`. Each simulator takes
SQL from the production compiler, translates warehouse-specific syntax to
DuckDB, and checks the results against seeded data.

To check a live warehouse, set `GJ_LIVE_REDSHIFT_DSN` or
`GJ_LIVE_DATABRICKS_DSN`, along with the matching `_GRAPHQL` variable for a read
query against an existing table. Set the corresponding `_EXPECTED` variable to
assert an exact JSON result. Run `go test ./serv -run '^TestLiveWarehouseRead$' -v`.

#### ClickHouse

ClickHouse is a columnar OLAP engine. GraphJin treats it as a reads-first source: it
compiles GraphQL to a batched read plan executed over the native protocol (port 9000),
assembling nested JSON in Go (it does not use SQL `JOIN`/`LATERAL`).

```yaml
sources:
  - name: app
    kind: database
    type: clickhouse
    host: localhost
    port: 9000
    dbname: mydb
    user: default
    password: secret

    # Or use a DSN
    # connection_string: clickhouse://user:password@localhost:9000/mydb
```

ClickHouse specifics to be aware of:

- **No foreign keys.** Relationships must be declared in config (a column's `foreign_key`),
  e.g. `tables[].columns[]: { name: owner_id, foreign_key: users.id }` — GraphJin cannot
  infer them as it does for SQL databases.
- **Reads.** Filters (incl. `or`/`not`/`like`), ordering, `limit`/`offset`, keyset cursor
  pagination, and analytics (aggregates, `distinct:` group-by) are supported.
- **Mutations are best-effort and single-table.** `insert` is first-class (pass the row as a
  JSON variable: `insert: $data`); `update`/`delete` run as synchronous `ALTER … UPDATE` /
  lightweight `DELETE` and require a `where`. No upsert, no nested/related writes, no
  `RETURNING`-style read-after-write guarantees for async paths.

#### TLS Connection Example

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    host: mydb.example.com
    port: 5432
    dbname: myapp
    user: dbuser
    password: secret

    enable_tls: true
    server_name: "myproject:cloud-sql-instance"
    server_cert: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
    client_cert: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
    client_key: |
      -----BEGIN PRIVATE KEY-----
      ...
      -----END PRIVATE KEY-----
```

---

## Catalog Graph Configuration

The catalog graph exposes GraphJin's discovered schema, workflow read data, and system guidance as ordinary read-only GraphQL tables backed by an internal nanoDB. It follows the deployment-mode default for `system.capabilities.catalog.read`; no source entry is required.

GraphJin-managed databases are intentionally excluded from catalog rows: the system graph itself and CodeSQL SQLite caches do not appear as application metadata, which prevents recursive self-description. CodeSQL can still be linked through `gj_catalog` to `gj_code` relationships.

```yaml
system:
  capabilities:
    catalog.read: true
  root_access:
    gj_catalog: public
```

| Option | Default | Description |
|--------|---------|-------------|
| `system.capabilities.catalog.read` | mode default | Exposes catalog metadata through `gj_catalog` |
| `system.root_access.gj_catalog` | mode default | Controls which caller class may query `gj_catalog` |

Catalog item kinds include:

```text
database
table
column
relationship
workflow
directive
operator_set
query_pattern
mutation_pattern
config
entrypoint
capability
system_capability
```

With CodeSQL enabled, you can query database catalog metadata and code usage in the same graph:

```graphql
query {
  gj_catalog(where: { kind: { eq: "column" }, table_name: { eq: "users" }, column_name: { eq: "email" } }) {
    type
    gj_code {
      kind
      ref_kind
      path
      symbol_id
    }
  }
}
```

---

## Authentication configuration

Supply the installation key through the process environment. DeepORG derives its session key from it. Manage invitations, password resets, account roles and removal in the console. See [identity and access](docs/IDENTITY.md).

## Core Compiler Configuration

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `secret_key` | string | auto | Secret for encrypting cursors and opaque values |
| `set_user_id` | boolean | `false` | Set database session variable `user.id` |
| `default_block` | boolean | `true` | Block all tables for anonymous users |
| `default_limit` | integer | `20` | Default page size for row listings. [Reports](#row-limits-and-reports) have no default page size. |
| `subs_poll_duration` | duration | `5s` | Subscription polling interval |
| `db_schema_poll_duration` | duration | `10s` | Schema change detection interval |
| `disable_agg_functions` | boolean | `false` | Disable aggregation functions |
| `disable_functions` | boolean | `false` | Disable all SQL functions |
| `enable_camelcase` | boolean | `false` | Convert camelCase to snake_case |
| `mock_db` | boolean | `false` | Return mock data without database |
| `debug` | boolean | `false` | Enable debug logging |
| `log_vars` | boolean | `false` | Deprecated. Accepted for compatibility. |

Successful GraphQL and saved-query requests are silent in service logs. Query
failures still log operational details. Use the thread's recorded actions to
inspect the queries an agent ran.

### Example

```yaml
secret_key: "your-32-char-secret-key-here!!"
set_user_id: true
default_block: true
default_limit: 50
subs_poll_duration: 2s
db_schema_poll_duration: 20s
disable_agg_functions: false
disable_functions: false
enable_camelcase: true
debug: false
```

The generated `intro.json` has no caller identity, so it omits role-scoped
OpenAPI mutation roots. Live GraphQL introspection evaluates the caller's source
capability, access mode, source read-only policy, and operation role allowlist.

### Row limits and reports

DeepORG decides how to apply `default_limit` separately for each selection in
a query or subscription. For example, this query returns the first page of
orders and the total for every customer with an order.

```graphql
{
  page: orders(order_by: {id: asc}) { id }
  totals: orders(order_by: {customer_id: asc}) { customer_id sum_total }
}
```

- Row listings use `default_limit` (20 by default). This includes lists of
  distinct values. A nested report leaves the parent list's page size intact.
- Aggregates, grouped results and window functions such as `@running`,
  `@moving`, `@previous` and `@rank` have no default page size. A dashboard
  or agent can ask the database for all groups in a single query.
- Use `limit`, `first` or `last` to request a smaller result, such as the top
  ten customers. A report's variable limit can exceed `default_limit`.
  Role limits still apply to both listings and reports.

For tables with a configured `partition.column` or a temporal clustering key
detected on Snowflake, filter reports on the partition column or explicitly
request all partitions with `unrestricted: true`. Only row listings can receive
an automatic `partition.default_range_days` filter. A timestamp name such as
`updated_at` alone never establishes a partition. Use `partition.none: true`
to disable partition filtering for a table.

Window functions require support from the database and its version. The
compiler rejects them on MongoDB and on known older versions of MySQL,
MariaDB, SQLite and SQL Server.

**Upgrading existing configurations.** DeepORG accepts and ignores
`analytics_mode` at the top level and on individual sources or databases.
You can remove it. Clients that relied on it to fetch every raw row should
paginate, including when exporting data.

---

## Rate Limiting

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `rate_limiter.rate` | float | - | Number of events per second |
| `rate_limiter.bucket` | integer | - | Maximum burst size |
| `rate_limiter.ip_header` | string | - | Optional client address header set by a trusted reverse proxy |

The server limits requests by the address of the connecting peer. Set `ip_header` only when a trusted reverse proxy overwrites the header and clients cannot reach the server directly. The server uses the last address in that header only for loopback, private or link-local peers.

### Example

```yaml
rate_limiter:
  rate: 100      # 100 requests per second
  bucket: 20     # Allow bursts of up to 20 requests
  # ip_header: X-Forwarded-For
```

---

## MCP Configuration

Model Context Protocol (MCP) clients send plain-language requests to the lead through `ask_graphjin_agent`. The lead delegates data work internally. CLI data commands use the account API with a separate sign-in.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `mcp.disable` | boolean | `false` | Disable the MCP server |
| `mcp.include_tools_with_agent` | boolean | unset | Deprecated. MCP always offers only the lead. An explicit `false` also keeps direct CLI data commands off |
| `mcp.allow_mutations` | boolean | `false` | Allow mutations in data commands subject to source and approval policies |
| `mcp.allow_raw_queries` | boolean | `false` | Allow direct GraphQL data commands subject to source permissions |
| `mcp.only` | boolean | `false` | Expose MCP and health endpoints only |
| `mcp.cursor_cache_ttl` | integer | `1800` | Cursor cache TTL in seconds (30 min) |
| `mcp.cursor_cache_size` | integer | `10000` | Max in-memory cursor cache entries |
| `mcp.config_update_timeout` | integer | `3600` | Seconds a `gj_config` mutation or `update_current_config` call may run. An update that changes an API source rediscovers every database source |
| `mcp.allow_schema_reload` | boolean | `false` | Allow schema reload where supported |
| `mcp.oauth.enabled` | boolean | `false` | Enable OAuth metadata and challenges for hosted MCP clients |
| `mcp.oauth.mode` | string | `external` | `builtin` reuses `auth_login`; `external` advertises configured authorization servers |
| `mcp.oauth.resource` | string | request URL | Expected MCP resource/audience; defaults to the public `/api/v1/mcp` URL |
| `mcp.oauth.issuer` | string | request origin | Authorization server issuer in builtin mode |
| `mcp.oauth.authorization_servers` | []string | issuer | Authorization servers advertised in protected-resource metadata |
| `mcp.oauth.scopes` | []string | `["mcp"]` | OAuth scopes advertised and accepted for MCP |
| `mcp.oauth.dynamic_client_registration` | boolean | `true` | Enable dynamic client registration in builtin mode |
| `mcp.oauth.client_id_metadata_documents` | boolean | `true` | Enable CIMD client metadata discovery in builtin mode |

### Example

```yaml
mcp:
  disable: false
  allow_mutations: true
  allow_raw_queries: false  # Only allow saved queries
  cursor_cache_ttl: 3600
  cursor_cache_size: 5000
  allow_schema_reload: true

  oauth:
    enabled: false
    mode: external
    scopes: ["mcp"]
```

### Updating a stored configuration through `gj_config`

The server saves encrypted source credentials and their references in one database transaction. The confirmation step checks administrator permissions and the configuration version.

On an installation database, read `gj_config(id: "current") { config_revision catalog_revision }` before editing. Carry both values through preview and apply. The config revision protects the settings you read, and the catalog revision checks schema drift. If either check fails, review the current settings before resubmitting the edit.

An admin can also update `identity.role_claims`,
`identity.group_claims` and `identity.admin_roles`. Each supplied list replaces
the previous list. Supply at least one nonblank name per list. Keep an admin
role you can sign in with. Other identity settings stay unchanged.

```graphql
mutation {
  gj_config(id: "current", update: {
    mode: "preview"
    expected_catalog_revision: "<from gj_config>"
    expected_config_revision: "<config_revision from gj_config>"
    identity: {
      role_claims: ["roles"]
      group_claims: ["groups"]
      admin_roles: ["admin", "operations"]
    }
  }) { valid preview_id change_summary_json errors_json }
}
```

Preview leaves the document unchanged. To apply, repeat the same change with
`mode: "apply"`, the returned `preview_id` and the same revisions.

An apply writes each changed core section from the running configuration.
For example, updating one password rewrites the full `sources` list and may
include defaults or reorder entries. Untouched sections keep their values.
The YAML is serialized again, so comments, formatting and key order can change
throughout the document. The `mcp` and `serv` sections use merge patches.

Concurrent changes use version checks. A stale write fails before the staged configuration becomes visible. Reload current settings and review the new proposal before applying it.

## Agent Configuration

The server-side GraphJin agent runs the catalog-first discovery loop and returns
a typed, evidence-backed answer. It is available at `POST /api/v1/agent` and
through the MCP tool `ask_graphjin_agent`.
Both call the lead. See
[AGENTIC.md](AGENTIC.md#server-side-agent) for behavior.

It is an RLM (reasoning-with-code) loop built on Ax: the model writes JavaScript
that calls the catalog tools and the typed result is parsed from `key: value`
output. The model does not need provider tool-calling, but the Ax client requests
structured JSON for each typed stage. Deployments differ in which
structured-output mechanisms they support, so Ax selects one from the named
deployment profile and its model rules. `agent.structured_output_mode: auto`
(the default) accepts that selection; the explicit modes are an override.

Ax also normalizes inference service tiers across supported deployments.
`agent.service_tier: auto` (the default) delegates selection to the provider;
`standard`, `flex`, and `priority` request an explicit tier and fail before
transport when the selected profile/model has not verified it.

Ax 24 separates the official `openai` profile from the conservative
`openai-compatible` one. Point third-party OpenAI-compatible endpoints
(vLLM, OpenRouter, Together, LM Studio, …) at `provider: openai-compatible` so
they inherit that deployment's capabilities rather than OpenAI's.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `agent.provider` | string | `openai` | Named Ax deployment profile. The profile owns the endpoint, authentication, capabilities, and model rules — any profile name Ax ships is valid (`openai`, `openai-compatible`, `google-gemini`, `vertex-ai`, `anthropic`, `groq`, `amazon-bedrock`, …) |
| `agent.model` | string | - | Model within the selected deployment profile. Profiles carry per-model rules, so the pairing decides capabilities |
| `agent.api_key_env` | string | `OPENAI_API_KEY` | Env var holding the provider API key; must be non-empty (use a dummy value for keyless local endpoints) |
| `agent.base_url` | string | - | OpenAI-compatible provider base URL (e.g. a local or self-hosted endpoint) |
| `agent.structured_output_mode` | string | `auto` | How Ax requests structured output: `auto` lets the profile and model rule pick the verified mechanism; `native` (JSON Schema), `function`, and `json_object` force one. An explicit mode the deployment cannot serve fails before any request is sent |
| `agent.service_tier` | string | `auto` | Portable Ax inference tier: `auto` delegates to the provider; `standard`, `flex`, and `priority` request an explicit tier. Ax maps the value to the selected profile's wire dialect and rejects unsupported explicit tiers before transport |
| `agent.reasoning` | string | - | Provider thinking effort for models that have one: `none`, `low`, `medium`, `high`, `xhigh`. Empty keeps the provider default, which providers disagree on — some adapters disable thinking outright unless a level is given |
| `agent.show_thoughts` | boolean | `false` | Ask the provider to return the reasoning text it already produced, into the run's chat log (visible in the response trace when `agent.return_trace` is on, and recorded in eval episodes). These models think either way, so this changes what is observable and not what the model does — it is separate from `agent.reasoning` for that reason. Off by default: the text is billed output and every episode carries it |
| `agent.temperature` | number | - | Sampling temperature, 0–2. Unset leaves the stack default, which is greedy: repeated attempts at one task come back identical. Bound to `GJ_AGENT_TEMPERATURE` only — there is no default, so unset and zero are distinguishable |
| `agent.top_p` | number | - | Nucleus sampling cutoff, above 0 and at most 1. Bound to `GJ_AGENT_TOP_P` only, same as above |
| `agent.max_steps` | integer | `8` | Maximum agent actor steps per request |
| `agent.timeout_seconds` | integer | `50` | Request timeout for agent runs; values below 50 are raised to the 50-second minimum |
| `agent.rate_limit.requests_per_minute` | integer | `0` | Process-local rolling-minute ceiling for outbound model requests; zero disables request limiting |
| `agent.rate_limit.tokens_per_minute` | integer | `0` | Process-local rolling-minute ceiling charged from provider-reported token usage; zero disables token limiting |
| `agent.read_only` | boolean | `false` | Force the server-side agent to reject mutations before execution |
| `agent.write_approval` | string | agentic: `required` (with the artifact store); otherwise `off` | `required` holds every agent application-data and API write, and every change to an existing watch (pause, edit, delete), for the user's approval: the reply is `needs_approval` with a dry-run preview, and `gj_approval`, the Inbox through `gj_review` or `POST /api/v1/agent/approvals/{id}` decides it. `off` runs agent writes directly. `required` needs `artifacts.enabled`. Env `GJ_AGENT_WRITE_APPROVAL` |
| `agent.write_approval_ttl` | duration | `24h` | How long a held write stays approvable. Env `GJ_AGENT_WRITE_APPROVAL_TTL` |
| `agent.autonomy` | list | empty (everything asks) | Rules `{action, table, level, max_rows}` that let a dry-run write run at once: `level` is `ask`, `notify` (run, then tell the owner) or `auto` (run and record); `action` is `data.insert`, `data.update` or `data.delete` (API calls always ask); `table` may be `*`; `max_rows` caps the rows the dry run changed. |
| `agent.budgets.enabled` | bool | agentic: on; otherwise off | Caps model tokens over a rolling 24 hours. A run over a cap is refused as `blocked` with `budget_exceeded`. |
| `agent.budgets.user_daily_tokens` | int | `20000000` | Per person, including runs made on their behalf. |
| `agent.budgets.routine_daily_tokens` | int | `2000000` | Per watch routine, including the continuations of its writes. |
| `agent.service_identity.user_id`, `.role` | string | unset | The identity routines on a `runs_as: service` saved agent run as, when an admin owns the watch. The role must be configured. |
| `agent.return_trace` | boolean | `false` | Include agent action/trace data in responses |
| `agent.seed_limit` | integer | `40` | Initial `query_catalog(search: instruction)` seed row cap |
| `agent.catalog_default_limit` | integer | `20` | Default row limit for model-issued catalog queries |
| `agent.lead.provider` | string | `agent.provider` | Deployment profile for the lead agent. Unset runs the lead on the worker's model. Env `GJ_AGENT_LEAD_PROVIDER` |
| `agent.lead.model` | string | `agent.model` | Lead model, typically stronger than the worker. Also drafts and reviews shared-thread summaries. Env `GJ_AGENT_LEAD_MODEL` |
| `agent.lead.api_key_env` | string | `agent.api_key_env` | Env var holding the lead provider's key; required when `agent.lead.provider` differs from `agent.provider`. Env `GJ_AGENT_LEAD_API_KEY_ENV` |
| `agent.lead.base_url` | string | - | Lead provider base URL. Env `GJ_AGENT_LEAD_BASE_URL` |
| `agent.lead.reasoning` | string | `agent.reasoning` | Lead thinking effort. Env `GJ_AGENT_LEAD_REASONING` |

DeepORG sets the lead's own limits. A turn makes up to 6 model calls and asks up to 8 questions, 4 at a time, within five minutes, or within `agent.timeout_seconds` when that is longer.

What a provider actually does with a temperature varies more than the key
suggests: some adaptive models never receive it, some manage sampling
server-side, some clamp low values upward, and some drop it when a thinking
effort is set. Run provenance records what the server resolved rather than what
reached the wire, which is what identity needs. The per-provider specifics are
kept in one place, at
[Training a policy](https://deeporg.io/environment/training/).

`GJ_AGENT_SERVICE_TIER` overrides `agent.service_tier` for environment-only
deployments.

There are no per-request agent modes. The server-side agent's internal runtime
always includes discovery, validation, and guarded GraphQL execution, and it
authors every query itself: its catalog leaves saved queries out. `agent.read_only: true` is
the operator kill-switch that rejects mutations before execution. Otherwise
the agent always runs as the caller, so core roles, row-level security,
source/table `read_only`, and protocol evidence gates decide what can run. The
`mcp.allow_raw_queries` setting cannot expose a query tool on MCP.

Set the provider key in Setup or name a provider environment variable through `agent.api_key_env`. Missing credentials block model execution.

`agent.rate_limit` governs outbound model traffic and is separate from the
top-level `rate_limiter`, which protects inbound GraphJin HTTP requests. Limits
are shared by REST, MCP, watch flows, and other Ax calls that
use the configured `agent` provider inside one GraphJin process. In a
multi-replica deployment, divide the provider allowance across replicas.
The matching environment overrides are
`GJ_AGENT_RATE_LIMIT_REQUESTS_PER_MINUTE` and
`GJ_AGENT_RATE_LIMIT_TOKENS_PER_MINUTE`.
Requests wait for rolling-window capacity and remain bounded by
`agent.timeout_seconds`.

### Changing the key or provider without a restart

The client reads its configured key for each request. Use Setup to store a new model key. A runtime `gj_config` patch that names an environment variable must use one ending in `_API_KEY`. `GET /api/v1/agent/status` reports whether credentials are configured.

Token limiting is feedback-based: GraphJin charges normalized token usage
reported by each completed provider call, then gates later calls. Ax does not
expose the pending prompt or a provider-neutral token estimate to the limiter,
so concurrent in-flight calls can temporarily exceed the configured token
ceiling. Set `tokens_per_minute` below the provider's hard quota to leave
appropriate headroom. Calls without provider usage metadata are not assigned a
guessed token charge. Semantic catalog embeddings use their separate
`catalog_search.semantic` provider configuration and are not charged here.

Requests may include `task_id`, the retained ID of an active (`open` or
`verifying`) `gj_task`. GraphJin
loads that owner's declared goal and recent trail into the untrusted `history`
the lead agent reads (such a request runs the lead), then appends one
`agent_run` entry after the run. The ID is only a
correlation label: it never grants access and never satisfies a discovery or
mutation evidence guard.

---

## Agent Environment Configuration

`deeporg env serve` is configured by flags and environment variables only,
never by the database settings — it serves a project rather than being part of one,
so there is no YAML key table here.

Every flag has one `GJ_ENV_` variable. Two rules matter more than the list: **a
flag wins when it is passed**, and **a `GJ_ENV_` variable the server does not
read is a startup error** rather than a silent default. A typo in an
orchestrator's manifest is otherwise indistinguishable from a default, and the
server comes up serving something nobody asked for.

| Variable | Flag |
|----------|------|
| `GJ_ENV_PATH` | `--path` |
| `GJ_ENV_WORK_DIR` | `--work-dir` |
| `GJ_ENV_SUITE` | `--suite` (`public` selects the embedded suite; a comma-separated list serves several as one) |
| `GJ_ENV_SPLIT` | `--split` (`auto[:ratio]` derives one) |
| `GJ_ENV_SIDE` | `--side` |
| `GJ_ENV_POOL` | `--pool` |
| `GJ_ENV_LISTEN` | `--listen` |
| `GJ_ENV_FREEZE_TIME` | `--freeze-time` |
| `GJ_ENV_DATA_ANCHOR` | `--data-anchor` |
| `GJ_ENV_REWARD_PROFILE` | `--reward-profile` |
| `GJ_ENV_ALLOW_CATALOG_DRIFT` | `--allow-catalog-drift` |
| `GJ_ENV_STEP`, `GJ_ENV_STEP_TIMEOUT` | `--step`, `--step-timeout` |
| `GJ_ENV_EXTERNAL`, `GJ_ENV_EXTERNAL_TIMEOUT` | `--external`, `--external-timeout` |
| `GJ_ENV_ADVERTISE_URL` | `--advertise-url` |

### Support and generator models

An agent run is three model calls with different jobs. `GJ_SUPPORT_*`
(`PROVIDER`, `MODEL`, `BASE_URL`, `API_KEY_ENV`, `REASONING`) puts a different
model in front of the distiller and responder stages while the model under
evaluation serves the executor. `GJ_GENERATOR_*` (same five) selects the model
that authors tasks.

The two families differ deliberately in one way. `GJ_GENERATOR_*` falls back to
`GJ_AGENT_*`, because authoring with the configured model is a reasonable
default when only one is set. `GJ_SUPPORT_*` does **not** fall back: doing so
would serve the support stages with the very model being evaluated, which is
what the separation exists to prevent.

Full reference:
[CLI and variables](https://deeporg.io/environment/cli-reference/).

## Task Configuration

Tasks are explicit, owner-scoped declared goals with a provenance-labeled trail.
They use the artifact SQL store and are exposed as `gj_task` and
`gj_task_entry`. DeepORG enables tasks whenever
artifacts are enabled.

```yaml
tasks:
  enabled: true
  max_per_owner: 20
  max_entries_per_task: 500
  entry_retention_hours: 168
  snapshot_max_bytes: 32768
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `tasks.enabled` | boolean | artifact setting | Enable `gj_task`, `gj_task_entry`, agent warm-start/journaling, and optional watch linkage |
| `tasks.max_per_owner` | integer | `20` | Maximum active (`open` or `verifying`) tasks per owner; closed tasks do not count |
| `tasks.max_entries_per_task` | integer | `500` | Maximum retained trail entries per task; oldest entries are pruned on append |
| `tasks.entry_retention_hours` | integer | `168` | Trail retention window in hours, enforced on append and in the nanoDB projection |
| `tasks.snapshot_max_bytes` | integer | `32768` | Byte cap applied before and after JSON normalization to task `snapshot_json`, task `verify_json`, and entry `detail_json` |

Create tasks explicitly; GraphJin never infers a task from a session or tool
call. Caller journal entries accept only `task_id`, `body`, and optional
`detail_json`; provenance fields are server-managed. Closing preserves the
trail and is preferred to deleting it. Deleting a task removes its entries and
clears `task_id` from linked watches.

For a verified close, `verify_json` names a saved query plus a typed expectation
and may include one bounded, delayed `recheck`. Verification reads the source
directly under the stored owner's current permissions. The window clamps to
1 minute through 30 days, and the durable sweep runs every 30 seconds. A
passing check closes the task. A failing check leaves it open and records a
server-managed `verification` trail entry. Inline GraphQL and JavaScript
conditions are not accepted.

---

## Thread and Memory Configuration

Threads keep agent conversations in the control-plane store, so any replica can
continue, resume or cancel them. Each turn is a run: the user message, the
streamed run events and the answer are written as they happen, and only one
run is active per thread. DeepORG enables threads and
memory whenever artifacts are enabled.

```yaml
threads:
  enabled: true
  history_turns: 12
  run_lease_seconds: 30
  max_per_owner: 500
  response_max_bytes: 262144
  disable_execution_audit: false
  no_disclosure: []

memory:
  enabled: true
  recall_limit: 5
  max_per_owner: 200
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `threads.enabled` | boolean | artifact setting | Enable persistent threads, `thread_id` on `POST /api/v1/agent` and `ask_graphjin_agent`, the `gj_thread`, `gj_thread_message` and `gj_thread_run` roots, and the run endpoints |
| `threads.history_turns` | integer | `12` | Prior messages loaded from the thread into each run; the thread's history replaces any `history` the caller sends |
| `threads.run_lease_seconds` | integer | `30` | How long a run stays claimed after its last heartbeat. Expiry makes a durable chat eligible for takeover. |
| `threads.max_per_owner` | integer | `500` | Maximum open threads per owner; archived threads do not count |
| `threads.response_max_bytes` | integer | `262144` | Cap on the agent response stored with each answer; larger responses drop `data` and `trace` |
| `threads.disable_execution_audit` | boolean | `false` | Set to `true` to skip [source usage collection](docs/proposals/thread-execution-audit.md) for new runs. By default each run saves up to 32 KiB of execution metadata without query text, variable values or results. Runs without complete audits cannot be included in [shared threads](docs/proposals/shared-thread-access.md). |
| `threads.no_disclosure` | string list | `[]` | Prevent a creator from approving restricted text or summaries for any selected range that uses a listed source or table. For example, `["payroll", "sales.commissions"]` protects all payroll data and the commissions table in every schema of sales. Use the canonical source and table names. `["*"]` disables all exceptions. Recipients with the required data access can still read normally shared replies. |
| `memory.enabled` | boolean | artifact setting | Enable memory artifacts and the lead's recall and `remember` |
| `memory.recall_limit` | integer | `5` | Memories recalled into a run (also capped at 2 KB in total) |
| `memory.max_per_owner` | integer | `200` | Maximum memories per owner |
| `memory.metric_teams` | string list | `[]` | Eligible verified groups for metric suggestions. Empty allows all verified groups. Names match exactly. |
| `memory.metric_publishers` | list of team and group pairs | `[]` | Grants publishing authority to people in both the business team and its publisher group. No one can publish until you configure a grant. |
| `memory.organization_metrics` | list of names and teams | `[]` | Opt in to organization defaults for metrics that require agreement across two or more teams. |
| `memory.metric_suggestion_threshold` | integer | `3` | Minimum distinct contributors per team and calculation. The minimum configurable threshold is 2. |

Set `identity.group_claims` to the claims your identity
provider uses for teams (default `[groups]`). For example, with
`group_claims: [departments]` and `metric_teams: [Finance, Sales]`, a verified
`departments: [Finance, Engineering]` claim gives access to Finance suggestions.
Roles, local accounts without groups and client-supplied team names do not
confer membership. If any source or system root uses account-scoped access,
team suggestions require a nonempty account claim. Each person must
explicitly contribute each calculation.
See [team suggestions](AGENTIC.md#team-suggestions) for the API and withdrawal rules.

For example, allow members of Finance who are also in Accountants to
review and publish Finance defaults. Use exact names from your identity
provider. A publisher group is excluded from automatic team discovery
unless you explicitly include it in `metric_teams`.

```yaml
identity:
  group_claims: [departments]
memory:
  enabled: true
  metric_teams: [Finance, Sales]
  metric_suggestion_threshold: 3
  metric_publishers:
    - team: Finance
      group: Accountants
    - team: Sales
      group: Sales leads
```

Each grant requires distinct, nonempty names. An admin role alone carries
no publishing permission. The same authorized person can endorse and
publish. Read-only mode and a lock on memory writes prevent both actions.
Removing a grant takes away publishing authority. Existing defaults stay
live until a publisher replaces or removes them. See
[team defaults](AGENTIC.md#team-defaults) for selection and rollback.

#### Review destinations

Enable private web threads, the lead agent and a writable artifact store.
Set `review_routes` at the top level of the server configuration. The
default is an empty list. Existing approvals, metric endorsements and
watch reviews can appear in Inbox without any routes.

```yaml
identity:
  group_claims: [departments]
review_routes:
  - name: Support
    group: Support leads
    requester_group: Operations
    subjects: [ticket escalation, response deadlines]
    workflows: [sla_breach_check]
  - name: Finance
    group: Finance leads
    subjects: [monthly recurring revenue, invoice collections]
```

Use a unique destination name and the exact verified group name. Here,
members of Operations can ask Support and anyone else in Support leads
can answer. Omit `requester_group` to let any eligible signed-in user ask.
Admin status alone grants no group membership. Only verified claims count.
The `gj_review` system root controls access to the shared view. Each
underlying operation still checks its own permissions. See the
[review API](AGENTIC.md#human-review-in-chat-and-inbox).

### Decision memory and publishing

Decision sharing is off by default. To enable it for a destination, set
`rule_team` to a verified business team and configure the existing
memory and publisher settings. Merge these entries with your other routes.

```yaml
identity:
  group_claims: [departments]
memory:
  enabled: true
  metric_teams: [Finance]
  metric_suggestion_threshold: 3
  metric_publishers:
    - team: Finance
      group: Accountants
review_routes:
  - name: Finance
    group: Finance leads
    rule_team: Finance
```

The requester needs Finance membership and permission to ask this route.
They must opt in separately for each completed decision. Reviewing a
proposal requires Finance, Finance leads and Accountants membership in the
same account. Only Finance members who review that route see published
guidance. A published calculation follows normal team definition access.
Keep the route's reviewer group distinct from the business team if you
want a smaller group to handle incoming requests. The same expert can
endorse and publish in separate steps.

The threshold counts different requesters (default three, minimum two).
Changing the route, audience or team invalidates the old sharing token.
Contributions are snapshots of permission at sharing time. Membership is
checked when sharing, reading guidance or acting as an expert. Removing a
person from a group does not rewrite earlier decisions. See
[decision memory](AGENTIC.md#decision-memory-and-team-rules) for withdrawal,
the review API and limits on automatic calculations.

### Organization defaults

Name each metric and the teams that must agree. Keep memory, threads,
artifacts and the review inbox enabled. The example uses verified
`groups` claims. Merge the entries into your existing settings.

```yaml
identity:
  group_claims: [groups]
memory:
  enabled: true
  metric_teams: [Finance, Sales]
  metric_publishers:
    - team: Finance
      group: Accountants
    - team: Sales
      group: Sales leads
  organization_metrics:
    - name: MRR
      teams: [Finance, Sales]
```

Each named team must be eligible for metrics and have a publishing
grant. Use distinct team names and unambiguous metric names, including
initials. Omit `organization_metrics` to keep team definitions separate.
The [SaaS demo](cmd/demo_fixtures.go) includes this policy.

The list defines who must agree and lets those teams' publishers see
one another's participation. It does not set a formula. A Finance
representative needs Finance and Accountants membership. A different
Sales representative needs Sales and Sales leads. They need permission
to read the calculation, update memory and use `gj_review`. Each team
publishes the same named metric and endorses the common calculation.
An explicit publication makes it available to users with data access
in that account and namespace, including users outside those teams.

A change to the participating teams, publisher groups or published team
revisions prevents an old agreement from applying to the new setup.
Withdraw a default in Memory to clear its endorsements permanently.
See [the review process](AGENTIC.md#cross-team-consensus-and-organization-defaults)
for precedence, revalidation and withdrawal.

### Published calculations on work

With memory, threads, artifacts and notifications enabled, an owner can
[link one published calculation to a task or recurring agent delivery](AGENTIC.md#published-definitions-for-tasks-and-routines).
Use the existing published team or organization definitions. The owner
needs read and update access to `gj_review` and the corresponding `gj_task`
or `gj_watch`, with agent read-only mode off. The calculation needs read
access to its data, artifacts, threads and messages. No new model,
scheduler or configuration flag is required.

The private `work_metrics` table in the artifact store holds the choice
and check state. Link routines in the server's default namespace because
the scheduler has no request route. Scheduled runs use the watch's
owner or delegated service role. An explicit routine link to a team formula survives loss of external
group membership because scheduled jobs have no live group claims. Remove
the link or withdraw the publication if access to the formula must end.
A change to the calculation needs a fresh check and confirmation.

### Permission workflows and usage reviews

Team reports, private report sections and one-use bot checks are available by default. Each grant still requires authorization and confirmation. The following settings show the defaults. You can omit the entire block.

```yaml
permission_workflows:
  team_reports: true
  report_sections: true
  bot_checks: true
access_usage_days: 30
```

Set an individual workflow to `false` to stop issuance and use, including use of existing grants. Revocation and audit history remain available. A recorded withdrawal requires a fresh grant even if you turn the workflow back on.

Standing access reviews keep daily observations for 30 UTC days by default. Set `access_usage_days` to 1–365 to change retention or `0` to disable collection. Old rows are pruned on the next observation in the account. Disabling recording hides prior usage and leaves the permission audit history intact.

These defaults apply when loading existing settings too. Explicit overrides remain in effect. Embedders constructing a Go `serv.Config` directly keep the literal values they supply. Use `serv.NewConfig` for installation defaults.

See [group reports, private sections and bounded bot checks](docs/IDENTITY.md#group-reports-private-sections-and-bounded-bot-checks) for the available controls and account-scoped API.

### Optional Ax decision models

The catalog, document editor, review assistant and Permissions Agent share the Ax deployment profile under `agent.selection`. Each has its own switch. AxGen handles typed evidence, scores and refusals. Choose a profile that supports the decision fields you need. The provider and model below are an example. They are never inferred from the lead or a key found on disk.

```yaml
agent:
  selection:
    provider: typesafe
    model: jev-latest
    api_key_env: TYPESAFE_API_KEY
    startup_budget_ms: 2000
```

The Permissions Agent uses a selection profile automatically when `provider`, `model` and `api_key_env` are all configured under `agent.selection`. This also applies to existing profiles used for documents, reviews or catalog discovery. Set `agent.selection.permissions: false` or `GJ_AGENT_SELECTION_PERMISSIONS=false` to keep permission questions on the lead. Each other selection switch remains independent.

The private **Accounts and access** panel can send eligible single-message questions and a proposed lookup description to this model. The description uses names from the question. The selector receives no tool access, account directory, report contents, prior conversation or answers. The question itself may include personal information. Use a provider approved for that data.

The service can match editable fields, recorded usage, bot memory settings, viewing an existing private report and displaying pending access requests. A positive match only selects a lookup. The server rechecks its scope and obtains the result from the same account handlers. Opening a private result or acting on a request still requires a click. Corrections, ambiguous requests, incomplete evidence, refusal and timeout use the normal Permissions Agent. The model never sets a permission, target, duration or use count. Ordinary chat stays on the lead.

For local tests, set the profile variables explicitly in the shell. The live scripts can read the named key from the environment or the repository's `.env` file.

```sh
export GJ_AGENT_SELECTION_PROVIDER=typesafe
export GJ_AGENT_SELECTION_MODEL=jev-latest
export GJ_AGENT_SELECTION_API_KEY_ENV=TYPESAFE_API_KEY
scripts/agent-permissions-eval.sh --compare
```

The corresponding switches for documents, reviews and catalog discovery are `GJ_AGENT_SELECTION_DOCUMENTS`, `GJ_AGENT_SELECTION_REVIEWS` and `GJ_AGENT_SELECTION_ENABLED`.

### Blueprint matching

In [recurring Blueprint drafts](serv/blueprints/README.md#draft-a-recurring-blueprint-and-policy-together), exact names and manual choices work without a selection model. With `agent.selection.enabled`, the configured decision model can also compare the request to candidate names. Mode `catalog` covers published counts, `skills` covers eligible bot and skill pairs, and `both` covers both groups. The service sends no record samples, formulas, bot instructions or skill contents from the directory. The request itself goes to the model, so keep private data out of the request.

Selection uses the existing startup time and context limits and accepts up to 64 candidates across unresolved choices. If selection is unavailable, uncertain or exceeds those limits, the owner can narrow the choices. The drafting model still prepares the monitor and policy together for review.

Drafting a new skill for a recurring Blueprint uses the same lead model and requires no additional configuration. The owner can request it directly even when selection is disabled. The trial uses a separate call with the proposed skill text and synthetic counts. It has no tools and receives no live readings or directory entries. The draft and trial both use the existing model budget and usage tracking when enabled.

Shared bot requests use the existing Inbox, Skills and bot publishing permissions. A bot must have an active owner and an audience within this account. Read-only bots and bots running as a service identity are ineligible. The bot owner approves the skill and a publisher confirms publication if the owner lacks that permission.

When someone requests a skill improvement, the lead tests the selected instructions against the proposed recurring monitor and action policy. If a check fails, a separate call receives the current instructions, validated rules and failed examples. A fresh trial checks the revision. Each call uses the same usage tracking and budget. No new model configuration is required. The skill owner approves any revision in Inbox. Shared skills retain their audience and publishing rules.

After a scheduled count breaches its threshold, the [Blueprint Agent](serv/blueprints/README.md#draft-a-recurring-blueprint-and-policy-together) can check the assigned skill in the background. It uses the configured lead and review queue. No selection model or extra switch is required. The check covers alerts, single-record approvals and reusable policies with reviewed or automatic changes. Policy trials use whole hours and allow less than one minute of elapsed setup time. Automatic trials check the current installation rule, any required owner notice and the fallback to approval. Single-record trials validate the case’s existing reservation without including the target or transition values in the model input. Tests cannot spend permission uses or approve changes. Skill publication still requires the owner’s approval and preserves running assignments. A successful check costs one trial. A correction adds one drafting call and one independent trial. Calls count against the watch and owner budgets when enabled. The queue allows one retry for an interrupted or unavailable model and defers a blocked budget for a day. The same assignment and monitor pin cannot generate repeated suggestions on later breaches.

### Task and routine reviews

For task reviews, enable `tasks.enabled` and allow the owner to read
`gj_task` and `gj_task_entry`. For recurring routines, enable
`watches.enabled` and allow
the owner to read `gj_watch`. The same routes and decision model apply.
A background run has no fresh group claims, so it can draft only against
destinations without `requester_group`. In the example above it can
suggest Finance. When the owner opens the draft, their signed-in groups
determine the destinations they can choose. Only an explicit send shares it.

Routines can ask in the owner's private watch or web thread. An admin's
routine running as the service can also ask in its saved agent's home
thread. One-time follow-ups are excluded. A held change still goes
through its own approval process.
Repeated events wait on the same question while monitoring continues.
[Task and routine reviews](AGENTIC.md#reviews-for-tasks-and-recurring-routines)
describes the lifecycle.

List up to 12 distinct `subjects` of up to 120 bytes and 12 `workflows`
per route. Subjects are visible to eligible requesters. A workflow
contributes its name only if the requester has workflow read access and
the workflow appears in their catalog. A route matching a metric team
by name can use published definitions visible to that requester. These
settings explain recommendations. The group checks still decide access.

To use a separate Ax decision model for review questions, set these
fields under the existing `agent` block. To use the model for reviews alone,
include `permissions: false` under `selection`.

```yaml
agent:
  selection:
    reviews: true
    provider: typesafe
    model: jev-latest
    api_key_env: TYPESAFE_API_KEY
    startup_budget_ms: 2000
```

`agent.selection.reviews` defaults to false and works independently of
`agent.selection.enabled`, which controls catalog and skill discovery.
Set `GJ_AGENT_SELECTION_REVIEWS=true` for the equivalent environment
override. Supply the provider and the name of its key variable explicitly.
The decision provider receives a draft question and eligible subject,
workflow or metric labels for routing. Matching notes sends the shared
question, choices and the private note to that provider. It receives no
group IDs, previous answers or conversation history from the router.
An unavailable selector leaves the choice to the person. With review
selection off, drafts use deterministic matches and explicit requests
for suggestions can use the lead model. Saved rankings and explicit
sums by status use the database directly. The read-only data worker
handles open-ended questions under the reviewer’s identity.

A destination can optionally offer a fixed ranking question. The SaaS Ops
[agentic config](cmd/demo_fixtures.go) pairs it with
[ticket_sla_context](examples/saas-ops/queries/ticket_sla_context.graphql).
For example, add this block to the route above.

```yaml
    ranking:
      question: "How should we rank the 20 open tickets with the earliest deadlines?"
      saved_query: ticket_sla_context
      root: support_tickets
      columns: [id, subject, severity, sla_due_at]
      choices:
        - label: Severity first
          field: severity
          priority: [critical, urgent, high, normal, low]
        - label: Deadline first
          field: sla_due_at
```

Use a deployed, parameter-free saved read returning at most 16,000 bytes.
The selected root must be an ordered list of at most 100 rows. Only the
listed columns reach the thread. Each choice names a nonempty
string field. An explicit priority list ranks categories in the given order.
Without a list, ascending string order works for consistent UTC timestamps.
Ties keep the saved query's order. A changed query or rule, a missing
field or an unknown category stops the ranking. The requester must opt in
before sending and cannot redirect a fixed question.

#### Background review access

Owners can opt in separately for each sent question. Local accounts
use the current account store. DeepORG checks the account directly
before running and drops the grant if the account was disabled, removed,
reset or assigned a different role. Local background reads use the
selected account membership.

For an external identity provider, the operator can supply an explicit
binding at the top level of the server configuration.

```yaml
review_delegations:
  - user_id: "47"
    account_id: "3"
    role: analyst
    namespace: "sales"
```

On a server with the account switcher, use the DeepORG `user_id` and the
account's `id` from `GET /api/v1/accounts`. The server checks the original
membership again before resuming a review.

The signed-in owner's user ID, account, role and server namespace must
match exactly. An omitted account or namespace means the empty value.
Wildcards and duplicate bindings for the same user, account and namespace
are invalid. Use a configured role. This binding is the server's offline
authority. DeepORG cannot check an external directory while the owner is
away. Remove the binding on every replica when access ends. A change at
the identity provider alone cannot revoke it. No token or group list is
saved. A destination requiring `requester_group` needs a live session.

Service access also requires `agent.service_identity` and an admin-owned
routine that already ran under a saved agent marked `runs_as: service`.
The same agent, instructions, service ID and role must remain available
in the same account. The original owner must still qualify as an admin.
A revoked grant leaves the answer in Inbox for the owner. See the
[review actions](AGENTIC.md#continue-a-review-while-the-owner-is-away).

#### Workflow checkpoints

A [workflow checkpoint](AGENTIC.md#workflow-checkpoints) uses the existing
`review_routes`, thread store and workflow execution permissions. Deploy
both files under the configured workflows path. The team in the directive
must match a route name. Its requester group, when present, must be
verifiable for the owner. The owner also needs permission to create a
thread and read and update `gj_review`. Personal workflow overrides cannot
stand in for a deployed step.

An approved watch action pins both files. Review it again after either
file changes. A checkpoint can use one optional owner delegation, subject
to the same background access checks as other reviews. It never borrows
the reviewer's access. Plan for the private `workflow_receipts` store
to retain a small record per attempted step even after thread deletion.
The record contains digests, timestamps and status. It holds no input,
answer text or output rows.

#### Thread API

Threads are GraphQL roots, owner-scoped (admins may read any thread), so a
GUI lists and manages conversations through `/api/v1/graphql`:

| Root | Rows | Writes |
|------|------|--------|
| `gj_thread` | The caller's threads: `id title profile status channel active_run_id unread last_message_at last_seen_at created_at updated_at` | `insert: { title, profile }`; `update` of `title`, `profile`, `status` (`open` or `archived`) or `last_seen_at` (any value marks the thread read now); `delete: true` removes it with its messages and runs |
| `gj_thread_message` | A thread's messages: `id thread_id seq role content status run_id response created_at` | Read-only: messages are written by turns |
| `gj_thread_run` | A thread's runs: `id thread_id status tokens_in tokens_out llm_calls used_skills used_memories error created_at finished_at` | Read-only |

These roots have no nested relationships; filter messages and runs with
`where: { thread_id: { eq: $id } }`. They are served live rather than from the
system NanoDB mirror, so query them in their own request, not alongside
`gj_artifacts` or other mirrored roots. A turn starts at `POST /api/v1/agent` (or
`ask_graphjin_agent`) with a `thread_id`; two REST actions follow a running turn:

| Method and path | Purpose |
|-----------------|---------|
| `GET /api/v1/agent/runs/{id}/events` | Replay and follow a run as SSE (`Last-Event-ID` or `?after=N`) |
| `POST /api/v1/agent/runs/{id}/cancel` | Cancel a run, whichever replica executes it |

```graphql
query { gj_thread(where: { status: { eq: "open" } }, order_by: { last_message_at: desc }) { id title unread } }
mutation { gj_thread(where: { id: { eq: "th_..." } }, update: { title: "Churn review" }) { id title } }
```

A saved thread turn keeps going when its browser disconnects. With [task delivery](#background-task-delivery) enabled, another replica can finish the turn under the same run ID after a server restart. Without task delivery, the lease sweep records the interrupted turn as failed. Each replica needs access to the same writable installation store. A local SQLite file on each instance creates separate installations. DeepORG creates and migrates its own control-plane tables
(artifacts, watches, tasks, threads) each time it starts, so its database user
needs permission to create tables in the store schema.

Memories are `memory` artifacts. A new memory is personal (`tier: observed`);
publishing it (`tier: approved`) shares it with the owner's account, and
editing a team memory makes it personal again. Each lead turn starts with the
caller's most relevant personal and team memories, can recall more as it
works, and saves new ones with its `remember` tool, a `gj_artifacts` insert
made as the caller. Memories are standing preferences, never evidence. Recall
ranks with the `catalog_search.semantic` embedder when that is enabled and
falls back to shared-word matching otherwise.

Skills are `skill` artifacts: a `name` (unique per owner, at most 64 bytes), a
one-line `description` (at most 200 bytes) that says when to use it, and the
instructions as `content` (at most 8 KB). They follow the memory tiers. The lead
sees each visible skill's name and description, loads a skill's instructions
when a request matches, and records the skills it used on the run
(`gj_thread_run.used_skills`).

```graphql
mutation {
  gj_artifacts(insert: { kind: "skill", name: "churn review", description: "How we report churn",
    content: "Report churn as a count and the MRR lost over the last 30 days." }) { id tier }
}
query { gj_artifacts(where: { kind: { eq: "skill" } }) { id name description content tier owner_ref } }
```

Rows carry `owner_ref`; the console bootstrap's `identity.user_ref` is the
caller's own, so a GUI can tell its rows from ones teammates shared.

Thread rows report `unread: true` when an assistant message landed after the
owner last looked; the owner's own messages and an update of `last_seen_at`
mark it read.

Agents are `agent_profile` artifacts: a `name`, standing instructions as
`content` (at most 2 KB) and an optional `icon`, enabled with threads; create,
edit, share and delete them through `gj_artifacts`. They follow the
memory tiers: a new agent is personal, `tier: approved` shares it with the
owner's account, and changing a shared agent's instructions makes it personal
again. Every user gets one home thread per agent they can see, created on
first open. A run on a thread whose `profile` names an agent the caller can
see is given that agent's instructions; they shape focus and presentation and
grant no access.

| Method and path | Purpose |
|-----------------|---------|
| `GET /api/v1/agent/profiles/{id}/thread` | The caller's home thread for the agent, found or created |

---

## Redis Configuration

`redis.url` is optional for a single GraphJin process. In a horizontal
deployment it provides shared response-cache state and coordinates discovery
and semantic-index builders. Redis carries the active schema snapshots, catalog
documents and vectors so each instance can populate an empty local cache.
Treat this endpoint as a store of private metadata. Restrict access to the
installation and allow space for the active bundle and a staged replacement.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `redis.url` | string | - | Redis connection URL |

### Example

```yaml
redis:
  url: redis://localhost:6379/0
```

### Background task delivery

Set `DEEPORG_TASK_QUEUE` to the same installation-specific name on every replica. The built-in dispatcher handles saved chat turns from the console, the HTTP API and the MCP tool `ask_graphjin_agent`, as well as answered human reviews. HTTP and MCP callers identify a saved chat with `thread_id`. All replicas connect to the same writable DeepORG installation database. Use PostgreSQL, MySQL or MariaDB for independent cloud instances. SQLite works for processes sharing a single database file. Independent SQLite files create independent installations. Redis or Valkey carries work references. The installation store keeps the original request, run lease, model decisions, worker results and write receipts.

Each eligible worker can run on a different replica from its lead. The dispatcher also runs scheduled watch ticks, watch deliveries, approval follow-ups, outcome checks, task verification, review recovery, session expiry and receipt cleanup. It uses renewable leases for ongoing watch subscriptions and cache builders. Each replica still handles its own connections, local caches, configuration reloads and change notifications. A live user session that cannot be reconstructed offline keeps its workers on the original instance.

With a remote installation database, chat recovery, scheduled work and discovery require no shared directory. Provide every replica with the same installation secret, model access and source connectivity. Local file sources and uploads refer to files on that instance. Use a shared object store such as S3 or GCS when all replicas need those files. The optional evaluation report viewer reads the CLI's local `eval_state_dir`. Reports are visible only on instances with those files. Set `eval_state_dir: off` to disable that viewer.

After the run lease expires, a replica claims the same run and checks the original account membership, login or background delegation, data permissions and configuration. A completed worker supplies its saved result. An unfinished worker can rebuild its earlier steps and retry an interrupted ordinary table read. If the original permissions cannot be verified offline, the run stops. This includes session-only identity-provider claims. Closing a browser does not require a takeover. The console can reconnect using the original run ID.

DeepORG reserves a step before sending a write. For a single-source SQL mutation through the installation store's connection pool, it saves the tool result in the same transaction as the business change. After a crash, a replacement can return the saved rows, including generated IDs, to the worker and finish the original run.

For a separate writable PostgreSQL, SQLite, MySQL or MariaDB source, DeepORG creates a private receipt table on the first eligible chat mutation if the source credentials allow it. Reads, blocked writes and recovery checks never create a table. PostgreSQL also needs permission to create the `_graphjin` schema if it is missing. MySQL and MariaDB require InnoDB for the affected business tables and the receipt table.

The destination commits the final receipt and the business rows together. The receipt contains an opaque step ID, a digest and a timestamp. The actual result stays in the private installation store. A replacement checks the receipt against the saved step and result before continuing.

When the source permits updates to the proof column, DeepORG first records a random marker. The transaction claims that marker before changing business rows and replaces it with the final digest. A replacement can retry a rolled-back transaction only after locking and verifying its original marker. This check waits for an in-flight commit to finish. With insert-only receipt access, recovery can verify a committed result but may have to stop after an interrupted transaction.

If the database denies creation, DeepORG logs a warning and can still issue the authorized write once. It checks for a usable table on each eligible write and waits a minute between failed setup attempts per replica. If your application user cannot create tables, a database administrator can optionally create the table ahead of time and grant that user `SELECT`, `INSERT`, `UPDATE` and `DELETE` on it. Recovery reads receipts with `SELECT`. Automatic rollback verification needs `UPDATE` on the proof column and cleanup needs `DELETE`. For PostgreSQL, also grant `USAGE` on the schema.

The optional PostgreSQL setup uses this schema.

```sql
CREATE SCHEMA IF NOT EXISTS _graphjin;
CREATE TABLE _graphjin.chat_receipts (
    id VARCHAR(64) PRIMARY KEY,
    proof VARCHAR(64) NOT NULL,
    created_at VARCHAR(40) NOT NULL
);
```

The optional SQLite setup uses this table. On MySQL and MariaDB, add `ENGINE=InnoDB` after the closing parenthesis.

```sql
CREATE TABLE _graphjin_chat_receipts (
    id VARCHAR(64) PRIMARY KEY,
    proof VARCHAR(64) NOT NULL,
    created_at VARCHAR(40) NOT NULL
);
```

DeepORG removes private checkpoints and marks verified destination receipts for cleanup in the transaction that saves the final answer and terminal events. A replica deletes each matching step ID and digest, then acknowledges cleanup in the installation store. Replicas check for unfinished cleanup on startup and periodically. A crash between those two operations is safe. If the destination is unavailable or denies deletion, cleanup retries without running the chat again. Receipts from runs settled before this upgrade have no cleanup record and are left alone. Workflow receipts have a separate lifecycle.

If a receipt is missing or mismatched, the run stops and asks the owner to check the destination. The same rule applies to an interrupted write without transaction support, including an external API call, a multi-source operation or a source without a receipt table. The SQL executor and OpenAPI mutation caller disable automatic retries for these runs. A new user-submitted turn is a new operation.

| Setting | Default | Purpose |
| --- | --- | --- |
| `DEEPORG_TASK_QUEUE` | Disabled | Queue name unique to this installation and service namespace. Use 1–100 letters, digits, dots, underscores or hyphens. |
| `DEEPORG_REDIS_CLUSTER` | `false` | Set to `true` for Redis Cluster or Valkey Cluster. All service Redis clients then route by slot. Use database zero and the provider's discovery endpoint. |
| `DEEPORG_TASK_QUEUE_URL` | `redis.url` | Optional queue connection override. Use `rediss://` for TLS. |
| `DEEPORG_TASK_QUEUE_WORKERS` | `1` | Concurrent deliveries per lane on this replica, from 0 to 64. The dispatcher reserves separate capacity for ordinary jobs, delegates and recurring scans. A value of 0 allows this replica to accept and produce work while other replicas dispatch it. |
| `DEEPORG_TASK_QUEUE_TARGET` | Local execution | Optional HTTPS origin of a DeepORG service. The dispatcher sends signed requests to `/internal/deeporg/tasks` at this origin. |
| `DEEPORG_TASK_QUEUE_HTTP_KEY` | Unset | Shared secret of at least 32 bytes on HTTP dispatchers and receivers. Supplying the key enables the internal receiver. |
| `DEEPORG_TASK_QUEUE_OIDC_AUDIENCE` | Unset | Optional Google ID token audience for the receiver, normally its Cloud Run service URL. The dispatcher identity needs permission to invoke it. |

For example, two replicas of the same installation can both run with `DEEPORG_TASK_QUEUE=production`, `DEEPORG_TASK_QUEUE_WORKERS=2` and the same `redis.url`. This gives four concurrent deliveries per lane. A lead waiting for its delegates leaves the delegate slots available. Enable persistent threads and configure the agent’s model on each replica. Configure instance-based billing and at least one minimum instance for a Cloud Run service that polls in the background. For a separate autoscaling HTTP receiver, point the dispatcher at the receiver and set the receiver's worker count to zero. Dispatcher slots limit the number of in-flight HTTP requests. Backlog in Redis by itself does not wake a service scaled to zero. Set the receiver's request timeout to cover the work. The dispatcher's HTTP timeout is 15 minutes. [Cloud Run billing settings](https://cloud.google.com/run/docs/configuring/billing-settings)

Each lane uses a sorted set of ready and leased jobs in the installation's cluster slot. A regular job lease lasts one minute and renews every 20 seconds. Recurring scans renew a 12-second lease every four seconds and reschedule the same ID after each pass. They continue after repeated interruptions. Append `:delegates` or `:background` to a queue key to inspect those lanes. A replacement worker can claim an expired job. Settlement must present the token of the current, unexpired lease. Redis server time determines eligibility. Slow handlers can still receive overlapping HTTP deliveries after a timeout. Each handler must conditionally claim its durable operation in the installation store and check the caller's current authority. The review handler uses the review version, immutable work owner and existing continuation run ID.

The dispatcher retries network failures, HTTP 408, HTTP 429 and server errors with jitter and honors `Retry-After`. A permanent failure or the eighth unsuccessful delivery enters the dead-letter stream. With queue name `production`, inspect recent failures using `XREVRANGE deeporg:tq:{production}:dead + - COUNT 20`. `ZCARD deeporg:tq:{production}:due` counts scheduled, ready and leased tasks. The dispatcher retains terminal delivery IDs for seven days and approximately 10,000 dead-letter entries. If the installation store still shows that exact version as pending, a scan can restore delivery after a one-minute cooldown. Handlers recheck the version and claim the work in the store. The queue never size-trims active work. Configure enough capacity and a non-evicting policy for coordination keys.

Periodic scans restore expired runs, queued reviews, due watches, pending approvals and checks after missed enqueues or loss of Redis state. A watch delivery that stopped before sending can be reclaimed. An ambiguous external send is marked failed for verification. A new consumer does not automatically repeat it. For a provider change, stop the old dispatchers, switch all replicas to the new endpoint and let the scanner rebuild deliveries. Deployments need a single writable coordination region. Select a provider tier that supports Lua, sorted sets, hashes and streams. Redis authentication currently uses the credentials supplied in the URL. AWS MemoryDB Multi-Region lacks stream and TTL commands required by this configuration. [AWS command support](https://docs.aws.amazon.com/memorydb/latest/devguide/multi-Region.SupportedCommands.html)

A task lease coordinates delivery. To add a handler that changes business data, commit its stable operation ID and result in the transaction that performs the write, or pass that ID to a destination with documented idempotency support. If the destination can commit a write and lose the response without a way to check the outcome, mark the step for reconciliation before trying it again.

---

## Discovery Cache and Semantic Catalog Search

The service keeps validated schema snapshots in memory. With Redis or Valkey,
a new instance can load the active generation from another instance's build.
Without coordination, a fresh process discovers its sources on startup.
Direct users of the `core` Go package keep the existing live-first behavior.

Optional semantic search uses Ax embeddings as a recall layer over the catalog.
It can find business concepts and likely table endpoints, but it never invents
relationships: GraphJin follows only real, caller-visible metadata edges when
adding a join path.

For example, a vector index over articles can find referral ideas similar
to “How can my B2B app get more referrals?” If you only need similar
articles, an index such as SQLite-Vec may be enough. A different question
is “Which three referral campaigns brought in the most paid accounts last
month?” The agent can use the catalog to find campaigns and accounts, then
ask the database to filter by date and payment status, group by campaign,
count accounts and order the counts. Enabling catalog search does not embed
the contents of each article.

```yaml
discovery_cache:
  enabled: true
  path: .graphjin/discovery
  refresh_interval: 5m
  startup_wait: 2m
  retain_generations: 2

catalog_search:
  semantic:
    enabled: false
    provider: openai
    embedding_model: text-embedding-3-small
    api_key_env: OPENAI_API_KEY
    base_url: ""
    dimensions: tiny
```

### Discovery cache options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `discovery_cache.enabled` | boolean | `true` | Enable service-owned cache-first discovery and coordinated refresh. Set `false` for the previous service live-first path. |
| `discovery_cache.path` | string | `.graphjin/discovery` | Logical prefix for schema and semantic generations in memory. |
| `discovery_cache.refresh_interval` | duration | `5m` | Interval between background live-schema checks. |
| `discovery_cache.startup_wait` | duration | `2m` | Maximum cold-start or explicit-refresh wait for a coordinated activation. |
| `discovery_cache.retain_generations` | integer | `2` | Number of activated generations retained in memory per configuration. |

Each discovery generation contains per-source full schema snapshots, optional
DDL, and a manifest with a secret-free config/source fingerprint, source and
catalog revisions, file sizes, and SHA-256 checksums. Data files are written
before the manifest, and an activation receipt is written only after successful
activation. Partial, corrupt, or incompatible generations are ignored.

When a valid generation is available, DeepORG can use it while a
background refresh checks the live sources. If source revisions are unchanged,
no new generation is activated. Explicit schema reloads and schema-affecting
configuration changes use the same generation path and wait for activation.
The running `GraphJin` pointer remains stable while its engine is rebuilt from
the new snapshots.

One process can coordinate discovery and semantic builds locally. With multiple
replicas, set `redis.url` or the task queue connection on each instance. The service
uses `discovery_cache.path` as a key prefix in memory. One builder stages checksummed files in Redis or Valkey in 1 MiB
chunks. Activation checks its lease and publishes the new ID atomically.
Followers validate the generation and load it into their local caches. These
settings do not replicate a user-configured local file source.

When Redis is configured but unavailable:

- A running replica can keep its last validated generation in memory.
- A cold replica without a valid generation fails startup if it cannot
  coordinate discovery.
- A warm replica that cannot validate a new bundle keeps the last valid
  generation. With Redis reachable, a cold replica can acquire the builder
  lease to replace a missing bundle.

### Semantic catalog search options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `catalog_search.semantic.enabled` | boolean | `false` | Enable hybrid lexical and semantic catalog retrieval. |
| `catalog_search.semantic.provider` | string | `openai` | Ax embedding provider name. |
| `catalog_search.semantic.embedding_model` | string | - | Embedding model identifier. Required when semantic search is enabled. |
| `catalog_search.semantic.api_key_env` | string | `OPENAI_API_KEY` | Environment variable containing the embedding provider key. |
| `catalog_search.semantic.base_url` | string | - | Optional provider-compatible endpoint override. |
| `catalog_search.semantic.dimensions` | string | `tiny` | `tiny` (128), `small` (256), `medium` (512), or `default` (provider-native). |

Named dimensions are strict. A response with a different dimension is rejected
and catalog queries fall back to lexical results. Provider, model, base URL,
dimension preset, and semantic document format form the embedding-space
fingerprint. Changing any of them causes a full rebuild; compatible catalog
changes reuse vectors by canonical document hash and embed only added or
changed documents.

The index is deliberately bounded. Each table produces one identity document,
column facets grouped by meaning and chunked at 64 columns, and one real
relationship-neighborhood document. Safe shared catalog concepts can also be
embedded. Caller-owned artifacts, query/workflow bodies, evidence payloads,
configuration values, examples containing values, and secrets remain
lexical-only.

A 1,000-table catalog with 300 columns per table therefore produces roughly
12,000 vectors instead of 300,000. At `tiny`, raw vectors occupy about 6 MB.
Document embedding uses batches of 64 with two concurrent requests. Warm
startup performs no document-embedding calls.

Catalog queries remain lexical-first. Exact identifiers avoid a query
embedding call and stay pinned above fused results. Other queries exact-scan
the compact semantic index, discard low-confidence matches, map hits back to
catalog cards, and optionally add at most two real relationship paths of three
edges or fewer between up to four table endpoints. Original filters,
visibility, ordering, limit, and offset are applied to the combined candidates.
`explain: true` reports lexical, semantic table/facet, or deterministic
relationship-path provenance. `search_rank` is the fused relevance rank;
explicit non-relevance `order_by` sorts the hybrid union by the requested
fields instead.

Query embeddings are never persisted. Each serving replica keeps a 1,024-entry
in-memory LRU for ten minutes. Embedding errors and the two-second query timeout
return lexical results instead of failing `query_catalog`.

See [Discovery Cache And Semantic Search](/configure/discovery-semantic-search/)
for the complete startup matrix, storage layout, safety boundaries, and
operational checklist.

---

## Caching Configuration

GraphJin caches eligible named query results by source. Each cached result is scoped to its operation, arguments, role, and caller identity. Dynamic queries generated by the worker run directly against their sources.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `caching.disable` | boolean | `false` | Disable response caching entirely |
| `caching.ttl` | integer | `3600` | Hard TTL (seconds). Entries past this are dropped. |
| `caching.fresh_ttl` | integer | `300` | Soft TTL (seconds). Entries past this trigger background SWR refresh; set to `0` to disable SWR. |
| `caching.exclude_tables` | []string | - | Tables whose row changes won't invalidate cached queries (and queries touching them are not cached) |
| `caching.mutation_event_sources` | []string | `[]` | Business database sources that record committed writes and replay missed cache invalidations. Requires a Core event journal on each source and a service restart. |

### Backend selection

Caching is enabled by default with an in-memory LRU cache. Configure `redis.url` to switch to Redis for shared cache across instances:

```yaml
redis:
  url: redis://localhost:6379/0
caching:
  ttl: 3600
  fresh_ttl: 300
```

### Stale-while-revalidate semantics

When `fresh_ttl < ttl` and an entry is past `fresh_ttl` but inside `ttl`:

1. The stale response is returned to the caller immediately
2. A background worker re-runs the query under the original role and overwrites the cache entry
3. Concurrent refreshes for the same key are deduplicated via singleflight
4. The worker pool is bounded so a thundering herd of stale hits cannot spawn unbounded goroutines

Set `fresh_ttl: 0` (or equal to `ttl`) to disable SWR — entries are then served fresh until the hard expiry.

### Invalidation

GraphJin mutations invalidate cached results that depend on the tables written. Dependencies include tables used by joins and filters, even when the result is empty or contains only aggregates. Each committed branch of a multi-source mutation invalidates its own dependencies.

To catch up after a cache outage or a write from an independent GraphJin instance, [provision the journal and enable replay](docs/STORE.md#cache-recovery-from-mutation-events) on the participating instances. Core rejects ordinary multi-source mutations involving an event-enabled source. Writes made outside GraphJin still need separate invalidation.

An installation that stores its settings in the database uses the same cache backend for encrypted, reconstructed configuration snapshots. The server reads the current configuration record before looking up the snapshot. Its version and record digest keep CLI changes visible even if the CLI has no cache connection. Version polling continues to read from the database. See [installation store operations](docs/STORE.md#config-revisions-and-polling).

### Example

```yaml
caching:
  disable: false
  ttl: 3600        # 1 hour hard expiry
  fresh_ttl: 300   # 5 minute fresh window; stale-but-valid for the next 55 min
  exclude_tables:
    - audit_logs
    - sessions
```

---

## Uploads Configuration

GraphQL endpoint accepts `multipart/form-data` POSTs per the [graphql-multipart-request-spec](https://github.com/jaydenseric/graphql-multipart-request-spec). See the [File Uploads](FEATURES.md#file-uploads) feature reference for the on-the-wire shape.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `uploads.enabled` | boolean | `false` | Accept multipart/form-data POSTs on `/api/v1/graphql` |
| `uploads.max_size` | integer | `26214400` (25 MB) | Per-request body limit, in bytes |
| `uploads.allowed_mime` | []string | - | When non-empty, restricts content types. Glob-aware (`image/*`, `application/pdf`) |
| `uploads.storage` | string | - | Filesystem table name to stream into. When empty, files are inlined as base64 in the variable. |
| `uploads.storage_key_prefix` | string | - | Prefix for streamed-file keys. `{date}` is substituted with `YYYY/MM/DD` at request time. |

### Two modes

**Inline base64** (`storage` empty) — the multipart file becomes a JSON object inside the variable: `{filename, content_type, size, data}`. Useful for small uploads going into a `bytea` column.

**Streamed to a filesystem table** (`storage: avatars`) — the body is written to the named [filesystem source](#filesystems-configuration) and the variable becomes `{key, content_type, size, url, etag, modified_at}`. Keeps large bodies out of the request/response.

### Example

```yaml
uploads:
  enabled: true
  max_size: 25_000_000
  allowed_mime: ["image/*", "application/pdf"]
  storage: avatars                 # name of a filesystem source/table
  storage_key_prefix: "{date}/"    # → 2026/05/08/<8-byte-hex>.png
```

---

## Filesystems Configuration

Object stores (local directories, S3, GCS) exposed as virtual GraphQL tables. They use the normal read surface (`id`, `where`, `order_by`, `limit`, `offset`, cursor-style page args) over portable object metadata; see the [Filesystem Tables](FEATURES.md#filesystem-tables) feature reference for examples.

Declare each object store as `sources[].kind: file`, then attach the table to that source:

```yaml
sources:
  - name: avatars
    kind: file
    backend: s3
    bucket: app-assets
    prefix: avatars/

tables:
  - name: avatars
    source: avatars
    read_only: true
```

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `name` | string | required | Table name surfaced in GraphQL |
| `backend` | string | required | `local`, `s3`, or `gcs` |
| `bucket` | string | - | S3/GCS bucket (required for those backends) |
| `region` | string | - | S3 region |
| `endpoint` | string | - | S3 endpoint override (MinIO, localstack, R2, etc.) — forces path-style addressing |
| `prefix` | string | - | Prepended to every key (effective root for the table) |
| `root` | string | - | Local filesystem root directory (required for `local`). Relative values resolve against the installation data directory, so `root: files` is the `files/` beside your config file regardless of where the server is started from |
| `presign_ttl` | duration | `15m` | TTL for generated presigned URLs |
| `public_base_url` | string | - | When set, replaces presigned URLs with `<base>/<key>` — useful for CDN fronting |
| `max_list_page_size` | integer | `1000` | Caps `limit:` for list queries |

### Authentication

Each backend uses its platform's standard credential chain — never embedded in GraphJin config:

- **S3**: env vars (`AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`), `~/.aws/credentials`, IRSA on EKS, EC2 IMDS
- **GCS**: Application Default Credentials (`GOOGLE_APPLICATION_CREDENTIALS` env, GCE/GKE metadata server, `gcloud auth application-default login`)
- **Local**: filesystem permissions of the GraphJin process

### Build-tag gating

Slim builds drop SDK weight:

- `-tags no_s3` — excludes the S3 backend (drops AWS SDK from the binary)
- `-tags no_gcs` — excludes the GCS backend (drops Google Cloud SDK from the binary)
- `local` is always built in

Configuring an excluded backend produces a clear startup error.

### Custom backends

Plug in Azure Blob, Cloudflare R2, or anything implementing `fstable.Backend` via `core.OptionSetFilesystemBackend(name, factory)` from your own setup code.

### Examples

```yaml
sources:
  - name: avatars
    kind: file
    backend: s3
    bucket: my-bucket
    prefix: avatars/
    region: us-east-1
    presign_ttl: 15m
    public_base_url: https://cdn.example.com

  - name: invoices
    kind: file
    backend: gcs
    bucket: invoices
    prefix: 2026/

  - name: uploads_local
    kind: file
    backend: local
    root: /var/lib/graphjin/uploads

  # MinIO / localstack via S3-compatible endpoint:
  - name: dev_blob
    kind: file
    backend: s3
    bucket: dev
    region: us-east-1
    endpoint: http://localhost:9000

tables:
  - name: avatars
    source: avatars
    read_only: true

  - name: invoices
    source: invoices
    read_only: true

  - name: uploads_local
    source: uploads_local

  - name: dev_blob
    source: dev_blob
```

---

## Federation Configuration

Register GraphJin as an Apollo Federation v2 subgraph so it composes alongside other services behind Apollo Router / Cosmo / Hive Gateway. See the [Apollo Federation v2](FEATURES.md#apollo-federation-v2) feature reference for the SDL surface.

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `federation.enabled` | boolean | `false` | Emit federation SDL and answer `_service { sdl }` queries |
| `federation.version` | string | `v2.5` | Federation spec version (the value used in the `@link` directive) |
| `federation.keys` | map | - | Per-table override for `@key(fields: ...)`. Auto-derived from primary keys when absent. |
| `federation.shareable` | []string | - | `Type.field` identifiers tagged `@shareable` |
| `federation.inaccessible` | []string | - | `Type.field` identifiers tagged `@inaccessible` |
| `federation.tags` | map | - | `Type.field` → list of `@tag(name:...)` annotations |

When `enabled: true`:

- `_service { sdl }` returns a federation-flavoured SDL covering every non-blocked, primary-keyed table
- `_entities(representations: [_Any!]!)` is recognised but currently returns a clear "not yet implemented" error — composition still succeeds in the gateway
- All other queries flow through the regular pipeline unchanged. Detection is a token-bounded substring scan over the raw query.

### Example

```yaml
federation:
  enabled: true
  version: "v2.5"

  keys:
    users:  ["id"]                   # default — auto-derived
    orders: ["id", "tenant_id"]      # composite key override

  shareable:
    - Tag.name

  inaccessible:
    - Users.encrypted_password
    - Users.reset_password_token

  tags:
    Users.full_name: ["pii"]
    Users.email:     ["pii", "exportable"]
```

---

## Schema Configuration

### Variables

Define variables for use in queries and filters.

```yaml
variables:
  admin_account_id: "5"
  default_status: "active"
  admin_id: "sql:select id from users where admin = true limit 1"
  my_org: "sql:SELECT org_key FROM users WHERE id = $user_id:integer"
```

To list colleagues, compare each user's organization with the signed-in
user's organization. The SQL variable above returns a single value. If the
user is missing, the comparison matches no rows. An `in` list takes scalar
values or a list variable, so a nested query cannot go inside it.

```graphql
query Colleagues {
  users(where: {org_key: {eq: $my_org}}) { id }
}
```

If this filter enforces access, put it in the role's query filters or the
source grant. A client can omit a filter from its own query.

#### Filter by a value supplied at runtime

Write the shape of `where` inline. For this query send
`{"private":true}` as the variables. Passing the entire object as
`where: $where` is unsupported.

```graphql
query Uploads($private: Boolean!) {
  uploads(where: {private: {eq: $private}, deleted_at: {is_null: true}}) {
    id name
  }
}
```

PostgreSQL can compare a date stored as text or inside a JSONB document.
For example, send `{"since":"2025-10-01"}` with this query.

```graphql
query Recent {
  members(where: {joined: {cast: {as: "date", gte: $since}}}) { id }
}
```

For a JSONB key, use `where: {info: {joined: {cast: {as: "date", gte: $since}}}}`.
Use a literal type and one of `eq`, `neq`, `gt`, `gte`, `lt` or `lte`.
Missing keys yield null. An invalid date can raise a PostgreSQL conversion error.

#### Order groups by their total

Select the aggregate you order by. This query produces one row per customer,
starting with the smallest total quantity.

```graphql
query Purchases {
  purchases(order_by: {sum_quantity: asc}) { customer_id sum_quantity }
}
```

#### Supply rows to a mutation

Pass the fields of the row directly as the value of the mutation variable.
For `products(id: 1, update: $data)`, use `{"data":{"name":"Tea"}}`.
An extra `products` object around the fields leaves the update with no
columns to change. A list of rows must contain at least one object. For
SQL inserts supplied as a list variable, the first row determines which
fields the database reads. For bulk updates, every row must have the
same fields, including the primary key. An SQL insert or upsert needs
columns from the row, presets or relationships. MySQL and MariaDB also
accept an inline `insert: {}` to use database defaults.

For a saved mutation, the engine checks every row against the saved example
before it writes. If you add a field, save the mutation again with that
field in the example. Inserts can omit optional columns. Updates and
upserts must include every field in the example. Send an explicit `null`
to clear a nullable column. For a list that compiles to separate writes,
such as a MongoDB batch insert, match the example's row count and the
fields at each position. A single SQL insert can take any nonempty number
of rows with the saved fields. If a saved mutation has no example file,
the engine compiles the saved query against each request's input.

### Header Variables

Map HTTP headers to variables.

```yaml
header_variables:
  remote_ip: "X-Forwarded-For"
  tenant_id: "X-Tenant-ID"
```

### Blocklist

Block specific tables or columns from all queries.

```yaml
blocklist:
  - ar_internal_metadata
  - schema_migrations
  - secret
  - password
  - encrypted
  - token
```

### Tables Configuration

Configure table aliases, relationships, and column metadata.

| Option | Type | Description |
|--------|------|-------------|
| `name` | string | Virtual table name (used in queries) |
| `table` | string | Actual database table name |
| `schema` | string | Database schema |
| `type` | string | Table type: `polymorphic`, `jsonb` |
| `database` | string | Database name (for multi-db) |
| `blocklist` | []string | Columns to block for this table |
| `order_by` | map | Named order-by presets |
| `columns` | []Column | Column configurations |

#### Column Configuration

| Option | Type | Description |
|--------|------|-------------|
| `name` | string | Column name |
| `type` | string | Column type (e.g., `integer`, `text`, `bigint`) |
| `primary` | boolean | Mark as primary key |
| `array` | boolean | Column is an array type |
| `full_text` | boolean | Enable full-text search |
| `related_to` | string | Foreign key relationship (e.g., `users.id`) |
| `merge_on_update` | boolean | Updates merge new keys into the stored jsonb document instead of replacing it (Postgres `jsonb` columns only) |

#### Reuse table rules across schemas

When multiple schemas have a `news` table, use `@schema` to choose one.
An explicit schema must exist and contain the requested table. Limit the
database account's privileges to schemas you intend to expose. Choosing a
schema in a query does not establish the caller's tenant.

```graphql
query News {
  news @schema(name: "north_co") { id users { name } }
}
```

In the Go configuration, use one template for each repeated physical table
and one for each repeated role rule. For example, these entries apply the
same relationship and read filter to every discovered `news` table.

```go
conf.Tables = append(conf.Tables, core.Table{
    Name: "news", Schema: "*",
    Columns: []core.Column{{Name: "user_id", ForeignKey: "*.users.id"}},
})
conf.Roles = append(conf.Roles, core.Role{
    Name: "editor",
    Tables: []core.RoleTable{{
        Name: "news", Schema: "*",
        Query: &core.Query{Filters: []string{"{user_id: {eq: $user_id}}"}},
    }},
})
```

The `*` in `*.users.id` refers to the schema of the current `news` table.
In YAML, quote `schema: "*"` and `related_to: "*.users.id"`. Discovery
reapplies the templates when the schema refreshes. A wildcard cannot overlap
an explicit definition of the same table in the same database or role. Use
[source grants](#source-grants) for permissions.

### Tables Examples

```yaml
tables:
  # Table alias - query "me" maps to "users" table
  - name: me
    table: users

  # Custom order_by presets
  - name: users
    order_by:
      new_users: ["created_at desc", "id asc"]
      by_id: ["id asc"]

  # Column relationships (for arrays without foreign keys)
  - name: products
    columns:
      - name: category_ids
        related_to: categories.id
    order_by:
      price_and_id: ["price desc", "id asc"]

  # Polymorphic table
  - name: subject
    type: polymorphic
    columns:
      - name: subject_id
        related_to: subject_type.id

  # Self-referential relationship
  - name: chats
    columns:
      - name: reply_to_id
        related_to: chats.id

  # JSONB column type
  - name: category_counts
    table: users
    type: jsonb
    columns:
      - name: category_id
        related_to: categories.id
        type: bigint
      - name: count
        type: integer
```

### Functions Configuration

Configure custom database functions.

```yaml
functions:
  - name: calculate_total
    schema: public
    return_type: numeric

  - name: get_user_permissions
    return_type: record
```

### Resolvers Configuration

Configure remote API resolvers to join external data into queries.

```yaml
resolvers:
  - name: payments
    type: remote_api
    table: customers
    column: stripe_id
    json_path: data
    debug: false
    url: http://payments-service/payments/$id
    pass_headers:
      - cookie
      - authorization
    set_headers:
      - name: Host
        value: payments-service
      - name: X-API-Key
        value: example-payments-api-key
```

#### Add a JavaScript field in the service

Put `badge.js` in the `resolvers` directory under your configuration root.
The service compiles the file when it loads the resolver.

```js
function resolve({id}) {
  return {label: "Member " + id}
}
```

```yaml
resolvers:
  - name: badge
    type: javascript
    table: users
    column: id
    script: badge.js
```

Reload the service and try `{ users(id: 1) { badge { label } } }`. The
resolver receives the configured column value as a string and returns a
JSON value. Each call runs synchronously in a fresh JavaScript runtime with
a one-second deadline. Only install trusted scripts. The runtime has no
Node.js modules, network client or persistent Redis connection.

---

## OpenAPI Integration

GraphJin can query and invoke explicitly enabled operations from any HTTP API that publishes an **OpenAPI 3.0 or 3.1** specification. Drop the spec into `config/specs/`, declare it under an API source, and GET endpoints become query fields while individually opted-in POST/PUT/PATCH/DELETE endpoints become isolated GraphQL mutation roots. OpenAPI 3.1 request schemas are validated with JSON Schema 2020-12 semantics.

The OpenAPI integration is the spec-driven counterpart to `remote_api` (above). Use `remote_api` for ad-hoc URL joins; use OpenAPI when the upstream publishes a spec and you want auth, parameter wiring, and response shape derived automatically.

### Quick Start

### Inline Specs

Provide the complete OpenAPI document as YAML or JSON text in `document`. All specs are loaded from the stored settings.

```yaml
sources:
  - name: forum
    kind: api
    specs:
      discourse:
        base_url: https://forum.example.com
        document: |
          openapi: 3.0.0
          info: { title: Forum, version: "1.0" }
          paths:
            /latest.json:
              get:
                operationId: listLatestTopics
                responses:
                  "200": { description: ok }
```

A document that does not parse fails config validation, so a `gj_config` preview reports it before anything is applied.

### Operation Classification

Every GET in the spec is classified into one of:

| Mode | Path shape | Behaviour |
|---|---|---|
| **Row-join** | `GET /resource/{id}` with a matching `joins:` entry | Exposed as a child field on the parent DB table. The parent column's value populates the path parameter at query time. |
| **Top-level (single)** | `GET /resource/{id}` without a `joins:` entry | Exposed as a top-level GraphQL field. The path parameter becomes a required field argument. |
| **Top-level (list)** | `GET /resources` with optional query filters | Exposed as a top-level GraphQL field. Each query parameter becomes an optional field argument. |
| **Mutation** | POST/PUT/PATCH/DELETE with `expose_mutation: true`, a supported JSON body, and declared 200/201/202/204 success response | Exposed only on the GraphQL mutation root through `call: JSON!`. Runtime capability, access, read-only, and role checks run before network I/O. |
| **Skipped** | Async GET, binary response, mutating verb without explicit opt-in, unsupported request/response shape, single non-trailing GET path param without opt-in, or multi-segment GET path params without `expose_top_level: true` | Reason logged at boot. Nothing is exposed silently. |

#### Text responses

A GET whose `200` response declares no JSON representation, but does declare `text/plain` or `text/html` with a `type: string` schema (or no schema), is classified like any other GET. Version, health, and similar metadata endpoints are the usual case. Its root exposes exactly one field, `value`, which holds the response body unchanged:

```graphql
query { magento_magento_get_version { value } }
# → { "magento_magento_get_version": { "value": "Magento/2.4 (Community)" } }
```

HTML is returned as an opaque string and never parsed or rendered. The call fails closed instead of returning a value when the body is empty, larger than `max_response_bytes`, or not valid UTF-8; when the response `Content-Type` is not one of the declared text types; on any non-2xx status (including a second `401` after the single auth retry); and on timeouts. Redirects are not followed, so a login page cannot come back as the value. A JSON representation always wins when both are declared, `result_path` cannot be set on a text operation, and mutations still require JSON responses.

#### OpenAPI mutations

Mutations require both a source policy and an operation allowlist. API source access defaults are `read: authenticated`, `write: blocked`, and `delete: blocked`; `read_only: true` is an immutable veto for every non-GET call. DELETE additionally requires the separately default-off `api.delete` capability.

```yaml
sources:
  - name: external_api
    kind: api
    read_only: false
    capabilities:
      api.read: true
      api.write: true
      api.delete: false
    access:
      read: authenticated
      write: authenticated
      delete: blocked
    specs:
      example:
        base_url: https://api.example.com
        auth:
          scheme: bearer
          token: example-external-api-token
        max_request_bytes: 65536
        max_response_bytes: 1048576
        operations:
          createResource:
            expose_as: external_create_resource
            expose_mutation: true
            allowed_roles: [operator]
            retry_on_auth_failure: false
```

```graphql
mutation CreateResource($request: JSON!) {
  external_create_resource(call: $request) {
    ok
    status_code
    operation_id
    request_id
    response_json
  }
}
```

The `request` object may contain only `path`, `query`, `headers`, and `body`. Parameter names and body values are validated against the operation schema before any network slot is acquired. Authentication, host, cookie, proxy, forwarding, connection, content length, and content type headers cannot be supplied by the caller. Method, URL, base URL, authentication, and media type always come from the server-side registry.

Successful responses use a stable envelope. Declared object response fields may also be selected directly. A 204 response sets `ok: true`, returns `status_code: 204`, and leaves `response_json` null. OpenAPI calls cannot be mixed with SQL or managed roots, and only one OpenAPI root is allowed per mutation document: an upstream side effect cannot participate in a cross-resource transaction.

Mutation transport errors are never replayed, and mutation callers do not follow HTTP redirects: a `3xx` response is returned as an upstream error instead of allowing a `307`/`308` to replay the body or move the write outside the configured base URL. A 401 refresh/retry is also disabled unless `retry_on_auth_failure: true` is explicitly configured; use that override only when the upstream operation is known to be safely idempotent. A transport failure can be reported as an ambiguous outcome and must not be blindly retried by the caller.

#### Top-level virtual tables

Operations classified as top-level are queryable directly, with no parent DB row required:

```graphql
# Single-record by ID — path param becomes a required arg
query {
  is_get_user_by_id(userId: "u-42") {
    id
    email
    lastSeenAt
  }
}

# Collection — query params become args
query {
  is_audit_logs(actorId: "u-42") {
    id
    action
  }
}

# Mixed — DB tables and OpenAPI virtuals in one query
query {
  users(where: { id: { eq: 1 } }) { id email }
  is_audit_logs(actorId: "u-1") { id action }
}
```

Default GraphQL field name is `<spec_key>_<operation_id_snake>`; override per-operation under `operations:`:

```yaml
sources:
  - name: upstream
    kind: api
    specs:
      is:
        operations:
          listAuditLogs:
            expose_as: audit_logs
```

### Authentication

Configure auth per spec under the `auth:` block. Supply the values directly through protected input. The loader preserves the case of operation IDs and parameter names and does not expand environment variables.

#### Bearer (static; pass-through configuration reserved)

```yaml
auth:
  scheme: bearer
  token: example-api-token
  # Reserved for multi-tenant pass-through once inbound headers are plumbed:
  # token_from_request:
  #   header: X-User-Token
```

Static bearer tokens work today. `token_from_request` is parsed by the auth
provider, but the GraphQL-to-OpenAPI bridge does not yet receive inbound HTTP
headers, so do not rely on pass-through authentication in this release.

#### Basic

```yaml
auth:
  scheme: basic
  username: example-api-user
  password: example-api-pass
```

#### API Key (header or query)

```yaml
auth:
  scheme: api_key
  key_name: X-API-Key
  key_value: example-api-key
  key_in: header   # or "query"
```

#### OAuth2 client_credentials

GraphJin fetches an access token at startup and refreshes it before expiry.

```yaml
auth:
  scheme: oauth2_client_credentials
  token_url: https://auth.example.com/oauth/token
  client_id: example-client-id
  client_secret: example-client-secret
  scopes: [read]
```

#### token_exchange (vendor-specific flows)

For vendors that don't follow OAuth2 — including Salesforce Marketing Cloud Personalization (formerly Interaction Studio) — `token_exchange` lets you describe the request body shape and response field names directly:

```yaml
auth:
  scheme: token_exchange
  token_url: https://auth.example.com/api/token
  request:
    method: POST           # default
    body_format: json      # or "form"
    body:
      apiKeyId: example-api-key-id
      apiKeySecret: example-api-secret
    headers:
      X-Custom-Header: foo
  response:
    token_field: access_token
    expires_field: expires_in
  cache_ttl: 3500s         # override when response omits expires_in
```

### Per-Spec Concurrency

Each spec gets its own concurrency budget, applied collectively across every operation against that spec:

```yaml
sources:
  - name: upstream
    kind: api
    specs:
      interaction_studio:
        concurrency:
          max_concurrent: 8           # in-flight requests cap (default: 8)
          rate_limit_per_second: 50   # token-bucket RPS cap (default: 50)
```

Without these caps, a 1000-row parent select would spawn 1000 parallel requests upstream — a reliable way to get rate-limited.

### Per-Spec Timeout

Every OpenAPI call has an end-to-end timeout. The default is `8s`; override it
per spec when the upstream needs a smaller or larger budget:

```yaml
sources:
  - name: upstream
    kind: api
    specs:
      interaction_studio:
        timeout: 5s
```

The timeout covers authentication, retries, and reading the response body. If
an upstream times out, GraphJin returns that field as `null`, includes a
GraphQL error, and preserves successful sibling roots in `data`.

### Filtering, Ordering, and Paging API Results

OpenAPI list roots and row-join objects support GraphJin's common query
arguments. Declared OpenAPI path/query parameters are still sent upstream;
`where`, `order_by`, `limit`, and `offset` are enforced on the returned JSON:

```graphql
query {
  alerts(
    where: { severity: { eq: "critical" } }
    order_by: { warningCount: desc }
    limit: 10
  ) {
    id
    severity
    warningCount
  }
}
```

Filtering requires object-shaped rows declared by the operation's JSON
response schema. Unsupported operators fail with an explicit GraphQL error;
they are never silently ignored. Cursor pagination and `distinct` are not
supported for API responses; use `limit` and `offset` for paging.

### Operation Overrides

Tweak per-operation presentation:

```yaml
sources:
  - name: upstream
    kind: api
    specs:
      interaction_studio:
        operations:
          listAuditLogs:
            expose_as: audit_logs       # rename auto-derived field
            result_path: data.records   # override auto-detected wrapper path
            disabled: false             # set true to hide an operation entirely
          exportUsers:
            expose_top_level: true      # opt-in classification (see below)
            expose_as: is_users
          createResource:
            expose_mutation: true       # required for every non-GET operation
            expose_as: create_resource
            allowed_roles: [operator]   # required
            retry_on_auth_failure: false
```

#### `expose_top_level`

Operations whose path has a single non-trailing path parameter — for example `GET /api/dataset/{datasetId}/users.json` — are skipped by default because the semantics ("nested resource" vs "list scoped by an arg") aren't safe to auto-infer. Set `expose_top_level: true` to opt the operation in:

- The path parameter becomes a required GraphQL field argument.
- Mode is chosen from the response shape (array → list, object → single record).
- Result-path stripping and field filtering work exactly as for auto-classified top-level ops.

```graphql
{ is_users(datasetId: "abc", pageSize: "200") { items { id email } } }
```

`expose_top_level` does not opt in mutating operations or GET operations skipped for async or non-JSON response shapes. Use `expose_mutation` only for non-GET operations.

### Result Path Auto-Detection

When the upstream wraps responses in `{data: [...]}`, `{items: [...]}`, `{results: [...]}`, or `{records: [...]}`, GraphJin strips the wrapper automatically. Other shapes need an explicit `result_path:` under `operations:`.

### Naming Defaults

Auto-derived field names use `<spec_key>_<operationId_snake>`:

- Spec key `interaction_studio` + operation `getUserById` → `interaction_studio_get_user_by_id`

Override per-operation via `expose_as:` (under `joins:` for row-joins, under `operations:` for everything else).

### Collision Defence

GraphJin validates synthesised query and mutation roots at boot so an OpenAPI operation cannot silently shadow a real table or another API root.

| Collision | Behaviour |
|---|---|
| `expose_as` matches a real (non-remote) table in the primary schema | **Hard fail at boot.** Error names the operation and the YAML path to fix. |
| Two operations resolve to the same `expose_as` | **Hard fail at boot.** Error names both operations. |
| `expose_as` matches a configured table alias | **Warn.** OpenAPI remote takes precedence; alias still queryable under its other name. |
| `expose_as` matches a user-declared `resolvers:` entry | **Warn.** Registration order decides; review and rename if needed. |

Default `<spec_key>_<operationId_snake>` namespacing makes these rare. Overrides via `expose_as` are the usual cause.

Example error:

```
openapi: operation interaction_studio/exportUsers exposes as "users" which collides with a real table in schema public; set 'expose_as' under openapi.interaction_studio.joins.exportUsers to a unique name
```

### Boot Log Output

GraphJin reports the OpenAPI integration state at startup so you can verify what's loaded before queries arrive:

```
openapi: loaded interaction_studio (5 active, 12 skipped)
openapi: GET /exports/{jobId} — skipped: non-JSON response (application/octet-stream)
openapi: GET /jobs/{jobId}/status — skipped: async pattern (Location header on success response)
openapi: POST /users — skipped: mutating verb requires expose_mutation: true
openapi: GET /api/dataset/{datasetId}/users.json — skipped: path parameter not in trailing position (set expose_top_level: true to opt in)
```

### Limitations

- **JSON request/response contract** — exposed mutations support declared primitive path/query/header parameters, JSON or vendor `+json` request bodies, and concrete 200/201/202/204 success responses. When `application/json` is absent, an operation with multiple competing vendor `+json` request schemas is skipped as ambiguous. Form, multipart, binary, callback, and arbitrary URL calls are not supported.
- **No distributed transaction** — one OpenAPI mutation root executes per GraphQL operation and cannot be mixed with SQL or managed mutation roots.
- **Async/export endpoints** — out of scope. GraphJin is a query engine, not a data-replication system. Job-based or file-download endpoints are skipped at classification.
- **Header pass-through** — multi-tenant header forwarding (`token_from_request`) is wired through the auth provider but the bridge layer to inbound HTTP headers isn't yet plumbed. Use a stored token.
- **Top-level args are scalar literals only** — quote numbers and booleans (`limit: "50"`). Nested object/array args are not supported in v1.

---

## Role-Based Access Control

### Identity and table access

Use `identity.query` to resolve a role from the connected database. The verified login and the selected account determine the caller. Manage account membership in the console. Define access under `sources[].access` and set column or row limits in grants.

```yaml
identity:
  query: "SELECT role FROM user_roles WHERE user_id = $user_id:bigint"
```

### Callers with Several Roles

A token can list several roles, and a GraphQL `identity.query` can match several roles. `identity.role_mode` sets what GraphJin does with them.

```yaml
identity:
  role_claims: [roles]
  role_mode: union   # first (default) or union
```

| Mode | Behaviour |
|------|-----------|
| `first` | GraphJin applies the first role in `roles:` config order that the caller holds. It ignores the other roles. |
| `union` | GraphJin applies every role the caller holds and merges their table rules. |

In `union` mode, GraphJin merges the rules of each table and each operation. The merged rule never allows a row, a column or an operation that no single role allows.

**Reads:**

| Situation | Merged rule |
|-----------|-------------|
| One role allows the read | The rule of that role |
| One role has no filter and allows every column that the other roles allow | The rule of that role |
| All roles allow the same columns | Those columns, with the role filters joined by `or` |
| All roles use the same filter | That filter, with the columns of all roles |
| Other cases | The columns that all roles allow, with the role filters joined by `or`. If no column is shared, GraphJin blocks the read. |

For example, `finance` reads `price` on EMEA rows only, and `sales` reads every row without `price`. A caller with both roles reads every row without `price`, because no single role allows `price` on a non-EMEA row.

**Writes** (insert, update, upsert, delete):

- All roles that allow the write must use the same presets. Otherwise GraphJin blocks the write.
- GraphJin allows only the columns that all these roles allow. It never combines columns from different roles, because one role must allow the whole written row.
- If no column is shared, GraphJin blocks the write.

**Limits and functions:** the merged query limit is the largest limit, or no limit if one role has none. Functions stay disabled if one role disables them.

DeepORG rejects `roles[].tables`. The `union` setting merges the rules that DeepORG generates from `sources[].access`, `sources[].access.grants` and `system.root_access`. For example, a caller with the roles `member` and `admin` keeps the admin access to `gj_security`.

**Rules for `union` mode:**

- A role name must not contain `+`. GraphJin names a merged role by joining role names with `+`, for example `finance+sales`.
- `anon`, `user` and reserved roles (names that start with `__`) never join a merge.
- A SQL or GraphQL `roles_query` returns every role whose `match` rule is true. If the query returns no row, the caller is `anon`. If no rule matches, the caller is `user`.
- An exposed API operation allows the call if any merged role is in `allowed_roles`.

### Source grants

A grant configures reads for one role on tables of a database source. Use it for per-role columns, row filters, and write restrictions.

```yaml
roles:
  - name: finance
  - name: sales

sources:
  - name: shop
    kind: database
    type: postgres
    access:
      read: admin
      grants:
        - role: finance
          tables:
            - name: orders
              columns: [id, region, amount]
              filter: '{ region: { eq: "emea" } }'
        - role: sales
          tables:
            - name: orders
              columns: [id, region]
            - name: deals
              filter: '{ owner_email: { eq: $user_email } }'
              blocked_operations: [insert, upsert, delete]
            - name: salaries
              block: true
        - role: enterprise_team
          tables:
            - name: accounts
              filter: '{ plan: { eq: "enterprise" } }'
            - name: payouts
              ignore_related_limits: true
```

With `identity.role_mode: union`, a caller with `finance` and `sales` reads every order without `amount`.

- A grant replaces the source read mode for its role and table. It sets the columns and adds the filter. A grant with no `columns` reads every column.
- `block: true` closes the table to the role, for reads and writes, and the role sees it as missing. A blocking grant takes no other table options.
- A grant's filter carries to the tables that point at its table through a foreign key. In the example, `enterprise_team` reads only the enterprise accounts, so it also reads only the invoices and subscriptions of those accounts, and only the payments of those invoices. GraphJin adds a related-table filter to those tables, such as `{ account: { plan: { eq: "enterprise" } } }` on `invoices`, so lists, totals and nested selections all follow it. The rules:
  - Only a filter carries. A table the role cannot read, or reads in full, limits nothing that points at it.
  - A table that points at several limited tables is limited by each of them.
  - A table that points at one limited table through several columns shows a row when any of them reaches a row the role reads.
  - A row whose foreign key is empty is hidden.
  - The filter is followed through up to three foreign keys, and never back through a table already on the way. Self-references and foreign keys to another database are not followed.
  - `ignore_related_limits: true` on a grant gives the role every row of that table again, and the table passes no limit on to the tables that point at it. Its own `filter`, if it has one, still applies.
- If the source read mode is `account` or `owner`, GraphJin joins that filter with the grant filter by `and`. A grant never removes the account or owner filter.
- A role without a grant for a table keeps the source read mode.
- `blocked_operations` removes any listed operation from the writes allowed by `access.write` and `access.delete`. Its values are `insert`, `update`, `upsert`, and `delete`. A grant with only `name` and `blocked_operations` inherits the source read rules. Source write filters and presets still apply to the operations left enabled.
- The filter can use `$user_id`, `$account_id`, `$user_groups` and `$user_email`. `$user_email` is the email of a local account, or the `email` claim of a sign-in token, and a request cannot set it.
- Admin roles do not use grants, so a grant for an admin role is a config error.

Config load fails when:

- the role is not in `roles:`, and is not `user` or `anon`
- a grant names a column that the database does not have, or a table that it does not have with a column list
- a blocking grant has columns, a filter or `ignore_related_limits`
- a role has two grants for one table
- the table is in `blocked_tables`, or its read mode is `blocked`
- the source is not a database source

A grant with no column list for a table the database no longer has is skipped with a warning, so dropping a table does not stop the server from starting.

### Groups

`$user_groups` holds the groups of the caller. Use it in role filters to give access by group membership.

```yaml
identity:
  group_claims: [groups]   # default: [groups]

roles:
  - name: member
    tables:
      - name: projects
        query:
          filters: ["{ team: { in: $user_groups } }"]
```

- GraphJin reads `$user_groups` from the claims in `identity.group_claims`. A claim can be a list or a comma-separated string.
- `$user_groups` is a reserved variable name, like `$user_id`. It always comes from the verified identity, in role filters and in client queries. A request variable named `user_groups` never replaces it.
- GraphJin drops group names that start with `__`, because that prefix is reserved.
- A caller without group claims has an empty `$user_groups`, so a filter on `$user_groups` matches no rows.
- `allowed_roles` on an exposed API operation also accepts group names.
- When you embed GraphJin as a library, set the groups in the context: `context.WithValue(ctx, core.IdentityVarsKey, map[string]interface{}{core.UserGroupsVar: []string{"finance"}})`.
- NanoDB binds single values only, so a filter on `$user_groups` matches no rows there.
