# DeepORG identity and permissions

This is the implementation guide for features that touch authentication, accounts, source data, or human review. The [account operator guide](../website/content/start/accounts.md) describes the console and API. The [agent guide](../AGENTIC.md) describes the work and review flows.

For proposed changes, see [Simplifying permissions](proposals/permissions.md) and its [four-phase implementation plan](proposals/permissions-plan.md). The rules below describe the current system.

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

## Who sees what in a conversation

See [Bots, threads and tasks](THREAD-TASKS.md) for the implementation and tests. A primary bot belongs to one account membership. The server records the speaker separately from the human who initiated the work. Adding a bot to a conversation gives it no access to the owner's private chat, notes or data.

Three permissions answer three different questions.

| Permission | What it lets you do |
| --- | --- |
| Conversation membership | Read the human messages posted since you joined, including questions addressed to bots. Treat anything you type in the shared composer as visible to the group. |
| Access to a particular bot | Ask an active participant if you can post and use the bot. Only the owner can address their primary bot. Each bot has its own audience. Joining a conversation does not give you access to its bots. |
| Access to data | Determines which facts a bot can use for you. A teammate with wider access cannot lend it to you by joining or asking a question. |

For example, you and Sam can use the Orders bot. Both of you can see order counts. Only you can see discounts. If you ask for both, the bot can post the count for everyone and show the discount under **Only visible to you**. **Continue privately** keeps your next question and its answer private. If Sam asks the same question, Sam gets no discount. If Sam cannot use the bot at all, the bot can answer you privately and Sam still sees your original question.

