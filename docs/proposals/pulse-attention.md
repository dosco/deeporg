# What deserves attention in Pulse?

**Decision rules and test cases.** The [Pulse plan](pulse.md#collection-contract) covers personal decisions and their recorded outcomes. Explore includes monitored cases and agent runs. A worker error or missed target alone does not ask for attention. A currently authorized review or safe recovery action can qualify. Shared work, historical comparisons and broader escalation rules remain proposals. All numerical thresholds below are pilot defaults to test.

The question is **what would change if this person looked now?** A sound reason to take someone's time names the work, the consequence of waiting, the person's part and a useful next step. When we know only that a request exists, say that. A slow system, a busy bot and a busy person need different responses.

The personal brief shows one supported reason beside the Inbox link. A saved projection can show “Queued panels · Projected 1,240 → 890 · Target at most 900.” A standing rule can show “Orders waiting for dispatch · 17 at the latest check, above the threshold of 12.” Keep projections separate from observations. When evidence is unavailable, explain the action in plain language. Show request age only with a recorded [waiting interval](pulse.md#approval-waiting-history). Keep ranking independent of the size of a number or the presence of an explanation.

## Walk through one decision

At 2:15 PM a shipping lead opens Pulse after a carrier cancellation. Dispatch has confirmed new bookings for eight orders. Four more travel on one shipment. The alternate carrier holds space until 2:30 PM. Changing carriers requires the shipping lead's approval.

| Evidence the viewer can see | Conclusion Pulse may draw |
| --- | --- |
| Current pending proposal for shipment 218 and a live review action for this viewer | “Review a carrier change.” Open the exact review. |
| A current shipment link, four distinct order IDs and the active hold ending at 2:30 PM | “Four orders could miss pickup. The carrier is holding space until 2:30 PM.” |
| Confirmed bookings for the eight other orders in this incident | “Dispatch has already rebooked eight orders.” |
| Resolved reviewer assignment or claim | Explain why the decision is theirs. If several teammates can decide, say “Your team can review this.” |
| Only an approval token expiring at 2:30 PM | “This approval expires at 2:30 PM.” Never claim that a truck is leaving. |
| Request accepted, no execution receipt yet | “Approved. Checking the booking.” Remove the decision. Keep the unresolved effect visible where appropriate. |
| Receipt or fresh source check proving a booking | “Pickup booked.” Collection needs its own scan or equivalent evidence. |

The shipping details are an example. The initial product can implement the first row with existing reviews. To make the richer statements, a Blueprint or source must supply the typed links and checks. Never extract a deadline, ownership claim or affected count from an agent's prose.

## Inputs and trust

Build one short-lived candidate per **decision**, **exception** or **observed result**. This is an internal value, assembled on a read. A stored notification can point to it. Reading or dismissing the notification does not settle it.

| Field group | Minimum evidence and use |
| --- | --- |
| Viewer | Selected account, immutable membership, namespace where applicable, current label and policy revision. Resolve before any counts, joins or ranking. |
| Identity | Kind, canonical object ID, current source revision and optional parent case or attempt. Preserve the origin account on every target. Separate stable identity from changing version. |
| Responsibility | Current sole reviewer, active claimant, authorized team reviewer, accountable owner, designated observer or none. Record the rule that established the relationship. A bot or service identity still has an accountable human. |
| Next step | Allowed action from the current domain view, supported destination, current claim, any retry time and any live automatic recovery. Keep decision and investigation actions distinct. |
| Time | First actionable time, last substantive change, observed time, next required check, effective expiry, and any independently verified business cutoff. Unknown times stay unknown. |
| Consequence | Explicit policy breach, interrupted effect, linked blocked work, known impact with unit and target, or unknown. Require a current typed relationship for “blocked by.” |
| Proof | Safe reference to the source, scope and revision, freshness, coverage and an explanation code. Redact at the producer. A reference never grants access. |

Use a single server clock per evaluation. Keep evidence pointers inside the service. The console gets only safe display facts, the selected destination, bounded totals and times to refresh. Exclude raw queries, private text, notes, audit payloads, error strings, credentials, approval hashes and policy internals. Check whether even a label, a count or an association is visible.

## The selection procedure

### 1. Decide who can act

Start with the same protected projections as the destination. A person who can read an item may have no decision to make. Limit the initial version to the following explicit mappings. Unknown kinds and actions remain in their original surfaces.

| Current evidence | Eligibility |
| --- | --- |
| Eligible pending write with a current approve or reject path | A decision. Open the existing Inbox review. Check the underlying approval's effective state, expiry, authority and version. |
| Outstanding question with `answer` available | A decision. Distinguish a named recipient or current claimant from a shared queue. Another person's active claim excludes it. |
| Owner has a current `context` request or a ready answer requiring manual `continue` | A decision when the work is still current and no automatic continuation is under way. |
| A permitted `check_commit`, `repair` or `resume` on an interrupted operation | A recovery step. The domain decides which option is valid. Only a confirmed uncertain effect gets the highest recovery priority. Reopening the original write is never the default. |
| Draft, waiting on another person, cancel-only, compare-only, optional delegation or already queued | No pending decision for this viewer. A separate validated exception can still matter. |
| Failed task check, missed measured outcome, stopped watch or unresolved business case | In the monitoring phase, first find the current owner, next safe action, new evidence and whether DeepORG is already working on it. Mere failure earns a history entry. |
| Unknown coverage, stale grant, unavailable source or outdated proof | Hide inaccessible work. For known coverage gaps show a limited-status message. Only offer repair if there is an authorized repair route. |

Use [question actions and claims](../../serv/review_actions.go), [current work pins](../../serv/review_work.go), [native approval projections](../../serv/review_graphql.go) and [watch leases](../../serv/approval_watch_lease.go). A native review can display `pending` while its only action is recovery. Check the actual action set. Preserve specialized decisions in Inbox until each has an explicit mapping and tests. Use the [human review gate](../../serv/human_review.go) even for an AI-generated explanation request.

### 2. Reconcile before counting

1. De-duplicate by account, authorized audience, namespace, domain and object. An `approval_<id>` review, approval record and notice about that approval represent one decision. Re-read the current revision on conflict. Never pick the most recent prose.
2. Join a decision to an exception only with a verified parent relationship. Favor the decision as the lead action. Keep the exception open until there is separate proof of recovery. Retain distinct child decision IDs.
3. Group independent failures only if they share a trusted incident ID, or the same pinned dependency, failure class, responsible audience and remediation during one open episode. A time bucket alone is insufficient. Similar messages are weak evidence. If a common cause is unknown, show “27 failed runs” in Explore.
4. Count distinct affected objects under an authorized key. Never add overlapping populations. Four orders on one shipment can require one approval. Four independent approvals still require four decisions. Grouping changes presentation only.
5. Run these rules independently for every viewer. Removing a grant or changing an audience removes its contribution before recalculating counts, rank, labels or comparisons.

### 3. Separate intervention from observation

Use the first matching row. These bands govern placement within Pulse. They do not change a service's execution, delivery, expiry or escalation rules.

| Band | Rule | Surface |
| --- | --- | --- |
| **Now** | A live human action has an independently supported business cutoff within 30 minutes, including overdue but still useful work. Also include a confirmed uncertain or partial effect requiring immediate human recovery, or a breached critical rule explicitly assigned to this responder. | Lead item. Always expose the count and direct path to every other Now item. |
| **Next** | A real, current decision is available, including a review about to expire. Also include an owned unresolved exception with a concrete intervention and no viable timely recovery. | Lead if nothing is Now. Other decisions stay one click away. |
| **Watching** | Recovery is scheduled or running and can still plausibly finish before the cutoff, someone else is acting, or a monitored result changed with no useful intervention. | One contextual line only when material to this viewer. Otherwise Explore. Preserve the next check time when known. |
| **History** | Verified recovery, completed work, ordinary retries, expected denials, canceled runs or a single weak observation. | Activity and aggregates. Promote a new decision only on new evidence. |

**Expiry and uncertainty.** Distinguish a human response deadline, an expiring authorization and the business consequence. Expired actions lose eligibility immediately. Re-evaluate the underlying case. A missing target, unknown retry duration or unobserved result never provides reassurance. If waiting could consume the remaining decision window, show the live human option. When no safe option exists, report a verified critical risk to the responsible observer with an investigation path. Never invent an approval.

**Detection defaults for the monitoring phase.** A domain's explicit breach, recovery and retry contract wins. For a new generic advisory with no case policy, require two consecutive distinct successful scheduled readings outside the band and a configured target. Clear after two distinct healthy scheduled readings. A missing or failed reading breaks the streak, makes coverage uncertain and cannot close an open case. Never delay an explicit urgent decision for a second sample. A changed definition starts a separate series. Informational anomalies without a target stay in Explore until a person chooses a rule.

### 4. Select a lead without hiding work

Compare items within the same band in this order. This order is a product hypothesis. Keep it deterministic and version the policy with its fixtures.

1. Put unresolved effects requiring containment first. Never suggest repeating a write with an uncertain result.
2. Put the nearest verified operational deadline first, with missing cutoffs last. Keep a separately labeled expiring request within 30 minutes ahead of ordinary requests without cutoffs.
3. Prefer the sole responsible person or current claimant to a shared queue. Prefer an available decision to an investigation with no decision.
4. Prefer verified blocked work to incidental work. Compare impact only within a common measure, unit and policy. Never compare dollars, tickets and raw event counts by magnitude.
5. Prefer the oldest continuously actionable decision, then stable canonical ID. If actionable time is unavailable, use creation time as a tie-break only. Do not describe it as time waiting.

For a total order, use fixed keys for the band, containment, deadline group and instant, responsibility, action kind and blocked-work flag. Partition equal keys by comparable measure and policy. Within each partition, order by known impact descending, unknown last, then age and ID. Merge partition heads by age and ID. This avoids a non-transitive pairwise comparison. Until comparable impact is verified, use a single unmeasured partition.

Keep **one lead, one primary action**. With three urgent items show “2 more urgent decisions” and open the filtered list sorted by the same rules. With a partial scan show “More decisions may be waiting” and the relevant destination. Keep a route to every outstanding item and the complete Inbox. Never imply that the lead is the only problem. A later-arriving urgent item can replace a lower band immediately. Avoid rearranging equal items on cosmetic changes. Never move focus or replace an open decision form under a person.

### 5. Decide when to show it again

| Event | Expected behavior |
| --- | --- |
| Page refresh, duplicate event, replica retry, title edit or mark seen | No new item, no new urgency and no change to when the decision first became actionable. |
| Different owner, claim, action, evidence revision, material impact, threshold crossing or recovery | Recompute eligibility and urgency. Revalidate the exact item the person opens. |
| An action completes on another device | Remove it promptly. Preserve the new truthful status, such as “Checking result.” Do not reuse the previous confirmation. |
| A case clears, then recurs | Start a new episode with a new opening time. Keep the earlier recovery intact. |
| Stale monitor or missed check | Show the last successful check and the gap, with an authorized investigation path. Do not turn yesterday's healthy reading into today's all-clear. |
| Viewer asks to be reminded later | Later phase only. Defer a nonurgent presentation for this membership and episode until the earlier of requested time or urgency boundary. Material change or new urgency overrides it. The actual Inbox item, clock and SLA continue. |

The pilot adds **no new push notifications**. Later delivery needs an explicit opt-in, recipient policy, quiet hours, rate limits and dedupe against existing Inbox delivery. Start by measuring whether Pulse reduces interruptions. Never make required approvals disappear because a user ignored similar ones. Never train importance directly on clicks.

## Worked ranking at 2:15 PM

Assume a shipping lead has the following authorized evidence. All times are local to the same date.

| Event | Classification | Why |
| --- | --- | --- |
| Carrier hold for shipment 218 ends at 2:30. A switch is available. | Now, first | One decision affects four verified orders. A business opportunity closes in 15 minutes. |
| Another release has a 2:40 operational cutoff. | Now, additional | Expose “1 more urgent decision.” The earlier window wins. |
| A routine approval expires at 2:20. No business cutoff is known. | Next | Show its expiry in the list. Avoid a false business emergency. |
| 27 timeouts from the same incident. The owner's next check is at 2:18 and no decision is needed. | Watching | One incident in Explore. Keep failed-run counts intact. |
| Two tasks failed their first checks and passed their second. | History | Two verified closures, two failed attempts and two subsequent passes. Zero outstanding decisions. |
| A private Finance review exists in the same account. | Excluded | Its presence must have no effect on this person's output. |

At 2:16 the lead approves shipment 218. The 2:40 decision becomes the lead. Show the previous booking as pending until verified. If execution instead becomes uncertain and needs a commit check, the safe recovery becomes the lead. If the hold expires, suppress the old proposal and show only a current alternative. A teammate with aggregate access might see a dispatch delay without seeing the shipment, count of private decisions or approval control.

## Acceptance cases

Run each case with a frozen clock, reordered inputs, duplicate delivery and an empty cache. Compare visible output, selected IDs, reason codes, next refresh boundaries and destination actions. Include a negative check for anything that must remain invisible.

| Case | Pass condition |
| --- | --- |
| A01 Quiet day | Only recovered or informational events. A fresh, scoped summary appears with no invented task. Missing sources produce a coverage warning instead. |
| A02 Clock | At 31 minutes a verified cutoff is Next. At 30 it becomes Now without an incoming event. Expiry at the boundary disables the old action until revalidated. |
| A03 Duplicate evidence | One approval, review and five notices yield one decision even when seen. An older version arriving last cannot revive it. |
| A04 Independent effects | Four independent changes on the same order retain four confirmations. One change affecting four verified orders retains one. |
| A05 Claims and handoff | Two reviewers see a team question. A claim removes the other person's action. Release or expiry restores it only if still authorized. A stale tab cannot answer twice. |
| A06 Recovery | A retry before the deadline is quiet when it can finish in time. If the human window is closing, the live intervention wins. A failed outcome check is unknown, never a miss. |
| A07 Competing deadlines | Reproduce the worked example, then introduce an uncertain commit and verify containment, overflow and stable ordering. |
| A08 Missing coverage | The 101st item is the only urgent review. It must be found or the result explicitly incomplete. Test a read failure, disconnected stream and inaccessible account separately. |
| A09 Audience change | Switch accounts, change labels, revoke team membership, remove and re-enroll. No prior grant data survives in counts, trends, browser history, explanations or follow-up chat. |
| A10 Evidence drift | Change the task, watch revision, carrier hold or reviewed row during the click. The stale approval cannot execute. Show current evidence or a neutral unavailable state. |
| A11 Successful run, missed goal | Run finishes, measured outcome misses, existing investigation starts. Pulse does not start a second run. A live corrective review appears once. |
| A12 Noisy source | Replay 10,000 notices for one fault beside one quiet high-impact request. The fault cannot bury the request, fabricate affected counts or cause a banner per event. |
| A13 Quiet degradation | The next scheduled reading fails after a breach. The earlier reading is dated, the case stays unresolved, and manual refresh cannot manufacture a scheduled recovery. |
| A14 Conflicting claims | Free text says “urgent, all orders affected.” Without an authorized link and target, display only supported facts. Identical decisions rank identically with the model offline. |
| A15 Human effort | An owner with only cancel rights sees no requested decision. A real context request counts once. Three glances and two form previews add no interventions. |
| A16 Long queue | A request stays eligible across cosmetic edits and competing arrivals. Preserve its age and full-list position. Show age and unhandled deadlines in pilot review to detect starvation. |

## Calibrate before expanding

Ask two people who understand each pilot workflow to independently label what needs attention, why, who can act, the latest useful time and acceptable first choices. Include quiet days, false alarms and decisions missed by the existing Inbox. Reconcile disagreements before testing. Split by incident and time so neighboring retries cannot leak across the calibration and evaluation sets.

Compare the policy with newest-first and earliest-expiry-first on the **same authorized population**. Score the share of urgent decisions surfaced before their useful deadline, acceptable first choices, unnecessary prompts, duplicate episodes and time to open the correct review. Report per workflow and role with denominators. Record unknowns and non-actionable cases separately. Every missed urgent item merits a case review. A low click rate alone proves nothing.

Start with deterministic templates, rule traces and synthetic replays. In shadow mode, record only aggregate differences and reason codes under an approved retention policy. A later model experiment may summarize authorized facts or rank ties within a band through the existing Ax selection path. It cannot promote an unsupported claim, demote a required action, invent authority or send a message. Keep the deterministic fallback and require evidence of improvement before enabling it.
