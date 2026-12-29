# Bot capabilities

Use **Setup → Capabilities** to manage installation definitions. Use **Bots → Capabilities** for personal and account definitions, recommendations and sign-in.

**Library** shows who manages each item, who can use it, which bots receive it and which connection it uses. Open an item to inspect its instructions or its provider and tool settings. **Catalog** lets you search templates by name, purpose or type. **Review template** opens an editable copy in **Add**. Saving a connector leaves it disconnected until its designated owner connects and chooses tools. Browsing never contacts a provider. Use **Add** to start from scratch. **Review** shows pending recommendations to account admins.

Open **Bots → Effective access** to see what you can use in a new web chat. Choose the primary bot or a custom bot, or open **Effective access** from a bot’s details. Switching the preview does not start or change a chat. Each row shows who manages the item and which bots receive it. For connectors you can see who connects, how many tools are selected and how many require approval. The preview checks saved settings without contacting the provider, so it cannot confirm that a sign-in still works. If the bot references a removed or restricted item, its name stays hidden.

For example, an account admin can add a support handbook skill for all custom bots, then add a ticket search connector for selected bots. In the bot editor, select the connector for the support bot. Each support agent connects their own ticket account and chooses the read tools to allow. The handbook is available to other custom bots. Ticket search stays with the selected bots.

## In chat

Open **Capabilities** beside the message box to see what the current bot can use. An @mention changes the preview for that message. The list separates setup steps from available tools and unavailable items. A capability outside your access label stays hidden even if you administer it elsewhere.

When a request needs a connection, the lead can offer a card for a connector already allowed on that bot. Review the provider address and permissions. OAuth returns to the same conversation for tool selection. **Continue in composer** puts the question back for you to edit and send. It never retries a call automatically. The return record contains identifiers and a sealed continuation. It doesn’t save your unsent draft.

Expand **This turn** under an answer to see loaded skills, instructions and references supplied as context, and tool outcomes. A proposed write still needs approval.

## Connection issues

A failed read, approved write or connection check can create an Inbox warning. A personal connection alerts its user. For shared credentials, DeepORG prefers the admin who connected the provider if they still have the role. Otherwise it selects another current admin at the same level. Setup delivery requires a current local setup admin with an Inbox. The Setup page also flags unhealthy installation connections, including when nobody has an eligible Inbox.

Warnings link to the affected connector. They omit chat content, arguments, provider responses and credentials. The same issue on the same connection generates at most one warning per recipient per UTC day. Reconnecting starts a new connection. Opening a preview or cancelling a chat doesn’t send a warning.

## What you can add

