---
title: "MCP server for PostgreSQL: connect Claude, Codex or any AI agent to Postgres"
nav_title: "PostgreSQL"
summary: "Also Aurora, RDS, Cloud SQL, CockroachDB and YugabyteDB. The agent writes queries, the engine runs them as one Postgres statement inside your access rules."
headline: "An MCP server for PostgreSQL that writes its own queries inside your rules."
description: "Connect Claude, Codex or any MCP client to PostgreSQL with DeepORG: schema discovery, a searchable catalog, one parameterized SQL statement per question, role and row rules enforced by the engine, and writes held for approval. Works with Aurora, RDS, Cloud SQL, CockroachDB and YugabyteDB."
lede: "DeepORG reads your Postgres schema, gives your AI client a small fixed set of tools, and turns each question into one parameterized SQL statement that runs inside the access rules you set. It works the same on RDS, Aurora, Cloud SQL, CockroachDB and YugabyteDB."
weight: 10
actions:
  - label: "Connect your database"
    href: "#connect"
  - label: "Try the demo first"
    href: "/#demos"
---

{{< band label="The short version" title="What you get when you point it at Postgres." >}}

DeepORG connects to PostgreSQL, discovers the tables, columns, foreign keys and functions, and builds a catalog the agent can search. Your AI client sees the same small set of tools whether the database has three tables or three thousand.

{{< grid >}}

- **The agent never sends SQL.** It writes a GraphQL query against the catalog. The engine compiles it into one Postgres statement and passes every value as a parameter.
- **Joins come from your foreign keys.** The relationships are discovered, not guessed, so the agent does not invent a join column.
- **Postgres does the maths.** Sums, counts, averages, grouping and ranking run in the database, not in the model's head over a page of rows.
- **Your rules apply at compile time.** Roles, row filters and column lists are added to the statement before it runs. A read-only source stays read-only.

{{< endgrid >}}

{{< endband >}}

{{< band id="connect" label="Connect" title="Connect it in your browser." >}}

Install DeepORG and run it. A setup page opens in your browser:

```bash
curl -fsSL https://deeporg.io/install.sh | bash
deeporg
```

Create your admin account, then paste your Postgres connection URL:

```text
postgres://user:password@host:5432/app?sslmode=require
```

DeepORG tests the connection before it saves it and tells you how many tables it found. If the connection fails, the page says why and what to change. Last, choose a model for the built-in agent and paste its API key.

Nobody can change your data through DeepORG unless an admin allows it later. For a first run, also connect as a Postgres user that only has `SELECT`, so the database itself enforces the same limit.

[Quick start](/start/quick-start/) · [Each screen, with pictures](/start/deploy/)

{{< endband >}}

{{< band label="Your AI client" title="Add it to Claude Code." >}}

Open **Connect** in the console and copy the command it shows:

```bash
claude mcp add --transport http --scope user deeporg http://127.0.0.1:8080/api/v1/mcp
```

Then start Claude Code, type `/mcp`, choose `deeporg` and then **Authenticate**. Your browser opens on DeepORG, where you choose **Allow**. Claude Code signs in as you, under your access rules, so there is no token to copy. Other MCP clients that can sign in this way connect to the same address.

Claude Code gets its answers by asking DeepORG's built-in agent, so choose a model during setup first. You can also ask in the console's chat, and see the queries behind each answer there.

{{< endband >}}

{{< band label="What runs" title="A question becomes one Postgres statement." >}}

Ask “who were our five biggest customers last quarter?” The agent searches the catalog for customers and orders, reads how they join, and writes:

```graphql
query {
  orders(
    distinct: [customer_id]
    where: { created_at: { gte: "2026-07-01", lt: "2026-10-01" } }
    order_by: { sum_total: desc }
    limit: 5
  ) {
    customer_id
    sum_total
    count_id
  }
}
```

The engine compiles that into a single statement: a `GROUP BY` with the sum and count, the role's row filter added to the `WHERE`, and the dates passed as parameters. Nested selections become `LATERAL` joins, and Postgres builds the JSON response itself, so there is one round trip and no stitching in application code.

