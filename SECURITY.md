# DeepORG Security

This document describes DeepORG's security model for operators and teams
running DeepORG in multi-user, account-scoped, or agentic environments.

DeepORG is a compiler: it turns GraphQL into database queries. It is not a
resolver framework where every field is guarded by custom application code.
For SQL databases, authorization must therefore be resolved before and during
query compilation, then enforced by the generated qcode/SQL path.

## Supported Versions

Security updates are provided for the current release line.

| Version | Supported |
| ------- | --------- |
| latest | yes |

## Reporting a Vulnerability

Please report vulnerabilities privately. Email the maintainer or send a direct
message to https://twitter.com/dosco.

Do not include live credentials, raw JWTs, customer data, connection strings, or
full production query payloads in a report. A minimal reproduction, redacted
configuration, affected version or commit, and observed impact are enough to
start the investigation.

## Security Model Overview

Source mode is DeepORG's secure multi-user configuration model. Source mode is
enabled when `sources:` is present in configuration.

In source mode:

- Request identity is request-wide and comes from verified authentication
  context, usually JWT claims plus optional identity enrichment.
- Source access is declared once at the source level, with small table/root
  classifications for exceptions.
- DeepORG generates internal role table rules from source access. Users should
  not hand-write low-level `roles[].tables` filters and presets in source mode.
- The existing qcode/SQL compiler remains the enforcement path.
- Client variables are not trusted for identity fields such as `$account_id` or
  `$user_id`.
- Blocked or unauthorized direct access returns authorization errors. It should
  not silently look like an empty result set.

Legacy role table security still exists for legacy configurations, but source
mode is intentionally stricter and is the migration target.

For LLM or MCP operators, discovery is intent-first. Start goal-driven config or
security work with:

```graphql
query_catalog(search: "<user instruction>")
```

The best result should usually be a `config_recipe` row for roles, identity,
source access, table classifications, artifacts, DeepORG system roots, or
legacy `roles[].tables` migration. Inspect it with `query_catalog(id: "...")`
before reading `gj_config` or attempting a `gj_config(id: "current", update: ...)`
mutation. Use `graphql_help(for: "discovery")` only when the user intent is
unclear or catalog search returns no useful rows.

MCP discovery is caller-aware. The live `tools/list`, `graphql_help`, and
`query_catalog` responses include the caller's available tools, visible `gj_*`
roots, blocked roots, visible capability rows, recommended entrypoint, and
safety notes. If `gj_catalog`, `gj_security`, `gj_runtime`, or `gj_config` is
not visible to the caller, the operator or model must request the required
authenticated/admin access instead of guessing schema or policy.

## Operating Modes

DeepORG runs in one of three operating modes. The mode sets safe defaults and
decides whether the agentic surface exists at all. The agentic surface is the
catalog, artifacts persistence, workflows, code source, the
`gj_config`/`gj_security`/`gj_runtime` control-plane roots, the MCP server, and
the agent.

| Mode | Purpose | Agentic surface | Auth posture |
| ---- | ------- | --------------- | ------------ |
| `dev` | Local development of the new stack. Not a compatibility mode. | On, wide-open (`public`). | None. No auth. |
| `api` (also written `prod`) | The API service: GraphQL and REST over saved queries, as DeepORG worked before agents. | Off — hard-gated, never mounts, startup warning if explicitly enabled. | Roles and the rules written under `roles[].tables`. With `production: true` only saved queries are served. |
| `agentic` | The new mode for trusted agents (MCP + REST). | On, role-gated. | Verified roles plus `user_id`/`account_id` row filters. |

**dev** is for local development of the new stack, not a backward-compatibility
mode. The full agentic surface is on and every `gj_*` root is `public` with no
auth.

**prod** is the only pre-agentic backward-compatibility mode. It serves the
classic public REST/GraphQL API over compiled/allow-listed queries controlled by
roles and row-level security. In prod the entire agentic surface is hard-gated
off and never mounts — the catalog, artifacts persistence, workflows, code
source, the `gj_config`/`gj_security`/`gj_runtime` roots, the MCP server, and
the agent are all disabled even if they are explicitly enabled in
configuration. When a prod config explicitly enables one of these subsystems,
DeepORG logs a startup warning rather than silently honoring it. Artifacts
persistence is force-disabled in prod: no saved queries, fragments, or
workflows are written to a database.

