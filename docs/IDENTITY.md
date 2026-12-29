# DeepORG identity and permissions

This is the implementation guide for features that touch authentication, accounts, source data, or human review. The [account operator guide](../website/content/start/accounts.md) describes the console and API. The [agent guide](../AGENTIC.md) describes the work and review flows.

Use a fresh installation store for this access format. Keep older stores, their keys, and their matching binaries together. The previous user directory and access policies are not migrated. Connected business databases can stay where they are.

## Identity and ownership

| Identifier | Scope and lifetime | When to use it |
| --- | --- | --- |
| User ID | One DeepORG user across every account in this installation | Directory, account switcher, inviting a known user |
| Account ID | One account in the installation | API path, work scope, source ceiling |
| Membership ID | One grant to one user in one account | Work ownership, label assignment, team rights, recipients and consent |
| Credential identity | One verified external identity or one local login instance | Sign-in, account directory lookup, checking local background authority |
| Source identity | The user and namespace expected by a connected source | Database filters, role queries and session identity |
| Team reference | A stable `team:<id>` within one account | Review destinations and team definitions |

The directory owns the three numeric IDs in `workspace_users`, `workspace_accounts`, and `workspace_members`. HTTP serializes them as decimal strings. Keep that precision in JavaScript and pass the same strings back.

A verified external issuer and subject map to one login. A direct installation-signed JWT without an issuer uses a separate authority. A local password reset keeps the credential instance. Deleting and recreating a local login creates a new instance and DeepORG user ID, even when it uses the same email. Use an email to find an eligible local teammate within the selected account after verifying their login instance.

DeepORG checks admission separately from sign-in provider verification. An existing local login, a verified external identity with membership history, an explicitly configured installation-admin identity, or an active invitation allows sign-in. A directory entry created before the person joined any account still requires an invitation. An external invite requires the provider to verify the invited email. The stable credential key remains issuer and subject. An eligible external person can verify their login before accepting. The directory and work APIs require an enrolled identity. Acceptance of the single-use invitation grants the membership and creates the DeepORG user if they are new.

A user can sign in with zero memberships. Initial setup creates a first account and gives the first installation admin an explicit membership. Every membership can be revoked independently. Removing a membership retires its ID permanently. Adding the same user again issues a new membership ID. Role changes preserve the ID of the active membership.

Use `artifactUserID(ctx)` for the work owner and `workAccountID(ctx)` for the work account. In a directory-backed installation, persist both as `owner_id` and `account_id` and check both on every read and update. Where the feature stores a work namespace, check it in addition to the owner and account. Scope threads, messages, reviews, saved work, delivery receipts, and private follow-ups to the grant that created or received them. For service work, resolve the original membership and preserve its ownership. An explicitly delegated service uses its configured data identity and role within the owner's current source allowlist.

Use the compiler's identity variables for source rules. Memberships bind `$user_id` and `$account_id` to the numeric DeepORG user and account IDs. A provider’s issuer and subject identify the login. Its account claim scopes verified groups to the matching DeepORG account. Configure source row policies for tables shared by multiple accounts.

## Who can grant access

| Authority | What it controls |
| --- | --- |
| Installation admin | Login administration, account creation and membership administration, source and compiler role configuration, account source ceilings, and which data roles can be used in account labels |
| Account admin | Membership and teams within one account, plus access label assignments. It can define labels within the sources and data roles delegated to that account |
| Compiler data role | Source operations, tables, rows, columns and filters available to a query |
| Team member, reviewer, or publisher | Participation in that team's work, review authority, or publication authority within the selected account |

Use the verified installation privilege for installation operations and the current membership's admin flag for account administration. Installation admins can administer an account's policy without a membership. Opening its work and querying its data still require an active membership and the applicable permissions. An account admin's membership role grants account administration and their label determines their role for source data. Configure a dedicated administrative role in `identity.admin_roles`. The built-in `user` and `anon` defaults cannot grant administration. Keep system and workflow capabilities under the centralized system-root policy and `core/featurecap`. Manage source capabilities in `core/sourcecap`.

## How source access is resolved

A managed account grants source access through one assigned label per membership. The compiler checks the intersection of the account ceiling, the label's source permissions, the source policy, and the applicable data role. An unassigned member can keep permitted Inbox and review access.

