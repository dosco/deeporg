---
title: "MCP server for SQLite: give an AI agent a local database file"
nav_title: "SQLite"
summary: "Give your AI client access to a local SQLite database through DeepORG."
headline: "Connect a SQLite file to your AI client."
description: "Connect Claude, Codex or any HTTP MCP client to a SQLite database file with DeepORG. Search the catalog, ask questions compiled into SQLite statements, and enforce access rules."
lede: "DeepORG opens your SQLite file directly and serves it to your AI client over HTTP. Each question compiles into one SQLite statement. The built-in demo runs this way."
weight: 60
actions:
  - label: "Connect a file"
    href: "#connect"
  - label: "Try the demo first"
    href: "#demo"
---

{{< band id="demo" label="Try it first" title="Start the SQLite demo." >}}

The built-in demo has accounts, subscriptions, invoices and support tickets, along with saved queries and workflows. Start it on your computer.

```bash
curl -fsSL https://deeporg.io/install.sh | bash
deeporg serve --demo
```

Connect from another terminal while the demo is running.

```bash
claude mcp add --transport http --scope user deeporg http://localhost:8083/api/v1/mcp
```

Ask your client which account is most at risk of churning. The demo is extracted to `./graphjin-demo`; delete that folder to reset it.

{{< endband >}}

{{< band id="connect" label="Connect" title="Point it at your own file." >}}

Follow the [quick start](/start/quick-start/) to set the installation key and connect a database. This example shows the source in the [stored settings](/configure/how-it-works/).

```yaml
# Source
sources:
  - name: local
    kind: database
    type: sqlite
    default: true
    # a relative path is read from the folder DeepORG starts in
    path: /absolute/path/to/app.db
    read_only: true   # start read-only
```

```bash
claude mcp add --transport http --scope user deeporg http://localhost:8080/api/v1/mcp
```

Run this once your installation is running on port 8080. Use the address in **Connect** when DeepORG listens elsewhere.

{{< endband >}}

{{< band label="What you get" title="The same engine as on a server database." >}}

{{< grid >}}

- **One statement per question.** Nested results are built inside SQLite with `json_object` and `json_group_array`.
- **Foreign keys become relationships.** Declared foreign keys are discovered, so the agent follows real joins.
- **Search and geo.** Full-text search uses FTS5 tables; geo filters use SpatiaLite where it is loaded.
- **Rules still apply.** Roles, row filters and `read_only` work exactly as they do on Postgres, which makes a SQLite copy a safe place to try a policy out.

{{< endgrid >}}

{{< endband >}}

{{< band label="Limits" title="Where SQLite differs." >}}

{{< grid >}}

- **Version.** SQLite 3.25 or later, for window functions and the JSON functions the engine uses.
- **One writer.** SQLite allows one write at a time. Fine for an agent and a person; not a busy multi-user backend.
- **No array columns.** Array filters and joins are Postgres and MongoDB features.

{{< endgrid >}}

{{< endband >}}

{{< band label="Go deeper" title="Related pages." >}}

- [Demos](/start/demos/): the other demo companies and what each one shows.
- [MCP server for PostgreSQL](/guides/postgres-mcp-server/): the five questions to ask any database MCP server.
- [MCP](/agentic/mcp/): every tool the client sees.
- [Database support](/reference/database-support/): every dialect side by side.

{{< endband >}}
