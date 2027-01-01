# DeepORG Universal Document

Proposed implementation plan · 28 December 2026 · Reviewed against `2e658cff5`

See [Documents](../DOCUMENTS.md) for the implemented Phase 1 behavior, Phase 2 controls, spreadsheets, forms and actions, cursor scrolling, subscriptions, sharing, real-time note and cell editing, live cursors, [chat about blocks, cells and text](../DOCUMENTS.md#document-conversations), limits and live evaluations. The sections below describe the broader proposal.

**Start with a private document that a person can open from a saved chat.**
A manager asks how sales are going, gets a short answer, then chooses
**Save as document**. A sales total, a daily chart and its table open together.
Changing the dates runs the saved queries under the manager’s current access.
“Break this down by product” asks the lead to revise the selected block.
**Save report** preserves the analysis and the figures the manager reviewed.
**Compare with current data** leaves that report untouched.

The key design decision is to give editing, refreshing and capturing different
effects. A user should be able to answer “What did we say?”, “What did we see?”
and “What does the database say now?” independently.

| Operation | Persistent effect | Business data reads | Model calls |
| --- | --- | --- | --- |
| Edit a block or change a saved default | Append a content revision | Validate affected definitions, preview if needed | Only for an agent edit |
| Open or refresh a live view | Leave history unchanged | Once per affected definition and input set | None |
| Save a report | Pin a revision and the reviewed results in one capture | Verify the reviewed results before committing | None |
| Open a captured report | Leave history unchanged | Recheck access, never rerun the sales query | None |
| Compare with current data | Open a separate live view using the pinned definitions and inputs | Fresh authorized reads | None |
| Explain the change | Add a conversation turn with references to both executions | Only as needed | Yes |

Bring one date-range control forward into the first milestone. It tests the
entire path from a typed input to two views of the same result. Leave general
forms, spreadsheets, publication to other members and simultaneous typing for
later milestones.

Three decisions need maintainer review before rollout.

- **Coverage.** Start with fixed-role relational reads whose historical
  permissions the compiler can verify. A deployment using per-user row
  filters may be able to show a live chart but cannot safely reopen a
  captured report under this policy.
- **Retention.** Decide which sources permit retaining bound parameters,
  result rows and conclusions, and for how long. Disable retention where
  the installation has no policy. Let a person request a fresh preview
  without saving their data.
- **Sharing.** Start with one owner. The first shared edition should be a
  reviewed, fixed revision for a named membership. Introduce a separately
  granted live view once the service can prove which parts of the definition
  can be disclosed and rerun under the recipient’s identity.

## Tested queries for the first demo

The [Contoso schema](../../examples/contoso/schema-ddl/app.ddl) has stores and
states. It has no definition of “Southwest”. For this fixture, say **Texas
stores** and explicitly select Austin (303) and Dallas (306). For a customer,
ask for or discover their territory definition before labeling a chart.
The [seed](../../examples/contoso/seed/app.json) stores the extended line amount in
`net_price`. Multiplying by quantity again would double-count some sales.

Use a daily definition named `daily` for both the chart and the table. The
control supplies validated calendar dates as strings. The end is exclusive.
The first version accepts up to 31 days, so a 32nd daily group indicates an
unexpected result. Preserve the explicit order and any stricter role limit.

```graphql
query SalesTrend($from: String!, $to: String!) {
  sales(
    where: {
      store_key: { in: [303, 306] }
      currency_code: { eq: "USD" }
      order_date: { gte: $from, lt: $to }
    }
    order_by: { order_date: asc }
    limit: 32
  ) {
    order_date
    sum_net_price
  }
}
```

Use a second definition named `total` for the metric. The database computes
the total even when the browser has only one page of detail.

```graphql
query SalesTotal($from: String!, $to: String!) {
  sales(where: {
    store_key: { in: [303, 306] }
    currency_code: { eq: "USD" }
    order_date: { gte: $from, lt: $to }
  }) { sum_net_price }
}
```

Both operations ran through the embedded [evaluation service](../../cmd/eval_env.go)
on two disposable SQLite copies of Contoso. The second seed added one $125
line for store 303 on May 31. Each request used `"to": "2026-06-01"`.
The dates below refer to the fresh seed. Reused demos can [shift dates](../../cmd/cmd_demo_dates.go).

| Inclusive start | Daily results in the original seed | Original total | Total with the late sale |
| --- | --- | ---: | ---: |
| 2026-05-01 | May 7, $378.99 and May 30, $119.99 | $498.98 | $623.98 |
| 2026-05-15 | May 30, $119.99 | $119.99 | $244.99 |
| 2026-05-31 | Empty list | `null` | $125.00 |

The last case should read “No sales recorded”. A numeric zero would be a
different result. With one observation, use a labeled point or the table.
Leave gaps where the query returned no date. These checks establish the query
results. The document lifecycle below is proposed.

## What DeepORG already supplies

| Current implementation | How the document should use it |
| --- | --- |
| [Result columns](../../core/result_columns.go) and [limits](../../core/result_limits.go) | Bind to actual result paths and aggregate roles. Inspect effective limits as well as truncation warnings. Ordered top-N queries can intentionally omit those warnings. |
| [Agent display hints](../../agent/display.go) and [console charts](../../serv/web/src/pages/AnswerDisplay.jsx) | Extract the table, line and bar renderers. Chat limits each hint to 50 rows, shows at most three hints and omits single values. Documents need explicit encodings, a metric renderer and complete results or labeled pages. |
| [Parsed operations](../../core/document.go) and [prepared reads](../../core/prepared.go) | A `core.Document` already means one GraphQL operation. Keep the new work object in the service. Compile its definitions independently and pass the current context, variables and namespace to each execution. |
| [Thread audits](thread-execution-audit.md) and [agent actions](../../agent/protocol.go) | An audit establishes which sources a run used. It omits query text, parameters and results. The action trail can truncate a query and redact variables. Neither is a replay record. |
| [Thread sharing](shared-thread-access.md) and [compiler checks](../../core/shared_read.go) | Reuse verification of historical dependencies and active memberships. Existing shares deliver reviewed conversation text. They grant no rights to document contents, controls or data. |
| [Console cache](../../serv/web/src/lib/query.jsx) and [event stream](../../serv/console_events.go) | Share one in-flight read between observers. Invalidate metadata after commit. Continue fetching content through authorized HTTP reads. |

### How chat creates and revises a document

1. At the [worker execution boundary](../../serv/agent_runtime.go), associate an
   eligible successful read with its run, delegation, execution number and
   result root. Record the actual operation, permitted bound inputs, column
   schema, result fingerprint and execution audit together. A repeated root
   name or a worker’s completion order cannot identify the right execution.
2. For eligible saved replies, keep a bounded, short-lived private reference to
   that record. Retain it only when installation policy permits. Exclude
   credentials, identity variables, headers, unreviewed inputs and failed or
   partial results. Return only an opaque handle to the [chat client](../../serv/web/src/pages/AgentChat.jsx).
   Ordinary replies create no document. With an expired or missing handle,
   offer to prepare a new preview. Never guess the historical query.
3. On **Save as document**, resolve the handle against the owned message and
   settled run. Revalidate access and execute the definition again. If the
   result changed, show the new preview before saving it. Keep any original
   conclusion tied to its own evidence. Start with a neutral heading when the
   prose cannot be attributed safely.
4. For an explicit request in chat, the [lead](../../agent/lead.go) can use the
   same service through an optional interface like [follow-ups](../../agent/lead_followup.go).
   The lead delegates composition and revision to a document agent, passing
   the goal, selected block and authorized evidence references. The data
   agent handles new analytical questions. A read-only agent gets no editing
   tools. An answer with no document should need no extra model round trip.
5. **Ask about this block** opens a conversation bound to the document.
   Extend [sourced conversations](../../serv/thread_sources.go), which currently
   handle notifications, and the [protected turn path](../../serv/threads_run.go).
   Bind access to the revisions the conversation has consumed, including
   earlier turns. Check it before loading history, streaming, replaying,
   settling or sending content to a model. Mark document context as a private
   input to thread sharing. A link in the originating chat confers no rights.

### The document agent and optional prefetch head

Give the lead a few tools to find, inspect, create and edit documents. The
document agent handles layout, data bindings, formulas and proposed edits.
It can request more context, preview the result and submit one validated
batch. The service returns a revision reference and a short change summary
to the lead. Direct controls and ordinary refreshes bypass both agents.

Use the existing [Ax selection stage](../../agent/selection.go) as a pattern.
An independent, opt-in `agent.selection.documents` setting could reuse the
configured decision provider, such as Jev. This setting is proposed. Keep
document selection independent of catalog selection and review routing.

1. **Fetch known items directly.** Pin the authorized revision and resolve
   explicit block IDs, the current selection and supplied evidence handles.
   Follow declared bindings in code. For a selected chart, fetch its encoding,
   field schema and controls. Identify other consumers of the same definition
   so the agent can see which edits would affect them.
2. **Rank additional context when the target is unclear.** Give the tool-free
   decision model the instruction and a bounded shortlist of permitted block,
   result, template and skill summaries. Score each candidate independently
   as irrelevant, related, supporting or a direct match, following the
   [review scoring pattern](../../agent/review_decision.go). Exclude raw rows,
   full prose and hidden metadata. Run scoring alongside known-item reads
   when possible. Skip it when the target and required context are clear.
3. **Prepare the first edit.** The service maps scores to known IDs, resolves
   dependencies and loads permitted details within the time and context
   budgets. Recheck scope and revision before use. Scores only influence
   what is loaded early. They cannot grant access, authorize an edit or
   trigger a business query. On timeout or refusal, continue with the
   deterministic context and on-demand tools. If two targets remain
   plausible, ask the user before changing either.

For example, “Break this chart down by product” with `trend` selected needs
no ranking call. The engine knows that `detail` also consumes `daily`. If the
result lacks a product field, request a grouped query from the data agent
and bind it to the chart alone. For “Add last quarter’s comparison to the
regional outlook”, the selector can locate the relevant section, prior
report and comparison guide before the document agent starts composing.

Compare direct prefetch alone with direct prefetch plus ranking on the same
tasks. Measure correct target selection, unintended changes, context bytes
actually consumed, additional tool calls, total model cost including selection,
and median and p95 time to a valid edit. Split selected-block edits from
ambiguous requests and new documents. Enable ranking only where it improves
end-to-end results without reducing edit accuracy.

## Content and storage

Use typed operations for ordinary edits. Markdown is the content of prose
blocks. A later Markdown importer can translate named GraphQL fences and
directives into the same operations. Parsing a fence while viewing prose
must never execute it. Reject unknown block types, unknown properties, duplicate
IDs, broken references, cycles and incompatible field types before committing.

A revision pins an ordered list of stable block IDs and named definitions.
The body of a version is immutable. In this abbreviated example the chart
and table reference the same definition by ID. The stored definitions also
hold the queries above, their parameter schemas and refresh modes.

```json
{
  "schema_version": 1,
  "blocks": [
    {"id":"intro","kind":"markdown","text":"## Texas sales in USD"},
    {"id":"period","kind":"date_range","from":"2026-05-01","to":"2026-06-01"},
    {"id":"amount","kind":"metric","source":"total","field":"sum_net_price","currency":"USD"},
    {"id":"trend","kind":"chart","source":"daily","mark":"line","x":"order_date","y":"sum_net_price"},
    {"id":"detail","kind":"table","source":"daily","fields":["order_date","sum_net_price"]}
  ],
  "definitions": [
    {"id":"daily","version":3,"root":"sales","bind":{"from":"period.from","to":"period.to"}},
    {"id":"total","version":1,"root":"sales","bind":{"from":"period.from","to":"period.to"}}
  ]
}
```

Store each payload once in the installation database. Keep complete documents
out of `gj_artifacts`. Use the existing account, ownership, revision and trace
conventions.

| Proposed private table | Keys and contents |
| --- | --- |
| `documents` | Opaque ID, account ID, owner membership ID, namespace, head revision, creation and update times, deletion state. Index the owner’s list by account, owner, namespace, update time and ID. |
| `document_revisions` | Document ID and revision, parent, format version, title, actor membership, optional thread/run/trace, creation time, operation summary and verified dependency set. A restore appends a revision with a reference to its source. |
| `document_items` | Document ID, stable item ID and item version. Kind, typed body, dependency IDs, source evidence, content fingerprint. Store definitions and blocks as distinct kinds. |
| `document_revision_items` | Document ID, revision and item ID map to an exact item version and position. Index by revision and position. Copy references on edit, write bodies only for changed items. |
| `document_executions` | Private execution ID, scope, run or document origin, definition version, canonical permitted parameters, result schema, digest, audit, configuration version, time and expiry. A preview may hold a bounded result until expiry. |
| `document_captures` and `document_capture_results` | Capture ID pins a revision, creator, timestamp, display format, locale, time zone and retention deadline. One immutable result per definition includes complete values and required execution evidence independent of preview expiry. |
| `document_requests` | Unique scoped request ID, operation fingerprint and committed reference for retrying creates, edits and captures. Include account, grant and namespace in uniqueness, even before a document ID exists. |

Keep child reads bound to an authorized parent, including history and result
lookups by ID. A numeric user, account or membership ID crosses HTTP as a
decimal string. Use a deterministic tie-breaker for every ordered page.

Add a group in [storeschema](../../serv/internal/storeschema/schema.go), include
it in [ensureStoreTables](../../serv/artifacts.go) and apply it through
[migrateStore](../../serv/store_ddl.go). New tables need no backfill of old
chats. Follow the [store guide](../STORE.md) for generated columns, fluent
statements, bound values, transaction reuse and the four-backend upgrade and
recovery matrix. The private compiler handles service-owned statements only.
Document queries always use the caller-facing engine.

### Service and edit contract

Use a single service for console and lead operations. Register the account
route in [routes](../../serv/routes.go) and [workspaceAPI](../../serv/workspace_http.go).
The proposed base path is `/api/v1/accounts/{account}/agent/documents`.
Use `Cache-Control: private, no-store`. Keep raw private tables out of discovery.
Update the [agent API contract](../../serv/agent.openapi.json) and its feature
gates alongside the route. Use existing GraphQL syntax for data definitions.

| Request relative to the base path | Behavior |
| --- | --- |
| `GET /`, `POST /` | Page through authorized documents or create one from a handle or validated batch. |
| `DELETE /{id}` | Check the expected revision, revoke access and schedule policy-governed cleanup. |
| `GET /{id}?revision=12` | Return an outline with item IDs, kinds, versions and permitted dependencies. Omit query bodies and rows. |
| `GET /{id}/items/{item}?revision=12` | Return one authorized block or definition with its version and the requested dependency summaries. |
| `PATCH /{id}` | Apply a batch of insert, replace, duplicate, move, remove, rename or definition changes. Use stable neighbor IDs for order. |
| `POST /{id}/preview` or `POST /{id}/run` | Validate an unsaved candidate or run pinned definitions with typed control values. Return schema, results, time, completeness and status. |
| `GET /{id}/history`, `POST /{id}/restore` | Page through visible revisions and captures, or create a new head based on a prior revision. |
| `POST /{id}/captures`, `GET /{id}/captures/{capture}` | Freeze a reviewed revision and its inputs, or read a frozen projection. |

The document agent should be able to change a chart label with an outline, one block
and one bounded edit. The service supplies the actor and evidence. For example,
the body below replaces only the chart configuration.

```json
{
  "request_id": "edit_7ed1",
  "base_revision": 12,
  "ops": [
    {"op":"replace","id":"trend","if_version":4,
     "body":{"kind":"chart","title":"Sales by order date","mark":"line",
             "source":"daily","x":"order_date","y":"sum_net_price"}}
  ]
}
```

Validate the final graph of the entire batch, including unchanged consumers
of a replaced query. Outside the write transaction, perform necessary source
checks. Inside it, recheck authorization, claim the expected scoped head with
a conditional update, require exactly one affected row and insert the revision,
versions, references and retry record. Roll back the whole batch on failure.
Return the prior result for the same authorized request and fingerprint.
Reject reuse with a different payload. Join an existing transaction using
`withStoreTx`. For journaled chat, commit the effect and checkpoint together,
following the [usage checkpoint](../../serv/chat_journal.go). Cover the normal
and recovered chat paths. Emit a change hint only after commit.

A stale head returns 409 with the current authorized revision and conflicting
item IDs. A bad binding returns 422 with the operation index and field path.
A missing or inaccessible object returns the same generic 404. Send no hidden
query, row, title or dependency details in an error.

## Running the document

### One result per input set

Compile a dependency graph when the revision changes. For the example,
`period → daily → trend, detail` and `period → total → amount` are the only
paths. Each open view owns its current inputs. A user must explicitly save a
default to change what the next viewer sees.

1. Resolve a pinned revision, validate variable names, types, ranges and
   time zone, and reject overrides of identity or server variables. Canonicalize
   the effective inputs. Keep credentials and server variables out of storage.
2. Use caller-scoped catalog discovery, [ParseDocument](../../core/document.go),
   `IsQuery`, `Prepare` and `PreparedQuery.Run`. Check the authorized **compiled**
   plan before dispatch. Start with a single relational source, ordinary
   table reads and approved aggregates. Exclude management roots, subscriptions,
   mutations, opaque functions, remote effects and mixed-source plans. Factor
   reusable checks from [plainTableRead](../../core/replay_read.go) where useful.
   That internal recovery predicate has its own transaction restrictions.
   Add a dedicated plan guard if needed and keep `core/api.go` stable.
3. Run independent definitions with bounded concurrency. Start with two
   simultaneous reads per view, a ten-second deadline per read, a 500-row
   page ceiling, a 1 MiB encoded result ceiling per definition and a 4 MiB
   response ceiling per view. These are proposed test budgets.
   Enforce limits before execution where possible,
   honor tighter caller limits and allow only bounded selections.
   Page only with explicit stable ordering. Reject a capture if required
   results are partial or over budget.
4. Collect [execution evidence](../../core/execution_audit.go) on the real
   call, including cache hits. Preserve the enclosing run observer when
   collecting individual executions. Check both the Go error and the result’s
   errors, validation, columns and effective limits. Never silently remap a
   missing field to another column. A result with a changed schema needs review.
5. Buffer and reauthorize before delivery. Return the definition version,
   effective dates, execution ID, observed time, cache status and completeness.
   Resolve a shared result once and give both blocks that same execution ID.
   Cancel superseded reads and reject late responses by generation.

Use `manual`, `on_open` or `on_change` for a live definition. Manual reads
wait for an explicit refresh. On-open reads also allow manual refresh.
On-change reads run on open and when a bound value changes. A capture has
no refresh trigger. Comparing it with current data creates a separate live
execution with its own status, even if one side fails.

Use [the console query client](../../serv/web/src/lib/query.jsx) with a key
containing the verified identity, account, **membership**, access revision,
namespace, document and content revision, definition version and normalized
inputs. Include the membership explicitly from bootstrap. The current
[identity helper](../../serv/web/src/services/identity.js) omits it. Keep
results in memory. On access loss clear results, drafts and pending reads.
On a transient error retain a last good result only for the same inputs
while access is still verified. Label its observation time and stale state.

Add a membership-scoped `documents` topic to [console events](../../serv/console_events.go)
and the [client topic map](../../serv/web/src/services/console-events.js).
A hint only invalidates authorized metadata. The reconnect and polling paths
can invalidate all active queries. Keep manual execution opt-in and never
register a report as an auto-refreshing business query. A view of historical
data still needs access revalidation.

### What a capture guarantees

A revision fixes the text, layout, bindings, formatting and definitions.
A capture adds the exact reviewed rows, typed parameters, times, evidence
and renderer format version. Preserve the original number representation
and currency. A later renderer must still support that format. Exact pixel
reproduction would require a separate retained export.

The [fragment cache](../../core/cache_fragment.go) can return a stale value
while scheduling refresh. For the first capture path, use one supported
source and one transaction with consistent snapshot isolation for all reads.
Pass its transaction through `RequestConfig.Tx`, which also excludes those
reads from the fragment cache. Verify the isolation and driver support before
enabling a backend. Never apply the installation transaction to another
database.

Compare the new result fingerprints, parameters, revision and presentation
with the authorized preview. If anything changed, return a new preview and
require a fresh choice. If a conclusion rests on different evidence, keep it
with its original capture or ask for a revised analysis. Never attach it to
a new set of numbers automatically. Commit the complete capture in one
installation transaction after rechecking the head, grants and policy.
A crash leaves either the entire report or none of it. Publication to another
person is a later, separate operation.

### What the reader sees

Open a continuous page with a title, the active period and the blocks in
reading order. Keep the conversation beside it on wide screens and behind
**Ask about this block** on narrow screens. Selecting a chart shows its
source, observation time and permitted query details on demand. Use the
[Markdown renderer](../../serv/web/src/components/ui/markdown-renderer.jsx)
with static code fences for reports. Render links and imported values as
untrusted content. Always offer a keyboard-accessible table for a chart.

In history, show the author, timestamp and originating run when permitted.
Comparing revisions highlights changed blocks by ID. Comparing data keeps
the captured dates and figures visible next to the current values. Changing
only the current range must label both periods and suppress a misleading
same-period delta. A permission failure clears the affected view and shows
a generic unavailable message.

## Who can see the result

Use the [identity guide](../IDENTITY.md) throughout. Resolve the selected
account with `workspaceRoute` and `authorizeWorkspaceRequest`. Scope objects
with `workAccountID`, `artifactUserID`, `workOwnerScope` and namespace.
Register the proposed `gj_document` policy root and its read/write gates in
[featurecap](../../core/featurecap/featurecap.go) and [system policy](../../serv/system_policy.go).
Enforce the same checks for lead tools and HTTP, including read-only settings.
Keep the service private by default until enabled. Preserve both installation
and source restrictions when choosing a data role.

**Authorize the whole revision first.** A line of prose, a title or a formula
can repeat data from a removed chart. A block’s declared inputs only describe
what must refresh. They cannot establish everything the author saw. Build a
conservative union of verified prior runs, viewed evidence, earlier document
versions used in edits and current definitions. Keep inherited restrictions
when deleting a source block or duplicating prose. Only a verified clean
start can drop them. Treat unverified pasted text as private to its author.

| Surface | Decision before returning any content |
| --- | --- |
| Live results and schema | Run as the current viewer. Require current source ceiling, label, role and compiled permissions. Document access alone never authorizes a row. |
| Historical values and derived prose | Require a valid document grant, compatible saved configuration, complete evidence and current permission for every dependency. Decline capture or withhold the revision when proof is missing. |
| Titles, list counts, search, outlines, previews, errors, agent context and exports | Apply the same projection first. Do not return a raw record to a client or model for filtering. Keep originals out of indexes, telemetry and general-purpose event logs. |
| Shared report, later | Bind a revocable recipient grant to one account, membership and capture. Recheck owner and viewer, grant version and policy after buffering. An invitation cannot release the underlying query or thread. |
| Partial sharing, later | Require a separately authorized projection with independent provenance. Withhold the whole revision until that separation is proven. Never ship a full operation log, hidden dependency list or collaborative state to a partial reader. |

[SharedReadCheck](../../core/shared_read.go) can recheck a limited class of
fixed-role database reads. At capture, use its publication checks for base
relations. At access, verify recorded schema, source and column requirements
under current grants. Check completeness **before** calling it. An empty list
can establish that a principal is eligible, but cannot prove the provenance
of a number. Recheck `SourceAccessStillCurrent` before sending buffered data.
The [thread share checks](../../serv/thread_shares.go) provide patterns for
prior-run evidence and recipient revocation. Their explicit release of text
or a summary should never extend to a document.

In a separate SQLite check with the existing two-member thread fixture, a
prepared read counted two open orders inside a transaction. After inserting
one more order, a fresh read counted three. Removing the viewer’s access
label made the old scope stale. Both the prepared read and the historical
dependency check denied the newly scoped viewer. The owner retained access.
Derived text still needs the separate provenance checks above.

For the first release, withhold historical content for opaque dependencies,
unsupported row filters, identity-dependent roles, missing audits or incompatible
configuration. This can make a saved report unavailable to its author.
Explain the limitation before capture. Require an installation retention
policy for captured data. On expiry or authorized deletion, remove access
immediately and purge associated results, unused versions, temporary handles,
indexes and exports according to policy. Keep only permitted audit metadata.
Revocation controls subsequent reads and cannot recall a downloaded file.

## Delivery and acceptance checks

The numbers refer to the acceptance scenarios in the December 27 proposal.
Each change should be independently testable.

| Change | What to build | Evidence needed before proceeding |
| --- | --- | --- |
| 1. Definitions and execution | Typed items, validation, scoped reads and the two Contoso queries | Scenarios 2 and 9. Two consumers share one execution. Invalid bindings, cycles, missing fields, excessive pages, cancelled reads and denied plans never appear fresh. |
| 2. Private storage and history | Scoped tables, atomic edits, retry records, capture and restore | Scenarios 3 and 10. Change the seed, reopen after restart, compare live data, restore into a new head. Inject a failure between inserts and retry the same request. Verify upgrades on SQLite, PostgreSQL, MySQL and MariaDB. |
| 3. Chat and console | Save/open, Markdown, metric, chart, table, date control, evidence and selected-block edits | Scenarios 1, 2 and 8. A simple answer creates nothing. Assert zero model calls on open, date changes and compare. Measure prompt and completion tokens, elapsed time, first-pass success and repairs on small models for one-block edits as document size grows. |
| 4. Publication and revocation | Versioned recipient grants, audited publish/revoke, export from the same authorized projection | Scenario 5. Use distinct accounts, roles, a warm cache and reconnection. Revoke during delivery, remove and re-enroll. Check titles, searches, errors, exports, old links, prompt context and events as well as rows. |
| 5. Spreadsheet and forms | Read-only named ranges, local inputs, formulas, formatting and explicit submissions | Scenarios 6 and 7. Recalculate a forecast offline. Sorting or refreshing must preserve references. No formula, paste or control edit can write business data. Verify denial, approval, changed permissions and duplicate submission. |
| 6. Concurrent work | Validate each edit’s complete read and write set against current item versions, including bindings and order anchors | Scenario 4. Rebase disjoint edits under the head check. Two writers changing one query must conflict. Reject a change that invalidates a consumer added during editing. |
| 7. Routines and decisions | Pin revisions to existing watches, reviews and Inbox delivery | Revalidate the current owner and delegated identity on each run. Pause when a definition or permission changes. A scheduled comparison can run without a model. Invoke the lead only for a requested investigation. |

For changes 1–3, use the [existing display tests](../../agent/display_test.go),
[prepared reads](../../core/prepared_test.go), [sharing fixture](../../serv/thread_shares_test.go)
and [consumer tests](../../serv/web/src/pages/AnswerDisplay.test.jsx) as starting
points. Add scripted lead and crash-recovery tests before live-model trials.
After adding schema definitions run `go generate ./serv/store_graphql.go`,
`go test ./serv/internal/storecols` and the [upgrade and recovery matrix](../STORE.md#reproducing-migration-recovery-checks).
Run dialect regressions for any shared compiler changes. Use a disposable
Contoso copy so no saved work reaches the persistent demo.

### Later component choices

- **Charts.** Keep the existing React renderers for the initial marks.
  Consider [Observable Plot](https://github.com/observablehq/plot) (ISC)
  when richer encodings justify the extra dependency. Measure both the lazy
  bundle and the cost of accessible tables and keyboard navigation.
- **Spreadsheet.** Keep the grid and formula evaluator in this repository.
  The browser and the existing Goja runtime use the [same interpreter](../../agent/document_formula.mjs).
  Add functions with reference tests in both environments. The grid and
  interpreter require no new packages or external services.
- **Spreadsheet tests.** Pin query columns by stable field and rows by
  verified keys. Refuse ambiguous remaps on refresh. Compare reference
  behavior for ranges, dates, blanks, errors, rounding, fill, paste, sort,
  filter and import/export. Include growth scenarios and recalculation after
  a source change. Keep formulas isolated from network access, credentials
  and mutations. Apply limits to workbook size, execution and file imports.
- **Actions.** A deliberate submit binds the exact document version, operation
  and validated inputs to a server-owned request. Reuse [write proposals
  and decisions](../../serv/approvals.go) and recheck current authority at
  execution. Show the proposal, actor, outcome and evidence. A human review
  about a metric is separate from permission to change a business record.
- **Collaboration.** The [current editor](../DOCUMENTS.md#real-time-editing-and-live-cursors)
  uses the existing revision store and a local presence stream. Concurrent
  edits merge by text span or cell address. Measure revision growth and
  reconnect cost before adding compaction. Keep formulas, permissions and
  queries version checked.
- **Routines.** Use [watch execution](../../serv/watch_runner.go) and the
  [published metric binding](../../serv/metric_work_run.go) as precedents for
  pinning a definition, resolving the executor and rechecking before delivery.
  Preserve links to decisions and feed only verified examples into evaluation.

### Optional presentation experiment

Keep the stored revision, evidence and permission checks independent of the
renderer. [Observable Framework](https://observablehq.github.io/framework/markdown)
illustrates reactive Markdown. Use its dependency model as inspiration and
keep generated JavaScript out of document content.

If a second client needs the same surface, compare direct React rendering
with an adapter from **already authorized** blocks to [A2UI 1.0](https://a2ui.org/specification/v1.0-a2ui/).
Validate the component catalog as well as the message envelope. Accept only
registered control and action IDs on the way back. Test [A2UI Express](https://developers.googleblog.com/en/fast-reliable-a2ui/)
as a separate authoring option so the cost of model output can be distinguished
from the cost of the wire protocol.

Use identical sales queries, a shared chart and table, a date change, a
forecast cell and a held action. Compare first-pass validity, repairs, tokens,
latency, patch bytes, renderer code reused, bundle size and maintenance across
clients. Reject an adapter that leaks hidden state, changes capture semantics
or needs a model to redraw. Adopt it only if it reduces measured implementation
or interoperability cost. This experiment can proceed independently of the
first milestone.
