# Bots, threads and tasks

Suppose Priya asks her primary bot to count orders waiting to ship every morning. She wants the warehouse conversation to see the number. If the queue grows, she wants an approval request in her Inbox.

| Concept | Question it answers | Where to look |
| --- | --- | --- |
| Bot | Who spoke? | [Private speaker and history](../serv/thread_history_access.go), [conversation participants](../serv/conversation_participants.go) |
| Thread | Who can see the conversation? | [Private threads](../serv/threads.go), [shared conversations](../serv/conversations.go), [current readers](../serv/collaboration_visibility.go) |
| Blueprint | How is the work done? | [Definitions](../serv/blueprint.go), [local bindings](../serv/blueprint_local.go) |
| Task | Which bot, owner, skill and version are doing this job? | [Assignment and monitor](../serv/blueprint_recurring.go), [delivery](../serv/blueprint_threads.go) |
| Permission | Which data or action is allowed, for how long and how often? | [Identity](IDENTITY.md), [bounded checks](../serv/workspace_permission_operation.go), [use and replay](../serv/workspace_permission_use.go) |
| Inbox | Who needs to review an exception or approve a change? | [Notifications](../serv/notifications.go), [approval targets](../serv/approval_targets.go) |

In this example the existing watch supplies the clock. The task pins the work. A link on its monitor selects a conversation. Any proposed record change needs its own permission. Removing a destination leaves the task running.

## Three rules

1. **Participation grants no access.** Resolve the human membership, current account, role, label and sources at use. Every bot action has an accountable owner. A bot ID on a message has no authority.
2. **Delegation is explicit.** Recheck the reviewed operation, task, bot and limits at execution and disclosure. Reuse the permission framework and the existing Blueprint protocols. Never copy the owner's credentials or sign-in claims to another participant.
3. **Remembering requires current access.** Filter context before model execution. Check the result again before delivery and replay. A private answer quoting a note can reveal the note even when direct recall is blocked.

## Following a turn

**Private chat.** The server derives the primary speaker from account and membership. A new membership gets a different primary bot. `default` selects the caller's primary bot in Home and Blueprint APIs. A specialist uses its profile ID. In a specialist chat, type `@Primary agent` to call your primary bot for one turn. The saved bot stays the same. An unavailable specialist stops the request. The private message's `role` is the model role. Its `speaker_id` identifies the human, bot or event. Execution authority stays on the run.

[Turn preparation](../serv/threads_run.go) binds the effective bot before collecting history. [History checks](../serv/thread_history_access.go) compare the bot, profile, policy, role and label, verify audited reads and recheck note and skill dependencies inherited through earlier answers. The owner can still see a transcript that a later model call cannot use. Missing or incomplete audit evidence excludes a turn from model context. Disabling execution audits therefore limits follow-up context. [Recovery](../serv/chat_resume.go) also checks the bound inputs before resuming a durable run.

**Shared conversation.** Add a participant under **People and bots**. The caller can add their own primary bot or a specialist they can use. Only the person who added a bot can resume it. The conversation owner can also pause or remove it. Removing a member drops the bots they added. The account-scoped API accepts `POST /agent/threads/{thread_id}/bots` with `version`, `bot_id` and `action` (`join`, `pause`, `resume`, `leave`). Use `primary_bot_id` from the signed-in reader's conversation. Refresh the audience version after a change.

Human messages commit independently of bot work. The existing [request queue](../serv/conversation_requests.go) accepts explicit mentions of active bots. Only the primary bot's owner can address it. A published specialist can answer other eligible members using their own access. Service identities, extensions and linked profiles are excluded from this shared worker. On a bot post, `bot_id` is the speaker and `author_id` identifies the responsible member.

The [shared worker](../serv/conversation_bot.go) receives the question and a restricted data catalog. Home, personal notes and private follow-ups stay outside its context. A shared response needs a verified read for every current participant. [Private answers](../serv/conversation_private.go) use a separate run and endpoint. The audience version protects work already in flight. Joining later does not grant earlier messages. Read-only [shared editions](../serv/thread_shares.go) remain a separate feature.

### Following up with a specialist

