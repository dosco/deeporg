---
title: "MCP"
description: "Connect an AI client to the DeepORG lead agent and ask questions in plain language."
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
claude mcp add --transport http --scope user deeporg http://localhost:8083/api/v1/mcp
codex mcp add deeporg --url http://localhost:8083/api/v1/mcp
```

Choose a model for DeepORG in Setup. Your client can then ask the lead agent questions such as “Which customers need a follow-up this week?” See the other [demo companies](/start/demos/) and the [catalog benchmarks](/benchmarks/deeporg/).

## Connect to a running server

```bash
codex mcp add deeporg --url http://localhost:8080/api/v1/mcp
claude mcp add --transport http --scope user deeporg http://localhost:8080/api/v1/mcp
```

Use the address from **Connect** in the console if the server listens elsewhere. DeepORG's legacy `mcp add` command is deprecated and remains available to existing scripts.

For hosted DeepORG:

```bash
codex mcp add deeporg --url https://deeporg.example.com/api/v1/mcp
claude mcp add --transport http deeporg https://deeporg.example.com/api/v1/mcp
```

{{< svg "mcp-flow" "A client sends a question to the lead agent, which can delegate a data lookup and return an answer" >}}

## Ask the lead agent

DeepORG offers one MCP tool, `ask_graphjin_agent`. Send your question or request in `instruction`.

```json
{
  "name": "ask_graphjin_agent",
  "arguments": {
    "instruction": "Which orders are overdue? Group them by customer."
  }
}
```

The [lead agent](/agentic/lead-agent/) can ask an internal data worker to find the right tables, check permissions and run a query. The worker has access to the catalog and query language guide. Your client receives the lead’s answer and any request for approval.

Add `context` for constraints. To follow up, send a `thread_id` or previous turns in `history`. Pass `task_id` to continue a [task](/agentic/tasks/) you own.

{{< verified by="TestMCPLeadOnly" file="serv/mcp_lead_test.go" line="36" >}}
{{< verified by="TestMCPModernAxDiscoveryAndCacheMetadata" file="serv/mcp_protocol_test.go" line="83" >}}

## Production identity

Sign in to the running server to use MCP. Use a verified bearer token with `/api/v1/accounts/{id}/mcp` to select an account. The built-in OAuth connection uses the unprefixed MCP path, which works when your login has only ever belonged to one account and still has access.

The same Streamable HTTP endpoint supports modern stateless MCP `2026-07-28` requests and older clients that keep a session open. You can connect before a model is configured. The lead needs a model on the server to answer questions.

The DeepORG CLI uses a separate account sign-in for direct data commands. A token issued only for MCP cannot run those commands.

{{< verified by="TestAnAgentSignsInWithAnAccount" file="cmd/agentic_connect_test.go" line="18" >}}

## Review configuration changes

You can ask for a database connection or a change to a role. Even when you sign in as an administrator, an MCP client cannot change the configuration by itself. A person with installation administrator access must review the proposal. The server checks the settings again before applying an approved change to the database.

{{< verified by="TestAgentConfigChangeIsHeldUntilTheAdminApproves" file="serv/agent_config_guard_test.go" line="89" >}}

See [How Configuration Works](/configure/how-it-works/) for settings and access.

## Watch event resource

When watches are enabled, MCP exposes an aggregate caller-scoped resource and a per-watch template:

```text
graphjin://watch-events/unseen
graphjin://watch-events/unseen/{watch_id}
```

Keep the watch ID and expand the template using RFC 6570 so the client encodes reserved characters. Subscribe to that address to receive `notifications/resources/updated` for just that watch. Read the resource to get an event summary. Clients that subscribe to all unseen events should filter them by watch ID before displaying them in a conversation.

Unsubscribing stops notifications for the session. The watch keeps running until you pause or delete it. See [Choosing Watches, Flows, and Workflows](/agentic/watch-automation/) for review examples.

{{< verified by="TestMCPAxExactWatchSubscriptionAndRecovery" file="serv/mcp_protocol_test.go" line="390" >}}