Choose **Who can see this?** beside a message or bot reply to check its current readers. Leaving and rejoining gives someone a fresh starting point. The service checks access again when reading a bot reply. Losing access can make an old answer unavailable. It cannot erase something a person has already read or copied. See [how bot replies are checked](proposals/continuous-threads.md#implementation-checkpoint).

## Who sees what in a document

The same rule applies to [live documents](DOCUMENTS.md#sharing-and-collaboration). Sharing lets Sam join the document. Sam’s data permissions still decide which sections Sam can read. If the order count and the discounts use separate queries, you both see the count and only you see the discounts. The owner can choose fewer sections and preview Sam’s access before sharing.

In a section’s menu, **Who can see this?** shows the owner which people can currently open the section. Other participants see the access rules. If you both edit a shared note, you both see the saved text. Check what you paste into it, just as you would before posting in a shared thread. **Ask privately** opens a personal chat using only the parts you can see. The question and reply stay in that chat. Saving an edit makes it visible to the people who can read that section.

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

The installation admin sets `source_ceiling` and `label_roles`. A source value of `false` allows reads, `true` allows eligible writes, and an omitted key excludes the source. An empty ceiling blocks all sources. Lowering a ceiling removes excess grants from stored labels. An account admin can set `default_label`. A direct enrollment that omits the profile uses the current default. When an invitation explicitly uses the default, the review records the concrete profile ID. No data access is an explicit empty assignment. Changing the default leaves earlier invitations and assignments pinned to their original choice.

Users, accounts, memberships, source grants, delegated roles, labels, assignments, teams, team topics, and team rights live in private installation database tables. Account, label, and team descriptions live on their respective records. References to labels, teams, and membership IDs are scoped to the account. Source definitions live in encrypted `installation_sources` rows. Compiler roles, source access rules, and manual table, relationship, and function overrides are stored as individually encrypted rows in `compiler_permission_rules`. Source credentials use encrypted references. DeepORG reconstructs the existing compiler configuration for the active configuration revision. The compiler uses the existing role matching, filters, presets, and trusted parameters. The installation configuration export still includes these settings in its YAML. Reads on the execution path load only the policy revision and the caller's effective source grants. Team metadata is loaded when a team-related feature needs it.

A new account starts with an empty ceiling. After connecting a source, open People & access to set the ceiling and assign access profiles to the people who need data. An access profile is an account access label. The editor stages account description, source limits, role delegation, profiles, assignments, members, and team edits in a draft. **Review changes** calculates the account policy impact without applying it. **Apply changes** validates and commits the draft as one transaction. The same transaction records an audit event containing the changes, the acting user and membership where applicable, the revision, the time, and the optional change comment. Installation admins can read audit history for any account. Account admins can read the history of the account they manage.

Use `GET /api/v1/accounts/{id}/account-access` for the current revision and editor data. The member list is paginated by `after_user`. The response returns `next_after_user` and the assignments and team rights for that page. Use `PATCH` on the same path with the revision and a batch of changes. The response returns the committed revision. Omitted fields leave existing records intact. The server checks writer authority and the expected version under the same lock as membership changes. Clients should refresh and reapply their edits after a conflict.

Open a person under **People** to see and edit their account role, access profile and team responsibilities together. Source eligibility shown to an admin depends on the person's data role and the compiler's table and row rules.

Send the same draft to `POST /api/v1/accounts/{id}/account-access/preview`. It returns the total number of affected members and up to 50 examples. Examples include changes to data roles, source eligibility and team rights that still apply. The preview also reports pending invitations affected by changes to issuer authority, profiles or teams. Send its `review` value with the original draft when applying it. The server binds the review to the actor, account, draft, governing revisions and affected invitation IDs. Changes to bot and knowledge audiences, schedules, approvals and shares may require separate checks.

Open **My access** in the account switcher to see your role, profile, eligible sources, team responsibilities and time-limited work. Its account routes are `GET /access/me` and `POST /access/explain` under `/api/v1/accounts/{id}`. To check a visible keyed row, send `database`, `table`, a string `id` and the `update` or `delete` action. The check uses the caller's current row policy. Mutations still validate their own inputs and preconditions.

Account admins can use **Who has source access?** to look up source eligibility or **Review standing access** to compare profiles with the same configured data rules and find team reviewers and publishers. When the audit history shows that a current team grant predates the latest recorded profile change, the review marks it as retained. Call the account access endpoint with `source=<name>` or `review=standing`. Follow `next_after_user` with the returned `revision`. A matching profile can still have a separate bot or knowledge audience.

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

Setup stages installation-wide table visibility changes across databases. In the data-role editor, **Preview row restrictions** shows which additional restrictions the draft carries through relationships. Core evaluates the draft against the discovered schema without querying business rows or applying the draft. The table visibility editor sends the revision from `GET /api/v1/setup/details` with the changes and comment in `PATCH /api/v1/setup/access`. DeepORG writes the new compiler configuration and audit record together. A conflicting revision requires a refresh before applying the draft. Changing a table with existing data-role rules to admin-only or hidden requires a single `deeporg config apply` that explicitly updates both its visibility and rules.

## Ask the Permissions Agent

Open **Accounts and access** in the console. When the agent is configured, type a question or a job under **What do you need to do?** and choose **Check access and preview**. For example, “Give Casey the Ticket status report for one hour and one use. Keep the profile unchanged.” The panel checks the selected account without reading or adding to a chat.

If the agent asks a question, answer with the missing detail. You can also choose **Change details** on an unconfirmed proposal and say “Actually, make it 20 minutes.” Editing clears the old preview. The panel checks your original words and correction together, without sending back previous agent replies or private results. Review the new limits before confirming.

When the installation configures [an Ax selection profile](../CONFIG.md#optional-ax-decision-models), the panel uses it for common lookups unless `agent.selection.permissions` is false. It receives eligible questions and a description of the proposed lookup. Only the service can verify the answer.

You can ask which of your bots can save memories for you. The panel checks the named bots in one lookup and shows a verified setting for each bot in your next interactive chat. A general question checks up to eight available bots, including the primary bot. If there are more, name the ones you want to compare. Those results apply only to you.

You can also ask about a waiting access request in your own words. The panel opens your pending requests and shows the scope before you decide. The agent cannot read the private request or submit the decision. A change to a whole profile names the standing scope and offers a separate confirmation for approval.

An admin can name an active published report and use the part of a teammate’s email before the @ sign if both match uniquely. When an account has more than 100 members or the contact list is incomplete, use the full email or membership ID. If the first page of 50 managed entries is incomplete, use the report ID. Relative durations run from preview time. The displayed deadline stays fixed while the request awaits approval.

You can also open a private Lead chat or choose the access question from **My access**, **Account access and teams**, or **Bots → Effective access**. Describe the job, person, or proposed change. For example, ask “What access would a scheduled check of ticket 42 need through Friday?” or “What stops if Support loses write eligibility on Ops?”

The Lead asks the Permissions Agent for facts and a draft. A member can inspect their own access, caller-visible schema and records, and saved interactive bot capabilities. Account admins can also look up another membership’s assigned profile, recorded reason for that assignment, known bounded dependencies, and observed usage. For onboarding, name the relevant team and duties. The agent can compare configured peer profiles and source eligibility. Peer assignments and usage inform the review. They cannot establish which business records a person needs or whether an unobserved right is unused.

A review card shows the exact scope, recipient, deadline or use limit, effects the service could verify, and who can decide. Use **Request approval** to send that card to Inbox. When you can decide a personal or bounded change, the access panel offers an explicit approval. It files the request, checks that the current Inbox item matches the displayed title and effects, then submits your decision with the current approval hash. An interrupted decision needs a check in Inbox. Changes to a shared profile go through a separate Inbox confirmation. Inspecting or simulating leaves access alone. The decision uses the current approver’s rights and reruns the bound domain checks. If a job could propose a change to business data, that exact change still requires its own decision.

The agent can draft bounded record work, including a guarded one-field transition, work attached to an eligible schedule you already own, temporary access to a published fixed report, and revocation of an eligible bounded grant. For a read check, the card identifies the source, table, fields and any record key. A compiler preflight leaves row visibility unresolved. A successful record check verifies the caller can read those fields now and omits the returned values.

For a private report, an account admin can open **Let a teammate request this report** on an active report and share the suggested question. It includes the report ID and reviewing membership. The member can paste that question into a private chat in the same account and specify the reason, deadline and number of opens. The reviewing admin sees the report definition. A person requesting access for themselves needs a different admin to approve it. The review uses the existing approval and notification settings.

An account admin can preview assigning or retiring a profile, or changing one source setting on a profile. A transfer can remove a single review or publishing right while retaining team membership. For example, “Move Casey to Finance and remove the Escalations review right. Keep Casey on that team.” Check the retained rights in the same preview. Profile changes are permanent until edited again. A source change affects every current and future member of the profile. The planner rejects extra fields such as a deadline, use limit or individual recipient on a shared source edit. Check the card against the job before sending it. If the card is broader than the job, ask for a narrower draft or decline it in Inbox.

Current previews cover account policy, invitations, and bounded grants where applicable. Arbitrary jobs, provider privileges, and restrictions such as preventing all exports need checks from the systems that enforce them. Usage records cover observed access. They cannot establish all future dependencies. A later policy revision can require a fresh preview. Account and membership eligibility still apply when reopening the chat or Inbox decision.

Access drafts carry a purpose into the grant or profile audit history. Model calls can only inspect and draft. The account-scoped `POST /access/requests` accepts the preview’s draft and review value following a console action. The approved command uses the existing account or bounded grant planner and commits only through the authorized approval handler. The console checks current authority to read and decide management approvals. Permission tools and private answers are confined to eligible private Lead turns and the standalone access panel in the console. The panel accepts an account-scoped agent request with `permissions_only: true` and an instruction. It has no business tools and does not accept a thread or history. A follow-up that uses a private permission answer receives the same protection, even if it makes no new tool call.

### Asking about past permission changes

In your private web chat, ask the lead “Which temporary report grants did I issue recently?” or “Was a use claimed?” The lead sends its existing data worker a read-only question about [`gj_access_history`](../serv/permission_history.go). The worker can discover the query and its limits in `help:gj_access_history`. The service rechecks the signed-in membership, account policy, configuration and root permissions at read time. It also protects the answer with the permission review rules for private chat. A standalone worker, a scheduled job or a bot task cannot open the view.

During that lookup, the worker sees only the history guide and can query only the history view. The lead can explain the answer or prepare a permission preview. It cannot pass the answer to a business query, memory, scheduled job, document or connector. The chat keeps a placeholder in ordinary conversation history. When you ask about an earlier private answer, the lead can request it again within the chat history window. The service checks that the chat is still private and your membership and policy still match. You can continue with unrelated work in the same chat.

Members can see actions they took under their current membership. Account admins can also see account changes and managed report activity in the selected account. Another person's private record, section and bot grants stay private. Use membership IDs to distinguish people. Filtering by `current_team` requires an account admin and the exact team ID. It checks the actor against **today's roster**. It cannot establish who belonged to the team on an earlier date.

The view checks the latest 100 eligible events from each of the account and grant journals before applying query filters. It returns UTC dates, actions, kinds, participant membership IDs and evidence, with change counts for account edits. A report grant shows its recorded name, expiry and use limit. The opaque `grant_ref` links a claim to the matching grant even when someone has several grants for the same report. The view omits the private journals, comments, grant bodies, queries and results.

An `open` or `propose` event means a use was claimed. The final delivery check may still have stopped it. Inbox keeps the approval decision separately. Previews and denied attempts do not have a complete event history. Use the standing access review for dated source usage and recording gaps. An empty history cannot prove inactivity.

## Delegated tasks and temporary access

A member can open **My access → Delegated tasks and temporary access** or start a check from an editable record in **My access**. A task names one physical database table, one primary key and up to twelve visible scalar fields. Each open or proposal costs one use. The issuer can run it privately or assign it to a current member. The service resolves an email to a membership once. It verifies both people's current read access on every teammate run. A task never transfers the owner's standing data privileges.

An owner can attach the task to an eligible time-limited schedule. The watch supplies the timing only. A change to the selected values sends a private notice without row data. The task does not put those values in the watch event, bot conversation or delivery payload. Scheduling a change request instead checks one text field against its required value and may propose the exact transition once. Pausing, replacing or editing the schedule stops the dependent permission. Resuming cannot revive it. A separate watch retains its own existing privileges.

For an update, the owner must have the field right under the current row policy and be able to approve database updates. The current implementation requires a supported default database table and a single readable primary key. A time-limited task cannot update a revision-required row, send a connector write, approve itself or choose another transition. The existing reviewed mutation checks the target before execution and verifies the new field value inside the same serializable transaction. An unexpected result rolls back. The owner can review a held change from My access.

For a person who needs **additional** read access, an installation admin first publishes an immutable report under **Account access and teams → Temporary access and usage**. A current account admin can then give a different membership that report for a limited time and number of opens. The report fixes one source, key, field list and delegated non-admin role. The source needs account-mode reads and the compiled role must enforce the account predicate. An assigned profile must use that same role. A member with no profile can use only the designated report. On every open the server uses the recipient's identity, current filters and the approved projection for this one read. It bypasses shared data caches. The exception adds nothing to ordinary discovery, chat, scheduling or general queries. The console clears private results after at most one minute, on tab changes and when the panel closes.

An account edit stops only the grants that lose a required permission. Renaming a profile, changing team responsibilities or adding another member leaves existing tasks alone. A record task depends on the issuer’s and recipient’s read access and data roles. Only the issuer of a proposed change needs write access. A temporary report depends on the account’s source ceiling, the delegated role, a current admin issuer and a compatible recipient. Removing ordinary source access from a profile leaves a separately authorized report available. Revoking its definition stops dependent grants.

Open **Why this work will stop** in the access-change preview to see counts grouped by the first authority each grant would lose. The preview omits private task names, records, and grant IDs. It also identifies active teams that would lose their last assigned reviewer. For example, removing the only reviewer for an inspection team leaves that team without review coverage unless the same edit assigns another eligible member. The roster check establishes who has the team right. Each individual review still checks access to its request and evidence.

The account preview shows how many tasks, temporary grants and definitions will stop. The review fingerprint includes the affected grants and their authority revisions. A new affected grant requires a fresh preview. Policy edits permanently retire affected grants, clear pending decisions and advance their authority under the account lock in the same transaction. This also blocks pending approvals. Reassigning the old profile or promoting the issuer again cannot revive the grant. An operation already in progress can still require a retry if the account revision changes.

For installation settings, the server checks each intervening sealed configuration revision. This catches withdrawal followed by undo. For fixed roles, Core compiles the read rules for the issuer and the teammate separately. It checks the selected fields, the record key and row filters, including filters inherited through relationships. A proposed change also depends on the issuer’s update rule. Editing a third role, an unrelated table, an unselected column or usage retention leaves the task intact. Shared compiler settings and explicit role overrides remain in scope. Where the recipient’s role depends on future identity claims, the check keeps the source’s full role policy. Missing history or a rule that cannot be verified stops use. The server caches verified revision intervals in memory without retaining decrypted settings.

Expiry uses server time, including the start and excluding the deadline. Revocation prevents subsequent authorizations. It cannot retract a delivered result or reverse a previously dispatched effect on another database.

### Account-scoped operations

Use the explicit prefix `/api/v1/accounts/{id}`. IDs for people and memberships are decimal strings. Times on grant commands are Unix seconds. List pages contain up to 50 entries. Continue with `?after=` and the returned `next_after`.

| Path | Allowed operations |
| --- | --- |
| `/access/grants` | List your grants with GET. POST a reviewed `delegate`, `renew`, `revoke` or recipient `respond` command. |
| `/account-access/grants` | List managed grants with GET. POST a reviewed `define`, `issue`, `renew`, `revoke` or `review` command. |
| Either path with `/preview` appended | POST the draft with a new `request_id`. Confirm the returned `grant` and submit the original draft with the returned `review` to the matching base path. Existing grants require the current `id` and `revision`. |
| `/access/grants/use` | POST only `id`, `authority`, a fresh `request_id` and `action` set to `open` or `propose`. The recipient cannot provide a query, role, scope or destination. |

For example, construct the following draft for a one-hour check, using a teammate who already has access. Omit `recipient_id` for your own task. For a scheduled task supply the eligible watch ID as `trigger` and keep the end time within the watch lease.

```js
const draft = {
  action: "delegate", request_id: crypto.randomUUID(), name: "Follow ticket",
  recipient_id: "55", limit: 2, expires_at: Math.floor(Date.now() / 1000) + 3600,
  scope: { source: "ops", table: "tickets", record: "42", fields: ["status"] }
}
```

A grant allows 1 to 1,000 uses and at most 90 days from issue or renewal, subject to any shorter report or schedule limit. Renewal extends the deadline and rotates the authority while retaining past claims. An expired, exhausted or revoked grant needs a new decision. The server serializes claims with account edits. Retrying the same request ID and identical input cannot spend twice or replay private data. A claim can outlive an interrupted delivery or an interrupted attempt to create an approval. In that case the use stays spent. Check the approval and Inbox before creating any new task. An unresolved proposal is never automatically submitted again.

### Group reports, private sections and bounded bot checks

All three workflows are available by default. Installation admins can disable each one separately through `permission_workflows`. The scoped grant handlers and protected installation store own issuance, claims and revocation.

- **Team reports.** In **Account access and teams → Temporary access and usage**, choose a published report and a team. Enter each person's start, end and use limit. The review displays those terms for every selected membership. Confirmation creates all grants in one account transaction. A departed member's grant stops even if they rejoin. New members need a new review. Revoke one grant or the remaining batch from the same list. For API use, POST a batch draft to `/account-access/grants/batch/preview`, then send the same draft plus the returned review to `/account-access/grants/batch`. An explicit list of named memberships can omit `team_id`. A team roster must be complete. The whole batch uses either a published report ID or one frozen section selection. Section batches require the issuing account admin to own the document. For batch revocation send `batch_id` and a fresh `request_id` through the same two paths.
- **Report sections.** On an owned saved report, open **Share report → Offer a section preview** and select a Markdown section, teammate and deadline. The preview shows only a generic notice and an optional label approved by the owner. The recipient can request one open of the selected text in **My access** within the remaining preview window and at most 30 minutes from the request. The document owner reviews the request in Inbox. Content is scoped to that capture and delivered as plain text in **My access**. The service checks the document's cumulative read dependencies for both people. Changes to the audience or sealed data policy require a new section review. Model configuration changes leave the release intact. Archiving retires the release even if the document is restored. The whole document and its other sections require their existing access. The underlying grant commands are `issue_section` and `open`. Request previews use `/access/requests/preview` with the `section` intent and submission uses the normal access request endpoint.
- **Bot checks.** For an eligible private task, ask for a one-use check of whether a specified ticket is overdue. Supply the source and ticket explicitly. The agent can draft the request, and the owner confirms it in Inbox. Run the approved check in **My access**. The handler uses the owner's current access to the `tickets.status` and `tickets.due_at` fields, binds the task and bot, and returns a boolean only to the owner. The supported due date is an RFC3339 instant. The grant never runs a general-purpose model with additional access. An unsupported status or unreadable record stops the check.

Individual team and section grants have independent allowances. Extending a shift window requires a new review. Disabling a workflow stops its release path. Owners and authorized administrators retain the applicable revoke controls.

### Recovering a team access change

Keep the original request ID, command and review until confirmation completes. If the connection drops, retry the identical request in the same account. A duplicate receipt confirms a previous commit and does not issue another set of grants. If the roster changed before commit, check the new membership list and preview it again. When access changes after a successful commit, the service can return HTTP 200 with only `{"committed":true}`. Refresh the list with your current permissions to see what remains available. Never issue a replacement batch just to recover the response.

To suspend an operation, turn off the relevant `permission_workflows` setting in the installation configuration. Use `team_reports` for groups, `report_sections` for private sections or `bot_checks` for bounded bot results. Group section previews depend on both group and section settings. Confirm that a fresh open stops, a repeated claim returns no private value and authorized revocation still works. Review pending Inbox requests and committed activity separately. A recorded withdrawal followed by a settings restore still breaks the affected grant's authority. Review and issue fresh access if needed. Keep all readers and writers on versions that enforce these grant kinds.

## Usage and review evidence

**Review standing access** shows current source eligibility alongside dated activity by person, bot or service. DeepORG retains daily observations for 30 UTC days by default. Set `access_usage_days` in installation settings to a value from 1 to 365 to change retention or to 0 to disable collection. The display covers at most 90 UTC days. A policy edit preserves history. Leaving and rejoining creates a new membership that cannot inherit it.

The private store deduplicates each account, membership, source, actor, route, action and cache state per UTC day. Bot, service and connector codes are scoped to the account. A bot keeps its code across chats and scheduled runs. A held write retains the proposing actor for review when the owner approves it. Personal connector activity has a generic label. Reviews contain no prompts, queries, tool arguments, record keys, field names, credentials or row contents. Old observations are pruned on subsequent observations in the account. Disabling collection hides existing evidence and does not immediately delete stored rows.

| Evidence | What it establishes |
| --- | --- |
| Console, CLI and GraphQL API, saved queries and REST, chat, agent tools, metrics and scheduled work | The scoped execution produced a result for that source. Aliases, aggregates, joins, file and API sources, and response cache hits use the same observer. A cached result exercises read access even without a new database call. |
| Direct or approved write | A successful mutation with a visible result, a confirmed reviewed change or a separately acknowledged source in a partially committed operation. Managed transactions publish only after commit. Unknown outcomes, rollbacks, receipt replays and dry runs are excluded. |
| Live subscriptions, watches and documents | The consumer accepted a result or the report passed its final evidence checks. Live reports, cached data, saved captures and document attachments are distinguished. |
| Connectors, shared conversations and team reports | A successful provider call or confirmed write, or the release of a shared result. These are listed separately from standing source eligibility. Connection checks and setup do not count. |
| Delegated tasks and temporary reports | The task passed the final delivery check. A temporary report is shown separately from ordinary source access. A proposed change counts as a read until the write is approved and executed. |
| Durable permission claims | The last time this specific permission was claimed. A claim does not prove delivery or execution of a proposed change. Only a currently active grant covering the whole review window can be marked unused. Its window follows retention up to 90 days. It defaults to 30 days and uses 90 days when standing usage collection is disabled. |
| A team right predating a recorded profile change | The responsibility survived the move. This says nothing about whether the person still needs it. |

Standing usage is positive evidence. The server shows the latest observed UTC dates, marks known recording failures as partial and distinguishes a failed review query from an empty result. Recording starts when enabled and does not reconstruct earlier activity. A blank history never proves inactivity. The service cannot observe clients that bypass DeepORG or reads inside database functions and triggers. For code that supplies its own transaction, use `core.RunCacheTransaction` or record the outcome at the owning commit boundary.

In **Temporary access and usage**, admins can set a next check, prepare removal, ask the recipient or dismiss a finding with a reason. A recipient can answer in **My access** without seeing private review notes. The request and answer are recorded on the grant. Inbox notices are best effort. A new claim clears the current decision. Each action checks the revision, so a new use invalidates an older removal preview. Only a separate reviewed revocation removes access. No inactivity finding changes rights automatically.

## Shared entry points for new features

| Need | Existing code to use |
| --- | --- |
| Verified auth and account selection | `auth/`, [identity.go](../serv/identity.go), and `workspaceRoute` / `authorizeWorkspaceRequest` in [workspace_http.go](../serv/workspace_http.go) |
| Account membership and data context | `workspaceContext`, `grant` and `localRecipient` in [workspace_directory.go](../serv/workspace_directory.go), and the policy in [workspace_policy.go](../serv/workspace_policy.go) and [workspace_access_store.go](../serv/workspace_access_store.go) |
| Account invitations and admission | [workspace_invites.go](../serv/workspace_invites.go) and [workspace_invites_http.go](../serv/workspace_invites_http.go) |
| Work ownership | `artifactUserID`, `workAccountID`, `workOwnerScope` and `workOwnerAllowed` |
| Data access and discovery | The scoped GraphQL/MCP/REST paths, [request_source_access.go](../core/request_source_access.go), and `callerCatalogSnapshot` / `GetTableSchemaFor` for caller-visible metadata |
| Team reviews and publishing | `reviewRouteFor`, `reviewer`, `workspaceTeamMembership`, and the team permission checks in [human_review.go](../serv/human_review.go) and [metric_community.go](../serv/metric_community.go) |
| Bounded permissions | [Commands and authority](../serv/workspace_permissions.go), [private reads and claims](../serv/workspace_permission_use.go), [approval verification](../serv/workspace_permission_approval.go), [schedule checks](../serv/workspace_permission_routine.go) |
| Usage evidence | [Standing source observations](../serv/workspace_access_usage.go) and [grant coverage](../serv/workspace_permission_review.go) |
| Background or delegated work | `backgroundWorkspaceMember` and `runOwnerContext` in [watch_runner.go](../serv/watch_runner.go), the existing review authority checks, and the stored work grant |
| Document sharing and collaboration | [Audience and access checks](../serv/document_share.go), [revisions and evidence](../serv/document_store.go), [edits](../serv/document_edit.go) and [form approvals](../serv/document_action.go) |
| Read-only thread sharing | [thread_shares_http.go](../serv/thread_shares_http.go), [thread_shares.go](../serv/thread_shares.go), [thread_disclosure.go](../serv/thread_disclosure.go) and the [compiled read check](../core/shared_read.go) |
| Inbox and report follow-ups | [workspace_http.go](../serv/workspace_http.go), [notifications.go](../serv/notifications.go), and [thread_sources.go](../serv/thread_sources.go) |

Authorize an explicit account path before dispatch. Unprefixed work APIs are available only to a login with a single account in its membership history and a current grant to it. Only the unified Inbox combines account reads. Open and mark an item using its originating account. Use account-scoped SSE for authenticated subscriptions, and check a buffered result against the current access before exposing it. Use private, no-store responses for account data and policy reads.

The console includes an opaque access revision in account-scoped bootstrap responses. Account-aware caches use it along with the verified account and membership. When the console refreshes bootstrap and sees the revision change, it fetches a fresh catalog and closes details from the previous view.

Run queries and metadata discovery with the same verified account context. The source gate checks the compiled operation before execution and response-cache lookup, including nested and cross-source operations. The mutation compiler checks the operation and columns for each changed table and applies target row filters. Relationship changes fail closed where a driver cannot preserve the target row or column policy. Catalog cards, schema lookups, and introspection use the compiler's read policy. They omit excluded sources, unreadable tables and columns, and catalog relationships that refer to hidden metadata. Federation's global schema endpoint requires unrestricted source scope. Keep private system-table access behind the verified internal store context.

First-party teams and provider groups use separate authority. The same team reference in two accounts can refer to different teams. Resolve the account first and check the specific membership's reviewer or publisher right. Use the shared review and publishing paths. Team assignments alone grant no source access. A team review or a model suggestion cannot confer permission to run a query. Recheck the deciding team reviewer's authority before scheduling or continuation. Recheck the recipient and calculation scope before opening a delivered report, replaying its thread, or answering a follow-up. Sourced conversations also bind the effective source scope because a reply can use data outside the report. When the current scope differs, an accessible report opens a fresh conversation.

[Documents](DOCUMENTS.md#sharing-and-collaboration) start private. Only the owner can grant another current membership in the same account access to a specific report or to live revisions starting at the shared revision. Check the owner’s scope and cumulative evidence, then the reader’s current grant. The [shared access check](../serv/collaboration_access.go) binds both memberships to one account and policy revision and checks each piece of evidence with Core. Live sections can qualify independently under their own read evidence. Opaque derived content and frozen reports require all their dependencies. Keep originating chats private. Run queries and form actions as the caller. A grant replacement invalidates pending approvals tied to the earlier grant. Document writes compare the audience version and the revision in the same transaction. [Cursor streams](../serv/document_presence.go) check live access and publish only positions on the current revision. Bind each tab to the account, membership, namespace, document and grant. Keep these sessions out of staged services, reports and the store.

[Document conversations](DOCUMENTS.md#document-conversations) use the caller's existing private chat. [Resolve the selection](../serv/document_chat.go) from a saved revision and bind its location, period and inputs to the current account, membership, authorization scope and document grant. Check access again when loading context, returning an answer, recovering a turn or reading the thread. Only the same authorized selection may reuse a protected answer as model history. Keep answer fragments out of streamed progress and use a placeholder for generic history, event replay and exports. Editing requires current edit rights and the existing revision and audience checks. [Section drafts](../serv/document_agent.go) for a note, editable table or local sheet isolate the writer from sibling content. Validate the selected section, highlight or cell again on journal replay and verify the complete maintenance policy before merging a limited edit. A selection never grants source write access.

Only the web thread creator can [share a conversation](proposals/shared-thread-access.md). Resolve the recipient to an active membership in the same account. Ordinary sharing requires both people to retain the audited access through the cutoff. For a summary or an explicit exception, bind approval to one recipient, the exact text, cutoff and account policy revision. Recheck the creator against all dependencies and the reader against the normally visible portion on every page. Keep the exception separate from data permissions, thread ownership, other recipients and later messages. A new membership cannot inherit a retired link. The installation can protect sources or disable exceptions with `threads.no_disclosure`.

## Verification

Run `go test ./auth/... ./core/... ./serv/... ./cmd/...` and `npm --prefix serv/web test`. For focused access coverage, run the workspace tests in `serv`, plus `TestCatalogAndSchemaUseCallerPermissions`, `TestAccountSourceAccessChecksEveryRootBeforeWriting`, and the scoped role and subscription tests in `core`. The workspace cases cover verified login mapping, account administration, stale policy revisions, revocation, and re-enrollment. The catalog cases compare the same caller across different memberships with a warm cache and check for disclosure through table cards, columns, relationships, and introspection.

With a Luna key and [an Ax selection profile](../CONFIG.md#optional-ax-decision-models), run `GJ_ACCOUNT_ACCESS_EVAL=1 bash scripts/agent-first-routine-eval.sh` for the source ceiling, Casey's three-source label and ticket update, account-admin label delegation, team routing, and cross-account revocation. Run the same script without the flag for the broader routine, delivery, private follow-up and background review lifecycle. Set `GJ_FIRST_ROUTINE_ACCOUNT=finance` to run that lifecycle in a separately created account.

Run `GJ_ACCOUNT_INVITE_EVAL=1 bash scripts/agent-first-routine-eval.sh` to test the Finance and Ops invite flows, revocation, distinct labels, and approved routine delivery to the same login in both accounts. This uses isolated SQLite fixtures and the live Luna and Jev services.


Run the 5,000-table multi-account benchmark with:

```sh
go test ./serv -run '^$' -bench '^BenchmarkWorkspaceAccess5000Tables$' -benchtime=100x -count=1
```

The benchmark creates 5,000 physical SQLite tables and 100 accounts sharing the source. It times a scoped query, a label edit, and revocation with a warm query cache. It checks the returned account row, rejects a stale grant, and verifies that a second account still works. It also measures how long it takes to rebuild settings from an encrypted source row and 5,000 stored table rules. It reports the size of the settings row and the largest encrypted rule. Setup and the data seed are outside the timed sections. Record the machine and sample size with any timing comparisons.
