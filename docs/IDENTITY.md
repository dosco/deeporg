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

A user can sign in with zero memberships. Initial setup creates a first account and gives the first installation admin an explicit membership. Every membership can be revoked independently. Removing a membership retires its ID permanently. Adding the same user again issues a new membership ID. Role changes preserve the ID of the active membership.

Use `artifactUserID(ctx)` for the work owner and `workAccountID(ctx)` for the work account. In a directory-backed installation, persist both as `owner_id` and `account_id` and check both on every read and update. Where the feature stores a work namespace, check it in addition to the owner and account. Scope threads, messages, reviews, saved work, delivery receipts, and private follow-ups to the grant that created or received them. For service work, resolve the original membership and preserve its ownership. An explicitly delegated service uses its configured data identity and role within the owner's current source allowlist.

Use the compiler's identity variables for source rules. Memberships bind `$user_id` and `$account_id` to the numeric DeepORG user and account IDs. A provider’s issuer and subject identify the login. Its account claim scopes verified groups to the matching DeepORG account. Configure source row policies for tables shared by multiple accounts.

## Who can grant access

| Authority | What it controls |
| --- | --- |
| Installation admin | Login administration, account creation and membership administration, source and compiler role configuration, account source ceilings, which data roles can be used in account labels, and whether labels are required |
| Account admin | Membership and teams within one account, plus access label assignments. With a source ceiling configured, it can define labels within the sources and data roles delegated to that account |
| Compiler data role | Source operations, tables, rows, columns and filters available to a query |
| Team member, reviewer, or publisher | Participation in that team's work, review authority, or publication authority within the selected account |

Use the verified installation privilege for installation operations and the current membership's admin flag for account administration. Installation admins can administer an account's policy without a membership. Opening its work and querying its data still require an active membership and the applicable permissions. An account admin's membership role grants account administration and their label determines their role for source data when enforcement is enabled. Keep system and workflow capabilities under the centralized system-root policy and `core/featurecap`. Manage source capabilities in `core/sourcecap`.

## How source access is resolved

An account source ceiling and an access label each allow a named source for reads or for reads and eligible writes. The runtime applies the intersection of the account ceiling, the member's label when required, the source's own settings and capabilities, and the compiler role's rules. A label selects one configured non-admin role. A member can have one label per account. With required labels, an unassigned member has no source access and keeps access to permitted account features such as Inbox and reviews.

Use the compiler role's `blocked_operations` on a database table to remove write operations from that role. For an account label that reads Billing and Finance and updates Ops tickets, set the label's Billing and Finance sources to read and Ops to read and write. On the role's `tickets` table, block `insert`, `upsert`, and `delete`. Configure the Ops source's write mode to allow the intended updates. Trusted write filters and presets still come from the source's write mode.

The installation admin sets `source_ceiling`, `label_roles`, and `restricted`. A source value of `false` allows reads, `true` also allows eligible writes, and an omitted key excludes the source. A JSON `null` ceiling inherits installation source policy. An empty object blocks all sources. The ceiling applies even if labels are optional. In that mode the usual role selection stays in effect. Lowering a ceiling removes excess grants from stored labels. Removing a delegated role retires its labels and clears their assignments.

Users, accounts, memberships, source grants, delegated roles, labels, assignments, teams, team topics, and team rights live in private installation database tables. Account, label, and team descriptions live on their respective records. References to labels, teams, and membership IDs are scoped to the account. Source definitions live in encrypted `installation_sources` rows. Compiler roles and source access rules are stored as individually encrypted rows in `compiler_permission_rules`. Source credentials use encrypted references. DeepORG reconstructs the existing compiler configuration for the active configuration revision. The compiler uses the existing role matching, filters, presets, and trusted parameters. The installation configuration export still includes these settings in its YAML. Reads on the execution path load only the policy revision and the caller's effective source grants. Team metadata is loaded when a team-related feature needs it.

The console starts a new account with required labels and an empty ceiling. It stages account description, source limits, role delegation, labels, assignments, members, and team edits in a draft. **Apply changes** validates and commits the draft as one transaction. The same transaction records an audit event containing the effective changes, the acting user and membership where applicable, the revision, the time, and the optional change comment. A failed batch or stale revision leaves both grants and audit history as they were. Installation admins can read audit history for any account. Account admins can read the history of the account they manage.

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

Use `description` for the account description, `ceiling` for installation-admin settings, `remove_labels` to retire labels, `assignments` to change labels for existing membership IDs, `teams` to edit team metadata, and `team_members` for team membership and reviewer or publisher rights. A `null` assignment or team right removes that grant. An empty membership role retires the membership. Use `GET /api/v1/accounts/{id}/account-access?history=1` for audit history and follow `next_before` using `before`. Audit events store their changes as separate rows. Use `history_event=<id>` to read a page of details, then follow `next_after_change` using `after_change`. A large access change can be read a page at a time.