A label uses a configured non-admin role or explicitly selects **Verified identity roles**. The latter uses verified claims or the compiler's role query and limits the result to the account's delegated non-admin roles. The API value for this option is `@identity`. For these labels, role lookups take parameters from verified identity and installation configuration. Subscriptions recheck a database-resolved role and require a new subscription if it changes. A data role can grant compiler permissions without granting administration rights.

Use the compiler role's `blocked_operations` on a database table to remove write operations from that role. For an account label that reads Billing and Finance and updates Ops tickets, set the label's Billing and Finance sources to read and Ops to read and write. On the role's `tickets` table, block `insert`, `upsert`, and `delete`. Configure the Ops source's write mode to allow the intended updates. Trusted write filters and presets still come from the source's write mode.

The installation admin sets `source_ceiling` and `label_roles`. A source value of `false` allows reads, `true` allows eligible writes, and an omitted key excludes the source. An empty ceiling blocks all sources. Lowering a ceiling removes excess grants from stored labels. An account admin can set `default_label` for newly added memberships. It is copied as an explicit assignment when a member joins. Changing the default leaves existing assignments intact.

Users, accounts, memberships, source grants, delegated roles, labels, assignments, teams, team topics, and team rights live in private installation database tables. Account, label, and team descriptions live on their respective records. References to labels, teams, and membership IDs are scoped to the account. Source definitions live in encrypted `installation_sources` rows. Compiler roles, source access rules, and manual table, relationship, and function overrides are stored as individually encrypted rows in `compiler_permission_rules`. Source credentials use encrypted references. DeepORG reconstructs the existing compiler configuration for the active configuration revision. The compiler uses the existing role matching, filters, presets, and trusted parameters. The installation configuration export still includes these settings in its YAML. Reads on the execution path load only the policy revision and the caller's effective source grants. Team metadata is loaded when a team-related feature needs it.

A new account starts with an empty ceiling. After connecting a source, open Account access and teams to set the ceiling, create a label, and assign it to the people who need data. Existing memberships that relied on inherited access need an explicit label. The editor stages account description, source limits, role delegation, labels, assignments, members, and team edits in a draft. **Apply changes** validates and commits the draft as one transaction. The same transaction records an audit event containing the effective changes, the acting user and membership where applicable, the revision, the time, and the optional change comment. A failed batch or stale revision leaves both grants and audit history as they were. Installation admins can read audit history for any account. Account admins can read the history of the account they manage.

Use `GET /api/v1/accounts/{id}/account-access` for the current revision and editor data. The member list is paginated by `after_user`. The response returns `next_after_user` and the assignments and team rights for that page. Use `PATCH` on the same path with the revision and a batch of changes. The response returns the committed revision. Omitted fields leave existing records intact. The server checks writer authority and the expected version under the same lock as membership changes. Clients should refresh and reapply their edits after a conflict.

```json
{
  "version": "revision-from-get",
  "comment": "Grant Casey access to the Finance reports",
  "labels": [
    {"id": "billing_reader", "name": "Billing reader", "description": "Read Finance reports", "role": "user", "sources": {"billing": false}}
  ],
  "memberships": [{"user_id": "42", "role": "member", "label_id": "billing_reader"}]
}
```

Use `default_label` for the label assigned to new memberships. An empty string clears the default. Use `description` for the account description, `ceiling` for installation-admin settings, `remove_labels` to retire labels, `assignments` to change labels for existing membership IDs, `teams` to edit team metadata, and `team_members` for team membership and reviewer or publisher rights. A `null` assignment or team right removes that grant. An empty membership role retires the membership. Use `GET /api/v1/accounts/{id}/account-access?history=1` for audit history and follow `next_before` using `before`. Audit events store their changes as separate rows. Use `history_event=<id>` to read a page of details, then follow `next_after_change` using `after_change`. A large access change can be read a page at a time.

Account administration routes use one verified management scope. An installation admin can set account limits without a membership. An account admin can manage people and delegated access only in their selected account. Setup and account management resolve installation authority from the verified login. Configuration, security, and runtime roots can use that authority on a management-only operation. The compiler checks the resolved roots, and a request that mixes installation management and source data uses the membership’s data privileges.

