---
title: "MCP"
description: "Connect AI clients to DeepORG through catalog-first Model Context Protocol tools."
nav_group: "agentic"
doc_kind: "guide"
weight: 10
---

## Try the demo in Claude Code or Codex

Start the built-in SaaS ops demo. It uses SQLite and keeps its data in `./graphjin-demo`.

```bash
deeporg serve --demo
```

In another terminal, run the command for your client. The demo listens on port 8083.

```bash
deeporg mcp add claude http://localhost:8083
deeporg mcp add codex http://localhost:8083
```

Your client can use the demo's query tools with its own model. See the other [demo companies](/start/demos/) and the [catalog benchmarks](/benchmarks/deeporg/).

## Connect to a running server

```bash
deeporg mcp add codex
deeporg mcp add claude
```

The default server is `http://localhost:8080`. The command checks `/api/v1/mcp` on the running server, then adds the connection to the current project. Use `--global` to make it available outside the project.

For hosted DeepORG:

```bash
codex mcp add deeporg --url https://deeporg.example.com/api/v1/mcp
claude mcp add --transport http deeporg https://deeporg.example.com/api/v1/mcp
```

{{< svg "mcp-flow" "MCP flow from discovery to a checked action" >}}

## Tool philosophy

DeepORG's MCP surface starts with discovery:

- Search catalog rows before writing a query.
- Ask for query syntax and examples before choosing operators.
- Inspect `gj_security` before writes, workflows, config changes, file access, or code changes.
- Execute through saved queries or validated GraphQL.

`query_catalog` and `execute_saved_query` use the same database-backed artifacts as HTTP GraphQL. Your verified user and active account determine what you can see.

Exact `query_catalog(id: ...)` and `query_catalog(ids: ...)` lookups also merge
visible approved [catalog annotations](/agentic/annotations/) as explicitly
untrusted organizational context. Raw `gj_catalog` and broad catalog searches
do not contain annotation text.

Declared-task lifecycle and journal writes stay on GraphQL roots `gj_task` and
`gj_task_entry`; DeepORG adds no task-specific MCP tools or resources. The one
MCP addition is optional `task_id` on `ask_graphjin_agent`, which loads the
same-owner open or verifying task as untrusted warm-start context and journals
the run. Task closes can declare a saved-query check in `verify_json`; DeepORG
runs it as the stored owner and returns `verified`, `failed`, or `pending`
state through the same GraphQL row. Agent responses also surface active and
failed task notices. See [Declared Tasks](/agentic/tasks/).

The `ask_graphjin_agent` tool calls the [lead agent](/agentic/lead-agent/).
Pass `history` or a `thread_id` to continue a conversation. The lead can use
your saved skills and memories.

{{< verified by="TestMCPCLIParity" file="cmd/mcp_parity_test.go" line="18" >}}
{{< verified by="TestProcessCursorsForMCP" file="serv/mcp_cursor_test.go" line="20" >}}
{{< verified by="TestUserArtifactSavedQueryOverridesGlobalOnlyForOwner" file="serv/artifact_overlay_test.go" line="94" >}}

## Cursor IDs

MCP responses replace opaque DeepORG cursor strings with short cursor IDs when cursor caching is available. Clients pass those IDs back to `execute_graphql` or `execute_saved_query`; DeepORG expands them to the original encrypted cursor before execution.

Do not hardcode `gj-`, `__gj-enc:`, or any cursor prefix in an MCP client. DeepORG uses a dynamic security prefix, and prefix guessing can make encrypted cursor recognition fail.

```json
{
  "name": "ProductsPage",
  "variables": {
    "cursor": "cursor_01H..."
  }
}
```

{{< verified by="TestMCP_CursorRoundtripIntegration" file="serv/mcp_test.go" line="282" >}}
{{< verified by="TestMCP_AlreadyEncryptedCursorUnchanged" file="serv/mcp_test.go" line="669" >}}

## Production identity

Sign in to the running server to use MCP. Use a verified bearer token with `/api/v1/accounts/{id}/mcp` to select an account. The built-in OAuth connection uses the unprefixed MCP path, which works when your login has only ever belonged to one account and still has access.

## Capability-aware tools

DeepORG offers `graphql_help`, `query_catalog`, `execute_saved_query` and
`validate_where_clause` alongside `ask_graphjin_agent` by default. Set
`mcp.include_tools_with_agent: false` to show only the lead agent.
`mcp.allow_raw_queries` controls raw GraphQL access.

The same Streamable HTTP endpoint serves modern stateless MCP `2026-07-28`
requests and legacy stateful clients automatically. The built-in agent always
uses DeepORG-owned provider credentials and fails closed when they are absent.

Naming an operation never saves it. See [Artifacts](/agentic/artifacts/) for deliberate saves.

{{< verified by="TestRegisterTools_SourcesUsedRawGraphQLCapabilityControlsTool" file="serv/mcp_registration_test.go" line="316" >}}
{{< verified by="TestMCPCallerCapabilityProfileReflectsSourceRootAccess" file="serv/mcp_registration_test.go" line="551" >}}

## Review configuration changes

You can ask for a database connection or a change to a role. Even when you sign in as an administrator, an MCP client cannot change the configuration by itself. A person with installation administrator access must review the proposal. The server checks the settings again before applying an approved change to the database.

{{< verified by="TestMCPClientAsAdminConfigChangeIsHeld" file="serv/agent_config_guard_test.go" line="308" >}}

See [How Configuration Works](/configure/how-it-works/) for settings and access.

## Tool inventory

The server lists tools for the signed-in member. Your role and source permissions determine what you see. For example, `query_catalog` and `ask_graphjin_agent` require catalog access. The `execute_graphql` tool also requires `mcp.allow_raw_queries`. The console handles administrator approval.

## Watch event resource

When watches are enabled, MCP exposes an aggregate caller-scoped resource and a per-watch template:

```text
graphjin://watch-events/unseen
graphjin://watch-events/unseen/{watch_id}
```

Clients should retain the ID returned by `gj_watch`, RFC 6570-expand the template so reserved characters in the ID are percent-encoded, and subscribe to that concrete per-watch URI. Exact subscriptions receive `notifications/resources/updated` only for that watch; the URI identifies which watch changed, and a read returns compact metadata only. The aggregate resource retains owner/account-wide compatibility for hosts without per-URI subscription support; those hosts must filter to the conversation's watch IDs before reading full events or marking them seen. Full event payloads remain behind `gj_watch_event` or the REST/GraphQL watch APIs.

Unsubscribing from this MCP resource only removes the in-memory resource subscription. It never pauses, expires, deletes, or cleans up watch definitions.

Creation, flow preview/approval, autonomous-action approval, pause/resume, and updates all use `gj_watch`. See [Choosing Watches, Flows, and Workflows](/agentic/watch-automation/) for the decision matrix and review examples.

{{< verified by="TestMCPAxExactWatchSubscriptionAndRecovery" file="serv/mcp_protocol_test.go" line="388" >}}
