# DeepORG Pulse

**Product and implementation plan · January 2027.** Increments 0 through 2 cover personal attention, current-week task progress and following supported decisions through their outcomes. The numbers and shipping story are examples. Business deadlines, historical comparisons and shared reporting remain proposals.

Personal Pulse appears for signed-in users with at least one accessible source. The installation can disable it with the `pulse.read` system capability. The pilot ranks supported approvals and questions using their existing permissions, ownership, claims and safe recovery actions. Authorization expiry and business deadlines remain distinct. The pilot reads current records and reports partial coverage if a bounded scan cannot verify the whole queue.

**Start with a personal brief that answers “What moved, what needs me, and what happens if I wait?”** Give people the full picture on demand. Keep one clear path from a change in the organization to the evidence, a decision and a verified result.

| In about | The person should be able to | Product surface |
| --- | --- | --- |
| 5 seconds | See progress and decide whether to spend time here | Pulse brief |
| 30 seconds | Understand one issue, see who is handling it and open the right action | Why this matters → Inbox, task, watch or assignment |
| 5 minutes | Find where work is slowing down and examine a run, handoff or business result | Explore → evidence → optional private investigation |

These are usability goals. Test them before expanding. The [attention rules and 16 acceptance cases](pulse-attention.md) specify exactly what gets through.

