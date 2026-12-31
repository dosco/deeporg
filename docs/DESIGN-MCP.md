# MCP Implementation Design

## Overview

DeepORG connects an MCP client to its lead agent through one tool,
`ask_graphjin_agent`. The client sends a plain-language instruction. The
lead can delegate database work to an internal worker using the caller's
account and source permissions.

Current public connection paths:

```bash
# Hosted GraphJin with standards MCP OAuth
codex mcp add graphjin --url https://graphjin.example.com/api/v1/mcp

# Local development against a running server
deeporg mcp add codex http://localhost:8080
deeporg mcp add claude http://localhost:8080
```

Use `deeporg cli setup` to sign the DeepORG CLI into a remote server.

## Architecture

```
MCP client
  |
  | JSON-RPC over Streamable HTTP
  v
GraphJin MCP transport
  |
  | request context with user_id, claims, roles, source access
  v
ask_graphjin_agent -> lead agent -> internal data worker -> GraphJin Core
```

The data worker calls service methods in Go. It handles discovery, validation
and database operations under the caller's role, source policies and approval
rules. Its instructions and catalog stay inside the service.

## Transport

MCP clients connect directly to the Streamable HTTP endpoint:

```text
/api/v1/mcp
```

## CLI Add Flow

`deeporg mcp add [client] [server-url]` defaults to:

- `client=codex`
- `server=http://localhost:8080`
- project scope

For a base server URL, it adds `/api/v1/mcp` before probing the endpoint.

| Probe result | Installed config |
| --- | --- |
| No auth | Native MCP URL |
| Standards OAuth challenge with `resource_metadata` | Native MCP URL |
| Other auth | Configure the required authorization header in the client |

`--global` is the simple global-scope shortcut. `--scope` remains for scripts.

## OAuth

`mcp.oauth` enables standards-compatible hosted MCP OAuth.

```yaml
auth:
  type: jwt

mcp:
  oauth:
    enabled: true
    mode: builtin   # builtin or external
    scopes: ["mcp"]
```

### Protected Resource Metadata

GraphJin serves OAuth protected-resource metadata at:

```text
/.well-known/oauth-protected-resource
/.well-known/oauth-protected-resource/api/v1/mcp
```

The document advertises the MCP resource, authorization servers, supported
scopes, and bearer method. MCP 401 responses include:

```text
WWW-Authenticate: Bearer resource_metadata="https://graphjin.example.com/.well-known/oauth-protected-resource/api/v1/mcp"
```

### Authorization Server Metadata

In builtin mode GraphJin also serves:

```text
/.well-known/oauth-authorization-server
/.well-known/openid-configuration
```

The metadata advertises authorization-code + PKCE, refresh tokens, DCR, and
Client ID Metadata Documents (CIMD) when enabled.

### Builtin Mode

Builtin mode reuses `auth_login`:

1. MCP client discovers protected-resource metadata.
2. Client discovers GraphJin's authorization-server metadata.
3. Client registers through DCR or supplies a CIMD `client_id` URL.
4. GraphJin starts an authorization-code + PKCE flow.
5. User signs in through the configured OIDC provider.
6. GraphJin validates identity with the existing `auth_login` allow-lists.
7. GraphJin mints a local JWT with `aud` set to the MCP resource URL.
8. MCP requests validate signature/issuer and reject audience/resource mismatch.

The same verified identity is then used by existing roles, row filters, source
access rules, and MCP tool gates.

### External Mode

External mode advertises configured authorization servers and expects bearer
tokens to be validated by `auth.jwt`. MCP-specific auth ignores the global
`auth.jwt.audience` during signature/issuer verification, then explicitly checks
that the token `aud` contains the MCP resource URL.

### Safety

- Hosted MCP URLs should use HTTPS.
- `http://localhost:8080/api/v1/mcp` is valid for loopback development.
- DCR redirect URIs must be HTTPS, except loopback HTTP for local clients.
- CIMD metadata URLs must be HTTPS and cannot point at localhost/private
  network addresses.
- Authorization codes are one-time use and PKCE S256 is required.

## Tool Surface

Use `instruction` for the goal, `context` for constraints, and `thread_id` or
`history` for follow-ups. A `task_id` continues work on a task the caller owns.
Both legacy initialization and modern discovery describe the lead. Legacy
`include_tools_with_agent` settings cannot register extra tools.

The CLI sends direct data commands to `POST /api/v1/cli` or its account-scoped
path using normal API credentials. It accepts a JSON object with `name` and
`arguments`. MCP-only credentials cannot authorize this route. The handler
checks the command, caller, source permissions and write approvals. An
MCP-only deployment omits the route.

