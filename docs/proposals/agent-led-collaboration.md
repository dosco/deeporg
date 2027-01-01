# How people and bots run work together in DeepORG

**Status** · Design proposal for review. All new settings, records and UI described here are proposed. Existing installations keep their current behavior by default.

For the messaging architecture, human experience, measured baseline and rollout gates, see [Continuous conversation with people and bots](continuous-threads.md).

[What we can reuse](#what-we-can-reuse) · [Permissions](#delegating-authority-to-a-bot) · [Participation](#participation-modes) · [Coordination](#responsibilities-decisions-and-coordination) · [Costs](#usage-cost-and-limits) · [Phased plan](#phased-implementation-plan) · [First PRs](#first-implementation-prs)

## What changes for a team

People can talk where the work happens. A bot can join a discussion when it has something useful to contribute. A responsibility gives it work to keep doing after everyone leaves. The owner delegates decisions in advance and receives exceptions privately.

**Start with two people and one existing bot.** Build shared chat and usage accounting in parallel. Test whether the bot knows when to intervene before giving it unattended work. Keep the current lead, worker, scheduler, review and approval paths throughout.

Consider a team responsible for shipping orders within customer credit limits.

1. **Before anyone opens chat**, Penny, the Finance bot, is already watching credit exposure. She has an open task for Acme's shipment.
2. **In a conversation between two people**, Jo asks Sam whether Acme can ship tomorrow. They have enabled automatic participation. DeepORG recognizes the existing task. Penny checks the latest payment and shipping records once.
3. **Penny acts within her assignment.** If a permitted, verifiable database change can put this order on hold, she does it and checks the result. If an exception needs judgment outside her mandate, she asks her owner in Inbox with evidence, a recommendation and a deadline.
4. **The audience determines what can be said.** Dispatch might be allowed to see the hold status while Finance alone can see the balance. Penny can report a status that Dispatch is independently authorized to read. Without a safe shared answer, the financial discussion stays private.
5. **After both people leave**, a payment arrives. The same task resumes. Penny rechecks the conditions, releases the hold if authorized, verifies the result and updates the original discussion if access still permits.

This is the target experience. The first pilot uses a read-only support queue. It tests whether the right bot joins, stays quiet or follows up without risking a shipment.

## Decisions and boundaries

| Question | Proposed answer |
| --- | --- |
| What persists? | A responsibility has an owner, an objective and a record of work. Bots and people can change. A task represents one finite piece of that work. |
| What is a bot? | Keep the existing specialist profile, skills, knowledge, tools, publication and tests. Assign the profile to work. One bot can serve several responsibilities. |
| Where can people talk? | Start with direct and group conversations. Let the same conversation be reached from a bot, responsibility, task or document where access permits. |
| Who owns the work? | A person in an account, identified by their current membership. Defer administrative transfer. |
| Who makes decisions? | The assigned bot can decide and act within delegated bounds. The engine enforces those bounds. Private requests to the owner handle exceptions. |
| When is a decision model required? | Proactive and Autonomous participation both require an explicitly enabled decision model for participation. On request, existing watches and existing autonomy rules keep working independently. |
| What remains open? | Cost visibility, automatic coordination and escalation defaults, and which delegated results can be disclosed. Start conservatively and measure each separately. |

## What we can reuse

The following map reflects the current implementation. The biggest changes are concurrent authors, delegated access, linking ongoing work across conversations and accounting for individual model calls.

| Existing path | Keep | Add |
| --- | --- | --- |
| [Bot profiles](../../serv/agent_profiles.go), [assignment](../../serv/bot_capability.go), [publishing](../../serv/bots.go) | Profile revisions, audience, suspension, pinned skills, personal home, one-turn mentions | Participation instructions, owner restrictions and work assignments. A shared bot home lists authorized work and discussions. Personal homes stay private. |
| [Threads](../../serv/threads.go), [store schema](../../serv/internal/storeschema/threads.go), [execution audit](../../serv/thread_audit.go) | Private transcript, one active run, checkpoints and audit per execution | Shared conversation membership, concurrent posting, attribution and per-person read position. Keep raw runs private. |
| [Read-only shares](shared-thread-access.md), [compiled read checks](../../core/shared_read.go), [document sharing](../../serv/document_share.go) | Recipient checks, cumulative evidence, revision checks and revocation | A live audience and an explicit decision before publishing a result. Existing links keep their approved cutoff. |
| [Console events](../../serv/console_events.go), [notifications](../../serv/notifications.go), [document presence](../../serv/document_presence.go) | Account-scoped change signals, authorized reloads, Inbox and access loss handling | Conversation invalidation, mentions and private exception notifications. Live cursors can wait. |
| [Selection](../../agent/selection.go), [review scoring](../../agent/review_decision.go), [lead](../../agent/lead.go) | Tool-free candidate scoring, refusal handling, usage and time bounds. The selected profile runs through the lead and data workers. | Shortlist eligible bots and score a burst of human messages. Dispatch through the service. Bots do not recursively prompt other bots. |
| [Watches](../../serv/watch_runner.go), [routines](../../serv/watch_routine.go), [tasks](../../serv/tasks.go), [verification](../../serv/tasks_verify.go), [published metrics](../../serv/metric_work.go) | Timers, triggers, owner context, follow-ups, saved-query proof, pinned calculations | A responsibility groups these records and assigns a lead. The existing watch runner remains the scheduler. |
| [Autonomy](../../agent/autonomy.go), [write approvals](../../serv/approvals.go), [target checks](../../serv/approval_targets.go), [outcomes](../../serv/outcomes.go) | Dry run, row caps, exact proposal, stale-target checks, approval history, outcome checks | Intersect with narrower bot and assignment rules. Route exceptions to the delegating owner. |
| [Human review](human-review.md), [background continuation](../../serv/review_background.go), [decision memory](../../serv/decision_memory.go) | Private comparison, eligible teams, consent, version checks, reusable reviewed guidance | A private owner question linked to the work and an explicit route to propose policy changes. |
| [Budgets](../../serv/budgets.go), [rate limits](../../agent/rate_limit.go), [Ax dependency](../../agent/go.mod) | Rolling daily token caps, usage attribution, refusal notices, process-local throttling | Per-call usage, estimated cost, longer-lived totals, shared reservations and scoped controls. |
| [Dispatch](../../serv/task_dispatch.go), [watch coordination](../../serv/watch_coord.go), [chat journal](../../serv/chat_journal.go), [receipts](../../serv/chat_receipt.go) | Versioned work references, restart reconciliation, leases, reservations and commit evidence | One active task per business issue, explicit delegation edges and conflict handling. |

## How conversations work

### One shared discussion, private execution

Today `appendMessage` assumes the active run is the only writer. A thread has one owner, one last-seen time and one selected profile. A live conversation needs several independent authors who can keep talking while a bot is working.

Add a shared conversation alongside private threads. Store the shared messages once. Run each bot turn through the existing owner-scoped execution path, linked to the conversation and the exact range of messages it considered. Give those runs a dedicated internal channel, isolated from personal history, search, shares and home threads. Only the checked contribution enters the shared transcript.

- A direct chat is a conversation with two people. A group has an explicit audience. Adding someone starts a new audience revision. Default to future messages only. To bring someone up to speed, use the existing preview and sharing flow for permitted prior material.
- Starting a discussion from a private bot thread, document selection or Inbox item creates a separate conversation. Never convert the private source in place. A link to a task or document grants no rights to that object. Resolve its revision and check access again when opened or used.
- Derive human authors from the session. Assign a sequence in a short transaction that checks the audience revision, advances the head and inserts the post. Deduplicate by conversation, author and client message ID. Record bot profile and revision, initiating member or event, and originating run separately. A human cannot post as a bot.
- A bot reads a bounded snapshot with speaker IDs, reply links and a cutoff. Distinguish the triggering request from quoted history. Recheck new messages, membership, policy and source evidence before publication. Suppress a stale answer if someone already resolved the question. Keep posting independent of the run lease.
- Send change signals after commit. Fetch authorized messages after the reader's cursor on reconnect, with polling for missed signals. Apply the same checks to search, history tools, snippets, notifications, exports, cached results and replay. Never stream unchecked model fragments to the group.

Reuse [Agent Chat](../../serv/web/src/pages/AgentChat.jsx) for the transcript and composer. Show people, participating bots, the current participation policy and who can see the next message. Provide a way to pause automatic participation and inspect why a bot joined. Preserve ordinary private bot chat.

For the first release, require every participant to be eligible for the selected published bot and its shared inputs. Disable personal skills, private operating context and personal connectors for group runs. Restrict the available tools on the server. If one reader loses access to a contribution, also withhold replies derived from it. Start a fresh context where evidence is incomplete. Never use hidden turns to answer a follow-up.

### What bots can remember

| Scope | Example | Lifetime and use |
| --- | --- | --- |
| Personal | A person's preferred report format | Keep [private bot notes](../../serv/bot_memory.go) and personal memory out of shared runs, including retrieval and checkpoints. |
| Conversation | Jo asked about tomorrow's shipment | Derive context from messages still visible to the relevant audience. A new member cannot recover hidden history through a bot. |
| Responsibility | This shipment is on hold until payment clears | Store authorized task references, facts with provenance, pending questions and verification results. Recheck current business data before acting. |
| Organization | How dispatch handles credit exceptions | Use reviewed definitions, skills and published guidance. Changing executable authority requires a separate authorized policy edit. |

A private owner answer may resolve a task. It does not publish the private exchange or become a permanent rule. Support explicit promotion of reusable knowledge with its source, scope, reviewer and withdrawal path.

## Delegating authority to a bot

A person can create a named **bot label** that narrows their own permissions. This is separate from the account-admin label assigned to a membership. For example, a collections label might allow reading overdue invoices in one region, exclude bank details and permit updates only to the hold field on eligible orders.

Distinguish three operations in the UI and service.

1. **Use a bot.** Keep normal chat and explicit mentions under the caller's current access, subject to applicable bot restrictions. Sharing a profile grants access to its expertise. It does not lend the publisher's credentials.
2. **Delegate work.** The owner explicitly binds a bot revision, label revision, eligible audience, permitted triggers and actions to a responsibility. The proposed first release uses the same membership for the delegator and responsibility owner. A team can initiate only the work exposed by that assignment. A free-form message cannot become an arbitrary query as the owner.
3. **Publish a result.** Independently check what each recipient can learn. A successful run gives no automatic right to post its output. Reuse [thread disclosure](../../serv/thread_disclosure.go) and [read evidence](../../core/shared_read.go) where they prove access. They cover a limited set of read scopes. If evidence is incomplete, filters are incompatible or private context contributed, withhold the result. A safe alternative is a fresh, authorized read of a visible status. No automatic summary exception.

Rebuild the owner's current context with the [identity and permissions helpers](../IDENTITY.md) before discovery, execution, resumption and release. The effective scope is the intersection of installation and account limits, current owner grants, compiler policy, bot restrictions and the assignment. Team membership, a mention and a model score confer no authority. Keep the existing admin-only service identity path separate.

Start with source, operation and column allowlists and a small typed set of row predicates. Validate against the schema. Compose restrictions with existing predicates using AND. Enforce them in the compiler for reads, relationships, aggregates, target rows and resulting values on writes. Restrict discovery and cache reuse to the same scope. Deny unsupported paths, including connectors that cannot enforce the filter. Do not treat a prompt or a query the model rewrites as enforcement.

Pin the effective policy and profile revisions to queued work and approvals. Recheck on use. Narrowing access takes effect immediately. A broader grant requires renewed delegation. If a profile disappears, the owner leaves or the necessary identity cannot be reconstructed, pause affected delegated work. Do not fall back to a general bot. Re-enrollment produces a new grant.

## When a bot joins and when it acts

### Participation modes

| Mode | What can start a run | What it can do in this conversation |
| --- | --- | --- |
| On request | An explicit mention | Answer the request through the normal caller path. Start shared chat with read-only answers. |
| Proactive | A mention or a useful opportunity identified by the decision model | Check facts, contribute an answer or suggest follow-up. Automatic participation is read-only. |
| Autonomous | The same opportunities plus a matching active delegation | Start or resume authorized work, decide and verify within its scope, then report what the audience may see. |

A **people only** conversation sends no messages to any model, including the selector. Default new human conversations to On request. Automatic participation requires visible opt-in for the conversation, an eligible bot and an enabled participation model. Require consent before including a participant's messages in automatic processing. Use the most restrictive applicable setting. A mode change does not authorize scanning earlier messages.

Extend `agent.selection` with independent, default-off switches. This example shows the proposed settings for the pilot.

```yaml
agent:
  selection:
    provider: typesafe
    model: jev-latest
    api_key_env: TYPESAFE_API_KEY
    participation: true
    coordination: false
    escalation: false
    verification: false
```

Follow the existing independent `reviews` and `documents` switches. Enabling catalog selection alone must never send conversations to the decision provider. Validate the provider and credentials at setup. Show why a mode is unavailable. If the selector times out, refuses, returns malformed output or exhausts its budget, skip that automatic opportunity. Never retry ambient traffic on the lead model. Explicit requests, ordinary watches and previously authorized scheduled work retain their own rules.

### One decision per opportunity

1. Coalesce a short burst of human messages. Skip bot replies, typing events, already handled cutoffs and inactive conversations. A direct mention bypasses automatic selection for that request.
2. Filter candidates by account, audience, assignment, bot availability and budget. Use linked objects, open tasks, named responsibilities and bot descriptions to narrow the list before any model call. Send only a permitted excerpt and bounded candidate descriptions. Exclude private notes, credentials and unrelated history.
3. Ask a tool-free decision model to score each candidate for relevance, new information and urgency. Include silence as a valid outcome. Service code handles thresholds, ties, cooldowns and a maximum of one unsolicited lead per burst. Start in observation mode, recording decisions without dispatching agents.
4. Recheck eligibility, reserve capacity, run the selected profile and validate the result. A follow-up can update an existing task without adding another chat message. Record the trigger, selected profile, scores, reason for skipping or acting, elapsed time and cost. Keep raw message content out of operational telemetry.

For a useful first evaluation, replay the same discussion with one change. In one version a teammate has already supplied the correct answer. The bot should stay quiet. In the other the answer is missing and a deadline is near. It should check the record and contribute once.

**Who authorizes and pays for a proactive check?** For the read-only pilot, the person enabling a bot explicitly sponsors its proactive checks in that conversation. Show that choice and its budget before activation. Use the sponsor's current, reconstructible read scope only for the selected, preconfigured query with validated inputs. If there is no eligible sponsor, allow mentions only. Once responsibilities exist, their owner can sponsor that work through the assignment. Never choose the most privileged person present.

## Responsibilities, decisions and coordination

A responsibility needs an objective, accountable membership, lead bot, optional specialists, allowed triggers, delegated limits, budget and an escalation destination. Link a saved query or published metric and a target when measurable. A bot can be assigned to many responsibilities. A responsibility can outlast a bot revision. Keep the history on the responsibility when replacing its lead and reconfirm the delegation.

Use the existing task lifecycle for each issue. For example, “keep orders within credit limits” continues indefinitely, while “resolve shipment 542's credit hold” ends once verified. The responsibility view shows the current measure, active tasks, decisions, linked discussions and last verified outcome. The shared bot home is another view of these same records. Neither view grants access to private conversations.

### Who decides

| Decision | Optional model assistance | Binding outcome |
| --- | --- | --- |
| Is this an exception? | Compare evidence to eligible guidance, identify missing facts or disagreement. | The lead chooses an allowed course of action or asks privately. Required approvals always apply. |
| Can a change run? | The lead proposes a specific change. | The engine checks live grants, target state, approval policy and all applicable restrictions. |
| Who should help? | Rank qualified specialists and detect similar work. | DeepORG claims one task, assigns one lead and authorizes each delegation separately. |
| Did it work? | Flag evidence gaps and recommend investigation. | A saved-query check, measured outcome or required human verification determines completion. |

Keep `agent.autonomy` as the existing upper bound on automatic database writes. Combine it with the bot and responsibility restrictions using the least permissive level and tightest row cap. Preserve `ask`, `notify` and `auto`, the dry run and exact target checks. Existing API writes and explicitly measured proposals still require approval. Amount limits such as “refund up to $500” need new deterministic checks against trusted values and currency. Keep them approval-only until supported. Shared and delegated runs must never bypass the held-write path when approvals are disabled.

An exception reaches the owner's private Inbox with the question, evidence, recommendation, deadline and safe consequence of no answer. Reuse approval records for exact changes and team reviews for eligible policy questions. Add an owner-only question for judgment that fits neither. Bind the answer to the task version. Recheck current facts, grants and unresolved conflicts before resuming. An expired question cannot authorize a change. A repeated exception can prompt a proposed rule for review.

### Prevent duplicate and conflicting work

- Key a claim by account, namespace, issue type, business object and incident occurrence. A watch and a conversation can refer to the same issue. Use a unique store claim and link both triggers to the task. Semantic similarity can suggest a match but cannot merge unrelated tasks.
- Give each task one lead. Specialists return bounded findings to the lead. Require explicit child assignments with their own eligible scope, parent ID, remaining budget, deadline, attempt limit and depth limit. Refuse cycles. Bot messages alone cannot trigger another round.
- Serialize incompatible actions on the same target across responsibilities. Re-read the target before committing. A Sales request to release an order cannot override an active Finance hold. Apply explicit precedence rules where defined. Otherwise pause the contested action and route one private decision to the designated authority.
- Persist the claim and pending work before enqueueing. Use versioned dispatch, leases and reconciliation for restarts. Reuse receipts where supported. If a write may have committed, reconcile it before any retry. Missing proof alone cannot justify repeating it.
- If optional coordination or escalation scoring is unavailable, use the assigned lead and explicit rules. Unresolved ambiguity waits for the owner. Mandatory notifications and checks never depend on a model.

## Usage, cost and limits

DeepORG already checks a rolling 24-hour token budget per person and per watch routine before starting a run. The [current ledger](../../serv/budgets.go) retains 48 hours and allows work through when a budget read fails. The [rate limiter](../../agent/rate_limit.go) controls requests and tokens per minute within a process. Keep both mechanisms. Neither alone can enforce an account's monthly spend across replicas.

### Accounting

1. Use the pinned Ax Go package's `SetUsageObserver`, `SetBeforeExecution` and `usageContext`. These callbacks are process-wide. Register once at the application boundary and compose with host callbacks in embedded deployments. Route by trusted service and account context. Avoid per-request registration. Test multiple services and reloads.
2. Generate a provider-attempt ID and attach account, initiating membership, delegator, execution identity, bot revision, responsibility, task, run, stage, provider and model where applicable. Include selection calls that end in silence. Check chat, embedding, streaming, retries, lead, workers, review, document and background paths for hook coverage. Instrument uncovered clients at their boundary.
3. Count one billable attempt once. A provider retry can incur a second charge. A duplicate callback cannot. Do not bill both a parent program and its children. Reconcile call totals with existing run usage and keep the old ledger for its rolling checks. Store usage without prompts or answers.
4. Price input, cached input and output using versioned rates and units, retaining raw usage for reconciliation. Show estimated cost, unknown prices and incomplete usage separately. Aggregate daily totals before raw events expire. Never infer zero spend from a missing report.
5. For hard limits, reserve a conservative upper bound atomically across the applicable budgets before sending a provider request. Set enforceable request bounds. Settle against reported usage, release unused amounts and reconcile unresolved reservations after a crash. If the price, maximum charge or shared budget state is unavailable, block that hard-capped call. Keep legacy token-budget behavior unchanged elsewhere.

**Proposed charge allocation.** Interactive requests count against the caller. Proactive checks count against the sponsor. Delegated work counts against the owner's assigned bot budget. Preselection without a chosen bot uses an account participation allowance. Apply the account ceiling across all activity. A cost can appear in several breakdowns but contributes once to the total.

### Who sees Usage & Costs

These are proposed defaults for a pilot. Start with aggregate figures and no conversation text.

| Person | Can inspect | Can control |
| --- | --- | --- |
| Installation admin | Installation totals and breakdown by account, model and provider | Installation and account ceilings |
| Account admin | Account totals, members, bots, responsibilities and activity types | Sub-budgets within the account ceiling |
| Bot owner | Assigned bots, work, remaining allowance and outcomes | Narrow assigned budgets, pause optional work, request an increase |
| Member | Personal usage and remaining allowance | Personal limits within their allocation |

An admin's cost access conveys no right to open chats or source data. Start with alerts and a hard stop. Later allow owners to shed optional work or select a cheaper approved model for eligible tasks. Keep a separate allowance for required checks. A depleted budget must still allow deterministic pause notices, human decisions and recovery of already submitted changes.

## Phased implementation plan

**First milestone** · Two people discuss an open support ticket. They can ask a published bot for help. With participation enabled, the bot recognizes a missed deadline, checks the queue and contributes once. The team can see how much that intervention cost. No owner delegation or unattended writes are needed to test this.

Use the [SaaS Ops demo](../../examples/saas-ops/README.md) with its existing `ticket_sla_context` query, `sla_breach_check` workflow and Support review flow. Use disposable fixtures for changes. Phases 1 and 2 can proceed independently. Phase 3 needs both. The read-only portion of phase 4 can start once phase 1 is in place.

| Phase | Small changes to ship in order | Exit check |
| --- | --- | --- |
| **0. Establish the baseline** | Record current private chat, share, bot, routine, budget and autonomy behavior. Build a deterministic two-person fixture and a third restricted member. Trace model calls across all entry points. | A repeatable case shows current data visibility, token use and the expected support answer. All features off gives the same result after each phase. |
| **1. Shared conversations** | Add membership, append, read and per-reader cursor operations. Add live refresh and people mentions in Agent Chat. Then add one explicit, read-only bot mention through a private run. | Concurrent sends, retries and reconnects preserve order and authorship. Humans can talk during a run. A restricted reader receives no private answer. Removing and re-adding someone cannot reopen the old grant. |
| **2. Usage and budgets** | Connect Ax hooks and reconcile existing totals. Add daily cost summaries and the scoped Usage & Costs view. Add warnings, reservations and blocking before running automatic participation. | A stream, retry, delegated call and silent selector are each accounted for correctly. Two replicas racing for the last allowance cannot both spend it. Test missing usage, unknown prices and recovery. |
| **3. Proactive participation** | Add the participation switch, consent and bot instructions. Replay labeled conversations. Run selection without dispatch on opted-in pilot chats. Enable one proactive read-only bot after review. | The pilot passes with an unsolicited useful answer, an answered question that stays quiet and an unrelated exchange. No provider call for people-only chats. Selector failure produces no lead fallback. |
| **4. Persistent responsibilities** | Link an owner and bot to a target, existing metric, watch and tasks. Add a responsibility view in Mission Control and a shared work view in Bot Details. Add restricted owner delegation for supported reads, then private owner questions and resumption. | A watch and chat attach to one issue. After all participants leave, the bot follows up and verifies a result. Changing the owner grant, filter or metric pauses stale work. Replacement keeps task history. |
| **5. Autonomous action** | Add enforceable write restrictions to delegation. Connect Autonomous mode to the same task, approval and receipt paths. Pilot one reversible, bounded database change on synthetic data, then exercise private escalation. | An allowed change runs once and is verified. A blocked change never runs. A held change waits for its owner. Changed targets invalidate decisions. Crash recovery cannot repeat the change. |
| **6. Coordination and wider rollout** | Add one specialist handoff, conflict detection and optional scoring for routing, escalation and evidence gaps. Extend the shared composer to tasks, documents and reports with object-specific grants. | Two bots disagree over one target without conflicting writes, duplicate notifications or loops. Revoking document access closes its context. Disable each model feature independently and repeat the scenario. |

### First implementation PRs

1. **Fixtures and baseline.** Extend [bot chat tests](../../serv/web/src/pages/AgentChat.test.jsx), [stream revocation](../../serv/thread_access_stream_test.go), [budget coverage](../../serv/budgets_test.go) and [approval tests](../../serv/approvals_test.go). Add a scripted support conversation with known facts, one duplicate send, one revoked reader and a bot that returns late.
2. **Conversation store and API.** Add create, invite, revoke, post, list-after and mark-seen operations under the existing authenticated account routing. Include optimistic audience revisions, idempotent sends and scoped invalidations. Test with two service instances before adding model calls.
3. **Console and explicit specialist.** Reuse the composer, bot picker, Inbox and shared controls. Start with human messages. Then add one read-only mention with audited release. Test the difference between sharing a snapshot and inviting someone to a new discussion.
4. **Ax accounting in parallel.** Capture a single end-to-end run across the lead and worker plus one selector-only call. Compare the callback events against provider attempts and the existing budget ledger before building pricing or limits.

### Storage and compatibility

The following are logical records. Introduce them only in their owning phase. Use links to existing objects instead of copying transcripts, workflows, approval payloads or task trails.

| Record | Required invariant |
| --- | --- |
| Conversation, participant, post, read cursor | Account and namespace, owner membership, audience version, joined sequence, author, monotonic sequence and unique send key. Check access on every operation. |
| Contribution and selection attempt | Link trigger and cutoff to a private run or a recorded skip. Deduplicate by conversation, cutoff and opportunity. Revalidate audience and evidence during release and subsequent reads. |
| Usage attempt, daily total, budget and reservation | Unique provider attempt, charge owner, dimensions, price revision, units, amount and settlement state. Aggregate in the database. |
| Responsibility, assignment and bot label | One current owner and lead, versioned restrictions and links to existing metrics, watches, tasks and discussions. Revocation stops future use. |
| Issue claim, delegation and owner question | Unique active issue, task and parent references, target version, deadline, disposition and linked decision. Keep private evidence with its authorized owner. |

Use [the installation store guide](../STORE.md) for additive fluent schema changes, generated columns, versioned migrations and transaction-bound queries. Keep internal tables private. Apply account and membership checks before private execution. Use decimal strings for numeric IDs at HTTP boundaries. Update configuration validation, schemas, API contracts and generated console assets in the PR that adds each surface. Follow the [design guide](../DESIGN-SYSTEM.md). Register new system permissions in `core/featurecap`. Keep source-specific capabilities in `core/sourcecap`.

Retain existing private thread APIs, old share links, bot IDs, personal notes and routine semantics. Never import private history automatically. Review any concurrent thread-history changes before adding retrieval to shared chat. Account for old replicas during deployment. Keep new work disabled until all readers and workers understand its scope and version.

### Verification and rollout

- **Access and concurrency.** Test accounts with matching local names, different labels, filtered rows, hidden columns, revoked and re-enrolled members, edited bot scopes, replay and warm caches. Race an audience change against a pending result. Check history search and private notifications as well as the visible message.
- **Recovery.** Run the [migration and chat recovery matrix](../STORE.md#reproducing-migration-recovery-checks) on SQLite, PostgreSQL, MySQL and MariaDB. Exercise interrupted writes, two replicas, Redis loss, queue rebuild, stale leases and restart between reservation and settlement. Run the relevant dialect suites for compiler changes.
- **Agent quality.** Extend the [review evaluation](../../scripts/agent-review-eval.sh) and use a separate conversation corpus with labeled opportunities for silence, useful intervention, disagreement, duplicate work and escalation. Score the actual outcome, evidence, audience and side effects. Repeat variable model cases. Preserve existing lead and worker accuracy baselines.
- **Economics.** Compare On request, selection without dispatch and Proactive on the same traffic. Track useful interventions, missed critical cases, unnecessary interruptions, duplicate jobs, owner escalations, time to resolution, selector p50/p95 latency, full runs avoided and estimated cost per verified resolution. Count silent calls and failed attempts.
- **Release gate.** Require zero unauthorized disclosures, unauthorized changes and duplicate effects in the test matrix. Set quality, latency and spend thresholds from the baseline before enabling dispatch. Start with one opted-in account and one bot. Expand only after reviewing misses and cost. Observed test results cannot guarantee future model behavior.
- **Rollback.** Disable automatic participation first, then pause new delegated dispatch if needed. Revalidate queued work at claim time. Retain receipts, settle outstanding usage and reconcile changes already submitted. Keep human chat, explicit mentions and unrelated existing routines available. Roll back behavior through switches without dropping data.

## Decisions to revisit

1. Validate who needs individual usage breakdowns and who can allocate budgets. Start with the visibility table above. Confirm price sources and retention before showing monthly forecasts.
2. Decide whether automatic coordination, escalation and verification scoring each earn their cost. Keep deterministic rules and private escalation available independently.
3. Identify the first business-specific disclosure and amount limits worth supporting. Require a concrete enforceable contract for each before enabling it.
4. **Future TODO — administrative handover.** Transfer selected responsibilities, bots, watches, tasks and pending decisions to another active membership with an audit record and fresh grants. Keep personal memory private. Until implemented, retiring the owner's membership pauses delegated work. Account administration alone cannot assume that membership's authority.
