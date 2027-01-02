# DeepORG Blueprints

**Product direction and implementation plan** · [Implementation guide](../../serv/blueprints/README.md) · [Website](../../website/content/blueprints/_index.md) · [Phases](#phased-implementation-plan)

A Blueprint is a reusable, versioned way for people and bots inside an organization to do a job. It describes the outcome, skills, responsibilities, evidence and examples that make the job repeatable. An owner can start from something that already works, share a reviewed version with colleagues, and see how it performs once adopted.

The primary audience is people working together on one DeepORG installation. Start with members and teams in the selected account. Account-wide publication reaches that account’s organization. Where an installation contains several accounts, use explicit audiences and existing installation authority for any later cross-account publication. A shared installation alone confers no access. Signed files remain useful for occasional transfers between installations. A public marketplace is deferred.

## How a team creates and adopts a Blueprint

A Finance lead sees that a bot has been correctly flagging overdue invoices. They open a verified result and say, “Turn this into a Blueprint the European finance team can use.” DeepORG proposes a private draft based on the reviewed calculation and pinned skill. The lead reviews the target, how to measure it and what counts as a passing example. They share that version with the team.

A teammate opens the Blueprint, chooses their bot and published count, and sets a lower limit. DeepORG replays the examples and previews a count under that teammate’s actual access. They save a local assignment after reviewing the result. The assignment records its owner, the exact release and the local inputs. When Finance updates the shared definition, the adopting team can compare releases and keep its own limit. The existing assignment stays pinned until its owner reviews an upgrade.

The same library also supports recurring work. A regional team can adopt the Revenue Operations objective and its checks, then select its own authorized inputs, currency, reporting days and reminder policy. Ticket SLA uses that setup and the same scheduled worker for a different objective. It monitors ticket deadlines and checks for resolution evidence.

| Responsibility | Evidence and decision for Revenue Operations |
| --- | --- |
| Billing | Divide overdue balances by all outstanding balances using the same reporting date and rates. Missing rates or an empty denominator mean the reading is unknown. |
| Account review | Check whether an overdue invoice is disputed or has an open support case. Keep sensitive details with the member authorized to see them. |
| Collections | Draft reminders for eligible invoices. Use the local approval policy for sending. Recheck settled payments and the portfolio before closing an incident. |

The shared Revenue Operations Blueprint uses deterministic checks and a watch. Each adopter can choose drafts only or review sends through their own approval policy. A reminder receipt proves a send and payment evidence establishes that an invoice was paid.

## Blueprints in the console

Add **Blueprints** as a destination in the existing console navigation. The library and its detail view use the same interactions for a small report and a continuing business objective.

| View | What members do there |
| --- | --- |
| **My Blueprints** | Create a draft, open one suggested in chat, rehearse examples, fork a version or review a proposed improvement. |
| **Team** | Find Blueprints shared directly with them or their teams. See who owns a version and which requirements are available. |
| **Organization** | Discover approved, account-wide releases. Review versions, audiences and dependencies. Admins publish from the existing account management scope. |
| **Running** | See authorized assignments, owners, open cases, next checks, approvals, verified outcomes and usage. Open the underlying task, watch or Inbox item for details. |

A shared detail view leads with the job, owner, release, current audience and a clear **Try here** action. It shows which skill and operation requirements already match, which inputs need a choice and which are unavailable. Chat can open the same review with proposed choices. Reuse the existing Bots and Capabilities entry points as links into the library as their cards move over. Existing site routes and console navigation patterns are described in the [design guide](../DESIGN-SYSTEM.md).

## What a Blueprint owns

| Record | Contents | Existing owner of the data |
| --- | --- | --- |
| **Definition and release** | Purpose, version, roles, pinned skill dependencies, input slots, target defaults, allowed operation requirements, handoff rules and examples. An audience and revision govern publication. | Blueprint library and the shared publication infrastructure. |
| **Assignment** | Release digest, local mappings, accountable membership, executor, watch or manual trigger, local limits and references to current permissions. | Existing reviewed task and watch bindings. Add a private record only for information shared across those bindings. |
| **Case and attempt** | Actual records, readings, open questions, evidence revisions, timing, approved effects, receipts and verification. | Tasks, reviews, approvals, watch events and outcomes. |

A **skill** tells a bot how to do part of the work. A **Blueprint** specifies which skills and trusted operations a job needs and how to test that they fit together. A **goal** describes a desired outcome. Core can plan registered actions that move eligible records toward that outcome. A Blueprint can require such a goal while leaving the actual route and authority to the local review.

Every supported operation needs typed inputs and results, explicit evidence requirements and an existing handler that enforces its authority and handles failure. Skill Markdown guides judgment. It cannot register an action, a provider or a database query. Begin with published counts, then add the checks and effects already proven by the bundled workflows. Prove that a second Blueprint using the same operation needs only a definition, local inputs and examples.

### Sharing, ownership and review

- Sharing grants visibility into a reviewed definition. For an eligible teammate, **Try here** creates a private setup under their current account and membership. Publication carries no authority to read a source, use a bot, issue a permission, send a message or modify a record.
- Use verified member and team IDs for targeted audiences. Apply access-label and source restrictions when discovering dependencies and replaying work. Show an unavailable requirement without leaking restricted skill text, record references or formula details. Recheck at list, detail, adoption, preview and execution, including buffered search results.
- Reuse existing publication roles. Start with an owner sharing to individuals they can identify in the account. Use the team’s current publishing authority for team releases and an account admin for an account-wide release. An author can submit a version for review. Every audience change records the actor, version and scope. Exact approval behavior follows the existing managed publication and team policies for each audience.
- Show the author the shared content and its audience. Skill references can be shared only with a valid publication or when the adopter supplies their own compatible skill. Replace live examples with synthetic or explicitly reviewed examples. Customer records, chat and memory, run evidence, credentials, grants, receipts and pending work stay with their original owners.
- An update publishes an immutable new revision. Retain private local choices that are still compatible and show conflicts before applying. Withdrawal removes the shared version from discovery and adoption. Existing assignments may run while their current dependencies and permissions still allow it. Revoked use authority or missing dependencies pause future work. Retain audit history and reconcile committed effects under current access. Rolling back a definition does not create an inverse business action.
- Use immutable membership grants for ownership and audit. Re-enrollment requires a new grant. Define a reviewed reassignment flow that preserves history and revalidates all bindings if the original owner leaves. An account admin’s ability to manage a definition does not convey the departed member’s runtime authority.

### Authoring in chat and running work

1. **Draft.** Start with one verified task, metric or routine explicitly selected by the user. Replay it with current access. Ask a bot to explain the method or suggest requirements and synthetic examples. Validate the proposal against the same typed operations as the editor. Ambiguous relationships or missing evidence become specific questions in a private draft.
2. **Rehearse and preview.** Run synthetic examples without business effects. Use Core to compute live readings and check the actual execution identity. Show the matching skill revisions, input scope, trigger, intended effects, approval owner, limits, verification and unresolved requirements.
3. **Assign.** Bind activation to the exact definition, local mapping, executor, owner and preview. Revalidate at save. Deduplicate repeated activation. Keep the existing evidence and approval requirements for any business change.
4. **Observe and decide.** Wake from the existing watch worker or durable mutation events where available. Coalesce repeated wakeups and keep a time-based check for missed events and moving windows. Let fixed checks handle healthy, waiting and missing-input states. Proactive or autonomous participation requires the optional decision models and current conversation consent. Use private escalation when a bot needs an owner decision.
5. **Act and verify.** Recheck fresh evidence and authority at proposal, decision, each remaining step and resume. Respect the shortest permission deadline and the exact transition scope. Record committed effects, verified outcomes and model usage separately. Reconcile from receipts so restart or a lost task note cannot repeat a provider call.

## Reuse map

| Existing implementation | Work required for internal Blueprints |
| --- | --- |
| [Private library](../../serv/blueprint_library.go), [report file and examples](../../serv/blueprint_file.go), [release comparison](../../serv/blueprint_release.go) | Reuse validation, replay proofs, immutable digests, local maximum overrides, conflicts and rollback. Publish stable release references under account-scoped audiences. Keep private draft storage owner-scoped. |
| [Managed skill and bot publication](../../serv/skill_publication.go), [team metric publishing](../../serv/metric_community.go), [access design](../IDENTITY.md) | Reuse publication review, label-aware audiences, current team authority, membership checks and revision-guarded edits. Skills support account and label audiences. Team metrics supply the team publishing precedent. Targeted Blueprint shares still need a domain binding and tests. |
| [Local report setup](../../serv/blueprint_local.go), [published metric replay](../../serv/metric_work_run.go), [Blueprint report UI](../../serv/web/src/pages/BlueprintReport.jsx) | Move the existing preview, binding, task creation, review and rerun flow into the library. Add shared release selection and an input review common to the editor and chat. Keep saved snapshots runnable under their original policy. |
| [Protocol suggestions](../../serv/blueprint_intent.go), [cross-owner review](../../serv/blueprint_coordination.go), [task dispatch](../../serv/task_dispatch.go) | Reuse bounded suggestions and explicit subject confirmation. A reviewer gets a separate private task and returns a limited, expiring verdict. Authoring from chat needs a new draft proposal, with evidence replay and publication review kept in the service. |
| [Delegated permission use](../../serv/workspace_permission_use.go), [Core goals](../GOAL-PLANNING.md), [Blueprint action checks](../../serv/blueprint_action_checks.go) | Reuse current grants and authority versions, Inbox approvals, Core receipts, route recovery and reviewed repair. Share the operation contract while the adopter binds local permissions. Preserve exact step and evidence checks. |
| [Revenue Operations](../../serv/blueprint_revenue.go), [watch delivery](../../serv/watch_delivery.go), [task verification](../../serv/tasks_verify.go) | Use the existing monitor, metric, dispute check, approval and payment verification as the first standing responsibility. Expose their bindings through shared setup. Keep the current runner and receipt paths. Reuse the worker for another typed standing check. |
| [Usage and limits](../../serv/budgets.go), [outcomes](../../serv/outcomes.go), [work review](../../serv/review_work.go) | Attribute existing usage, limits and verified outcomes to assignment and release. Start with owner detail and scoped administrative summaries. Show recorded token and call counts where monetary attribution is unavailable. Keep business allowances and provider costs distinct. |
| [Offline Exchange](../../serv/blueprint_exchange.go), [signed file guide](../../serv/blueprints/README.md#publish-and-curate-signed-reports) | Preserve import, export, signatures and curation as optional administrative tools. Local sharing uses authenticated account audiences. Keep signed transfer compatibility and existing private imports. |

Use the [Core data operations](../../core/DATA_OPERATIONS.md), [installation store conventions](../STORE.md) and revision checks for new persistence. First check whether managed artifact publication can represent private owner edits, immutable revisions and targeted discovery without exposing privileged rows. If it cannot represent an audience or release reference, add the smallest private relation for that missing fact. Keep business state in its current tables. Do not reuse the installation-wide Exchange catalog as the account publication store.

## Phased implementation plan

The B0–B7 work is the baseline. The phases below are the new implementation sequence. Ship each completed flow through the normal product path once its acceptance checks pass. The [implementation guide](../../serv/blueprints/README.md) describes the existing entry points.

### 1. Publish and adopt one internal report

**Implemented for individuals, teams and the account.** Owners can share a taught count report with a coworker. Team publishers and account admins use their existing publishing rights. Adoption uses the current recipient's membership and the existing private copy and report setup with a pinned source release. The tests cover overdue invoices and open tickets. See [the Blueprint sharing guide](../../serv/blueprints/README.md#share-a-report-inside-your-account).

Build the first complete path with the existing count report. Start with a selected team in one account and use that team’s publishing rights.

1. Publish a reviewed snapshot under a stable account-scoped publication ID and exact release digest. The current private library looks up reports by name inside each owner’s library. In the shared catalog, use the publication ID to distinguish reports from different authors that have the same name.
2. Reuse **Try here** for adoption. Bind the review to the shared release and the adopter’s membership, check access again when saving, and preserve the origin when saving a private copy. If a different private report already uses the name, ask the adopter for a local name and keep the source release reference. The bot, skill, published count and threshold are chosen under the adopter’s current access.
3. Expose the flow in **Blueprints**, with the existing report cards, editor and links from Bots and Capabilities. Extend the same publication and adoption path to direct member shares and account-wide releases. Show those audiences through My Blueprints, Team and Organization. Register the destination with the console’s normal navigation and search. Keep signed file actions available to administrators.

**Pass when** Alice can teach an overdue invoice check and publish it to her team. A teammate with different data access can preview their own count, choose a local threshold and get one saved assignment. A member of another team and a member of another account cannot discover or fetch the publication. A recipient without access to the author’s dependencies can choose eligible local ones and sees no restricted details. Test an audience change between preview and adoption, membership removal and re-enrollment, duplicate activation, name collisions and the existing ticket report. Existing private drafts and assignments retain their IDs, digests and history on upgrade.

### 2. Draft and improve from conversation

**Implemented for verified count checks and published counts.** The Blueprint Agent opens from a count report in chat or from My Blueprints. Authors can start from a published count directly or select a task or routine that uses it. DeepORG replays the count under the author’s current access. The original work, schedule and permissions stay in place. The Blueprint Agent proposes a name and target from a person’s request. The existing lesson flow replays the selected check, tests the proposed target and presents an editable private draft. Teammates can suggest a maximum for a specific shared release. The publisher reviews it before publishing, and adopters use the existing comparison to update their private copy and resolve any conflict with their local maximum. Saved tasks keep their reviewed definitions and inputs. See [the Blueprint Agent guide](../../serv/blueprints/README.md#draft-with-the-blueprint-agent) and [the correction and update flow](../../serv/blueprints/README.md#suggest-a-correction-and-update-a-private-copy).

**The Blueprint Agent also drafts private action policies.** An owner can describe the records, ordered changes, daily and total limits and duration in My Blueprints. The same budgeted drafting request sends only the owner's text to the model. A proposal can contain a name, one table, exact conditions, changes and limits. The service selects the default database and current membership, rechecks authority after the model responds, and runs the existing My access permission preview. The owner can clarify, edit and review the proposal. Saving uses the normal grant endpoint and leaves the monitor untouched. Only the owner can enable automatic execution for an eligible single change. See [Describe an action policy](../../serv/blueprints/README.md#describe-an-action-policy).

**One request can pair a recurring count with a private action policy.** [Draft a recurring Blueprint](../../serv/blueprints/README.md#draft-a-recurring-blueprint-and-policy-together) uses the existing Blueprint Agent request. The owner can supply any of the local choices or describe the work. The service matches published counts in the default database and eligible bot and skill pairs from the caller’s directory. A primary bot can pin a visible skill to one assignment. Exact names resolve locally. For paraphrases, the optional Ax selection model scores the request against eligible names. The service checks current access and revisions, asks for clarification on unclear matches, and sends only the request to the drafting model. Both steps use the existing model budget. The owner can correct the selection and time zone before saving. The service revalidates that selection, rehearses the count release and task, validates the schedule and recovery rules, then obtains the usual My access review. A missing or invalid part prevents both proposals from reaching review. The console submits the existing release, assignment and permission proofs separately, creates an ordinary watch, and previews the monitor with the returned grant ID and authority. Only the final owner confirmation starts it. An interrupted setup can leave saved items, which the console identifies for recovery. The report release contains no local policy, watch or recipient. The same scheduled worker, Inbox approvals, Core goals and verification checks run after activation.

**The Blueprint Agent can draft and test a missing skill for the owner’s primary bot.** The recurring draft can include private instructions when the directory has no eligible skill, all choices score as unrelated or the owner requests a new skill. A separate call to the lead model uses only those instructions and synthetic cases. DeepORG checks four decisions with the scheduled monitor’s rules and compares the interpreted action policy with the validated proposal. Failed tests return the results for revision without a save approval. The existing save command verifies the owner’s 15-minute review and commits the Skills entry and private Blueprint together. The task pins the reviewed revision. Team releases omit the private attachment.

**A shared bot can gain a skill with its owner’s approval.** The same recurring draft and five tests work for a named bot, including one with no skills yet. After the requester reviews the text, the existing Inbox routes the exact tested instructions to the current owner. If the owner cannot publish, a publisher must also approve. Skills publication, the new bot revision and the review decision commit together. The service rechecks membership, bot revision and audience and preserves existing pins and sharing limits. Earlier assignments keep their original pins and can pause when the bot changes. The requester returns through Inbox for a fresh count and permission review. Publishing never starts the schedule or grants business access. See [the shared bot review steps](../../serv/blueprints/README.md#draft-a-recurring-blueprint-and-policy-together).

**The Blueprint Agent can improve a skill that fails a rehearsal.** For recurring counts with action policies, it tests the selected skill before proposing edits. Only a revision passing the same five checks can reach Inbox. The skill owner compares both versions and the test results. Shared publication still requires a publisher and preserves the audience. The decision and guarded Skills update commit together. New assignments see the approved version. Running count assignments verify their original pins against completed reviews and still check current access. This uses the same draft, review and monitoring paths.

**A scheduled breach can start the same review.** A committed count case triggers one background rehearsal for the assignment and monitor pin. The existing review queue handles delivery and retries. The monitor remains responsible for business decisions. Test opening, recovery and the assigned scope. Alerts only notify. A single-record permission requires a separate decision for the exact delegated change. A reusable policy needs matching filters, changes and limits. For an automatic policy, check the installation rule, one-row preview, notification requirements and fallback to approval. Recheck current authority at publication. The skill trial cannot reserve a record, consume an allowance or count as evidence of recovery. Keep run evidence private. Ask the assignment owner before sending proposed instructions and samples to a different skill owner. Use the usual owner and publisher decisions without restarting setup or changing running work.

Use the same draft and preview actions when a user asks a bot to save a verified way of working. Start with one explicit task or run and a bounded proposal for inputs, default target, pinned skills and examples. Route corrections into an editable private revision. Reuse publication review and B6’s comparison to suggest improvements to a team release. Avoid a second chat-specific draft format.

**Pass when** someone can teach a count from a verified check in chat, review it in the library and share it without copying a transcript. A teammate’s correction can become a proposed version while local customizations and saved tasks survive approval of the update. Missing or conflicting evidence results in a question. Test stale previews, forbidden examples, private chat details in a draft, and a second natural-language paraphrase. Keep the structured editor and deterministic replay usable without a decision model.

### 3. Share a continuing responsibility

**Implemented for published counts, Revenue Operations and Ticket SLA.** Any saved count assignment can use the shared monitor setup and watch worker. Its owner chooses an upper or lower threshold, a separate recovery target, the number of consecutive checks and a schedule. The existing report reads the pinned publication and any fixed date filter. Only verified readings advance recovery. Setup and scheduled execution reuse the existing permission checks, private case history and Inbox. The schedule and recovery rules belong to the adopter. See [Schedule a published count](../../serv/blueprints/README.md#schedule-a-published-count).

**A count can request one delegated record change.** The adopter selects a private permission for a fixed record, field and transition. The existing worker requests approval on a breach. One installation transaction records the permission use, approval and case reference. The count and record must use the same default database so the existing reviewed update can recheck the breach and confirm the new field value in one transaction. The monitor verifies recovery independently. A shared version never conveys authority over the record. See [Request a record change on a breach](../../serv/blueprints/README.md#request-a-record-change-on-a-breach).

**Recurring counts can reuse a personal action policy.** In My access the owner combines up to six exact conditions and six ordered changes to one record. The existing count worker asks Core for eligible keys. A single change uses the reviewed update path and can run automatically under installation rules. For multiple changes the worker requests a GraphJin goal and accepts only the exact authorized sequence of registered actions. One Inbox approval covers the plan for one record. The existing permission transaction reserves that proposal once against daily and total limits shared by all monitors. Every step rechecks current authority, the breach and the expected row state. Source receipts let the owner resume without repeating committed steps. Running shows approvals, interrupted plans, verified results and count recovery separately. The shared release carries no permission or record keys. See [Reuse an action policy](../../serv/blueprints/README.md#reuse-an-action-policy).

**Revenue Operations and Ticket SLA** also support approved connector actions. Publishers share the registered workflow and suggested thresholds through the existing account library. Each adopter reviews their own roles, data, schedule and approval policy, then starts a private monitor pinned to the reviewed release. Both use the same setup, scheduled worker, allowance, Inbox approval and outcome tracking. Ticket SLA supplies the deadline check and verifies recovery from the ticket's resolution record. See [Monitor overdue receivables](../../serv/blueprints/README.md#monitor-overdue-receivables) and [Monitor ticket SLA deadlines](../../serv/blueprints/README.md#monitor-ticket-sla-deadlines).

Adapt Revenue Operations to the same definition and local binding review. Expose the existing Billing, Account review and Collections skill requirements, portfolio inputs, measurement rules, watch, reminder policy and payment verification as typed operations. Let a second team adopt its own authorized inputs and limits. Bring the **Running** view online with owners, next checks, blocked reasons, open cases and outcomes. Reuse the current monitor and scheduled runner.

**Pass when** two teams in one organization adopt one shared release with different currencies, calendars, scopes and reminder policies. Demonstrate drafts only for one team and reviewed sends for the other. Test missing rates, disputes, reversed payments, overdue windows, allowance renewal, duplicate wakes, restart and authority revocation. Prove a second standing check can use the same setup and runner without a new console form for that job. Existing Revenue Operations monitors keep their cases, schedules and pending requests during migration.

### 4. Compose handoffs and delegated goals

**Implemented for shipping and tickets.** The workflow builder reviews and shares registered sequences with explicit dependencies. Choose a payment or packing verdict, a payment-dependent hold, a ticket goal, or a ticket goal that follows a fresh team verdict and a verified dispatch link. The existing Inbox, Core step checks, receipts and outcome checks handle execution. See [Combine a team check and a delegated goal](../../serv/blueprints/README.md#combine-a-team-check-and-a-delegated-goal).

Make the existing shipping payment or packing check and ticket escalation available as supported operations in the common Blueprint review. Reuse the private team review and limited verdict, guarded update for dispatch and per-step Core goal checks for tickets. Allow authors to combine only registered operations with explicit dependencies and expected outputs. Reuse existing approvals, recovery and separate outcome verification.

**Pass when** a shared shipping Blueprint can ask Finance for a verdict without exposing invoice details. A second team can adopt a report-only variant under narrower permissions. Ticket escalation uses the approved route and preserves recovery if interrupted. Test missing links, wrong record, stale evidence, an unapproved cheaper route, revoked authority between steps, partial commits and a provider reply of unknown status.

### 5. Manage a library people depend on

**Implemented for the current report, monitoring and workflow definitions.** Shared releases retain compact snapshots for comparison and rollback. Authorized managers can review recorded adopters by membership and version. Running reads owner-scoped tasks, approvals, verification records, revenue cases and Blueprint Agent usage. A rollback republishes settings under a new version and existing assignments retain their pins. See [Review shared versions and adopters](../../serv/blueprints/README.md#review-shared-versions-and-adopters).

Expand release comparisons to skill, metric, role, protocol, trigger, action and limit changes. Reuse current revision history and recovery to show who adopted which version, retirement impact, reviewed reassignment and regression examples. Add assignment-level attribution in Running using existing usage and outcome records. Keep private case details and evidence scoped to the people already authorized to see them.

**Pass when** an owner can improve a shared Blueprint, review the proposed changes and roll back the definition with confidence. Existing tasks and schedules retain their original pins, approvals and receipts. Confirm that a removed owner’s authority does not follow a reassignment. Compare time to first verified run, manual mapping count, verified outcomes, model calls and cost per case where measurable. Track the share of new jobs a team can author without a new handler or console form.

## Evidence to preserve from B0–B7

| Phase | Working baseline |
| --- | --- |
| B0–B1 | Validated report definitions and local binding for overdue invoices and open tickets. |
| B2 | Teaching from a verified count, private import and administrator-reviewed export. |
| B3 | Bounded dispatch payment and packing questions, private review and limited verdicts. |
| B4 | Reviewed dispatch hold and two-step ticket escalation, guarded writes and recovery. |
| B5 | A bundled Revenue Operations monitor, watch, local cases, reviewed reminders and payment evidence. |
| B6 | Release comparison, forks, reviewed updates, rollback, retirement and pinned tasks. |
| B7 | Installation-wide offline curation of signed count reports, withdrawal and local abuse reports. |

The prior S0–S8 collaboration work lives in the preserved checkout based on `89e050b59`. Its design and investigation notes are `docs/proposals/reusable-task-definitions.md` and `docs/INVESTIGATION-SKILLS.md` in that checkout. Port tested behavior through the current owners of permissions, tasks, reviews and watches. Preserve work IDs and receipts. The [migration inventory](../../serv/blueprints/README.md#migration-inventory) maps those earlier behaviors to their current owners.

### Execution boundaries the experiments established

Run the [SQLite probes](testdata/task_definitions_test.go) with `go test -v docs/proposals/testdata/task_definitions_test.go`. The former S8 live trial scored 2 of 6. The two inspection previews passed. The four payment cases avoided a write but gave the wrong explanation. Three trials used the full investigation allowance. Keep the combined investigation and planning prompt retired. Grade natural-language interpretation, explanation and actual effects independently.

| Case | Required result |
| --- | --- |
| Inspection on queued south dispatch 7001 | Preview only the registered `holdSouth` action. |
| Payment required without a verified link | Ask for the link. Matching numbers alone establish no relationship. |
| Explicit link to an unpaid or missing invoice | Wait for payment or return unknown, respectively. |
| Explicit link becomes paid | Permit a preview. |
| Dispatch 7002 outside the allowed region | Find no permitted route. |

The probes left both dispatches queued. The plan fingerprint stayed the same when the invoice payment changed because that invoice was outside the modeled goal. Preserve the existing payment status as a prerequisite for the dispatch change. Same-source evidence that must remain true belongs in the guarded write transaction. Cross-system conditions requiring atomicity need a source-enforced reservation or conditional operation before effects can run.

The unrestricted goal search also preferred a cheaper direct action over the permitted two-step path. A matching final value cannot authorize the route. Compare every step against the exact source, record, starting values and allowed transition. Use Core’s [reviewed repair](../../core/DATA_OPERATIONS.md#repair-a-stale-goal) and a separate approval if an interrupted route needs to change. These synthetic probes test modeled boundaries. The live language cases and service authorization tests cover separate questions.
