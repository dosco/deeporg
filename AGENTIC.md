# Agentic DeepORG

See [Operating context](docs/OPERATING-CONTEXT.md) to configure reporting calendars, personal preferences, source units and currencies.

DeepORG gives AI agents one graph to work through: a single surface
over live data, source code, security posture, workflows, config, and
source-backed external systems. This document is the deep reference for that
deployment. It is written for two audiences: operators putting DeepORG in
front of agents, and authors of the models and clients that talk to it. For
the why, read [`VISION.md`](VISION.md) first — it is shorter and human-paced.

Agentic DeepORG is not a resolver framework and not a pile of tool wrappers.
It is DeepORG for company end users who work through
agents.

> The authoritative source for the installation settings,
> system-roots, and auth security model is [`SECURITY.md`](SECURITY.md). Where
> this document describes roots and access, treat `SECURITY.md` as canonical.

## Two Ways To Use It

There are two ways to put an agent on DeepORG, and they share one foundation:

1. **Your agent drives the loop.** Claude, Codex, or any MCP client calls the
   discovery tools itself, call by call: search the catalog, inspect evidence,
   validate, then act. Described in
   [MCP Discovery And Usage](#mcp-discovery-and-usage).
2. **DeepORG's built-in agent (the server-side agent) drives the loop for
   you.** One instruction goes to `POST /api/v1/agent` or the
   `ask_graphjin_agent` MCP tool; DeepORG discovers, validates, executes, and
   returns a typed, evidence-backed answer. Described next, in
   [Server-Side Agent](#server-side-agent).

Both paths run as the caller, under the same roles and row-level security,
against the same graph. The rest of this document describes that
graph once, for both.

## Five Minutes To An Answer

The fastest way to see the story end to end is a demo vertical:

```bash
# with OPENAI_API_KEY, ANTHROPIC_API_KEY, or GOOGLE_APIKEY in the environment the demo
# can answer questions using the built-in agent
deeporg serve --demo --path examples/coffee-roastery
```

Then hand the built-in agent a question:

```bash
curl -sS localhost:8080/api/v1/agent \
  -H 'content-type: application/json' \
  -d '{"instruction": "What production work should we prioritize next?"}'
```

The response is typed JSON — `status`, `answer`, `data`, `evidence`,
`actions`, `next` — and every claim in it is backed by catalog, validation, or
execution evidence the agent actually gathered on this run. The same
conversation is available in the built-in web console at `localhost:8080/agent`,
and external MCP clients can drive the discovery tools directly against the
same demo. More demo verticals — a zero-Docker SaaS ops demo, a
corrugated-box plant, a PCB fab — are listed at
<https://deeporg.io/start/demos/>.

The console's `/mission` route is the human view over durable agentic state.
It shows declared tasks and their provenance trails, the unseen watch-event
inbox, and observed annotation drafts awaiting review. Agent chat renders all
response notices as actions into those views and can pin a `task_id` above the
composer so later turns warm-start and journal against the declared goal.

Mission Control uses your verified session and the account you selected. When you have no session, the console offers the sign-in methods configured for this installation.

- **Single sign-on**, when `auth_login` is enabled: the browser goes through
  your OIDC provider and comes back to the page it started on.
- **Demo operator**, only under `deeporg serve --demo`: one click signs in as
  the demo's seeded operator (or a local admin when the demo seeds none).
- **Access token**: paste any JWT the API already accepts.

The server checks the token with the same handler every API request uses and
keeps it in an HttpOnly, SameSite=Strict cookie scoped to `/api/v1/`. Page
scripts never read it, other sites' requests never carry it, and any replica
verifies it, so no session state is stored. A session lasts at most 12 hours
and never outlives its token. A bearer header a client sends itself always wins
over the cookie.

## Words This Document Uses

- **Sources mode** — the config style where every database, filesystem, code
  tree, and remote API is a named entry under `sources:`. Agentic deployments
  assume it.
- **Catalog-first** — the contract that discovery comes before action: search
  `gj_catalog`, inspect evidence, then act. Enforced by Go-side protocol
  guards, not by prompting.
- **`gj_*` system roots** — DeepORG-owned queryable surfaces (`gj_catalog`,
  `gj_security`, `gj_code`, `gj_config`, and friends) served alongside your
  application data.
- **RLM (reasoning-with-code)** — the built-in agent's loop style: the model
  writes JavaScript in a sandbox that calls discovery tools, instead of
  relying on provider tool-calling or JSON modes.
- **RLS (row-level security)** — per-role row filters enforced by the core
  compiler on every request, agent or not.
- **nanoDB** — the bounded in-memory system database that serves the `gj_*`
  roots.
- **CodeSQL** — the source-code index that makes repositories queryable
  through `gj_code`.

## The Loop, In One Picture

```text
start with the user's instruction
  -> search gj_catalog for that intent
  -> inspect evidence
  -> check gj_security and gj_runtime before risky actions
  -> join into application data, gj_code, workflows, or config
  -> validate or preview
  -> act through DeepORG, within the caller's access
  -> observe and refresh discovery
```

The important part is that the agent learns the company system from the graph
itself, not from memory, pasted schema, or guessed conventions. A model should
not need to know root names like `gj_config` or `gj_security` before it begins.
Its first reliable move is an intent search such as
`query_catalog(search: "<user instruction>")`; catalog rows then teach the exact
roots, capabilities, safety checks, and next actions.

## Server-Side Agent

The loop above can be driven by an external model over MCP, one tool call at
a time — see [MCP Discovery And Usage](#mcp-discovery-and-usage). DeepORG
can also run that loop server-side through `POST /api/v1/agent` or the MCP
tool `ask_graphjin_agent`. Both call the lead. The caller
sends a single instruction; DeepORG discovers, validates, executes approved
operations, and returns a typed, evidence-backed answer.

`GET /api/v1/openapi.json` describes the agent endpoints that are switched on
(ask, status, run events and cancel, profile home threads, approvals,
feedback and thread sharing) next to the saved-query REST endpoints, as OpenAPI 3.1. The agent
schemas are generated from the Go types and their doc comments into
`serv/agent.openapi.json` (`make agent-openapi`), and a test fails when the
checked-in file falls behind the types or rejects a value the server sends.

| | External MCP loop | Server-side agent |
| :--- | :--- | :--- |
| Drives discovery | the caller's model, call by call | DeepORG, internally |
| Surface | many MCP tools | one tool / one endpoint |
| Identity | caller | caller (the agent runs as the caller) |
| Guardrails | client-side | Go protocol guards, server-side |

Use Setup to select a model. Store provider overrides when required.

```yaml
agent:
  provider: openai
  model: gpt-6-luna
  api_key_env: OPENAI_API_KEY
```

See [`CONFIG.md`](CONFIG.md#agent-configuration) for every knob.

It is the same catalog-first contract, enforced the same way: discover before
acting, inspect a table's detail before writing to it, check `gj_security` and
`gj_runtime` before control-plane changes. The guards are authoritative — an
`answered` result is downgraded to `blocked` with evidence when a required step
was skipped, and model-claimed actions never count, only real tool results.

Internally it is an RLM (reasoning-with-code) loop: the model writes JavaScript
that calls the same catalog tools as runtime globals (`query_catalog`,
`graphql_help`, `validate_where_clause`, `execute_graphql`, `final`). It
authors every query itself: its catalog leaves saved queries out, so it never
adopts a definition picked by name in place of answering the question. MCP
clients and REST can run explicitly saved database artifacts. The typed
result is parsed from `key: value`
output. There is no dependency on
provider tool-calling, but Ax requests structured JSON for each typed stage.
Which mechanism it uses is not DeepORG's decision: `agent.provider` names an Ax
deployment profile, `agent.model` selects a model within it, and the profile's
model rules declare which structured-output mechanisms that pairing supports.
`agent.structured_output_mode: auto` (the default) takes that verified choice.
Set `native`, `function`, or `json_object` to override it — an explicit mode the
deployment cannot serve fails before a request is sent rather than at parse time.

`agent.service_tier` uses Ax's portable `auto`, `standard`, `flex`, and
`priority` vocabulary. `auto` is the default and leaves selection with the
provider. Explicit tiers are mapped by the deployment profile and rejected
before transport when that provider/model pairing has not verified support.

There are no per-request modes. A single operator kill-switch,
`agent.read_only: true`, forces the agent read-only: mutations are rejected at
execution — including saved mutations — regardless of the caller's role.
DeepORG derives a capability profile from the caller and gives the model every
permitted Ax skill: the data guides are in every prompt, the rest are listed
and loaded on demand with `discover({skills})`. The fixed set is `data_discovery`, `data_aggregation`,
`data_write`, `code_read`, `code_write`, `workflow_read`, `workflow_execute`,
`workflow_write`, `watch_read`, `watch_write`, `task_read`, `task_write`,
`admin_read`, and `admin_write`; `watch_write` carries the whole write side of
watches, including flow enrichment and workflow/webhook delivery. `admin_write`
only proposes configuration changes: the agent never applies one. Every request
an agent makes (the lead, its data agents, routines, and MCP clients) is marked. A marked `gj_config` write from an admin's agent is checked,
held as a `gj_approval` showing the redacted change, and applied only when an
admin approves it in the console and the configuration has not changed since
(otherwise the approval fails and the agent proposes again). Any other marked
`gj_config` write is refused, and a non-admin's proposal holds nothing. A
caller who may not read `gj_config` (and is not an admin) is not told it
exists: its catalog, search, capability profile and the instructions an MCP
client receives on connect have no config cards, recipes or root (the same
holds for `gj_security` and `gj_runtime`); `gj_config` answers as a missing
table; and its agent gets no
admin guide or rule, only a generic line that changing how the server is set up
is not available. Optional
`agent.selection` uses a separate Ax decision model to select roots from the
caller-visible catalog, prefetch exact schema and contracts, and load relevant
permitted guides. Fresh requests with a scope-matched prepared root enter core-model execution
through a local request handoff; follow-ups and caller context retain model
distillation. Missing guides remain discoverable during execution. Selection is
disabled by default; see the [server agent configuration](https://deeporg.io/agentic/server-agent/).
Without it, a plain question (no caller context) still skips distillation: the
executor receives a compact `seed_digest` in `catalog_facets` — the seed's top
tables with their real column names and types, plus seed workflows by id —
and inspects and executes in its first step. A table in the digest also lists,
under `stored_values`, the values each of its listed columns holds when the
catalog has sampled a closed set for it (at most eight short values), so a
filter is written with the stored spelling (`churn_risk`, not "churn-risk"). A simple count
is then two model calls, one to execute and one to answer.
Read-only posture removes all write guides; workflow,
watch, and admin guides require their roots, and admin guides also
require the admin role.

Skills guide the model but never authorize it. Access stays enforced by core
roles and row-level security, while Go protocol guards add per-call gates. A
raw application mutation is rejected until this run gathered mutation-shape
evidence for every target table; workflow execution is rejected until the
chosen workflow detail was inspected; security/runtime detail requirements
remain in force. Ax `used(...)` reports the guides that actually
influenced a run through the plural `skills` response field. The deprecated
singular `skill` field is the first used skill for v3 compatibility.

The agent described here answers one self-contained question and carries no
conversation: it never reads prior turns, memories or an agent profile. With the lead
enabled every request runs the lead (see Lead And Worker below), which resolves
conversation — `history` turns `{role, content, status?}` or a `thread_id` —
into self-contained questions for this agent; with it off, a request that
carries a conversation is refused. Progress is observable
per action: MCP callers that send a `_meta.progressToken` receive
`notifications/progress` events, and the REST endpoint streams `action`/
`result` SSE frames when called with `Accept: text/event-stream`. A thread
turn also streams the lead's reply as `delta` frames (`{text, reset}`) while it
is written; they are provisional and not stored, and the `result` frame's
answer is final. Seed and
default catalog page sizes are tunable via `agent.seed_limit` (default 40) and
`agent.catalog_default_limit` (default 20).

Outbound model traffic can be bounded with
`agent.rate_limit.requests_per_minute` and
`agent.rate_limit.tokens_per_minute`. These process-local rolling-minute limits
cover the REST and MCP agent and the watch flows that use the
server-owned `agent` provider credentials. They are distinct from the top-level
inbound HTTP `rate_limiter`; multi-replica deployments divide the provider
allowance across replicas. Waiting uses the existing agent context and deadline.
Token usage is charged from completed provider-reported usage, so operators
should leave headroom for concurrent calls whose size is not known in advance.
Semantic catalog embeddings remain controlled by `catalog_search.semantic`.

Requests may carry a retained `task_id` for an explicitly created open
`gj_task`. DeepORG prepends the owner-scoped declared goal and up to five recent
trail entries to `history` for the lead to resolve, then appends one
server-written `agent_run` entry. This provides cross-session warm-start and
auditability without changing the guard contract: `task_id` is only
correlation, never authorization or evidence.

When service semantic catalog search initializes successfully, the built-in
agent also receives a private semantic-search profile. Its required seed stays
`query_catalog(search: "<full user instruction>", explain: true)`. The profile
teaches the model to use short phrases in the user's business language, treat
similarity matches as candidates, inspect returned card IDs, and accept joins
only from returned catalog relationship paths.

If the seed lacks a required endpoint, verified path, or column evidence, or is
empty or materially ambiguous, the agent may make one adaptive coverage call
with two or three diversified phrases. All uncached phrases share one Ax
embedding request; phrase scans stay sequential and keep independent
provenance. Exact identifiers are pinned, one distinct anchor is reserved per
phrase, and the remainder is rank-fused before deterministic relationship BFS.
Provider errors, strict-dimension failures, warming indexes, and the query
deadline return lexical groups. The private `searches` argument is absent from
public MCP, configuration, direct core, and lexical-only agent prompts.

### Lead And Worker

Two agents share this work. The **worker** is everything above: one data
question in, a database-computed, grounded answer out, with its fixed
built-in skills for discovery, querying, writes, watches and tasks. It is meant
to run on a small, fast model and keeps no state.

The **lead** handles console chat, thread turns, single questions and watch
routines. Both `POST /api/v1/agent` and the MCP tool `ask_graphjin_agent` start
with the lead, which sends self-contained questions to workers in-process.

The lead holds the conversation — thread history, the agent profile's
instructions, the caller's memories and skills — and none of that reaches a
worker. It answers by sending self-contained questions to workers through its
`ask_graphjin` function: it resolves "that customer" or "last month" from the
conversation first, and questions sent together run in parallel, up to four
at a time. It never computes aggregates itself; it
asks a worker, which computes them in the database.

A turn with nothing attached, such as console chat or a single question, skips
Ax's distillation, as a worker's plain question does: the lead goes straight to
asking, one model call fewer per turn. A turn that carries attached data, such
as a routine's watch event or a caller's `context`, keeps distillation, which
reads what is attached and looks up what is missing before the lead decides.

Every stage of a lead turn is given the lead's instructions: the stages that
write its code, which decide what a worker is asked and in what words, and the
stage that writes the reply. Ax hands a signature's instructions to the reply
stage alone, so DeepORG passes them to the code stages with the runtime's
usage instructions. A delegated result's `status` is one of `answered`,
`needs_clarification`, `needs_approval`, `blocked` or `error`, and the code is
told so.

A lead turn reads an answer before it acts on it. A block of the lead's code
ends at `ask_graphjin`: no further function call or `final()` in that block
runs, the answers are shown to the lead on its next model call, and only then
does it ask a follow-up question or finish. A follow-up question can therefore
name what the first answer found, and a question whose answer failed or did
not state the fact is asked again, once, in plainer words. `remember` and
`follow_up` return a confirmation and do not end a block. A turn that asks
makes one more lead model call than it would if it asked and finished in a
single block.

The lead is an Ax agent with Ax's own memory and skill callbacks, both served
from the graph as the caller:

- **Memories** (`gj_artifacts` kind `memory`): a turn starts with the caller's
  most relevant memories, `recall()` fetches more, and `remember` saves a new
  one with a `gj_artifacts` insert.
- **Skills** (`gj_artifacts` kind `skill`): the lead sees each skill's name and
  description and loads one's instructions with `discover()` when a request
  matches.
- The run records the memories and skills it used (`gj_thread_run.used_skills`,
  `used_memories`, and the response's `skills` and `memories`).

Every membership has a fixed primary bot. Select a specialist for a thread or
mention one for a turn. A specialist starts with private notes per membership,
bot and label. Its user can turn memory off or share selected or all personal
memories for reading in chat. New notes stay with that specialist.

The console manages library skills, memories and agent profiles through
`gj_artifacts`. Conversations use `gj_thread`, `gj_thread_message` and
`gj_thread_run`. [Bot capabilities](docs/LEAD-EXTENSIONS.md) let setup admins,
account admins and individual members distribute specialists and choose which bots receive skills,
instructions, reference material, built-in tools and MCP connectors. Members can recommend a definition for account approval.
Account admins can limit access by label. Each user connects by default.
A definition can instead require an account or setup admin to supply a
shared connection and choose the permitted tools. Connectors start read-only.
Admins can enable write proposals. The chat owner reviews the destination,
connection and exact arguments before each external write. Setup admins can
require approved servers or shared connections. Account admins can narrow
tool permissions for their account. The console shows effective access,
connection health and activity for each role.

An identifier missing from the lead's evidence, including its connector
results, triggers one restatement, then a
`ungrounded_answer_fields` refusal. Changes such as creating a watch are
delegated as explicit instructions after the user asked or confirmed. A
routine can propose a data change for its owner's approval and schedule a
check-back, nothing more (see [Routines That Act](#routines-that-act)), and
has no `remember`.

Configure the lead under `agent.lead`; unset, it runs on the worker's model.
A typical split is a capable lead over a fast worker:

```yaml
agent:
  provider: google-gemini
  model: gemini-3.5-flash
  api_key_env: GOOGLE_API_KEY
  lead:
    model: gemini-3.5-pro
```

Run events carry `delegate` (the question's 1-based index) on every worker step
and `question` on the lead's own start and finish events, so a client can group
a turn's trail by question. The response's `data.delegations` lists each
question with its status, answer, and data, and `usage` counts the lead and all
of its workers.

### Structured Refusals

When the agent blocks an action it does not return prose — the response carries
a machine-actionable `refusal` object next to `status: "blocked"`:

| Field | Meaning |
| :--- | :--- |
| `code` | Stable identifier (`access_unauthorized`, `capability_disabled`, `artifact_kind_locked`, ...). |
| `blocked_action` | The tool call or answer that was stopped. |
| `because` | Evidence-backed reasons, safe to show the caller. |
| `unblock` | Ordered steps — each names a tool and args — that gather the missing evidence or capability. Steps are filtered to the caller's visible capabilities, so they never leak roots the caller cannot see. |
| `lawful_alternative` | What the caller can do instead when unblocking is impossible. |
| `policy_final` | `true` means policy forbids this action for this caller — do not retry; escalate to an operator. |
| `retryable` | `true` means running the unblock steps and retrying can succeed. |

A calling agent should treat this as protocol, not prose: execute the
`unblock` steps, retry only when `retryable` is true, and stop on
`policy_final`. The contract is discoverable at runtime with
`query_catalog(id: "help:refusals")`.

### Display Hints

An answered reply carries `display`: one hint per result root of the query the
answer rests on (on a lead reply, per delegated question, labeled with it).
DeepORG builds it from the compiled query and the schema, never from the
model's text, and the model never sees it:

| Field | Meaning |
| :--- | :--- |
| `kind` | A suggested form: `value` (one row of measures), `bar` (one label against one measure, 2–30 rows), `line` (measures over one time column), or `table`. |
| `label` | The path used to name bars. It must distinguish every row. A unique name takes precedence over other text and references. Ties fall back to a table. |
| `columns` | Each field inside a row (`plan.name` for nested ones) with its database `type`, its `role` (`key`, `reference`, `measure`, `time`, `text`) and its `aggregate` (`count`, `sum`, …). |
| `rows`, `row_count`, `truncated` | The rows themselves, at most 50, and how many the query returned. |

A `time` column is one whose type is a date or timestamp, or a text column
whose every value is an ISO 8601 date (SQLite keeps dates in TEXT).

`core.Result.Columns()` exposes the same column facts to library callers; it is
computed on request, so queries that never ask pay nothing.

The console draws the hints under each answer: a ranked bar list for `bar`, a
line with a hover and arrow-key readout for `line`, and a collapsed table for
`table`. Every chart has a table view. A `value` hint draws nothing, since the
answer already states the number.

The optional column `unit` follows the schema field through aliases and
simple sums, averages, minima and maxima. For example, `charge: fee_cents`
keeps the original integer in `rows`. With a `currency_code` of EUR, the
console shows 3250 as €32.50. A currency can also come from a field such
as `fee_eur_cents`. The `_minor_units` and `_major_units` suffixes support
currencies whose smallest unit differs from one hundredth. A chart needs
one consistent currency. Counts keep their original scale and additional
columns remain available in the table.

For a single-currency installation, set `agent.display_currency` to an ISO
4217 code. The SaaS Ops demo sets it to `USD`. This default only applies to
explicitly scaled fields with no currency in the result. It never converts
between currencies. For data in multiple currencies, leave the default unset
and include the currency in the query. Unqualified cents stay in cents.

### Answer Feedback

In a thread, a person can mark an agent answer **Helpful** or **Wrong** and say
what the right answer is. Each rating is a `feedback` artifact, one per person
per answer, written through `gj_artifacts`:

```graphql
mutation {
  gj_artifacts(insert: { kind: "feedback", target_ref: "<message id>",
                         content: "It is $1,850.", content_json: { rating: "down" } }) { id }
}
```

The server fills in the question, the answer, its trace id and the turns before
it from the thread, so a report carries the real conversation. Only your own
agent answers can be rated. `GET /api/v1/agent/feedback` lists your reports (an
admin's lists everyone's); `?format=corpus` returns the wrong-answer reports as
draft lead-corpus cases, ready for an oracle.

### Personal metric definitions

In a regular console chat, ask “What's our MRR?” and then say “For MRR, use
only active subscriptions.” If the table has a matching measure such as
`mrr_cents` and a `status` column, DeepORG runs the calculation, shows the
result and saves the definition for your future chats. You can also choose
**Wrong → Remember for me** on an answer. **Send feedback** files a feedback
report that admins can read. Saving a personal metric creates no such report.
The existing access rules for thread history still apply.

To enter a calculation, open **Memory → Personal metrics → New metric**.
Choose an example or fill in the name and calculation. Use **Edit** to
revise an existing metric and **Restore previous** to reverse that edit.
You can also type a complete definition in chat.

```text
Define MRR as sum mrr_cents on subscriptions where status = active
Define open orders as count orders where status = open
Define paid invoices as count invoices where paid = true and region = west
```

Each rule covers a single table and a sum or count with up to eight equality
filters joined by `and`. A row count uses the primary key. A sum of a column
ending in `_cents` displays as dollars. Other sums keep their stored units.
Use an unambiguous table name. A number by itself, an exclusion with several
possible meanings or a calculation that returns no number cannot be saved.

Direct questions such as “Show me my MRR” use the exact name first, then
the initials of a longer name. If several names have those initials, ask
again using the full name. Rankings, breakdowns and date ranges stay with
the regular agent. Each direct answer runs a fresh database aggregate with
your current permissions. An unavailable source or incompatible column
blocks the answer. A definition belongs to one user, account and namespace.
It does not set a team default or apply to watches, tasks or agent profiles.

**Run check** replays the original question, or a generated standalone
question, through the same selection logic without chat history or a model
call. It compares the chosen revision, executed query, parameters, unit and
answer with the saved calculation run on current data. This catches a change
in method even if the totals happen to agree. It checks adherence to the
rule you supplied. You decide whether that rule describes your business.
**Undo** restores the previous version or removes a new metric. One previous
version is kept for each definition.

A follow-up correction in chat checks the revision that produced the
previous answer. If you edited the definition in another tab, review it
in **Memory** before trying again. Switching the console identity clears
the chat and any unsent draft. In a directory-backed installation, stored
threads, messages, runs and feedback belong to the selected account and the
membership grant that created them. Account switches do not carry ownership or
data access into another account. See the [identity guide](docs/IDENTITY.md).

The feature uses the agent, lead, threads, artifacts and memory settings.
Read-only mode and a lock on memory writes prevent changes. The console
lists definitions with `GET /api/v1/agent/metrics`. Use `POST` on the same
route with a JSON body such as one of the following. A `message_id` is
optional for a complete definition. When correcting an answer that used a
personal metric, the server reads the revision from the stored answer.
For a direct edit, include the current revision's `id`. In either case a
stale edit returns HTTP 409. Creating a different calculation with the
same name also returns HTTP 409. Repeating the same creation is safe.
Use the active revision's `id` for checks and undo.

```json
{"action":"learn","correction":"Define open orders as count orders where status = open"}
```

```json
{"action":"learn","message_id":"<answer id>","correction":"sum mrr_cents on subscriptions where status = active"}
```

```json
{"action":"check","id":"<revision id>"}
```

```json
{"action":"undo","id":"<revision id>"}
```

### Team suggestions

Personal definitions are private by default. In **Memory**, choose
**Contribute to a team** for a saved calculation and confirm the team.
The server verifies the saved check before accepting the contribution.
Each contributor counts once per team, account, namespace and rule.
DeepORG groups the normalized metric name, source, schema, table,
aggregate, measure, unit, column types and sorted typed predicates.
Two formulas that happen to return the same total remain distinct.

The default threshold is three independent contributors. Set
`memory.metric_suggestion_threshold` to an integer of at least two.
`memory.metric_teams` can restrict which groups from `identity.group_claims`
are eligible. An empty list allows verified groups except those reserved
for publishing. Membership comes
from the caller's trusted group claims, independently of their role.
When the deployment requires an account claim, sign-ins missing that
claim cannot contribute or see suggestions. Single-tenant installations
can use verified groups without an account claim.
There is no local department directory or automatic endorsement.

**Team suggestions** shows the formula, including filter literals, team
and count to eligible readers. It omits contributor identities, thread
history, checks and results. Preview and adoption run with the reader's
own current row and column access. Personal choices take precedence in
chat. DeepORG omits suggestions that would replace or make ambiguous a
personal name or abbreviation. When no default applies, a matching
suggestion prompts for a decision. Adoption creates a
separate personal revision with its own regression check. Adopted copies
do not add support. Dismissal hides a particular team and calculation
for this user (the latest 100 dismissals are kept).

**Withdraw**, editing a rule or undoing a contributed revision ends its
contribution. Restoring an older rule does not restore consent. When an
owner next uses metrics with updated claims and write access, contributions
to groups they left are withdrawn. There is no background directory sync.
Adopted copies survive withdrawal and keep using the adopter's access.

`GET /api/v1/agent/metrics` includes `teams`, `can_share`, `threshold`,
`metrics` (with optional `shared_with` and `adopted`) and `suggestions`.
Use `POST` on the same endpoint with `action` set to `share` or `withdraw`,
the revision `id` and `team`. Use `preview`, `adopt` or `dismiss` with the
suggestion `id` alone. The server rechecks eligibility. A stale suggestion
returns HTTP 409. Chat returns only suggestion IDs in
`evidence.metric_suggestions`. Resolve these against the current list.

### Team defaults

Configure `memory.metric_publishers` in [the server configuration](CONFIG.md).
Each grant names a `team` and a separate verified `group`. The caller must
belong to both and have write access to memory. The scope is one account,
namespace and team. Contributors and admins receive no implicit grant.

In **Memory → Review team definitions**, inspect the current calculation
and preview the proposal with your own access. **Endorse** records a
pending decision. **Publish** checks support, access and the calculation
again before making it live. One publisher may complete both steps.
Only one endorsement can be pending for the same team and normalized name.
Cancel it to review a different proposal or to remove an existing default.
Published revisions have a generated regression check and are independent
of later contributor withdrawals. **Unpublish** stops automatic selection.
**Restore previous default** rechecks the last published calculation and
creates a fresh revision. There is one previous revision per team and name.

In ordinary web threads, a personal definition wins. With no personal match,
DeepORG uses an applicable team default and labels the team in the answer.
Equivalent calculations agree. Different ones prompt for a one-turn choice.
Reply with the team name or ask “What is MRR for Finance?” to explicitly use
that team's definition for this turn, including when you have a personal
definition. DeepORG verifies membership and executes as the person asking.
An inaccessible match blocks the answer instead of silently switching teams.
Tasks, profiles, watches and MCP calls do not inherit chat defaults.
An owner can [choose a published definition for a particular task or routine](#published-definitions-for-tasks-and-routines).

`GET /api/v1/agent/metrics` adds `team_defaults`, `publishing_teams` and
`reviews`. Publishers can review independently supported calculations even
when they already use a personal definition. Each review contains its
`team`, `name`, `version`, `candidates` and any `pending`, `current` or
`previous` record. Send `action`, `team`, `id` and the exact review
`version` (initially an empty string) to the same endpoint by POST.

| Action | Which ID to send |
| --- | --- |
| `preview_review`, `endorse` | Candidate suggestion |
| `publish`, `cancel_endorsement` | Pending endorsement |
| `unpublish` | Current published revision |
| `rollback` | Previous revision |
| `check_default` | Published revision from `team_defaults`. Any eligible reader can run this without a version. |

A change returns `action`, `id` and a new `version`. Reload after HTTP 409.
The server stores time and pseudonymous actor references with the endorsement
and publication. A team answer includes `evidence.team_metric`. When teams
disagree, `evidence.metric_choices` identifies the team and revision for each
option. Resolve those references against the current list before showing
calculations. For a button click, send the selected `revision` as
`metric_choice_revision` with `thread_id` and `instruction` (for example,
`"Use Finance"`) to `POST /api/v1/agent`. The server checks the choice
against the latest clarification in that thread and the current default.
A stale selection requires a fresh question.

### Human review in chat and Inbox

A signed-in person can use **Ask a team** on an eligible reply in their own
web thread. The lead can also draft a question when the data leaves a
business decision open. Drafts remain in the thread until the person selects
**Send question**. A draft never sends a message on its own.

Configure [review routes](CONFIG.md#review-destinations) and read the
caller's eligible labels from `GET /api/v1/agent/status` in `review_routes`.
A response's `review.id` identifies the opportunity to ask once about that
turn. Optional `route`, `question` and `options` prefill the form. The
server binds the original goal to the stored user message. The reviewer
sees the submitted question, alternatives, any explicitly added context,
an opaque requester reference and timing information. The review grants
no access to the original thread, queries or results.

Use the signed-in person's GraphQL endpoint. The same namespace must be
used for the original turn, review and continuation. Review reads return
`Cache-Control: private, no-store`.

```graphql
query Inbox {
  gj_review {
    id kind direction title status version actions detail
    thread_id created_at expires_at
  }
}

mutation Decide($id: String!, $input: json!) {
  gj_review(where: { id: { eq: $id } }, update: $input) {
    id status version detail
  }
}
```

Before sharing, the requester can use `action: "recommend"` with the
stored reply's `message_id`, edited `question` and `options`. This
returns `status: "draft"` and a private `detail` with the proposed
`route`, a server-generated `reason` and optional `alternatives`.
The same fields can appear on the initial `review`. If no team clearly
matches, `route` is absent and the draft keeps its question and options.
The requester can always pick an eligible team. A suggestion that
finishes after the draft was sent returns a stale review error.
Neither recommendation path sends a question.

For the first shared request, use the reply's `review.id` as `id` and send
the following `input`. The message ID belongs to the stored assistant
reply in `gj_thread_message`.

```json
{
  "action": "send",
  "message_id": "th_example-00000002",
  "route": "Support",
  "question": "How should we rank today's open tickets?",
  "options": ["Severity first", "Deadline first"]
}
```

An empty options list asks for a short written answer. A choice question
requires two to six distinct options of up to 140 bytes each. Questions
are limited to 600 bytes. To use a configured ranking, add
`"target": "ranking"` and use the exact question and options returned
in `review_rankings` on the status endpoint.

After sending, copy the latest `version` to `expected_version` with every
action. For example, an eligible reviewer can submit
`{"action":"answer","expected_version":"…","value":"Severity first"}`.
On a conflict, reload the review and show the current state before acting.
Only offer actions listed by the server.

| Kind | Who can act and what the action does |
| --- | --- |
| `question` | A different member of the configured reviewer group can `claim` for 30 minutes, `pass` to release the claim, `ask_context` with a question in `value`, or `answer` with one exact option or a written fact of up to 400 bytes. The requester can add `context` in `value` (600 bytes), `redirect` an ordinary question to another allowed `route`, or `cancel`. Redirection clears extra context and claims. |
| `metric` | Eligible publishers can `preview_review` or `endorse` with a candidate ID in `target`. Use the pending endorsement ID for `publish` or `cancel_endorsement`. Publishing still requires support and an up-to-date calculation. |
| `write`, `configuration` | The original owner can `approve` or `reject` the held proposal. Configuration still requires current admin authority. The version is the proposal hash. |
| `watch_flow`, `watch_action` | Each part has its own version and approval. Use `preview` for a flow with prior events or a JSON array encoded as a string in `value` (up to 10 example events). Use `approve` or `reject` for the chosen part. |

Reviewers can request two private previews on an open question. Both use
the current `expected_version`. No preview records a decision, changes
the claim or adds anything to the original chat.

* `{"action":"compare","expected_version":"…"}` returns `detail.text`.
  A saved ranking compares all alternatives on one fresh read under the
  reviewer's identity and identifies the saved query in `detail.source`.
  DeepORG can also compute a sum for explicit status choices directly.
  For example, ask “What is the total mrr_cents for each option?” with
  “Only active subscriptions” and “Active and past_due subscriptions”.
  The reviewer sees the status filters and totals in cents. A blocked
  or empty read produces no estimate. For other questions the read-only
  data worker receives the shared question, options and any extra context.
* `{"action":"match","expected_version":"…","value":"Earliest due first"}`
  takes a private note up to 600 bytes for a choice question. It can return
  one exact `detail.choice` or ask the reviewer to choose manually in
  `detail.text`. The person must still send `answer` separately.

Exact subject phrases, visible published metric names, maintained workflow
names and a matching saved ranking can identify a destination. DeepORG
checks up to 64 of this requester's completed questions for an identical
question and choices if those signals do not match. A redirect counts
only for the final destination. A conflict needs a person. For less
obvious cases a single tool-free Ax call can score up to 16 evidence
items. A team normally needs at least 2.5 out of 3 with a lead of at least
0.6. If there are competing teams and they all score 1 or less, a score
of 2.3 is enough. A second score of 2 or more always calls for a person
to choose. The same thresholds apply to matching a note to a choice.
A refusal, timeout or larger candidate set leaves the choice open.
See [decision model setup](CONFIG.md#review-destinations).

**Needs my input** lists incoming work. **My requests** lists
outgoing questions. Marking notifications seen has no effect on reviews.
The view projects native decisions live and invokes the existing handler
for each. It creates no second approval, publication or follow-up run.

Questions wait in `needs_review` or `needs_context` for up to seven days.
The server limits coordination to 32 history entries, including the initial
send. It stops offering new claims and requests for context when there is
no room for a reply. Reviewers can still answer and owners can cancel.
By default an answer moves the request to `ready`. The console submits
`continue` with the owner's current credentials when the original chat or
Inbox is open, unless `detail.manual_only` is true. In that case, wait
for the owner to choose **Continue in chat**. DeepORG checks current access,
claims the original thread, and records the run as `running`. A busy
thread stays ready with a short backoff. The result is `completed` only
when a successful response is stored. On `failed`, the owner can retry
while `continue` is available. The stored answer survives a model outage.
After an interruption, DeepORG checks for the saved reply before offering
a retry. An open chat also loads replies completed from another tab.
The thread stays usable while waiting. Query by `id` or by `thread_id`
to see closed questions, `detail.history` and `detail.result_run_id`.

The continuation is read-only and case-specific. It cannot publish a
default, approve a write or resume a script. The configured ranking uses
a fresh saved read. Other questions go to the lead with the original goal
and decision. For explicit sums by status, DeepORG recalculates the
chosen option using the current run's access. The lead gets that
fresh total for the remaining work. If that calculation fails, the
decision stays available for retry and the model receives no request
to estimate it. A reviewer cannot run that turn on the requester's behalf.

### Reviews for tasks and recurring routines

Pin a task with **Tasks → Continue in Agent**. The private thread keeps
the declared goal and recent task entries alongside its own history.
The owner can ask a team on that turn even after unpinning the task.
The stored reply binds `review.task_id` to the original task. The task
trail records review transitions under `origin: "review"`, with
`review_id` and `thread_id` in `detail_json`. A decision never closes
the task or replaces its verification.

Owner access to tasks, task entries, watches and delivery receipts checks
both the work owner and the account. In a directory-backed installation the
owner is the original membership grant. Background runs resolve that grant and
apply the current account ceiling, source scope and applicable data role.

A recurring watch can draft a question in its private watch thread
or a private web thread. A routine running as a service can draft in
the administrator's home thread for that saved agent. **Inbox → Private drafts** lets the owner
edit, send or dismiss it. A draft is an outgoing `gj_review` with status
`draft`. Use `detail.draft` and `detail.message_id` for the same
`recommend` and `send` calls as chat. To dismiss it, use `cancel` with
`expected_version`. Unsent drafts expire after seven days. Sending starts
a new seven-day response window.

One routine can wait for one decision at a time. The watch keeps checking
the data and recording events. Until the review finishes, expires or is
cancelled, the same routine records a link in each new delivery receipt
(`review_id`) and thread reply (`review.linked`). It skips another agent
call and notification. Removing a review destination leaves an outstanding
question paused. The owner can cancel it from Inbox. Other routines in
the same thread can still run.
The owner continues the original routine prompt with current access and
fresh data, without replaying event rows or skipped runs. The next firing
can ask again. An answer never becomes a standing rule.

The owner's `detail.task_id` and `detail.watch_id` link back to the work.
Reviewers receive neither ID. The server checks ownership and the
definition again before sharing, accepting an answer and continuing.
A closed task, changed goal, changed watch definition, disabled watch or
deleted source blocks continuation. Check `detail.source_unavailable`
and the current `actions` before acting. The owner can cancel a stale
request. See [review destinations](CONFIG.md#review-destinations) for
the eligible routines and group restrictions.

### Continue a review while the owner is away

After sending a question in chat or **Inbox → My requests**, the owner
can choose **Allow one background read**. For a routine already running
as a service the choice is **Allow one service read**. The permission
covers this question and this destination until the original expiry.
It allows one read-only follow-up in the same thread. The reviewer
cannot grant access. See [identity setup](CONFIG.md#background-review-access).

Use `gj_review` with the current `expected_version`. Only offer actions
listed in `actions`. The owner's `detail.background_as` identifies
`owner` or `service`. The server picks the identity.

| Action | Input and effect |
| --- | --- |
| `delegate` | While waiting, pass `detail.background_offer` unchanged as `target`. A changed offer requires a refresh. The owner sees `detail.background_enabled`. |
| `revoke` | Turn off access before the server claims the work. A queued answer becomes `ready` and waits for an explicit click. |
| `redirect` | Send the question to a new destination and clear the previous consent. |
| `cancel` | Stop the request, including any queued follow-up. |

An answer with consent enters `queued` in the same update that stores
the answer. Each server checks for work at startup and every 15 seconds,
processing one read at a time. The version check gives one worker the
claim. A busy thread defers it. The worker rechecks the identity, route,
source and thread as it claims the work. Loss of authority or expiry
leaves the answer available for manual continuation with current owner
access, subject to the same source checks.
For a local sign-in, consent follows the account instance and is invalidated
when the account is replaced. Local consent recorded before this check
requires manual continuation or a fresh grant.

The thread records the result and Inbox links to it. Look for
`background_owner` or `background_service` in the review history.
Service runs also record `delegated_by` and `run_as_id`. If a server
stops before creating the run, recovery can reuse the same run ID.
A saved answer completes the request. An interrupted run without a
saved result requires manual retry. Later routine firings need fresh
consent for a new question.

### Workflow checkpoints

A deployed JavaScript workflow can stop at a named boundary for one
team decision. Start with the two files in
the SaaS Ops example under `examples/saas-ops/workflows/`. The first directive
is one line, after optional workflow metadata.

```js
// @deeporg-checkpoint {"next":"dunning_resolution","route":"Finance","question":"How should we handle failed invoices after three or more attempts in this batch?","options":["Escalate to the account manager","Hold for Finance"]}
function main(input) {
  return input.invoices.filter(i => i.status === "failed" && i.attempts >= 3).map(i => i.id)
}
```

Declare the next file separately as `dunning_resolution.js`.

```js
// @deeporg-resume
function main({ state, choice_index, answer, execution_id }) {
  return { batch: execution_id, recommendation: answer, invoices: state }
}
```

Use **Admin → Workflows** or insert as the authenticated owner.
For example, send this mutation with JSON variables to `/api/v1/graphql`.

```graphql
mutation StartCheckpoint($input: JSON!) {
  gj_workflow_execution(insert: $input) { id status result_json error }
}
```

```json
{"input":{"workflow_name":"dunning_review","checkpoint_key":"billing-2026-12-21","variables":{"invoices":[{"id":104,"status":"failed","attempts":3},{"id":108,"status":"failed","attempts":4},{"id":113,"status":"failed","attempts":1}]}}}
```

The first result is a private `draft`. The response includes
`execution_id`, `review_id` and `thread_id` in `result_json`. An optional
`task_id` links an active task. Pass `expected_source_hash` from
`gj_workflow` to reject a changed starting file. A watch with an approved
workflow action uses the event ID as its key. Each distinct event gets
its own review. The approval covers the source of both steps.

1. Read `gj_review` for the returned ID. Only its owner sees
   `detail.workflow` and execution receipts. In Inbox choose **Send question**
   (`send_workflow` with `expected_version`) or **Dismiss draft**. This
   versioned action uses the declared team, question and two to six
   choices. It cannot edit or redirect them.
2. A member of the configured group can ask for context, privately
   compare options and confirm one exact answer. No intermediate data,
   task, receipts or thread is attached to the team question.
3. Use the usual `continue` action or authorize one background continuation
   after sending. The second step receives the first step's JSON in `state`,
   the exact `answer`, its zero-based `choice_index` and `execution_id`.
   The result goes to the original chat. Each step runs in a fresh
   JavaScript runtime with no MCP or GraphQL tools and must return non-null
   JSON of at most 12 KiB. No model chooses the next step. The decision
   cannot approve a write, charge a card or complete a task.

Keep `checkpoint_key` stable for every retry of the same operation
(1–160 bytes). It belongs to one requester, account and namespace.
Reusing it with a different workflow, input or linked work is rejected.
A successful duplicate returns the existing review. A unique receipt
is reserved before each step. Inspect the step status, source hash, result
hash and timestamps in **Workflow steps**. After a crash, a `running` receipt
can mean the outcome is unknown. If a step already started, DeepORG will
not run it again under that key. Inspect the result before using a new key.
Deleting the thread removes its review and private state. The minimal
receipt remains to prevent replay. Ordinary workflows retain their normal
single-run behavior.

### Decision memory and team rules

Open **Memory → Decision memory** to see completed questions you requested.
A completion never counts toward a team rule on its own. On an
[enabled route](CONFIG.md#decision-memory-and-publishing), select **Share for
review** to contribute the exact question, choices and answer. Review that
text for sensitive details first. The original chat, names, comparison
results, notes and task inputs stay out of proposals. **Keep case-specific**
hides the invitation. You can reconsider or withdraw a contribution later.
Deleting the source thread also removes its evidence. Already published
rules remain until an expert changes or withdraws them.

Use the same `gj_review` root. These two explicit views keep personal
history out of the normal Inbox and avoid loading it for every chat.

```graphql
query MyDecisions {
  gj_review(where: {kind: {eq: "decision"}}) {
    id version title thread_id status actions detail
  }
}
query ReviewRules {
  gj_review(where: {kind: {eq: "rule"}}) {
    id version title status actions detail
  }
}
mutation Decide($id: String!, $input: JSON!) {
  gj_review(where: {id: {eq: $id}}, update: $input) {
    id version status detail
  }
}
```

Always re-read the row after a change. Send `expected_version` from the
current view and only an action the server offers. For `share_decision`
include `target` from `detail.consent`, which pins the destination and
content shown to the requester. `keep_case` also withdraws an existing
contribution. `reconsider` restores the invitation without sharing.

The expert queue groups contributions by account, namespace, route,
verified groups, question, ordered choices and workflow or ranking version.
It includes completed multiple-choice answers from a different person,
without added context or a service identity. Free text and one-off extra
context stay in the request. Each requester counts once toward
`memory.metric_suggestion_threshold`. Every contributed case counts in
the replay. If any answer differs, the queue shows the split and blocks
publication. There is no majority override.

1. **Draft.** Experts see the choices, counts and the proposed answer.
   `assist_rule` asks the lead for a paraphrase and a possible exception.
   Only the shared question, options and winning answer go to the model.
   The normal review selector checks the paraphrase against the choices,
   using Jev when configured. This step spends the caller's model budget
   and returns an editable `detail.draft`. It stores nothing. `draft_rule`
   saves an optional expert note in `value` (up to 400 bytes). Notes never
   become instructions, filters or exceptions that execute.
2. **Validate.** `validate_rule` replays the proposed choice against
   the shared cases. A recognized calculation also runs the existing team
   selection and database regression check. Only this caller receives
   `detail.preview` and, when replacing a default, `detail.prior`.
   These are fresh values with the caller's access. Historical database
   snapshots are not retained.
3. **Endorse and publish.** `endorse_rule` and `publish_rule` are separate
   expert decisions. Each checks permissions, current support and the
   calculation again. A changed proposal or team definition requires a
   fresh review. `dismiss_rule` and `reopen_rule` manage proposals. If
   another rule already has a draft for that metric, `replace_draft`
   discards that proposal and any endorsement before starting a new
   draft. It leaves the published definition unchanged.

For example, ask “Which subscriptions count toward MRR?” with choices
“Only active subscriptions” and “Active and past_due subscriptions”.
If everyone chooses the first option and the schema supports it, the
expert can publish a sum filtered to `status = "active"`. Named sums
from the [review comparison](#human-review-in-chat-and-inbox) also work
when the chosen option includes exactly one status. These use the existing
team definition, regression check, personal precedence and rollback tools.

Other matching questions, including workflows and saved rankings, can
publish guidance. The next eligible reviewer sees `detail.guidance` and
chooses an answer. Guidance never selects a choice, resumes a workflow,
or approves a write by itself. An expert can use `withdraw_rule` in
Memory even when the source cases have gone away.

### Cross-team consensus and organization defaults

For each [configured metric](CONFIG.md#organization-defaults), the service
compares the named teams' **published** definitions within the account
and namespace. A team can start with a community suggestion or a reviewed
decision. A draft, an individual answer or a suggestion alone cannot
count as agreement. Reviewer guidance and approvals stay local.

**Inbox → Organization proposals** shows each eligible publisher which
team they represent. **Memory** also includes published proposals.
One person may see both Finance and Sales cards. They can endorse for
only one team. A different authorized publisher must represent each
remaining team. Administrators and agents have no implicit vote.

```graphql
query OrganizationProposals {
  gj_review(where: {kind: {eq: "consensus"}}) {
    id kind title status version actions detail
  }
}
```

The response includes the represented `team`, participating `teams`,
`missing` and `endorsed` team names, and whether a prior publication is
`paused`. A missing definition yields `waiting`. Different calculations
yield `conflict`. Neither exposes another team's formula. Matching means
the same normalized name, data source, aggregate, typed filters, column
types and unit. Matching initials or today's totals are insufficient.

Use the [review mutation](#decision-memory-and-team-rules) with the row ID
and an input such as `{"action":"endorse_organization","expected_version":"…"}`.
Re-read after every change. The server derives the team and formula.
A stale version or lost authority blocks the action.

| Action | Effect |
| --- | --- |
| `validate_organization` | Replay the generated check with your access. Only you see the live amount in `detail.preview`. |
| `assist_organization` | Ask the lead to explain the calculation and flag an exception. The review selector checks the explanation. The models see the name and common formula, without votes, team lists or results. The response in `detail.draft` is advisory and private. |
| `endorse_organization` | Check the proposed definition and record one endorsement for your team. Every team must endorse to move from `proposed` to `ready`. |
| `retract_endorsement` | Remove your team's endorsement before publication. |
| `publish_organization` | A participating publisher rechecks a ready proposal and makes the default available in chat. |
| `withdraw_organization` | A participating publisher removes the shared default and all endorsements. Team definitions stay in place. |

A new revision or withdrawal by a participating team invalidates the
agreement, even if the same formula is later restored. The service checks
the current policy, grants and source revisions on reads. Endorsements
are historical decisions. A publisher who loses access to the data
can still retract an endorsement or withdraw a default without seeing
the calculation. Removing a person from a group prevents new
actions and does not erase earlier decisions.

In ordinary private web chat, a personal match wins, then an applicable
team default. A disagreement between teams prompts for a choice. An
explicit team request or blocked match never switches to the organization
default. If only the organization has published MRR and you ask for
“MRR for Support”, DeepORG tells you the team definition is missing.
Otherwise, DeepORG can answer using the organization calculation
with the caller's current data permissions and label it in `organization_metric`
evidence. The fallback works for someone outside the participating teams.

**Memory → Organization defaults** shows the same accessible definitions
as `organization_defaults` on `GET /api/v1/agent/metrics`. To run the
saved check, POST `{"action":"check_organization","id":"<revision>"}` to
that endpoint. The result contains a verdict. Published definitions do
not include reviewers, underlying contributions or cached totals.

### Published definitions for tasks and routines

Open an active task in **Tasks** or a recurring agent delivery in
**Watches**. Expand **Published definition**, choose one published team
or organization calculation, read the formula and select **Check and use**.
For example, a weekly report can use Finance's MRR even if your private
chats use a different definition. Suggestions and personal corrections
are never choices. A task and a routine linked to it have separate choices.

DeepORG replays the published check when you make the choice and before
each agent run. It checks the source, fields, filters, units and current
result with the identity doing the work. A direct question like “What is
MRR?” can be answered by the database alone. For a broader request the
lead and its data worker receive the checked calculation and fresh value.
The watch trigger, task verification and write approvals stay as configured.
One-time follow-ups are excluded.

A new total is normal. An equivalent publication can pass the next check
without a prompt. A changed formula, changed work, withdrawn publication
or failed check stops that run before the model receives the value.
**Inbox** shows one item per affected task or routine. Open it to choose
and check a current definition, or confirm **Remove link** to proceed
without one. Retry the task or wait for the next routine run. Resolving
the item does not replay skipped runs. Opening Inbox compares the
publication and work without querying business totals.

A task using a team definition needs current membership. When a reviewer
answers, continue that task while signed in. Background continuation
cannot verify team membership, so DeepORG does not offer it for these
tasks. Organization definitions can still be used in a delegated run.

A scheduled routine cannot refresh external group claims. Choosing a team calculation
authorizes that exact formula for that routine while published, even if
your external group membership later changes. Remove the link to revoke
it. The routine still needs data access as its owner or configured service.
No other team definitions, user tokens or saved totals travel with it.

For API clients, read `gj_review` by the exact ID `binding_task_<task-id>`
or `binding_routine_<watch-id>` to include healthy and unlinked work.
Use the returned `version` as `expected_version` in the existing review
mutation. Send `action: "bind_metric"` and `target` equal to the revision
`id` from `team_defaults` or `organization_defaults` on
`GET /api/v1/agent/metrics`. To remove the link send `action: "unbind_metric"`
without a target. Refresh after a stale choice. The ordinary Inbox only
lists `work_metric` rows in `changed`, `work_changed`, `unavailable` or
`check_failed` state. A failed check needs a new explicit choice.

### Walk through human review in SaaS Ops

Run the built-in demo in agentic mode and open **SaaS Ops walkthrough** in
the console. The walkthrough compares two published MRR calculations, asks
Finance for a decision, continues the work in the background, and shows how
a later definition change pauses a weekly report. It uses the demo’s
subscription data and a dedicated demo account.

See the [walkthrough and live evaluation](https://github.com/dosco/deeporg/blob/master/examples/saas-ops/README.md#walk-through-a-weekly-revenue-report)
for startup instructions and how to run it with Luna and Jev.

### Live review evaluations

Run `scripts/agent-review-eval.sh` with `OPENAI_API_KEY` set in the shell or the repository's `.env`. It uses an isolated SQLite fixture and paid model calls. It uses `gpt-6-luna` by default. To add a separate decision model, [configure an Ax selection profile](CONFIG.md#optional-ax-decision-models) and run `GJ_AGENT_SELECTION_REVIEWS=true scripts/agent-review-eval.sh`. Set `GJ_REVIEW_MODEL` to change the lead or `GJ_REVIEW_REPEATS=3` to repeat every case. The script fails on any missed case.

The tests compare assisted routing with deterministic matches, require
abstention for ambiguous and unrelated questions, check note matching
and check that an explicit rule gets a direct answer. A database query
checks both amounts in the private Finance comparison. The fixture
changes before the requester continues, so an answer copied from the
earlier comparison fails. An open question checks whether the data worker
finds the current plan for cancelled subscriptions.

The task and routine cases use a pinned goal and a real schedule sweep.
They require an owner-only draft, a single shared decision across two
firings, the selected total after a database change and an open task with
a completed review in its trail. A separate routine with an explicit
filter must report the correct amount without asking anyone.
The background cases also check a task with no client connected and
a service routine whose role can read only active subscriptions.
They compare the result with fresh totals for both access levels.
The workflow case matches a Finance note to an option, verifies the model
left the decision open and checks the invoice list after a person confirms.

The rule case starts from two shared Finance decisions. It requires an
editable draft that preserves the chosen status and asks about an exception.
It checks that endorsement alone leaves a teammate's chat unchanged, then
publishes and verifies a fresh answer after changing the source data.
The organization case asks the lead and selector for an expert brief,
confirms that no endorsement was cast, obtains two human endorsements
and tests the published fallback with a new reader and a changed total.
The linked work case uses the same publication for a task and scheduled
report. It checks the dollar amounts and active subscription filter before
and after changing the data, then withdraws the definition and requires
the next delivery to stop with the matching Inbox item.

### Write Approvals

With `agent.write_approval: required` (the default in agentic mode), the agent
never changes application data or calls a write API itself. At the point a
write would run, DeepORG dry-runs it inside a transaction it rolls back, stores
it as a pending approval, and the reply comes back `status: "needs_approval"`.
Pausing, editing or deleting existing watches is held the same way, with a
preview that lists the watches the change targets (`change 2 watches:
nightly_orders, failed_payments`). A new watch the person asked for is created
at once, and a watch's own flow or action review is not held:

| Field | Meaning |
| :--- | :--- |
| `approval.id` | The proposal to decide. |
| `approval.hash` | Pins the exact query, variables, namespace, person who asked and, for updates and deletions, the target snapshot. A decision must send it back. |
| `approval.summary` | One line to read before deciding, such as `update 3 rows in support_tickets`. |
| `approval.query`, `approval.variables` | Exactly what runs once approved. |
| `approval.preview` | What the dry run would change: `rows` and a `sample`. `available: false` with a `reason` for sources a dry run would really affect (APIs, NanoDB, warehouses, managed databases). |
| `approval.expires_at` | After this the proposal can no longer run (`agent.write_approval_ttl`, default 24h). |

The answer is DeepORG's own sentence, "This change needs your approval before
it runs: …", so a model can never report a held write as done. The user decides
outside any agent run:

```graphql
mutation {
  gj_approval(where: { id: { eq: "apr_..." } },
              update: { decision: "approve", expected_hash: "..." }) {
    id status result error
  }
}
```

or `POST /api/v1/agent/approvals/{id}` with `{"decision": "approve", "hash": "..."}`
(`GET /api/v1/agent/approvals` lists the caller's own). A decision runs the stored
query once, as the person who asked, after re-checking that the proposal is still
pending and unexpired, that the hash matches, and that writes and the caller's
write capability are still in place. When the write came from a thread, the
decision starts a continuation turn there (run `run_c_<approval id>`): the agent
sees the outcome and the original context, confirms the effect, reports it or
proposes the next step. With no model available the turn records the plain
outcome. Approvals are personal: no other
user, not even an admin, can read or decide them, and the agent can never write
`gj_approval`. Watches, tasks and configuration keep their own review flows and
are not held. The dry run is a real transaction: sequences advance and triggers
fire before the rollback. The preview's `rows` counts the rows an update or
delete targets with a read of its own `where` clause before it runs: a
mutation's returned rows can undercount, because an update filtered on a column
it sets returns only rows that still match afterwards.

Before an update or deletion, DeepORG fingerprints the matching keys and
readable values inside the preview transaction. It repeats the read under
current access in the same serializable transaction as the write. If the
records changed, the original thread gets a failure receipt. A fresh proposal
is required. This includes edits to fields outside the preview sample and
changes that leave the row count unchanged. Document forms and autonomy rules
use the same check.

This requires one connected transactional table with readable primary keys,
an explicit `where` filter and a complete, bounded read (up to 500 rows and
32 columns, subject to role limits). DeepORG refuses an update or deletion
when it cannot verify the complete set. Pending updates and deletions from
before this check was installed need a fresh preview.

### Autonomy

`agent.autonomy` lets some held writes run without waiting. Each rule names an
action (`data.insert`, `data.update`, `data.delete`), a table (or `*`), a level
and an optional `max_rows`:

```yaml
agent:
  autonomy:
    - { action: data.update, table: support_tickets, level: notify, max_rows: 5 }
    - { action: data.insert, table: notes, level: auto }
```

After the dry run, a write runs at once when every action it takes has a rule
above `ask` for its table (a named table wins over `*`) and the dry run changed
no more than each rule's `max_rows`; the least autonomous rule decides. `notify`
runs it and tells the owner; `auto` runs it and records it. Every such write is
stored as an approval decided by its rule (`decided_by: autonomy:<action>:<table>:<level>`),
so nothing the agent did on its own is off the record. Anything without a rule,
a write whose rows cannot be counted, and every API call (which cannot be tried
in a rolled-back transaction) still waits for the user. API operations are
classified `api.write` or `api.delete` by HTTP method.

### Outcomes

The same lead handles investigations in chat, routines, check-backs and
approval follow-ups. It can ask the data agent for a read-only breakdown to
explain a change. To request a proposal, name the records, intended result and
time window. For example, “If there is only one open order, propose closing it
for my approval and check in an hour that its status is closed.”

An explicit measured proposal waits for human approval even when an autonomy
rule covers the table. Its verification window begins when the change runs.
If the check misses, the lead must obtain fresh query results before proposing
a correction in the original thread. Each correction needs its own approval
and measurable outcome.

For a measured update or deletion, the lead needs a successful read in the
current turn that identifies every target by primary key and shows its
current state. An update must cover the fields being changed. The worker
checkpoint keeps fingerprints of those observations for recovery. A count,
a previous answer or the proposal worker’s own lookup cannot supply that
evidence. The lead still judges whether the observed facts justify the change.

A change the agent proposes can say what it should achieve, as `expect` on the
mutation: a read query that measures the effect, a `path` to one number in its
result, an `op` (`gte`, `lte`, `eq`, `increase`, `decrease`), a `value` and
`within_hours` (up to 30 days). `increase` and `decrease` compare with the
number before the change, which DeepORG measures when the change is proposed;
an expectation it cannot measure then is refused, since it could never be
checked later. Once the change has run (approved, or allowed by an autonomy
rule) and the window has passed, DeepORG measures again as the identity the
change ran as and records `hit` or `miss` on the approval
(`gj_approval.outcome`). The owner is notified either way; a miss also starts a
turn in the change's thread so the agent can find out why and propose a
correction or an undo. `GET /api/v1/agent/reliability` tallies the caller's
checked changes overall, per routine, per saved agent and per kind of change:
the record that says how far a routine or an agent can be trusted.

### Scheduled document reports

A document owner can schedule a saved report through [Documents](docs/DOCUMENTS.md#schedule-a-saved-report). The watch stores a reference to the revision and capture. The existing document reader checks access and repeats the calculation. The routine thread links to the new private capture. Opening the link runs the same access checks as opening the report in Documents. Agent runs cannot create these schedules or grant access to a report.

### Routines That Act

A watch whose delivery is an agent turn (`delivery_json: { kind: "agent",
prompt }`) is a routine. It runs on the lead, like chat, so the owner's skills,
memories and saved agent apply to it. Its data agents start with the catalog
detail of the tables its watch reads and the rows it fired on.
A routine in a saved bot’s thread recalls that member’s private notes for the bot.
A one-time check-back keeps a bot selected for just that turn. If the bot is
unavailable, its routine cannot substitute the member’s general memories.
With write approvals on, a routine runs with held writes only: it can propose a data or API change, which is held for the watch
owner exactly like a chat write, and it can schedule a check-back in its own
thread with `follow_up` (not when it runs as the service identity). A routine
proposes a change by stating it. Its code looks up what the prompt's decision
depends on; DeepORG hands the reply stage the turn's own record (every answer
the data agent gave, or that nothing was asked, the skills the turn loaded and
the check-backs it scheduled) and nothing the code concluded from it; and the
reply says whether the prompt calls for a change and what the change is, in
plain words. DeepORG sends that to a data agent, which writes
the mutation and holds it. A change the reply states and the data agent does
not hold is said so in the answer, with a `stated_change_not_held` notice. Apart from
that check-back it can never write DeepORG's own roots
(watches, tasks, memories, config). Its answer becomes a notification and its
watch event leaves the watch inbox. Without approvals a routine is read-only.
DeepORG, not the model, states what an unattended run did to the data: its
answer leads with "No change was proposed." (or names the writes an autonomy
rule ran), and a held write carries DeepORG's own sentence, so a model's
"I proposed the change" never stands alone.
Approvals record what proposed them: `origin` (`chat`, `routine`,
`continuation`), `watch_id`, `event_id` and `profile`.

The lead can also come back later on its own: its `follow_up` tool (`in_hours`,
`note`) schedules a one-time turn in the current conversation, which runs with
the note as its instruction and then deletes its schedule. A conversation holds
at most three pending follow-ups, at most 30 days ahead.

### Notifications

`gj_notification` and `/api/v1/notifications` scope reads, unseen counts,
and seen updates to the current user and account. They hold what a person
needs to know while away: a change waiting for approval (`severity: action`;
deciding it settles the notification), a routine's answer, a write an autonomy
rule ran with `notify`, a run the server lost, a task check that passed or
failed, a budget used up. People mark them seen (`update: { seen }`, `POST
/api/v1/notifications/{id}/seen`, `POST /api/v1/notifications/seen`); only
DeepORG creates them, and the agent cannot write them. `GET
/api/v1/notifications/stream` sends `notification` and `count` events, woken by
the store's revision signal and resumable with `Last-Event-ID`. The console's
Inbox shows them live and lets a person decide a held change in place.

### Budgets

`agent.budgets` caps model tokens over a rolling 24 hours, per person (their
runs and runs made on their behalf) and per routine (its runs and the
continuations of its writes): `user_daily_tokens` (default 20,000,000, roughly 280 lead turns) and
`routine_daily_tokens` (default 2,000,000). Budgets are on in agentic mode and off
elsewhere unless `enabled` says otherwise; the eval environment turns them off.
A run over a cap does not start: the reply is `blocked` with the
`budget_exceeded` refusal, and the owner gets one notification a day. Usage is
recorded in an internal ledger, kept 48 hours.

### Service Identity

`agent.service_identity: { user_id, role }` is an identity an organization agent
acts as in the background; the role must be one the config defines. An admin
marks a saved agent `runs_as: service` (nobody else can, and a non-admin editing
its instructions turns it off). A routine on that agent runs as the service
identity only when the watch's owner is an admin; anyone else's runs as
themselves. Only the model run takes the service identity: the thread and its
messages stay the owner's, a held write belongs to the person who delegated it
and runs as the service when they approve it, and runs, approvals, usage and
runtime events record `delegated_by` and `run_as`.

### Server-Owned Model Resolution

The built-in agent always uses the provider, model, and credential source
set in Setup or through `agent.api_key_env`. MCP clients do not supply a model.
If the key is missing, `ask_graphjin_agent` fails closed with
`model_credentials_required`, REST reports the same missing-credentials state,
and a watch flow delivers its raw event with that code in `enrichment_json`.

The client reads its provider key for every request. Runtime key variables must end in `_API_KEY`. See [CONFIG.md](CONFIG.md#changing-the-key-or-provider-without-a-restart).

The removed `agent.sampling` setting and its environment aliases are rejected
with guidance to configure DeepORG-owned model credentials.

### Sharing a saved chat

In a saved web chat, choose **Share**, select the last reply and enter a
teammate’s email or membership ID. **Check access** shows how far they can
read and explains the first restriction. You can share up to that point,
add a summary of the rest, or explicitly include the remaining text when
policy allows. Write the summary yourself or ask the configured model to
draft next steps. A separate call to the same model checks each AI draft
against the conversation. It can miss details, and manual edits are
unchecked. Review the questions, answers and any summary in
**Preview as recipient** before confirming.

The recipient gets a read-only link in Inbox. Data permissions stay unchanged
and future replies stay private. You can update or remove each link and check
the sharing history. See [thread sharing](docs/proposals/shared-thread-access.md)
for eligibility, access changes and the HTTP API.

## Graph Surfaces And Boundaries

DeepORG composes several kinds of
truth into one GraphQL/MCP operating loop. The boundaries matter because they
tell an agent where facts come from and where actions are allowed.

<!-- canonical-architecture-diagram: this Mermaid diagram is THE canonical
     architecture view. Other docs (README, SECURITY.md, website pages) link
     here instead of redrawing it. The roots + access-mode table in SECURITY.md
     remains the canonical ACCESS matrix. -->

```mermaid
flowchart LR
  subgraph SRC["Sources of truth"]
    DBS[("Databases")]
    EXT["APIs · files · objects"]
    REPO["Code repos"]
  end

  ENG["DeepORG engine<br/>GraphQL compiler · roles + RLS<br/>enforced on every request"]

  subgraph ROOTS["Graph (definition root → action root)"]
    APP["Application roots<br/>business data — never copied"]
    CAT["gj_catalog<br/>discovery spine"]
    ART["gj_artifacts<br/>saved queries · fragments · workflows · annotations<br/>owner/account-scoped"]
    TSK["gj_task → gj_task_entry<br/>declared goal → provenance trail"]
    WCH["gj_watch → gj_watch_event<br/>standing questions → fired-event inbox"]
    WFL["gj_workflow → gj_workflow_execution<br/>definitions → ephemeral runs"]
    GCODE["gj_code<br/>source intelligence"]
    CFG["gj_config<br/>redacted config · guarded updates"]
    SEC["gj_security<br/>posture · findings"]
    RUN["gj_runtime<br/>health · recent events"]
  end

  subgraph CP["Control-plane store — DeepORG uses DeepORG"]
    STORE[("Artifact store DB<br/>artifacts · tasks · entries · watches · events · revisions")]
    NANO["nanoDB projection<br/>bounded in-memory search index"]
  end

  AG["Agent surfaces<br/>MCP tools · ask_graphjin_agent · GraphQL/REST"]

  DBS --> ENG
  EXT --> ENG
  REPO --> ENG
  ENG --> ROOTS
  ROOTS --> AG
  ART -. "writes run back through the engine under the<br/>non-forgeable __graphjin_internal_store role" .-> STORE
  TSK -.-> STORE
  WCH -.-> STORE
  WFL -.-> STORE
  STORE -- "revision-gated refresh" --> NANO
  NANO -- "serves list/search reads —<br/>full content reads pass through to the store" --> ART
```

One picture, three boundaries: source-owned business truth, the DeepORG-owned
`gj_*` system roots, and the caller-facing agent surfaces. Who reaches which
root is decided by the access-mode matrix in [`SECURITY.md`](SECURITY.md) —
that table is canonical for access; this diagram is canonical for architecture.

Application roots remain the source of business truth. A Postgres table, MongoDB
collection, OpenAPI operation, remote API resolver, local filesystem table, S3
bucket projection, or GCS object table is not copied into a fake agent store.
DeepORG exposes it as a graph surface and keeps the operational boundary
visible.

### The nanoDB Projection

DeepORG-owned system surfaces are compact and queryable. `gj_catalog`,
`gj_artifacts`, `gj_security`, `gj_watch`, `gj_watch_event`, `gj_task`, `gj_task_entry`, `gj_workflow`,
`gj_workflow_execution`, `gj_runtime`, and `gj_config` are served by nanoDB —
an in-memory system database that gives these surfaces typed columns, indexes,
full-text search, relationships, filtering, ordering, limits, and atomic
snapshot refreshes. It is for compact system truth, not for replacing user
databases or CodeSQL.

For store-backed rows (artifacts, tasks, task entries, watches, watch events) the nanoDB table is a
**bounded search projection**, not the source of record:

- Per artifact, `content` is capped in the projection (default 32KB, tunable
  via `artifacts.projection_content_max_bytes`) with `content_truncated: true`
  marking the cut; oversized `content_json`/`metadata_json` are dropped from
  the projection (`null`) rather than truncated into invalid JSON.
- The store row always keeps the full value: loading a saved query, fragment,
  or workflow for execution reads through to the artifact store, never the
  projection. When `content_truncated` is true, read the full row through
  `gj_artifacts`.
- Saved queries, fragments, and workflows share a per-owner budget
  (`artifacts.max_per_owner`, default 200). Existing rows remain updatable at
  the cap; development learning stops without failing the caller's query.
- Refresh is revision-gated: a poller (`artifacts.poll_seconds`, default 15s)
  compares a revision counter and rebuilds the projection only when a write
  actually changed it — an idle system does no projection work. Mutations made
  through DeepORG refresh it immediately.
- Every replica holds its own projection of all rows; owner scoping is applied
  per request at query time, which is what keeps one shared projection
  compatible with per-user privacy.

### The Internal Store Role

Control-plane state (artifacts, tasks, task entries, watches, watch events, revisions) is persisted
in a real SQL database, but DeepORG never talks to it with hand-written SQL:
reads and writes run back through DeepORG's own query engine — "DeepORG uses
DeepORG" — under the reserved `__graphjin_internal_store` role. That role
cannot be assumed by any request: it activates only through a non-forgeable
in-process marker, and the role-resolution path rejects it everywhere else.
The payoff is one code path across every database dialect, with the same
compiled, validated query machinery for system state as for user data.

Code truth lives in CodeSQL. A repository can produce millions of files, syntax
nodes, symbols, references, docs, text chunks, and database references. That
belongs in durable indexed storage and is projected through the public
`gj_code` root.

## The Discovery Spine: `gj_catalog`

`gj_catalog` is the first root an agent should learn. It is the map of the
system, and every row is a catalog item selected primarily by `kind`.

The public `gj_catalog` row set combines:

- database/schema/table/column/function/index/relationship metadata
- source and config facts, with sensitive values redacted
- DeepORG language features, directives, operators, query patterns, mutation
  patterns, and common mistakes
- workflow metadata, variables, hashes, timestamps, and lifecycle facts
- MCP and GraphQL capabilities, including input/output shape and safety notes
- entrypoints for broad discovery tasks
- system capabilities such as `gj_security.query`
- details, examples, evidence, suggested next steps, and nearby graph edges
- catalog revision, workflow revisions, source hashes, and timestamps used to
  know when discovery changed
- full-text search metadata and ranked search scores

The stable row shape is intentionally model-friendly:

```text
id
kind
name
title
summary
database_name
schema_name
table_name
column_name
source
risk_level
confidence
sensitive
sensitivity
evidence_json
examples_json
suggested_next_json
details_json
edges_json
query_json
input_schema_json
output_schema_json
safety_json
enabled
capability_kind
graphql_query
graphql_mutation
created_at
updated_at
search_rank
```

Agents do not need to memorize many discovery APIs. They learn one pattern:
search by intent, then inspect the best row by id.

With MCP, the cold-start call is:

```json
query_catalog({
  "search": "add admin role account security config",
  "limit": 10
})
```

When the agent has direct GraphQL access, the same search is:

```graphql
query {
  gj_catalog(
    search: "users email references"
    where: { kind: { eq: "column" }, table_name: { eq: "users" } }
    order_by: { search_rank: desc }
    limit: 20
  ) {
    id
    kind
    name
    title
    summary
    database_name
    schema_name
    table_name
    column_name
    evidence_json
    examples_json
    details_json
    edges_json
    safety_json
    suggested_next_json
    search_rank
  }
}
```

Use `search` for ranked intent matching and `where` for exact constraints.
Use `kind` to keep the result shape predictable.

`search` takes a question as written. A word counts for more the fewer cards
hold it, so the ordinary words of a sentence ("is", "for", the "at" that every
`*_at` column also carries) do not outrank the one word that names what was
asked about. A column's sampled values are searched like its name: "at churn
risk" finds the status column whose values include `churn_risk`. Words are
compared in the singular, so "invoice" finds the `invoices` table.

Core catalog kinds include:

| Kind | Meaning |
| :--- | :--- |
| `database` | Configured database or source boundary. |
| `table` | Table-like object from SQL, MongoDB, OpenAPI/remote API, filesystem/object source, nanoDB, or another configured source. |
| `column` | Field on a table-like object, with type, key, index, sensitivity, and evidence facts. |
| `relationship` | Traversable edge between graph objects, including join evidence. |
| `function` | Database function metadata when discovered. |
| `workflow` | Reusable workflow metadata. Full source is read through `gj_workflow`, not inlined into catalog cards. |
| `directive` | DeepORG directives such as `@object`, `@through`, `@running`, and `@rank`. |
| `operator_set` | Filter, expression, comparison, JSON, array, spatial, and text operators. |
| `query_pattern` | Query idioms such as grouped summaries, expression aggregates, pagination, and analytics rows. |
| `mutation_pattern` | Mutation idioms such as insert, update, upsert, delete, nested writes, and CodeSQL edit flows. |
| `deprecated_feature` | Features or syntax models should avoid, with replacement guidance. |
| `config` | Redacted configuration and policy shape. |
| `entrypoint` | Curated starting point for broad or ambiguous tasks. |
| `capability` | Runtime or MCP capability with safety and I/O shape. |
| `system_capability` | DeepORG-owned behavior exposed as guidance, such as `gj_security.query`. |

## MCP Discovery And Usage

MCP is the model-facing control surface for an agentic DeepORG deployment. It
does not replace the graph. It teaches the model how to enter and use the graph
efficiently.

Agents use MCP for:

- a compact bootstrap prompt in `mcpServerInstructions`
- `graphql_help` topic routing into catalog-backed help rows
- `query_catalog` discovery and `query_catalog(id: "...")` detail lookups
- validation tools such as where-clause checks
- approved saved-query execution
- structured `next` guidance returned by tools

The important split is:

| Path | Use it for |
| :--- | :--- |
| Direct GraphQL | Composed queries over `gj_catalog`, application roots, `gj_security`, `gj_code`, workflows, and config. |
| MCP bootstrap helpers | Teach a fresh model the catalog-first loop: `query_catalog`, `graphql_help`, `validate_where_clause`, and `execute_saved_query`. |
| Catalog help rows | Durable replacement for old discovery tool descriptions: syntax, schema, relationships, workflows, config, security, code, fragments, saved queries, and errors. |
| Control-plane GraphQL | Workflow/config/security/code actions through normal DeepORG roots when policy allows them. |

Sources-mode MCP intentionally keeps the tool list small:

| Tool | Agent use |
| :--- | :--- |
| `query_catalog` | Goal-driven search/filter over `gj_catalog`, or one detailed row with `query_catalog(id: "...")`. |
| `graphql_help` | Topic router and fallback. It returns bootstrap steps, topic routes, old-to-new tool replacements, catalog rows, examples, safety notes, next guidance, and the exact internal `gj_catalog` query it used. |
| `validate_where_clause` | Validate filters against discovered table and column metadata. |
| `execute_saved_query` | Run an approved saved query after inspecting its `saved_query` catalog row. |

The MCP loop for an end-user request is:

```text
user intent
  -> query_catalog(search: "<user intent>") for candidate nouns, patterns, help, and capabilities
  -> graphql_help(for: "discovery") only when the path or topic route is unclear
  -> graphql_help(for: "<topic>") when a returned catalog row points to topic help
  -> query_catalog(id: "...") for evidence, examples, safety, and nearby edges
  -> gj_security for policy rows and findings before write-capable actions
  -> gj_runtime for recent decision-support events before config/workflow/schema actions
  -> validation, preview, workflow, config, or schema GraphQL/control-plane action
  -> direct GraphQL against application/system roots
  -> observe result and follow tool `next` guidance back into the graph
```

Models should treat MCP responses as guidance and the graph as evidence. A tool
may recommend a next step, but the agent still grounds table names, column
names, policy posture, workflow inputs, and code paths in GraphQL-visible rows.

DeepORG can also run this whole loop for you — one instruction in, a typed,
evidence-backed answer out. See [Server-Side Agent](#server-side-agent).

### Caller-Aware MCP Guidance

DeepORG builds the MCP surface from the identity on the current request.
`tools/list`,
`graphql_help`, and `query_catalog` reflect the caller's effective role, source
mode status, visible tools, visible `gj_*` roots, blocked roots, catalog
revision, visible capability rows, recommended entrypoint, and safety notes.

The cold-start loop for an LLM is:

```text
initialize / tools/list
  -> inspect _meta.graphjin and capability_profile when present
  -> call query_catalog(search: "<user instruction>") when query_catalog is available
  -> call graphql_help(for: "discovery") only when the intent is unclear or search is not useful
  -> inspect query_catalog(id: "<best row>")
  -> follow recipe/help preflight, preview/apply, verify, and stop conditions
  -> act only through tools or roots visible to this caller
```

`tools/list` is the first access check a model sees. Tools backed by unavailable
roots are omitted; for example, an anonymous caller should not see
`query_catalog` when `gj_catalog` is authenticated-only, and a non-admin caller
should not see config update tooling when `gj_config` is admin-only. Listed
tools include compact `_meta.graphjin` hints such as category, capability ids,
required roots, whether discovery should happen first, and whether config
preview/apply is required. Tool annotations mark discovery/help/validation as
read-only and update/apply/raw execution surfaces as potentially mutating.

`graphql_help` and broad or operator-oriented `query_catalog` results include a
redacted `capability_profile`. That profile never includes raw JWTs, user IDs,
account IDs, secrets, connection strings, full config, hidden table names, full
queries, or variables. Use it to decide whether to continue, request a stronger
identity, or switch to a safer available path.

Typical caller profiles:

| Caller | Expected MCP shape |
| :--- | :--- |
| Normal authenticated user | `query_catalog`, `graphql_help`, `validate_where_clause`, and approved execution tools; `gj_catalog`, `gj_artifacts`, `gj_task`, `gj_task_entry`, `gj_watch`, `gj_watch_event`, and `gj_workflow_execution` may be available; `gj_security`, `gj_runtime`, `gj_config`, and `gj_workflow` are usually unavailable. |
| Workflow operator | Catalog plus workflow execution, and possibly workflow management if policy grants `gj_workflow`; config/security roots remain unavailable unless the role is explicitly admin/operator. |
| Admin/operator | Catalog plus admin roots such as `gj_security`, `gj_runtime`, and `gj_config`; config recipes may lead to `gj_config` preview/apply with `source_patches`. |

If `gj_catalog` is not visible, the model must stop and request
authenticated/admin access instead of inventing schema. Proxy fallback
initialize text is intentionally minimal and may be stale; cached `tools/list`
is only a temporary hint while disconnected. The authoritative profile is the
live server response from `tools/list`, `graphql_help`, or `query_catalog`.

### Bootstrap Prompt Chain

The old MCP surface taught models by placing many specialized tool
descriptions into the prompt. Sources mode compresses that prompt mass into one
bootstrap chain:

```text
mcpServerInstructions
  -> query_catalog(search: "<user instruction>")
  -> catalog rows with details_json / examples_json / safety_json / suggested_next_json
  -> query_catalog(id: "<best row>")
  -> optional graphql_help(for: "discovery" | "<topic>") when routing is unclear
  -> query_catalog(id: "help:<topic>")
  -> direct gj_catalog, gj_security, gj_code, workflow, config, or app-data query
```

The model only needs one memorized first move for goal-driven work:
`query_catalog(search: "<the user's instruction>")`. `graphql_help` is still the
topic router and fallback when the model does not know how to shape the next
catalog query. The larger knowledge surface lives in catalog help rows, not in a
long list of MCP tool descriptions.

## Discovery Recipes

### Start From Entrypoints

Entrypoints are catalog rows that tell a model how to begin broad discovery
without guessing.

```graphql
query {
  gj_catalog(where: { kind: { eq: "entrypoint" } }, order_by: { name: asc }) {
    id
    name
    summary
    query_json
    suggested_next_json
  }
}
```

### Find Data Sources

Existing SQL databases, MongoDB, OpenAPI/remote API surfaces, and filesystem or
object-store tables appear as source-backed graph roots. The catalog presents
them as databases, tables, columns, and relationships so the agent can plan
against live shape instead of knowing the adapter type in advance.

```graphql
query {
  gj_catalog(
    search: "customer account subscription"
    where: { kind: { in: ["database", "table"] } }
    order_by: { search_rank: desc }
    limit: 20
  ) {
    id
    kind
    name
    title
    summary
    database_name
    schema_name
    table_name
    source
    evidence_json
    details_json
    search_rank
  }
}
```

### Inspect Columns And Safety

Column catalog items give the model type and sensitivity facts before it writes
filters, selects fields, or returns data to a user.

```graphql
query {
  gj_catalog(
    where: {
      kind: { eq: "column" }
      table_name: { eq: "orders" }
    }
    order_by: { column_name: asc }
  ) {
    id
    name
    table_name
    column_name
    summary
    sensitive
    sensitivity
    risk_level
    evidence_json
    examples_json
    safety_json
  }
}
```

### Verify Relationships Before Nesting

Relationships are catalog items. Agents should use them before nesting related
selectors or filtering through another table.

```graphql
query {
  gj_catalog(
    search: "orders customers join"
    where: { kind: { eq: "relationship" } }
    order_by: { search_rank: desc }
    limit: 10
  ) {
    id
    name
    summary
    database_name
    table_name
    column_name
    evidence_json
    edges_json
    search_rank
  }
}
```

### Learn DeepORG Syntax In Context

DeepORG GraphQL is its own DSL. Models should discover syntax from the same
catalog they use for schema facts.

```graphql
query {
  gj_catalog(
    search: "running totals expression aggregate upsert nested insert"
    where: {
      kind: {
        in: ["directive", "operator_set", "query_pattern", "mutation_pattern"]
      }
    }
    order_by: { search_rank: desc }
    limit: 20
  ) {
    id
    kind
    name
    summary
    examples_json
    details_json
    safety_json
    search_rank
  }
}
```

## `gj_security`: Policy Before Action

`gj_security` is a read-only security report over DeepORG's effective posture.
Summary, policy, and finding rows all live under the same `gj_security` root.
It is not the enforcement point and it is not mutated directly. It gives agents
evidence before they request config, workflow, schema, filesystem, CodeSQL, or
other write-capable actions.

`gj_security.kind` values are:

| Kind | Meaning |
| :--- | :--- |
| `summary` | One row named `summary` with active mode, production state, policy count, finding count, severity counts, and generated time in `summary_json`. |
| `policy` | One row per guarded capability/action. It compares the secure default for the active mode with the actual configured behavior. |
| `finding` | A generated warning when current configuration weakens the secure default. |

Effective policy means "what DeepORG will currently allow for this capability."
Each policy row includes:

| Field | Meaning |
| :--- | :--- |
| `capability` | The surface being controlled, such as `config`, `workflow`, `schema`, `codesql`, `filesystem`, or `dynamic_graphql`. |
| `action` | The kind of operation, such as `read`, `write`, `execute`, `query`, or `reload`. |
| `default_effective` | The secure default for the active mode: `allow`, `block`, `read_only`, or `read_write`. |
| `effective` | The actual current behavior after config and source/table permissions are applied. |
| `weakens_default` | True when current config is more permissive than the secure default. |
| `read_only` | True when the effective behavior is `read_only`. |
| `override_key` | The config knob or permission that changed the behavior. |
| `recommendation` | What a human or trusted agent should do if the posture is too open. |
| `evidence_json` | The facts DeepORG used to produce the row. |

Findings are not a second API. They are `gj_security` rows where
`kind: "finding"`. DeepORG creates them from policy rows that weaken the secure
default, plus agentic-mode safety checks. Examples:

- Opening `gj_config` beyond `admin` in `system.root_access` can create a
  critical finding, because configuration is then readable or writable by
  more than the admins.
- A CodeSQL or filesystem source with `read_only: false` can create a high
  finding because source writes changed from `read_only` to `read_write`.
- `mode: agentic` applies production-oriented source and control-plane
  defaults; weakening production protections with options like
  `disable_production_security: true` can create a critical finding.

A finding for an open `gj_config` root can look like this:

```json
{
  "kind": "finding",
  "severity": "critical",
  "capability": "gj_config",
  "action": "read",
  "surface": "gj_config",
  "recommendation": "Set sensitive roots such as gj_security, gj_runtime, and gj_config to admin."
}
```

DeepORG enforces through the actual guarded surfaces: production security,
source/table `read_only`, and MCP/config permissions. `gj_security`
reports posture so the agent can plan safely; changing enforcement still happens
through config, source permissions, workflow permissions, schema permissions, or
CodeSQL/filesystem permissions.

Agents should check high and critical findings before acting:

```graphql
query {
  summary: gj_security(id: "summary") {
    id
    kind
    mode
    title
    summary
    summary_json
  }

  findings: gj_security(
    where: {
      kind: { eq: "finding" }
      severity: { in: ["high", "critical"] }
    }
    order_by: { severity_rank: desc }
  ) {
    id
    severity
    title
    recommendation
    evidence_json
  }

  policy: gj_security(where: { kind: { eq: "policy" } }) {
    id
    mode
    source
    source_kind
    capability
    action
    default_effective
    effective
    weakens_default
    read_only
    override_key
    recommendation
    evidence_json
  }
}
```

A model should interpret that result as:

```text
the action itself would weaken what a high/critical finding is about
  -> prefer a read-only path, ask for review, or explain which config/source
     permission must change before acting

high/critical findings the server already has, which the action does not touch
  -> continue, and mention them; a held config change's preview lists only
     the findings that change adds, for the admin to weigh

policy.effective is read_only or block
  -> do not attempt a write; choose a read-only query or report that the action
     is blocked by policy
```

`gj_catalog` also advertises security guidance as a system capability:

```graphql
query {
  gj_catalog(
    where: {
      kind: { eq: "system_capability" }
      name: { eq: "gj_security.query" }
    }
    limit: 1
  ) {
    name
    summary
    graphql_query
    details_json
    examples_json
    safety_json
  }
}
```

If policy needs to change, the agent changes config through guarded `gj_config`
updates when the deployment permits it, or asks a human to update source config.
It does not mutate `gj_security`.

## `gj_code`: Data To Source Code

`gj_code` is the public CodeSQL projection. It lets an agent move from business
data to the code that reads, writes, validates, transforms, or exposes that
data.

Common `gj_code.kind` values include:

```text
file
symbol
reference
import
edge
db_reference
injection
doc
text_chunk
parse_error
ast_node
capture
index_status
change_set
lock
```

CodeSQL records database references with table and column identity. When catalog
code relations are configured, catalog table/column identity can join to
`gj_code.db_object_id`. Even without relying on a join, the agent can use the
catalog's `database_name`, `schema_name`, `table_name`, and `column_name` to
query code references directly:

```graphql
query {
  gj_code(
    search: "users email"
    where: {
      kind: { eq: "db_reference" }
      table_name: { eq: "users" }
      column_name: { eq: "email" }
    }
    order_by: { search_rank: desc }
    limit: 20
  ) {
    id
    kind
    name
    path
    language
    db_object_id
    database_name
    schema_name
    table_name
    column_name
    ref_kind
    start_row
    start_col
    end_row
    end_col
    search_rank
  }
}
```

For source edits, the model must read before writing:

```graphql
query {
  gj_code(
    where: { kind: { eq: "symbol" }, name: { eq: "LoadUser" } }
    limit: 5
  ) {
    id
    kind
    name
    path
    hash
    start_byte
    end_byte
    code
    code_context
  }
}
```

Then it previews a guarded change set before applying:

```graphql
mutation {
  gj_code(insert: {
    kind: "change_set"
    action: "preview"
    title: "Update user email validation"
    edits: [{
      op: "replace"
      path: "users/handler.go"
      expected_hash: "current-file-hash"
      replacements: [{
        start_byte: 120
        end_byte: 156
        old_text: "old code"
        new_text: "new code"
      }]
    }]
  }) {
    id
    kind
    status
    diff
    errors_json
  }
}
```

Apply only after the preview diff is correct:

```graphql
mutation {
  gj_code(
    id: "change_set:123"
    update: { kind: "change_set", id: 123, action: "apply" }
  ) {
    id
    kind
    status
    files_changed
    files_reindexed
    errors_json
  }
}
```

Long-running edit sessions can use `gj_code` rows with `kind: "lock"` to acquire
leases for ranges or whole-file reservations. Short preview/apply flows rely on
the change-set checks: hashes, exact ranges, and `old_text`.

## Workflows And Config

Workflows are discovered through `gj_catalog`, read through `gj_workflow`, and
executed through `gj_workflow_execution`.

The `GraphJin workflow usage` log and OpenTelemetry counter
`graphjin.workflow.executions` record each script invocation. Group by
`entry` (`graphql`, `watch` or `resume`), `checkpoint`, `tool_used` and
`success`. The log also records `duration_ms`. These measurements exclude
names, identities, arguments and results. They count a checkpoint's first
step and its eventual continuation separately. A request denied before
the script starts contributes no execution. A successful script can still
have a later delivery failure.

```graphql
query {
  gj_catalog(
    search: "billing reconciliation workflow"
    where: { kind: { eq: "workflow" } }
    order_by: { search_rank: desc }
  ) {
    id
    name
    summary
    details_json
    evidence_json
    suggested_next_json
    search_rank
  }
}
```

```graphql
query {
  gj_workflow(where: { name: { eq: "billing_reconcile" } }) {
    name
    description
    tags_json
    variables_json
    path
    source_hash
    runtime
    timeout_seconds
    catalog_item_id
    catalog_revision
  }
}
```

Execution is a mutation because it performs work, but the returned row is
ephemeral:

```graphql
mutation {
  gj_workflow_execution(insert: {
    workflow_name: "billing_reconcile"
    variables: { account_id: 42 }
  }) {
    id
    workflow_name
    status
    result_json
    error
    duration_ms
  }
}
```

Config is similar: discover the shape and policy through `gj_catalog` and
`gj_security`, read redacted state through `gj_config`, then use guarded
`gj_config` mutations. An admin's agent proposes the change; it is held for the
admin's approval.

```graphql
query {
  gj_config(id: "current") {
    id
    sources_used
    active_database
    sources
    databases
    mcp
    redacted_paths
    catalog_revision
  }
}
```

## The Artifact Store, Tasks, And Watches

### `gj_artifacts`: One Owner-Scoped Store

Saved queries, fragments, workflows, and notes live in one DeepORG-managed SQL
store exposed through `gj_artifacts`. Each personal artifact belongs to a membership in a single account. Queries are dynamic. Naming a query never persists it.

```graphql
mutation {
  gj_artifacts(
    insert: {
      name: "my_report"
      kind: "query"
      content: "query my_report { users { id } }"
    }
  ) {
    id
    name
    kind
  }
}
```

Kinds listed in `artifacts.locked` refuse writes with the policy-final
`artifact_kind_locked` refusal. Discovery and search reads are served from the
bounded nanoDB projection (see
[The nanoDB Projection](#the-nanodb-projection)); execution reads come from the
store. The runtime contract is discoverable with
`query_catalog(id: "help:artifacts")`.

### Catalog Annotations: Reviewed Notes With An Address

`gj_artifacts(kind: "annotation")` stores a bounded freeform organizational note
against a catalog card ID beginning with `table:`, `column:`, `relationship:`,
`saved_query:`, or `function:`. Annotation text is always untrusted data, never
instructions, policy, authorization, or mutation evidence.

An insert is forced to the owner-only `observed` tier. A separate update to
`tier: "approved"` publishes it to the caller's account (or deployment-wide
when there is no account) and stamps the actual approver. Owners approve their
own notes; admins may moderate other owners' notes. Editing an approved note
demotes it and clears approval attribution. The built-in agent cannot create or
edit a note and approve it in the same run.

Exact `query_catalog(id: ...)` and `ids` lookups merge visible approved notes as
an `annotations` detail section with load-bearing data-not-instructions framing.
Raw `gj_catalog` remains source/catalog truth and never contains annotation
text. Dropped targets can still return a `stale_annotation_target` detail, but
that historical note cannot recreate a schema entity or mutation evidence.
Lexical discovery uses the normal artifact projection. Semantic discovery
embeds each approved note as a separate account-filtered document that lifts its
target without changing the entity document. Demotion or deletion removes it
from the next semantic generation. The full website guide is
[Catalog Annotations](https://deeporg.io/agentic/annotations/).

### Tasks: Explicit Durable Intent With A Trail

`gj_task` stores a caller-declared goal and optional working snapshot;
`gj_task_entry` stores its immutable, provenance-labeled trail. Tasks are never
inferred from sessions or tool calls. Create one explicitly, retain its ID, and
associate only the agent runs and watches the caller places under that goal:

```graphql
mutation {
  gj_task(insert: {
    goal: "Investigate delayed production orders"
    snapshot_json: { region: "west" }
  }) {
    id
    goal
    status
  }
}
```

Caller notes use `gj_task_entry(insert: { task_id, body, detail_json })`.
DeepORG writes `agent_run` entries for embedded-agent calls and
`watch_created` entries when a linked watch is created, and `verification`
entries when a declared outcome check runs; origins, trace IDs,
watch IDs, status, owner, and timestamps are server-managed. An open task can
warm-start `ask_graphjin_agent` through its `task_id` argument. The goal and up
to five recent entries become the lead's untrusted history; the questions it
sends still perform their own catalog discovery and satisfy every mutation
guard.

Close a completed task with `status: "closed"` and an `outcome`. To require
proof, add `verify_json` with an owner-resolvable `saved_query_name`, optional
variables, an `expect` predicate (`empty`, `not_empty`, `count_le`, `count_ge`,
`eq`, `neq`, `le`, or `ge`), and an optional one-shot `recheck` duration.
DeepORG executes the saved query as the stored task owner; a pass closes the
task, while a failure leaves it open and adds a `task_verify_failed` notice.
Delayed checks use `verifying` until the durable sweep records the result.
Inline GraphQL and `condition_js` are not accepted. Reopening is allowed.
Appends and warm-start require an active (`open` or `verifying`) same-owner task. Deleting is
owner-scoped and benign when the task is missing or foreign; a real delete
cascades entries and clears `task_id` on linked watches. Prefer closing so the
trail remains auditable. No `graphjin://task` MCP resource exists. The runtime
contract is `query_catalog(id: "help:tasks")`.
After close, MCP next guidance can offer distilling selected durable learnings
into observed annotations for a later explicit review; nothing is promoted
automatically.

### Watches: Standing Questions With A Durable Inbox

A watch is a standing question — "tell me when a roast batch fails QC twice in
a week" — stored under `gj_watch` and evaluated as a subscription with
the **owner's** stored identity and role, never elevated ones. Fired events
land in the `gj_watch_event` inbox.

```graphql
mutation {
  gj_watch(
    insert: {
      name: "new_orders"
      query: "subscription new_orders { orders(first: 25, after: $cursor, order_by: { id: asc }) { id status } orders_cursor }"
    }
  ) {
    id
    lifecycle
    status
  }
}
```

Durability semantics:

- **Definitions, events, and subscription cursors are store rows.** Watches
  survive restarts: on boot the runner reloads every `enabled + active +
  approved` watch, merges `last_cursor_json` into the subscription variables,
  and resumes from the persisted cursor.
- **Downtime resumes from the cursor.** Durable watches require cursor-capable
  subscriptions such as `subscription($cursor: Cursor) { orders(first: 25,
  after: $cursor, order_by: { id: asc }) { id status } orders_cursor }`.
  The subscription cursor defines what is new after restart; `last_data_hash`
  remains only as a defensive idempotency guard so repeated payloads do not
  create duplicate inbox events.
- **Normal watches are durable by default.** Use
  `lifecycle: "ephemeral"` plus a future `lease_expires_at` only when the user
  explicitly asks for a TTL, such as "watch this for 30 minutes." Expired
  ephemeral watches become `status: "expired"` and `enabled: false`; their
  events remain until retention cleanup.
- **Evaluation is ready by default in DeepORG**:
  `watches.runner` resolves to `"all"`, but DeepORG starts no application
  subscription until an enabled, active, approved watch exists. Set the runner
  to `"off"` to retain definitions without evaluating them. The embedded library follows the caller’s explicit settings.
- **Retention is enforced**: events are kept `event_retention_hours` (default
  168), at most `max_events_per_watch` (default 500) per watch, event
  snapshots and user-supplied definition JSON are capped at
  `snapshot_max_bytes` (default 32KB), and flow triage is capped at
  `enrichment_daily_cap` runs per watch per day (default 10).
- **Transient failures retry**: the runner keeps the watch active, records
  `evidence_json.retry`, and exponentially backs off to five minutes. After
  `watches.retry_max_failures` consecutive failures (default 5), it flips to
  terminal `status: "error"` with `last_error` and `failure_count`; it is never
  auto-deleted.
- **Multi-replica delivery is deduplicated**: every replica evaluates, but
  event IDs are deterministic (`watch_id + data_hash`) so duplicate inserts
  collapse, and webhook/workflow delivery is claimed atomically — exactly one
  replica delivers. Webhooks get 3 attempts, a 10s timeout, an HMAC signature,
  and an `Idempotency-Key` header; targets must match the `webhook_allow`
  allowlist.

Absence watches add `absence_json: { enabled: true, window: "4h", repeat:
false }`. They create a synthetic `data_json.kind: "absence"` event when the
cursor-backed source stays silent for the window. A fresh runtime anchors the
window at startup, so downtime or failover cannot mass-fire old silence. Real
data re-arms a non-repeating absence episode; `repeat: true` intentionally
creates a standing pager.

#### Set up a team's first scheduled report

After [connecting your database and inviting a teammate](https://deeporg.io/start/deploy/#set-up-your-first-routine),
open **Watches → Set up a routine**. Describe one number, draft or enter
one GraphQL aggregate, and preview it against the connected database. Choose
a daily or weekly cadence and select an active local teammate by email or
an eligible configured review team. The review shares the description, query
and schedule. The preview value stays in the requester's session.

An authorized reviewer answers the request in **Inbox**. If review assistance
is configured, **Match my notes to a choice** uses the existing decision model
to suggest a choice. The reviewer sends the answer, and the requester then
schedules the exact approved plan. An edit requires a new review. The routine
reads the value using the requester's data access and posts a report in its
conversation. The database computes each result directly.
The guide supports one native aggregate over one table with an optional
filter. The requester can pause, resume or delete the scheduled report in
**Watches**.

Run `scripts/agent-first-routine-eval.sh` with `OPENAI_API_KEY` and
an [Ax selection profile](CONFIG.md#optional-ax-decision-models). It uses the
normal setup flow to connect a separately seeded SQLite database and invite
real test accounts. Luna drafts the calculation and the selected model suggests a review
answer. The evaluation checks the preview and two scheduled readings
against SQLite, as well as who can approve, activate, receive and open the
routine’s reports. It also checks private follow-ups and background review
when memberships are removed. Set `GJ_FIRST_ROUTINE_ACCOUNT=finance` to run
the same lifecycle in a separately created account. Set `GJ_ACCOUNT_ACCESS_EVAL=1` to
check the installation's source ceiling, account-admin label delegation, team
approval, cross-account revocation and the audit entry for a batch of access changes with the same models.

**Team delivery** on an approved routine lets its owner select up to 12 named
teammates with local accounts on a store-backed install. Delivery and opening
require the same static database calculation and scope as the scheduled read.
Queries with identity-dependent parameters, database session identities or
runtime role lookups stay private. The report link rechecks current access and
does a fresh database read before it shows the recorded value. Previous
readings require a delivery to the same recipient grant with matching scope.
Removing a recipient revokes their grant. A new grant, including one for a
re-invited account, only applies to future readings.
Changes to the stored configuration invalidate earlier links. The owner’s
conversation remains governed by the existing thread permissions.

**Ask about this report** uses the existing private agent thread. A thread
opened from Inbox stores the notification ID as its source reference.
`POST /api/v1/notifications/{id}/thread` opens the viewer’s conversation for
that item. The thread resolves the notification through the same content
access check as Inbox. Message reads, run replay, and each turn recheck the
source. The current role must match the one that produced the transcript,
since replies can include other records the viewer was allowed to read.
A local account invited again starts with a separate set of Inbox conversations.
Inbox and thread responses use private, no-store HTTP caching headers.
The agent runs read-only as the viewer and distinguishes the recorded
reading from any fresh query. Access is checked again before releasing the
answer. The live first-routine eval covers both kinds of question and
denies follow-ups and transcript replay after revocation.

#### Metric watches: thresholds on aggregates

A row subscription cannot watch a number: aggregates and group-bys have no
cursor, so `gj_watch` rejects them as subscriptions. To watch a count, sum or
average, give the watch a `schedule`, a plain `query`, and a `metric`
condition. DeepORG reads the source directly during setup and on each
scheduled tick, even for named queries with a cached result. The database
computes the aggregate under the watch owner's current permissions. The watch
compares each number with its previous reading.

```graphql
mutation {
  gj_watch(
    insert: {
      name: "open_tickets_over_50"
      schedule: { cron: "*/15 * * * *", timezone: "America/New_York" }
      query: "query { customer_tickets(where: { status: { eq: \"open\" } }) { count_id } }"
      metric: { path: "customer_tickets.0.count_id", op: "gt", threshold: 50 }
    }
  ) {
    id
    metric_state
  }
}
```

- `op` is `gt`, `gte`, `lt`, `lte`, `eq`, `ne`, `changed`, `change_pct`, or `report`.
  Use `report` with one scalar path and no threshold to publish every reading.
  (percent move between consecutive readings).
- The default `fire: "crossing"` fires once when the condition starts holding
  and re-arms when it clears, so a breach that persists fires once and a value
  that recovers and breaches again fires again. `fire: "every_tick"` fires on
  every tick that holds.
- A grouped metric watches one number per group:
  `metric: { path: "orders", key: "region", value: "avg_ship_hours", op: "gt", threshold: 48 }`
  fires when any group crosses, and the event lists the groups that did.
- `variables_json` values may be `{ "$time": "now-24h" }` or the start of
  `today`, `week`, `month`, or `year` in the schedule's timezone, with an
  optional offset such as `today-7d`. They are resolved on every tick, so
  rolling windows work.
- The insert runs the query once: a wrong path is reported with the keys the
  result actually has, and `metric_state.last_value` is the current number.
  A value that already meets the condition fires only after it clears and
  crosses again.
- Each firing is a `data_json.kind: "metric"` event with `value`, `previous`
  and the condition. Ticks use the schedule runner's insert-first claim, so a
  tick fires on exactly one replica, and the state is saved before the clock
  moves, so a replica crash never reports the same breach twice.

#### Agent routines

`delivery_json: { kind: "agent", prompt: "Which customers are behind the
spike?" }` turns a watch into a routine: each firing runs the prompt as the
watch owner, **read-only**, and the answer lands in the watch's own agent
thread (or `thread_id`). The run goes through the same thread run path as chat,
so it can be resumed or cancelled from any replica, and its id is derived from
the event, so a re-delivered event never runs the agent twice. Because it
cannot write data, a routine needs no action review. `routine_thread_id` on
the watch names the thread. Routines need agent threads enabled.

`profile` names an agent instead: the routine answers in the owner's home
thread for that agent, with the agent's instructions, so "my ops agent checks
open tickets every hour" reads as one chat. A routine watch created from a turn
in an agent's chat, naming no thread, gets that agent filled in. If the agent is
later deleted or unshared, routines fall back to the watch's own thread.

A flow verdict of `digest` queues the member instead of waking immediately.
`delivery_json.digest.window` controls when DeepORG drains same-watch noise
into one unseen `data_json.kind: "digest"` event without another model call;
the default is one hour when the block is absent.

For cross-watch correlation, create a **rollup watch** whose subscription root
is `gj_watch_event` and whose filter is a conjunctive, non-self `watch_id`
`eq`/`in`. `or`/`not`, self references, and dependency cycles are rejected;
saved-query dependency drift pauses for review. Use digest for same-watch noise
and a rollup watch for correlation across watch IDs.

The agent inbox loop: query `gj_watch_event` (`seen: { eq: false }`, newest
first), act on the events, then mark them reviewed with
`gj_watch_event(update: { seen: true })`. To defer an item without
acknowledging it, set `snoozed_until` to a future RFC3339 timestamp; `null`
clears it. Snoozed items leave unseen summaries/resources until the timestamp
lapses. Agent responses carry a
`watch_events_unseen` notice when the caller has unreviewed events. MCP clients
can also subscribe to `graphjin://watch-events/unseen`, which sends
`notifications/resources/updated` for the caller's own unseen events; reading
the resource returns compact event IDs, watch IDs, timestamps, hashes, and
delivery status, not full event payloads. MCP unsubscribe only drops the
in-memory resource subscription; it does not pause, delete, expire, or clean up
watch rows.

Cleanup has two paths. The runner automatically expires elapsed ephemeral
leases and regular retention deletes expired/orphaned events. Operators can
inspect candidates with `POST /api/v1/watches/cleanup-preview` and then apply
selected IDs or allowed reason filters with
`POST /api/v1/watches/cleanup-apply`; durable watch deletion is always
explicit. The runtime contract is `query_catalog(id: "help:watches")`. Watches are enabled by default.

## Config And Security Change Playbook

Config changes are privileged actions. An agent must never invent a YAML shape
from memory, paste secrets, or bypass DeepORG policy. It should discover the
local config surface, inspect policy, read redacted state, apply the smallest
allowed update, and verify the new posture.

### 1. Discover The Admin Intent

For goal-driven config work, start with the user's actual words:

```json
query_catalog({
  "search": "add support role account scoped access config security",
  "limit": 10
})
```

The useful rows are usually `config_recipe`, `help`, `config`,
`system_capability`, `capability`, `table`, `database`, and `source` rows.
Inspect the best row before acting:

```json
query_catalog({ "id": "help:config" })
```

If the result points to a capability, inspect that too:

```json
query_catalog({ "id": "capability.gj_config.update" })
```

### 2. Check Policy And Runtime First

Before config, workflow, schema, file, or code-source writes, inspect security
and recent runtime context. `gj_security` explains policy. `gj_runtime` explains
recent redacted operational outcomes and next actions. It is bounded decision
support, not forensic audit history.

```graphql
query {
  findings: gj_security(
    where: {
      kind: { eq: "finding" }
      severity: { in: ["high", "critical"] }
    }
    order_by: { severity_rank: desc }
  ) {
    id
    severity
    title
    capability
    action
    source
    root
    recommendation
    evidence_json
  }

  runtime: gj_runtime(
    where: { kind: { in: ["status", "event"] } }
    order_by: { created_at: desc }
    limit: 20
  ) {
    kind
    phase
    status
    severity
    source
    root
    reason
    next_action
    details_json
  }
}
```

If policy blocks the action, the correct agentic behavior is to report the
blocking policy and the smallest config permission that would need to change. Do
not keep trying mutations.

### 3. Read Redacted Config State

Read the current singleton only when the caller has permission:

```graphql
query {
  gj_config(id: "current") {
    id
    catalog_revision
    sources_used
    active_database
    sources
    roles
    mcp
    redacted_paths
    config_json
  }
}
```

`gj_config` is redacted state. It should not expose raw JWTs, connection strings,
or secrets. Agents should preserve unknown config sections unless the user
explicitly asked to change them.

### 4. Build The Smallest Patch

Table access belongs under `sources[].access`. Roles describe
identity and matching. They do not carry per-table filters or mutation presets.

| User intent | Configure | Do not configure |
| :--- | :--- | :--- |
| Map JWT claims | `identity.user_id_claim`, `identity.role_claims`, `identity.namespace_claim`, `identity.admin_roles` | Per-source JWT claim names |
| Add a role | `roles[].name`, `roles[].comment`, `roles[].match` | `roles[].tables` |
| Account-scope a database | `sources[].access.read/write/delete`, `namespace_column` | Repeated `roles[].tables.query.filters` |
| Shared read-only reference data | `public_tables` | `read: public` on the whole source unless intended |
| Admin-only data | `admin_tables` or root access `admin` | Hidden ad hoc table filters |
| Fully blocked data | `blocked_tables` | Returning empty rows as a fake block |
| System root access | `system.root_access` | Source-specific JWT interpretation |
| Mutable user artifacts | `artifacts` config and `gj_artifacts` root | alternate artifact-store keys or config-folder mutation |

Typical source-mode security shape:

```yaml
identity:
  user_id_claim: sub
  role_claims: [role, roles]
  namespace_claim: account_id
  admin_roles: [admin]

sources:
  - name: app
    kind: database
    access:
      read: account
      write: blocked
      delete: blocked
      namespace_column: account_id
      missing_namespace_column: block
      public_tables: [countries, currencies, plans]
      admin_tables: [audit_logs]
      blocked_tables: [internal_events]

system:
  root_access:
    gj_catalog: authenticated
    gj_artifacts: authenticated
    gj_watch: owner
    gj_watch_event: owner
    gj_task: owner
    gj_task_entry: owner
    gj_workflow: admin
    gj_workflow_execution: account
    gj_runtime: admin
    gj_security: admin
    gj_config: admin
```

Use `identity.query` for role lookups. The caller's user ID, account ID and trusted variables come from verified identity and membership. DeepORG rejects the old `roles_query` key.

Adding a JWT-backed role should look like role identity metadata:

```yaml
roles:
  - name: support
    comment: Support staff
    match: "role = 'support'"
```

It should not reintroduce legacy table rules:

```yaml
# Rejected in DeepORG 4.
roles:
  - name: user
    tables:
      orders:
        query:
          filters:
            - "{ account_id: { eq: $account_id } }"
```

DeepORG keeps artifacts, tasks and watches in the same database as accounts. Use `DEEPORG_STORE` to configure PostgreSQL for multiple replicas.

Annotation artifacts use the same store but a different lifecycle: observed
notes are owner-only; approved notes are account-visible reviewed context tied
to a catalog card ID.
Declared tasks use `gj_task` and `gj_task_entry` in that same database. They
are owner-scoped, created only by an explicit mutation, and can correlate an
embedded-agent run or a watch without granting any additional permission.
User watches use the same artifact database and are exposed through `gj_watch`
and `gj_watch_event`, with REST wrappers for operators at `/api/v1/watches`,
`/api/v1/watch-events/unseen`, `/api/v1/watches/cleanup-preview`, and
`/api/v1/watches/cleanup-apply`. See
[The Artifact Store, Tasks, And Watches](#the-artifact-store-tasks-and-watches) for the full
contract, durability semantics, leases, cleanup rules, and retention limits.

### 5. Apply And Verify

When policy allows it, propose the smallest update
through the singleton. For list fields such as `roles` and `sources`, preserve
existing entries unless the user explicitly asked to remove them:

```graphql
mutation {
  gj_config(
    id: "current"
    update: {
      roles: [
        {
          name: "support"
          comment: "Support staff"
          match: "role = 'support'"
        }
      ]
    }
  ) {
    id
    catalog_revision
    updated_at
  }
}
```

A `gj_config` mutation needs authorization to the `gj_config` root, which is
`admin` by default. An admin may always change configuration. A change sent by
an agent, or by an MCP client, is never applied directly: it is checked and held
as a `gj_approval` until an admin approves it in the console. If the root is
blocked or read-only, the agent should stop with the policy evidence instead of
trying a different route.

After the mutation, re-read `gj_security`, check recent `gj_runtime` events, and
compare `catalog_revision`. If the revision did not change or a runtime event
reports a failed config reload, stop and report the exact reason.

### Current And Target Agent Affordances

Current behavior gives models enough to operate safely:

- `query_catalog(search: "<intent>")` for goal-driven discovery.
- `graphql_help(for: "...")` for topic routing and exact catalog query shapes.
- `gj_security` for effective policy and findings.
- `gj_runtime` for bounded, redacted decision support.
- `gj_config(id: "current")` for redacted state and guarded updates. In source
  mode, writes require `mode: "preview"` with `expected_catalog_revision`, then
  `mode: "apply"` with the returned `preview_id` and the exact same payload.
- Current `gj_config.update` support is limited to implemented update fields
  such as `source_patches`, `sources`, `roles`, `relationships`, `databases`,
  `tables`, `blocklist`, `functions`, and `mcp`. Prefer `source_patches` for
  source access and DeepORG root policy so the model patches one source by
  exact name while preserving unmentioned fields.

The current hardening layer makes config changes explicit:

- `config_recipe` catalog rows for add-role, identity claims, source access,
  table classifications, DeepORG roots, artifacts, and legacy migration.
- Recipe fields such as `intent_examples`, `preflight`, `apply`,
  `unsupported_apply`, `verify`, `stop_conditions`, and `forbidden_patterns`.
- Machine-actionable errors with `next_action`, for example pointing
  `roles[].tables` failures to the legacy migration recipe.
- Preview/apply is now the source-mode config validation path. It is not a
  separate dry-run root, and preview records store hashes and redacted summaries
  only, not raw config or secrets.

## Sources In The Agentic Story

Agentic DeepORG does not make agents switch mental models for each source.
Different systems keep their native ownership, but the agent reaches them
through the same graph language.

| Source type | Agent-facing behavior |
| :--- | :--- |
| SQL databases | DeepORG compiles GraphQL into dialect-specific SQL. Schema metadata feeds `gj_catalog`. |
| MongoDB | DeepORG emits a JSON DSL that becomes aggregation pipelines. Collections participate as graph roots. |
| OpenAPI sources | GET operations become table-like query surfaces. Explicitly enabled writes become single-root `call` mutations; caller-visible `api_operation` catalog rows include source, shape, risk, and effective policy. |
| Remote API resolvers | Remote API calls attach to graph fields while preserving that the data comes from an external service. |
| Filesystem/object sources | Local directories, S3, GCS, and similar backends expose key/size/content-type/etag/modified/url/data-shaped virtual tables. |
| CodeSQL sources | Source trees become queryable code databases, projected to agents through `gj_code`. |
| DeepORG system source | The control-plane graph exposes catalog, security, workflows, config, and compact system state. |

This is why `gj_catalog` is the first stop. It tells the agent what kind of
surface it is touching before the agent chooses a query, mutation, workflow, or
edit path.

OpenAPI mutation discovery is caller-scoped. An operation is omitted when the
source capability, source access mode, operation `allowed_roles`, source
`read_only`, `mcp.allow_mutations`, or `agent.read_only` policy blocks that
caller. Discovery is only a preflight: the DeepORG core repeats source and
operation authorization at execution time, including for saved queries and
workflows. The model supplies the declared `call` data; the server owns the
HTTP method, destination, authentication, validation, limits, and no-retry
policy. Mutation redirects are rejected rather than followed, so an upstream
cannot replay the write or relocate it outside the configured base URL.

## Model-Facing Prompt Contract

The prompt that teaches models to use DeepORG is not one giant static string.
It is a layered contract:

- MCP server instructions define the catalog-first operating loop and the
  exact sources-mode tool chain.
- `query_catalog` is the goal-driven entrypoint. It searches with the user's
  instruction and returns catalog rows with details, examples, safety, and next
  guidance.
- The `graphql_help` tool description is the topic router and fallback. It lists
  valid topics and tells the model where old discovery surfaces went.
- `graphql_help` responses expose `bootstrap`, `topic_routes`,
  `replaces_tools`, examples, safety notes, next guidance, and the exact
  `gj_catalog` GraphQL query executed internally.
- `query_catalog(id: "...")` is the detailed lookup path, including
  `query_catalog(id: "help:<topic>")` when topic help is needed.
- `next` guidance in tool responses gives machine-readable follow-up actions.
- `gj_catalog` itself contains language, operator, pattern, capability, and
  safety items so the model can learn the local DSL from the graph.
- `errors[].extensions.graphjin_repair` carries deterministic repair guidance
  for every client instead of requiring a separate repair MCP tool.

The stable model instructions are:

1. Start goal-driven work with `query_catalog(search: "<user instruction>")`.
2. Call `graphql_help(for: "discovery")` only when the route or query shape is
   unclear.
3. Use topic routes to choose the right help topic, then inspect
   `query_catalog(id: "help:<topic>")` when needed.
4. Use `gj_catalog` for evidence. Search for intent and filter by `kind`.
5. Inspect `details_json`, `evidence_json`, `examples_json`, `safety_json`, and
   `edges_json` before selecting tables, columns, relationships, operators,
   workflows, actions, or code paths.
6. Resolve ambiguity by comparing catalog items. Do not guess from names alone.
7. Check `gj_security` before config, workflow, schema, filesystem, CodeSQL, or
   other write-capable actions.
8. Check `gj_runtime` before config, workflow, or schema actions and after
   DeepORG errors.
9. Validate filters with the validation surface when column types, operators, or
   real values matter.
10. Prefer workflows for broad or repeatable data work after discovery.
11. Use `gj_code` for source intelligence and preview/apply flows. Do not mutate
   raw CodeSQL internals directly.
12. Use `gj_config`, `gj_workflow`, and `gj_workflow_execution` for
   control-plane actions when policy allows them.
13. Observe results and errors, then return to catalog/security/runtime/code when the
   facts needed for the next step change.

## End-To-End Agent Loops

Every loop below is exercised for real by the runnable demo verticals in
`examples/` (coffee-roastery, corrugated-plant, pcb-fab, saas-ops) —
each ships an end-to-end smoke suite covering data, workflows, watches,
artifacts, structured refusals, role gating, and automatic model routing
(`make smoke-all`; see `examples/README.md`).

### Answer A Data Question

```text
intent
  -> query_catalog(search: "<data question>")
  -> gj_catalog: find candidate tables, columns, relationships, query patterns
  -> gj_security: check policy rows and findings if the path is broad or sensitive
  -> validate filters and limits
  -> query application roots or run a workflow
  -> observe rows/result
  -> return to gj_catalog if follow-up changes the entity, relationship, or syntax
```

### Cold Start Example: "How Many Sales Did We Have Last Week?"

Assume a model knows nothing about DeepORG except the sources-mode MCP tools
in its prompt:

```text
query_catalog
graphql_help
validate_where_clause
execute_saved_query
```

The model should not guess an `orders` table, a date column, or whether "sales"
means paid orders, completed transactions, or revenue. It should bootstrap from
the catalog with the user's intent:

```json
query_catalog({
  "search": "how many sales did we have last week",
  "limit": 10
})
```

If the returned rows are too broad, route to topic help:

```json
graphql_help({ "for": "discovery" })
graphql_help({ "for": "saved_queries" })
graphql_help({ "for": "tables" })
graphql_help({ "for": "query" })
```

Because sources-mode MCP does not expose arbitrary GraphQL execution by
default, the model should search for an approved saved query first:

```json
query_catalog({
  "search": "sales count last week orders transactions revenue",
  "where": { "kind": { "eq": "saved_query" } },
  "limit": 10
})
```

If a matching saved query exists, inspect its contract:

```json
query_catalog({ "id": "saved_query:sales_count_by_period" })
```

Then execute it with the resolved date range. For example, if "today" is
`2026-05-16` in `America/Vancouver`, the previous completed calendar week is:

```text
start: 2026-05-04T00:00:00-07:00
end:   2026-05-11T00:00:00-07:00
```

```json
execute_saved_query({
  "name": "sales_count_by_period",
  "variables": {
    "start": "2026-05-04T00:00:00-07:00",
    "end": "2026-05-11T00:00:00-07:00"
  }
})
```

If no saved query exists, discover the real schema and query pattern:

```json
query_catalog({
  "search": "sales orders transactions purchases completed paid",
  "where": {
    "kind": { "in": ["table", "column", "relationship", "query_pattern"] }
  },
  "limit": 20
})
```

Inspect likely table and column rows with `query_catalog(id: "...")`, then
validate the candidate filter:

```json
validate_where_clause({
  "table": "orders",
  "where": {
    "created_at": {
      "gte": "2026-05-04T00:00:00-07:00",
      "lt": "2026-05-11T00:00:00-07:00"
    },
    "status": { "in": ["paid", "completed"] }
  }
})
```

At that point, if the deployment also gives the client direct GraphQL access,
the discovered query might be:

```graphql
query {
  orders(
    where: {
      created_at: {
        gte: "2026-05-04T00:00:00-07:00"
        lt: "2026-05-11T00:00:00-07:00"
      }
      status: { in: ["paid", "completed"] }
    }
  ) {
    count_id
  }
}
```

If direct GraphQL is not available and no approved saved query or workflow
exists, the correct agentic behavior is to stop with evidence: report the
validated query shape, explain that execution requires an approved saved query,
workflow, or direct GraphQL access, and avoid fabricating the count.

### Cold Start Example: Data Plus Code Provenance

Now take a broader question:

```text
How many paid sales did we have last week, and where in the code is the sale
status set?
```

The model still starts with an intent search:

```json
query_catalog({
  "search": "paid sales last week count code where status set",
  "limit": 10
})
```

If the route is unclear, it asks for discovery and then routes into both the
data and code sides:

```json
graphql_help({ "for": "discovery" })
graphql_help({ "for": "saved_queries" })
graphql_help({ "for": "tables" })
graphql_help({ "for": "columns" })
graphql_help({ "for": "code" })
```

For the data answer, it should prefer an approved saved query:

```json
query_catalog({
  "search": "sales paid orders transactions last week count",
  "where": { "kind": { "eq": "saved_query" } },
  "limit": 10
})
```

If it finds `saved_query:sales_count_by_period`, inspect and execute it:

```json
query_catalog({ "id": "saved_query:sales_count_by_period" })
```

```json
execute_saved_query({
  "name": "sales_count_by_period",
  "variables": {
    "start": "2026-05-04T00:00:00-07:00",
    "end": "2026-05-11T00:00:00-07:00",
    "status": ["paid", "completed"]
  }
})
```

Then it should discover the schema facts behind the answer:

```json
query_catalog({
  "search": "sales orders paid completed status",
  "where": {
    "kind": { "in": ["table", "column", "relationship"] }
  },
  "limit": 20
})
```

The model is looking for evidence such as:

```text
table: orders
column: orders.status
column: orders.paid_at
column: orders.created_at
relationship: orders -> payments
```

It should inspect exact catalog rows before claiming what the count means:

```json
query_catalog({ "id": "table:app.public.orders" })
query_catalog({ "id": "column:app.public.orders.status" })
query_catalog({ "id": "column:app.public.orders.paid_at" })
```

For the code side, first inspect the catalog's code guidance:

```json
query_catalog({ "id": "help:code" })
```

Then search for code/source-related catalog evidence:

```json
query_catalog({
  "search": "orders status paid completed code db_reference payment",
  "where": {
    "kind": { "in": ["table", "column", "relationship", "system_capability"] }
  },
  "limit": 20
})
```

If direct GraphQL access to `gj_code` is available and policy permits it, the
natural provenance query is:

```graphql
query {
  gj_code(
    search: "orders status paid completed"
    where: {
      kind: { eq: "db_reference" }
      table_name: { eq: "orders" }
      column_name: { eq: "status" }
    }
    order_by: { search_rank: desc }
    limit: 20
  ) {
    id
    kind
    path
    symbol_name
    ref_kind
    table_name
    column_name
    start_row
    start_col
    code_context
    search_rank
  }
}
```

Then inspect likely files or symbols:

```graphql
query {
  gj_code(
    where: {
      kind: { in: ["symbol", "reference"] }
      path: { eq: "services/payments/settlement.go" }
    }
    limit: 20
  ) {
    id
    kind
    name
    path
    start_row
    end_row
    code_context
  }
}
```

The final answer should be evidence-shaped:

```text
Paid sales last week: 1,284

Count source:
- saved_query:sales_count_by_period
- table: orders
- filter: paid_at >= 2026-05-04T00:00:00-07:00 and < 2026-05-11T00:00:00-07:00
- status in ["paid", "completed"]

Code provenance:
- orders.status is written in services/payments/settlement.go, symbol markOrderPaid
- orders.paid_at is set in the same transaction after payment capture succeeds
- refunds appear to update orders.status in services/refunds/refund.go, so the count excludes refunded/cancelled statuses
```

If the model only has MCP and no direct GraphQL access to `gj_code`, it should
not pretend to have inspected code. It can run the approved sales count, report
the catalog/code capability it found, and explain that proving code references
requires direct `gj_code` access or an approved workflow/saved query.

### Trace Data To Code

```text
intent
  -> query_catalog(search: "<table, column, or business concept>")
  -> gj_catalog: identify the table or column
  -> gj_code: find db_reference rows for that identity
  -> gj_code: follow file, symbol, reference, and import rows
  -> gj_security: confirm CodeSQL/filesystem write policy before edit-capable actions
  -> gj_code: read code/code_context plus hash
  -> gj_code: preview change_set
  -> gj_code: apply only after preview review
  -> re-read gj_code and gj_catalog revision if needed
```

### Create Or Run A Workflow

```text
intent
  -> query_catalog(search: "<workflow intent>")
  -> gj_catalog: discover existing workflow items and workflow patterns
  -> gj_security: confirm workflow execute/write policy and review findings
  -> gj_workflow: inspect reusable workflow metadata or source
  -> gj_workflow_execution: execute when appropriate
  -> gj_workflow: create/update/delete only when policy allows it and after previewing intent
  -> observe result_json/error/duration_ms
```

### Change Configuration

```text
intent
  -> query_catalog(search: "<exact config/security instruction>")
  -> query_catalog(id: "<best config/help/capability row>")
  -> gj_security: inspect effective policy and high/critical findings
  -> gj_runtime: inspect recent config/auth/access failures and next_action
  -> gj_config: read redacted current state when permitted
  -> build the smallest update against source-mode fields
  -> gj_config: update only when policy allows it
  -> verify catalog_revision, gj_security, and gj_runtime
  -> refresh discovery before the next action
```

## Design Principles

### Evidence Before Action

Every meaningful action should be grounded in graph evidence: catalog item,
relationship edge, security policy, code reference, workflow metadata, config
fact, validation result, preview diff, or execution result.

### Query By Kind

`kind` is the model's steering wheel. It keeps broad roots understandable:

```graphql
gj_catalog(where: { kind: { eq: "table" } }) { ... }
gj_catalog(where: { kind: { eq: "relationship" } }) { ... }
gj_security(where: { kind: { eq: "finding" } }) { ... }
gj_code(where: { kind: { eq: "db_reference" } }) { ... }
```

### Preserve Source Boundaries

One graph does not mean one storage system. Databases, APIs, files, code, config,
security posture, and workflows each keep their ownership model. DeepORG makes
the boundaries visible and traversable.

### Prefer DeepORG's Own Verbs

Use saved queries, workflows, guarded config mutations, validation tools, query
repair, CodeSQL previews, and security checks. The point is not to make agents
powerless; it is to make useful actions inspectable and auditable.

### Refresh From The Graph

Catalog snapshots, security rows, workflow registries, CodeSQL indexes, and
source schemas can change. Agents should treat `catalog_revision`, source
hashes, workflow revisions, and observed errors as signals to re-read the graph.

## Appendix: Old MCP Discovery Surface In The Catalog World

The old MCP surface taught models by putting many discovery tool descriptions
directly into the prompt. Sources mode keeps the prompt small and moves that
knowledge into `mcpServerInstructions`, `graphql_help`, and `gj_catalog` help
rows.

| Old MCP surface | Catalog-world path |
| :--- | :--- |
| `get_catalog_entrypoints` | `graphql_help(for: "discovery")` or `gj_catalog(where: { kind: { eq: "entrypoint" } })` |
| `get_catalog_card` | `query_catalog(id: "...")` |
| `get_catalog_capabilities` | `query_catalog(where: { kind: { in: ["capability", "system_capability"] } })` |
| `get_query_syntax` | `graphql_help(for: "query")` and `query_catalog(id: "help:query")` |
| `get_mutation_syntax` | `graphql_help(for: "mutations")` and `query_catalog(id: "help:mutations")` |
| `get_discovery_schema` | `graphql_help(for: "catalog")` and `query_catalog(id: "help:catalog")` |
| `get_table_sample` | `graphql_help(for: "tables")`, `graphql_help(for: "columns")`, sample/profile catalog guidance, then permitted app-data queries or workflows |
| `get_workflow_guide` | `graphql_help(for: "workflows")` and workflow catalog rows |
| `get_schema_insights` | `graphql_help(for: "schema")` |
| `explore_relationships` / `find_path` | `graphql_help(for: "relationships")`, relationship rows, and `edges_json` |
| saved-query discovery tools | `graphql_help(for: "saved_queries")`, `saved_query` rows, then `execute_saved_query` |
| fragment discovery tools | `graphql_help(for: "fragments")` and `fragment` rows |
| `get_config_docs` | `graphql_help(for: "config")`, config catalog rows, and `gj_config` when permitted |
| `get_js_runtime_api` | `graphql_help(for: "workflow_runtime")` and workflow runtime catalog rows |
| `write_query` / `write_mutation` | `graphql_help(for: "query" | "mutations")`, catalog examples, then direct GraphQL or saved workflow/query |
| `fix_query_error` | `errors[].extensions.graphjin_repair` and `graphql_help(for: "errors")` |
| `execute_workflow` | `gj_workflow_execution(insert)` in GraphQL |

The principle is simple: old MCP tools carried knowledge in tool descriptions;
sources mode carries that knowledge in catalog rows, help rows, examples,
evidence, safety metadata, and the bootstrap prompt.

## What Success Looks Like

An agent using DeepORG should be able to answer these questions through one
composable surface:

- What data, APIs, files, code, workflows, config, and capabilities exist?
- Which source owns this fact?
- Which fields are safe and useful?
- How do these entities relate?
- Which security findings or policy rows matter before action?
- Which code paths touch this table or column?
- Which workflow already does this?
- What DeepORG syntax should I use here?
- What is the smallest safe action I can take next?

That is the point of Agentic DeepORG: the model does not merely receive a
prompt. It enters a graph of what it may see, discovers evidence, acts through explicit
boundaries, and keeps humans and agents on the same map.