Account administration routes use one verified management scope. An installation admin can set account limits without a membership. An account admin can manage people and delegated access only in their selected account. The management permission check is separate from the compiler’s data-role check.

## Shared entry points for new features

| Need | Existing code to use |
| --- | --- |
| Verified auth and account selection | `auth/`, [identity.go](../serv/identity.go), and `workspaceRoute` / `authorizeWorkspaceRequest` in [workspace_http.go](../serv/workspace_http.go) |
| Account membership and data context | `workspaceContext`, `grant` and `localRecipient` in [workspace_directory.go](../serv/workspace_directory.go), and the policy in [workspace_policy.go](../serv/workspace_policy.go) and [workspace_access_store.go](../serv/workspace_access_store.go) |
| Work ownership | `artifactUserID`, `workAccountID`, `workOwnerScope` and `workOwnerAllowed` |
| Data access and discovery | The scoped GraphQL/MCP/REST paths, [request_source_access.go](../core/request_source_access.go), and `callerCatalogSnapshot` / `GetTableSchemaFor` for caller-visible metadata |
| Team reviews and publishing | `reviewRouteFor`, `reviewer`, `workspaceTeamMembership`, and the team permission checks in [human_review.go](../serv/human_review.go) and [metric_community.go](../serv/metric_community.go) |
| Background or delegated work | `backgroundWorkspaceMember` and `runOwnerContext` in [watch_runner.go](../serv/watch_runner.go), the existing review authority checks, and the stored work grant |
| Inbox and report follow-ups | [workspace_http.go](../serv/workspace_http.go), [notifications.go](../serv/notifications.go), and [thread_sources.go](../serv/thread_sources.go) |

Authorize an explicit account path before dispatch. Unprefixed work APIs are available only to a login with a single account in its membership history and a current grant to it. Only the unified Inbox combines account reads. Open and mark an item using its originating account. Use account-scoped SSE for authenticated subscriptions, and check a buffered result against the current access before exposing it. Use private, no-store responses for account data and policy reads.

Run queries and metadata discovery with the same verified account context. The source gate checks the compiled operation before execution and response-cache lookup, including nested and cross-source operations. Restricted schema views omit excluded sources. Federation's global schema endpoint requires unrestricted source scope. Shared connectors and caches still need caller-scoped authorization. Keep private system-table access behind the verified internal store context.

First-party teams and provider groups use separate authority. The same team reference in two accounts can refer to different teams. Resolve the account first and check the specific membership's reviewer or publisher right. Use the shared review and publishing paths. Team assignments alone grant no source access. A team review or a model suggestion cannot confer permission to run a query. Recheck the deciding team reviewer's authority before scheduling or continuation. Recheck the recipient and calculation scope before opening a delivered report, replaying its thread, or answering a follow-up. Sourced conversations also bind the effective source scope because a reply can use data outside the report. When the current scope differs, an accessible report opens a fresh conversation.

## Verification

Run `go test ./serv -run '^TestWorkspace'`, `go test ./core -run '^TestAccountSourceAccess'`, and `npm --prefix serv/web test`. Account-related changes should exercise a user in two accounts, stale versions, admin demotion or removal, re-enrollment with a fresh membership, and the same source and team names in distinct account scopes where applicable. Check a direct API call as well as the console controls.

With Luna and Jev credentials available, run `GJ_ACCOUNT_ACCESS_EVAL=1 bash scripts/agent-first-routine-eval.sh` for the source ceiling, Casey's three-source label and ticket update, account-admin label delegation, team routing, and cross-account revocation. Run the same script without the flag for the broader routine, delivery, private follow-up and background review lifecycle. Set `GJ_FIRST_ROUTINE_ACCOUNT=finance` to run that lifecycle in a separately created account.


Run the 5,000-table multi-account benchmark with:

```sh
go test ./serv -run '^$' -bench '^BenchmarkWorkspaceAccess5000Tables$' -benchtime=100x -count=1
```

The benchmark creates 5,000 physical SQLite tables and 100 accounts sharing the source. It times a scoped query, a label edit, and revocation with a warm query cache. It checks the returned account row, rejects a stale grant, and verifies that a second account still works. It also measures how long it takes to rebuild settings from an encrypted source row and 5,000 stored table rules. It reports the size of the settings row and the largest encrypted rule. Setup and the data seed are outside the timed sections. Record the machine and sample size with any timing comparisons.