The external-agent benchmark grades queries in a disposable evaluation
environment. Only a service attached for evaluation with a tool recorder
mounts `/api/v1/eval/tools`. The ordinary MCP endpoint stays lead-only there too.

## Resource Surface

MCP resources stay intentionally small. When watches are enabled, GraphJin
registers:

```text
graphjin://watch-events/unseen
graphjin://watch-events/unseen/{watch_id}
```

Both resources are caller-scoped. The aggregate resource preserves the
owner/account-wide inbox for compatibility. A concrete per-watch subscription
routes `notifications/resources/updated` only for that watch, and its resource
read filters by caller plus watch ID. Clients construct the concrete URI by
RFC 6570-expanding the template, which percent-encodes reserved characters in
the watch ID. Notifications identify the changed
resource; reads return compact metadata (event IDs, watch IDs, timestamps, data
hashes, truncation flags, delivery status, snooze timestamp, and any flow
verdict/severity/summary), not the full
`gj_watch_event.data_json` payload. When a session subscribes to both forms,
exact subscriptions take precedence for modern events that carry a watch ID.

Unsubscribe is transport-local only: it removes the in-memory resource
subscription and does not delete, pause, expire, or clean up durable watches.
Watch inspection and cleanup remain GraphQL/REST responsibilities through
`gj_watch`, `gj_watch_event`, `/api/v1/watches`, and the cleanup
preview/apply endpoints. There is no dedicated MCP cleanup tool in v1.

Watch-owned AxFlow triage is stored inline in `gj_watch.enrich_json`; GraphJin
does not discover `flows/*.mmd` files or create a reusable flow artifact. A new
or changed flow pauses its watch until `gj_watch(update)` receives
`flow_review_json` for the canonical `flow_hash`. The same root projects the
stored preview and approval state. Workflow or webhook delivery is independently
pinned by `action_hash` and approved through `action_review_json` only after
explicit user confirmation.
Runtime flows use only the server model client and receive no tools, bindings,
workflow callables, or client model callbacks. Their fixed result contract is `verdict`
(`notify|digest|discard`), `severity` (`info|warn|critical`), and a
280-character summary. Any flow failure sends the raw unseen notification but
never executes a workflow or webhook.

An absence watch stores `{enabled, window, repeat}` in `gj_watch.absence_json`
and emits a synthetic `data_json.kind="absence"` event after source silence.
Flow `digest` dispositions are drained on the existing delivery loop into one
unseen `kind="digest"` event after `delivery_json.digest.window`; no second
model call is made. `gj_watch_event.snoozed_until` suppresses future-snoozed
rows from aggregate and per-watch unseen resources without changing `seen`.

A **rollup watch** is an ordinary durable watch over `gj_watch_event` with a
conjunctive non-self `watch_id eq/in` filter. `or`/`not` filters and self
references are rejected, the dependency DAG rejects cycles, and saved-query
dependency drift pauses the watch for review. Digest is same-watch noise
control; rollup watches correlate events across watch IDs.

## Key Files

| File | Responsibility |
| --- | --- |
| `cmd/mcp_install.go` | `mcp add`, endpoint probing, client config writes |
| `cmd/mcp_client.go` | HTTP requests from the DeepORG CLI |
| `serv/mcp.go` | MCP server creation and HTTP handler |
| `serv/mcp_watch_resources.go` | caller-scoped watch-events resource subscriptions and notifications |
| `serv/watch_flow.go` | inline AxFlow validation, preview approval, bounded execution, and dispositions |
| `serv/mcp_oauth.go` | OAuth metadata, DCR, CIMD, PKCE token flow, MCP audience checks |
| `serv/auth_login.go` | OIDC device-code flow reused by builtin MCP OAuth |
| `serv/mcp_agent.go` | natural-language requests to the lead |
| `serv/cli_data.go` | direct data commands using account API credentials |
| `serv/mcp_config.go` | config and source-mode control-plane tools |
| `serv/config.go` | `MCPConfig` and `MCPOAuthConfig` |

## Testing Notes

Focused checks:

```bash
GOCACHE=/tmp/go-build go test ./cmd
GOCACHE=/tmp/go-build go test ./serv -run 'TestMCPLeadOnly|TestMCPModernAxDiscovery|TestCLIData|TestMCPOAuth|TestNewMCPAuthHandler'
```

Full service tests include packages that open loopback `httptest` servers and
database clients, so they may need to run outside restricted sandboxes.