On Postgres the query language reaches the most: arrays, full-text search, PostGIS geo filters, recursive relationships, JSON columns, database functions and live subscriptions. See [the compiler](/core/compiler/) for how the statement is built.

{{< endband >}}

{{< band label="Choosing a server" title="Five questions to ask any Postgres MCP server." >}}

Plenty of MCP servers will connect a model to Postgres. Before you give one your production database, check these:

1. **Does the model write raw SQL?** If so, “read-only” is only as strong as the wrapper. The original reference Postgres MCP server ran each query in a read-only transaction, and a `COMMIT` inside the query string ended that transaction early, so the statements after it could write.<sup><a href="#sources">1</a></sup>
2. **Where do permissions come from?** A shared database user means every caller sees everything that user sees. Look for row rules tied to the signed-in person.
3. **How does it learn the schema?** Dumping every table into the prompt stops working past a few dozen tables. Search on demand scales; a full dump does not.
4. **Who does the arithmetic?** If the model sums a page of rows itself, a total over more rows than the page is wrong, confidently.
5. **What happens on a write?** It should be refused, or held for a person to approve, never run because the model decided to.

DeepORG's answers: GraphQL compiled with parameters, rules from the caller's token, catalog search, aggregates in the database, a read-only switch per source, and writes from its own agent held as [approvals](/why/your-rules/).

<p class="home-sources" id="sources">Source: <a href="https://securitylabs.datadoghq.com/articles/mcp-vulnerability-case-study-SQL-injection-in-the-postgresql-mcp-server/" rel="nofollow">1. Datadog Security Labs, SQL injection in the Postgres MCP server, 2025</a></p>

{{< endband >}}

{{< band label="Postgres-compatible" title="RDS, Aurora, Cloud SQL, CockroachDB, YugabyteDB." >}}

Paste their usual Postgres connection URL in setup.

{{< grid >}}

- **Amazon RDS and Aurora.** Use the cluster endpoint, or a reader endpoint for an agent that only reads.
- **Google Cloud SQL.** Run the Cloud SQL Auth Proxy and connect to the address it listens on.
- **CockroachDB.** Queries, writes, subscriptions, arrays and full-text search. No PostGIS geo filters and no schema management.
- **YugabyteDB.** Uses the Postgres-compatible YSQL API, through the same driver.

{{< endgrid >}}

{{< endband >}}

{{< band label="Limits" title="What to know before you start." >}}

{{< note >}}

**A question that crosses two databases is not one statement.** If orders live in Postgres and customers in another database, the engine fetches the parent rows, then runs the child query on the other database and joins the results.

{{< endnote >}}

{{< note >}}

**Order is not guaranteed without `order_by`.** Postgres often returns rows in insert order, but that is not a promise, and the engine does not add an ordering you did not ask for.

{{< endnote >}}

{{< endband >}}

{{< band label="Without the setup page" title="Running it from a config file." >}}

If you would rather keep everything in a file, or want your AI client's own model to do the reasoning with no model key in DeepORG, name the database in `config/dev.yml`:

```yaml
sources:
  - name: app
    kind: database
    type: postgres
    default: true
    connection_string: ${DATABASE_URL}
    read_only: true
```

Then run it over stdio from your AI client, pointed at that folder:

```bash
claude mcp add deeporg -- deeporg mcp --path /absolute/path/to/config
codex mcp add deeporg -- deeporg mcp --path /absolute/path/to/config
```

`read_only: true` blocks every write to the source, whatever a role or the agent asks for. [Database config](/configure/database/) lists every option.

{{< endband >}}

{{< band label="Go deeper" title="Related pages." >}}

- [DeepORG vs hand-built MCP tools](/compare/deeporg-vs-hand-built-mcp-tools/): why a tool per question stops scaling.
- [DeepORG vs text-to-SQL](/compare/deeporg-vs-text-to-sql/): what changes when the model stops writing SQL.
- [Database config](/configure/database/): pools, TLS and table mapping.
- [Access rules](/configure/auth-rbac/): roles, row filters and column lists.
- [MCP](/agentic/mcp/): every tool and how hosted sign-in works.

{{< endband >}}