**agentic** is the new mode for trusted agents over MCP and REST. The full
agentic surface is available and gated by the caller's role plus per-row
`user_id`/`account_id` filters.

Mode selection and safe defaults:

- The mode is selected by `GO_ENV`, by the config filename (`dev.yml`,
  `prod.yml`, `agentic.yml`), or by an explicit `mode:` key in configuration.
- A missing or ambiguous mode fails **closed**, never to `dev`: nothing
  agentic mounts. The agentic surface mounts only on an explicit `agentic` mode. This
  is the fail-safe for audit finding F1.
- In agentic mode, `auth.development: true` (header-trust auth, e.g.
  `X-User-Role: admin`) is refused at startup with a fatal config error.
  Agentic mode requires verified authentication (JWT), or `none` behind a
  trusted proxy or network boundary. This is audit finding F2.
- The agent has no auth mode of its own. The per-request `safe`,
  `discovery_only`, and `raw_allowed` modes and the `allow_raw_graphql` /
  `allow_mutations` flags are removed. The agent's capability is derived
  entirely from the caller's role: raw GraphQL is always available to the agent,
  and every query still passes through role table access plus
  `user_id`/`account_id` filters at the compiler. Writes are gated solely by the
  role's insert/update/delete access. A single global operator kill-switch,
  `agent.read_only` (default false), forces the agent to read/discovery-only
  regardless of role for incident response.

## Sources And Access Rules

Every config file declares its databases under `sources:`. A config file with
no `sources:` block is refused at startup, with the block to add. The older
top-level `database:` section is no longer read. (A program that embeds the Go
library can still pass its connection settings directly; that form is treated
as the API service.)

How a database source is protected depends on which of the two servers runs:

- **The agent server** (`mode: agentic`, and `mode: dev` for demos and tests)
  generates its access rules from each source's `access` block. It refuses
  hand-written `roles[].tables` rules, so there is one place that says who
  reads what.
- **The API service** (`mode: api`) uses the rules written under
  `roles[].tables`: row filters, mutation presets, column lists and blocked
  operations. Nothing is generated. A table with no rule is readable by an
  authenticated role, as it always has been. A source `access` block has no
  meaning there, and writing one on a database source is a startup error, so
  a rule is never quietly left unapplied.

A config with sources that names no mode, by `mode:`, by `production: true`,
by its file name or by `GO_ENV`, is held to a locked-down posture: nothing
agentic is mounted and access rules are generated.

If you ran a config with sources in `mode: prod` before this change and relied
on the generated default (rows scoped by `account_id`, tables without it
blocked), write those limits as `roles[].tables` rules before upgrading.
Nothing is generated for the API service any more.

## OpenAPI Outbound Mutations

OpenAPI writes are default-deny. Merely adding a `POST`, `PUT`, `PATCH`, or
`DELETE` operation to a spec does not expose it. The operation must set
`expose_mutation: true`, and runtime authorization must pass every applicable
gate:

- `POST`, `PUT`, and `PATCH` require `api.write` plus `access.write`;
  `DELETE` separately requires `api.delete` plus `access.delete`.
- API sources default to authenticated reads and blocked writes/deletes.
- `sources[].read_only: true` is an immutable veto for non-GET calls. MCP config
  updates cannot turn a file-configured read-only source writable.
- The caller role must also appear in the operation's `allowed_roles`. That
  allowlist is required for exposed mutations in production and agentic modes.
- `mcp.allow_mutations` and `agent.read_only` remain additional entry-point kill
  switches; the core runtime decision is authoritative even when discovery is
  stale or a saved artifact invokes the mutation.

The caller cannot choose the method, base URL, or path template. The `call`
envelope accepts only declared primitive path/query/header parameters and a
supported JSON body. Authentication, cookie, host, proxy, forwarding,
hop-by-hop, and content-length headers are rejected before network I/O. Request
and response sizes are bounded.

Mutation calls are attempted once by default. Transport failures can be
reported as ambiguous because the upstream may have committed the write;
timeouts and cancellations are classified separately, and none of these cases
is automatically retried. A one-time authentication refresh retry exists only when explicitly
enabled for the operation. HTTP redirects are not followed for mutations, which
prevents `307`/`308` body replay and keeps the operation at the configured
destination. Completion metadata records source, operation,
authorization gate, role class, correlation ID, sizes, hashes, status,
duration, outcome, and retry count; it never records credentials, cookies, raw
bodies, or upstream error bodies.