For product review, start with the [first screen](#1-what-the-user-sees), [worked ranking](pulse-attention.md#worked-ranking-at-215-pm) and [visual investigation](#3-from-the-brief-to-the-richer-visualization). For implementation, see the [reuse inventory](#4-what-we-already-have), [measurement contract](#5-measurement-contract), [service boundaries](#6-implementation-boundaries) and [release gates](#7-delivery-plan-and-release-gates).

## 1. What the user sees

**Pulse** is the home page at `/user/pulse` for members with Pulse access. The console waits for the signed-in bootstrap before choosing a destination. If Pulse is disabled or there is no accessible source, the existing Agent or demo landing page remains available. Direct links still open their original conversation, Inbox review, setup step or other destination. **Open Agent** starts a conversation from home.

**The first screen has three parts.**

1. **Attention.** A pending decision appears first in an amber panel. Show one issue with the time boundary when known and one primary action. Offer **Why me?** and a compact count of other decisions, explicitly distinguishing urgent ones. The complete queue is always reachable. A quiet day needs no empty action card.
2. **Activity.** A compact seven-day chart shows totals beside the daily counts. A quiet week gets a short message. If the chart fails, the current-week task summary can still appear.
3. **Explore.** Select the chart or **Explore results** to open the same visualization and its daily table. Select a day's task or run counts to see the records. The other sections lead to decision outcomes, the current reporting week and monitored cases. Inbox is always directly accessible when reviews are enabled.

### Example states

| Situation | Brief | First action |
| --- | --- | --- |
| Healthy, complete coverage | “12 tasks passed their checks this week. No dispatch decisions are waiting for you.” Name the covered workflow. | Explore |
| Recovering | “Dispatch is retrying the booking. Next check at 2:18 PM.” Only surface this when it closes a loop the person was following. | View task |
| Decision | “Four orders could miss pickup. Dispatch found an alternate carrier. The hold ends at 2:30 PM.” | Review in Inbox |
| Several urgent decisions | Show the lead and “2 more urgent decisions · 5 other requests.” Preserve all three urgent items at the top of the list. | Review lead, or open the urgent list |
| Approved, effect unknown | “You approved the switch. Dispatch is checking the booking.” | View status |
| Verified | “Pickup booked for all 12 orders. Collection check at 3 PM.” Collapse after acknowledgement or the next visit. | View activity |
| Incomplete | “Reviews are current. Dispatch hasn’t reported since 1:45 PM.” Don’t infer a healthy business or zero failures. | Check monitor, when permitted |
| No configuration | “No tracked work yet.” Distinguish this from insufficient access or an outage. | Open an available task or Blueprint setup |

Use the short, generic version of each statement when the details cannot be verified. The shipping example assumes one reviewed shipment change and a source that records carrier holds. Start with the existing [South dispatch holds fixture](../../serv/blueprint_record_policy_test.go) in review mode. It can exercise an actual proposal from `queued` to `held` without any carrier integration.

### Open the right decision

**Why me?** expands in place. Show the assignment or claim, evidence time, policy requiring a decision, automatic steps already taken and the next known consequence of doing nothing. Reveal only the facts this person can access. Keep the details optional.

**Review in Inbox** focuses the live review in its originating account. Add exact review focus to [Inbox](../../serv/web/src/pages/Inbox.jsx) and [ReviewInbox](../../serv/web/src/pages/Reviews.jsx). The current report parameters and links to the general Inbox don't provide this behavior for arbitrary reviews. Resolve a selected item directly even if it falls outside the loaded list. Match account, namespace where relevant, ID and version. Re-read the review and let the existing confirmation component own the decision. A changed version needs a fresh preview. A completed or withdrawn item shows current status and a return path. Never leave a stale action enabled.

**Return to Pulse** restores the previous selection and refreshes affected facts. A decision, a committed effect and a verified business result are separate milestones. Give each its own wording. A decline resolves the request. The original problem may still be open. Existing handlers own follow-up, retries, escalation and notifications.

## 2. What earns the lead

Use deterministic rules before any model. The server first checks the viewer, current record and destination, merges duplicate representations, removes recovered work and evaluates whether a human can change the outcome. A model is unnecessary for that decision.

| Placement | Example |
| --- | --- |
| **Now** | A verified deadline is near, an interrupted effect needs containment or a designated responder must address a critical breach. |
| **Next** | A current approval, answer, context request or owned intervention can move work forward. |
| **Watching** | A retry is under way or another owner is handling it. Keep it available in context. |
| **History** | A routine success, recovered error or verified closure contributes to performance. |

One issue can carry several facts and one useful next step. Preserve separate decisions even when they share a single cause. Missing authorization excludes an item before ranking. Missing evidence limits the claim. Never let an unread flag, token volume, an alarming message or an agent's confidence establish urgency.

The [full policy](pulse-attention.md) includes time boundaries, tie-breaking, fatigue controls, missing evidence and shadow evaluation. Measure both missed interventions and unnecessary interruptions. Giving people fewer things to click is useful only if important work still gets through.

## 3. From the brief to the richer visualization

The [home preview](../../serv/web/src/pages/PulseActivity.jsx) and Explore use the same read and projected SVG. Horizontal position is the day. Each plane represents one type of count. Height uses a common scale. Switching to **2D** straightens the grid and leaves the dates, totals and daily counts unchanged. The preview opens Explore in the selected mode. The table offers keyboard navigation to individual days.

The following comparisons, grouping and playback are proposed extensions. Keep overview, inspection and playback connected by the same selection.

| Gesture | Result | Context preserved |
| --- | --- | --- |
| Select the progress line or Explore | Weekly performance with one selected measure and a short comparison table | Scope, period, zone and metric |
| Select View related work | Same view narrowed to the relevant assignment or case | Authorized reference, relevant time range and dimension |
| Select a spike, bot, workflow or table row | Open an inspector with exact counts, change from baseline, known causes and coverage | Chart selection, filters and scroll position |
| Select a reason | Show the underlying authorized tasks, decisions or runs, with stable paging | Exact bucket and denominator |
| Open an item | Use the existing review, task, watch, assignment or thread page | Return to the same selection, rechecking current rights |
| Ask my bot | Start an optional private investigation using a current, scoped reference | Same comparison and visible evidence, with explicit permission checks |

Back should undo one level at a time. Keep harmless view settings in navigation state. Resolve sensitive selections on the server. Never put customer names, raw questions, previews, proof tokens or business record lists in URLs. Scope changes clear the selection and cached evidence.

### Explore in two dimensions first

The overview starts with **Verified work**, **Run failures** and **Waiting for people** as selectable measures. One chart changes with the measure. Keep the current business target alongside the selected work. Limit the initial comparison to a few relevant series, preserve an explicit remainder and provide **View all**. Default to grouping by Blueprint or work type so one bot doing harder work does not look worse simply because of its workload. Offer bot, version or team only where attribution and access are proven.

The inspector answers three questions in order.

1. **What changed?** Show arrivals, verified exits and outstanding work together. An increase in completions can coexist with a growing queue. Include the comparison population and missing periods.
2. **Where is the delay?** Split elapsed time among execution, waiting for people, verification and unknown time where state transitions support that split. Show the oldest unresolved items. Keep counts and rates side by side.
3. **What can I do?** Show the actual decision, the responsible route, the next automatic check or a supported investigation. A viewer without decision rights can inspect permitted evidence. Do not imply that an administrator can take over.

For example, the organization verifies more tasks while late orders double. Select **Dispatch → waiting for people → orders past cutoff**. If 17 approvals and 36 late orders overlap on only four proven order IDs, report the four. Without that join, show two separate trends and say the relationship is unknown. The primary bot can help check other explanations, including demand, staffing, a changed workflow or time spent waiting for source data.

### Two distinct uses for depth

| View | What each dimension means | When to add it |
| --- | --- | --- |
| **3D trends** | Horizontal position is time. Depth separates a small stable set of assignments. Height is one common quantity, such as waiting tasks at day end. | After the flat view reconciles. Render the same series and missing intervals in both modes. Start with a projected SVG or canvas view. |
| **Work map and replay** | Nodes represent authorized teams, bots or work stages. Directed links represent recorded handoffs. Link width shows distinct transferred cases in the selected interval. Node labels show open work and oldest wait at the cursor. | Only after durable handoff and state history exists. Show incomplete coverage explicitly. Skip inferred relationships. |

The 3D toggle keeps the chosen metric, cohort, colors, selected point and exact-value table. Fade unrelated series on selection. No mixing percentages and counts on one scale. The static preview starts in perspective on both desktop and phone. No animation or 3D dependency is required. Keep a fully keyboard-accessible path, labels independent of color and no hover-only controls.

In playback, hold layout stable as the clock moves. Animate only observed transitions. A retry is an attempt, a conversation mention is a speaker event and a handoff needs explicit evidence of transfer. Gaps stay blank. Identify the time of the last complete observation. A historical selection can inspect current status but cannot execute a historical action. A wall display, if requested, uses an authorized aggregate-only audience with no private drill-down.

**Test whether depth earns its place.** Give operators the same queue buildup, short outage and blocked handoff in the table, flat chart and depth view in varied order. Compare correct diagnosis, time to the relevant decision and false causal conclusions. Keep 3D optional. If operators do no better, switch to the flat view by default and defer the work map until the evidence improves.

## 4. What we already have

The first personal version needs a new read, selection rules and a small console surface. It can reuse the decision and execution paths in full. Historical attribution, cross-owner visibility and replay are the substantial new work. A single reuse percentage would hide these differences.

| Area | Reuse from this checkout | Extend or build |
| --- | --- | --- |
| Decisions | [Review roots](../../serv/review_graphql.go), [questions, claims and action lists](../../serv/review_actions.go), [review forms](../../serv/web/src/pages/Reviews.jsx) and [approval confirmation](../../serv/web/src/components/ApprovalCard.jsx) | Select a safe subset of currently actionable items, explain responsibility, rank and focus an exact live review. Preserve current proof, stale-write and recovery behavior. |
| Notices and freshness | [Notifications](../../serv/notifications.go), [Inbox synchronization](../../serv/inbox_sync.go), [console revisions](../../serv/console_events.go) and [browser invalidation](../../serv/web/src/services/console-events.js) | Invalidate Pulse on relevant changes. Schedule a refresh when a claim, expiry or urgency boundary crosses without a write. Inbox sync covers the latest 100 notices and separately counts unseen. Neither determines outstanding decisions. |
| Task progress | [Task states and retention](../../serv/tasks.go), [verification attempts](../../serv/tasks_verify.go) and [task details](../../serv/web/src/pages/MissionControl.jsx) | Count scoped rows across the complete population. A failed check leaves the task open. Closing without a check is valid. The console's latest 100 rows and prunable entries cannot power historical totals. |
| Business outcomes | [Outcome checker and reliability ledger](../../serv/outcomes.go), [metric explanations](../../serv/metric_outcome.go), [Core outcomes](../../core/DATA_OPERATIONS.md#explain-a-metric-and-verify-a-change) | Reuse the expectation and measured result. A miss can already start investigation. Do not start a duplicate turn. The existing personal reliability API groups hit/miss checks by routine, agent and change, without period filtering. Add scoped time windows and coverage. |
| Monitors | [Metric watches](../../serv/metric_watch.go), [standing cases](../../serv/blueprint_revenue.go), [recurring work](../../serv/blueprint_recurring.go) and [running assignments](../../serv/blueprint_running.go) | Reuse configured crossings and recovery checks. Running is owner-scoped and selects open assignments. Add common episode identity, time boundaries, cause and actionable links. A successful breach detection is valid work. |
| Run health and effort | [Runs and caller checks](../../serv/threads.go), [described run storage](../../serv/internal/storeschema/threads.go), [chat checkpoints](../../serv/chat_journal.go) and [usage](../../serv/budgets.go) | Count eligible terminal runs. Persist missing bot, Blueprint, version and work links at execution. Add coverage for other execution paths explicitly. Coordinate pricing with the [proposed accounting work](agent-led-collaboration.md#accounting). |
| Cross-team work | [Blueprint protocols](../../serv/blueprint_protocol.go), [bound tasks](../../serv/goal_task.go) and [permission history](../../serv/permission_history.go) | Reuse explicit transfers and scoped evidence. A protocol exposes a bounded decision. A general organization-wide activity graph and its audience rules are new. |
| Presentation | [Workspace registry](../../serv/web/src/app/workspaces.js), [shared UI](../../serv/web/src/components/ui.jsx), [chart planning and table fallback](../../serv/web/src/pages/AnswerDisplay.jsx) and [document comparison](../../serv/web/src/pages/DocumentHistory.jsx) | Reuse components where the inputs fit. Add linked selections, missing-value treatment, time controls, accessible depth view and eventual playback. Keep Runtime focused on server health. |

Three tempting shortcuts give incorrect results. [ReviewRanking](../../serv/review_ranking.go) orders rows in a saved query after a person chooses a rule. It cannot decide urgency. The [metric edit journal](../../serv/metric_watch_history.go) describes definition changes, while live readings have separate retention. The [cache event reader](../../serv/cache_mutation_events.go) handles provisioned source changes and carries no general record of who waited, handed work off or verified a business effect.

## 5. Measurement contract

Always publish the unit, population, observation window, evidence coverage and last complete timestamp with a figure. Separate a **task**, a recurring **case**, a single **run**, a **check** and a human **decision**. A recurring assignment can stay open while resolving many cases. Never sum these different units into a single productivity score.

| Question | Definition | Guard against |
| --- | --- | --- |
| How much work finished? | Pilot counts currently closed tasks with their latest `closed_at` in the window and `verify_status=verified`. Show other closed tasks separately. With history, count distinct task IDs with a verified close in the selected window. Report reopens and recoveries separately. | Label the pilot as current state. Reopening or deleting can change it. De-duplicate across the requested period, including daily boundaries. Mark the transition to event-based counting. |
| Are cases recovering? | Count distinct case episodes reaching their configured recovery proof. Show new episodes, recovered episodes and those still open at the cutoff. | A monitor tick, reminder, approval or successful write is insufficient. Reconcile opening balance plus openings minus recoveries and other exits against closing balance. |
| Are runs failing? | Failed terminal run IDs divided by done plus failed terminal run IDs, by finish time. Show both numbers. Report active, canceled and uncertain work separately. A resumed run keeps its ID. | Provider attempts and redelivery are different units. A completed answer can still be wrong. Label coverage, for example “recorded thread runs.” |
| Did the work pass? | Report eventual verified closures alongside first-check passes among comparable tasks with a known first result, using a fixed first-check cohort and pinned check definition. For measured changes use hits divided by hits plus misses. | Pending, unchecked and measurement errors remain separate. No observations means unavailable. Keep model evaluation and answer feedback separate from production proof. |
| Where are people needed? | Current distinct actionable decisions plus oldest waiting age. Historical queue size is the count open at each cutoff. Show separately how many tasks have a verified link to a waiting decision. | Notification counts, closed requests and optional interventions must not inflate the queue. A chart of daily queue sizes cannot be summed. |
| How autonomous is the work? | Of verified cases with complete tracking, fraction with no required human decision. Also report distinct required decisions per 100 verified cases in that cohort, and outstanding waits on open cases. Separate mandatory controls from avoidable rework. | Unknown intervention history is excluded and counted. Required approvals are a safeguard. Time waiting is different from minutes of human labor. |
| Is the organization improving? | Compare the most recent valid business reading to its signed-off target, previous comparable period and denominator where applicable. Show change in inputs and task mix alongside it. | Keep target versions, currency, unit, time zone and population consistent. A trend alone gives no causal credit to a bot. |
| What does it cost? | Start with observed calls and tokens where attributed. Later show priced, accounted usage per verified case for matched cohorts, including failed attempts in the numerator. | Expose unpriced and unattributed usage. Avoid projected savings or dollar totals without valid rates and coverage. |

Use [operating context](../../serv/operating_context.go) for zone, week start and calendar. Use half-open windows, UTC storage and local calendar boundaries. Compare week-to-date with the same elapsed local portion of the previous week. Shared reports use one published calendar. Split series at incompatible definition or audience changes. Show gaps explicitly. Zero denominators produce no rate.

**Strengths and weaknesses.** Start with the same assignment and version over time. Compare first-pass verification, eventual recovery, human intervention, median and tail completion time and failure reasons for similar work. Separate source failures, policy stops, review delays, verification misses and unknown causes. Keep low-volume counts visible where authorized. As an initial rule, withhold comparative labels below 20 comparable observations per group. Above that floor still show uncertainty, sample size and substantial changes in case mix. Avoid leaderboards. “Most retries came from one supplier timeout” is more useful than a low score for the inventory bot.

## 6. Implementation boundaries

### Personal pilot without a migration

The [Pulse handler](../../serv/pulse.go) serves a private, read-only brief at `GET /api/v1/accounts/{account}/console/pulse`. It also supports the standard unprefixed route where the account policy permits it. It uses one selected membership and the operating calendar's current week. [Routes](../../serv/routes.go) and the [account path allowlist](../../serv/workspace_http.go) use the existing console authentication. The response is marked private and non-cacheable.

On SQLite, each handler admits up to eight simultaneous home and activity reads to limit connection and schema setup during refresh bursts. Waiting counts toward the four-second request budget. A refresh that times out in the queue returns HTTP 503. Focused reviews and decision results bypass this queue. Each request still reads its own current data and rechecks access before delivery.

The [selector](../../serv/pulse_attention.go) ranks up to 500 questions and 500 approvals. On overflow a separate bounded read reserves space for unconfirmed commits. Pulse labels the result incomplete, omits totals and keeps both the ranked subset and Inbox reachable.

The [lead card](../../serv/web/src/pages/PulseDecision.jsx) explains one decision. A measured proposal can show the original value, projection and target from the saved Core outcome preview. Only the lead gets this extra read. It must match the pending approval, digest, scope and visible metric revision. A standing count rule can reuse the reading already needed to authorize the review. Other decisions can explain the kind of change or how to recover safely. Keep question text, proposed rows, queries and raw previews in Inbox. Neither age nor authorization expiry proves a business deadline.

Open `?view=queue` to fetch up to 15 decisions. Send the returned `next` value as `after` to continue. A changed selection returns the first page with `cursor_changed`. The [focused Inbox](../../serv/web/src/pages/Inbox.jsx) reads `?review=<id>` directly, even beyond the cap, and uses the current version for confirmation. Opening a ready question from Pulse waits for an explicit **Continue in chat**. An uncertain write offers a receipt check. When a review stops being actionable the focused page removes the controls and leaves a return link.

| Response part | Minimum contents |
| --- | --- |
| Snapshot | Server time, reporting window and zone, policy version, earliest recheck boundary and per-source coverage. Omit unavailable private sources the viewer cannot discover. |
| Progress | Measure ID, value, unit, checked and unchecked counts, optional comparable baseline, evidence time and population label. |
| Attention | Lead or absent, count of additional urgent items, other decisions and completeness. Lead carries typed display facts, reason codes, time meaning, action label and a scoped destination reference. |
| More | Stable paged list on request, bound to the same authorized selection and ordering. Rebuild on stale cursor. A detail read always resolves current evidence. |

1. Resolve the account, membership, namespace and authorized source set using [identity and permissions](../IDENTITY.md). Use the established `artifactUserID`, `workAccountID`, `workOwnerScope` and per-domain checks. Keep numeric identifiers as decimal strings. Reject agent callers on the console path.
2. Extract shared narrow selectors from the review paths. Apply the same feature gates, role and action checks, reviewer audience, claims and current work pins. Support only cases whose destination can be opened. If reviews are disabled, leave any native notification-based approval in Inbox and mark the brief's scope accurately. Never use an admin all-owners shortcut.
3. Compute the current task counts using scoped Core aggregates over trusted installation rows after checking task read access. Use [Core operations](../../core/DATA_OPERATIONS.md) and [store helpers](../STORE.md#where-deeporg-uses-core-data-operations). Apply all scope predicates before aggregation. Where eligibility requires per-record checks, batch the proof reads and aggregate only eligible items. Avoid loading transcripts, full approval previews or entire task histories on the brief path.
4. Bound work by query calls, rows and time. Push predicates and ordering down. A cap on raw candidates can hide the earliest deadline. Prove completeness with full eligible coverage or a safe bound on unseen candidates. Otherwise label the result partial, disable exact counts and any “all clear,” and keep the full Inbox reachable. Recheck access and relevant revisions before returning a combined result. Retry a changed snapshot once, then show limited coverage.
5. Extend console invalidation for reviews, tasks, notifications and later runs and watches. Scope the query key to the selected identity, account, namespace, access revision and view. Confirm every relevant transition wakes readers, including approval settlement and recovery. Fill missing revision signals at domain boundaries. Coalesce bursts. Refresh on focus, reconnect and the next server-specified time boundary. Clear on access changes. Never reuse stale private data as a loading placeholder.

Keep notification synchronization with the existing Inbox. Only Inbox combines memberships. No additional database watcher or model call is needed for each open Pulse page. For any new fixed console GraphQL read, change [the generator](../../serv/internal/tools/consolequeries/main.go), pass variables and run `go generate ./serv/webui.go`. Rebuild the embedded console with UI changes.

### Collection contract

Pulse reads work where it settles. [Source discovery](../../serv/pulse_explore.go) registers each kind of record with its access check, revision dependencies and bounded reader. Adding another skill, agent, tool or Blueprint that uses these lifecycles needs no Pulse registration. Keep new producers on the [shared paths](../../AGENTS.md#reporting-work-to-pulse). A genuinely new kind of work needs a durable record and an authorized reader before it can be measured.

The brief advertises available sections. If the member can read tasks or runs, home requests [activity](../../serv/pulse_activity.go) separately at `?view=explore&section=activity`. The decision never waits for the chart. **Explore results** also offers `decisions`, `tasks`, `cases` and `runs` according to access. These populations overlap. Never add their totals together.

The chart covers the last seven calendar dates in the reporting zone through the current time. It counts currently visible closed tasks by latest closure time and retained completed or failed turns by finish time. Stopped turns are excluded. A single Core query groups task closures for all seven dates. The reader rechecks parent access for up to 500 candidate runs without loading prompts or audits. On overflow it omits both run series and flags incomplete coverage. A missing series is different from a measured zero. Reopening work, deleting a thread or losing access can change these counts. They cannot establish historical queue depth or business recovery.

Append `&day=YYYY-MM-DD` to the tasks or runs section for one chart date. The same calendar boundaries and inclusion rules apply. The lists keep their usual size limits and flag truncation. Without a day filter they show the current reporting week with additional open checks and stopped runs as applicable.

| Work | What to preserve at the source | What a person can check |
| --- | --- | --- |
| Decisions | Existing [approval](../../serv/approvals.go), reviewed digest, actor scope, expectation and pinned metric revision. Use the existing outcome sweep, scenario journal and goal receipts. | Up to 50 recent decisions. Open `&result=approval_<id>` for confirmed effects, scheduled observations, target, gap and the exact recovery review or follow-up. A failed check leaves the business result unknown. |
| Tasks | Existing task ID, definition pin, closure and verification trail. | Up to 500 current-week closures and outstanding checks or failed attempts. An unverified closure stays separate. Follow the link to the task. |
| Cases | The [standing workflow registry and report assignments](../../serv/blueprint_standing_history.go), monitor start, pin and case key. Store the case binding when a monitor confirms recovery. | Up to 20 retained episodes per active monitor. Report assignments use one bounded page. A later breach cannot replace an earlier result. Older closures without a binding remain unlinked. |
| Agent runs | Settle one persistent thread run per turn. Keep paired result and evidence entries with a unique delegation index in the lead reply. [Response.DelegationCounts](../../agent/activity.go) reduces these to counts in the existing private run audit. | Up to 50 settled turns this reporting week, including stopped runs. The [run reader](../../serv/thread_activity.go) checks current owner, label and parent access. A completed answer may still have a worker error. Open the chat to see the work. |

Worker requests count logical assignments within a run. A conversation with one worker can have multiple requests. Intermediate exchanges, retries, tool events, worker processes and checkpoint replays do not create more results. A new worker protocol should supply one final status per logical request at the shared boundary and keep the replay tests passing. No worker needs to know about Pulse. The summary contains no conversation text, data rows, capability names or trace IDs. Missing, disabled, protected or no-longer-authorized audit evidence contributes no worker breakdown. Unthreaded calls have no persistent turn to count here. A completed run cannot establish correctness or recovery.

The [decision reader](../../serv/pulse_result.go) uses the latest authorized records. `&investigate=1` explicitly requests the current saved-metric explanation, including up to five contributors. Keep that observation separate from the recorded check. Loading a result never ticks a monitor, retries a write, starts another agent or sends a notification. When a repair is waiting, show the actionable replacement once. Keep the original partial effect visible in its history.

### Approval waiting history

Use [`insertApproval` or `approvalInsert`](../../serv/approval_wait.go) for every proposal, including inserts inside a Core change set. The same private row holds the proposing turn's bot or the Blueprint's assigned bot and its known definition ID and revision. Capture the assignment at creation. A later change to a thread, bot or published definition must leave the original attribution intact. An explicitly linked replacement inherits that attribution and opens its own interval. Leave missing bindings empty.

Human review requests get one interval in UTC microseconds, inclusive of `wait_from_us` and exclusive of `wait_until_us`. Initially it ends at the earlier of proposal and lease expiry, even if cleanup never runs. The first guarded transition out of pending can shorten it in the same write. `wait_end` describes the scheduled or recorded boundary. Later execution, reconciliation and retries can change `decided_at` without moving that boundary. The result view shows the recorded wait separately from execution and verification.

Core's private temporal policy supports [scoped, grouped `.AsOf(cutoff)` reads](../../serv/approval_wait_test.go). Count the approvals open at a cutoff without filtering on today's status. This measures pending requests, even if access or eligibility changed during the wait. The live brief still checks current eligibility. A bot ID never grants access. Apply current account, owner, namespace and evidence permissions before reporting any historical totals.

Automatic writes and rows from older writers use the empty interval `[0, 0)`. Never infer a wait from the last settlement timestamp. Comparisons by bot need verified coverage across upgrades and retention, including unknown attribution. The seven-day home chart continues to show task and run activity.

### History needed for comparisons

Current rows can answer what is open now. The default task trail is pruned on append at 500 entries or 168 hours, [usage](../../serv/budgets.go) has a 48-hour retention window, numeric watch history is bounded to 48 points and standing monitors keep the latest 20 outcomes. A run can be deleted with its thread. Never reconstruct missing weeks from surviving records.

For each desired measure, first test whether the authoritative domain already provides complete history. Only fill proven gaps. Start with task verification, decision transitions and run settlement. Add case recovery and handoffs separately.

- **Capture.** Keep a compact private fact with account, immutable owner grant, applicable namespace and audience binding, object kind and ID, producer revision or attempt ID, transition, event and recorded times, explicit parent links, reason code, and any proven bot, Blueprint and skill versions. Keep raw text, row contents and model inputs out. Leave absent attribution unknown. One speech turn can involve several contributors. Give a case a single accountable assignment and record assists separately.
- **Commit.** Use the existing domain transaction to append a unique transition or a durable publication record. Key it by source identity, effect and stable transition or attempt, never a timestamp alone. A replay contributes once. A reopened task starts a new episode. An external effect uses its existing receipt and reconciliation path. Incomplete outcomes stay unknown. Roll back local facts with the source change and publish only after commit.
- **Read and reconcile.** Start with indexed bounded facts and Core aggregates. Add daily summaries only after profiling. Maintain coverage markers, opening queue balances and watermarks per scope. Reprocess late corrections and out-of-order transitions against affected buckets. Compare replayed state with authorized current rows. Never sum daily distinct counts across a week. Recompute from the period's keys or use an exact distinct projection.
- **Retention.** Backfill only facts supported by stable IDs and trustworthy event times. Display “Tracking since …” and suppress unavailable comparisons. Apply source deletion, revocation and retention rules to facts, summaries, cached charts and drill-downs. A summary must remain reconstructible under current access or be withheld. Choose retention and allowed shared dimensions before enabling collection.
- **Storage.** Use the [installation schema builder](../../serv/internal/storeschema/schema.go), additive migrations, generated typed columns, guarded Core writes, and [upgrade and recovery checks](../STORE.md#reproducing-migration-recovery-checks) across SQLite, PostgreSQL, MySQL and MariaDB. Use [Core mutation events](../../core/DATA_FEATURES.md#consuming-change-events) only for provisioned sources with proven coverage. A revision hint is a refresh signal, never evidence of every transition.

### Audiences and the agent

| Scope | What can appear | Limit |
| --- | --- | --- |
| My work | Current member's tasks, delegated work they own, and authorized questions assigned to them or their active review group | Team review rights do not grant access to another person's task or chat. |
| Team | Approved aggregate measures for a defined shared workflow and its authorized reviewers | Require an explicit audience and measure. Sharing a Blueprint definition leaves private assignments private. |
| Organization | Published account-wide operational measures and authorized business metrics | Introduce separately reviewed aggregate rights. Account or installation administration alone supplies no general private work access. |

Start shared reporting with fixed, approved populations and coarse time buckets. Restrict filters, suppress small groups and complementary totals that would reveal a hidden group by subtraction, and control comparisons across membership changes. Withhold sensitive measures until the policy has been tested against repeated queries. Authorize every drill-down independently. Aggregate-only viewers get no hidden names, destinations or record counts from a private subset. Do not build organization totals by impersonating members.

For **Ask my bot**, reuse the [private primary bot path](../THREAD-TASKS.md) and current worker catalog first. Resolve the selected period and evidence again under the caller. If a metric explanation is available, use its authorized contributors and report limits. For missing aggregate discovery, follow the [permission history pattern](../../serv/permission_history.go) with a narrowly authorized read-only view. Keep review queues, private payloads and transcripts out of that catalog. No new public MCP tools. Recheck access before injecting prior context, emitting the answer, accepting a follow-up or sharing any result. A proposed action still goes through the original approval flow. No live model is required for the brief.

## 7. Delivery plan and release gates

| Increment | What to deliver | Pass before expanding |
| --- | --- | --- |
| 0 · Prove selection | Run the [attention cases](pulse-attention.md#acceptance-cases) against a pure selector with a fixed clock. Compare with newest-first and earliest-expiry-first. Use the dispatch fixture and two members with different roles. | No hidden evidence, expired actions or missed urgent cases in the fixture suite. Demonstrate a quiet day, competing deadlines and one already resolved case. |
| 1 · My Pulse | One verified progress line, ranked live reviews, explanation, overflow and exact Inbox focus with safe return. Add the minimal scoped read and refresh behavior. | Complete the dispatch review from Pulse. A second tab deciding first cannot cause a duplicate write. Disabled sources, a queue over 100, access loss and clock-only expiry behave correctly. No new store or inference dependency. |
| 2 · Follow the result | Link supported task checks, measured approvals and standing cases. Add the current-state Explore table and reason inspector. Offer private investigation for supported metrics. | Trace approval → execution → verification → business recovery. Separately exercise miss, check error and partial effect. Counts reconcile with source records. No duplicate follow-up. |
| 3 · Compare over time | Capture missing facts, then add the flat historical chart, work-type comparisons, waits, first-pass results and a coverage display. | Replays, retries, DST, late corrections, deletion, reopens and gaps yield exact results or explicit unavailability. Test real query plans on large histories and multiple replicas. |
| 4 · Shared operations | Pilot one explicitly published team measure. Extend to a selected account only after the audience policy passes. | A manager can identify a bottleneck without learning any inaccessible work. Revoke and re-enroll during a live view. Check secondary disclosure through filtering, summaries and chat. |
| 5 · Optional depth | Build 3D trends from the same results. Prototype the work map only for workflows with proven handoffs. | Flat and 3D totals match. Usability trials show a benefit on a real diagnostic task. Keep a table and the complete decision flow accessible without graphics. |

**Implementation boundary.** Turning off Pulse leaves Inbox and autonomous work unchanged. Defer configuration editors, model ranking, proactive delivery, an organization-wide history store and live topology until their respective gates.

### How to judge the pilot

- Compare today's Inbox with Pulse on matched synthetic work. Ask people to identify what needs them, explain why, find the next decision and handle a changed request. Include a session where the correct choice is to leave everything alone.
- Track correct first choices, missed urgent items, unnecessary visits, duplicate prompts, time to the right review and time to verified resolution. Track the remaining queue and missed targets alongside reductions in human interventions. Use aggregate measurements and consented pilot feedback. Do not optimize for approval rate.
- Proposed performance targets for a pilot account are a warm brief under 500 ms at p95 and a visible update within 5 seconds of a healthy committed change. Measure with 100 simultaneous readers, large queues and repeated reconnects. Record cold reads, query count, data volume and lag separately. The SQLite test below measures the handler for one member. Production networks, mixed audiences, watch checks and replication lag require separate measurements.
- Run service and console regression tests plus [responsive and accessibility checks](../DESIGN-SYSTEM.md#check-a-change). Include offline behavior, keyboard-only decisions, reduced motion, small screens and read-only users. For any live agent trial use the repository's Luna configuration and verify the provider and model.

### Repeat the personal pilot checks

Run from the repository root. The optional burst test uses a temporary SQLite database, 105 pending approvals and 105 verified closures. Each simulated visit loads the brief and chart. The test checks contents, response size and Core calls for both reads, and reports latency separately from correctness.

```sh
go test ./serv ./core/featurecap -count=1
go test -race ./agent ./serv -run '^Test(Pulse|ApprovalWait|BlueprintRecordPolicy|LeadAnswersAroundAFailedQuestion|ThreadExecutionAudit|ReviewedApprovalReceiptRecovery|ConsoleStreamScopedHints|ConsoleMembershipReplacement)' -count=1
GJ_PULSE_SCALE=1 go test ./serv -run '^TestPulseConcurrentReaders$' -count=3 -v
npm --prefix serv/web test
npm --prefix serv/web run build
```

The [service cases](../../serv/pulse_test.go) cover competing deadlines, repeated evidence, membership replacement, claims, task changes, clock-only transitions and dispatch approval. The [outcome tests](../../serv/pulse_result_test.go) follow metric checks, scenario recovery and recurring dispatch cases. The [run tests](../../serv/pulse_runs_test.go) cover conflicting worker and lead results, terminal retries, missing evidence and access changes. The [console cases](../../serv/web/src/pages/Pulse.test.jsx) exercise exact focus, investigation, page return, partial results and removal of stale controls.

### Choices to revisit with evidence

1. Does opening Pulse shorten the time to a decision while keeping chat easy to reach?
2. Which workflows have trustworthy deadlines, explicit owners and meaningful business targets? Start with one. A deadline-free workflow should still produce a useful brief.
3. Which aggregate audiences, retention windows and privacy limits can an account explicitly authorize? Settle this before shared history collection.
4. Does a spatial view help people diagnose handoffs faster? Let the same evidence drive both modes and use observed task performance to decide.
