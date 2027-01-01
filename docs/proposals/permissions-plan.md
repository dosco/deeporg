# Simplifying permissions implementation plan

**Proposed delivery sequence** · [Product and engine design](permissions.md) · [Identity invariants](../IDENTITY.md) · [Installation store](../STORE.md) · [Console conventions](../DESIGN-SYSTEM.md)

The [framework delivery plan](permission-framework-plan.md) builds on these phases. It starts with the current report and delegation flows and sets separate release gates for group access, bot requests and report sections.

Each numbered change below is a reviewable unit. Routes, file names for new code, data shapes and thresholds are proposals. Existing source links identify the owners to extend. Ship the read path first. Only switch an enforcement path after demonstrating parity with the previous implementation.

| Phase | First usable result | Change to stored authority | Release gate |
| --- | --- | --- | --- |
| [1. Understand access](#phase-1-understand-access) | Explain one person's ticket update and look up who else can update tickets | None | Explanations agree with enforcement at the stated evidence level and respect viewer permissions |
| [2. Simplify administration](#phase-2-simplify-administration) | Invite a teammate, change a profile and review the consequences | Existing account and installation writes | Reviewed policy changes match committed audit facts, including changes outside the current page |
| [3. Simplify delegation](#phase-3-simplify-delegation) | Delegate one bounded action, inspect it and revoke it | Additive grant lifecycle, followed by separately gated temporary access | No widening, stale use, double use or unauthorized disclosure under concurrency and recovery tests |
| [4. Maintain access](#phase-4-maintain-access) | Complete an evidence-backed review and request an ordinary access change | Review evidence and dispositions only | Findings reconcile with source records, disclose coverage and cannot directly change access |

Phase 2 depends on the subject and explanation interfaces from phase 1. Phase 3 depends on the change planner and proof of isolated execution. Record usage coverage once phase 1 has stable operation IDs. Phase 4 can review standing access before temporary grants are enabled. Do not wait for a model integration to ship any deterministic feature.

### Implementation so far

- **Inspect access.** My access and keyed update and delete checks use the caller's membership and Core. My access checks eligibility when a profile uses verified identity roles. Account admins can look up source eligibility and see each person's account role, assigned profile and team responsibilities together. Explanations across bots, sharing and other work remain open.
- **Review changes.** Account drafts share a membership planner with the reviewed write path. Previews include changes to verified identity roles, team rights that survive a move and pending invitations. The save rechecks the affected invitation IDs under the account lock. Setup uses the compiler's relationship rules to preview a staged data role. Installation-wide impact and other downstream dependencies still need work.
- **Delegate a task.** My access supports a fixed record check for the issuer, a teammate or the owner's time-limited schedule. A proposed one-field update requires the issuer's separate approval. Claims use a shared allowance and idempotency record. A schedule revision change invalidates dependent tasks and approvals. Existing document and watch handlers still own their effects.
- **Give temporary access.** An installation admin defines a private, account-filtered keyed report. An active account admin can issue it to another member, subject to role compatibility and a deadline. It does not change discovery or the person's standing profile. See the [operations and enforcement limits](../IDENTITY.md#delegated-tasks-and-temporary-access).
- **Review access.** The on-demand review compares profiles, identifies retained team rights and shows recorded activity by member, bot or service, route, read or write and cache state. A separate complete claim history can establish inactivity for one bounded grant. Temporary access supports dated decisions, reasoned dismissal, recipient questions and replies, and separately reviewed removal. See [usage evidence](../IDENTITY.md#usage-and-review-evidence).
- **Limit the impact of changes.** Policy previews bind the affected grants. Account edits retire only grants that lose a dependency in the same transaction. The server checks intervening installation settings revisions, including changes later undone. See [delegation](../IDENTITY.md#delegated-tasks-and-temporary-access).
- **Ask the Permissions Agent.** The Lead can inspect policy, records, bot capabilities and usage. It can preview supported changes to profiles and bounded grants, record their purpose and prepare separate Inbox decisions for parts of a job. See [the Permissions Agent guide](../IDENTITY.md#ask-the-permissions-agent).
- **Remaining work.** The first release omits subdelegation, automatic writes under new grants, general-purpose elevation and scheduled review campaigns. It conservatively retains a spent allowance if proposal creation or delivery is interrupted. Standing usage cannot prove inactivity during missing history or when observations were disabled.

The [workspace acceptance tests](../../serv/workspace_access_preview_test.go) cover a Support-to-Finance transfer and the effect of removing or restoring a verified data role. The [invitation tests](../../serv/workspace_invites_test.go) include replacing an affected link between preview and apply. The [routine tests](../../serv/approvals_test.go) cover single-record approval, stale approvals after resuming work and ending outcome checks at the deadline. The [person editor test](../../serv/web/src/components/Layout/AccountAccess.test.jsx) exercises reviewing and removing the retained team right in the same draft. The [permission tests](../../serv/workspace_permissions_test.go) cover the last-use race, duplicate requests, re-enrollment, issuer demotion, hidden fields, related-row restrictions, mismatched accounts, delivery replay, owner approvals and rollback of an unexpected transition.

### Human usability check

**The one-minute goal remains unmet.** In a first narrow-screen session with the [manual exercise](../../serv/web/usability/README.md), the participant reported finishing all twelve tasks and feeling confident on only a couple. They could describe the outcome they wanted and found it difficult to translate that into the right controls. The export contained eleven results. One met the time and correctness goal. Seven did not reach the expected action, two recorded a wrong action and one recorded a wrong answer. The file cannot tell us which controls were tried or why.

| Task | Seconds | Recorded outcome |
| --- | ---: | --- |
| Invite | 22.4 | Incomplete |
| Find editable fields | 26.4 | Incomplete |
| Transfer and remove a review right | 87.5 | Wrong action |
| Delegate a record check | 6.8 | Incomplete |
| Give temporary report access | 175.6 | Incomplete |
| Open a private report | 13.6 | Incomplete |
| Revoke a task | 32.1 | Incomplete |
| Interpret incomplete usage | 62.5 | Wrong answer |
| Ask about an unused grant | 64.1 | Incomplete |
| Send a prepared request | 16.3 | Correct |
| Decide a shared profile change in Inbox | 28.3 | Wrong action |
| Check a bot | — | Absent from export |

The prepared request was the only recorded success. Acting on a proposal appears easier than constructing it, but the Inbox result shows that a proposal can still be misunderstood. These are observations from one participant. The measured times include reading the task. An incomplete outcome can include a correct guess without checking the evidence.

The revised account panel accepts a description of the job for all twelve exercises. A person can answer a question or correct one detail before confirming. A temporary report preview resolves the recipient and report and fixes the deadline before approval. A profile move can include removal of one team right in the same decision. Shared profile changes get a separate warning and confirmation in Inbox. When history has gaps, the review explains why missing observations cannot establish non-use. The agent can prepare an invitation, private report or follow-up. The person still decides whether to create the link, open the report or send the question.

Run `scripts/agent-permissions-eval.sh --trial` for the [live trial](../../serv/web/usability/README.md). Each exercise has a fresh practice account. The clock includes reading, typing, model responses and confirmation. The participant rates confidence before seeing the score. The [offline examples](../../serv/web/usability/assisted.jsx) use simulated responses and are unsuitable for timing a first attempt. For broader validation use unfamiliar equivalent tasks, both roles and both screen groups. Before confirming, check whether people can say who gains access, when it ends, what stays unchanged and why a request might be too broad. Keep wrong actions, abandoned attempts and missing rows distinct.

#### First human run with the live agent

The participant completed the Luna-only trial after the interface began showing the task question below the agent’s reply or after the required action. The original manual run recorded one timely success out of eleven exported results. The live run verified ten correct outcomes out of twelve, with five within a minute. The two other tasks ended with **I’m stuck**. The grader recorded zero incorrect changes or submitted wrong answers. Both runs are from the same participant, who had already seen the tasks.

| Outcome | Tasks |
| --- | --- |
| Correct within a minute | Invite (41s), find editable fields (37s), give temporary report access (23s), open a private report (42s), revoke a task (36s) |
| Correct after a minute | Transfer a teammate (128s), delegate a record check (100 min elapsed), interpret usage coverage (96s), follow up on unused access (108s), request temporary report access (89s) |
| Stopped before completion | Decide a shared profile change in Inbox (316s), compare bot memory access (74s) |

Agent wait was 5.1 seconds at the median and 11.3 seconds at the longest. Subtracting all recorded agent wait would still leave each late success over a minute. The delegation timer includes all elapsed time, so its 100 minutes cannot establish how long the work took. The participant selected **Sure** even after stopping on two tasks. Treat that rating as confidence about what happened, since it does not establish successful completion. The export omits messages and replies, so it cannot identify what blocked either task. Use direct observation on those two flows in the next human run.

### Local verification

- The [permission tests](../../serv/workspace_permissions_test.go) exercise service enforcement separately from the simulated usability tasks. In the last-use race, eight callers compete for a single remaining use. Exactly one receives a result. A retry receives no cached data.
- The [policy and activity tests](../../serv/workspace_permission_policy_test.go) check dependency changes, settings undo, teammate roles, bot approvals and membership isolation. The [Core tests](../../core/source_usage_test.go) exercise source attribution and commit boundaries.
- The [Permissions Agent tests](../../serv/permissions_agent_test.go) follow a scripted Lead turn through submission, check Inbox authority after demotion, prevent private replies reaching other contexts and verify that only the work identified in a change preview stops. The [opt-in model evaluation](../../serv/permissions_agent_live_test.go) runs nine synthetic decisions. It checks both Casey examples through approval and compares the stored outcome with the preview. Record checks must withhold values, missing activity cannot justify removal, and one shift cannot silently become a permanent right. Run `scripts/agent-permissions-eval.sh` with a configured model key. Model calls are billable. Record individual failures even when a repeat passes.
- OpenAI Luna (`gpt-6-luna`) passed nine panel decisions and seven private chat decisions in separate runs. Earlier runs asked for a physical table name or an unnecessary email, withheld a preview when individual names were unavailable, or failed to associate a memory result with its bot. The service now checks singular record names against visible tables and returns the memory setting with each bot. The agent tries the supplied username before requesting an email.
- Two automated [live browser runs](../../serv/web/usability/check-live.mjs) at 390 pixels passed all twelve jobs each on Luna. The second wording set included a one-hour correction and a missing use limit. Across the 24 tasks the median time waiting for the agent was about 3.5 seconds. The longest wait was 7.4 seconds across two messages. Automation selected the expected multiple-choice answers. These runs test the interface and saved effects. The human results are reported [above](#first-human-run-with-the-live-agent).
- The [optional Ax decision model](../../CONFIG.md#optional-ax-decision-models) matched one of five eligible questions in the first paired run. After clarifying the lookup descriptions and the difference between checking and changing access, all five passed with and without selection. In that second run the median service response took 94 ms with Jev through Ax and 3.42 seconds with Luna alone. All five matches avoided a lead call. A separate automated browser run with selection enabled passed all twelve jobs. Three took under 250 ms of agent time. Different wording for Inbox and bot memory went to Luna. The first human run used Luna alone.
- Historical synthetic GPT-4.1 runs passed nine of nine panel cases and seven of seven private chat cases after earlier failures. The report preview took 2.9 seconds and the transfer preview took 3.5 seconds. Earlier attempts asked unnecessary questions, inferred a denial without the required record proof, generalized one bot setting to other users or consulted the business catalog for usage.
- Focused race checks passed. The console suite passed 511 tests. Chrome automation exercised the twelve manual workflows and four assisted examples at 320, 390, 768, 1024 and 1280 pixels. The store upgrade and recovery checks passed on SQLite, PostgreSQL, MySQL and MariaDB. The focused role and source access checks passed on SQLite, PostgreSQL and MySQL.
- The [5,000-table SQLite benchmark](../../serv/workspace_access_benchmark_test.go) ran against 100 accounts on an Apple M1 Pro. Across three runs of 100 iterations, a scoped read averaged 0.27–0.29 ms per run, one profile edit 1.29–1.78 ms and revoking a warm grant with a cross-account check 1.57–1.95 ms. Other tests were running on the same machine. These measurements cover existing account operations only. There was no comparison run against a baseline.

## Phase 1. Understand access

### 1.1 Capture existing behavior and establish a baseline

Create one deterministic fixture shared by service integration tests and console scenarios. Use two accounts with colliding team and profile names, Casey with different membership IDs in each, a second member, an installation admin without membership, an account admin without data access and a verified-identity role resolved at runtime. Include a read-only source, a writable source, a hidden column, linked regional customers and tickets, one update-only rule, an approval-required bot tool and a scheduled report. Include an unassigned reviewer.

Record the outcomes of real authorized and refused operations on disposable data. Check visible rows and columns, editable fields, affected rows, emitted audit records and recipient visibility. Establish separate fixtures for management-only operations, mixed roots, no directory and delegated services. Keep test expectations independent of any new explanation code.

Measure member resolution, catalog reads, label edits and revocation with [the existing benchmark](../../serv/workspace_access_benchmark_test.go). Capture database calls, allocations and latency at the same scale, hardware and cache state before and after. Record how long admins take to diagnose an update denial and how often they choose a broader permission than needed.

### 1.2 Resolve one subject and preserve all identity modes

Extract an internal `resolvedAccess` value from [workspace context](../../serv/workspace_directory.go), [policy attachment](../../serv/workspace_policy.go) and [directory reads](../../serv/workspace_access_store.go). Keep verified login checks, service admission and [owner reconstruction](../../serv/watch_runner.go) at their trusted entry points.

| Field group | Contents and constraints |
| --- | --- |
| Work identity | Account, membership, user, namespace and verified credential lifetime. Preserve distinct work and database identities. |
| Management | Verified installation authority and account admin status, each confined to its own entry points |
| Selection | Profile ID, fixed role or verified-role selection and allowed candidates, or an explicit service identity with no installation authority |
| Limits | Managed source map, account revision, settings revision and currentness check. Keep lazy team and operating-context lookup. |
| Purpose | Interactive, background, provider or management inspection. A management inspection has no executable context for the inspected person. |

1. Introduce constructors with explicit failure and a source limit type. Keep the existing scoped database join. Test all pairs of missing, read and write-eligible limits against the in-memory draft intersection. Decode legacy booleans once. Preserve nil versus empty at the [Core boundary](../../core/request_source_access.go).
2. Share the role selection logic used by `configuredWorkspaceRole` and `scopeWorkspacePolicy`. Keep a cheap role-only path where appropriate. Derive `workspacePolicyScope` and `core.RequestAccess` from the same resolved facts. Keep the current revision callback and transaction-aware connection. A failed managed lookup must never fall back to unrestricted Core access.
3. Compare old and new projections in tests and optional sampled diagnostics using the same captured inputs. Avoid a second role query or provider call. Compare fixed roles, candidate restrictions, management flags, sources, scope IDs and stale responses. Investigate every mismatch before switching a caller.
4. Migrate interactive requests, then background reconstruction, then subscription and delivery checks. Delete duplicate role logic per caller. Do not cache grants across requests or load a full roster on the execution path.

### 1.3 Expose reasons from the checks that own them

Use a private service result and optional explanation collection. Return the existing boolean or error to ordinary enforcement callers. Keep collecting reasons off by default. No additional queries or reason allocations on the ordinary compiler path. Add structured reason codes at the deciding branch. Never parse error messages or generate a second policy evaluator.

| Domain | Existing integration point | Work |
| --- | --- | --- |
| Account and team | [Workspace policy](../../serv/workspace_policy.go), [management routes](../../serv/workspace_http.go), [human review](../../serv/human_review.go) | Report membership, profile, ceiling, team rights and self-review restrictions independently |
| Database | [Request scope](../../core/request_source_access.go), [role grants](../../core/source_access_grants.go), [related filters](../../core/source_access_related.go) | Produce safe metadata from the same compiled rules. Keep filters, presets, row values and hidden identifiers server-side. |
| System and sources | [System checks](../../serv/system_policy.go), [feature registry](../../core/featurecap), [source registry](../../core/sourcecap) | Distinguish disabled features, role denials, runtime restrictions and audit-only settings. A registry entry alone proves no authorization. |
| Bots and connectors | [Effective bot access](../../serv/lead_extension_access.go), [bot capabilities](../../serv/bot_capability.go), [connector writes](../../serv/connector_write.go) | Factor projection out of the HTTP handler. Preserve inheritance order, audience, target, selection, credential owner and mandatory approvals. Never contact providers for a preview. |
| Shared and scheduled work | [Document grants](../../serv/document_share.go), [thread shares](../../serv/thread_shares.go), [shared reads](../../core/shared_read.go), [review continuation](../../serv/review_background.go) | Ask each owner for eligibility and freshness. Show private details only to already eligible viewers. Mark unavailable dependencies explicitly. |

Use the [builder's `.Explain()` method](../../core/gql/data_features.go) or [`ExplainDocument`](../../core/operation_plan.go) for a supported operation under the actual caller. The plan establishes which checks passed at preflight. Dynamic conditions still need evaluation. For a single visible row use [`.Permissions()` or `.Contract()`](../../core/DATA_FEATURES.md) with the caller's identity. Neither authorizes a later write. Never run a query as another member to populate an admin screen. For other members use authorized policy metadata only. If the compiled role or identity is unavailable, return conditional or unknown.

Where a new Core projection is needed, extend the owning compiler logic in a focused file, preserve `core/api.go`, and test discovery and execution parity across dialects. Precompute small policy origins during initialization. Expose only sanitized references through a narrow Go interface. Keep relationship traversal and predicates in Core. No public unrestricted policy dump.

### 1.4 Deliver read-only APIs and one reusable console view

Use explicit `/api/v1/accounts/{account_id}` paths. Verify the account before dispatch. Keep member reads and management reads on distinct authorization paths. Reuse existing editor and bot endpoints for fields they already provide. Proposed suffixes are relative to that account.

| Request | Viewer and result |
| --- | --- |
| `GET /access/me` | Current member. Return summary sections and paged details for this account only. |
| `GET /account-access/members/{membership_id}` | Verified manager. Return assignable policy facts and visible dependencies only. |
| `POST /access/explain` | Current caller. Accept a typed action and a visible resource reference. Resolve the object server-side. No arbitrary subject, role, SQL or evaluation as another user. |
| `GET /account-access/resources/{kind}/{id}/members?action=update` | Manager authorized for that resource's policy metadata. Page eligible and conditional memberships, grouped by access path. |

An illustrative policy-level response for a visible resource follows.

```json
{
  "membership_id": "9007199254740993",
  "action": "update",
  "resource": {"kind": "table", "id": "ops.tickets"},
  "status": "conditional",
  "evidence": "policy",
  "fields": ["status"],
  "remaining": ["row_filter", "write_guard"],
  "obligations": [],
  "reasons": [
    {"code": "profile_source_write_eligible", "owner": "account"},
    {"code": "role_update_restricted", "owner": "setup"}
  ],
  "revision": "opaque",
  "coverage": "partial"
}
```

Allowlist actions and resource kinds. Use decimal strings for numeric IDs. Validate sizes, pagination and filter values. Unavailable targets and hidden resources share a generic response. Invalid input returns 400, a changed snapshot returns 409 and unavailable checks return unknown or a retryable error. Never infer denial from a timeout. Use private, no-store responses. Bind cursors to scope, viewer, revision, filters and stable ordering. Recheck viewer rights before returning results, including totals.

For reverse lookup start with visible policies, page matching memberships through scoped store operations and group identical rule evaluations. Report row constraints as conditions unless the authorized check can prove the answer. Avoid a business query per person. Report coverage by source of authority, with no counts of private or hidden work. Apply database call budgets and stable pagination.

Build **My access** and a member detail panel beside [AccountAccess](../../serv/web/src/components/Layout/AccountAccess.jsx). Share the detail and reason components with [BotAccess](../../serv/web/src/pages/BotAccess.jsx). Add resource lookup and links from authorized denials. Key state by viewer, account, membership and revision. Clear open details on account switch, revocation or version change. Use the shared Select, loading and error controls. Verify keyboard navigation, narrow screens, long labels and stale responses.

**Gate 1.** Demonstrate the fixture in both directions, including why Casey may update status and why delete is unavailable. Compare self inspection with real operations, including database-resolved roles. Show the unassigned reviewer, manager with no business access, hidden resource, cross-account collision and warm-cache revocation. No impersonation, leaked metadata, unexpected permissions, extra hot-path queries or unexplained parity differences. Ship inspection independently of later editing.

## Phase 2. Simplify administration

### 2.1 Extract a read-only account change planner

The [membership planner](../../serv/workspace_access_patch.go) can compute a draft without writing it. [`diffAccessRows`](../../serv/workspace_access_write.go) still writes rows while discovering differences. A complete comparison of the preview and audit will need to separate that account-level diff from persistence.

1. Load the relevant policy, membership facts and dependencies using existing scoped helpers. Validate the writer and pinned revision. Retain the label-only optimization for definition edits. Compute impact across all applicable memberships server-side, including people beyond the 50-member editor page.
2. Make `planAccountAccess(current, facts, patch, authority)` deterministic. Reject duplicate or invalid edits. Represent a future membership with a draft-local reference until insert. Handle demotion, invitation retirement, removal, assignment, explicit no label, default assignment, archived teams and their rights. Enforce account-admin bounds before installation-only clamping. Preserve validation and no-op semantics.
3. Derive ordered changes from `workspaceAccessRecords` with stable resource keys. Include dependent removals such as label audiences. Group by profile, person and changed operation. Show both direct configuration changes and their effective consequences. Distinguish confirmed changes from possible effects on runtime-dependent tasks.
4. Under the existing `editAccessWith` account lock, recheck management rights and versions, recompute the plan, allocate real membership IDs and substitute them consistently. Apply only this validated plan in the current transaction. Write the audit comment, actor, actual changes and one new revision together. Roll back on mismatch or failure. A no-op keeps the revision and creates no history. Invalidate caches after commit.

Use one shared policy validation and diff implementation for preview and commit. Test equality after substituting allocated IDs. Preserve existing standalone membership and invitation APIs and route their overlapping planning rules through the same helpers. Issuing an invite remains separate from admitting a member.

### 2.2 Add preview, comparison and stale draft handling

Add `POST /account-access/preview` for the existing batch shape. Return the expected account and settings revisions, normalized changes, paged impact, known dependent versions, coverage and a review fingerprint. Bind it to account, writer identity, canonical draft and reviewed effects. Do not issue a capability. Recheck the canonical result in the existing `PATCH /account-access` transaction for reviewed submissions. Retain the current versioned API for compatible clients with the same validation and audit guarantees. Require a fresh preview for new operations that depend on reviewed effects.

Reject a changed draft, stale writer, changed governing revision or different confirmed impact with a conflict and a new comparison. Do not silently rebase. If an external dependency cannot be pinned transactionally, label it as advisory and revalidate at use. A failed dependency lookup never produces a “safe to remove” verdict. Preview itself writes no permissions, audit changes, invitations or queued work.

Use the same comparison component for installation changes, backed by [staged configuration](../../serv/config_preview.go), [table visibility](../../serv/setup_access.go) and [data roles](../../serv/setup_roles.go). Compute affected accounts and profiles within management scope. Use installation revision checks for those edits. When two scopes are involved, show the ordered independent saves and refresh after each. Never promise one transaction across configuration and account policy. For a transition with no safe intermediate state, leave it unavailable until a supported atomic path exists.

### 2.3 Replace repetitive editors

- In [Accounts](../../serv/web/src/components/Layout/AccountAccess.jsx), replace separate member, assignment and team lists for an individual with a person editor. Build the existing [atomic patch](../../serv/web/src/app/accessPolicy.js) for related changes. Keep bulk profile assignment, team editing, a separate installation limits panel and account audit history.
- Use the existing label ID in all links, audiences and storage. Add a profile editor with a summary, affected people, advanced rules and **Review changes**. Separate “Assign this profile to Casey” from “Edit this profile for everyone.” Copying a profile copies only permitted policy settings. It cannot copy members, approvals, memories, shares or bot audiences.
- Align [invitations](../../serv/web/src/components/Layout/AccountInvites.jsx) and direct enrollment without erasing their different default semantics. Show the exact profile or no data access before saving. Revalidate the invitation issuer, identity, profile pin, team and expiry at acceptance.
- Replace the client-side `relatedLimits` implementation with the Core projection from 1.3. Include staged rule edits and previews of removing a restriction. If a staged preview fails, display “Could not verify related tables.” Never silently show unrestricted access.
- Make history use the same language as the preview. Show what changed at the time separately from what is currently effective. An inverse edit must go through a fresh preview. Never recreate a retired membership or restore expired consent through history.

**Gate 2.** Exercise direct join, invitation, hidden custom rules, bulk changes across at least three pages, concurrent editors, a failed audit insert, clamping and later expansion, a profile switch with retained team rights, and a shared role used by two accounts. Match committed policy changes to preview and audit. Verify no writes during preview. Remove the duplicate traversal and superseded editor paths only after regression and usability checks pass.

## Phase 3. Simplify delegation

### 3.1 Define a common lifecycle and keep specialized effects

Start with an inventory of [approval records](../../serv/approvals.go), [review targets](../../serv/approval_targets.go), [connector intents](../../serv/connector_write.go), [watch owner checks](../../serv/watch_runner.go), [bot memory choices](../../serv/bot_memory.go) and [document grants](../../serv/document_share.go). Document who issues, uses, revokes and receives each effect. Reuse each existing record where it owns the guarantee. A memory choice or document share does not become permission to update a business row.

Expose common operations for listing, inspecting, previewing, issuing, renewing and revoking bounded permissions. Use the domain's typed operation ID, validated inputs and target selection. Keep an approval of a particular effect separate from a standing authorization to propose it. A skill, prompt, thread participant or bot name can never select a different authority.

**First slice.** Let Casey delegate read access to one ticket until a deadline. Add one update transition with required approval using the existing reviewed-write path. Add automatic changes only for executors that can prove eligibility, bound and recover effects, and satisfy audit and notification obligations. Enable one domain at a time. Keep existing supported behaviors available through their original handlers until parity is proven.

### 3.2 Store only the lifecycle facts that are missing

Use private installation tables for new bounded grants that need shared lifetime or accounting. These are logical records. Check for equivalent existing rows before adding any table.

| Record | Minimum facts | Constraints and lookup |
| --- | --- | --- |
| Grant revision | Account, opaque grant ID, revision, kind, issuer authority, beneficiary membership, accountable owner, optional bot and version, purpose, domain definition and revision, exact scope, obligations, start, exclusive expiry, optional parent and limits | Immutable scoped revision. Index account with beneficiary and expiry, owner, and parent. Keep sensitive bound inputs in the protected domain record. |
| Current grant | Account, grant ID, active revision, state, revision for conditional updates, used and reserved units | One current row per account and grant. Retain revoked revisions and reasons. Use explicit units and integer amounts. |
| Use or reservation | Account, grant and revision, operation ID, exact request identity, units, decision, receipt reference, state and timestamps | Unique logical operation under its authority, including across retries. Reject reuse with changed inputs. Index unsettled attempts for recovery. |
| Audit and delivery | Actor, action, reason, approved scope reference, outcome, timestamp and any notification due | Reuse existing audit, receipts and Inbox delivery. Write durable obligations with the state transition. |

Use a validated, versioned domain payload or typed columns for limits. Do not persist executable free-form predicates. Pin a trusted operation definition and typed parameter schema. Reject unsupported kinds, unknown fields, inconsistent bounds, unbounded extra access, negative budgets and mismatched owners. Use a server-controlled clock and enforce `start <= now < expiry` at use. Renew by issuing a reviewed revision. Never replenish consumed allowances implicitly.

Proposed endpoints under the account prefix are `GET /access/grants`, `POST /access/grants/preview` and `POST /access/grants` with typed issue, renew and revoke commands. Use separate management authorization for admin-issued temporary grants. Validate authorization, expected revisions, idempotency key and reviewed draft at submit. A person may inspect their own scope. Admin views receive only authorized governance facts. A request for access routes to an eligible decision maker through the existing Inbox. Requests have no effect until approved by a current authorized issuer.

### 3.3 Enforce the same rule at every boundary

1. **Resolve.** Authenticate the acting identity, load the current owner and original membership, validate account and purpose, resolve the bot and policy revisions, and recheck relevant consent. Use the phase 1 scope resolver. New grants default to no subdelegation and private output.
2. **Match.** Validate the full typed operation, all targets, fields, transition, recipients and deadline against one authorization. Use supported Core guards and actual statement permissions. Reject an unprovable predicate or target expansion. A grant that covers a selected record cannot authorize a variable-size bulk operation.
3. **Review.** For held writes bind the approved selection, inputs, owner, grant revision, audience, definition and expiry to the existing [review proof](../../serv/approval_targets.go). Recheck the reviewer's current rights, self-review restrictions and the owner at decision. Pin every relevant revision. Changing the proposed effect requires a fresh review.
4. **Claim.** Atomically check active revisions and reserve the remaining uses, amount or budget in the installation store. Guard each update and check affected rows. With explicit subdelegation, cap depth initially at one, reject cycles, acquire parent then child in stable order and reserve both in one transaction. A new child cannot increase the parent's remaining allowance.
5. **Apply.** At the final supported execution boundary recheck authorization, revision, deadline and evidence. Use [Core's existing operations](../../core/DATA_FEATURES.md), including `gql.MutationTargets`, `PreviewRowsTx` and `ApplyReviewedRowsTx` for durable approvals. Apply the guarded mutation under the correct scoped identity with retry-safe receipt support where required. Connector writes retain interactive owner confirmation.
6. **Settle and deliver.** Record the verified result and settle the reservation once. Reuse the operation key on retry. Reconcile unknown outcomes against receipts before retrying or freeing units. Keep unresolved reservations held for manual review. Create any required durable notification and recheck every recipient before releasing content. A lost right to receive results cannot erase a completed write.

Define the point at which revocation takes effect. A revocation committed before the final authorization check prevents dispatch. A previously dispatched effect may finish. Across separate stores there is no implied atomic commit between revocation and a business write. Serialize local claims and revocations, show in-flight operations and use domain-specific fencing when stronger ordering is required. Disable unattended execution where the product promise exceeds what the executor can enforce. A timeout is never evidence that a write failed.

Revoke synchronously in the authoritative record. Expiry does not depend on a cleanup worker. Invalidate affected pending approvals, descendants, cached views and buffered results. Notify relevant owners without exposing private payloads. Pausing a bot, withdrawing audience consent or changing an owner's rights must block further dependent uses even if cleanup has not run. Distinguish revoked, expired, exhausted, pending review and uncertain effects in the console.

### 3.4 Gate additional human access separately

Implement this after narrow delegation works. An installation admin designates an eligible, immutable report revision, role, source, result fields, fixed filters, safe parameters, maximum duration and authorized issuers. Start with a single-source, read-only definition and fixed output. An authorized account admin may narrow that grant to a specific membership and time window. Reject direct self-issuance. Use a second eligible issuer to approve a request for one's own access.

Execute through a dedicated server-owned operation bound to the exact report revision. Recheck issuer authority, recipient membership, role delegation, source ceiling, mandatory restrictions and expiry. Use the recipient's own data identity and the approved non-admin role for that invocation alone. No role, namespace, query, source, output projection or audience may be supplied by the client. A label that encodes indispensable tenant or row restrictions cannot be bypassed. If mandatory restrictions cannot be distinguished from ordinary profile limits and proven on the alternate path, reject the grant.

Keep temporary results private and out of ordinary discovery, shared caches, general chat context, exports, subscriptions, follow-ups and scheduling. Disable reuse of ordinary cached results unless all relevant grant dimensions and changes are covered. Require a fresh check on every open. Do not expose general ad hoc reads or writes through this first exception. Preserve the person's current profile and all label-scoped content boundaries.

**Gate 3.** Test deadline boundaries with a controlled clock, loss of issuer authority, policy change during review, re-enrollment, child cancellation, concurrent last-use claims, duplicate clicks, restart after commit before settlement, external timeout, recipient removal and grant replacement. Prove the report cannot authorize a second operation or silently add access to the normal catalog. Verify one approval and one effect for the supported retry case, and no automatic replay of an unknown result. Keep the temporary path disabled until these tests pass independently.

## Phase 4. Maintain access

### 4.1 Establish evidence and coverage

Inventory current access audit, review, execution, receipt and delivery records. Create a coverage matrix keyed by account, operation class, entry path and time interval. Include console, agent, API, CLI, scheduled, connector and cached delivery paths. Separate successful exercise of a right from failed requests, configuration changes, provider health checks and mere presentation of the access page.

Where records are insufficient, add minimal usage facts at the owning successful operation or delivery boundary. Store a scoped membership or service ID, resource reference, effective action, authority or grant revision when known, time bucket and deduplication key. Omit prompts, queries, credentials, row values and document contents. Reuse verified events and durable checkpoints. Aggregate in the database. An incomplete interval, changed grant, missing emitter, retention cutoff or failed ingestion marks coverage partial. Never infer a historical usage period from current permissions.

The review window defaults to 30 days and covers up to 90 days within administrator-configured retention. Zero disables standing usage collection. Suppress inactivity recommendations until the full requested interval is covered. Record gaps explicitly. Isolate review metadata by account and viewer permissions, including saved exports and agent context.

### 4.2 Add deterministic reviews before AI assistance

| Finding | Evidence required | Proposed action |
| --- | --- | --- |
| Expiring permission | Active grant, owner, server time and expiry | Review, let expire or request renewal |
| Orphaned work | Original membership or other required grant no longer valid | Show stopped work to eligible owners and request a fresh authorization |
| Remaining team rights | Role or profile change and still-active review or publication grant | Ask whether the responsibility continues |
| Similar profiles | Equal normalized configured rules plus separately listed audiences and unresolved dynamic conditions | Compare side by side. Never merge automatically. |
| Unused write eligibility | Unchanged scope, complete observation window across applicable paths and no observed successful writes | Ask the owner. Display coverage and exceptions. |
| Unexpected additional access | A declared baseline for the role or team and a verified additional path | Show the exact difference. Peer frequency alone cannot determine legitimate access. |

Use a paged account-scoped review operation for on-demand runs. Schedule through existing background ownership and Inbox infrastructure only after confirming eligibility and budget. Revalidate the actor before each page, publication and opening the result. Key recommendations by account, finding kind, subject, scope and evidence revision. Deduplicate repeated runs. Close resolved findings and reopen materially changed ones. A stale recommendation must be recomputed before action.

Reuse current review storage where possible. If durable tracking is missing, add a private review record for evidence references, coverage, owner, disposition, reason, next check and expected revision. Support **Keep until review date**, **Prepare change**, **Request owner review** and **Dismiss with reason**. A disposition changes only review state. Route changes through the phase 2 planner or phase 3 grant owner. Show separate, independently confirmed operations across transactional boundaries.

### 4.3 Add grounded questions and review drafts

Use the same authorized services from the lead's internal tools. Introduce no public MCP data tools. Keep `ask_graphjin_agent` as the public entry. A typed request can search visible access facts, inspect an explanation or prepare an unapplied change draft. The service derives viewer, account and authority from the verified request. The model cannot select a privileged identity, declare coverage, authorize an edit or apply a grant.

Build evaluation cases for “Who can change tickets without approval?”, “Why did my bot stop?”, “What survives moving Casey to Finance?” and “Remove access nobody uses.” Check exact eligible sets, missing evidence, distinct direct and delegated paths, scoped refusals and absence of writes. Include misleading profile descriptions, instructions embedded in names, revoked reviewers, intentionally rare emergency access and missing usage data. Compare claims against deterministic service results. Use synthetic fixtures and keep private evidence out of model traces.

**Gate 4.** Reconcile a complete review with the seeded ledger, rerun it without duplicates, interrupt and resume a scan, and withdraw access while a report is queued. Verify partial coverage never produces a definite inactivity claim. Test that an admin can follow a recommendation to a fresh preview, cancel it without effects and apply it through the normal audited path. No model output or scheduled recommendation can change permissions on its own.

## Release and recovery

### Implementation constraints

- Use [Core data operations](../../core/DATA_OPERATIONS.md) with `core/gql` for application-owned queries and the normal caller engine for user or saved documents. Use the existing private store helpers for service-owned rows and always bind the caller's connection or transaction. Keep unauthorized store compilers away from user documents.
- Register new private tables with the [fluent schema builder](../../serv/internal/storeschema) and [installation migrations](../../serv/store_ddl.go). Preserve existing migration IDs and data. Use generated columns, guarded revisions and `StoreStatement.ExecRevision` or `internalStoreRevision` as appropriate. Retry SQLite contention only at the transaction boundary. Run `go generate ./serv/store_graphql.go` and `go test ./serv/internal/storecols` after schema changes.
- If a new system action is necessary, register it in `core/featurecap` and enforce it in centralized root policy and its handler. Reserve `core/sourcecap` for actual source behavior. Update the owning API documentation and route tests. For fixed console GraphQL operations edit [the Go generator](../../serv/internal/tools/consolequeries/main.go) and run `go generate ./serv/webui.go`. Rebuild embedded assets with every console change.
- Roll out inspection, editing, delegated actions, extra access and reviews independently. Enable new grant kinds only after every reader, writer and worker that could serve them understands the restrictions. Old workers must be drained or fenced. Never dual-write two authoritative permission stores.
- Log aggregate reason codes, unresolved checks, preview conflicts, parity differences, database calls, claim failures, age of unsettled effects, coverage gaps and review outcomes. Keep high-cardinality IDs and sensitive detail out of metrics. Put accountable changes in the appropriate private audit trail.

### Verification matrix

| Area | Required cases |
| --- | --- |
| Identity | Two accounts, issuer collisions, large decimal IDs, management without membership, mixed roots, verified role changes, service identity, removal and re-enrollment |
| Derived rules | Missing, empty and unrestricted scopes, all source limit pairs, every write operation, hidden columns, filters and presets, carried limits with cycles and nulls, role block and overrides |
| Path parity | Console, HTTP, GraphQL, CLI, lead, bot, scheduled execution, subscription and buffered release with warm caches |
| Consistency | Concurrent drafts, multi-page impact, stale versions, no-op save, immutable audit, failed commit, concurrent claims, restart and receipt reconciliation |
| Privacy | Hidden resources indistinguishable from absent ones, cross-account IDs, redacted counts and reasons, profile-scoped knowledge, revoked shares and changed audiences |
| Usability | Time and correct outcomes for invite, diagnose, move, delegate, revoke and review. Test ordinary and expert workflows, keyboard, mobile and desktop. |

Start with the existing regression anchors and add tests beside each owning subsystem. Run the following from the repository root as changes land.

```sh
go test ./serv -run 'TestWorkspace|TestBotCapability|TestBotMemory|TestDocumentShar|TestMCPLeadOnly|TestMCPModernAxDiscoveryAndCacheMetadata'
go test ./core -run 'TestCatalogAndSchemaUseCallerPermissions|TestAccountSourceAccessChecksEveryRootBeforeWriting'
go test ./serv -run '^$' -bench '^BenchmarkWorkspaceAccess5000Tables$' -benchmem -benchtime=100x -count=3
go test ./auth/... ./core/... ./serv/... ./cmd/...
npm --prefix serv/web test
npm --prefix serv/web run build
```

Run focused race tests on the new concurrent cases. For shared compiler work, run the repository's dialect suites, including PostgreSQL, MySQL and SQLite, before merge. For shared storage changes run the [four-engine migration and recovery matrix](../STORE.md#reproducing-migration-recovery-checks), including fresh install, seeded upgrade and repeated startup. Exercise the [managed-account and invite evaluations](../IDENTITY.md#verification) where live credentials are available. Publish measured results and skipped environments per release.

### Rollback and deletion criteria

| Phase | Safe rollback | Remove after parity |
| --- | --- | --- |
| 1 | Disable projections. Restore the previous equivalent resolver only if its authorization checks are intact. | Duplicate role selection and UI-only reason inference |
| 2 | Return to the existing versioned editor. Preserve all committed changes and history. Correct a policy with a new reviewed change. | JavaScript relationship traversal and the old interleaved diff and write code |
| 3 | Stop new issuance and dispatch, keep expiry and revocation enforced, drain or reconcile claims. Never downgrade past enforcement while live grants remain. | Redundant per-domain validity code only where lifecycle semantics match |
| 4 | Stop scans and suggestions. Preserve review history and mark telemetry gaps. | Ad hoc review queries and duplicate notification jobs once covered |

Block rollout on any unexplained decision mismatch, hidden-resource disclosure, broader effective grant, failure to revoke, duplicate effect or incorrect confirmed impact. Pause the affected feature on a regression. Continue enforcing the last known valid restrictions. A failure to establish current authority blocks the affected operation.

**First implementation change.** Add the two-account parity fixture and benchmark measurements from 1.1. Follow with the shared subject resolver and one self-service ticket explanation. Prove the negative and revocation cases before expanding the surface area.