## Identity

Identity is configured at the top level because it is common to all sources.
The common JWT or auth context should describe the caller once; individual
sources should not re-interpret user/account claims independently.

```yaml
identity:
  user_id_claim: sub
  role_claims: [role, roles]
  namespace_claim: account_id
  admin_roles: [admin]
  query: ""
```

| Field | Purpose |
| ----- | ------- |
| `user_id_claim` | JWT claim used as the trusted user id. Default: `sub`. |
| `role_claims` | JWT claim names that may contain role candidates. Default: `[role, roles]`. |
| `namespace_claim` | JWT claim used as the account or tenant namespace. Default: `account_id`. |
| `admin_roles` | Role names that bypass source row filters unless a table/root is explicitly blocked. Default: `[admin]`. |
| `query` | Source-mode name for the existing identity/role enrichment query path. |

Role selection uses this order:

1. Candidate roles from JWT or identity enrichment are matched against
   configured roles and admin roles.
2. Role `match` predicates are evaluated through the existing role enrichment
   path when applicable.
3. Authenticated callers fall back to `user`.
4. Unauthenticated callers fall back to `anon`.

`roles_query` remains available as a deprecated alias in source mode. For V1,
`identity.query` should be treated conservatively as the source-mode name for
the existing `roles_query` enrichment path, not as a general policy language.

Generated source policies use trusted identity variables such as `$account_id`
and `$user_id`. These values must come from verified auth context. Client
provided GraphQL variables with the same names are ignored or rejected for
generated identity checks.

### Local accounts and connected agents

An agentic server signed with its own JWT secret holds accounts of its own.
People sign in with an email and a password. The first admin is created through
a one-time setup link; everyone else joins by an invite link an admin makes,
which works once, for a week, and is stored as a hash.

A session names the account and carries no role. The role is read from the
account store on every request, so a change to an account takes effect at once.

An MCP client signs in with the same account, through the standard
authorization-code flow with PKCE. The person approves it in the console, which
shows the account the client will act as and where the client sends the browser
afterwards. The token the client receives:

- names the account and the client, and carries no role;
- is accepted at the MCP endpoint only, so GraphQL, REST and the console's own
  endpoints refuse it;
- lasts one hour, and is renewed for up to 30 days before the person is asked
  again.

Client registration is open to anyone who can reach the server, as the flow
requires. It is rate limited per address, and a client nobody approves is
forgotten after a week. Accounts, invites, clients and renewal tokens live in
the store's keyed table, which no role can read through GraphQL.

An admin changes a person's role, removes them, or makes a link with which they
choose a new password. A password link works once, for 24 hours, and is stored
as a hash, like an invite. Nobody sets a password for someone else.

- Removing an account ends its sessions and its agents' tokens at once, because
  each request looks the account up.
- Choosing a new password ends every session and agent token made before it.
  The account records when its password last changed, and a session, an access
  token or a renewal token older than that is refused.
- An admin cannot remove or demote their own account, and nobody can remove or
  demote the last admin, so a server is never left with nobody in charge.
- `deeporg reset-password <email>` makes a password link from the command line.
  It needs the store file and so the machine the server runs on, which is what
  makes it the way back in for an admin who has lost their password.

On a server set up in the browser an admin chooses who reads each table of a
connected database: everyone who signs in, admins only, or nobody. The choice is
stored as the source's `admin_tables` and `blocked_tables`, the same settings a
config file uses, so the engine enforces it for every query. A table in either
list is left out of the catalog for every caller, so the agent does not use it.
The running server takes the change at once; other servers on the same store
take it within a few seconds.

An admin can also make roles there and give one to each person or invite. A
role has a rule for each table everyone may read: all rows, rows where a column
equals a fixed value, rows where a column equals the person's own email, or
none. The rules are stored as the source's `access.grants` for that role, so
the engine adds them as row filters to every query the person makes, the
agent's included, and to totals. The email comes from the account store as the
trusted `$user_email` variable, which a request cannot set. A rule that shows
only some rows of a table carries to the tables that point at it through a
foreign key: a role that reads only some accounts reads only the invoices of
those accounts. The engine adds a related-table filter for this, so it holds in
totals and nested selections too, and a row whose foreign key is empty is
hidden. An admin can give a table "every row" to turn this off for that table,
which is stored as `ignore_related_limits`. A table a role
cannot read is left out of the catalog for that role only. Admins are not
limited by roles. A role someone still has cannot be removed, and making a table
admins-only or closed removes every role's rule for it.

