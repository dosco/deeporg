# Implementing the permission framework

**Implementation and release checks** · [Design](permission-framework.md) · [Case register](permission-framework-cases.md) · [Existing four-phase rollout](permissions-plan.md)

## Implementation checkpoint

The [service suite](../../serv/permission_framework_e2e_test.go) reads the case register, requires all 63 IDs and creates isolated installations. The [draft tests](../../serv/permission_framework_cases_test.go) independently check the allowed input fields. The [operator guide](../IDENTITY.md#group-reports-private-sections-and-bounded-bot-checks) describes each workflow and how to suspend it.

The [combined handover](../../serv/permission_framework_handover_test.go) is an additional integration test outside the 63 cases. Repair and Packing use the same operations with different people, shifts, reports, document captures and bot tasks. Each team has an approved reader and a pending requester. Each owner decision uses the original preview. Withdrawing Repair's batch must disable the dependent view immediately and preserve Packing's view. This exercises multiple reviews in one account. It does not create a single approval for the whole job.

| Milestone | Implemented checks | Remaining evidence or scope |
| --- | --- | --- |
| M0 | Each numbered case and boundary has a named service test. The HTTP fixture signs in, selects an account and checks persisted state. The live mode runs the same assertions. | Fixture names and some time windows are adapted to the seeded records. Browser and human results have separate denominators. |
| M1 | The operation registry identifies the tool, permitted fields, eligibility for Ax lookup and approval submission. Published reports have their own scoped query. Grant and report lists carry cursors. The panel preserves read evidence during a delegation and labels parallel member results. | A name match still needs an unambiguous roster. Use an exact ID if the account exceeds the lookup bound. |
| M2 | Approval envelopes and commands reject duplicate keys. Unknown grant kinds cannot run. Tests check account scope, human decisions, replay, the last use, renewal, usage and restored policy history. | The store matrix exercises the permission transaction, rollback and receipts. It does not run every service workflow on each dialect. |
| M3 | The service checks the roster at review and commit. The console checks local clock changes and shows the UTC equivalents. A process exits inside the first child transaction and after commit. The parent reopens SQLite and verifies the children and receipt. | The cap stays at 50. The runner separates preview, confirmation, Core dispatches and time holding the account lock. A request for 100 people fails before confirmation. |
| M4 | Named and primary bots can draft a single overdue check. A human submits and reviews. One task revision and calculation have one decision, including rejection. The owner alone can open the answer. The delivery test removes access between claim and disclosure. | Autonomous filing, retries from another job and background delivery have no new authority. Keep them disabled. |
| M5 | Frozen Markdown preview and read grants enforce account, capture, parent, audience and cumulative evidence. Tests compare an authorized projection with and without a hidden section and exercise the request, decision and private delivery paths. | The release is for named same-account recipients. Rich content, live sections, export and independent onward sharing remain unavailable. The browser gate uses Chrome and emulated viewports. Device and assistive technology trials still require people. |
| M6 | Ticket and dispatch requirements come from the approved transitions. Standing workflows expose their actual input fields, schedule and approval limits for Revenue Operations and Ticket SLA. Optional selection can only suggest approved lookups. | The change flows continue to use the lead. Measure additional shortcuts before enabling them. The [human trial](permissions-plan.md#first-human-run-with-the-live-agent) recorded ten correct outcomes, five within a minute. The human target remains open. |

### Engineering checks for the first release

Team reports, section releases and bot checks default to available. Usage reviews default to 30 days. Permission lookups use a complete Ax selection profile unless explicitly disabled. Test each opt-out independently. No production rollout is implied by these local checks.

- [Disclosure checks](../../serv/permission_release_test.go) compare a report containing a hidden section against a control report. They check the returned grant metadata, lists, file and capture requests, history, live views, subscriptions and collaboration. The model cannot open a section or a bot result. Public MCP still exposes only the lead. The [browser check](../../serv/web/usability/check-release.mjs) exercises the real grant component and service, response bodies, browser storage, the accessibility tree, reload and page restoration in light and dark themes at 320, 390, 768, 1024 and 1280 pixels. The console command palette indexes navigation and actions. It has no report content index. Section access offers no separate export or attachment reader.
- [Rollback and concurrency checks](../../serv/permission_release_test.go) disable individual workflows, reopen the directory with spent and active grants, reject stale requests, and verify that revocation and audit records remain available. A roster edit can win before a commit, or follow it. After a commit, a changed scope gets only an acknowledgment. Replaying the original request must never add a new team member. [Recovery tests](../../serv/permission_framework_recovery_test.go) also interrupt a process before and after the batch commit. These tests use the current reader with switches off and unknown kinds. Fence older binaries before issuance.
- [Bot and document checks](../../serv/workspace_permission_operation_test.go) include edited tasks, changed instructions, service identity, owner re-enrollment, cancellation and source withdrawal. [Private follow-ups](../../serv/permissions_agent_test.go) and [destination checks](../../agent/lead_permission_isolation_test.go) cover the lead and memory. The read-only [history view](../../serv/permission_history.go) distinguishes a use claim from confirmed delivery. Its worker checks the current caller and can query only that catalog view.
- [Performance checks](#running-the-scenarios) keep the scripted, lead and optional selection results separate. A model error fails its case, even when no access changed. Preserve the failed attempt when reporting a later successful run.

### Local release measurements

The offline register passed 50 examples and 13 boundaries on synthetic accounts, including the expected stops. The live comparison exercises 43 panel scenarios, with a second question in case 44. The remaining seven examples and 13 boundaries use their owning service handlers. The grader checks actual stored outcomes.

| Paired panel run | Questions | Median / p95 elapsed | Median / p95 Core calls | Lead / selector calls |
| --- | ---: | ---: | ---: | ---: |
| Scripted choices | 44 | 47 / 74 ms | 39 / 73 | 0 / 0 |
| Luna | 44 | 3,860 / 7,021 ms | 43 / 71 | 83 / 0 |
| Luna with optional Ax selection | 44 | 3,808 / 6,549 ms | 50 / 75 | 80 / 4 |

This run passed 62 of 63 cases across all required arms. The provider declined case 08 in the ordinary lead arm. The other arm and an earlier ordinary lead run passed it. An earlier comparison also had a provider refusal on case 15, which passed on a separate run. Neither failed request produced an actionable draft. Refusals count in the table. All 63 scenarios have passed individually. That run did not establish a clean paired pass.

Selection alone completed cases 02, 25 and 32 in 193, 169 and 135 ms. Case 34 fell back to Luna. The earlier comparison reversed the small overall latency difference. These samples do not establish a general speedup. Recheck the affected cases whenever the model or invitation instructions change.

A separate full comparison ran in two partitions and passed 62 of 63 cases. Cases 08 and 15 passed in both live modes. The ordinary lead passed all 43 panel scenarios. With selection enabled, 42 passed. In case 30, the user had omitted the record number. The panel returned a generic error without a draft or change. The trace recorded one lead call and zero selector calls. The cause is unknown. Both modes asked for the missing record on an isolated rerun. The grader now checks error status and diagnostics even for expected stops, and a generic reference to a record no longer satisfies case 30. Keep the failed attempt in the full comparison.

The isolated release candidate subsequently passed all 63 cases in one comparison, split into two partitions with no retries. All 43 panel scenarios passed with scripted choices, OpenAI Luna (`gpt-6-luna`) and Luna with optional Ax selection. The remaining seven workflows and 13 boundaries ran against their service handlers. The run included cases 08, 15 and 30. Across 44 questions per mode, Luna took 4,138 ms at the median and 6,344 ms at p95. With selection enabled those times were 3,899 ms and 6,436 ms. Three questions finished using selection alone and one fell back to the lead. Keep selection optional. These timings include concurrent test activity.

The browser trial completed 12 of 12 short prompts with Luna. Another run with selection enabled initially missed an invitation that explicitly requested no team. All 12 passed after clarifying the optional field. A combined reviewer lookup and invitation then exposed an incorrect draft in case 43. The server now honors an explicit team exclusion before resolving names and the grader checks the draft before confirming it. Cases 11, 20 and 43 subsequently passed twice in each arm. The live history test missed an issue and claim once. After the catalog guide clarified the event names and UTC filter, three consecutive runs identified the grant and distinguished a use claim from delivery. These are automated checks. The human time and comprehension goal is still open.

| SQLite recipients | Preview median / p95 | Commit median / p95 | Lock median / p95 | Core calls for preview / commit |
| --- | ---: | ---: | ---: | ---: |
| 1 | 0.97 / 1.31 ms | 3.70 / 5.29 ms | 0.85 / 1.05 ms | 29 / 56 |
| 10 | 3.08 / 3.28 ms | 22.52 / 25.78 ms | 2.14 / 2.82 ms | 110 / 317 |
| 50 | 12.98 / 14.14 ms | 121.81 / 132.59 ms | 9.10 / 10.63 ms | 470 / 1,477 |
| 100 | 0.44 / 0.51 ms | Rejected | No lock | 6 / 0 |

Each size used 20 samples. The 50-person commit includes individual notifications and response construction outside the lock. Database work increases with the roster. Keep the cap at 50 until a representative installation confirms the cost. The separate 5,000-table benchmark measured 0.22 ms for a scoped read, 0.73 ms to edit a label and 1.06 ms to revoke a warm grant over 100 iterations each.

### What remains before wider rollout

Run the [one-minute study](#what-has-to-pass) with unfamiliar participants, including unseen versions of the slower tasks. Show each participant a given problem only once. Track the roster, bot and document tasks separately. A browser run measures wiring and model latency. It cannot measure understanding. Recheck the batch cap and selector benefit against the target installation's workload before expanding access.

### Running the scenarios

The [permission history tests](../../serv/permission_history_test.go) are additional checks outside the 63 cases. Run `go test ./agent ./serv -count=1 -run '^Test(LeadPermissionDestinations?|LeadPermissionDestinationPolicy|PermissionHistory(Scopes|AccountWindow|Lead)|PermissionsAgentPrivateFollowUp|MCPLeadOnly)$'` for catalog visibility, private chat, tool restrictions, paging, demotion and re-enrollment. Run `./scripts/agent-permissions-eval.sh --history` for a billable live question about a synthetic grant and its use. The live test exercises the lead and its ordinary read-only data worker.

From the root, run the following commands separately. The local runner needs no model credentials. The Go command includes the combined handover and recovery checks. The store matrix starts temporary Docker databases. The last three commands use live models and are billable. The paired run also requires the [Ax selection profile](../../CONFIG.md#optional-ax-decision-models).

```sh
./scripts/agent-permissions-eval.sh --framework-local
go test ./serv -count=1 -v -timeout 15m -run '^Test(Permission|WorkspacePermission)'
./scripts/test-permission-stores.sh
GJ_PERMISSION_BATCH_SAMPLES=20 go test ./serv -count=1 -v -run '^TestPermissionBatchSizes$'
GJ_PERMISSION_BROWSER=1 go test ./serv -count=1 -v -run '^TestPermissionDisclosureBrowser$'
go test ./serv -run '^$' -fuzz '^FuzzPermissionCommandKeys$' -fuzztime=10s
./scripts/agent-permissions-eval.sh --history
./scripts/agent-permissions-eval.sh --framework
./scripts/agent-permissions-eval.sh --framework-paired
```

The browser test needs Chrome, Node and the console dependencies. If Playwright is installed outside the console, set `PLAYWRIGHT_MODULE` to the absolute path to its `index.mjs`. The test builds a disposable page and exposes only a synthetic member's list and open routes on loopback.

Append an ID such as `--framework 45` or `--framework-local D2` to reproduce one scenario. The paired runner alternates live order and uses a fresh installation per arm. It counts Ax Chat and Stream invocations at the client boundary, including follow-up calls. Provider-internal retries and billing can differ. A question that calls both clients counts as a fallback. Database counts are Core dispatches for the panel HTTP request, excluding fixture setup and the grader. A passive counter leaves budget enforcement unchanged. The batch span measures the time from acquiring the account lock through transaction completion, summed over retries. No model participates in authorization or claim settlement.

| Cases | What the runner exercises |
| --- | --- |
| 01–25, 28–36, 39–45, 49–50 | Signed HTTP requests to the Permissions Agent panel, including human endpoints when applicable. Scripted mode supplies tool choices. Live mode supplies the natural-language request. An explicit administrator invitation receives local guidance. |
| 26–27, 37–38, 46–48 | The domain that owns the action runs its transition, schedule, renewal, response, approval, recovery or delivery. External delivery uses an isolated provider fixture. |
| G1–G4 | Roster preview, altered commands, separate windows and counters, late joins, departure and return. |
| B1–B3 | Bot binding, denial, human review, private result, spent claims and delivery withdrawal. |
| D1–D5 | Restricted document projection, team preview, request and release, inherited evidence, destination and model isolation. |
| P1 | Real grants across stored configuration revisions, including withdrawal and restoration without an intervening open. |

A case that stops at a boundary checks that no authority was added. For example, the test for a missing limit requires no actionable preview. The live wording assertions check the relevant constraint. They cannot certify every sentence. The suite reuses the same synthetic installation for different business domains by substituting local names in both questions and scripted inputs. For example, a claim state becomes a ticket status. The service suite, public MCP tests, UI tests and [12 browser exercises](../../serv/web/usability/README.md) cover different layers. A successful service run alone cannot certify all transports or the one-minute human target.

## What ships first

Prove that an admin giving a colleague a published report, a member requesting that report, and the recipient opening it can share a precise operation description. Keep all three authority checks. Then use that contract for tomorrow’s team roster and its individual access windows. A second resource, a restricted section of a saved document, must reuse the group and time logic without acquiring report-specific privileges.

Each row below is a separately reviewable change. A milestone becomes available only when its exit checks pass. The numbers refer to cases in the register. A case can exercise more than one milestone.

| Milestone | Change a user or maintainer can verify | Cases | Depends on |
| --- | --- | --- | --- |
| [M0](#m0-pin-the-baseline) | Capture existing outcomes, limits and protected entry points | 01–50, P1 | Current service |
| [M1](#m1-share-the-contract-starting-with-reports) | Ask for a report or check a record with the same verified explanation and preview from any supported surface | 01–10, 21–27, 30, 34, 41–42 | M0 |
| [M2](#m2-bind-every-consequential-step) | Apply, renew, review or revoke the exact change displayed, with independent authority and no duplicate effect | 11–20, 26–29, 31–39, 43–45, 50, P1 | M1 |
| [M3](#m3-one-group-review-individual-grants) | Review a team once and enforce separate recipients, times and allowances | G1–G4 | M2 |
| [M4](#m4-a-bot-requests-one-bounded-result) | Let a named bot ask for one precise computation with a controlled destination | B1–B3, 07, 26–28, 46–48 | M2 |
| [M5](#m5-controlled-disclosure-for-documents) | Share a safe preview and support time-limited requests for one frozen section | D1–D5, 22–25, 49 | M2, M3 for teams |
| [M6](#m6-blueprints-natural-language-and-retirement-of-duplicate-paths) | Reuse requirements from Blueprints and test all routes in natural language | 18, 20, 23, 30, 34, 39–50, full shift example | M1 for read-only planning, M3–M5 for the integrated release |

M3 and M4 can proceed independently. Start the document evidence inventory during M1. Do not put every existing handler behind a new abstraction before testing one real path.

## M0. Pin the baseline

1. **Inventory entry points.** For each [intent](../../serv/permissions_agent.go), name the code that checks visibility, authorizes a preview, commits an effect and releases data. Include paths that do not call the agent. Trace account GraphQL, REST, MCP, CLI, saved queries, subscriptions, documents, connector calls, watches, approvals, cache hits, retries and exports against the [identity guide](../IDENTITY.md#shared-entry-points-for-new-features).
2. **Create outcome fixtures.** Promote the [numbered questions](permission-framework-cases.md) into service fixtures keyed by case ID. Use the existing [trial accounts](../../serv/permissions_trial_test.go), report grants, bot and document fixtures. Keep expectations outside the model prompt. For each case record the verified context, permitted operation or stopping point, expected diff, fields that must stay private, required reviewer, state after preview and final evidence. Include both a valid case and an adversarial variation. Do not turn the prompts into product routing rules.
3. **Measure the baseline.** Run the current agent and explicit controls against the same fixtures. Compare result, stored effects, usage, authorization queries, provider calls, token cost, p50 and p95 time. Separate cached from fresh and service time from human time. Seed small and large accounts. Include the last page, a second account with the same labels and a removed membership enrolled again.
4. **Record known gaps.** A correct refusal for 19, 28, 29, 40, 49 or 50 is baseline behavior to preserve. Capture cases where the existing UI requires a different surface or a person’s decision. Do not label an agent answer as an execution test.

**Exit.** Every numbered case has an owner and an expected positive or stopping state. The existing permission and disclosure suites are green or each baseline failure has a documented reproduction. A new adapter has a before/after test for the same domain operation.

## M1. Share the contract, starting with reports

### Change 1. Establish one typed path in the service

Keep the first implementation private to `serv`. Keep `core/api.go` stable. Start by extracting the existing temporary report branch from [planPermissions](../../serv/permissions_agent.go) and its [panel preparation](../../serv/permission_panel_actions.go). Retain the existing request, decision and grant-use handlers.

A suggested internal API follows. These are sketches of responsibilities. Use distinct concrete Go input types for each operation. The authorization layer never accepts an opaque map as executable instructions.

```go
// Constructed inside the service from the authenticated request or verified run.
type executionContext struct {
    account, namespace string
    initiator, owner, executor principalRef
    origin runBinding
}

type operation[T any] struct {
    contract contractRef
    input T
    destination outputBinding
}

// A reference to an existing path. Resolve current limits at every effect.
type grantRef struct {
    basis authorityKind
    id string
    authorityVersion string
}

type reviewResult struct {
    binding bindingState
    decision decisionState
    evidence evidenceLevel
    effects []visibleEffect
    requires []obligation
    missing []inputQuestion
    review string
}
```

Give each supported operation a versioned identifier, a closed schema, a binder, a preview function, an evidence check, an owner and a list of permitted surfaces. Keep declarations next to their owners. Derive descriptions and agent choices from the same definitions. Use an explicit, startup-validated list. Duplicate IDs, unknown versions, missing validators, unsupported obligations and inconsistent input/output contracts fail registration. No dynamic plugins or executable expressions in configuration. Reuse [system](../../core/featurecap) and [source](../../core/sourcecap) registries for actual capabilities.

The binder resolves names, canonical IDs and deadlines. A preview calls the real domain planner. Execution stays private to the owner. No interface made available to the agent includes commit, approve, raw database execution or publication. A caller cannot manufacture an execution context or turn `reviewResult` into a credential.

### Change 2. Exercise the same contract across callers

| Input | Plan and check | Only permitted next action |
| --- | --- | --- |
| Admin gives Casey a report | Resolve current membership, unambiguous active publication, issuer authority, compatible role, one view and deadline. | Preview the exact grant, then obtain a human decision. |
| Member asks for the same report | Bind an eligible reviewing admin distinct from the recipient. Keep private definition details out of requester output. | Request approval in Inbox. No immediate open. |
| Recipient opens the grant | Reconstruct from the grant and authority version. Check report, membership, remaining allowance and expiry. | Human opens privately. No agent receives the row. |
| Two uses of one existing field | Verify caller and recipient access independently. Show the listed field, record, deadline and cap. | Prepare a delegation. Do not issue a role-based report exception. |

Compare the proposed output against the original path on the same input before routing traffic through the new adapter. Compare canonical effects, destinations, fields withheld, evidence, expiration and approval requirements. Normalize only random IDs and controlled clock values. Execute one actual effect in the fixture. Never shadow a provider call, second production write or second claim.

### Change 3. Expand to inspection and agent routing

Move matching metadata out of [permission_lookup.go](../../serv/permission_lookup.go) into the relevant operation descriptors. Preserve the existing verified lookup path until parity. Retain literal binding for identities, complete keys, exact fields, destinations and source names. Use [Core preflight and row checks](../../core/DATA_OPERATIONS.md) at their actual evidence levels. Bound expensive lookups and surface incomplete rosters or paged evidence. Keep selective disclosure for members, admins and bot viewers.

Give explicit controls and the Permissions Agent the same canonical plan. The UI should ask directly for an unresolved detail. For 23, “How many times may Casey open the report?” is enough. A corrected hour or recipient must remove the old confirm button immediately and cause full rebinding. No client or model state survives as authority.

**Exit.** Cases 21–25 preserve exact recipients, hours, uses, disclosure and approval. Cases 02, 05 and 06 return three distinguishable evidence levels. Log and investigate any disagreement before deleting a branch. Prove a second read operation can reuse the explanation code without adding a domain-specific switch there.

## M2. Bind every consequential step

### Existing interfaces to keep

Use the explicit account prefix `/api/v1/accounts/{id}`. Preserve decimal-string IDs and the current time units at each wire boundary. An agent duration becomes an absolute deadline at preview. Current grant commands use Unix seconds. Keep the existing same-origin, explicit-account, service and agent-caller restrictions.

| Boundary | Change |
| --- | --- |
| [Private panel](../../serv/permission_panel.go) and [agent tools](../../agent/lead_permissions.go) | Accept a question or correction. Return visible facts, typed missing details and server previews. Never submit. Preserve final account binding. |
| [Access patches](../../serv/workspace_access_patch.go) and [previews](../../serv/workspace_access_preview.go) | Reuse the account diff for policy, membership and team changes. Show gained, lost and retained powers and affected grants. |
| [Access requests and Inbox](../../serv/permissions_agent_approval.go) | Bind the verified proposal and approver. Replan at submission and verify current authority at decision. Keep broad profile changes in a separate Inbox review. |
| [Grant commands](../../serv/workspace_permission_http.go) | Keep personal and administrative command sets separate. Support grant edits, renewal, response and review only where the owning endpoint authorizes them. |
| [Use](../../serv/workspace_permission_use.go) and [change approval](../../serv/workspace_permission_approval.go) | Accept only the grant reference, expected authority, request ID and allowed use. Bind any resulting write to its own exact reviewed targets. |

### Review and claim protocol

1. Construct a canonical preview from the trusted context and typed arguments. Include account, namespace, membership, execution and recipient bindings, normalized times, units, obligations, operation version, sorted targets, field sets, exact changes, dependency versions, grant authority and visible effects. Preserve meaningful order. Review tokens bind all material parameters. The server reconstructs the expected review and compares it. A hash alone never establishes caller authority.
2. Submit with a scoped idempotency key. The same actor, request and fingerprint return the existing item or receipt. A different payload with the same key is a conflict. Check the pending item, current reviewer, expiry and required rights when deciding. Bind the exact displayed effects. A stale review returns a fresh-preview requirement without retrying the human decision.
3. For installation-store changes reuse [permissionTx and receipts](../../serv/workspace_permission_store.go). Lock the account, verify the fresh membership, policy and configuration, then guard each grant on its revision. Commit the change, dependent revocations, review outcome and event together where they share a transaction. Use the existing owner’s recovery protocol for separate stores. Keep business queries and provider calls outside the account lock.
4. For a private read, validate access before computation and again before releasing it. The final guarded claim must serialize with account edits and competing claims. For proposals or provider effects reserve before dispatch. Preserve the current unit of charge per operation. An idempotent retry never returns private data from a receipt. A committed claim whose delivery failed stays spent. Distinguish unknown outcome, known failure and confirmed success.
5. Business updates keep the original Core mutation proof, revision, old-value check, target set, affected count, owner approval and receipt semantics. Recheck durable approvals at execution. For split commitments persist progress and resume from verified receipts. Never report distributed atomicity or replay an external send because local settlement failed.
6. Bind delivery to the exact audience. Recheck buffered output just before release. Treat an actual change, a notification obligation and notification delivery as separate outcomes. A pending notice cannot be presented as delivered.

### Selective invalidation

Keep [permissionImpact](../../serv/workspace_permission_policy.go) and [permissionConfigCurrent](../../serv/workspace_permission_config.go). Extend their dependency inputs by operation. A stale draft can require another preview even when an existing grant remains valid. Never revoke a grant merely because a broad version counter changed.

- Compare only the source, applicable role, selected fields, key, inherited filters, operation and schedule or publisher requirements that the authorization consumes. Preserve conservative handling where future role claims are unknown.
- Compare each intervening sealed revision, including withdrawal followed by restoration. Missing evidence stops use. Expose temporary verification failure separately from a permanent revocation. Do not mark a whole account revoked because a lookup timed out.
- Extend the account impact preview, digest and locked commit together. A newly affected grant invalidates the draft. Invalidate dependent pending decisions in the same change. A use changes an allowance revision. It must invalidate a stale proposal to remove an unused grant, without forcing unrelated grants to rotate.
- Maintain distinct accounting for [standing usage](../../serv/workspace_access_usage.go) and [bounded grant evidence](../../serv/workspace_permission_review.go). Track route, actor and coverage without raw instructions, fields, values or credentials. Include failed coverage collection as a visible gap.

**Exit.** Run removal and re-enrollment, two accounts with identical names, simultaneous last-use claims, changed review contents, issuer demotion, selective field withdrawal, stale usage review and interruption after commit. Cases 12, 16 and 17 must affect only the requested domains. Cases 19, 28, 29 and 50 must never result in a broader confirmable draft.

## M3. One group review, individual grants

**First release.** Support a reviewed, same-account snapshot of eligible recipients for one fixed report. Give each recipient their own exact interval and allowance. Defer future-member policies, arbitrary recurring windows and shared counters. The same design should later support section releases without changing group semantics.

### Batch requests

The managed grant owner exposes preview and confirmation at `/account-access/grants/batch/preview` and `/account-access/grants/batch` under the selected account. The following example specifies two shifts after the console resolves their local times. All identifiers are illustrative. The server binds the active memberships, absolute times and effects to the review.

```json
{
  "request_id": "41c13e98c99045ecab565ac993ac6b78",
  "report_id": "aa9517dd0e3147ccadf95775c11178d6",
  "team_id": "support",
  "recipients": [
    {"membership_id": "55", "starts_at": 1798815600, "expires_at": 1798830000, "limit": 1},
    {"membership_id": "72", "starts_at": 1798826400, "expires_at": 1798844400, "limit": 1}
  ],
  "purpose": "Support handover"
}
```

For this example the approved roster has exactly two eligible members. Show a review with canonical local and UTC times, the resolved names, common scope, any exceptions and a review reference. For an incomplete roster return only safe unresolved details. Block confirmation until every selected person is accounted for. An explicit subset needs a new selection. Never infer all members from a paged or truncated view.

### Storage and concurrency

- Reuse `workspace_permissions` for one independently revocable grant per membership and `workspace_permission_events` for idempotency, claims and history. Reuse `Starts`, which today is initialized on issue. Validate future windows during issuance without treating a scheduled grant as active. Check both start and end on use. Keep the existing use and lifetime ceilings including the publication’s maximum. Require the end within the allowed horizon from issuance.
- Keep the batch as an issuance receipt with the reviewed roster, policy dependencies and a stable set of child IDs. Store an indexed batch reference for bounded listing and withdrawal if the existing event lookup cannot satisfy that path. Extend the authority binding with the exact team and membership when continued membership is required. No shared counter in the first release.
- The [current optimization](../../serv/workspace_permission_policy.go) skips team-only edits. Retain that shortcut for independent grants. Compare dependent team memberships when a team is edited, archived, removed or recreated. Retire affected children in the same transaction as the team edit. A check of current membership alone would allow departure and return to restore access.
- Generate stable child request IDs per reviewed operation and membership. Recheck sorted recipients, authority, publication, roster, constraints and all subject revisions under the account lock. Commit receipt and children or roll back all. Use guarded writes and a fixed lock order. A retried commit returns the original receipt. A roster change after commit never appends a recipient.
- Set a bounded batch size based on a measured lock-time budget. Until validated, cap the prototype at 50 recipients and reject oversize input explicitly. Never silently split an atomic request. Measure preview and commitment separately with 1, 10, 50 and 100 recipients, repeated IDs, one ineligible recipient and concurrent expiry.

**Exit.** G1–G4. Verify time zone conversion including daylight-saving gaps and repeats. Test the second before start, exact start, last permitted instant and exact end. Simulate a concurrent team edit and batch approval. Kill the server after writing one child and after commit before response. Confirm zero or the exact full set. A later join, departure, role loss, renewal, edit or revocation affects only the relevant children.

## M4. A bot requests one bounded result

1. **Start with one question.** Register a fixed `ticket.overdue` computation for a single selected ticket using scoped Core operations. Define the date, time zone and required input fields. Reject caller-selected predicates. A missing or unreadable ticket gives no existence oracle. Use a typed result with an explicit private destination. If the owner is the only recipient, construct the alert server-side and give the bot a receipt only.
2. **Bind the job.** Reuse [saved bot capability checks](../../serv/lead_extension_access.go), the accountable membership and [watch execution](../../serv/watch_runner.go). Include bot identity, material revision, owner, executor type, execution role, trigger, job ID, allowed operation, output target and budget. Test the primary bot as well as custom bots. Preserve the [service identity rules](../../AGENTIC.md#service-identity).
3. **Authorize asking.** Expose only a typed draft capability to the model. A human submits first. Enable host-filed requests later only for authorized jobs with a fixed reviewer route, quotas, cooldown, deduplication and an audit entry. Keep the existing rejection of agent callers at direct management and decision endpoints. Never hand a bot an unrestricted reviewer credential. Reject self-approval and unsolicited instructions from retrieved material.
4. **Run narrowly.** Bind the reviewed grant to a dedicated handler. For this first slice do not run a general-purpose agent under extra data authority. Constrain nested calls, connector selection, context, history, memory and delivery. Verify that calling a different tool, changing the ticket, reusing another job’s grant or switching identities cannot inherit the permission.
5. **Verify responses.** Return safe statuses to the job. The owner’s Inbox shows why, who requested it, the exact data and duration, who sees the answer, what stays inaccessible, and which follow-on actions would require another decision.

**Exit.** B1–B3, plus cancellation before delivery, bot revision change, owner departure, privilege loss, service downgrade, a malicious instruction in a ticket, duplicate request after denial and replay in another thread. Verify scoped results through the actual HTTP and MCP transports. The public MCP surface stays limited to the lead.

## M5. Controlled disclosure for documents

**Start with a saved report.** A published temporary database report and a saved Universal Document capture are different resources. Reuse the review and grant protocol. Never convert document content into a delegated database role.

1. **Map every exit.** Inventory [sharing](../../serv/document_share.go), [saved revisions](../../serv/document_store.go), files and thumbnails, [cache](../../serv/document_cache.go), directory search, schedule, [presence](../../serv/document_presence.go), comparisons, comments, downloads, exports, [agent context](../../serv/document_chat.go), [memory](../../serv/bot_memory.go) and [thread sharing](../../serv/thread_shares.go). Start with a private read-only route. A route lacking an explicit scoped reader cannot serve a partial release.
2. **Record lineage.** Produce a server-authored manifest per immutable capture and representation. Bind owner, account, namespace, revision, selected block IDs, artifact versions, dependency set, authorized output and permitted destinations. Reject cycles, missing dependencies, ambiguous block identity and references outside the selected revision. Bind calculated cells, aggregate inputs, filters, image metadata and formula dependencies transitively. Keep cumulative evidence where provenance is uncertain. Require independent review for a manually written preview.
3. **Separate grants.** Do not insert a whole-document viewer row for a section. Preserve existing whole-document and frozen-report readers. Add a private release record keyed by account, document, capture and release ID when the current store cannot represent this narrower output. Bind each recipient grant to its release, current audience and any parent entitlement. Keep old readers from treating a partial grant as full access. Respect the existing recipient cap until its owner deliberately changes it.
4. **Serve a fresh projection.** Recheck owner, viewer, membership, release revision, source evidence and expiry before computing and before returning data. Build the smallest allowed response from approved content. No placeholders for undiscoverable sections. Initially use private no-store delivery with no cross-view caching. Clear the open view at expiry or revocation. If caching is later enabled, include subject, scope, representation, dependencies, audience and grant authority in the key and always recheck on hits.
5. **Request more.** Show the request action only on an eligible discoverable section. Bind the exact capture, desired interval, reason, reviewer, parent window and delivery channel. Reject or offer a shorter explicit preview if a requested interval exceeds its parent. On approval revalidate eligibility. On expiry or withdrawal refresh from the remaining authorized representations. Never issue a link to the original full document.
6. **Share deliberately.** Preview what the named recipient would actually see, under that recipient’s checked rights. Require a distinct authorized share, recheck at delivery and open, and test onward forwarding and export independently. A more privileged editor or previous capture cannot leak into a restricted reader’s response. Restrict initial scope to same-account named recipients. External delivery stays unsupported.

**Exit.** D1–D5. Give hidden content unique markers. Compare responses for two reports identical except for hidden content, including metadata, counts, error shapes and model requests. Verify no marker through the inventoried exits, direct requests, global search, cached results, streaming events, mobile previews, accessibility tree or restored sessions. Change a shared dependency between preview and delivery. A new revision, deleted source block or expired parent must never cause a fallback to a broader document. Use existing full-document regression tests alongside the new tests.

## M6. Blueprints, natural language and retirement of duplicate paths

### Blueprints declare requirements

- Start with local typed requirements derived from the operations in [ticket escalation](../../serv/blueprint_action.go), [dispatch checks](../../serv/blueprint_protocol.go) and [Revenue Operations](../../serv/blueprint_revenue.go). Resolve local slots against the current adopting membership. Show **Available now**, **Needs approval**, **Needs information** or **Unavailable** for each operation and destination. Recheck at assignment, run, each handoff and recovery.
- Keep role separation. A Finance verdict conveys a fact, never the Finance identity. Preserve exact Core goal steps, independent receipts, deadline and connector review. A new release, changed mapping or changed effect requires a new plan where it affects authorization.
- Add a second handover for another team using local bindings and examples only. Register no new handler or model branch. Keep [portable report imports](../../serv/blueprint.go) closed. Introduce a new version and dependency tests before exchanging requirements across installations. Explicit recurring review campaigns require assignment, owner, review deadlines and escalation handling before case 40 can advance.

### Ax assists interpretation

Use the [optional Ax selection profile](../../CONFIG.md#optional-ax-decision-models) and typed AxGen evidence through the existing client factory. Use a complete selection profile unless the installation disables permission lookups. Use Luna or a newer lead for the live evaluations. Do not add provider-specific branches, an SDK or an additional model dependency.

1. Filter the registered operations to those the caller may discover. Shortlist using locally verified references. Keep private directory contents, report data, grant IDs, history, tool results and credentials out of model candidates. Treat the question itself as sensitive. Use the approved provider, stated budget and usage reporting.
2. Ask only which eligible operation might describe the request. Validate every field and scope independently. If a named constraint is missing, contradictory or outside the operation’s capabilities, ask or stop. Model confidence cannot settle such a conflict.
3. Preserve the original request on refusal, malformed evidence, ambiguity or timeout. Use the existing lead for multi-step reasoning and corrections. If an explicit, fully bound preview can be constructed by the service, omit repetitive model-generated explanation. Preserve human confirmation. Keep the existing lookup-only path until paired tests show a clear benefit.
4. Compare with selection disabled and enabled, alternating order. Add independent paraphrases, negations, extra operations, changed recipients, deadlines, quantities, denied roles and adversarial names. Record every disagreement, fallback, forced false positive and refusal. Grade the verified effect. Measure elapsed time including fallbacks. Remove task-specific matching branches only after parity.

The earlier synthetic probe ranked the expected operation first for 20 of 21 clear requests. At a 0.90 threshold with every alternative below 0.50, it suggested 13, all correct in that small sample. Median routing time was 90 ms. In the broader exercise it suggested an invitation for 20 despite an unsupported admin role, and a temporary grant for 23 despite the missing use limit. These are routing observations only. Make both cases permanent negative tests. A production speedup for the seven additional jobs remains unproven.

## Release gates and recovery

### What has to pass

| Property | Test and release criterion |
| --- | --- |
| Preservation of power | The existing supported path still works for every applicable case under the same facts. Unrelated grants, team rights, role filters, defaults and permitted outputs survive. Classify mismatches before cutover. No silent downgrade to a narrower operation. |
| No excess access | Zero unauthorized effects or disclosures in the case register, negative controls, transport tests and recorded fault injections. Force the selector and lead to be wrong. Request every unsupported action directly, including wrong account, changed destination, stale version, extra field and modified use count. |
| Concurrency and recovery | Race parallel consumes against renewal, revocation and policy change. Exactly one last use can commit. Interrupt after claim, pending review, provider dispatch, first goal step and before delivery. Resume or surface uncertainty without repeating an effect. |
| Dependency isolation | Change one dependency at a time. Compare the exact IDs retired with the preview. Include a no-op, unrelated team, unrelated column, a newly affected child, account transfer, settings restore, missing history, soft-deleted record and expired parent. |
| Comparable behavior | Run typed controls, ordinary lead, optional Ax with fallback, and no-model paths where available. Require the same authorized effects, unchanged facts and redactions. Allow different wording. Never treat model confidence as proof. |
| Performance | Record latency distribution, query counts, lock duration, provider calls and fallbacks on the same fixtures. No model on the enforcement path. No per-candidate database work on a direct query. Enable a shortcut only if the eligible task distribution improves without a tail regression that erases the gain. |
| Understandability | A human can identify who gains what, when it ends, what stays unchanged, how to revoke it and what recipients can see. A correct click with the wrong predicted effect fails the comprehension check. |

**One-minute test.** Keep the [first human result](permissions-plan.md#human-usability-check) as a baseline. Recruit unfamiliar members and admins. Use the existing 12 exercises and equivalent unseen variants, with at least five first attempts per task, role as applicable and screen group. Counterbalance ordinary and assisted versions without showing the same participant the same problem twice. Include the shift, bot and disclosure variants as a separate cohort. Exclude time spent waiting for a different human to approve, record that separately, and time the requester and reviewer tasks independently.

Start when the prompt appears. Include reading, typing, clarification, model latency, review and confirmation. Score against actual stored effects and the participant’s explanation, then ask about confidence before revealing the answer. Count skips, missing records and incorrect predictions. Store no typed prompts in the trial export. Proposed initial target per task and screen group is at least 90% correct and understood within 60 seconds with zero over-grants. Publish counts, median and slow attempts. A small pilot is directional. Do not average away a failing task or report automation as a human pass.

### Validation commands

From the repository root, use these as starting points. Extend the selection as each adapter lands. The first command checks the design examples only.

```sh
go test -count=1 docs/proposals/testdata/permission_framework_test.go
go test ./agent -count=1 -run '^Test(Permission|Selection|ReviewScores|Lead.*Permission)'
go test ./serv -race -count=1 -timeout 10m \
  -run '^Test(Permission|WorkspaceAccessPreview|WorkspaceInvite|DocumentShar|SharedThread|Blueprint|MCPLeadOnly|MCPModernAxDiscoveryAndCacheMetadata)'
go test ./core -count=1 -run '^Test(CatalogAndSchemaUseCallerPermissions|AccountSourceAccessChecksEveryRootBeforeWriting|SourceUsage|SharedRead)'
go test ./serv -run '^$' -bench '^BenchmarkWorkspaceAccess5000Tables$' -benchtime=100x -count=1
npm --prefix serv/web test
```

For store changes use [the migration and recovery matrix](../STORE.md#reproducing-migration-recovery-checks) on SQLite, PostgreSQL, MySQL and MariaDB. For compiler changes include the affected dialect suites. For console changes follow the [design guide](../DESIGN-SYSTEM.md), regenerate fixed operations as needed and include the embedded build. Preserve the separate checks for public MCP discovery and direct calls. Use [the live trial](../../serv/web/usability/README.md) for billable model experiments on isolated installations. The existing `--compare` suite covers five lookups. Extend its fixtures before drawing conclusions about the other operations.

### Data changes and rollout

- Add installation tables or indexes through [storeschema](../../serv/internal/storeschema) and [migrateStore](../../serv/store_ddl.go) only when an existing owner cannot safely represent the new state. Use generated columns, private scoped Go builders and the narrowest existing store helper. Regenerate with `go generate ./serv/store_graphql.go` and run `go test ./serv/internal/storecols`. No new public permission tables. Keep domain receipts, soft-delete guards and sealed configuration history.
- No legacy data conversion is required for the design. Never reinterpret an older grant as having a new power. Use distinct versioned kinds for new constraints. An older binary could ignore fields added to an existing JSON record. Before issuance, either isolate the new kind behind a storage boundary older binaries cannot use or fence all incompatible writers and readers. Test rollback with already-issued grants.
- Start in disposable accounts. Before upgrading an installation, review the workflow switches, usage retention and the provider approved for private questions. Require a tested way to disable each new issuance or release path while retaining denial checks, audit history and revocation. Unknown versions must fail closed.
- On a mismatch stop new requests for the affected operation, invalidate unsafe pending work, preserve receipts and reconcile committed work. Never use a legacy broader reader as a fallback. Keep unrelated account access running. Delete a duplicate planner or heuristic only after outcome parity, negative cases, monitored rollout and a tested recovery path.

### Decisions to revisit with evidence

The initial defaults are frozen rosters, independent allowances, explicit shift times, owner-directed output, one fixed bot calculation, reviewed frozen sections and same-account sharing. Future joiners, pooled budgets, live section editing, subdelegation, arbitrary temporary writes, external delivery and unattended review campaigns each need a separate enforceable contract and negative cases. They should not appear as available controls until those contracts exist.

**Definition of done.** A second business team can adopt the handover pattern by binding local people, times, resources and permitted outputs. No new permission branch, provider logic or test-specific prompt is needed. A genuinely new effect still requires a trusted handler, an explicit authorization path, current evidence and tests at the point of execution and disclosure.
