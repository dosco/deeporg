# Continuous conversation with people and bots

**Proposed design and delivery plan for DeepORG** · [Human experience](#the-human-experience) · [Delivery](#how-one-send-works) · [Scale](#capacity-and-cost) · [Rollout](#delivery-plan) · [Baseline](#local-baseline)

**People should be able to send, correct, read and leave at any time.** The service acknowledges a message when it has saved the message and any requests it accepted. Each bot can finish later. A person can come back on another device and see what happened.

Three things have different lifetimes.

| Thing | What the person sees | What the service guarantees |
| --- | --- | --- |
| Message | A line in the conversation with a speaker, time and optional reply | One position in the thread, even if the sender retries |
| Request to a bot | A small status beside the question, then a linked answer or an explanation | Independent work with a deadline, cancellation and a durable outcome |
| Task or decision | A link to the current work, the responsible person and the next permitted action | The existing task, review and approval rules govern what can happen after people leave |

Start with shared discussions, explicit read-only requests and a fast composer. Bring the same interaction to private Home through a separate migration. Keep the [collaboration design](agent-led-collaboration.md) for delegated work, budgets and consent. This proposal defines how people talk while that work is happening.

**First pilot.** Two people and two bots should finish the [shipment scenario](#a-shipment-is-about-to-leave) even if the first sender disconnects. Before inviting a team, demonstrate that case on a phone and desktop, interrupt the worker, then repeat with one person's access removed. Every accepted request must have an outcome. No private result may escape. Keep the existing room limit until the [load tests](#capacity-and-cost) pass.

The [original baseline](#local-baseline) showed two risks. Disconnecting the sender could lose a reply, and refreshing a page of checked answers could repeatedly spend over 100 ms on the server. The pilot separates request execution from the sender's connection. Measure the cost of checking answers again before increasing automated traffic.

## Implementation checkpoint

The shared conversation pilot is available from **Conversations** in account-scoped consoles with persistent thread sharing. It uses the existing installation store and creates separate shared discussions. People can post, address up to two published bots, read replies, and stop or correct their own pending requests. Accepted bot requests persist as installation rows. Workers claim and settle them independently of the browser. The pilot runs explicit, read-only questions through the scoped data agent and checks audited reads before publishing a result.

The console sends optimistically, preserves drafts while switching between conversations on the page and reads incremental updates from an authorized cursor. It rechecks loaded bot replies on refresh. The account API exposes the feed at the thread's `/messages` and `/events` endpoints. The same `/messages` POST accepts a reference to a request being corrected. The pilot uses the installation database for worker claims and recovery with up to four local workers per consumer, a short request deadline and a room limit of 48 people including the creator.

**Bot participation is explicit.** In People and bots, add your primary bot or an eligible specialist. A bot answers direct requests and can deliver an explicitly linked published count. See [Bots, threads and tasks](../THREAD-TASKS.md) for the current implementation and its limits.

**Shared and private replies are automatic.** [Conversation membership, bot access and data access](../IDENTITY.md#who-sees-what-in-a-conversation) are separate checks. A shared run uses the common visible catalog and checks the compiled reads for every participant before dispatch with `core.WithSharedReadAudience`. The service checks the execution audit before publication and again on access. The pilot supports ordinary database reads whose row scope can be verified for the account or the whole table. Unsupported policies, opaque views, service identities and external tools cannot supply an answer here.

When access labels differ, a second run can use the asker's own data access. Each run has its own model context, catalog, queries and audit. If someone cannot use the bot, only the private run is eligible. A private answer can repeat some shared facts. The service suppresses duplicate text and redundant answers whose reads everyone could access. It never turns private text into a shared post. Cancellation, a changed audience or an expired claim can prevent both writes.

The console loads **Only visible to you** through a separate `GET /{id}/private?request=…` for up to 80 requests. This endpoint checks the requesting membership, join generation, bot version and recorded reads. **Continue privately** opens the history for one request and posts the question and expected revision to the same path. Up to 12 follow-ups stay in the private record. The model receives the original exchange and the two most recent follow-ups. Every read still requires access to all dependencies. The private conversation never advances the shared timeline, and its Inbox notice contains no answer text.

**Who can see this?** checks current readers on demand with `GET /{id}/visibility?message=…`. People who joined later cannot see earlier posts. Bot answers also require current bot and data access. [Live documents](../DOCUMENTS.md#sharing-and-collaboration) use the same [access checks](../../serv/collaboration_access.go) and explain access from the section menu. A private answer never requires sending an audience query to the shared conversation.

Run the [collaboration trial](../../serv/collaboration_scale_test.go) with `GJ_COLLAB_SCALE=1 go test -count=3 -v -run '^TestCollaborationScale$' ./serv`. It uses 48 memberships including the owner on one SQLite connection. There are 47 open document streams, 24 concurrent human edits and messages, two scripted document drafts and a claimed thread bot with an audited read. It checks revision and sequence continuity, revocation during saves, rejoining and reconnects. Use `GJ_COLLAB_LIVE=1 go test -count=1 -v -run '^TestLiveConversationSplitReply$' ./serv` with Luna credentials to exercise mixed access with a live bot.

Larger deployments still need load qualification and a multi-user trial. Reload-safe drafts, private Home migration, automatic bot participation, bot-to-bot handoffs and further notification and catch-up improvements are subsequent milestones.

## The human experience

### A shipment is about to leave

The following is an acceptance scenario with invented data. Jo and Sam are in **Acme dispatch** with two approved specialists. Both can read the packing and hold statuses.

| Time | What happens | What the interface does |
| --- | --- | --- |
| 09:41:00 | Jo sends “@Warehouse Is order 701 packed?” | The question appears immediately. The caret stays in the empty composer. A quiet status appears on the question if the check takes a moment. |
| 09:41:01 | Jo sends “@Finance Is there a shipping hold on 701?” | Both requests are now visible. Jo can ask the same bot something else too. |
| 09:41:03 | Sam writes “Truck is here.” Jo replies “Give me two minutes.” | Both messages appear immediately. The two existing checks keep running. |
| 09:41:04 | Finance answers “No hold recorded for 701.” | The answer arrives at the bottom with a short quote of the question and a link to it. The quote names Jo. The other request keeps running. |
| 09:41:06 | Sam spots the wrong number. Jo chooses **Correct request** on the Warehouse question and writes “Use order 710 instead.” | Everyone sees the correction. The original Warehouse request says “Replaced”. Finance's answer still says 701. Jo must ask Finance separately about 710. |
| 09:41:07 | Jo closes the laptop. Warehouse finishes the old request. | The old result cannot post over the correction. The replacement continues. Sam can see its state. |
| 09:41:11 | Warehouse replies “710 is packed.” | Sam sees one answer linked to the correction. Jo returns on a phone directly to the first unread message and can jump to the answer. No shipment was authorized. |

If the first answer won the race with the correction, keep it in chronological order, visibly link it to the later correction and offer a fresh check. Never silently change the question an answer appears to address.

### Reading and writing

- **A familiar conversation.** Use the existing sidebar with recent discussions, pinned items, drafts, unread dots and separate mention counts. Keep Home visibly private. A shared header shows the title, people, bots and whether bots may join on their own. Put roster, consent and automation settings in a sheet. Keep model details and execution traces in authorized details.
- **A quiet timeline.** Group consecutive messages from one speaker with a name and time. Clearly label bot speakers and distinguish scheduled updates. Show an answer and its source time first. Expand long tables and evidence on demand. A running request gets one small status in place, never a growing sequence of tool messages. Collapse several active checks into “2 bots working” with a way to jump to each.
- **One composer.** Type `@` to pick people and eligible bots by name, with keyboard, touch and an accessible picker. A person mention notifies. A bot chip says “Ask Warehouse” and shows what it will receive. Quoted, pasted and code text cannot start work. A normal message in a shared thread addresses people. A reply to a bot offers **Ask again** explicitly. Home shows its default bot by the input.
- **Follow a question.** Reply to any visible message. Show a short authorized excerpt, author and jump action. Open a focused view of that exchange with its replies, while keeping one chronological transcript. Load an off-page parent by ID, highlight it, then restore the exact previous position. If access changed, omit the excerpt and offer no revealing link. Human replies remain ordinary messages.
- **Read at your pace.** Follow the bottom only while already there. Preserve the first visible row and pixel offset as history loads, content grows or new messages arrive. Keep the composer mounted. Show “7 new messages · 2 mentions” when behind. Jump to first unread, next mention or latest. A separate catch-up view lists replies to me, open decisions and changed tasks with links. Start with deterministic, authorized items. A summary can come later.
- **Spend attention carefully.** Default to Inbox for direct mentions, requested answers when away, and decisions that need the person. Coalesce by request, suppress repeats already read and offer follow, mute and quiet hours. Keep required approvals discoverable in Inbox. Reactions never approve work. Prioritize reliable replies and unread state ahead of reactions and ephemeral typing indicators.
- **Respect hands and eyes.** On phones the composer stays above the keyboard. Thread details open full width and Back restores the draft and reading position. Enter sends on desktop, Shift+Enter adds a line, IME composition never sends. Provide a visible send button. Never steal focus for a reply. Announce new arrivals once, summarize bursts for screen readers and respect reduced motion. Follow [console controls and layout](../DESIGN-SYSTEM.md).

### What the bot understands

| Interaction | Context and effect |
| --- | --- |
| Direct question | By default send just the addressed message and approved instructions. Show “Warehouse will see this question”. Later allow selecting a visible exchange, with a preview of exactly what will travel. |
| Follow-up | **Ask again** proposes the prior question and eligible answer plus the new text. Validate each item at use. If a dependency is unavailable, ask for a self-contained question. Never silently add the room history. |
| Correction | Only the requester can replace their read request. Show the exact inputs, create a visible follow-up and supersede that request atomically. A teammate can reply or make an independent request under their own identity. |
| Stop | Stop just that request. A committed answer stays visible. Stopping an answer does not undo a write, withdraw a task or pause every bot in the room. Keep those controls distinct. |
| Automatic participation | Off by default. Show the sponsor, approved scope and pause control. In an opted-in room, consider one recent human burst, stay quiet unless useful and suppress a stale opportunity. Never treat bot output, typing, reactions or a retry as a fresh invitation. |
| Private work | **Ask privately** opens Home with an explicit, reviewable selection. Check access to dependencies there too. Returning an answer to the room requires a separate authorized release. Never copy private history into a group. |

An instruction such as “yes” in a busy room is ambiguous. A bot can link to an existing review or propose a task. Only the designated person on the exact review can authorize an effect. If two bots disagree, display both sources and check times. Recheck the current business row and route conflict to its owner before acting.

### When several bots could help

Direct requests take priority. A person may address two bots on one post and see two independent outcomes. A personal notification never asks a bot to intervene. An unaddressed message starts no work by default.

In a room that explicitly opts into automatic participation, retain the existing consent, sponsorship, usage checks and short debounce. Group eligible human messages by active exchange. Skip an exchange with an open explicit request for the same work. Check current assignments first. If there is no clear match, let the configured Ax selector consider a bounded shortlist once. Ambiguity, a stale opportunity or an unavailable selector means silence. A busy room cannot multiply one message by every installed bot.

Let at most one bot volunteer per opportunity. Record a unique claim against thread, audience, exchange and input cutoff. Apply a room cooldown and a sponsor budget. Show **Why did this bot reply?** with a short policy explanation and **Pause automatic replies**. Keep “I'll check” progress out of the transcript. Group repeated task updates under their task and notify people only on a meaningful change or required decision.

## Starting point

There are two code paths to account for. Recheck them at integration time.

- In the working checkout based on `10a3a527e`, [Home](../../serv/web/src/pages/AgentChat.jsx) disables input during a run. [Private threads](../../serv/threads.go) have one active writer. [Share links](../../serv/web/src/pages/SharedThread.jsx) expose reviewed, read-only excerpts. [Sharing](../../serv/thread_shares.go) and [disclosure](../../serv/thread_disclosure.go) rely on alternating question and answer positions.
- The preserved working tree based on `89e050b59` contains additional **uncommitted** collaboration code. The base commit alone does not contain it. Look for `docs/THREAD-TASKS.md`, `serv/conversations.go`, `serv/conversation_bot.go`, `serv/conversation_decision.go` and `serv/web/src/pages/Conversations.jsx`. It already supports ordered concurrent posts, client IDs, join cutoffs, checked late replies, bot rosters and shared paging. Its HTTP handler still waits for direct bot runs. Its composer blocks the next human send during a normal POST and refresh, and permits one pending bot ask per mounted composer.
- Local handler probes allowed two people to post during an explicit check. Cancelling the request left the question saved with no answer. Retrying the same key returned a duplicate with no new run. UI probes reproduced draft loss on history navigation and failed refresh, and a parent jump that looked for an HTML `id` on a row exposing `data-message-id`.

**Adopt the shared append behavior and the private recovery guarantees together.** Keep their storage and authorization adapters separate at first. A common timeline does not require a bulk transcript migration.

## How one send works

```mermaid
sequenceDiagram
    participant Jo as Jo's console
    participant API as Thread service
    participant DB as Installation store
    participant Sam as Sam's console
    participant Bot as Worker
    Jo->>Jo: Show pending row and clear draft
    Jo->>API: Post with client ID and audience version
    API->>DB: Commit message, request, delivery references and revision
    API-->>Jo: Return message ID, sequence and request ID
    API-->>Sam: Signal a change
    Sam->>API: Read authorized changes since cursor
    Bot->>DB: Claim request under a lease
    par Conversation continues
        Sam->>API: Post another message
        API->>DB: Append and commit
    and Bot works independently
        Bot->>Bot: Rebuild caller access and run a checked read
    end
    Bot->>DB: Recheck and commit linked reply or withheld outcome
    API-->>Sam: Signal a change
    Jo->>API: Reopen with last applied cursor
    API-->>Jo: Return authorized messages and request states
```

The diagram shows one possible order. A change can reach the sender before the POST response. A lost signal cannot lose a message.

### Service contract

Extend the account-scoped `/api/v1/accounts/{account_id}/agent/threads` surface in the collaboration work. Advertise support through bootstrap. Treat these operations as proposed. Preserve the older share and private run routes.

| Operation | Contract |
| --- | --- |
| `POST /{id}/messages` | Accept client ID, expected audience version, text, typed mentions, optional parent and selected context IDs. Return a committed message and stable request handles. No wait for a model, Redis or notification delivery. |
| `GET /{id}/messages` | Latest page, exclusive `before` or `after` a sequence, or a window `around` an authorized message ID. Include a stable page boundary, continuation and view token. Return each message's current safe projection. |
| `GET /{id}/changes?cursor=…` | A bounded batch of committed appends, changed request states, replacements or invalidations. Return a next cursor and more/reset flag. Authorize the whole batch again before returning it. |
| `POST /{id}/requests/{request}/…` | Stop, replace or retry a specific request using its expected version and a new idempotency key for the command. Report the winning state on a race where the caller is still allowed to know it. |
| `POST /{id}/seen` | Advance only the caller's read position for the current join generation through a visible sequence. Keep a private “mark unread” bookmark separate from the monotonic cursor. |

For example, Jo sends one message to a person and a bot. The following payloads omit HTTP headers and use illustrative IDs.

```json
{
  "client_id": "jo-74c1", "audience_version": "a7",
  "content": "Sam, can you wait? Is order 701 packed?",
  "notify_members": ["81"], "ask_bots": ["warehouse"]
}
```

```json
{
  "message": {"id": "m104", "seq": "104", "client_id": "jo-74c1"},
  "requests": [{"id": "r37", "version": "1", "bot_id": "warehouse", "state": "queued"}]
}
```

Resolve the speaker, owner, namespace, join generation and authority on the server. Serialize numeric IDs and new large counters as decimal strings. Only the sender receives the correlation key on reads. Reject invalid targets before committing anything. Offer **Send without asking bots** on a confirmed rejection so the person explicitly chooses the fallback. A budget failure after acceptance leaves a visible request outcome. Ordinary sends never call a model.

Return 201 after a new commit and 200 on an authorized replay. Return a generic 404 when access is unavailable, 409 for an audience or command conflict and 429 with a retry delay for a known capacity rejection. On a timeout or uncertain commit, repeat the identical POST with the same key. A rejection never grants permission to retarget the send.

### Transaction and ordering

1. Resolve account, immutable membership, thread, current audience, linked object and bot eligibility. Validate the parent and each supplied context ID in that thread. Reject cross-thread, future, hidden or retired references. Limit message bytes, context, mentions and requested bots separately.
2. In a short installation transaction recheck the actor and current authorization versions. Look up the send key scoped by account, namespace, thread, membership, join generation and client ID. Compare a canonical digest including text, targets, context, reply and expected audience. For an identical prior commit return the same currently authorized handles. No repeat delivery. Reject altered input. A changed audience cannot turn a retry into a new send.
3. For a fresh key, conditionally advance the thread head against its current sequence and audience version. Insert the post, send receipt, one pending request per addressed bot and any required notification intents. Advance a durable change revision in the same transaction. If any step fails roll back everything. On ordinary contention retry the whole transaction with a fresh head, bounded jitter and the same key. Return a retryable failure on exhaustion. A new audience needs human review.
4. Commit before acknowledging. Signal the local revision hub and enqueue work after commit. Process death between any of those operations is recoverable from the store. A fast path may wake a worker immediately. A background sweep finds every due request and undelivered intent.
5. On completion, fence the attempt, recheck authority and release evidence, then append the answer at the **current** head, attach its parent and atomically settle the request, revision and delivery intents. A competing human append only retries publication. Keep the computed result and evidence private during that retry. Never rerun a model merely to acquire a sequence number.

Use a fixed lock order for all writers including correction, membership change and settlement. Acquire the relevant access guards, thread, then request records in stable ID order. Use bounded conditional writes, recheck pinned versions at commit and keep model, external source and network calls outside the transaction. Test lock ordering against existing permission edits.

### Minimal durable data

| Record | Reuse or add | Key and retention |
| --- | --- | --- |
| Thread and participant | Extend the shared head, membership and access version. Keep a fresh join generation even when nobody posted between removal and rejoin. | Unique active participant per thread. Index by current membership for the sidebar. Separate last read from last delivered. |
| Message and send receipt | Extend shared posts with explicit speaker, parent, target references and request link. Keep keys for idempotent replay. | Unique thread/sequence, scoped send key and bot request/contribution. Keep deduplication evidence beyond the retry window. Reject expired keys rather than resurrecting deleted content. |
| Bot request | Private record for trigger, requester, bot and revision, scope fingerprints, input IDs and cutoff, audience and object versions, state, version, deadline, lease, attempts, result and replacement references. | Unique trigger plus bot plus generation. Index pending time, expired lease and parent. Public status is a filtered projection. |
| Delivery | Request rows are their own pending work. Add durable intents only for independent effects such as Inbox mentions. | Unique event, destination and recipient grant. Use existing [notification deduplication](../../serv/notifications.go). Recheck on delivery and open. |
| Thread changes | Small ordered references for appends, request transitions and invalidations. Keep content and evidence in their owning rows. | Unique thread/revision. One revision can describe several changes. Bound retention and reset stale cursors. Coalesce ephemeral progress separately. |

Use the [installation store conventions](../STORE.md) and [Core operations](../../core/DATA_OPERATIONS.md). Use fluent schema definitions, additive `migrateStore` steps, generated columns, scoped `gql` operations, guarded writes and one service transaction with `withStoreTx`. A business-source mutation event or a Core receipt alone cannot reproduce this authorized, multi-record send response. Keep private control rows out of discovery. No new public Core API or public MCP tool is needed.

### Bot execution and recovery

**State per addressed request** · `queued → running → answered | withheld | failed | cancelled | replaced | expired`. A retryable, known-safe interruption returns to queued with a due time. An ambiguous external effect enters reconciliation. Finishing the HTTP request is never a state transition.

- Use [task dispatch](../../serv/task_dispatch.go) and the [background sweeps](../../serv/background_tasks.go). Add a versioned work kind carrying only kind, ID and version. With Redis or Valkey use `Reconcile` and a reserved worker lane. Without a queue, run the same bounded claim and sweep from the service lifecycle. Respect producer-only replicas. A queue outage leaves accepted work visible and eligible for repair. Never rely on a detached request goroutine.
- Claim a due version once with a renewable lease and a fresh attempt token. Require the same token, request version and unexpired claim for checkpoints and settlement. A takeover fences the previous worker. Reuse the [journal](../../serv/chat_journal.go) and [recovery](../../serv/chat_resume.go) mechanisms where appropriate. Extract claim/checkpoint logic from private start and finish code that also writes paired messages and claims the entire thread.
- Stop and replace compete with publication on the same version. A successful replacement commits the correction, new request and old terminal state together. A winning completion returns the published answer and offers a new linked question. Do not charge a new run automatically. Operators can pause automatic participation independently.
- Delivery can repeat. Enforce **one visible answer per logical request**. A provider may still bill twice after an uncertain network failure. Reserve and record each attempt, bound cost and retries, record unknown outcomes and show a useful retry state. **Retry delivery** reuses the original key. **Ask again** starts new work. Only retry a confirmed-safe operation within policy. Use existing [reviewed actions](../../serv/approvals.go), [write receipts](../../serv/chat_receipt.go) and task verification for business effects. Never replay a possibly committed write from chat text.
- Keep a task's execution and the delivery of its result separate. A denied destination cannot undo a verified action or trigger it again. Bot-to-bot handoffs use explicit task links, a pinned outcome, depth and cost limits, a deadline and one completion wake. A posted reply cannot start a recursive chain.

## Live timeline and recovery

### Two positions, one view

A **message sequence** orders immutable posts. A **change cursor** also covers things that can happen without a new post, including a failed check, withdrawal, cancellation or status change on an old question. A reader's seen position is separate from both. Never mark a room read just because a page or signal arrived.

1. Follow the existing [console stream](../../serv/console_events.go) and [revision hub](../../serv/revision_hub.go). Subscribe before taking the initial snapshot or catch up from its cursor on stream readiness. Return a consistent window, a cursor and a scoped view version. Bind cursors to account, namespace, membership, join generation, thread and access scope. Treat a cursor as a position only.
2. Use one coalesced revision per changed room, written in the commit. Wake interested replicas after commit. Signal only authorized watchers with an opaque indication that their view changed. Keep the signal free of message text, partial answers, sensitive IDs and tool output. A sidebar follows a bounded authorized list of heads and unread state using the [Inbox synchronization pattern](../../serv/inbox_sync.go). Include a separate personal signal for invites, removal and seen changes. Reconcile inactive rooms on focus and periodically. Never subscribe a tab to every historical thread.
3. One fetch at a time per active room. On a signal, fetch changes after the last applied cursor. If another arrives during the fetch set one pending refresh. Apply a batch atomically in order, deduplicate by stable ID and version, then advance the cursor. Page through a fixed upper bound before catching newer commits. A POST acknowledgement can replace a pending row but cannot advance over an unseen gap. Drop stale responses from an old scope or view.
4. Reconcile on reconnect, foreground, missed heartbeat and bounded periodic checks. Reuse the hub's batched revision reads across replicas. If a stream is blocked, poll only visible rooms with jitter and backoff. Bound queued notifications to one wake per scope. A slow client resynchronizes from the store. On expired cursor, unexpected gap, grant change or uncertain projection, discard the affected view and re-read around the authorized anchor. Never assume that receiving the latest 50 covered a longer gap.
5. Use `SyncQuery` for keyed bounded projections such as the sidebar. A live list can skip intermediate commits. Use the ordered thread changes for catch-up and durable work records for jobs. Keep HTTP sends and server-sent events. Revisit the transport only if measured latency, connection counts or typing traffic warrant it.

### Client behavior

- Extract one timeline, composer, reply navigator and request status component from the chat pages. Keep authorized private and shared loaders separate. Use an identity-scoped store above route components for message IDs, ordered windows, per-request versions, drafts, local sends and scroll anchors. Keep the current draft independent of fetch or mutation state. Reuse [MessageScroller](../../serv/web/src/components/ui/message-scroller.jsx), its row identifiers and the existing control library.
- On submit freeze the payload with a random client ID, insert a local pending row and clear the input in the same render. Preserve send order from a single composer by draining its queue in order of **message acknowledgements**. A bot's completion never gates it. Bound the queue. Pause on an ambiguous send, retry with the same ID, or let the sender explicitly discard or resolve it before releasing dependent messages. Keep typing available throughout.
- Match both the server echo and the acknowledgement to that local ID. Keep one stable render key and replace temporary ordering with server sequence without moving the reader. Distinguish “Sending”, “Waiting for connection”, “Sent”, “Couldn’t send” and the bot's own state. If someone edits a failed send, reconcile the original before allocating a new key.
- Keep drafts and uncertain sends in memory through room switches, slow refreshes and transient disconnects. Offer short-lived, owner-only server drafts for reload recovery where enabled, separately from message search, models and analytics. Version drafts per device and thread. Clear only the exact draft revision sent, so a late acknowledgement cannot erase new text. Never place plaintext business drafts in browser local storage. Warn before leaving with unsynced work. Closing an offline tab before sync can lose a draft. Require explicit review after audience changes. Clear sensitive state on sign-out, account switch, retired membership or confirmed denial. Never silently send after an access reset.
- Track the seen position through the last contiguous visible range while focused. A jump over unseen posts offers **Mark read** explicitly. Keep unread markers stable while paging. Bound DOM rows and cached pages, retain the current anchor, handle very tall answers and avoid unmounting focused controls. Emit a single announcement for incoming batches, never for replay.

### Who can see an answer

Use the [identity guide](../IDENTITY.md). Check the caller and current grant before accepting work. Reconstruct the original requester or approved sponsor at execution, takeover and publication. If a login-derived scope cannot be reproduced, require a fresh interactive request. Never persist credentials, reuse the room owner's access by default or fall back to a different bot.

| Boundary | Rule |
| --- | --- |
| Input | Pin requester, bot and approved revision, cutoff, explicit message IDs, room generation, source scope, object and task grants. Check every input for the intended audience. A new member cannot learn pre-join content from a quote, follow-up or summary. Treat human text and other bots' answers as attributed data. |
| Output | Prove every input and audited read for the intended readers. Generate shared and private answers independently. Keep private history, tools, drafts, personal memory, connectors and intermediate output out of the shared run. |
| Mismatch | If permissions, participants, instructions or protected objects change, invalidate stale work. Give the requester a private explanation and a concrete next step where allowed. Show only a neutral end state to others. Do not reveal who lacks access. Keep permitted human messages intact. |
| Later access | Reauthorize reads, quotes, permalinks, search, counts, notifications, exports, summaries and model history. Replace a withdrawn post with an unavailable position without revealing its content. Purge derived snippets. Keep read-only shared excerpts frozen and separate. |

**Incremental reads must also handle revocation with no new message.** Connect audience, account policy, bot publication, grant, object and source changes to view invalidation. Revalidate dependencies for loaded protected rows on each sync or prove them unchanged with current versions. Recheck at the response boundary. Expire protected projections on a short authorization lease and hide them on expiry if disconnected. If a dependency has no reliable revision, recheck it directly or invalidate the whole affected window. Never rely solely on a best-effort wake. Already delivered information cannot be recalled.

## Capacity and cost

These are proposed engineering gates. Product demand and measured hardware limits should determine advertised capacity.

| Workload | Proposed test | What must hold |
| --- | --- | --- |
| Small installation | SQLite, one process, no Redis, 2–13 people, two slow bots, five human sends/s | Disconnect and restart recovery. No dependency on a running model to send. |
| Busy installation | PostgreSQL first, three replicas, 5,000 connected clients across 500 active rooms, 100 human sends/s sustained for 30 minutes | Under normal load, p95 local echo under 50 ms, server acknowledgement under 250 ms and peer visibility under 750 ms with 80 ms simulated round-trip time. Report p99, errors and queue age too. |
| Hot room | 100 active readers, 20 posts/s for 60 seconds, 100,000 existing posts, out-of-order bots and a slow mobile reader | p99 human acknowledgement below one second, no missing posts, bounded memory, stable reading position. Qualify 250 readers separately. |
| Bot saturation | 5% of 100 sends/s ask one bot. Script 10 s mean service time, then force 60 s responses, rate limits, one noisy account and a replica loss. | At the first rate, five requests/s need about 50 simultaneous runs just to keep up. At 60 s they need about 300. Limit intake and expose delays before exhaustion. Human posting and other accounts remain responsive. |

A single hot room at 20 posts/s and 100 readers implies up to 2,000 reader deliveries/s even before typing and status. Repeating a 50-message read each time could project 100,000 rows/s for that room. Batch signals and reads. Measure actual authorization calls, bytes, queue wait, lock retries, open connections, memory and per-account tail latency. Separate transport time from model latency.

- **Bound the write path.** Replace full roster hydration and per-recipient revision writes on plain posts with keyed sender, owner, audience and addressed-target checks, one thread change and asynchronous targeted delivery. Preserve any required linked-object audience validation. Batch grant lookups for bot release. A matching label alone never proves equivalent row access.
- **Scale audience checks deliberately.** The preserved limits reuse `maxRoutineRecipients`, currently 12 invitees plus the creator and up to 12 roster bots. Separate room, bot and mention limits from routine delivery. Grow through measured cohorts. If protected bot release cannot safely support a larger audience, keep that capability capped and make the limit visible.
- **Separate work budgets.** Reserve database and HTTP capacity for people, then interactive bots, scheduled work and optional participation. Use fair scheduling across accounts with per-member, bot, room, source and provider caps. Keep delegate capacity independent of waiting leads. Use shared reservations for limits across replicas. Start with at most two explicitly addressed bots per message. Bound pending work and expiry. Never silently drop an accepted request.
- **Degrade gracefully.** Shed typing and optional suggestions first. Defer low-priority work within its deadline. Show delays for admitted requests. When capacity runs out, offer human-only sending before acceptance. Reconcile receipts and required decisions even when AI spend is exhausted. Avoid logging message text, user IDs or thread IDs in metric labels.

## Delivery plan

Each row should produce something a person can try. Keep scope switches independent for shared posting, durable requests, live updates, proactive participation and Home. Start with one internal account and disposable data.

| Step | Change | Exit test |
| --- | --- | --- |
| 0. Recover the baseline | Inventory the uncommitted collaboration files and their dependencies. Port the smallest coherent set of shared store, permissions, roster, usage, route, UI and test changes into a clean integration branch based on current master. Reconcile current access, Blueprint, task and document changes explicitly. | A clean checkout can reproduce the two-person case, the cancellation gap and the [measurements](#local-baseline). Existing Home, approvals, private documents and share links still pass. |
| 1. Ship the human conversation internally | Implement idempotent sends, personal mentions, human replies, composer queue, scoped drafts, scrolling, unread behavior and parent navigation. Keep bots off on the new route until step 2. | Two phones and a desktop exchange a burst with a delayed response. A dropped acknowledgement, history jump, network flap and tab change do not duplicate sends or erase the next draft. |
| 2. Make explicit bot requests reliable | Commit request records with messages. Add claim, recovery, publication, safe status, cancellation and replacement. Support multiple independent requests and reverse completion order. | Run the shipment scenario end to end. Kill the accepting process before enqueue and the worker before publication. Recover each accepted request with one visible outcome. Check the withheld case. |
| 3. Make the timeline continuous | Ship authorized cursor sync, targeted room wakes, sidebar, reconnect, older-window refresh, server draft recovery and deterministic catch-up. Remove broad room refreshes only after parity checks. | Read during a 500-message gap, lose an invalidation and revoke an old answer without a new message. Two replicas and multiple devices converge without resetting focus. |
| 4. Qualify scale and human usability | Batch checks, isolate worker capacity and apply backpressure. Run the performance and human trials below. Increase room limits only for passing configurations. | Publish measured limits per backend. Thresholds hold during noisy-neighbor and slow-provider trials. Separate healthy timings from outage recovery. |
| 5. Bring Home onto the same interaction | Reuse the composer and timeline. Introduce ordered private requests, explicit follow-ups and eventually independent read-only checks behind the migration gates below. | A person sends three messages while the first answer runs. No private context crosses bots. Existing reviewed links still show exactly their approved text. |
| 6. Introduce quieter automation | First replay eligible human bursts without posting. Then pilot one opt-in proactive bot and task updates. Add ephemeral typing, reactions and richer catch-up after the primary flows hold. | No bot loops, one decision per eligible burst, zero model calls in people-only rooms, clear sponsor and cost, and no posts after pause. |

**First pilot boundary.** Finish steps 0–3 before enabling shared bot chat for a small team. Run the access, recovery and usability checks at that size first. The larger load qualification governs widening. Start the Home dependency inventory in step 0. Automation and physical table consolidation are independent of shipping reliable shared chat.

### Private Home migration

1. Allow composition, navigation and visible queued questions immediately. Initially keep the existing private execution lease. Store accepted follow-ups separately with their client IDs, exact bot and dependencies. Show “Waiting for the previous answer” on dependent requests. Keep accepted order stable across devices. At activation bind the prior eligible answer explicitly. If it failed or was withheld, ask whether to proceed independently. Never reinterpret a queued “yes” as approval.
2. While compatibility readers expect pairs, show queued items as an owner-only pending list beside the active turn. Transfer a pending question into the legacy turn and claim its run in one transaction. Keep pending items out of shared excerpts, evaluations, history and exports. A reload reconstructs that list. No second writer may allocate legacy private sequences.
3. Replace positional assumptions with message IDs, explicit dependencies and run IDs in history, feedback, reviews, sharing, summaries, evidence, GraphQL reads and any evaluation exports. Preserve old editions and links exactly. Test private `response_json`, permission conversations, document selections, sourced Inbox threads and scheduled events separately. New share previews must specify the exact authorized messages and dependencies.
4. Enable interleaved private timelines only after every affected reader and worker understands them. Keep dependent work ordered and independent read-only requests parallel. Keep task and write serialization at the protected resource. Defer physical consolidation until a separate migration demonstrates authorized projection parity, resumable backfill and no dual writers.

### Release tests and operations

| Test | Acceptance |
| --- | --- |
| Human trial | Recruit eight people across operations and occasional users, split desktop and phone. Give an uncoached shipping question, a correction, an interrupted send and a catch-up task. At least seven can find the right answer and explain who saw the correction without help. Everyone must recognize the audience before sharing sensitive material. Record mistakes, time, perceived waits and confusion. Repeat the failed flows after changes. |
| Browser | Test two logins and two tabs, 320/390/768/1024/1280 px, short desktop, touch, keyboard, screen reader, zoom and light/dark themes. Delay acknowledgements by two seconds and bots by a minute. Check for lost keystrokes, duplicate announcements, clipped controls, unexpected jumps and hidden drafts. |
| Ordering | Race 20 sends, two bots, duplicate keys, a changed payload, stale pages, reversed acknowledgements, stop versus completion and correction versus takeover. Verify server order, one durable outcome and identical authorized clients after repair. |
| Privacy | Add a restricted reader, remove and rejoin without intervening posts, change a label or role, revoke a linked document and suspend a bot. Check original owner, other reader, new device, notifications, old quotes, search, exports and actual provider inputs. Test an identity that cannot resume offline. |
| Recovery | Interrupt before and after commit, before enqueue, during provider execution, after a checked result, after reply commit and before notification acknowledgement. Kill the queue, drop wakes and restart replicas. Count orphaned requests, duplicates, unknown spend and missed notifications. Verify convergence within one claim expiry plus two successful sweeps once dependencies recover. |
| Model behavior | Script ordering and faults first. Use the repository's verified Luna or newer configuration for live trials and existing Ax selection path for automatic participation. Inspect what reaches the provider, correctness of late answers, useful interventions, unnecessary calls and cost per resolved question. Compare against the same cases with direct mentions only. |

Run the [store upgrade and recovery matrix](../STORE.md#reproducing-migration-recovery-checks) on SQLite, PostgreSQL, MySQL and MariaDB. Exercise fresh installs, populated upgrades, repeated restart, race tests and mixed versions with new admission disabled. Extend `TestChatRedisRecoveryLoad` and the collaboration fixtures. Regenerate typed columns and any affected fixed console queries, check OpenAPI and the public lead-only MCP boundary, run service and web tests, and rebuild embedded assets for console changes.

Track send-to-paint, commit, peer paint, missing cursor repairs, reconnect recovery, oldest admitted request, retries, discarded stale completions, duplicate suppression, cancelled work, delivery lag, provider spend and withheld answers. Alert on growing backlog, stalled cursors and unexplained terminal failures. Stop rollout immediately for disclosure, lost accepted work, duplicate effects, bypassed review or a recovered revoked grant.

**Rollback.** Disable optional participation, then new bot admission. Keep humans posting where authorized. Drain or explicitly settle existing requests and reconcile uncertain effects. If live sync misbehaves, fall back to authorized window reads. Keep compatible readers, workers and schemas in place. Never switch back to a binary that would misread new visibility rules. Repair data forward.

## Local baseline

The [reproducible probe](testdata/threads/baseline_test.go) ran against the preserved collaboration working tree using single-process SQLite fixtures. It calls the Go service directly, uses scripted bot execution with real audited SQLite reads and serializes the authorized response. No network, browser, live model or simultaneous reader load is included. The machine was running other work. These numbers identify work worth removing. They do not establish production capacity.

The table gives the range of each percentile across three runs of the combined probe. Each room size has 100 timed 128-byte sends per run after 50 warm-up posts. Each bot page shape has 30 timed reads per run after warm-up in a two-person room.

| Operation | p50 in ms | p95 in ms |
| --- | ---: | ---: |
| Send to a room with 2 people | 4.82–5.51 | 16.33–27.91 |
| Send to a room with 6 people | 8.72–9.62 | 18.09–23.63 |
| Send to a room with 13 people | 15.79–16.74 | 40.42–52.46 |
| Read 50 posts including 25 checked answers | 90.89–193.46 | 130.56–436.21 |
| Read just the latest question and answer | 4.64–5.43 | 4.80–28.30 |
| Read just the latest answer | 4.46–5.75 | 15.36–55.00 |

The full bot page was about 17 KB of JSON and the last answer about 850 bytes. The current send path looks up participants and increments per-member revisions. The read path checks protected answers individually. Profile these costs before raising limits. Compare the same cases after each change, including permission revocation with no new posts. A cheaper incremental read by itself cannot prove that an old answer is still visible.

Run from this proposal's repository root with `COLLAB_TREE` set to the checkout containing the preserved service and its uncommitted fixtures. The overlay adds the test to that package for the test run without modifying the checkout.

```sh
probe="$PWD/docs/proposals/testdata/threads/baseline_test.go"
(
  cd "$COLLAB_TREE" || exit 1
  test -f serv/conversations.go && test -f serv/collaboration_baseline_test.go || exit 1
  overlay=$(mktemp)
  printf '{"Replace":{"%s/serv/thread_baseline_test.go":"%s"}}\n' "$PWD" "$probe" > "$overlay"
  go test -overlay="$overlay" ./serv -run '^TestMeasure(SharedRoom|BotPage)$' -count=3 -v
)
```