| Type | What it provides |
| --- | --- |
| Bot | A specialist you can select for a conversation. Bots cannot call other bots. |
| Skill | Instructions it can load for a particular task. Templates include shift handoff, metric investigation and customer briefing. |
| Instructions | Guidance on every matching turn, alongside the bot’s own instructions. |
| Knowledge | A saved copy of reference text. Paste text or import a text or Markdown file up to 8 KB. Changes to the original file do not sync. |
| Built-in tool | A rule limiting where **Save memories** or **Schedule follow-ups** is available. Existing server settings and permissions still apply. Removing a rule restores inherited access. |
| MCP connector | Selected tools from a remote server. The catalog includes OAuth templates for [Linear](https://linear.app/docs/mcp) and [Notion](https://developers.notion.com/docs/get-started-with-mcp). |

Only include text that everyone in the chosen audience may see. Instructions and knowledge go to the model and may appear in answers. Treat a built-in tool rule as a restriction. For example, limiting **Save memories** to custom bots removes it from the primary bot for that scope.

## The primary bot and specialists

The primary bot is fixed for each membership. New chats start there unless you explicitly choose a specialist. The primary bot has no capability record, and the old `/profiles/default` preference endpoint has been removed. A chat with no profile still receives the capabilities targeted to the primary bot or all bots.

Use **Add → Bot** for a specialist with instructions and up to eight selected capabilities. Use **New bot** for the full editor, including test questions, drafts, library skills and multi-account publishing. Both appear in **Capabilities → Library**. Open a submitted bot revision from **Review** to test it before publishing. Credentials and personal notes stay with their owners.

A bot’s target controls whether it appears in each eligible member’s picker. **Required** keeps it in the list. **Added by default** allows the member to remove it. **Available to add** requires the member to choose **Add to my bots**. Removing a bot from your list keeps your private notes. Account admins can suspend a shared bot for their account. The audience, suspension and assignment are checked again when a bot is used.

## Memory for one person and one bot

Open **Bots → Details** to change memory access. The choice belongs to your membership and current access label. Other users of a shared bot cannot change it.

| Mode | What the bot can recall |
| --- | --- |
| Private (initial setting) | Only your notes for this bot. |
| Selected | Its notes plus the personal memories you choose, up to 100. Editing a selected memory requires selecting it again. |
| Personal | Its notes plus your current and future private primary memories in this account and label. |
| Off | No saved notes. Saving stops and existing notes can still be deleted. |

Specialists can read personal memories only in ordinary web chats. They cannot edit them. The bot always saves to its own notes. Bot tests receive no notes. Routines can use their bot’s notes and never inherit personal memories. Settings affect future recall. They do not clear messages or remove text already included in a conversation.

## Who controls a capability

| Scope | Who manages the definition | Who can use it |
| --- | --- | --- |
| Installation | Setup admin | Members in any account |
| Account | Account admin or setup admin with account access | Everyone in that account or selected access labels |
| Personal | The current member | That membership in that account |

Each scope can hold up to 64 definitions created through Capabilities. The bot editor has a separate limit of 50 profiles and drafts per owner. A capability has a type, name, target and unique ID. DeepORG compares names within a type after Unicode normalization, case folding and whitespace normalization. It also matches MCP connectors by endpoint, so renaming one or changing its sign-in method cannot bypass an inherited target. The comparison ignores host capitalization, the default HTTPS port and trailing path slashes. Separate paths on one host can expose different services. The installation definition takes priority over the account definition, then the personal one. A lower level can add other definitions. If an admin adds an existing name or endpoint, the lower definition stays stored and is marked inactive. Removing the higher definition makes it available again.

The target belongs to the winning definition. DeepORG chooses the definition before it checks the target. An installation skill limited to custom bots therefore also reserves its name in ordinary chat. A bot cannot restore a shadowed skill by pinning its ID. This rule applies to definitions. It cannot identify equivalent skill text under another name or a provider exposed through different domains.

| Target | Primary bot | Custom bots |
| --- | --- | --- |
| Primary bot only | Yes | None |
| All custom bots | No | All |
| Selected custom bots | No | Only bots that pin the ID |
| Primary bot and all custom bots | Yes | All |

Up to eight selected extensions can be pinned to a bot. At publication DeepORG checks that each pin is still active, still targets selected bots and is available to the entire audience. If the target has changed, remove the stale pin in the bot editor before publishing. Changing a connector’s bot target, credential owner, write setting or audience clears all connections for that definition. The designated owner must reconnect and select tools again. To change a server or replace a skill body, create a new definition and review any bot pins.

Account admins can limit an account capability to specific access labels. A person needs a matching label even when they manage the definition or connection. A restricted item appears as **Manage only** for admins without that label. Other members without access cannot see it. A label restriction applies to every bot target, including the primary bot. A bot pinned to a restricted item can only be published to a matching audience. Removing a label assignment stops access on the next check. Deleting a label removes its grants. Reusing the label name or ID does not restore those grants. If the last label is deleted, nobody can use the item until an admin updates its audience.

The existing **Skills** library still supports Markdown import, personal instructions and publication to individual access labels. Its visible skills remain available on demand unless an installation or account extension reserves the same skill name. Use **Capabilities** for the four targets above. The installation’s lock on the `skill` artifact kind also blocks changes to managed skills.

## Recommending a definition

1. Create a personal capability and choose its target. Keep secrets out of all definition fields, including the URL.
2. In **Library**, open the personal item and select **Recommend for account**. Admins see a pending count on **Bots → Capabilities** and can inspect the submitted version and target. Other members cannot use the recommendation yet.
3. In **Review**, an admin checks the text or server and the requested bot target, chooses the audience, who connects and any initial tool limits, then selects **Approve for account** or **Decline**. A member can withdraw before approval. A stale version cannot be approved.
4. Approval moves the definition into account management. For a connector, it also disconnects the author’s personal grant. The designated owner starts a new connection and chooses the tools to allow. The original member cannot edit or remove the account definition. A declined definition stays personal and can be recommended again. Removing a member closes access to their pending recommendations, private definitions and connections. Rejoining creates a new membership.

## Who connects

Choose the credential owner independently of who manages the definition. Existing connectors default to **Each user**.

| Who connects | Where the option is available | What is shared |
| --- | --- | --- |
| Each user | Any scope | Each member signs in and chooses tools in Bots. The connection is private to that membership. |
| Account admin | Account or installation | An admin connects in Bots. Eligible users in that account share the connection and tools. Each account connects separately. |
| Setup admin | Installation | An admin connects in Setup. Eligible users across all accounts share the same provider account and tools. |

For example, a setup admin can add one ticket server for all accounts and choose **Account admin**. Operations and Finance can each connect their own external workspace. One account can disconnect without affecting the other. For a connector limited to the Support label, add it at the account level.

Only the designated owner can connect, select tools or disconnect. There is no fallback to another identity. Shared connections belong to the account or installation and can outlive the admin who set them up. For shared access, use a provider account with only the permissions the entire audience should have. DeepORG access labels control who may invoke the connector. The provider sees the shared identity and enforces its permissions.

## How admins limit access

In **Setup → Capabilities → Connections → Server policy**, setup admins choose one rule for the installation.

| Server policy | What members can do |
| --- | --- |
| Personal servers allowed (default) | Add a personal MCP server, connect and optionally recommend it. |
| Approved servers only | Save a proposal and recommend it. Only an installation or account definition can be connected. |
| Shared connections only | Use eligible admin connections. Personal servers and individual sign-ins are disabled. |

Changing this rule can block existing connections immediately. Saved selections can become available again when the rule is relaxed. The rule applies to MCP connectors. A member can still create a personal skill.

In **Tool permissions**, setup admins can limit an installation connector across all accounts. Account admins can further limit it for their account or set a limit for a connector they manage. An admin can also restrict tools while adding or approving a connector, before anyone connects. Enter up to 100 exact, case-sensitive tool names. With **Allow only listed tools** selected, an empty list blocks every tool. Clearing the checkbox restores inherited permissions. The credential owner selects up to eight eligible tools within those limits. For example, if setup allows `search` and `read_ticket` and the account allows only `search`, choosing `read_ticket` cannot enable it.

**Suspend** pauses a capability within the indicated scope. **Resume** preserves saved settings and credentials. An account admin cannot undo a setup suspension. **Manage saved connections** lets an admin revoke one connection or all connections for that connector in their scope. An account admin can suspend access to a setup-shared connection in their account. Only setup can revoke that shared credential. Revocation removes DeepORG access. An eligible owner can reconnect. Suspend first to prevent reconnection, and revoke provider consent separately if necessary.

## Checking a connection and reviewing activity

In **Connections**, open **Tools and settings**. The credential owner can use **Check connection** to list tools and compare the selected tools with the saved definitions. A check can refresh OAuth credentials. It never runs a tool. A manage-only admin can check an account connection without gaining permission to use it in chat.

Health reflects the latest recorded connection, check or call. There are no background probes. The last successful use comes from recent calls on this connection. If prompted to sign in again or review changed tools, disconnect and reconnect, then choose the tools again. Disconnecting a shared connection affects everyone who uses it.

**Activity** shows changes, checks and calls. Filter the current page or move to another page. Members see their own activity on visible capabilities. Account admins can also review shared capability activity for their account. Setup shows installation capability activity across accounts with member and bot identifiers removed from account events. Activity records metadata such as the tool name, outcome and elapsed time. It excludes prompts, arguments, results, provider error messages and credentials.

## Connecting an MCP server

Enter a public HTTPS Streamable HTTP endpoint without query parameters or embedded credentials. Choose OAuth, a bearer token, or public access. The installation needs a store encryption key. Use trusted servers and grant the minimum provider permissions needed. For read-only use, choose credentials that cannot write. Tool annotations are claims made by the server.

For OAuth, use a public client with the redirect URI `https://your-console.example/admin/setup` for **Setup admin** and `https://your-console.example/user/bots` for the other two modes. Leave the client ID blank if the authorization server offers dynamic registration. The console accepts optional space-separated scopes. Sign-in uses authorization code with S256 PKCE, resource discovery, issuer checks and refresh tokens when supplied. The browser must return in the same tab and account within ten minutes. The callback origin must be HTTPS or a local development origin.

Open **Set up connection** from the library. Choose up to eight tools per connection. By default, only tools explicitly marked read-only and without a destructive hint are eligible. A change to the tool schema, description or read-only hint requires reconnecting. **Disconnect** removes the local grant. Revoke the app at the provider to withdraw the provider's consent too.

The lead can call selected read tools in its owner’s ordinary web chats, custom bot chats and tests of their own or published bots. Testing someone else’s unpublished draft cannot use the reviewer’s connections. Arguments go to the provider and results go to the model. Connector tools stay out of worker agents, routines, service-identity runs, sourced report threads and incoming MCP calls that reuse a web thread. A turn with connector context is private for ordinary thread sharing. Results can remain in the original conversation after disconnecting. Local commands are unsupported.

## Approving an external write

1. A setup admin or account admin enables **Allow write tools with approval** on a connector they manage. A member can recommend a personal connector for account approval. Personal definitions always stay read-only. The server must require human approvals (`agent.write_approval` set to `required`) and explicitly enable `connector.write` in `system.capabilities`. This permission is off by default and independent of incoming GraphQL mutations. Read-only and held-writes-only agents cannot send these writes.
2. The connection owner chooses the tools marked **Write · approval required**. Tools with an absent or false read-only hint or a destructive hint require approval. For a shared sign-in, every eligible chat owner can authorize changes as that provider account. Limit the audience and allowed tools accordingly.
3. In an ordinary web chat, ask the lead or a custom bot for a change. The proposal waits for the chat owner in chat or Inbox. Account approval of a connector never authorizes an individual write. Bot tests, background runs and delegated agents cannot propose connector writes.
4. Check the server, connection scope, tool and exact JSON arguments. Choose **Reject** or **Approve and send**. No trial write runs. The approval record contains the arguments. Activity contains only metadata.

Each approval expires and can be claimed once. DeepORG checks current account membership, bot access, permissions, connection and tool definition before sending. If access or the tool changed, review a new proposal. A network failure can leave the provider outcome unknown. Check the provider before trying again. DeepORG does not automatically resend the change.

## Implementation

The account route is `/api/v1/accounts/{id}/agent/profiles/extensions`. The setup route is `/api/v1/setup/extensions`. GET lists definitions, the `catalog` templates, `kinds`, `writes_enabled`, editable scopes and eligible reviews. Set `write_mode` to `approval` to enable write proposals on a shared connector and `read` to restore read-only access. POST accepts one action. Use the definition `version` for review or changes and the grant `revision` for connection changes. The `credential_scope` field accepts `personal` (the default), `account` or `installation`. To restrict an account item, submit `audience` set to `labels` with `label_ids` and the current `access_revision` from `label_options`. Set `audience` to `all` to explicitly remove a restriction. Omitted settings stay unchanged on update. The API returns neither tokens nor the PKCE verifier. The console receives scoped change notifications, then requests an updated directory under the current membership. Only reviewers receive hints about the account queue. An author also sees changes to their own submission.

Use `GET ?view=activity` with `before` for older events, or `GET ?view=connections&id=…` with `after` for managed connections. Pass the returned `next` cursor to continue. Policy edits and bulk revocation use `rule_version`. Single revocation uses the opaque `owner` and `stamp` from the connections page. A stale stamp cannot revoke a replacement connection.

- `serv/capability_rules.go` registers kind-specific validation and lead behavior and intersects installation and account rules. `serv/capability_connections.go` handles scoped grant management. `serv/capability_activity.go` records metadata and checks connection health.
- `serv/lead_extension_store.go` owns scope ordering, targets, private definitions and encrypted grants. `serv/lead_extension_policy.go` checks the credential owner and access labels. `serv/lead_extension_review.go` uses the existing publication transitions, active membership checks and account lock.
- `serv/lead_extension_http.go` checks access and dispatches commands. `serv/lead_extensions.go` attaches the resolved skills and tools to the lead. Register new types in the kind registry and add their editor fields. Keep ownership, targeting and recommendations common.
- `serv/connector_mcp.go` uses Ax for discovery and calls with a bounded HTTP transport. A server that advertises only earlier versions at discovery uses the initialization handshake. The client requests session cleanup after each stateful operation. `serv/connector_oauth.go` uses MCP metadata discovery and Go OAuth with Ax's S256 challenge helper. The continuation is sealed separately from the public state.
- `serv/bot_capability.go` resolves the picker, assignments, audience checks and published profiles. `serv/bot_memory.go` keeps consent and private notes scoped to the person, account, label and bot.
- Bot metadata stores `extension_ids`. Existing `skill_ids` retain the library's publication checks. Credentials stay in private installation storage and never travel with bot definitions.

### Bot API

Use `kind: "bot"` with `name`, `content`, an optional `description` and a `target` of `required`, `default` or `available`. Pass selected capabilities in `bot.extension_ids`. The account endpoint accepts `assign` and `unassign` with `id` and `version`. Directory entries with `profile_backed` use the bot editor for content and revision management. Their audience follows the reviewed profile revision. Use `rule_version` for account distribution changes.

GET `/api/v1/agent/profiles/{id}/memory?choices=1` lists eligible personal notes and their opaque `selection` keys. POST `{"mode":"selected","selected":["…"]}` to that memory endpoint. Other modes are `private`, `personal` and `off`. Keep note changes and mode changes in separate requests.
