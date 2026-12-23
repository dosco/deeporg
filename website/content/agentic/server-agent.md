---
title: "Server-Side Agent"
description: "Let DeepORG run the catalog-first discovery loop for you and return a typed answer through one MCP tool and one REST endpoint."
nav_group: "agentic"
doc_kind: "guide"
weight: 5
---

DeepORG's built-in agent - the server-side agent - runs the catalog-first discovery loop **inside DeepORG** and exposes it as a single MCP tool, `ask_graphjin_agent`, and a single REST endpoint, `POST /api/v1/agent`. Instead of your client chaining `query_catalog` → `query_catalog(id)` → `validate_where_clause` → `execute_saved_query` itself, you send one instruction and DeepORG discovers, validates, executes, and returns a typed, evidence-backed answer.

With `agent.lead.enabled` on (the default in `dev` and `agentic` modes), the [lead agent](/agentic/lead-agent/) holds the conversation, your skills and your memories. It sends this loop self-contained questions. In a regular console thread, a direct question about a [personal metric](/agentic/lead-agent/#personal-metrics) can run its calculation without calling a model. This page describes the data worker behind it.

It is enabled by default in `dev` and `agentic` modes. Use it when you want DeepORG to orchestrate discovery in one caller-scoped, auditable call; use the [MCP tools](/agentic/mcp/) directly when you want to drive the loop step by step yourself. Production mode keeps its existing opt-in behavior.

## Try it in five minutes

The coffee-roastery demo ships with data, workflows, source code, and the agent wired up:

```bash
# with OPENAI_API_KEY, ANTHROPIC_API_KEY, or GOOGLE_API_KEY in ./.env the demo
# switches into agentic mode and enables the built-in agent automatically
deeporg serve --demo --path examples/coffee-roastery
```

Then hand it a question:

```bash
curl -sS localhost:8080/api/v1/agent \
  -H 'content-type: application/json' \
  -d '{"instruction": "What production work should we prioritize next?"}'
```

The answer comes back as typed JSON - `status`, `answer`, `data`, `evidence`, `actions`, `next` - grounded in the discovery the agent actually performed on this run. The same conversation is available as a chat page in the built-in web console at `localhost:8080/agent`, streaming one action event per tool call as the agent works.

Agent chat also renders response notices as actions. Open tasks can be pinned
above the composer, which sends their `task_id` on later turns; watch, failed
verification, and annotation-draft notices link directly into
[Mission Control](/agentic/mission-control/).

More verticals - a zero-Docker SaaS ops demo, a corrugated-box plant with JWT roles, a PCB fab spanning eight sources - are on the [demos page](/start/demos/).

Once the agent answers a useful question, use [DeepORG Eval](/agentic/evaluation/)
to turn that confidence into a repeatable release check. It verifies the answer,
the database-side method, the required behavior, and safety across repeated runs.
The same contract is published across vendors in [DeepORG](/benchmarks/deeporg/).

## Configure it

`agentic.yml` loads when the environment is agentic. The agent itself needs no feature toggle:

```bash
GO_ENV=agentic deeporg serve --path ./config
```

```yaml
# agentic.yml (provider overrides are optional)
agent:
  provider: openai
  model: gpt-4.1-mini
  api_key_env: OPENAI_API_KEY
```

See the [Config Reference](/reference/config-reference/) for all options.

## How it works

The agent is an RLM (reasoning-with-code) loop, not a tool-calling loop. The model **writes JavaScript** that calls the discovery and execution tools as runtime globals inside a sandbox — `query_catalog({...})`, `graphql_help({...})`, `validate_where_clause({...})`, `execute_graphql({...})`, and `final({...})`. Saved queries appear in the catalog as approved definitions: the agent reads one and runs its GraphQL, or its own adaptation, through `execute_graphql`. DeepORG runs that code, feeds results back, and the typed result is parsed from the model's `key: value` output. The sandbox is goja, a JavaScript interpreter embedded in the DeepORG process - no external runtime is involved.

This means the model must be **good at code generation** and follow the typed output contract. It does not need provider function-calling. Ax requests structured JSON for each typed stage; DeepORG uses strict `json_schema` by default and offers a `json_object` compatibility mode for OpenAI-compatible endpoints whose strict decoder is unreliable (see [OpenAI-compatible endpoints](#openai-compatible-endpoints)).

Every answer is grounded in observed evidence. Go-side protocol guards enforce the catalog-first contract — for example a write may only run after the target table's detail has been inspected — and downgrade an `answered` result to `blocked` (with evidence) when a required step was skipped. Models cannot talk their way past the guards; only real tool results count.

### Semantic-aware catalog exploration

When [semantic catalog search](/configure/discovery-semantic-search/) initializes
successfully, DeepORG adds private search guidance to the RLM prompt. The
automatic first step stays exactly the same: the full user instruction is sent
to `query_catalog` with explanations before the model runs. The added guidance
tells the agent to formulate short business-intent phrases, treat similarity
matches as candidates, inspect card IDs, and use only catalog-returned
relationship paths as join evidence.

If that seed is missing an endpoint, verified path, or required column detail,
or is empty or materially ambiguous, the agent may use one private coverage
batch containing two or three diversified phrases. DeepORG embeds all cache
misses in one Ax request and ranks the phrases independently; it does not gain
breadth from concurrent tool calls. Exact identifiers stay pinned, one result
per phrase is reserved for coverage, and real caller-visible relationship paths
are added after rank fusion. Retrieval metadata tells the model when the index
is warming or the whole batch fell back to lexical search.

This private `searches` argument is not part of the public MCP
`query_catalog` schema. When semantic search is disabled or fails to initialize,
the agent keeps its existing prompt and tool contract.

{{< verified by="TestSemanticCatalogGuidanceAndToolSchemaAreConditional" file="agent/semantic_catalog_test.go" line="11" >}}
{{< verified by="TestSemanticCoverageProtocolValidationAndOneBatchLimit" file="agent/semantic_catalog_test.go" line="82" >}}
{{< verified by="TestSemanticAgentInspectsCoveragePathBeforeExecution" file="agent/semantic_catalog_test.go" line="167" >}}

## Access Controls

There are no per-request agent modes. The server-side agent always receives the same internal runtime tools, including `execute_graphql`, and Go protocol guards enforce the catalog-first contract before execution. Core roles and row-level security still decide what the caller can actually read or write.

Only an admin changes the configuration: databases, who can read which table, roles, the model and the MCP settings. An admin makes a change in the console's admin pages, with the `deeporg` command on the server, or in the config files, or asks the agent for it. When an admin asks, the agent does not make the change itself. The server checks the change and sets it aside as an approval that shows exactly what would change, with passwords and keys hidden, and the change is made only when an admin approves it in the console. If the configuration changed after the agent proposed the change, the approval is refused and the agent has to propose it again. For someone who is not an admin, the agent does not see the configuration at all: its catalog shows no settings and no recipes for changing them, and a request for a change gets a plain no, with nothing set aside. The server enforces this whatever the agent was told. For an admin, the agent can also read the settings, with passwords and keys hidden.

{{< verified by="TestAgentConfigChangeIsHeldUntilTheAdminApproves" file="serv/agent_config_guard_test.go" line="83" >}}
{{< verified by="TestOnlyAdminsSeeConfigurationInTheCatalog" file="serv/agent_config_guard_test.go" line="195" >}}

Use `agent.read_only: true` as the operator kill-switch when the agent should never write. In read-only mode, the agent rejects mutations before execution. With `agent.read_only: false`, mutations may still be blocked by the caller's role, source/table `read_only` policy, row-level security, or missing protocol evidence.

The public MCP `execute_graphql` tool is separate from the server-side agent's internal runtime global. It appears in `tools/list` only when `mcp.allow_raw_queries: true`; `ask_graphjin_agent` can remain the single MCP front door while it orchestrates its own guarded internal calls.

## Role-aware guidance

The agent is caller-aware. From the request's identity it derives a capability profile limited to fixed `gj_*` system roots—never application tables—and gives the model every guide that profile permits. The 14 flat guides cover data discovery/aggregation/write, code read/write, workflow discovery/execution/authoring, watch inbox/lifecycle, declared-task read/write, admin inspection, and proposing configuration changes for an admin's approval.

The data guides (discovery, aggregation and write) are in every prompt. The others are listed by name and a one-line summary, and the model loads one when a question needs it, for example the watch guide when it is asked to set up a watch. There is no router that picks guides from the question's wording. Global read-only posture removes every write guide. Workflow, watch, and admin guides are listed only when their roots are visible; admin guides also require the admin role. A question can use more than one guide.

Skills only shape the guidance the model sees. **They never grant access.** DeepORG core roles and row-level security decide what the agent can read and change. Ax's `used(...)` primitive supplies self-reported usage telemetry; it cannot change authorization.

For standing requests, the watch skills apply the two-axis decision in [Choosing Watches, Flows, and Workflows](/agentic/watch-automation/): deterministic versus semantic/noisy, and notification versus an explicitly requested action. The agent may propose an action watch, but a protocol guard prevents it from creating/changing and approving that autonomous action in the same run.

{{< verified by="TestAllowedSkillsCapabilityMatrix" file="agent/skills_test.go" line="73" >}}
{{< verified by="TestRunPassesOnlyCapabilityFilteredConstructorSkills" file="agent/skills_test.go" line="194" >}}

## Request and response

Request fields: `instruction` (required), and optional `context`, `namespace`, `task_id`, `max_steps`, `return_trace`. A retained open or verifying [declared task](/agentic/tasks/) warm-starts the request and journals its result; it never grants access or satisfies evidence guards.

Response fields: `status` (`answered` | `needs_clarification` | `blocked` | `error`), `answer`, and optional `skills`, `skill`, `data`, `evidence`, `actions`, `next`, `refusal`, `notices`, `errors`, `usage`, `trace`, `trace_id`. `skills` contains the guides Ax reported through `used(...)`; deprecated `skill` is the first used ID through v3. `usage` is derived from Ax `GetUsage()` plus its merged stage chat logs and includes provider-neutral prompt, completion, total-token, and model-call counts when the provider reports them. DeepORG also writes those aggregate counts to the structured `GraphJin agent usage` log and agent trace attributes; prompts and answers are never added to that usage log.

### REST

```bash
curl -sS http://localhost:8080/api/v1/agent \
  -H 'content-type: application/json' \
  --data '{"instruction":"What production work should we prioritize next?"}'
```

### MCP

```json
{
  "name": "ask_graphjin_agent",
  "arguments": {
    "instruction": "What production work should we prioritize next?"
  }
}
```

{{< verified by="TestAskGraphJinAgentMCPSchema" file="serv/agent_handler_test.go" line="641" >}}

### Streaming and status

The REST endpoint streams progress when called with `Accept: text/event-stream`: `action` frames as the agent works, then a `result` frame with the full response and a `complete` frame. A thread turn also streams the lead's reply as it is written, in `delta` frames carrying `{text, reset}`; they are provisional and not stored, so a reconnecting client gets the actions and the result, and the result's answer is final. MCP callers that pass `_meta.progressToken` receive `notifications/progress` events per action. `GET /api/v1/agent/status` reports server-model readiness; the built-in web console uses that result to decide whether to offer the chat page.

## Structured refusals

A `blocked` response is machine-actionable, not prose. It carries a `refusal` object: a stable `code` (`access_unauthorized`, `capability_disabled`, `artifact_kind_locked`, ...), the `blocked_action`, evidence-backed `because` reasons, ordered `unblock` steps (each names a tool and args, filtered to the caller's visible capabilities so nothing hidden leaks), a `lawful_alternative` for when unblocking is impossible, and the `policy_final` / `retryable` pair. A calling agent should execute the unblock steps and retry only when `retryable` is true; `policy_final` means stop and escalate to an operator. The contract is discoverable at runtime with `query_catalog(id: "help:refusals")`.

## Autonomy, notifications and budgets

`agent.autonomy` lets a held write run at once when a rule covers every action it takes on its table and the dry run changed no more rows than the rule allows: `notify` runs it and tells the owner, `auto` runs it and records it, and anything else still asks. Every such write is recorded as an approval decided by its rule. API calls cannot be tried in a rolled-back transaction, so they always ask.

{{< verified by="TestAutonomyRunsAllowedWritesAndRecordsThem" file="serv/approvals_test.go" >}}

A proposed change can carry `expect`: a read query, the number to read from it, and what that number should do within a window. DeepORG measures it before the change, checks it again once the change has run and the window has passed, records `hit` or `miss`, notifies the owner, and on a miss starts a turn so the agent can look into it. `GET /api/v1/agent/reliability` tallies how the caller's changes turned out, per routine, saved agent and kind of change.

{{< verified by="TestApprovedChangeIsCheckedAgainstItsExpectation" file="serv/outcomes_test.go" >}}

`gj_notification` and `/api/v1/notifications` carry what a person needs to know while away — a change waiting for approval, a routine's answer, a stopped run, a task check — with a live stream at `/api/v1/notifications/stream`. The console's Inbox shows them.

{{< verified by="TestNotificationStreamFollowsNewNotifications" file="serv/notifications_test.go" >}}

`agent.budgets` caps model tokens over a rolling day per person and per routine, on by default in agentic mode. A run over a cap is refused as `blocked` with `budget_exceeded`, and the owner is told.

{{< verified by="TestBudgetRefusesRunsOverTheDailyCap" file="serv/budgets_test.go" >}}

## Personal metric API

With threads and memory enabled, `GET /api/v1/agent/metrics` lists the
signed-in user's [personal metrics](/agentic/lead-agent/#personal-metrics).
The response includes `writable` and a list of active definitions under
`metrics`. Each definition has a revision `id` and a check question.

To save a definition, send JSON to `POST /api/v1/agent/metrics`.

```json
{"action":"learn","correction":"Define MRR as sum mrr_cents on subscriptions where status = active"}
```

The server returns the definition, its current value and its revision ID.
Repeating the same request keeps the original revision. Trying to create a
different calculation with the same name returns HTTP 409.
To correct a chat answer, include its `message_id`. If the answer used a
personal metric, the server checks the revision that produced the answer.
To edit a definition directly, include its current `id` and keep the same
metric name. Both kinds of edits return HTTP 409 if the revision has
changed. Fetch the list and review the latest calculation before retrying.
Use the same endpoint to check the current revision or undo it.

```json
{"action":"check","id":"<revision id>"}
```

```json
{"action":"undo","id":"<revision id>"}
```

{{< verified by="TestPersonalMetricChatAndManagement" file="serv/metric_test.go" >}}

## Team suggestion API

For deployments using `sources`, DeepORG reads group names from verified
identity claims. This example limits contributions to two groups and
requires three different people to contribute the same rule.

```yaml
identity:
  group_claims: [departments]
memory:
  enabled: true
  metric_teams: [Finance, Sales]
  metric_suggestion_threshold: 3
```

The default claim is `groups`. An empty team list allows verified
groups except those reserved for publishing. Team names must match the claim exactly. The threshold defaults
to three and must be at least two. The account and namespace each limit
who can see or contribute to a suggestion. If any source or system root
uses account-scoped access, the sign-in must include the account claim
to enable team suggestions. A new sign-in can change which
teams you see. DeepORG checks existing contributions when the owner next
uses metrics with updated claims and write access. It does not poll an
external directory.

`GET /api/v1/agent/metrics` includes `teams`, `threshold`, `can_share` and
`suggestions`. The `shared_with` field on a personal metric lists where you
contribute it. Each suggestion has an `id`, `team`, `name`, `calculation`
and `contributors`. A chat offer returns `needs_clarification` with IDs
in `evidence.metric_suggestions`. Fetch the current list before displaying
calculations in an older thread.

Send one JSON object per request to `POST /api/v1/agent/metrics`.

| Action | Example request |
| --- | --- |
| Contribute a personal revision | `{"action":"share","team":"Finance","id":"<revision id>"}` |
| Withdraw that revision | `{"action":"withdraw","team":"Finance","id":"<revision id>"}` |
| Calculate using your access | `{"action":"preview","id":"<suggestion id>"}` |
| Save your own copy | `{"action":"adopt","id":"<suggestion id>"}` |
| Dismiss for yourself | `{"action":"dismiss","id":"<suggestion id>"}` |

The server checks membership, agreement and data access again on each
decision. HTTP 409 means you should reload the list. HTTP 403 means the
requested change is unavailable to you.

{{< verified by="TestCommunityMetricJWTAndHTTP" file="serv/metric_community_test.go" >}}

### Publishing team defaults

Add `metric_publishers` to your existing `memory` settings to let domain
experts [review and publish definitions](/agentic/lead-agent/#how-to-publish-a-team-default).
By default nobody can publish. This example requires both Finance and
Accountants in the caller's verified groups. An admin role alone gives
no publishing access.

```yaml
memory:
  enabled: true
  metric_teams: [Finance, Sales]
  metric_publishers:
    - team: Finance
      group: Accountants
```

The two group names must be different. Each grant applies within the
caller's account and namespace. A publisher needs permission to change
memory. The same publisher may endorse and publish. Removing a grant
leaves published definitions in place.

`GET /api/v1/agent/metrics` returns `team_defaults` for readers and
`publishing_teams` and `reviews` for publishers. Each review lists the
candidates and any pending endorsement, current default and previous
default. Send the review's `version` with each decision. It starts as an
empty string. After a change, reload the review to get the latest IDs
and version. A stale version returns HTTP 409.

| Action on the metrics endpoint | Example POST body |
| --- | --- |
| Preview a proposal | `{"action":"preview_review","team":"Finance","id":"<candidate id>","version":""}` |
| Endorse it | `{"action":"endorse","team":"Finance","id":"<candidate id>","version":""}` |
| Publish it | `{"action":"publish","team":"Finance","id":"<pending id>","version":"<version>"}` |
| Cancel an endorsement | `{"action":"cancel_endorsement","team":"Finance","id":"<pending id>","version":"<version>"}` |
| Check a published calculation | `{"action":"check_default","team":"Finance","id":"<current id>"}` |
| Remove the default | `{"action":"unpublish","team":"Finance","id":"<current id>","version":"<version>"}` |
| Restore the previous calculation | `{"action":"rollback","team":"Finance","id":"<previous id>","version":"<version>"}` |

Chat returns the selected team and revision in `evidence.team_metric`.
When teams disagree, the response includes `evidence.metric_choices`.
Check each revision against the current `team_defaults` before showing
its formula. When someone clicks a button, send the selected team's
revision with the reply to `POST /api/v1/agent`.

```json
{"thread_id":"<thread id>","instruction":"Use Finance","metric_choice_revision":"<selected revision>"}
```

The server checks membership, access and the latest clarification in
that thread. If the choice has changed, ask the original question again.
Someone typing a team name directly can still reply without a revision.

{{< verified by="TestTeamMetricPublisherJWT" file="serv/metric_publication_test.go" >}}
{{< verified by="TestTeamMetricWithdrawalAndReview" file="serv/metric_publication_test.go" >}}

## OpenAPI description

`GET /api/v1/openapi.json` describes every agent endpoint that is switched on — ask, status, run events and cancel, profile home threads, approvals, personal metrics and feedback — beside the saved-query REST endpoints, as OpenAPI 3.1. The schemas come from the server's own Go types, and a test checks that real responses validate against them, so a client generated from the spec matches what the server sends. The console's API page renders it.

{{< verified by="TestAgentOpenAPISchemasAcceptWhatTheServerSends" file="serv/agent_openapi_test.go" >}}

## Display hints

An answered reply carries `display`, built from the compiled query and the schema rather than the model's text: for each result root, a suggested `kind` (`value`, `bar`, `line` or `table`), typed `columns` with a `role` (`key`, `reference`, `measure`, `time`, `text`) and any `aggregate`, and the `rows` themselves (at most 50). A text column whose every value is an ISO 8601 date counts as `time`. A GUI can lay out the data behind an answer without guessing which numbers are measures or which column names the rows, and the built-in console draws bar and line hints as charts under the answer.

{{< verified by="TestDisplayKindFollowsTheColumnRoles" file="agent/display_test.go" >}}

## Set up human reviews

Enable the lead, private threads and a writable artifact store. Give each
destination a name and a group from your identity provider. This example
lets people in Operations send a question to Support. A different person
in Support leads can answer it.

```yaml
identity:
  group_claims: [departments]
review_routes:
  - name: Support
    group: Support leads
    requester_group: Operations
    subjects: [ticket escalation, response deadlines]
    workflows: [sla_breach_check]
  - name: Finance
    group: Finance leads
    subjects: [monthly recurring revenue, invoice collections]
```

Omit `requester_group` to let everyone who can use reviews ask that group.
A role or a team name typed into chat gives no review authority. Existing
approval and publication requests appear even without configured groups.

DeepORG can use an exact subject phrase, a workflow the requester can
see, or a published definition from a team with the same name. It can
also recognize a question the same person got answered before. It
leaves conflicting matches for the requester to resolve.

To have a small decision model consider less obvious matches, add
the following settings to the server configuration. Put the key in
`TYPESAFE_API_KEY` on the server.

```yaml
agent:
  selection:
    reviews: true
    provider: typesafe
    model: jev-latest
    api_key_env: TYPESAFE_API_KEY
    startup_budget_ms: 2000
```

`agent.selection.reviews` is off by default and independent of catalog
selection. With it on, the decision model can see a proposed question
and the eligible subjects, workflow names and metric names. When a
reviewer asks it to match a note, it receives the note, question and
choices. It cannot see the original chat or contact anyone. If it times
out, the user can choose manually. With it off, the lead model can still
suggest a team or a choice when someone asks.

In a private web thread, `review.id` on a reply lets the requester prepare
a question. `review.route`, `review.question` and `review.options` can
supply a draft. Check `review_routes` and optional `review_rankings` on
the agent status endpoint for the current user.

Use the signed-in person's GraphQL endpoint for the shared Inbox.

```graphql
query Inbox {
  gj_review {
    id kind direction title status actions version detail thread_id expires_at
  }
}

mutation Decide($id: String!, $input: json!) {
  gj_review(where: { id: { eq: $id } }, update: $input) {
    id status version detail
  }
}
```

Use the draft ID and send `action` set to `send`, the stored assistant
`message_id`, `route`, `question` and `options`. Use an empty array for
a written answer or two to six choices for a decision. The original goal
comes from the private thread.

To ask for a suggestion before sending, use `recommend` with the same
`message_id`, `question` and `options`. Look for `detail.route`,
`detail.reason` and `detail.alternatives`. A missing route means the
requester needs to choose.

The owner can see `detail.task_id` and `detail.watch_id` for questions
linked to a task or a recurring routine. In a private routine draft,
use `detail.draft` and `detail.message_id` to edit and send the question.
The owner can dismiss the draft with `cancel`. Repeated events link to
the same question through `review_id` in their delivery receipts.
If `detail.source_unavailable` is true, check the original task or routine
before asking again.

A routine can prepare a draft when it runs as the owner without a saved
agent profile. It can suggest only destinations that have no
`requester_group`. The signed-in owner chooses who receives the question.
An administrator's routine that already uses a service account can also
draft in the saved agent's home chat. One-time follow-ups are excluded.

On later actions, include the current `version` as `expected_version`.
For example, send `{"action":"answer","value":"Severity first","expected_version":"…"}`
from the reviewer's session. Use only the actions returned for that user
and reload after a change. By default, a question becomes `ready` when
answered. The owner's console sends `continue` to run the remaining
read-only work with fresh permissions. If `detail.manual_only` is true,
wait for the owner to choose **Continue in chat**. A failed run keeps
the decision for a retry. Query by `thread_id` to include completed
questions and their history.

### How to allow a background read

DeepORG can check a local account directly while the owner is away.
For an external account, an operator can add a top-level setting to
the server configuration.

```yaml
review_delegations:
  - user_id: "report-owner"
    account_id: "north"
    role: analyst
```

Each entry must match the signed-in owner and role. Include `namespace`
if the server uses one. Omitted values match only empty values. Remove
the entry on every server when the person's access ends. DeepORG cannot
check for changes at your identity provider while the person is away.
Teams that require `requester_group` always need a live session.

The owner still grants permission for each sent question. If the
`actions` list includes `delegate`, show which account DeepORG will use
from `detail.background_as`. Send `delegate` with `expected_version`
and the exact `detail.background_offer` as `target`. Use `revoke` before
the read begins to withdraw consent. Redirecting clears consent too.

With permission, the answer enters `queued`. DeepORG checks access again
and saves the result in the original chat. For a service read it checks
that the administrator, saved agent and service account are still
authorized. If a check fails, the answer stays available for the owner.
A background read cannot approve a change or close a task.

{{< verified by="TestReviewBackgroundRevalidation" file="serv/review_background_test.go" >}}

### How reviewers can compare answers

An eligible reviewer can send `compare` with `expected_version` to get
a private read-only assessment in `detail.text`. For a choice question,
`match` takes a note in `value` and may return a suggested `detail.choice`.
Both leave the review open. Only a separate `answer` sends the decision.

Saved rankings and simple sums by status can run without a model call.
For example, ask “What is the total mrr_cents for each option?” and
offer “Only active subscriptions” and “Active and past_due subscriptions”.
DeepORG checks the table and columns and calculates each total under the
reviewer's current permissions. It shows which statuses went into each
total. A data agent can investigate more open-ended questions.

The view also shows held writes, configuration changes, watch flows and
actions, and team definitions. Each keeps its existing checks. Only the
owner can approve a held write. Configuration changes also require admin
access. Each watch part keeps its own approval, and endorsing a definition
still leaves the decision to publish it open.

{{< verified by="TestReviewStatusTotals" file="serv/review_assist_test.go" >}}
{{< verified by="TestReviewRecommendationScope" file="serv/review_assist_test.go" >}}
{{< verified by="TestReviewNativeApproval" file="serv/human_review_test.go" >}}
{{< verified by="TestReviewNativeConfig" file="serv/human_review_test.go" >}}
{{< verified by="TestReviewNativeMetric" file="serv/human_review_test.go" >}}
{{< verified by="TestReviewNativeWatch" file="serv/human_review_test.go" >}}

## Set up decision memory

Sharing is off until you add `rule_team` to a review route. Enable
memory and name the team and its publishers. For example, add these
settings to a server that already supports human reviews.

```yaml
identity:
  group_claims: [departments]
memory:
  enabled: true
  metric_teams: [Finance]
  metric_suggestion_threshold: 3
  metric_publishers:
    - team: Finance
      group: Accountants
review_routes:
  - name: Finance
    group: Finance leads
    rule_team: Finance
```

A Finance member can contribute a completed multiple-choice decision.
Three different requesters must share the same question and choices
before an expert sees a proposal. The minimum is two. The expert must
belong to Finance, Finance leads and Accountants. The same person can
endorse and publish in separate steps.

DeepORG keeps accounts, namespaces, routes and workflow versions separate.
Questions with extra context and decisions made under a service identity
stay out of the queue. A model can help write a note. The service derives
the calculation from the agreed choice and checks it against your database.
A simple sum for one status can become a chat definition. Other decisions
can guide a human reviewer.

Use `gj_review` with `kind` equal to `decision` for the requester's history
or `rule` for the expert queue. Send the current version with every change.
[Walk through a proposal in the console.](/agentic/lead-agent/#how-to-review-a-proposed-rule)

{{< verified by="TestDecisionMemoryConsentScopeAndReplay" file="serv/review_rules_test.go" >}}

## Set up organization defaults

Choose which teams must agree on a metric. Each team needs a publisher
group. In this example, a Finance publisher must belong to both Finance
and Accountants. A Sales publisher must belong to Sales and Sales leads.

```yaml
identity:
  group_claims: [groups]
memory:
  enabled: true
  metric_teams: [Finance, Sales]
  metric_publishers:
    - team: Finance
      group: Accountants
    - team: Sales
      group: Sales leads
  organization_metrics:
    - name: MRR
      teams: [Finance, Sales]
```

Use the same name on each published team definition. DeepORG checks that
the sources, columns, filters and units match. Every team must endorse
through a different person. An administrator has to meet the same group
requirements to vote. Leaving out `organization_metrics` disables sharing
across teams.

The default applies within one account and namespace. Private chats
run the calculation with the reader's current permissions. Reviewers
see which teams have endorsed. Individual votes, private answers and
preview amounts stay out of the published definition.

Use `gj_review` with `kind` equal to `consensus` for these proposals.
[Follow the review steps in the console.](/agentic/lead-agent/#how-to-publish-an-organization-default)

{{< verified by="TestOrganizationMetricConfig" file="serv/metric_consensus_test.go" >}}
{{< verified by="TestOrganizationMetricAccess" file="serv/metric_consensus_test.go" >}}

## Let owners choose published calculations

Enable memory, threads, artifacts and notifications along with tasks
or watches. Give owners read and update access to `gj_review` and the
corresponding `gj_task` or `gj_watch`. The agent must allow updates.
The person choosing a calculation needs access to its published
definition. The identity running the task or routine needs data access
for every check.

A routine runs as its owner or delegated service. It has no live team
sign-in. The owner’s choice authorizes the exact calculation on that
routine even if their external group membership changes. Remove the link
or withdraw the publication to end that use. The watch still checks
its usual trigger.

[Follow the steps in the console.](/agentic/lead-agent/#choose-a-calculation-for-a-task-or-routine)

{{< verified by="TestWorkMetricRoutine" file="serv/metric_work_test.go" >}}

## Workflow checkpoints

A checkpoint lets two deployed JavaScript files share one team decision.
Use the existing review group, thread store and workflow permissions.
The owner must be able to start workflows, create a thread and read
and update reviews. Personal copies cannot replace either file.

In `dunning_review.js` put the following directive on one line before the
code, after any workflow metadata. Return only the JSON the next step needs.

```js
// @deeporg-checkpoint {"next":"dunning_resolution","route":"Finance","question":"How should we handle failed invoices after three or more attempts in this batch?","options":["Escalate to the account manager","Hold for Finance"]}
function main({ invoices }) {
  return invoices.filter(i => i.status === "failed" && i.attempts >= 3).map(i => i.id)
}
```

In `dunning_resolution.js`, read the saved result and the confirmed choice.
The two scripts run separately and have no access to tools. Each must
return a non-null JSON value of at most 12 KiB. The next step also receives
`choice_index`, starting at zero, and `execution_id`.

```js
// @deeporg-resume
function main({ state, answer }) {
  return { invoices: state, recommendation: answer }
}
```

Start from [Workflows in the console](/agentic/lead-agent/#when-a-workflow-pauses-for-a-team)
or send this mutation as the owner.

```graphql
mutation StartCheckpoint($input: JSON!) {
  gj_workflow_execution(insert: $input) { id status result_json error }
}
```

```json
{"input":{"workflow_name":"dunning_review","checkpoint_key":"batch-104","variables":{"invoices":[{"id":104,"status":"failed","attempts":3}]}}}
```

The response includes the private draft’s `review_id` and `thread_id`
in `result_json`. An optional `task_id` links an active task.
Use `send_workflow` with the current `expected_version` to send the
declared question. Use the usual review actions to answer and continue.
An approved workflow watch uses the event ID as its key. Each distinct
event creates its own draft.

The owner can read `detail.workflow.receipts` on `gj_review`.
DeepORG reserves each step before running it. Retry the same input
with the same `checkpoint_key` to find the original review. A changed
file or different input invalidates the request. If a step started and
its outcome is uncertain, inspect the receipt and chat before creating
another run. Deleting the thread removes the saved state and review.
A record of the hashes, time and status remains to prevent replay.

{{< verified by="TestWorkflowCheckpointRestartAndReplicas" file="serv/workflow_checkpoint_test.go" >}}

## Write approvals

With `agent.write_approval: required`, the default in agentic mode, the agent never changes application data, calls a write API or pauses, edits or deletes an existing watch on its own. A new watch you asked for is created at once. DeepORG dry-runs the write in a transaction it rolls back, stores it as a pending approval, and replies `status: "needs_approval"` with an `approval` object: `id`, `hash`, a one-line `summary`, the exact `query` and `variables`, a `preview` of the rows it would change, and `expires_at`. The answer is DeepORG's own sentence saying nothing has changed yet. The user then approves or rejects it with `gj_approval(where: { id: { eq: "..." } }, update: { decision: "approve", expected_hash: "..." })` or `POST /api/v1/agent/approvals/{id}`, and only that exact query runs, once, as the person who asked. The agent itself can never write `gj_approval`. Sources a dry run would really affect, such as APIs, NanoDB and warehouses, are held without a preview.

{{< verified by="TestDecideApprovalRunsTheExactWriteOnce" file="serv/approvals_test.go" >}}
{{< verified by="TestApprovalHoldsTheWriteAndTheEngineWritesTheAnswer" file="agent/approval_test.go" >}}

## Task and watch notices

Declared tasks keep themselves visible through owner-scoped response notices.
`task_open_unlinked` lists active tasks when a run is not task-bound,
`task_context_loaded` confirms warm-started context, and `task_verify_failed`
reports a declared saved-query check that left its task open. Notice IDs are
correlation hints only; callers must still use the task roots, and a
task ID never grants access. See [Declared Tasks](/agentic/tasks/) for the full
lifecycle. `annotations_unshared` similarly lists bounded owner-only catalog
annotation drafts. The agent can draft one, but it cannot approve a new or
edited note in the same run; see [Catalog Annotations](/agentic/annotations/).
The built-in console renders these notices defensively, including unknown future
kinds; see [Mission Control](/agentic/mission-control/).

When the caller has unreviewed [watch events](/agentic/watches/), agent responses include a `notices` entry with kind `watch_events_unseen`, a count, and `watch_ids` scoped to the caller's owner/account identity. MCP clients can subscribe to `graphjin://watch-events/unseen/{watch_id}` for watch-specific push signals, while the aggregate `graphjin://watch-events/unseen` resource remains readable as the owner/account-wide recovery path. Resource notifications identify a changed resource but do not contain the full event payload.

## Server-owned model selection

DeepORG always uses the provider, model, and credential environment variable
configured under `agent`. If the configured credential is missing,
`ask_graphjin_agent` fails closed with `model_credentials_required`; REST
reports the same missing-credentials state, and a watch flow delivers its raw
event with that code.
The removed `agent.sampling` setting is rejected with migration guidance.

## OpenAI-compatible endpoints

Point the agent at any OpenAI-compatible chat-completions endpoint (vLLM, Ollama's OpenAI endpoint, OpenRouter, Together, LM Studio, Groq, …) with `base_url`:

```yaml
agent:
  provider: openai-compatible # third-party endpoints; `openai` is official OpenAI
  model: <model-name>
  api_key_env: OPENAI_API_KEY # must hold a non-empty value (a dummy is fine for keyless local endpoints)
  base_url: https://your-endpoint/v1
  structured_output_mode: auto # auto | native | function | json_object
  service_tier: auto # auto | standard | flex | priority
  rate_limit:
    requests_per_minute: 60
    tokens_per_minute: 100000
```

Because the loop is driven by generated code rather than provider tool-calling, the practical requirement is a model that codegens well — not one with native function-calling support.

`agent.provider` names an Ax **deployment profile**, and `agent.model` selects a model within it. The profile owns the endpoint, authentication, capabilities, and per-model rules, so pointing DeepORG at a different deployment is a configuration change rather than a code change:

```yaml
agent:
  provider: vertex-ai
  model: google/gemma-4-26b-a4b-it-maas
  api_key_env: VERTEX_AI_TOKEN
  base_url: https://REGION-aiplatform.googleapis.com/v1beta1/projects/PROJECT/locations/REGION/endpoints/openapi
  structured_output_mode: auto
  service_tier: auto
```

Deployments differ in which structured-output mechanisms they support, and `auto` takes the one the profile and model rule have verified for that pairing. Set `native`, `function`, or `json_object` to override it; an explicit mode the deployment cannot serve fails before a request is sent.

## Rotating keys and switching providers live

The agent builds its model client on every request. Changing the key or the
provider therefore needs no restart and no schema reload.

Use a key file in place of an environment variable, and rewrite the file to rotate the key:

```yaml
agent:
  provider: openai
  model: gpt-4.1
  api_key_file: /run/secrets/agent/openai.key # read on every request; not with api_key_env
```

To switch provider, base URL, or key source, an admin patches them through
`gj_config`. The next request uses the new values:

```graphql
mutation {
  gj_config(id: "current", update: {
    mode: "apply",
    serv: { agent: { provider: "anthropic", model: "claude-sonnet-5-5", api_key_file: "anthropic.key" } }
  }) { applied reload_mode errors_json }
}
```

A runtime key file must be in the directory of the configured
`api_key_file`, and a runtime `api_key_env` must end in `_API_KEY`. Without
these limits, a config write could send any secret on the host to any
`base_url`. A bad provider or a missing key fails the next request closed.
`GET /api/v1/agent/status` reports `api_key_configured` from the file as it
is at that moment.

## Fast catalog discovery and skill selection

An optional Ax decision stage prepares catalog evidence and skill guides before
the main agent runs. It searches independently of the keyword seed, ranks
starting roots before supporting columns, and fetches relevant schemas, relationship
dependencies, and documentation. The existing agent
retains discovery tools for gaps and corrections.

```yaml
agent:
  selection:
    enabled: true
    mode: both # both | catalog | skills
    provider: typesafe # any Ax profile supporting decision evidence
    model: jev-latest
    api_key_env: JEV_API_KEY
    startup_budget_ms: 2000
    concurrency: 4
    context_bytes: 98304
```

The feature is disabled by default. The selector has its own model configuration;
it does not inherit the execution model. Ax handles provider-specific decision
APIs. An unfinished or failed guide decision retains all permitted guides;
catalog failures preserve completed guide selection and successful detail reads.
Ordinary exact-detail calls reuse prefetched facts locally after catalog revision
checks. A compact, ranked list of prepared schema references reaches the prompt;
table references include up to 32 real column names, within a 4 KiB total
projection. Supporting contracts remain available in runtime context. The agent
can author its query without a separate turn printing IDs or known columns.
Loading fewer guides does not remove caller capabilities: the agent can
load another permitted guide during execution. Selected guides reach both the
initial context stage and the executor, so early tool execution follows the same
computation and syntax rules.

After prefetch, a separate decision checks starting roots against the exact
requested scope using table and workflow metadata. Matching roots take priority
over related shortcuts; an added filter or limited row page cannot stand in for
a requested full-scope aggregate. The digest
reports `scope_match` when checked. Nonmatching roots remain available as
supporting context, and failed or unfinished checks retain normal discovery.

For a fresh request with a prepared starting root that passes the scope check,
the request handoff runs locally: the core model starts at the executor without
a call distilling already prepared discovery context. A straightforward query can
consume cached schema, execute, and finalize in its first executor turn,
followed by the answer stage. Requests with prior turns or caller-provided
context retain model distillation. Selection without prepared roots retains
the ordinary pipeline. The response reports `preparation.prepared_handoff`
when the local handoff is installed; it grants no discovery or execution
evidence, and every existing execution check still applies.

Successful execution results remain code-addressable after a later JavaScript
error, so recovery can reuse the actual rows without another lookup or query.

All settings also accept `GJ_AGENT_SELECTION_` environment variables, such as
`GJ_AGENT_SELECTION_PROVIDER` and `GJ_AGENT_SELECTION_STARTUP_BUDGET_MS`.
Preparation is shared by REST, MCP, watch, and task runs. It performs catalog
reads; executing a query, workflow, or write remains subject to the existing
agent and engine checks.

Responses include `preparation` timings, loaded-guide bytes, decision evidence,
fallback reasons, and provider usage. Total run usage includes decision calls.
The skill/data evaluation reports retain preparation separately and exclude its
calls from fallback estimates of expensive-agent turns. Agent status and the
evaluation fingerprint include the selector configuration.

To compare the four configurations, run the existing repeated data-eval harness
with selection disabled for the baseline, then with `mode: skills`, `catalog`,
and `both` against the same baseline. Keep the execution model, caller profile,
corpus, and repeats constant. Compare answer and database-method recall first,
then total latency/tokens and `preparation.first_execution_ms`; selection cost
and latency are included rather than discounted. No speedup is assumed from
the provider's advertised latency alone.

## Provider service tiers

`agent.service_tier` selects Ax's portable inference tier: `auto` (the default),
`standard`, `flex`, or `priority`. Ax maps an explicit tier to the selected
deployment's wire format and rejects it before transport when the profile/model
pairing does not advertise support. The setting applies to the REST and MCP
agent, recovery finalizers, and watch flows; the separately
configured semantic-search embedding client is unchanged.

Use `GJ_AGENT_SERVICE_TIER` for environment-only deployments. `SG_` and `SJ_`
remain compatibility aliases. The requested tier is included in agent status
and evaluation provenance; `auto` continues to delegate the applied tier to the
provider.

**Migration note.** Ax 24 separates the official `openai` profile from the conservative `openai-compatible` one. If you point DeepORG at a third-party OpenAI-compatible endpoint, use `provider: openai-compatible` so it inherits that deployment's capabilities rather than OpenAI's. The deprecated `agent.response_format` still works: `json_schema` maps to `native`, `json_object` to `json_object`.

## Provider rate limits

`agent.rate_limit` limits outbound Ax model calls and is separate from the
top-level `rate_limiter` that protects inbound DeepORG HTTP traffic. Both
`requests_per_minute` and `tokens_per_minute` are optional; zero or omission
disables that dimension. The rolling-minute allowance is shared by the REST and
MCP agent and watch flows inside one DeepORG process.
Use `GJ_AGENT_RATE_LIMIT_REQUESTS_PER_MINUTE` and
`GJ_AGENT_RATE_LIMIT_TOKENS_PER_MINUTE` for environment-only deployments (`SG_`
and `SJ_` remain compatibility aliases).
Divide the provider allowance across DeepORG replicas when scaling
horizontally.

Calls wait for capacity while honoring `agent.timeout_seconds` and request
cancellation. Token charges use the provider-reported usage from completed
calls. Because the pending call size is not available through Ax's limiter
metadata, leave headroom below the provider's hard TPM quota for concurrent
in-flight calls. Responses without usage metadata receive no guessed charge.
Semantic catalog embeddings remain controlled by their separate
`catalog_search.semantic` provider configuration.

## When to use it

- **Use the server-side agent** to hand DeepORG a goal and get a typed answer in one call, with discovery, validation, and guardrails handled server-side and scoped to the caller.
- **Use [MCP tools](/agentic/mcp/) directly** when your own agent should own the loop and make each discovery/execution decision itself.

An admin can also ask the agent to change configuration. It finds the matching config recipe and proposes the change, and the change waits for the admin's approval before anything is changed. See [How Configuration Works](/configure/how-it-works/) for every way to change it, including which server settings apply live and which need a restart.