DeepORG's own data is kept in a local file or, on a server with no disk, in a
Postgres database named by `DEEPORG_STORE`. Database passwords and the model key
in it are encrypted with a key derived from `DEEPORG_SECRET_KEY`, so reading the
store's database does not give them away. With a Postgres store that key is
required from the environment and is never generated. The store's tables sit in
a schema of their own, and a table in that schema is closed to every role on
every data source, so connecting the store's database as data does not expose
accounts or chats.

Wrong sign-in guesses are limited per email and per address. Behind a web server
that passes requests on, the address is the last one in `X-Forwarded-For`, the
one that web server wrote, and only when the request arrives from this machine
or a private network. A request straight from a public address is counted by
that address, whatever headers it sends.

## Source Access Defaults

Database sources get secure defaults:

```yaml
sources:
  - name: app
    kind: database
    access:
      read: account
      write: blocked
      delete: blocked
      namespace_column: account_id
      missing_namespace_column: block
```

Default behavior:

| Setting | Default | Meaning |
| ------- | ------- | ------- |
| `read` | `account` | Reads require `$account_id` and filter by `namespace_column`. |
| `write` | `blocked` | Inserts, updates, and upserts are denied unless explicitly enabled. |
| `delete` | `blocked` | Deletes are denied unless explicitly enabled. |
| `namespace_column` | `account_id` | Column used for account-scoped access. |
| `owner_column` | `user_id` | Column used for owner-scoped access. |
| `missing_namespace_column` | `block` | Account-mode tables missing the namespace column are blocked. |

Access modes:

| Mode | Meaning |
| ---- | ------- |
| `blocked` | Hidden from usable graph; direct access fails authorization. |
| `public` | Readable shared/reference data with no account filter. Public write/delete is not supported. |
| `authenticated` | Any authenticated non-`anon` caller. |
| `account` | Requires trusted `$account_id`; filters by `namespace_column`. |
| `owner` | Requires trusted `$user_id`; filters by `owner_column`. |
| `admin` | Requires effective role in `identity.admin_roles`. |

Table classifications provide source-level exceptions:

```yaml
access:
  read: account
  write: blocked
  delete: blocked
  namespace_column: account_id

  public_tables:
    - countries
    - currencies
    - plans

  admin_tables:
    - audit_logs

  blocked_tables:
    - internal_events
```

Classifications mean:

| Classification | Effect |
| -------------- | ------ |
| `public_tables` | Read-only public/reference tables. No account filter. |
| `admin_tables` | Read-only admin tables. |
| `blocked_tables` | Fully blocked tables. Hidden from normal discovery and direct access. |

A caller who may not read a table is answered exactly as if the table did not
exist: a query on it gets the same `table not found` error, and the "did you
mean" suggestion and the list of available tables name only tables that caller
may read. This covers `blocked_tables`, `admin_tables` for anyone who is not an
admin, DeepORG's own store tables, and, for a caller who has not signed in,
every table whose read mode needs a signed-in caller.

The agent answers only callers who signed in, on every kind of server. A
request with no identity, over the agent API or the MCP `ask` tool, is refused
with `sign in to ask the agent` before any model is called.

`write` covers insert, update, and upsert. `delete` is intentionally separate
and defaults to blocked. In production and agentic environments, enable delete
only when the data model and operational controls require it.

Admin roles bypass generated row filters by default, but not explicitly blocked
tables or roots.

If `missing_namespace_column: allow` is set, an account-mode table without the
namespace column cannot be safely account-filtered. DeepORG treats that table
as authenticated but unscoped and reports the posture through `gj_security`.
Prefer the default `block` behavior.

## Generated Enforcement

Source access compiles into internal role rules before qcode compilation.
Operators should configure the high-level source policy, not the generated
rules.

Conceptually:

```yaml
access:
  read: account
  write: account
  delete: blocked
  namespace_column: account_id
```

generates internal behavior equivalent to:

```yaml
query:
  filters:
    - "{ account_id: { eq: $account_id } }"
insert:
  presets:
    account_id: "$account_id"
update:
  filters:
    - "{ account_id: { eq: $account_id } }"
  presets:
    account_id: "$account_id"
upsert:
  filters:
    - "{ account_id: { eq: $account_id } }"
  presets:
    account_id: "$account_id"
delete:
  block: true
```

The generated mutation presets overwrite client-supplied namespace values with
trusted identity context. A caller cannot write another account's
`account_id` by passing it as a GraphQL variable or input field.

For `delete: account`, DeepORG generates a delete filter. It does not generate
a delete preset because deletes do not create or rewrite row values.

## DeepORG System Roots

DeepORG system roots are built-in features. They exist only when
the agentic surface is on — that is, in `dev` and `agentic` mode. In `prod` the
entire set is gated off and none of these roots mount, regardless of
configuration (see [Operating Modes](#operating-modes)).

```yaml
system:
  root_access:
    gj_catalog: authenticated
    gj_artifacts: owner
    gj_watch: owner
    gj_watch_event: owner
    gj_task: owner
    gj_task_entry: owner
    gj_workflow: owner
    gj_workflow_execution: owner
    gj_config: admin
    gj_security: admin
    gj_runtime: admin
```

Default root access depends on the operating mode:

- In **prod** all system roots are gated off entirely. They do not mount and are
  not reachable over GraphQL.
- In **dev** all system roots are `public` with no auth.
- In **agentic** the defaults are the role-gated matrix below.

Agentic-mode defaults (this table is the canonical access matrix; for how the
roots fit together architecturally, see the canonical diagram in
[`AGENTIC.md`](AGENTIC.md#graph-surfaces-and-boundaries)):

| Root | Agentic access | Notes |
| ---- | -------------- | ----- |
| `gj_catalog` | `authenticated` | Read-only, for signed-in users. It names every table and column and carries sampled values, so it is not served to anonymous callers. Set `gj_catalog: public` to open it. |
| `gj_code` | read: `authenticated`; write: role-gated (default `admin`) | Code writes are global source-file edits, not per-row scopable, so write is gated by role rather than filtered. Connecting a code source is an explicit operator choice — see the supply-chain note below. |
| `gj_artifacts` | `owner` (`user_id`) | Read/write, owner-private. |
| `gj_watch` / `gj_watch_event` | `owner` (`user_id`) | Read/write, owner-private standing queries and durable inbox events. Watches must reference subscriptions. |
| `gj_task` / `gj_task_entry` | `owner` (`user_id`) | Read/write, owner-private declared goals and immutable provenance trail. A task ID is correlation only and never grants access. |
| `gj_workflow` / `gj_workflow_execution` | `owner` (`user_id`) | Read/write, owner-private. Workflows execute under the caller's identity. DB-backed workflows are owner/account-private saved artifacts. Filesystem/global workflows are operator-vetted, read-only, and runnable by all callers (each as themselves). "Global" status is filesystem-only and never user-settable. |
| `gj_config` | `admin` | Admin reads and writes by default. A change sent by an agent or an MCP client is held as a `gj_approval` until an admin approves it; nothing applies one directly. |
| `gj_security` | `admin` | Read-only. |
| `gj_runtime` | `admin` | Read-only. |

Account and owner roots now apply **real per-row** `user_id`/`account_id`
filters, using the same filter/preset machinery as database tables. Previously,
`account`/`owner` on a system root only meant authenticated visibility, not true
per-row scoping.

The state behind these roots (artifacts, tasks, task entries, watches, watch events, revisions) is
itself read and written through DeepORG's own engine under the reserved
`__graphjin_internal_store` role. That role is not assumable by callers: it
activates only via a non-forgeable in-process marker, and role resolution
rejects it from requests, JWTs, and headers.

System and workflow feature capabilities decide whether sensitive roots exist. Root access decides
who can use roots that exist. For example, disabling a runtime capability can
make `gj_runtime` unavailable; setting `gj_runtime: admin` controls access when
it is available.

`gj_code` write is a supply-chain consideration. Code writes rewrite source
files globally — they are not scoped to a user or account — so write is
role-gated (default `admin`, operator-configurable to a dedicated code-writer
role). Connecting a code source at all is an explicit operator decision, because
it exposes global source-file edits to whichever role is granted code write.

Sensitive roots should stay admin-only unless there is a deliberate operational
reason to expose them more broadly.

## Artifacts

Artifacts are configured with `artifacts` and exposed through the GraphQL system
root `gj_artifacts`.

```yaml
artifacts:
  enabled: true
  source: app
  schema: _graphjin
  globals_path: ./config
watches:
  enabled: true
  runner: off
tasks:
  enabled: true
```

V1 artifacts require a writable SQL database source. Object stores and file
backends are not artifact stores.

Logical artifact tables are:

- `_graphjin.artifacts`
- `_graphjin.watches`
- `_graphjin.watch_events`
- `_graphjin.tasks`
- `_graphjin.task_entries`

SQL dialects without schemas may use equivalent prefixed physical table names,
but operators should treat them as DeepORG-managed tables under the configured
artifact schema.

Artifact behavior:

- DeepORG creates and migrates its store tables before normal schema
  discovery whenever artifacts are enabled.
- Files from `globals_path` are surfaced as `source=config`,
  `visibility=global`, and `read_only=true`.
- Config-folder globals are not copied into the database and cannot be mutated
  through `gj_artifacts`.
- Database-backed artifacts are user-scoped by `owner_id = user_id`.
- A database artifact can override a same-name global for that user without
  changing config files.
- Non-admin responses redact or hash identity fields such as account/user ids.
- Global writes are denied. Cross-account writes are denied by scoping IDs and
  filters to trusted identity.
- Watches are exposed as `gj_watch` and `gj_watch_event` and use the same
  artifact database, identity scoping, and non-admin identity redaction.
- Tasks are exposed as `gj_task` and `gj_task_entry` and use the same artifact
  database. Creation is explicit; entry provenance and identity are
  server-managed, and `task_id` never authorizes a caller. Saved-query outcome
  verification runs under the stored task-owner identity after revalidating the
  stored role; `verifying` remains an active owner-scoped state, and only a
  passing declared check sets a verified close timestamp.
- Watch creation stores `owner_id`, `account_id`, and `owner_role` from trusted
  request context, never from mutation input, so the runner can reconstruct the
  same caller envelope that was validated at creation time.

## Visibility And Discovery

DeepORG may discover blocked or admin-only tables internally so it can produce
security evidence and detect broken posture. Unauthorized callers should not see
those resources in normal discovery.

For non-admin callers, blocked/admin-only tables should be omitted from:

- GraphQL introspection
- `gj_catalog`
- MCP help, search, examples, and agent-facing discovery rows
- legacy discovery surfaces where source mode still exposes compatibility paths

Admins can use `gj_security` to see that a table or root exists and why it is
blocked, admin-only, or unsafe.

## Observability

`gj_security` and `gj_runtime` are complementary.

`gj_security` is the configured/effective policy view. It reports:

- identity claim names, admin roles, and whether identity enrichment is enabled
- source default read/write/delete modes
- namespace columns and missing-column behavior
- public/admin/blocked classifications
- `gj_*` root policy
- artifact source posture
- findings for unsafe or broken configuration

Examples of findings include account-mode tables missing the namespace column,
public write/delete attempts, delete enabled outside development, sensitive
`gj_*` control-plane roots (`gj_config`/`gj_security`/`gj_runtime`) not kept
admin-only in agentic mode, `gj_code` write granted to a non-admin role,
anonymous access to non-public roots, writable system roots missing an ownership
preset, and artifact stores pointing at read-only or non-SQL sources.

`gj_runtime` is bounded, redacted decision support. It can report recent
auth/access outcomes such as:

- missing or invalid JWT
- missing required identity claims
- identity enrichment failure
- role resolution fallback
- missing namespace for account access
- blocked/admin/write/delete denial
- artifact global-write denial
- cross-account artifact/data access attempt

`gj_runtime` is not a forensic audit log. It should not store raw JWTs, secrets,
full variables, full query text, connection strings, or plaintext account/user
identifiers. Prefer hashes, counts, classes, and short reason codes.

## Secure Source-Mode Example

This is an `agentic`-mode configuration, where the full agentic surface is on
and role-gated. In `prod` the agentic surface and its built-in roots do not
mount; in `dev` every enabled root is `public`.

```yaml
mode: agentic

identity:
  user_id_claim: sub
  role_claims: [role, roles]
  namespace_claim: account_id
  admin_roles: [admin]
  query: ""

artifacts:
  enabled: true
  source: app
  schema: _graphjin
  globals_path: ./config

sources:
  - name: app
    kind: database
    type: postgres
    default: true
    access:
      read: account
      write: blocked
      delete: blocked
      namespace_column: account_id
      missing_namespace_column: block
      public_tables: [countries, currencies, plans]
      admin_tables: [audit_logs]
      blocked_tables: [internal_events]

system:
  root_access:
    gj_catalog: public
    gj_artifacts: owner
    gj_watch: owner
    gj_watch_event: owner
    gj_task: owner
    gj_task_entry: owner
    gj_workflow: owner
    gj_workflow_execution: owner
    gj_config: admin
    gj_security: admin
    gj_runtime: admin
```

This example starts with account-scoped reads, blocks writes/deletes by default,
keeps reference tables public, hides internal tables, keeps the
`gj_config`/`gj_security`/`gj_runtime` control-plane roots admin-only, scopes
`gj_artifacts`, `gj_task`, and `gj_workflow` per-owner, gates `gj_code` write to admin by
default, and stores mutable artifacts in DeepORG-managed SQL tables. Because it
runs in `agentic` mode, verified JWT auth is required — `auth.development: true`
would be refused at startup.

## Migration Guidance

For new multi-user deployments, start in source mode rather than adding more
legacy role table rules.

Use [Source Mode Migration](docs/SOURCE-MODE-MIGRATION.md) for step-by-step
before/after examples. This section summarizes the security intent.

For agent-assisted migrations, the model-facing starting point is:

```graphql
query_catalog(search: "migrate legacy roles tables to source access")
```

The returned `config_recipe` row distinguishes currently supported
`gj_config.update` fields from changes that still require direct config-file
edits or future mutation support. Source-mode `gj_config.update` writes are
two-step: first run `mode: "preview"` with `expected_catalog_revision`, then
resend the exact same payload with `mode: "apply"` and the returned
`preview_id`. Preview IDs are bounded in memory, expire after 10 minutes, and
store only a patch hash, base catalog revision, expiry, and redacted summaries.
Source access and DeepORG root policy changes should use `source_patches` by
exact source name so unmentioned source fields are preserved automatically.
Top-level `identity` and `artifacts` changes still require direct config-file
edits or future mutation support.

When migrating:

1. Move provider configuration into `sources`.
2. Move common JWT claim configuration into `identity`.
3. Replace repeated `roles[].tables.query.filters` with source-level
   `access.read`.
4. Replace mutation namespace presets with source-level `access.write`.
5. Keep `delete` blocked unless explicitly required.
6. Classify shared lookup tables as `public_tables`.
7. Classify audit/control tables as `admin_tables`.
8. Classify internal-only tables as `blocked_tables`.
9. Move user-scoped mutable fragments, saved queries, and workflows to
   `gj_artifacts`.
10. Keep config-folder fragments, saved queries, and workflows as read-only
    globals.

The public config name is `artifacts`, and the GraphQL root is
`gj_artifacts`.

## Before Merge: Follow-Up Verification

The source-mode implementation should be verified beyond unit tests before it
is merged or released.

Required follow-up:

- Run dialect integration scripts for PostgreSQL, MySQL, and SQLite.
- Keep the HTTP-level JWT end-to-end coverage passing for `sub`, `roles`, and
  `account_id`.
- Keep coverage proving account rows are filtered and client `$account_id`
  cannot override the trusted claim.
- Keep coverage proving `gj_security`, `gj_runtime`, and `gj_config` are
  admin-only by default.
- Keep runtime denial-event tests proving auth/access failures are redacted.
- Keep `identity.query` as the V1 source-mode alias for the existing
  `roles_query` path. Full arbitrary identity enrichment is a separate follow-up
  feature with its own result schema and fail-closed behavior.

Useful local commands:

```bash
GOCACHE=/tmp/go-build go test ./auth ./core ./serv
./scripts/test-postgres.sh
./scripts/test-mysql.sh
./scripts/test-sqlite.sh
```

Some local sandboxes do not allow `httptest` loopback listeners. If a full Go
test run fails only with `listen tcp6 [::1]:0: bind: operation not permitted`,
rerun in an environment with local networking before treating it as a DeepORG
regression.
