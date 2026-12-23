# Human review across DeepORG

**Implementation status.** Increments 1 through 3 are implemented. See the
[review API](../../AGENTIC.md#human-review-in-chat-and-inbox) and
[operator setup](../../CONFIG.md#review-destinations) for the shipped
contract. Routing recommends eligible groups and explains its evidence.
It uses configured subjects, visible workflow and published definition
names, and the requester's own completed questions. A reviewer can compare
options privately and match notes to a proposed choice. The requester still sends the question
explicitly and can authorize a single background read. The
[live evaluation](../../AGENTIC.md#live-review-evaluations) exercises the
handoff on synthetic data.

Increment 4 now covers [linked tasks and recurring routines](../../AGENTIC.md#reviews-for-tasks-and-recurring-routines)
and [background continuation](../../AGENTIC.md#continue-a-review-while-the-owner-is-away).
A routine waits on one question while its watch keeps monitoring.
A delegated service read rechecks the original admin's authority and
service profile. Task verification remains separate.
[Workflow checkpoints](../../AGENTIC.md#workflow-checkpoints) now support
two named read-only scripts with durable receipts and an explicit decision
between them. Named experts and automatic sending remain proposals.

Increment 5 adds [decision memory and team rules](../../AGENTIC.md#decision-memory-and-team-rules).
Requesters opt in per completed case. The expert queue compares identical
questions and ordered choices, counts distinct requesters and blocks
conflicting answers. Models can draft a note. An expert validates,
endorses and publishes the choice. Supported calculations become team
defaults. All other rules guide a person making the next decision.

Increment 6 adds [cross-team consensus](../../AGENTIC.md#cross-team-consensus-and-organization-defaults).
For each configured metric, DeepORG compares published team calculations.
A different publisher must endorse for each team. A separate publication
makes the common calculation available when no personal or team definition
applies. A team revision or withdrawal pauses the shared default.

Increment 7 completes the integration with [published definitions on tasks and routines](../../AGENTIC.md#published-definitions-for-tasks-and-routines).
Owners explicitly link one published calculation. DeepORG checks it
before use and shows the affected work in the existing Inbox if the
calculation changes, becomes unavailable or fails its check.

## What a person should experience

> Prepare today's support escalation list. Ask Support how to prioritize
> tickets if the policy is unclear.

The lead asks its data workers for open tickets, due times and severity.
It checks for an applicable rule first. If every permitted ordering gives
the same list, it can finish and explain why. If the order matters and
there is no rule, it prepares a draft and asks one question.

> **In the original chat**
>
> I found the tickets that are overdue. Two tickets would change places
> depending on the priority rule. I've asked Support which rule to use.
> You can keep working here.

> **In a Support lead's Inbox**
>
> For today's escalation list, should a higher severity ticket come before
> one with an earlier deadline?
>
> **Severity first** · **Deadline first** · **Need more context** · **Pass**

The numbers are illustrative. In production the engine must verify any
claimed difference. The reviewer can ask their own DeepORG agent to compare
the options using data they can access. They see the decision scope and who
will receive the answer. The private conversation stays with its owner.

Once answered, DeepORG rechecks the open tickets, applies the selected order,
and posts the result in the original chat with a link to the decision. If
someone also asked to update or notify customers, those actions still go
through their normal permission and approval paths. The answer applies to
this list only. A reusable Support rule would require a separate proposal.

**Success means the requester can leave, someone else can resolve the
question, and the correct work can finish without anyone restating it.**

## What to share across features

Use one review experience in chat and Inbox. Each existing feature keeps
its own decision rules, storage and execution. A small service exposes a
common view and dispatches each action to the feature that owns it. Only
new questions without a native decision record need a new request.

| Existing feature | Reuse | Add |
| --- | --- | --- |
| Lead and data workers, `agent/lead.go`, `serv/agent_runtime.go` | Delegation, skills, clarification, tool evidence, read-only workers and model budgets | A structured request for judgment and a way to consume its result |
| Write and configuration approvals, `serv/approvals.go`, `serv/agent_config_guard.go` | Exact proposal hash, preview, expiry, owner decision, admin checks for configuration, continuation | Expose existing cards through the common view. Keep the existing execution path |
| Watch reviews, `serv/watch_review.go`, `serv/watches.go` | Flow preview, action hash, owner or permitted admin checks and saved resume intent | Show pending reviews in Inbox and invoke the existing watch decision |
| Team definitions, `serv/metric_community.go`, `serv/metric_publication.go` | Verified groups, eligible publishers, support, versions, endorsement, publication and checks | Show eligible review work in Inbox. Keep endorsement and publication separate |
| Threads and routines, `serv/threads_run.go`, `serv/watch_routine.go` | Thread claims, fixed run IDs, history, events, delegated identity and busy-thread handling | Durable scheduling for decisions that can arrive days later |
| Tasks, `serv/tasks_agent.go`, `serv/tasks_verify.go` | Goal, activity trail, outcome checks and recovery of expired claims | Link the pending decision to the relevant step. A decision by itself never closes the task |
| Notifications, `serv/notifications.go`, `serv/web/src/pages/Inbox.jsx` | Live events, deduplication, deep links and approval cards | A pending list derived from current eligibility, independent of unread status |

For example, a Finance expert can see a pending MRR endorsement and an
unrelated question about an invoice in the same Inbox. Answering the
invoice question cannot publish a definition or authorize a refund.

## What the agents should do

Use the existing lead and workers for the requester and again under the
reviewer's identity when they ask for help. Start with one extra structured
output on the lead, enabled only for eligible turns. This follows how the
unattended lead proposes changes after reading worker results. A worker
can report a missing business rule to the lead. Only the lead coordinates
the request, so parallel workers cannot each contact someone.

| Moment | DeepORG agents | Deterministic service |
| --- | --- | --- |
| Detect a gap | Separate a missing fact from a policy choice. Look for prior approved guidance. Explain what changes under each choice | Apply explicit rules first. Keep ordinary personal clarifications in chat. Treat missing access and failed queries as such |
| Frame the question | Draft the smallest useful question, alternatives, tradeoffs and the work that can continue | Validate the answer format, source references, evidence, scope, recipient policy and sharing permission |
| Find expertise | Compare plausible domains, rank eligible routes and explain the recommendation using supplied evidence | Construct eligible routes, honor explicit assignments, handle ties and enforce current access |
| Help the reviewer | Compare options, query current data, explain impact and turn a free-text answer into a proposed choice | Require the reviewer to confirm any interpretation. Accept only an allowed decision for this revision |
| Continue | Reconcile the answer with the original goal, plan remaining steps and explain the result | Check identity and freshness, enforce the decision, run exact operations, verify outcomes and record what happened |

No extra model call is needed for a known owner, a matching rule, a
straightforward choice or a deterministic next step. For ambiguous cases,
give the lead bounded context and a chance to abstain. Reuse the existing
model configuration, usage accounting, traces and budgets. Reviewer
assistance is read-only. It cannot answer on a person's behalf, save a
memory, contact another reviewer, schedule work or trigger a write.

### How the lead asks

The proposed `review_request` output carries a question, a small set of
options, the effect of each option, evidence references, a suggested
domain and the dependent step. The server supplies actor, account,
namespace, source, authorized routes and allowed effects. Treat all model
and reviewer text as untrusted data. A choice can select an allowed input
to a step. It cannot inject a query, permission, destination or instruction.

For the first version, support one blocking question per step. Accept
either a choice or a bounded factual answer with a declared type. Route
free-form advice back for confirmation before using it as a decision.
The server validates the final proposal after delegation and persists it
once. A streamed draft or retry cannot send a request. Only a stored
request can produce a “waiting for Support” message. A failed send or an
unavailable route returns an actionable clarification to the requester.

Keep `needs_clarification` for ordinary questions to the requester and
`needs_approval` for held writes. For a new stored question, the service
returns `needs_review` with a `review` reference through JSON, SSE and
stored thread history. Clients follow that reference to get the live state.
Only the service can assert that a request was sent or a decision recorded.
If a write is already held, surface its native approval and suppress any
duplicate request for permission.
Stateless calls can propose a question and explain how to start a thread.

## How expert routing works

1. **Determine who may decide.** The owning feature checks account,
   namespace, action, verified identity, resource visibility and configured
   grants. A write stays with its owner. Publishing stays with the
   authorized team publishers. A new domain question uses a configured
   subject-to-group mapping or falls back to the requester. There is no
   universal reviewer role. Reviewing a question grants no data access.
2. **Choose a destination.** Honor a permitted explicit selection, then a
   unique domain owner. If multiple routes qualify, let the lead rank
   opaque candidate references from permitted metadata. Start with
   maintained workflows, approved definitions and past resolutions for
   that subject. Require a reason grounded in those references. A tie,
   conflicting guidance or missing evidence goes back to the requester.
3. **Deliver without inventing a directory.** `serv/identity.go` supplies
   the current caller's verified groups. It cannot enumerate every group
   member. Start with a shared queue filtered on each read. The first
   eligible reviewer can claim an item for a limited time. Show named
   experts only when a trusted directory or explicit assignment can
   establish current eligibility. Never mine private conversations,
   contributor identities or personal corrections for rankings.
4. **Handle handoffs.** Passing releases a claim. Asking for context sends
   a specific question to the requester. Reassignment requires a fresh
   eligibility check and invalidates earlier buttons. On timeout, notify
   the requester or use a configured eligible backup. Silence never
   authorizes an action. A reviewer can suggest someone else without
   sharing anything with them.

Show the proposed recipient and exact shared excerpt before the first
cross-person handoff unless the user or a routine policy has already
authorized that scope. Share a minimal question and approved evidence
references. Recompute any previews under the viewer's own access. Require
explicit confirmation of the answer shared back. Keep private reviewer
analysis, raw rows and the original thread out of the shared record.

## Pause the dependent work and release the thread

The unit of waiting is one decision about one step. Finish the current
turn, preserve any independent results, and release its lease. The user
can discuss something else in the same thread. An active watch keeps
monitoring unless its own safety policy requires it to pause. A repeated
event for the same unresolved decision links to that request. A changed
proposal invalidates the old choice.

```mermaid
flowchart TD
    A[Lead or feature identifies a missing decision] --> B{Is there an applicable rule?}
    B -->|Yes| C[Apply it and verify]
    B -->|No| D[Validate scope and route one request]
    D --> E[Save the work and end the turn]
    E --> F{Reviewer response}
    F -->|Pass or ask for context| D
    F -->|Cancel or expire| G[Report the unresolved step]
    F -->|Answer| H[Commit the decision and queue continuation]
    H --> I{Still authorized and current?}
    I -->|Need fresh identity| J[Offer Continue to the owner]
    J --> I
    I -->|Material change| K[Request a fresh decision]
    I -->|Yes| L[Run the next step and verify the outcome]
    L --> M[Report in the original thread or task]
```

### Proposed storage and API

* Expose a managed `gj_review` view through the existing control plane,
  registered in `core/featurecap` and protected by system-root policy.
  Support list, detail and the specific allowed actions for that item.
  Return an opaque ID, kind, question, scope, choices, status, version,
  expiry, safe evidence links and allowed actions. Filter before pagination
  and counting. Require the expected version on every decision. Keep
  existing approval, watch and metric endpoints compatible. Server-side
  agent calls can propose a question but cannot submit a human decision.
  Reuse the agent caller checks in `serv/agent_config_guard.go`.
* For native items, derive status directly from the source. Dispatch to
  `decideApproval`, `reviewWatch` or `metricPublicationCommand`, preserving
  their exact hashes, permissions and consequences. Existing handlers
  remain the only owners of their follow-up. No duplicate approval or
  second resume job.
* For new questions, store a private request and an append-only decision
  history in the existing control store. Record origin, requester,
  execution identity reference, account, namespace, target group or person,
  version, claim deadline, policy reference, scoped evidence references,
  options and answer. Protect the raw tables in `serv/store_admin.go`.
  Use the existing identity and retention rules for related work. Never
  store a bearer token or a model's private reasoning.
* Bind a request to its originating run, thread or task, step and subject
  revision. Store the original goal, completed work references, what
  remains, relevant input versions, and which authorized handler can
  continue. Derive these from server records. A model cannot choose an
  executable callback or supply the identity to run as.
* Use conditional updates to accept one decision per request version.
  Commit the answer, history entry and pending continuation together.
  A retry with the same decision key returns the existing receipt. A
  conflicting or stale decision fails and refreshes the card. Check
  current authorization even on retries. Record seen state separately.

For a new question, the initial actions are **Claim**, **Answer**, **Ask
for context**, **Pass**, **Redirect** and **Cancel**. Only the requester
can cancel or redirect. Adding context creates a new review version if
it changes the decision. A reviewer who passes can suggest a destination.
An answered, cancelled, expired or superseded version cannot be reopened.
Cancelling the underlying task also prevents any queued continuation.

### Resume safely after time has passed

1. **Claim the work.** Reuse the sweep and claim pattern in
   `serv/tasks_verify.go`. Persist the continuation state separately from
   the human decision. Retry busy threads with backoff, recover expired
   claims, and reconcile the linked run before retrying. Notifications
   are best effort and cannot be the job queue.
2. **Rebuild the caller.** Check the original owner's current permissions,
   account, namespace, capabilities, budget and any delegation. The
   `ownerContext` helper in `serv/watch_runner.go` reconstructs user,
   role and account, without fresh verified group claims. Use automatic
   resume when a trusted current identity is available. Otherwise show
   **Ready to continue** and resume with the owner's next authenticated
   action. A revoked grant blocks the work. Never borrow reviewer access
   or silently switch to a service account.
3. **Check relevance.** Reload the original task and the exact decision
   subject. Stop if the owner cancelled the work or the source was
   deleted. Refresh live data for a rule like “severity first.” If the
   decision concerned a specific set of rows, amount, formula or workflow
   version and that target changed, invalidate it and show the difference.
   Never infer the original goal from the last message in a busy thread.
4. **Run only the remaining step.** Extract the reusable parts of
   `runApprovalTurn` and `prepareWatchRoutineRun`. Use a stable run ID
   derived from the decision and step, then `threadRun.execute` for a
   fresh lead turn when judgment is needed. Supply the original goal and
   typed decision as server-bound context. Enforce the selected option
   in the handler and verify the result. Workers do not inherit the
   lead's thread history. In `serv/agent_runtime.go`, pass only the
   validated inputs needed by a dependent worker. For the ticket example,
   map the chosen option ID to an allowed ordering, then verify the
   returned order. Use a deterministic handler directly when it can
   finish the work. Preserve all existing write, autonomy and
   configuration checks.
5. **Report the outcome.** Record the linked result, task trail and
   notification. Distinguish **Answered** from **Completed**, **Needs
   access** and **Could not finish**. If a crash leaves a side effect
   uncertain, reconcile it using the owning feature's receipt or ask for
   reconciliation. Never blindly replay writes. An accepted decision
   survives a model outage. Put a limit on repeated reviews and retries.

For workflows, both deployed sources are pinned before the first step.
A private review stores the intermediate JSON. The second script runs in a
fresh runtime after a human decision. Each step claims a unique receipt
before execution. An unknown outcome requires inspection. Existing scripts
still run without suspension.

## Web experience

* **Inbox** gets **Needs my input** and **My requests**. Show open
  decisions independently of notifications. A team queue checks current
  claims when loaded. Use existing streams for personal notices and
  refetch the authorized queue on focus and after decisions.
* **Chat** shows a compact card with the question, route, reason, sharing
  preview and blocked step. The requester can add context, redirect within
  scope or cancel. A later reply links the decision to the result.
* **Review details** show permitted choices, impact, expiry and **Ask
  DeepORG to compare**. Keep specialized previews and buttons from
  `ApprovalCard` and `TeamMetrics`. Never show a generic “Approve” button
  for a question about business meaning.
* **Tasks, watches and Memory** link to the same review. Keep existing
  controls and show what is waiting, who can act, and what happens next.

## Delivery order and release tests

| Increment | Deliver together | Proof before expanding |
| --- | --- | --- |
| 1. One cross-team question | Chat, one configured Support group, shared Inbox, typed choice, original-thread continuation and a visible history | Use the SaaS Ops demo's ticket fields. Seed two tickets whose severity and deadline imply opposite rankings. Change a ticket while waiting. Assert the chosen order on fresh data, one result and no write |
| 2. Existing reviews | Surface held writes and metric endorsements through the same view, then watch and configuration reviews | A publisher can endorse a formula but cannot sign someone else's write. Stale hashes and changed defaults fail. Each native decision triggers its existing consequence once |
| 3. Agent-assisted routing | Rank multiple eligible groups, explain the route, support a pass or context request, and let a reviewer compare alternatives | Test ambiguous and unknown domains, misleading evidence, abstention and human overrides. Compare against deterministic routing on held-out cases |
| 4. Longer work | Linked tasks, recurring routines, service delegations and explicit workflow boundaries | Restart before and after accepting an answer, compete across replicas, revoke access, change a workflow and retry a busy thread. Verify no missed answer or repeated effect |
| 5. Decision memory | Shared evidence, assisted drafts, replay, endorsement and publication | Count different requesters, reject stale or divided evidence, validate the selected calculation and check a teammate's fresh answer. Require human confirmation for guidance. |
| 6. Organization defaults | Compare published calculations, gather independent team endorsements, publish or withdraw | Block disagreement, duplicate voters, stale revisions and unauthorized access. Check personal and team precedence and replay with current data. |
| 7. Final integration | Choose a published definition on a task or routine, recheck it on use and resolve problems in Inbox | Accept fresh totals, pause on changed or withdrawn formulas, suppress repeat requests and require the owner's current choice. |

Every increment includes the web UI, API documentation, operator setup,
and tests. Use scripted model responses for repeatable Go tests, actual
component and browser tests for handoffs between identities, and an
isolated demo smoke with cleanup. Exercise SQLite, PostgreSQL and MySQL
control stores. Add live lead evaluations for whether DeepORG asks only
when necessary, routes appropriately and finishes the right work. Grade
the final outcome and check for unwanted actions.

Track time to a useful answer, unnecessary referrals, reroutes, expired
requests, completed continuations and duplicate effects. Test cross-account
and cross-namespace isolation, forged group hints, revoked reviewers,
injected instructions in answers, stale tabs and failed notification delivery
as release blockers.

## Decisions to settle in the pilot

* **Who receives a question?** Start with a verified group queue and one
  authorized answer. Add named routing when a reliable directory exists.
  Multiple approvals belong to the specific policy that requires them.
* **When can DeepORG ask another person automatically?** Start with an
  explicit instruction or a preauthorized routine and sharing scope.
  Otherwise let the requester preview and send.
* **What becomes reusable?** Start with a decision for one case. The
  lead may later suggest a reusable rule through the existing contribution
  and endorsement process. A single answer never establishes a default.