Account invitations use the same management scope and account lock as membership changes. They expire after seven days. Issuing another link for the same email in the same account replaces the previous link. Store the token hash in the private access store and return the secret only when issuing the link. List requests and audit records use the invitation ID. Acceptance rechecks the issuer's current authority, the invited identity, the label's role and source limits, and whether the selected team is active. Demoting or removing an account admin retires the pending invitations they issued through that membership. The transaction consumes the invitation and saves the account role, explicit label, optional ordinary team membership, and audit event together. No label on the invitation means no source grants, even if the account has a default label. An already-enrolled member keeps their existing grants. A new password login always has the regular installation role.

Setup stages installation-wide table visibility changes across databases. The editor sends the revision from `GET /api/v1/setup/details` with the changes and comment in `PATCH /api/v1/setup/access`. DeepORG writes the new compiler configuration and audit record together. A conflicting revision requires a refresh before applying the draft. Changing a table with existing data-role rules to admin-only or hidden requires a single `deeporg config apply` that explicitly updates both its visibility and rules.

## Shared entry points for new features

| Need | Existing code to use |
| --- | --- |
| Verified auth and account selection | `auth/`, [identity.go](../serv/identity.go), and `workspaceRoute` / `authorizeWorkspaceRequest` in [workspace_http.go](../serv/workspace_http.go) |
| Account membership and data context | `workspaceContext`, `grant` and `localRecipient` in [workspace_directory.go](../serv/workspace_directory.go), and the policy in [workspace_policy.go](../serv/workspace_policy.go) and [workspace_access_store.go](../serv/workspace_access_store.go) |
| Account invitations and admission | [workspace_invites.go](../serv/workspace_invites.go) and [workspace_invites_http.go](../serv/workspace_invites_http.go) |
| Work ownership | `artifactUserID`, `workAccountID`, `workOwnerScope` and `workOwnerAllowed` |
| Data access and discovery | The scoped GraphQL/MCP/REST paths, [request_source_access.go](../core/request_source_access.go), and `callerCatalogSnapshot` / `GetTableSchemaFor` for caller-visible metadata |
| Team reviews and publishing | `reviewRouteFor`, `reviewer`, `workspaceTeamMembership`, and the team permission checks in [human_review.go](../serv/human_review.go) and [metric_community.go](../serv/metric_community.go) |
| Background or delegated work | `backgroundWorkspaceMember` and `runOwnerContext` in [watch_runner.go](../serv/watch_runner.go), the existing review authority checks, and the stored work grant |
| Document sharing and collaboration | [Audience and access checks](../serv/document_share.go), [revisions and evidence](../serv/document_store.go), [edits](../serv/document_edit.go) and [form approvals](../serv/document_action.go) |
| Read-only thread sharing | [thread_shares_http.go](../serv/thread_shares_http.go), [thread_shares.go](../serv/thread_shares.go), [thread_disclosure.go](../serv/thread_disclosure.go) and the [compiled read check](../core/shared_read.go) |
| Inbox and report follow-ups | [workspace_http.go](../serv/workspace_http.go), [notifications.go](../serv/notifications.go), and [thread_sources.go](../serv/thread_sources.go) |

Authorize an explicit account path before dispatch. Unprefixed work APIs are available only to a login with a single account in its membership history and a current grant to it. Only the unified Inbox combines account reads. Open and mark an item using its originating account. Use account-scoped SSE for authenticated subscriptions, and check a buffered result against the current access before exposing it. Use private, no-store responses for account data and policy reads.

The console includes an opaque access revision in account-scoped bootstrap responses. Account-aware caches use it along with the verified account and membership. When the console refreshes bootstrap and sees the revision change, it fetches a fresh catalog and closes details from the previous view.

Run queries and metadata discovery with the same verified account context. The source gate checks the compiled operation before execution and response-cache lookup, including nested and cross-source operations. The mutation compiler checks the operation and columns for each changed table and applies target row filters. Relationship changes fail closed where a driver cannot preserve the target row or column policy. Catalog cards, schema lookups, and introspection use the compiler's read policy. They omit excluded sources, unreadable tables and columns, and catalog relationships that refer to hidden metadata. Federation's global schema endpoint requires unrestricted source scope. Keep private system-table access behind the verified internal store context.

