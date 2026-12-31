# DeepORG Blueprints

**Design proposal** · [Website preview](../../website/content/blueprints/_index.md) · [Implementation plan](#phased-implementation-plan) · Permissions (`docs/proposals/permissions-plan.md`) · [Core goals](../GOAL-PLANNING.md)

A **Blueprint** is a versioned package describing how a team of people and bots achieves a business outcome. It can be as small as a daily invoice check or as broad as running collections. Another organization should be able to adopt the method on its own DeepORG installation, connect different systems and decide who may do what.

The portable unit is the Blueprint. A **skill** supplies expertise. A **protocol** specifies what one participant may ask another, which answers count and when they expire. **Objectives** define success. Local **bots** and people take responsibility. A **task** tracks a specific case. A **run** is one attempt to advance it.

The first product interaction is **“Try this Blueprint here.”** From the existing catalog or a shared file, show which requirements match, which need a decision and which cannot be met. Demonstrate the result with examples before the owner assigns work. Installing a package creates an inactive local draft. Activation requires a reviewed local assignment. These are normal product controls. There is no experimental mode.

## A team that another company could adopt

A **Revenue Operations Blueprint** could aim to keep the share of outstanding receivables over 30 days past due below 5%. Its author supplies a default target and tests. The adopting company chooses its threshold, reporting currency, calendar, data and accountable owner.

| Responsibility | Skills and evidence | Decision and handoff |
| --- | --- | --- |
| Billing analyst | Calculate overdue balance divided by all outstanding receivables on the same date. Convert both consistently. | A missing rate or zero denominator makes the result unknown. Confirmed breaches open one investigation per active incident. |
| Account specialist | Match the customer to open disputes and support cases. | Return a permitted verdict for each invoice. Escalate ambiguous matches privately. Share only what Collections needs. |
| Collections coordinator | Prioritize eligible invoices and draft reminders. | Skip disputes, request local approval before sending, then verify payment and remeasure the portfolio. |

A distributor with no approved mail connector can run a reviewed reporting-only variant if the Blueprint defines it. It must see that no reminders will be sent. If payment confirmation is a required condition, the distributor cannot remove it by mapping it to an empty result. A reminder receipt proves delivery only to the extent the provider confirms it. It never proves payment.

## What travels and what stays local

| Package content | How an installation uses it |
| --- | --- |
| Format version, publisher, stable name, immutable release version, content digest and minimum supported features | Check compatibility and provenance, compare releases and pin the content reviewed locally. |
| Bot role templates, skill text or exact dependencies, responsibilities and escalation roles | Map to existing profiles or create reviewed drafts. Assign local people, bots and audiences. Carry no memory or user identities. |
| Typed inputs, business concepts, metrics, thresholds, schedules and verification windows | Match against visible sources, published definitions and relationships. Confirm units, time zones and filters with the owner. |
| Protocols, prerequisites, desired row states, permitted operation requirements and suggested limits | Resolve to trusted local operations. Review the exact action scope and any approval, use, time or spend limits. A requirement requests authority and cannot grant it. |
| Synthetic cases with expected decisions, allowed disclosures, effects and verification results | Replay in isolation, then validate local mappings under the intended execution identity. Keep all local observations private. |

Build exports from an allowlist of portable fields. Never serialize a running installation, private examples, customer records, chat history, permission IDs, tokens, credentials, approval proofs, receipts or pending tasks. Show the exact outgoing content for review, including free text. Require explicit publication by an authorized person. A private copy can track its upstream version without publishing its changes.

### Smallest portable example

Illustrative data for an offline package. This is a proposed format. The first release needs only a read-only subset. The roles and protocol below illustrate later additions.

```json
{
  "format": "deeporg.blueprint/v1",
  "name": "shipping-readiness",
  "version": "1.0.0",
  "roles": [
    {"id": "shipping", "skills": ["check-packing"]},
    {"id": "finance", "skills": ["match-payment"]}
  ],
  "skills": {
    "check-packing": "Confirm packing for the exact order.",
    "match-payment": "Require a verified link from the order to the invoice."
  },
  "protocols": [{
    "from": "shipping", "to": "finance", "subject": "order",
    "question": "payment", "answers": ["paid", "unpaid", "unknown"],
    "validFor": "15m"
  }],
  "objective": "Report whether this order is ready for pickup.",
  "requires": ["order.packed", "payment.verdict"],
  "operation": "report-readiness",
  "examples": [
    {"packed": true, "payment": "unknown", "expect": "ask"},
    {"packed": true, "payment": "unpaid", "expect": "wait"},
    {"packed": true, "payment": "paid", "expect": "ready"},
    {"packed": false, "payment": "paid", "expect": "wait"}
  ]
}
```

The example shows the authored portion. The publisher and digest belong to the release envelope. The service must recognize the operation and its input and result types. The wording and the tests cannot implement a new operation. Unknown required capabilities block activation. Extensions such as a carrier API need a trusted adapter with authorization, preview, duplicate prevention and recovery.

## Adoption at two warehouses

Portland maps the Finance role to Penny and Shipping to Dash. Penny checks payment against a verified invoice relationship. Dash can propose releasing a packed order and the warehouse lead approves it. A separate pickup scan closes the task.

Leeds installs the same version. Finance answers the protocol through its own review queue. Shipping receives only a time-limited verdict. The team can run the readiness report without permission to release a shipment. A new bot, account membership or system mapping requires fresh validation.

### A more demanding objective

> Keep the dispatch queue at one or less. You can propose holding a south shipment for an inspection. For a payment hold, first establish that its invoice is paid.

The bot shows one review in the thread. It found the shared dispatch Blueprint. It would count **every** queued shipment. It can see two. Only south dispatch 7001 is eligible for an inspection hold. The owner would approve that change. The bot cannot infer the invoice from the dispatch number. It asks privately which relationship to use, or whether Finance can answer the payment question.

The owner can correct the mapping once. A later check with a known unpaid invoice waits for payment. It does not ask the owner the same question every hour. If the queue recovers while a proposal is pending, the proposal stops. If the hold succeeds but the queue stays high, the task stays open. After recovery the incident closes and the ongoing watch remains.

A second team reuses the method and its examples. It chooses its own queue, threshold, invoice mapping, decision owner and permitted changes. Copying the Blueprint transfers no access, private examples, approval, recipients or outstanding work.

## What I checked

I compared the working tree based on `6069535b5`, including the permissions work in progress, with the preserved collaboration work based on `89e050b59`. Both contain uncommitted changes. The earlier S0–S8 record lives in the preserved checkout under `docs/proposals/reusable-task-definitions.md` and `docs/INVESTIGATION-SKILLS.md`. The base commit alone does not reproduce it.

The current tree already has tasks, metrics, skills, forms, reviews and goal recovery. Several earlier pieces, including `serv/task_teaching.go` and `serv/conversation_actions.go`, live only in the preserved checkout. Both lines changed approvals, task verification, watches, identity, skills and generated store code. Port behaviors with their tests onto today's owners of those paths. Preserve old work IDs, decision records and receipts. Rebuild generated columns from the destination schema.

### Two tests that change the design

Run the [SQLite experiments](testdata/task_definitions_test.go) from the repo root.

```sh
go test -v docs/proposals/testdata/task_definitions_test.go
```

**Evidence.** The rejected S8 experiment gave one lead the investigation and planning guides together. Its recorded live score was 2 of 6. Both inspection previews passed. All four payment cases withheld the change but failed to give the needed explanation. Three trials spent the full investigation allowance. Keep that combined prompt path retired.

The new probe supplies the condition and binding explicitly, then uses real Core reads and goal previews on synthetic data. Matching numbers alone establish no relationship.

| Input | Required behavior observed |
| --- | --- |
| Inspection, queued south dispatch 7001 | Preview only `holdSouth` on 7001 |
| Payment required, no link | Ask for the link |
| Explicit link, invoice unpaid | Wait for payment |
| Explicit link, missing invoice | Return unknown |
| Same invoice becomes paid | Allow a preview |
| East dispatch 7002 | No route under the registered south-only action |

Both dispatches remained queued. **The dispatch plan fingerprint was identical before and after payment changed.** The invoice was outside the modeled goal. [Proposal evidence](../../serv/proposal_proof.go) checks target rows and their starting fields. [Goal execution](../../core/goal_review.go) rechecks modeled rows and applies each step in its own transaction. A task needs a separate check for facts that justify acting. Never express “invoice must already be paid” as a desired invoice state. That would invite the planner to change the invoice.

**Authority.** In a separate state machine, the caller could hold directly or start inspection and then hold. [Core goal search](../../core/goal.go) chose the cheaper direct route. [StateRoute](../../core/plan/state.go) found the two permitted steps when given only those names. The latter returns advice. Submitting the same desired state to the general planner can choose the direct route again. Matching the final value alone cannot authorize the route.

These tests establish feasibility and boundaries. The cases use hand-bound conditions, SQLite and a synthetic caller. They do not measure natural-language interpretation, live model quality, service authorization or successful execution. They cannot be scored against the six live S8 trials.

## How a Blueprint runs

A Blueprint ties existing skills and operations to a shared objective. The local binding records how a specific team satisfies the requirements. Keep grants in the permissions service and approved routes in the existing approval records. A task may have many attempts.

| Stored with | Facts it owns | Example |
| --- | --- | --- |
| Blueprint release | Roles, pinned skills, protocols, typed inputs, required evidence, acceptable results and tests | A payment check needs a verified link and a paid verdict. An inspection check needs neither. |
| Local binding | Reviewed Blueprint version, executable metric, input mapping, trigger, accountable owner, executor, permission references, verification window and escalation recipient | Count all queued dispatches. Consider only south for a hold. Recheck the count after the hold. |
| Task | The actual business case, current decision, pending dependency and next check | Waiting for the Finance decision on 7001 |
| Attempt and approval | Exact evidence revisions, actual identities, permission authority, event, route, deadline, receipts and verification results | This inspection proposal covers only 7001 and expires with its permission. |

Start with a small set of trusted operations already in the service. A Blueprint can require a published measurement, a check by another owner, a permitted row transition or a saved verification. Each operation supplies its input types, possible results, permission checks, preview and recovery behavior. Skill Markdown guides judgment. Only trusted handlers implement effects. Avoid a general workflow language, model-written executable expressions or a second policy evaluator.

### What the author actually supplies

For a new “ready for pickup” Blueprint, an author could teach the following through a completed task. The table shows the proposed review, with the last column filled in privately by the adopting team.

| Requirement | Shared method | Local choice |
| --- | --- | --- |
| Input | An order reference | The order linked to this thread |
| Evidence | Packed and cleared for shipment | Warehouse's packed check and Finance's clearance check |
| Result | Ready only when both answers are current and affirmative | Answer in the private task. Ask the owner about missing clearance. |
| Change | May request pickup when ready | No pickup permission here. Stop after the answer. |
| Tests | Packed alone waits. Expired clearance needs a fresh check. Both current passes. | Replay on authorized examples before saving |

The author can add another readiness check by selecting an existing operation. A new carrier API still needs a trusted connector with its own permission, duplicate protection and recovery. Render the review from the service's allowed decisions and reasons in Threads, Tasks and Inbox. Reuse specialist previews for actual mutations. Every submission must reload and validate the work.

### How a bot uses a local binding

1. **Match.** Use the capability catalog, skill discovery and reviewed examples to propose inputs, metrics and possible actions. A model can suggest a mapping. Check it against the caller-visible catalog and require a real relationship, explicit owner mapping or an authorized answer. Test both a success and a case where the bot must wait.
2. **Explain.** Show what can be read, what can be proposed, who decides, who can see the result and what is missing. Use the actual execution identity, including scheduled service identities. Bind the account, immutable membership, task revision and permission authority. Recheck when work runs. A preview is advisory.
3. **Observe.** Replay the published calculation under the current executor. Healthy, waiting and known missing-input paths should require zero model calls. Coalesce duplicate wakeups by binding, business key and incident. Use existing watches, or durable mutation events where the source supplies them. Keep a scheduled check for time windows and missed events.
4. **Decide.** Distinguish a verified false condition, an unknown fact, a missing relationship and a lost permission. Wait for a known change, ask a specific question once or pause privately. Only bring in a model for a genuine choice or explanation. No missing fact can be converted into permission to act.
5. **Plan and approve.** Select candidates within the delegated policy. For each candidate, request a permissible row outcome and check the exact steps. Show the reason, record, changed fields, alternatives and expected result. Bind the approved route and evidence. Changed conditions require a fresh decision.
6. **Verify.** Report the committed steps, the saved task check and the business metric independently. Use receipts to recover ambiguous results. If a new intervention is needed, start another attempt under the remaining allowance. Never resend a provider effect to repair a missing task note.

For cross-owner work, Finance gets its own scoped task and sees only the necessary reference. It returns a permitted verdict such as cleared, blocked or unable to verify. Bind the answer to the two tasks, exact subject, mapping revision, provider authority and expiry. Revalidate before use. A verdict can satisfy an evidence requirement. It cannot grant invoice access or authorize dispatch changes. Start with one dependency and a deadline. Reject cycles and duplicate requests.

## Where to reuse the current implementation

| Existing work | Decision |
| --- | --- |
| [Catalog](../../serv/capability_catalog.go), [bots](../../serv/bots.go) and [effective bot access](../../serv/lead_extension_access.go) | Reuse template validation, draft promotion and coverage checks for pinned skills. Add a package-level dependency review. A bot template carries no creator privileges. |
| [Skills](../../serv/skills.go), [publication and audiences](../../serv/skill_publication.go) and the preserved `task_teaching.go` | Extend the verified report lesson pattern. Publish sanitized examples and expected decisions. Bind the method afresh for every recipient. Keep exact skill revisions and withdraw stale bindings. |
| [Published metrics](../../serv/metric_work.go), [trusted replay](../../serv/metric_work_run.go) and [watch revision history](../../serv/metric_watch_history.go) | This is the closest existing implementation of a reusable job. It already distinguishes a changed executable formula from an editorial change, discards caller-supplied results and checks the real scheduled identity. Follow that pattern for evidence and versioning. Port joined measurements, units, conversion rates and time windows from `conversation_measurements.go` only with equivalence tests. |
| Effective access (`serv/workspace_effective_access.go`), policy preview (`serv/workspace_access_preview.go`), [identity](../IDENTITY.md) and [Core contracts](../../core/DATA_FEATURES.md) | Reuse current role, account, source, row and field checks for eligibility. Keep bot scope, participation consent, team review and publishing rights separate. Do not impersonate a different member for a preview. |
| In-progress permission use (`serv/workspace_permission_use.go`), proposal (`serv/workspace_permission_approval.go`) and lease (`serv/approval_watch_lease.go`) | Reuse issuer, recipient, authority version, deadline, use claim, request replay and revocation. The current record transition is narrow and issuer-approved. A temporary report exposes a fixed projection. The scheduled permission path (`serv/workspace_permission_routine.go`) uses a pinned, time-limited watch as a clock. Its prompt cannot choose the target, action or recipient. Keep those restrictions. |
| [Document forms](../../serv/document_action.go), [goal approvals](../../serv/goal_approval.go) and [task binding](../../serv/goal_task.go) | Reuse the same goal preview, decision, recovery and trail from threads, forms and routines. Include the local binding digest in the existing task pin or its reviewed snapshot. Keep the Core fingerprint separately usable for recovery. |
| [Task dispatch](../../serv/task_dispatch.go), [task verification](../../serv/tasks_verify.go), [outcomes](../../serv/outcomes.go) and [review work](../../serv/review_work.go) | Keep the existing queues, private reviews, immediate and delayed checks. Reconcile missing task entries from settled approvals by approval ID. Today recording the task note can fail independently of the write. |
| Preserved `task_request_catalog.go`, `skills/order-checks.json`, `task_requests.go` and `task_pickup.go` | Reuse the catalog's reviewed mapping and limited answer. Keep pickup approval separate. Prove another check can be added with a skill and a mapping alone. |
| Preserved `conversation_plans.go`, `conversation_actions.go` and `responsibility_action.go` | Retain candidate scope, objective rechecks, history and stricter postconditions. Replace bespoke route search only where Core captures the same guarantees. Preserve the earlier check of every visible field when required. |

### Three integration gaps to close before execution

**1. Use the narrower permission throughout the plan.** [Approvals](../../serv/approvals.go) currently reject goals under an expiring routine or permission lease. The goal decision branches before the ordinary [transactional lease check](../../serv/approval_targets.go). Preserve that restriction until the entire path is covered. A permission to propose one transition covers exactly that transition. Keep owner approval for goals.

For one prescribed update, use the existing reviewed update. For a state-machine preview, pass the permitted transitions to `plan.StateRoute`. For quantities and resource constraints, [`plan.Solve`](../../core/plan/solve.go) can compare explicitly supplied alternatives. For registered row changes use [`gql.Goal`](../GOAL-PLANNING.md). Check every step against the exact scope, including source, key, guarded values and effects. Reject a broader plan. When a restricted alternative is necessary, add a trusted narrowing input to Core search and apply it consistently to preparation, replay and replanning. Never silently substitute another route. Distinguish already satisfied, impossible under the allowed actions, search limit reached and unavailable evidence.

**2. Preserve evidence up to the write.** Conditions on the same row belong in registered guards. For another row in the same database, preserve a serializable recheck in the write transaction, as the earlier `progressAction.recheck` did for local evidence. Use the existing reviewed update path where it can provide that guarantee. Extend Core before moving such a requirement to a goal step. Reading earlier, hashing a result or ordering two writes cannot enforce it. Across systems, use a source-enforced reservation or conditional operation when the business rule demands atomicity. Otherwise keep that change blocked. Multiple Core goals can leave an earlier commit in place.

**3. Keep authority and recovery distinct.** Recheck current membership, execution identity, grant, task, trigger and evidence at proposal, decision, each remaining step and resume. Respect the earliest applicable deadline. After expiry or revocation, reconcile prior commits only where authorized. No new effects. Use the permission's authority version separately from usage bookkeeping. Reserve once per defined operation and deduplicate retries. A claimed proposal, committed row, verified outcome and model spend mean different things. Keep separate counts and limits. Test the crash between a permission claim and creation of its approval.

## Package lifecycle and reuse

Use one path for built-in examples, private files and Exchange downloads. Reuse [the local capability catalog](../../serv/capability_catalog.go) and [skill import](../../serv/web/src/pages/Skills.jsx) for discovery and draft review. The proposed package parser should accept bounded, strictly validated data only. Keep the existing trusted registries for actions and providers. Reject executable payloads, unsupported versions, unresolved dependencies and cycles. Never resolve package-supplied URLs, run instructions or contact a provider during import.

1. **Author.** Start with a verified task or assemble roles from existing skills and bot drafts. Replace private facts with typed inputs and synthetic tests. Preview exactly what leaves the account. Include only content the author is authorized to redistribute. A team publication is separate from permission to publish outside an installation.
2. **Inspect and map.** Read the package without effects. Show source, version, contents and requirements. Suggest matches under the viewer’s current access. Require explicit confirmation of ambiguous relationships. Ask the intended executor to validate any requirement the viewer cannot inspect.
3. **Rehearse.** Run synthetic cases without provider effects or business writes. Independently replay permitted local reads. Show missing inputs, denied actions, approval owners, recipients, limits, costs and checks that remain unverified. Use local negative tests even if the publisher supplies only happy paths.
4. **Activate.** Bind the review to the exact release digest, local mapping revision, executor, schedule, evidence rules and permission references. Check them again before activation. Use one idempotent assignment per owner and job. Start existing workers only after the complete binding is durable. A partial install must leave no runnable work.
5. **Update or retire.** Pin the active version. Compare changes in skills, roles, metrics, effects, disclosures, dependencies and limits. Keep local mappings where compatible. Rehearse the candidate and require local approval for any behavior change. Route new work to one revision. Pin active cases to their reviewed version or pause them for migration. Never inherit an approval across changed evidence or authority.
6. **Recover.** Pause stops new work. Withdrawal of a required local grant blocks further use. Preserve history and reconcile committed effects before rollback or removal. Reverting a definition cannot undo a business action. Retain locally owned bots, skills and tasks when removing a Blueprint. A remote delisting prevents new discovery and must not silently alter local work. Flag known withdrawn versions for local review.

Store only the release and local binding data that existing domains cannot represent. First test whether [managed artifacts](../../serv/managed_artifacts.go) and [publication](../../serv/skill_publication.go) support the exact visibility, version and audience constraints. If needed, add private binding rows through [the installation schema](../../serv/internal/storeschema) and [store migration process](../STORE.md). Keep operational state in the existing task, watch, approval and receipt stores. Use the Blueprint release and binding revision as references in those records. Preserve the current API for standalone skills, bots and tasks.

Use **Bots → Capabilities** for discovery, **Skills** and bot drafts for authoring, one shared requirements review for setup, **Inbox** for decisions and **Tasks** for progress. Render actions from the authorized server view. The package supplies no custom UI, endpoints or executable controls. Reuse [usage accounting](../../serv/budgets.go) for model spend. Keep separate durable counters for permission uses and business limits. A retry must not reset any allowance.

## Phased implementation plan

Each phase has a decision at the end. Ship the proven path as normal behavior or keep the current one. No opt-in experiments. Preserve owner consent, delegation checks and the existing requirement for an owner decision on goals. Treat every feature below as proposed until its gate passes.

### B0. Define the package and lock down existing behavior

**First change.** Put a small versioned Blueprint type and validator beside the capability catalog. Start with one role, one skill, one published metric and one read-only result. Write two fixtures for an overdue invoice report and a ticket backlog report. Inventory the preserved S0–S7 behaviors, missing dependencies and overlapping store changes before porting. Keep S8’s failed cases as release tests.

**Pass when** both packages validate and round-trip deterministically. Reject duplicate IDs, unsupported operations, hidden credentials in structured fields, incompatible versions, cycles and excess size. Parsing must create no work and call no model or provider. Existing skills, approvals and tasks still pass their own tests.

### B1. Adopt a working read-only Blueprint locally

**Depends on B0.** Add “Try here” to the local catalog. Reuse profile selection, skill audience checks, effective access, published metric replay, first-routine preview and saved task verification. Bind an overdue invoice check to local columns, cutoff and owner. Show the result in an existing thread. Port only the tested parts of the earlier report teaching path needed for this example.

**Pass when** two accounts bind different definitions, answers are correct on both sides of the cutoff and an unchanged check uses zero model calls. Repeating activation creates one assignment. A changed formula, removed membership, re-enrollment or revoked publication blocks stale work. Repeat with the ticket fixture without a new page, handler or worker.

### B2. Teach, export and install privately

**Depends on B1.** Let the owner turn a verified example and correction into a draft, using the earlier lesson replay and current publishing review. Add allowlisted export and import through the same validator and mapping review as built-ins. Include a dependency list, exact revisions, synthetic examples and release digest. Treat unknown publishers as unverified. A digest identifies content and cannot establish authorship.

**Pass when** two isolated DeepORG installations with different schemas and identities can exchange that report as a file. The receiving installation can rehearse it offline and run it against its own authorized source. Inspect the transfer for seeded private values. Verify missing dependencies, altered releases, duplicate imports, conflicting local names and failed activation leave no unintended work. This is the first cross-installation milestone.

### B3. Coordinate several roles and their decisions

**Depends on B1, can proceed alongside B2.** Add role assignments and one bounded question between Finance and Shipping. Port the earlier request catalog, limited verdict and validated mapping. Reuse private review continuations, audience checks, notification delivery and task records. Preserve decision-model eligibility and conversation consent for proactive or autonomous participation. Make deterministic evidence checks the normal path.

**Pass when** the service distinguishes missing links, unavailable evidence, unpaid invoices and cleared orders. Test a stale or withdrawn answer, a wrong subject, a cycle and a duplicate wakeup. No invoice detail reaches Shipping. Run the original natural-language S8 cases plus unseen paraphrases and grade decisions, explanations and effects separately. A second protocol for packing should require only a definition and tests.

### B4. Connect reviewed actions to delegated goals

**Depends on B3 and the current permission work.** First propose one guarded local update through the existing expiring permission. Then handle one two-step ticket escalation. Use the existing goal planner, approval and task binding. Close the evidence and per-step authorization gaps above before allowing either new execution path. Review each planned effect against the permitted actions. Keep a restricted preview advisory until the actual route can honor its scope.

For an interrupted route, serialize recovery on the original approval. Use [Core’s reviewed repair](../../core/DATA_OPERATIONS.md#repair-a-stale-goal) to compare committed steps with the proposed remainder. Resume only a still-valid original route. Show the exact changes and request a separate approval before `PrepareGoalRepair`. If another actor already achieved the goal, credit only steps backed by this run’s receipts. Preserve stricter existing postconditions.

**Pass when** the cheaper forbidden route, changed invoice, recovered queue and expired grant all prevent further unapproved effects. Test revocation between steps, competing decisions, a crash after commit, a changed repair, exhausted limits and an unconfirmed provider response. A successful write with a failed business check must leave the case open.

### B5. Run a continuing business function

**Depends on B2–B4.** Assemble Revenue Operations from existing roles, reviewed calculations, cross-system reads, protocols, watches, private escalations, budgets and outcomes. Port earlier joined measurements and currency conversion only after matching the old results. Reuse the existing connectors for authorized effects. Where no trusted delivery exists, offer an explicitly reviewed draft-only variant.

**Pass when** two installations can run the same release with different thresholds, mappings and approval policies. Test time boundaries, rates, empty populations, duplicate joins, disputed invoices, missed events, allowance renewal and recovery after restart. Keep one incident per breach, verify actual payment and return to monitoring after recovery. Compare verified outcomes and model cost per case.

### B6. Update, fork and retire installed Blueprints

**Depends on B2. Start alongside B3–B5 and finish before wider distribution.** Reuse publication drafts, revision and history checks, reviewed changes and recovery. Add a release comparison and a private fork that retains lineage. Test active jobs across updates. Support rollback of definitions independently of business compensation.

**Pass when** a changed release cannot widen authority or migrate a pending approval. Local customizations survive compatible updates. Resolve conflicts explicitly. Exercise a revoked dependency, an interrupted upgrade, rollback and uninstall with shared skills and pending work. No duplicate schedules or lost receipts.

### B7. Publish through the Blueprint Exchange

**Depends on B5 and B6.** Start with a curated catalog using the same offline package format. Add verified publisher identity, release integrity checks, explicit redistribution terms, dependency provenance, compatibility, independently reproducible test reports, withdrawal notices and abuse reporting. Require an external publication decision distinct from account sharing. Import through the B2 draft path with no remote activation or automatic updates.

**Pass when** a third installation can discover, inspect, adopt, customize and update a Blueprint without contacting its author for setup. Reject tampering and unsupported dependencies. Demonstrate withdrawal and local audit without exporting customer data or usage by default. Wider publishing follows only after those checks pass.

## How we will know the framework works

Track time from import to the first verified local result, the number of manual mappings, unnecessary escalations, model calls on deterministic checks, cost per verified case and the share of new jobs authored without engineering. Track permission violations, duplicate effects and private data in exports as release blockers. Keep runtime correctness, model judgment and real business outcomes as separate measures.

The first investment is **B0 and B1**. A second job working through the same code is the proof of reuse. **B2** tests whether that reuse survives a change of installation. The Exchange can wait until independent teams have demonstrated both.