A person can ask “Which batches fit on the morning shift?” The lead can ask a data worker for candidates and then ask that worker “Does this include what is already assigned?” The lead can also ask whether someone can edit a record and then whether they can delete it. Ordinary one-off questions end after the answer.

The lead controls the exchange inside one turn. The following calls illustrate its internal tools. The person asking the question never needs to supply a handle. These tools are internal to the lead and do not extend public MCP.

```js
const [batches, entries] = await ask_graphjin({
  questions: ["Which batches are scheduled?", "Which entries are unmatched?"],
  keep_open: true
})
// On the next step, address just the first result.
const [details] = await ask_graphjin({
  reply_to: batches.reply_to,
  questions: ["How much does the earliest one weigh?"]
})
```

* A reply consumes one handle and counts against the existing eight-question budget. Set `keep_open: true` on a reply to continue. The next handle replaces the old one. Each turn can issue up to eight handles across specialists. Parallel questions have separate handles. The host rejects a wrong tool, a closed handle or a handle from a different turn.
* A data follow-up reuses the read-only worker with the immediately preceding question and answer as bounded context. That lets the specialist ask for clarification and the lead supply a missing detail. The answer has to be checked against authorized data again. It carries no private permission result, model scratch work or conversation history. The response trail connects delegations using `in_reply_to` and the numeric delegation index. Replay restores a handle within the same run and checks the worker scope again.
* In a private permission conversation, `inspect_permissions` with `keep_open: true` returns `{result, reply_to}`. To check delete permission after checking update permission, pass that handle to the same tool with `input: JSON.stringify({action: "delete"})`. The host retains the validated inspection parameters, checks the same subject and rechecks current access. A failed inspection closes the exchange. Permission plans, invitations and approval decisions require their own explicit inputs. A private inspection cannot be forwarded to a data worker.
* [Comparisons](SCENARIOS.md#ask-the-lead) use this mechanism to address the investigation that supplied the candidates. The service switches to a rollback-only worker for trials. It also passes the addressed answer’s structured data when available, capped at the same 8 KiB preview the lead sees. This helps when the answer text is only a summary. Only the selected investigation's verified rows can support that comparison.

The [lead reply code](../agent/lead_replies.go) manages handles. The [service](../serv/agent_replies.go) holds read-only workers until a reply or the end of the turn. No worker stays running between user messages.

```sh
go test ./agent ./serv -run 'TestSpecialist|TestLeadCompar|TestLeadRetainsOnly|TestTurnWorkers' -count=1
```

### Inspecting a private plan

[Show me…](PLAN-EVIDENCE.md) reopens the original private assistant message under the current account, owner, label, source and metric permissions. A check uses Core directly. It has no specialist handle and adds no model turns, Pulse delegations, notifications or transcript messages. Only explicitly compared inputs and a compact summary stay in the private message attachment. Neither the comparison history nor its contributing records enter shared context.

## Delivery and delegation

For private chat cards, [load the stored assistant message](../serv/chat_artifacts.go) under the current account, membership and label. Inbox links use the original message sequence. The [console loader](../serv/web/src/lib/chat-artifacts.js) uses the same address for reloads. Each card rechecks its own permissions and reads progress from its owning records. For example, the [Permissions Agent](../serv/permission_chat.go) loads the original preview and its approval receipt, and the [recurring Blueprint card](../serv/blueprint_chat_setup.go) loads the saved setup and prepares a fresh monitor review.

For [ordinary data-change approvals](../serv/approval_chat.go), Inbox finds the original message by matching the approval ID and hash on the proposing run. The chat card reads the current status from that approval and uses the regular decision handler. If a decision response is lost, the card reads the status again before offering another decision.

For a missing skill on a shared bot, use the [Blueprint skill review](../serv/blueprint_skill_review.go). Inbox sends the instructions and synthetic tests to the bot owner. Any required publisher reviews the same proposal after owner approval. Keep the original request, live readings and permission proofs out of that review. The requester resumes setup with fresh local proofs after publication.

For [revisions](../serv/blueprint_skill_revision.go), test the current instructions first. Route a passing change to the skill owner and keep the existing audience. Commit the reviewed revision and decision together. A saved count assignment may reconstruct its original digest from committed decisions only after resolving current access to the count, bot and skills. Never use that history for a new preview or to restore revoked access. Recheck access to the exact original skill before displaying an old draft in chat.

A [scheduled skill check](../serv/blueprint_skill_run.go) starts after a confirmed count breach commits. The existing review queue claims one check per task and monitor pin. The private review references the activation, scheduled event and retained case. Resolve the assignment with current instructions before testing, between model calls, before disclosure and again during publication. The worker receives synthetic examples. For an automatic policy, bind the proposed revision to the effective one-row autonomy rule and retest the instructions for fallback to approval. For a single record, match the case and its original approval lease against the current permission, even if its use is already spent. Keep the record key and transition values out of the trial. A rehearsal cannot spend a permission use, approve a pending change or write a business record. When the skill belongs to another member, the assignment owner first releases the exact proposal for review. A published suggestion has no setup continuation.

For Priya's count, choose a primary bot and a skill for this assignment, or a specialist with that skill pinned. Save and start the scheduled count. Add the bot to the conversation. The scheduled count component offers **Post here** for eligible conversations and **Stop posting** for linked ones. The link pins the audience version. Each manual or scheduled check can post the published name and number. A private date cutoff, thresholds, notes, action details and approval requests stay out of the conversation.

To manage delivery through the account API, read `GET /agent/profiles/blueprints?view=standing&task=<task>` as the task owner. Review the returned `rooms`. POST to the same URL with the monitor revision and the selected room’s audience version. Use `unlink` with the current revision to stop delivery.

```json
{
  "action": "link",
  "expected": "<monitor.revision>",
  "destination": { "room": "<room ID>", "version": "<audience version>" }
}
```

The service requires a fixed role, the same verifiable publication and a compatible compiled read for each viewer. An organization publication is useful when group claims are available only at sign-in. A changed audience invalidates that destination. The owner receives an Inbox notice when the check drops a link. Other eligible conversations continue. The monitor revision, successful posts and event checkpoint commit together. Replaying a scheduled event or losing a concurrent edit cannot produce an extra post. Readers and the original author must still qualify when a stored count is opened.

For a one-use ticket check, the existing permission binds one owner, bot, open task, source and ticket. An assignment that already selects a bot cannot be used by another. The person approves the request and receives only the overdue verdict in My access. For work across owners, use [Blueprint protocols](../serv/blueprint_protocol.go). For example, Shipping asks Finance to confirm payment. Finance checks its own source and releases a bounded decision. Shipping receives no invoice details or reusable Finance access. Withdrawal invalidates the decision.

## Upgrades and checks

The installation migration adds a nullable bot roster to conversations and reuses the existing message speaker column. Existing private transcripts remain readable. Old turns without a verifiable bot binding stay out of new prompts. Existing conversations begin with an empty bot roster. Add bots explicitly. Existing monitors have no linked destinations. Rebuild the embedded console when changing the UI or its generated queries.

Run the focused checks from the repository root.

```sh
go test ./serv -run '^Test(PrivateBotHistoryBoundary|PrimaryBotSpeakerAndTaskScope|Conversation.*|BlueprintConversationReport|BlueprintProtocol.*|PermissionBot.*|AgentOpenAPI.*)$' -count=1
GJ_COLLAB_SCALE=1 go test -race -count=1 -v -run '^TestCollaboration(Scale|Simultaneous)$' ./serv
npm --prefix serv/web test -- src/pages/AgentChat.test.jsx src/pages/Conversations.test.jsx src/pages/Bots.test.jsx src/pages/ReportMonitor.test.jsx
```

The SQLite CI job opens 47 streams in sequence and then repeats the trial with a simultaneous start. In the second trial all 47 first frames must arrive within the same five seconds. Both trials use one database connection, 24 human editors and two scripted bot drafts.

With `OPENAI_API_KEY` available, these opt-in tests use synthetic data and make billable requests. They check sharing and revoking personal notes, then compare shared and private replies for both primary bots and specialists.

```sh
GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
GJ_AGENT_LEAD_PROVIDER=openai GJ_AGENT_LEAD_MODEL=gpt-6-luna GJ_AGENT_LEAD_API_KEY_ENV=OPENAI_API_KEY \
GJ_SHARE_LIVE=1 GJ_COLLAB_LIVE=1 go test ./serv -v -count=1 -run '^TestLive(PrimaryBotHistory|ConversationSplitReply|CollaborationReplicas)$'
```

The [replica trial](../serv/collaboration_replica_test.go) runs two independent service instances in one process against a shared SQLite file. One accepts a question and the other runs Luna. People post and edit from both instances. A separate case changes the requester's data permissions between computation and delivery. Both instances must withhold the stale replies. Cursors stay local to each instance. Run `go test ./serv -run '^TestCollaborationReplica(Edits|Reads)$' -count=1` to check editing, cursors, document revocation and shared read permissions without model calls.

For storage changes also run the [upgrade and recovery matrix](STORE.md#reproducing-migration-recovery-checks). Test removal followed by re-enrollment, access changes between computation and delivery, stale versions, replay, private notes quoted in earlier replies, and simultaneous human posting while a bot is busy.

### Collaboration across processes

The [HTTP trial](../serv/collaboration_process_test.go) starts two Go server processes on loopback. Each has one connection to the same temporary SQLite file. Every signed-in tab keeps its presence stream and edits on the same server because cursor sessions are local. The test checks every saved revision, both servers' copies of the messages and document, and revocation on the other server.

The SQLite CI job runs the 12-person room with the race detector. For local timing, run both room sizes without instrumentation. The 48-person room has 32 editors, one per section. They post messages in the first round and save from the same starting revision in each round. The longer command measures 4,096 saves. Timings include HTTP and permission checks.

```sh
GJ_COLLAB_PROCESSES=1 go test ./serv -v -count=1 -run '^TestCollaborationProcesses$'
GJ_COLLAB_PROCESSES=1 GJ_COLLAB_ROUNDS=128 go test ./serv -v -count=1 -run '^TestCollaborationProcesses$/^room48$'
```

To include a billable Luna run, set `OPENAI_API_KEY` and add `GJ_COLLAB_LIVE=1` to either command. Only the 48-person room starts the live worker. One server accepts a question for the primary bot. Once the other claims it, people post and edit. Both servers must show the shared count and reserve the private order status for the requester.

If another writer commits first, [edit preparation](../serv/document_edit.go) continues from the last revision it checked. It verifies every intervening change and rechecks current access. The original draft can fall at most 32 revisions behind. Overlapping edits require review, and a replacement grant cannot authorize an old draft.

### PostgreSQL server failover

The [failover test](../serv/collaboration_failover_test.go) opens 12 signed-in tabs across a native server and a Linux server in Docker. On macOS the two servers use separate kernels on the same machine. On a Linux runner they share a kernel. Both servers use one disposable PostgreSQL 15 database. They use the same configured source identity even though the native connection pool reaches PostgreSQL through a forwarded port.

The test kills the Linux server with `SIGKILL` after a person's edit commits but before the HTTP response leaves the server. The six disconnected tabs open new sessions on the survivor. The test reads back the saved edit, retries a message with its original client ID and checks the revision history, authors, visible sections and final revision on every stream. PostgreSQL stays up throughout. The PostgreSQL CI job runs this case with the race detector.

```sh
GJ_COLLAB_POSTGRES=1 go test -count=1 -v -run '^TestCollaborationPostgresFailover$' ./serv
GJ_COLLAB_POSTGRES=1 GJ_COLLAB_LIVE=1 go test -count=1 -v -run '^TestCollaborationPostgresFailover$' ./serv
```

The second command adds [two live primary bots](../serv/collaboration_failover_live_test.go). It requires a local `redis-server` and an exported `OPENAI_API_KEY` for billable OpenAI `gpt-6-luna` calls. The Linux server receives the key over standard input. Both bots edit their own assigned sections while people save changes. One stops after a checked draft and the other after committing its edit. The survivor's normal queue workers recover the original runs when their leases expire. The test checks for one edit and one reply per bot, with the original owner and speaker. Recovery timing includes the default run lease and any additional model calls.