First-party teams and provider groups use separate authority. The same team reference in two accounts can refer to different teams. Resolve the account first and check the specific membership's reviewer or publisher right. Use the shared review and publishing paths. Team assignments alone grant no source access. A team review or a model suggestion cannot confer permission to run a query. Recheck the deciding team reviewer's authority before scheduling or continuation. Recheck the recipient and calculation scope before opening a delivered report, replaying its thread, or answering a follow-up. Sourced conversations also bind the effective source scope because a reply can use data outside the report. When the current scope differs, an accessible report opens a fresh conversation.

[Documents](DOCUMENTS.md#sharing-and-collaboration) start private. Only the owner can grant another current membership in the same account access to a specific report or to live revisions starting at the shared revision. Check the owner's scope, the current grant and both people's authorization for the cumulative read evidence. Keep originating chats private. Run queries and form actions as the caller. A grant replacement invalidates pending approvals tied to the earlier grant. Document writes compare the audience version and the revision in the same transaction. [Cursor streams](../serv/document_presence.go) check live access and publish only positions on the current revision. Bind each tab to the account, membership, namespace, document and grant. Keep these sessions out of staged services, reports and the store.

[Document conversations](DOCUMENTS.md#document-conversations) use the caller's existing private chat. [Resolve the selection](../serv/document_chat.go) from a saved revision and bind its location, period and inputs to the current account, membership, authorization scope and document grant. Check access again when loading context, returning an answer, recovering a turn or reading the thread. Only the same authorized selection may reuse a protected answer as model history. Keep answer fragments out of streamed progress and use a placeholder for generic history, event replay and exports. Editing requires current edit rights and the existing revision and audience checks. A selection never grants source write access.

Only the web thread creator can [share a conversation](proposals/shared-thread-access.md). Resolve the recipient to an active membership in the same account. Ordinary sharing requires both people to retain the audited access through the cutoff. For a summary or an explicit exception, bind approval to one recipient, the exact text, cutoff and account policy revision. Recheck the creator against all dependencies and the reader against the normally visible portion on every page. Keep the exception separate from data permissions, thread ownership, other recipients and later messages. A new membership cannot inherit a retired link. The installation can protect sources or disable exceptions with `threads.no_disclosure`.

## Verification

Run `go test ./auth/... ./core/... ./serv/... ./cmd/...` and `npm --prefix serv/web test`. For focused access coverage, run the workspace tests in `serv`, plus `TestCatalogAndSchemaUseCallerPermissions`, `TestAccountSourceAccessChecksEveryRootBeforeWriting`, and the scoped role and subscription tests in `core`. The workspace cases cover verified login mapping, account administration, stale policy revisions, revocation, and re-enrollment. The catalog cases compare the same caller across different memberships with a warm cache and check for disclosure through table cards, columns, relationships, and introspection.

With Luna and Jev credentials available, run `GJ_ACCOUNT_ACCESS_EVAL=1 bash scripts/agent-first-routine-eval.sh` for the source ceiling, Casey's three-source label and ticket update, account-admin label delegation, team routing, and cross-account revocation. Run the same script without the flag for the broader routine, delivery, private follow-up and background review lifecycle. Set `GJ_FIRST_ROUTINE_ACCOUNT=finance` to run that lifecycle in a separately created account.

Run `GJ_ACCOUNT_INVITE_EVAL=1 bash scripts/agent-first-routine-eval.sh` to test the Finance and Ops invite flows, revocation, distinct labels, and approved routine delivery to the same login in both accounts. This uses isolated SQLite fixtures and the live Luna and Jev services.


Run the 5,000-table multi-account benchmark with:

```sh
go test ./serv -run '^$' -bench '^BenchmarkWorkspaceAccess5000Tables$' -benchtime=100x -count=1
```

The benchmark creates 5,000 physical SQLite tables and 100 accounts sharing the source. It times a scoped query, a label edit, and revocation with a warm query cache. It checks the returned account row, rejects a stale grant, and verifies that a second account still works. It also measures how long it takes to rebuild settings from an encrypted source row and 5,000 stored table rules. It reports the size of the settings row and the largest encrypted rule. Setup and the data seed are outside the timed sections. Record the machine and sample size with any timing comparisons.
