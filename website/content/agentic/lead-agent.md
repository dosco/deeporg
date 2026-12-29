---
title: "Lead Agent"
description: "The lead agent holds the conversation, your skills and your memories, and asks a stateless data worker the questions."
nav_group: "agentic"
doc_kind: "guide"
weight: 6
---

DeepORG's [server-side agent](/agentic/server-agent/) is two agents. The
**worker** answers one self-contained data question: it discovers the catalog,
runs a query, and returns a database-computed, grounded answer. It
uses fixed built-in skills, keeps no state, and is meant to run on a small, fast
model. The **lead** holds the conversation. It reads the thread's history, the
selected bot's instructions, and the memories and skills available to that bot, then sends
the worker self-contained questions through its `ask_graphjin` function.

None of the conversation reaches a worker. The lead resolves "that customer" or
"last month" first, and then asks a question that makes sense on its own.
Questions it sends together run in parallel. The lead never computes aggregates
itself; it asks a worker, and the worker computes them in the database.

The console uses GraphQL to manage bots, skills and memories in `gj_artifacts`
and conversations in `gj_thread`, `gj_thread_message` and `gj_thread_run`.
It uses REST to start a turn, follow or cancel a run, find a bot's home
thread, manage capabilities, set memory access for each bot and manage [personal metrics](#personal-metrics).

{{< verified by="TestLeadKeepsConversationStateOutOfWorkers" file="agent/lead_test.go" >}}
{{< verified by="TestLeadFansOutQuestionsInParallel" file="agent/lead_test.go" >}}

## How to talk to the lead

The console, REST endpoint and MCP agent tool all call the lead. Use
`history` to send earlier turns or `thread_id` to continue a saved
conversation. The lead also handles watch routines. In a regular console
thread, a direct question about a personal metric can run the saved
calculation without a model call.

{{< verified by="TestAgentRequestsRunTheLead" file="serv/lead_runner_test.go" >}}

### Pick the lead's model

Unset, the lead runs on the worker's model. A typical split is a capable lead
over a fast worker:

```yaml
agent:
  provider: google-gemini
  model: gemini-3.5-flash
  api_key_env: GOOGLE_API_KEY
  lead:
    model: gemini-3.5-pro
```

`agent.lead.provider`, `api_key_env`, `base_url` and `reasoning` are also
available. You don't set the lead's limits: in one turn it asks up to eight
questions, four at a time, and the turn may run for five minutes, or for
`agent.timeout_seconds` when you set that longer. `api_key_env` is required when the lead's provider differs
from the worker's. The [Config Reference](/reference/config-reference/) lists
every option and its environment variable.

## Skills

A skill gives the lead instructions for recurring work, such as preparing a
weekly churn review. Open **User → Skills** to write one or import a Markdown
file. A `SKILL.md` file can supply its `name` and `description` in YAML front
matter. Review the imported instructions in the editor before saving.

In an account, members can recommend a personal skill for sharing. An
account admin can approve the submitted version for everyone in that account
or for people assigned to selected access labels. Installation admins can
publish their own skills to multiple accounts. An edit to a recommended or
published skill makes the new version personal. Administrators can unpublish
a shared skill, and members can withdraw their own recommendations.

The lead uses visible skills with the current caller’s data permissions.
Skills are `gj_artifacts` rows with `kind: "skill"`.

| Field | Rule |
|-------|------|
| `name` | Required. Unique per owner, case-insensitive. At most 64 bytes. |
| `description` | Required. One line that says when to use the skill. At most 200 bytes. |
| `content` | Required. The instructions. At most 8 KB. |
| `tier` | `observed` for a personal skill or `approved` for a published skill. |

Each owner can keep up to 50 skills. The lead sees every visible skill's name
and description. When a request matches one, it loads that skill's
instructions with `discover()` and follows them. The skills it used are
recorded on the run (`gj_thread_run.used_skills`) and in the response's
`skills` field.

```graphql
mutation {
  gj_artifacts(insert: {
    kind: "skill"
    name: "churn review"
    description: "How we report churn"
    content: "Report churn as a count and the MRR lost over the last 30 days."
  }) { id name tier }
}
```

```graphql
query {
  gj_artifacts(where: { kind: { eq: "skill" } }) {
    id name description content tier owner_ref
  }
}
```

On a server without the account directory, the owner shares a skill by
setting its tier. Account installations use the publishing controls in Skills.

```graphql
mutation {
  gj_artifacts(where: { id: { eq: "skill:..." } }, update: { tier: "approved" }) { id tier }
}
```

```graphql
mutation {
  gj_artifacts(where: { id: { eq: "skill:..." } }, delete: true) { id }
}
```

In an account, the owner edits and deletes the skill. The worker has its own
built-in guides based on the caller's capabilities.

{{< verified by="TestSkillsAreGraphQLArtifacts" file="serv/skills_test.go" >}}
{{< verified by="TestWorkspaceSkillPublication" file="serv/skill_publication_test.go" >}}
{{< verified by="TestLeadLoadsOnlyCatalogSkills" file="agent/lead_test.go" >}}

## Memories

A memory is one saved preference or fact, a `gj_artifacts` row with
`kind: "memory"`: a `content` of at most 4 KB and the same personal or team
`tier` as a skill. Each owner can keep up to 200 (`memory.max_per_owner`).

Every lead turn starts with the caller's most relevant personal and team
memories, up to `memory.recall_limit` (default 5, and at most 2 KB in total).
The lead can call `recall()` to fetch more as it works. Recall ranks with the
[semantic catalog search](/configure/discovery-semantic-search/) embedder when
that is enabled, and falls back to shared-word matching otherwise. Memories are
standing preferences, never evidence: an answer still has to be grounded in
what a worker returned.

The lead saves new memories with its `remember` tool. It uses that tool only
when the user asks it to remember something or states a standing preference
("from now on, report revenue in euros"), and never for query results, secrets,
or one-off requests. `remember` is a `gj_artifacts` insert made as the caller,
so a saved memory shows up in the same list a GUI reads:

```graphql
query {
  gj_artifacts(where: { kind: { eq: "memory" } }) { id content tier owner_ref }
}
```

```graphql
mutation {
  gj_artifacts(insert: { kind: "memory", content: "Report revenue in euros." }) { id tier }
}
```

A read-only lead has no `remember` tool, and neither does a watch routine, which can propose a data change for its owner's approval and schedule a check-back, nothing more. The
memories a turn used are recorded on the run (`gj_thread_run.used_memories`)
and in the response's `memories` field.

{{< verified by="TestMemoryScopesAndPublishing" file="serv/memory_test.go" >}}
{{< verified by="TestLeadRemembersOnlyOnWritableTurns" file="agent/lead_test.go" >}}

## Personal metrics

You can teach DeepORG how you calculate a number. In the SaaS Ops demo,
ask “What's our MRR?” in a regular chat. Then say “For MRR, use only active
subscriptions.” DeepORG adds up the monthly recurring revenue of active
subscriptions and shows you the calculation. Open a new chat and ask
“What's our MRR?” again. DeepORG runs the same calculation on the latest
data you can read.

You can also select **Wrong** under an answer. **Remember for me** saves
a calculation for your chats. **Send feedback** sends a report that admins
can read. Saving a calculation leaves the team's definitions alone. Anyone
who already has permission to read the thread can still read its messages.

### How to add or change a calculation

Open **Memory → Personal metrics → New metric**. Choose an example or enter
a name and a calculation using the table and column names in your catalog.

| Metric name | Calculation |
| --- | --- |
| MRR | `sum mrr_cents on subscriptions where status = active` |
| Open orders | `count orders where status = open` |
| Paid invoices | `count invoices where paid = true and region = west` |

Select **Save metric** to check the calculation against your data. A sum
of a column ending in `_cents` displays as dollars. A row count uses the
table's primary key. You can use one table and up to eight equality
conditions joined with `and`. If a table name matches multiple sources,
DeepORG tells you the name is ambiguous and leaves the calculation unsaved.

**Edit** changes the calculation. **Restore previous** brings back the prior
version. DeepORG keeps one previous version per metric. **Remove** appears
when there is no earlier version. When you correct a personal metric in
your next message or choose **Remember for me**, DeepORG checks which
version produced the answer. If that version has changed, open **Memory**
to review the latest calculation before you edit it.

### Which definition does chat use?

DeepORG looks for the exact name first. It also recognizes initials of
names with three or more words. If your definitions for monthly recurring
revenue and monthly renewal revenue both match “MRR”, DeepORG asks you to
use the full name. Rankings, breakdowns and time ranges go to the regular
agent. A question like “MRR by plan” needs its own calculation.

**Run check** asks the saved question again without chat history. DeepORG
compares the selected definition, query, filters, units and answer with
the saved calculation on current data. A passing check means DeepORG still
follows your rule. You decide whether the rule fits your business.

Definitions belong to your user, account and namespace. A change in your
permissions can limit the rows you see or block the calculation. The
feature requires the agent, lead, threads, artifacts and memory. It applies
to your own regular web chats. Bots, pinned tasks, scheduled
watches and MCP requests do not use these definitions.

{{< verified by="TestPersonalMetricChatAndManagement" file="serv/metric_test.go" >}}
{{< verified by="TestPersonalMetricRevisionEdit" file="serv/metric_test.go" >}}
{{< verified by="TestPersonalMetricCorrectOriginalRevision" file="serv/metric_integrity_test.go" >}}
{{< verified by="TestPersonalMetricCallerPermissions" file="serv/metric_test.go" >}}

## Team suggestions

Suppose three people in Finance independently calculate MRR by adding up
active subscriptions. Each person opens **Memory → Personal metrics**,
chooses **Contribute to a team**, selects Finance and confirms. Once the
third person contributes, teammates with access to the data can see the
suggestion in **Memory → Team suggestions**.

The suggestion shows the team, number of contributors, metric name and
calculation, including the filter values. Check those values before you
contribute. The suggestion leaves out names of contributors, questions and
results. A personal calculation stays private until you contribute it.

If you ask “What's our MRR?” and no definition applies, DeepORG offers
matching suggestions in chat. If you belong to both Finance and Sales,
you can compare their formulas and preview each value using your own
access. You decide which definition to use.

If you already use “MRR” to ask for your personal “monthly recurring
revenue” calculation, DeepORG keeps that choice. It hides suggestions
that would change what “MRR” means in your chats.

- **Preview value** runs the calculation without saving it.
- **Adopt** saves your own copy and creates a check. Future chats use that
  copy. Adopting a rule leaves the contributor count unchanged.
- **Dismiss** hides that suggestion for you. You can ask the question again
  to continue without it.

**Withdraw** ends your contribution. Changing or removing the calculation
also ends it. If the count falls below the threshold, the suggestion goes
away. People who already adopted it keep their copies. A suggestion never
becomes a team default on its own.

### How DeepORG identifies your teams

DeepORG reads groups from your verified sign-in. A role such as admin
doesn't give you membership. If your sign-in supplies no eligible groups,
you can still use personal metrics. If your organization requires an
account ID, your sign-in needs to supply it to see team suggestions.
Operators can choose eligible groups
and [set the number of independent contributors](/agentic/server-agent/#team-suggestion-api).

{{< verified by="TestCommunityMetricLifecycle" file="serv/metric_community_test.go" >}}
{{< verified by="TestCommunityMetricMembershipAndCompetingDefinitions" file="serv/metric_community_test.go" >}}

## How to publish a team default

A Finance expert can review a calculation once so everyone in Finance can
use it. An operator [chooses which groups can publish](/agentic/server-agent/#publishing-team-defaults).
The expert must belong to both Finance and its publisher group.

1. Open **Memory → Review team definitions**. You can see proposals here
   even if you already use a personal definition.
2. Compare the proposal with the current default. **Preview value** runs
   the calculation on the rows you can see.
3. Choose **Endorse** when the formula matches your team's practice.
   DeepORG checks it and holds it for publication. The current default
   stays in effect.
4. Choose **Publish for Finance**. You or another Finance publisher can
   do this. DeepORG checks the calculation and contributor count again.
   If support has dropped, cancel the endorsement and review the remaining
   suggestions.

### Which calculation will chat use?

Your personal definition takes precedence. Otherwise, if Finance has
published a default, “What's our MRR?” uses that calculation. The answer
names the team and uses the data you can see. If your permissions prevent
the calculation, DeepORG tells you it couldn't verify it.

Suppose you belong to Finance and Sales. Finance counts active
subscriptions and Sales adds up the amounts on all accounts. DeepORG
asks which one to use. Choose **Use Finance** or reply “Sales”. The choice
applies to this answer. You can also ask “What is MRR for Finance?” to
use Finance's calculation once, even if you have a personal definition.

Open **Memory → Team defaults** and choose **Check default** to test the
published calculation with your current access. Each publication creates
a check. If a contributor later withdraws, the published default stays
in effect. A publisher can **Unpublish** it or choose **Restore previous
default** to check and reinstate the last version. Personal copies stay
as they were.

{{< verified by="TestTeamMetricPublicationLifecycle" file="serv/metric_publication_test.go" >}}
{{< verified by="TestTeamMetricThreadSelection" file="serv/metric_publication_test.go" >}}

## Ask another team for a decision

Suppose you're preparing a support escalation list. A low-severity ticket
is due in ten minutes and an urgent one is due tomorrow. Which comes
first? When the data leaves a decision open, DeepORG can draft a question
in a private chat. You can also choose **Ask a team** under an answer.

1. Choose **Suggest a team** or pick **Support** yourself. If DeepORG
   suggests a team, it explains why. When several teams cover the
   question, you choose who to ask. Check the question and offer choices such as
   **Severity first** and **Deadline first**, or leave the choices blank
   for a short written answer.
2. Choose **Send question**. The group sees your question and choices.
   They can ask you for more context. Your chat and results stay private.
3. Keep working. Open **Inbox → My requests** to see the request.
   You can cancel it or send an ordinary question to a different team.
4. Someone in the Support review group opens **Inbox → Needs my input**.
   They can answer, or claim the question for 30 minutes while they
   investigate. **Pass** releases a claim.

As a reviewer, choose **Ask DeepORG to compare** to see how the choices
affect your data. For a question without choices, choose **Ask DeepORG to
investigate**. DeepORG uses your own read access. The requester sees only
the answer you send.

If you know what you mean but the choices use different words, open
**Match my notes to a choice**. For example, type “Handle the ticket due
soonest” and choose **Suggest a choice**. If DeepORG suggests **Deadline
first**, you can select it or choose another option. Check your selection
and choose **Send answer**. Your notes and the comparison stay out of
the shared question.

The first answer applies only to that request. By default, DeepORG
continues in the same conversation when you have Inbox or the original
chat open. It can read fresh data. A separate approval is still
required for a held change. Open **Review history** to see what happened.
An unanswered question expires after seven days.

In the SaaS Ops demo, select **Use the saved ranking question** before
sending. DeepORG reads up to 20 open tickets with the earliest deadlines
when the answer arrives and orders them by the rule Support chose. The saved
question has fixed choices and stays with Support. A reviewer can compare
the two orders on the same set of tickets and see how many would move.

The same Inbox shows changes waiting for your approval, watch reviews
and calculations you're allowed to endorse or publish. Marking every
notification seen leaves those decisions open.

{{< verified by="TestHumanReviewRoundTrip" file="serv/human_review_test.go" >}}
{{< verified by="TestHumanReviewFreshRanking" file="serv/human_review_test.go" >}}
{{< verified by="TestReviewPrivateAssistance" file="serv/review_assist_test.go" >}}

## When a task or routine needs a decision

Suppose your morning report needs a ruling from Finance about overdue
subscriptions. If you started the report from **Tasks**, open the task
to see the review status and follow the link to the original chat. The task
stays open so you can check the result before closing it.

If a routine prepares the report, look in **Inbox → Private drafts**.
Check the wording and choose **Send question** or **Dismiss draft**.
Nobody else sees the draft. While you wait, the watch keeps checking
the data. Later events link to the same question in **Watches**.

### How to finish the report while you’re away

After sending the question, open **Inbox → My requests**. If you see
**Allow one background read**, choose it to let DeepORG finish this
report after Finance replies. You can close the console. DeepORG reads
the latest figures and leaves the result in the original chat.

If the routine already runs under a service account, its administrator
may see **Allow one service read** instead. The result covers only the
data that account can read. A service account can have different access
from yours.

Choose **Turn off background access** before the read starts to keep
the answer and wait. If access changes, check Inbox. **Continue in chat**
uses your own current permissions. Changing the routine or closing the
task can make the answer unusable for that work. You choose again for
each new request.

{{< verified by="TestReviewBackgroundRestart" file="serv/review_background_test.go" >}}
{{< verified by="TestReviewBackgroundService" file="serv/review_background_test.go" >}}

{{< verified by="TestReviewTaskLifecycle" file="serv/review_work_test.go" >}}
{{< verified by="TestReviewRoutinePauseAndStale" file="serv/review_work_test.go" >}}

## When a workflow pauses for a team

In **Admin → Workflows**, open a workflow that has a review step.
The SaaS Ops example includes `dunning_review`. Enter the following
sample data under **Variables**.

```json
{"invoices":[
  {"id":104,"status":"failed","attempts":3},
  {"id":108,"status":"failed","attempts":4},
  {"id":113,"status":"failed","attempts":1}
]}
```

Choose **Create private draft**. Keep the run key if you need to retry.
Open the chat or **Inbox → Private drafts**. Check the team, question
and choices. Choose **Send question** or **Dismiss draft**. The workflow
fixes these choices so its next step can use the answer.

A member of **Finance leads** can choose **Hold for Finance** and
confirm. In your chat, invoices 104 and 108 are then listed for Finance
and 113 remains a retry candidate. The example makes no charges.
Expand a step to see its execution receipt. If the workflow changed
while you waited, start again after checking the new version.

[See the interactive example](/why/human-in-the-loop/) or
[set up workflow checkpoints](/agentic/server-agent/#workflow-checkpoints).

{{< verified by="TestWorkflowCheckpointRoundTrip" file="serv/workflow_checkpoint_test.go" >}}

## How to review a proposed rule

In **Memory**, open **Decision memory** to find your completed requests.
If the team accepts contributions, check the question, choices and answer
before selecting **Share for review**. If any part is private, choose
**Keep case-specific**. You can change your mind later. Withdrawing a
contribution leaves any published rule in place.

Experts can find **Team rules** in **Inbox** and **Memory**. Suppose three
different people shared the same question, “Which subscriptions count
toward MRR?” MRR means monthly recurring revenue. The card shows how
often Finance chose each answer. If the answers differ, the team needs
to keep deciding each case separately.

1. Choose **Ask DeepORG to draft** if you want help spotting exceptions.
   Edit the note or write your own. **Save draft** keeps the note for
   experts. Only the choice shown on the card can become the rule.
2. Choose **Validate rule**. DeepORG checks the choice against every
   shared case. For a calculation, it runs the proposed definition with
   your access. If a team default exists, you can compare the two amounts.
3. Check the result before choosing **Endorse rule**. A separate
   **Publish team default** step makes the calculation available in chat.
   [Team definitions](/agentic/lead-agent/#how-to-publish-a-team-default)
   let you restore the previous version.

If the card says **Reviewer guidance**, choose **Publish guidance**.
The next reviewer sees the suggestion on a matching question and chooses
the answer for that request. You can withdraw the guidance in **Memory**.

[Set up decision memory.](/agentic/server-agent/#set-up-decision-memory)

{{< verified by="TestReviewRuleMetricPublication" file="serv/review_rules_test.go" >}}
{{< verified by="TestReviewRuleGuidance" file="serv/review_rules_test.go" >}}

## How to publish an organization default

Your administrator [sets up the teams for a metric](/agentic/server-agent/#set-up-organization-defaults).
Suppose Finance and Sales each publish a definition for monthly recurring
revenue under the name **MRR**. Their experts see **Organization proposals**
in **Inbox** and **Memory**. If one definition is missing or the calculations
differ, each team can keep using its own definition.

1. Check which team you represent and read the common calculation.
   **Check calculation** shows a current result using your access.
   **Ask DeepORG to explain** sends the metric name and formula to the
   configured models. You can skip this step.
2. Choose **Endorse for Finance** if you agree. A different person must
   endorse for Sales. **Retract endorsement** removes your team's vote.
3. Once every team has endorsed, a publisher from any of those teams can
   choose **Publish organization default**. DeepORG checks the calculation
   again before making it available.

People with access can see and check the formula in **Memory → Organization
defaults**. Chat uses it when no personal or team definition applies.
If two of your teams disagree, DeepORG still asks which to use.

Any participating publisher can choose **Withdraw organization default**
in **Memory**. This clears the endorsements and leaves team defaults in
place. If a team changes or removes its definition, the shared default
pauses until the teams agree and publish again.

{{< verified by="TestOrganizationMetricLifecycle" file="serv/metric_consensus_test.go" >}}
{{< verified by="TestOrganizationMetricWithdrawalAndReapproval" file="serv/metric_consensus_test.go" >}}

## Choose a calculation for a task or routine

Suppose your weekly report should always use Finance’s definition of
monthly recurring revenue, even when you use a different one in chat.

1. Open the task in **Tasks** or find the recurring routine in **Watches**.
2. Open **Published definition**. Pick a calculation published by a team
   or the organization. Read the formula and choose **Check and use**.
3. DeepORG checks it again each time the agent runs. A different total is
   fine. If the formula changes, disappears or fails the check, open
   **Inbox** and choose a calculation to use next. You can also select
   **Remove link** and confirm to continue without it.

Retry the task or wait for the next scheduled run. DeepORG skips any
runs that came due while it waited. This choice applies to one task or
routine. It leaves the watch trigger and your chat preferences alone.

If a task uses a team calculation and waits for someone’s answer,
sign in to continue it. DeepORG needs to check that you still belong
to the team.

A routine uses its own data access. It can keep using the approved
calculation without a live team sign-in, even if you leave the team.
Remove the link to stop that use.

{{< verified by="TestWorkMetricTask" file="serv/metric_work_test.go" >}}
{{< verified by="TestWorkMetricRoutine" file="serv/metric_work_test.go" >}}

## Threads

A thread is a persistent conversation. Threads, their messages, and their runs
are three GraphQL roots, enabled with `threads.enabled`. You can read your
own conversations in the current account. [Sharing a chat](/agentic/sharing/)
gives a teammate a separate read-only view. It does not give them access
to your conversation through these GraphQL roots. Switching the console identity
clears the open chat and unsent draft.

{{< verified by="TestPersonalMetricThreadAccountIsolation" file="serv/metric_integrity_test.go" >}}

| Root | Fields | Writes |
|------|--------|--------|
| `gj_thread` | `id title profile status channel active_run_id unread owner_ref last_message_at last_seen_at created_at updated_at` | `insert` of `title` and `profile`; `update` of `title`, `profile`, `status` (`open` or `archived`), or `last_seen_at`; `delete: true` |
| `gj_thread_message` | `id thread_id seq role content status run_id response created_at` | Read-only. Turns write messages. |
| `gj_thread_run` | `id thread_id status tokens_in tokens_out llm_calls used_skills used_memories execution_audit error created_at updated_at finished_at` | Read-only. Turns write runs. |

These roots have no nested relationships, so filter messages and runs by
`thread_id`. They are served live from the thread store rather than the system
NanoDB mirror, so query them in their own request, not alongside `gj_artifacts`
or other mirrored roots.

Open **Sources queried** on a saved answer to see which tables and fields
the agent used, including aliases and cache hits. To request `execution_audit`,
filter the run by both `thread_id` and `id`. The result can be missing or
partial. [How sharing uses this record](/agentic/sharing/#how-the-access-check-works).

### A GUI's thread queries

List the open threads, newest first:

```graphql
query {
  gj_thread(where: { status: { eq: "open" } }, order_by: { last_message_at: desc }) {
    id title unread last_message_at active_run_id
  }
}
```

Read one conversation in order:

```graphql
query {
  gj_thread_message(where: { thread_id: { eq: "th_..." } }, order_by: { seq: asc }) {
    seq role content status run_id created_at
  }
}
```

See what each turn cost and what shaped it:

```graphql
query {
  gj_thread_run(where: { thread_id: { eq: "th_..." } }) {
    id status tokens_in tokens_out llm_calls used_skills used_memories error finished_at
  }
}
```

Create, rename, archive, mark read, and delete:

```graphql
mutation { gj_thread(insert: { title: "Churn review" }) { id title unread } }
```

```graphql
mutation {
  gj_thread(where: { id: { eq: "th_..." } }, update: { title: "Churn, Q3" }) { id title }
}
```

```graphql
mutation {
  gj_thread(where: { id: { eq: "th_..." } }, update: { status: "archived" }) { id status }
}
```

```graphql
mutation {
  gj_thread(where: { id: { eq: "th_..." } }, update: { last_seen_at: "now" }) { id unread }
}
```

```graphql
mutation {
  gj_thread(where: { id: { eq: "th_..." } }, delete: true) { id deleted }
}
```

A thread reports `unread: true` when an assistant message landed after the
owner last looked. Updating `last_seen_at` with any value marks it read as of
the server's clock; the owner's own messages mark it read too. Deleting a
thread removes its messages and runs. `threads.max_per_owner` (default 500)
caps open threads; archived threads do not count.

Messages and runs cannot be written through GraphQL. A turn writes them, and a
turn starts at `POST /api/v1/agent`.

{{< verified by="TestThreadsAreGraphQLRoots" file="serv/threads_graphql_test.go" >}}
{{< verified by="TestThreadTurnRunsTheLeadOverStatelessWorkers" file="serv/lead_runner_test.go" >}}

## Bots

A bot gives the lead agent a name, goals and standing instructions. Open
**Bots** to create one or duplicate a bot you can see. You can also select
**Save as bot** in one of your chats. DeepORG drafts a definition from your
recent questions and suggests skills used in the chat. Review the draft and
remove any private details before you share it.

You can add an avatar, a description, business knowledge and up to four
conversation starters. The lead reads up to eight pinned skills on every
turn with the bot and can find other skills as needed. A bot runs with the
access of the person asking the question.

Every new chat starts with your primary bot unless you choose a specialist.
You can change the bot for one conversation. To ask another bot one question,
start the message with its name, such as `@Ops Which shipments are late?`.

Open **Bots → Capabilities** to see which specialists your organization offers.
An admin can require a bot, add it by default or let you add it yourself.
Required bots stay in your list. You decide when to use them.

### Sharing and updating a bot

A bot you create with **New bot** starts private. In a managed account, you can recommend it for sharing.
An admin reviews the submitted version and chooses the accounts or access
labels that can use it. Each pinned skill must already be available to that
audience. The **Team** filter shows bots shared with your label and
**Organization** shows bots shared across your account.

Edits to a shared bot create a private draft. The published version keeps
working until an admin approves the update. Editing a recommendation withdraws
it from review. Submit the new revision when it is ready.

Save up to five test questions with expected outcomes. You can run a question
against the draft and the published bot and compare their answers yourself.
Tests use your data access and start without conversation history or personal
memory. The model never sees the expected outcome.

When memory is enabled, open **Bots → Details** to choose what a bot can
remember about you. It starts with its own private notes. You can turn memory
off, let it read selected personal memories or let it read all your personal
memories, including future ones. If you edit a selected memory, select it
again to share the new text. A specialist saves new notes only for itself.
Other people using the same bot have their own settings and notes. Only ordinary web chats can use the personal memories you share. Routines can still use the specialist’s own notes when memory is on.
Changing these settings leaves earlier messages in the conversation.

For a shared bot built with **New bot** in your account, you can propose a correction for other users. Choose **Suggest as bot knowledge** and review the
text before you submit the draft. This copies the selected note into the
proposed definition. Your other notes and your chats stay private.

Your assigned specialists appear as `gj_artifacts` rows with `kind: "agent_profile"`.
The `content` field holds the standing instructions.

```graphql
mutation {
  gj_artifacts(insert: {
    kind: "agent_profile"
    name: "Ops"
    goals: "Help the team resolve late shipments."
    content: "Check for urgent shipments first."
  }) {
    id name tier
  }
}
```

A bot has a home thread for each person who can see it. Watches
that post to a bot use that thread.

{{< verified by="TestBotCapabilityAssignment" file="serv/bot_capability_test.go" >}}
{{< verified by="TestBotMemorySharing" file="serv/bot_capability_test.go" >}}
{{< verified by="TestAgentProfilesThroughGraphQL" file="serv/agent_profiles_test.go" >}}
{{< verified by="TestWorkspaceSkillPublication" file="serv/skill_publication_test.go" >}}

## REST actions

Use these endpoints alongside the GraphQL resources.

| Method and path | Purpose |
|-----------------|---------|
| `POST /api/v1/agent` | Start a turn. Send `instruction`, plus a `thread_id` to continue a thread. The thread's stored history replaces any `history` in the body. Include `bot_id` for a single turn in a regular web chat. Add `Accept: text/event-stream` to stream the turn. |
| `GET /api/v1/agent/runs/{id}/events` | Replay and follow a run as server-sent events. Resume with `Last-Event-ID` or `?after=N`. |
| `POST /api/v1/agent/runs/{id}/cancel` | Cancel a run, whichever replica is executing it. |
| `GET /api/v1/agent/profiles/{id}/thread` | Find or create the caller's home thread for a bot. |
| `POST /api/v1/agent/profiles/{thread_id}/draft` | Send `{}` to draft a bot from your chat. |
| `POST /api/v1/agent/profiles/{id}/test` | Run a read-only test with `revision` and `question`. |
| `GET /api/v1/agent/profiles/{id}/memory` | List your notes and sharing settings. Add `?choices=1` to list personal memories and their selection keys. |
| `POST /api/v1/agent/profiles/{id}/memory` | Send `content` to save, `forget` to remove a note or `mode` to choose `off`, `private`, `selected` or `personal`. For selected memories, include the keys in `selected`. |
| `GET /api/v1/agent/profiles/extensions` | Find bot capabilities and check which ones are assigned to you. |
| `POST /api/v1/agent/profiles/extensions` | Send the bot’s `id`, `version` and an `action` of `assign` or `unassign` to change your list. |
| `GET /api/v1/agent/profiles/publication` | Get bot recommendations and publishing audiences. |
| `POST /api/v1/agent/profiles/publication` | Recommend, approve, or change publication for a bot revision. |

```bash
curl -sS http://localhost:8080/api/v1/agent \
  -H 'content-type: application/json' \
  --data '{"instruction":"Which customers churned last month?","thread_id":"th_..."}'
```

A run's id is on `gj_thread.active_run_id` while it runs, and on each message's
`run_id`. A run keeps going if the client disconnects, so a GUI can reattach
through the events endpoint. If the replica running it stops, a lease sweep on
any replica marks the run `failed`; DeepORG never re-executes it, because it
may already have written data.

Run events carry `delegate` (the question's 1-based index) on every worker step
and `question` on the lead's own start and finish events, so a client can group
a turn's trail by question. The response's `data.delegations` lists each
question with its status, answer, and data, and `usage` counts the lead and all
of its workers.

The removed REST CRUD routes for threads, memories, and profiles (for example
`GET /api/v1/agent/threads` and `/api/v1/agent/memories`) are now the GraphQL
roots above.

## Follow-ups

The lead's `follow_up` tool (`in_hours`, `note`) schedules a one-time turn in the current conversation: when the time comes, the note is the instruction and the conversation is the history, so the lead can check whether a change took effect or a deadline passed. A conversation holds at most three pending follow-ups, at most 30 days ahead; each is a schedule watch that deletes itself after it runs. With write approvals on, a watch routine can schedule one in its own thread. A read-only lead has no `follow_up` tool, and neither does a routine that runs as the service identity.

{{< verified by="TestFollowUpRunsOnceInItsThread" file="serv/followups_test.go" >}}
{{< verified by="TestServiceIdentityRunsScheduleNoFollowUps" file="serv/service_identity_test.go" >}}

## Grounding and changes

The lead asks for a change in plain words ("Set support ticket 1's status to resolved"); it never writes GraphQL or SQL for the data agent, which writes the query from the schema the lead never sees. The lead's reply is grounded the same way a worker's is. An identifier that no
delegated question returned triggers one restatement, then an
`ungrounded_answer_fields` refusal. A question or memory repeated within one
turn is answered from the first result.

The lead delegates changes, such as creating a watch or a task or writing data,
as explicit instructions, and only after the user asked for or confirmed the
change. The worker's guards, roles, and row-level security still decide whether
the change runs. A routine's lead can propose a data change for its owner's
approval and runs none itself; without write approvals it is read-only.

Nobody is in a routine's thread to confirm a change, so a routine proposes one
by stating it. Its code looks up what the prompt's decision depends on. The
reply stage is then given the turn's own record: every answer the data agent
returned, the skills the turn loaded and the check-backs it scheduled, and
nothing the code concluded from them. It says whether the prompt calls for a
change and what the change is, in plain words. DeepORG sends that
to a data agent, which writes the mutation and holds it for approval. A stated
change the data agent does not hold is reported as such in the answer.

{{< verified by="TestUnattendedReplyThatStatesAChangeHasItSent" file="agent/lead_test.go" >}}
{{< verified by="TestUnattendedReplyWhoseStatedChangeIsNotHeldSaysSo" file="agent/lead_test.go" >}}

The lead is told which kinds of change the caller may ask for (application
data, watches, tasks, workflows, code, and DeepORG configuration), computed
from the same access check that gates the worker. It refuses a change the
caller may not make without asking for its details. A blocked reply always
carries a refusal: a delegated question's own refusal when one was refused,
or `agent_blocked` otherwise. A delegated question that failed instead makes
the reply an error. When a delegated write is held for approval, the lead's
reply is `needs_approval` and carries that approval, with DeepORG's own
sentence that nothing has changed yet.

{{< verified by="TestLeadGroundsItsAnswerInWorkerResults" file="agent/lead_test.go" >}}
{{< verified by="TestLeadAnswersARepeatedQuestionOnce" file="agent/lead_test.go" >}}
{{< verified by="TestLeadPermissionsFollowTheCallersAccess" file="agent/lead_test.go" >}}
{{< verified by="TestLeadBlockedReplyCarriesARefusal" file="agent/lead_test.go" >}}
