# Using a saved metric to review a change

Suppose a billing team sees an overdue balance of 520,000 cents. It wants to get to 300,000 cents or less. Three decisions need different evidence.

1. **What makes up the balance?** Reconcile the sum against every visible contributing record. Ask which registered actions could reach a particular state.
2. **Will this edit meet the target?** Preview a specific transaction, review the result and let the owner decide. A change that misses the bound gets no approval.
3. **Did the balance stay down?** Measure the saved definition again at a chosen time. Use a watch for repeated checks.

A route can be valid without reducing the balance. An edit can reduce it without collecting money. Check the business evidence for every proposed action. The examples use a fictional subscription with a verified billing error. Only correct an amount when the underlying record supports the correction.

For raw GraphQL, the Go builder, prepared queries and the database guarantees, see [Core outcomes and impact](../core/DATA_OPERATIONS.md#explain-a-metric-and-verify-a-change).

To check several metrics, follow [impact analysis and historical explanations](METRIC-ANALYSIS.md). Start with a proposed edit to see which thresholds would change, or two recorded instants to account for a past difference.

## Pick the exact definition

Use the signed-in account and namespace throughout. Personal definitions require memory, threads and access to the relevant artifacts, thread records, catalog and source. The existing metrics API returns the caller's visible definitions at `GET /api/v1/agent/metrics`. Pick the active `id` from `metrics` or the applicable published team or organization default. Names can mean different things to different teams.

To create the example on a test source, send this JSON to `POST /api/v1/agent/metrics` with `Content-Type: application/json` and the normal account credentials. Existing definitions can be reused.

```json
{
  "action": "learn",
  "correction": "define overdue balance as sum mrr_cents on subscriptions where status = past_due"
}
```

Use the returned revision ID wherever the examples show `REVISION`. A revision identifies a calculation. It grants no access. The service resolves it again for each read, approval and scheduled check. A replacement definition needs an explicit new review or watch edit. A background job may have fewer grants than an interactive caller, especially for team publications. It cannot borrow the publisher's access.

## Explain the gap and possible actions

Send a read-only command to the same POST endpoint.

```json
{
  "action": "explain",
  "id": "REVISION",
  "op": "lte",
  "value": "300000",
  "want": {"status": "active"}
}
```

With a single past-due record worth 520,000 cents, `outcome.current.total` is `"520000"` and `outcome.check.gap` is `"220000"`. Inspect `outcome.contributions` for row IDs and the amounts in `after`. Omit `want` for just the breakdown. Omit both `op` and `value` for a breakdown without a target.

With `want`, Core considers only registered, eligible actions for each row under the caller's permissions. A `found` route includes the ordered actions and their modeled cost. `satisfied` needs no steps, `impossible` means no permitted route was found within the model, and a limited search is inconclusive. `measureInputs` identifies which measured or filtered fields a route changes. It cannot predict external payments or interactions between routes. This request never writes or creates an approval.

The equivalent read in the data worker, for this particular definition, is

```graphql
query ExplainOverdue @outcome(at_most: 300000) {
  subscriptions(where: {status: {eq: "past_due"}}, want: {status: "active"}) {
    sum_mrr_cents
  }
}
```

Use the authorized catalog and the exact saved filters. The worker can find examples with `graphql_help` and `language:directive.outcome`. A routine using a server-checked published metric receives the revision as `published_metric.metric_id`. Never guess a revision ID. The public MCP entry point remains `ask_graphjin_agent`.

## Request approval for a measured edit

For multiple alternative edits or a second limit, see [Scenarios, decision history and optimization](SCENARIOS.md). Comparisons use the same saved metric definitions and record predictions separately from observations.

The internal worker can attach `expect` to `execute_graphql` when tasked with a specific change. In this example the verified correct amount is 290,000 cents. The filter includes the original amount and status so a newer edit cannot silently become the subject of this request.

```json
{
  "query": "mutation { subscriptions(where:{id:{eq:2},status:{eq:\"past_due\"},mrr_cents:{eq:520000}}, update:{mrr_cents:290000}) { id status mrr_cents } }",
  "expect": {"metric_id":"REVISION","op":"lte","value":"300000","within_hours":2}
}
```

This example is a worker argument object. Sending the mutation alone to the GraphQL endpoint would omit the approval and metric checks. A raw `@outcome` query is always an investigation.

The worker must be allowed to propose writes and the service must have approvals enabled. Each measured proposal requires a human decision, even if an ordinary edit would run automatically. Only a single reviewed local update or delete with transactional effects can use the projection. Keep external calls, side-effecting triggers, inserts, managed operations and delegated or leased changes out of this path.

* Core reads the targets and the metric, runs the mutation once in a serializable preview, measures again and rolls back. Sequences may still advance. The example shows `before` of `"520000"`, `projected` of `"290000"`, `delta` of `"-230000"` and `met` of `true` in `preview.impact`. The approval keeps the totals and a proof of the selection. It omits the metric's contributor list.
* A target of 100,000 would miss by 190,000. The worker gets the failed check and no pending decision. Keep the requested target when investigating alternatives.
* The owner reviews the exact change in Inbox. Approval checks current permissions, the definition, the selected rows and the full baseline. A different contributor invalidates the review even if the total is identical. Core checks the resulting contributions again before commit. A changed projection rolls back, including a pending receipt. Obtain a fresh review if the data changed.
* Where mutation receipts are provisioned, use **Check commit** after an interrupted settlement. It inspects the original receipt without repeating the mutation. Never replay an uncertain external effect.

### A goal with several actions

If a registered action is required, first ask for a fresh `@goal` plan on the chosen row. Only after the user requests a change may the worker submit that plan with `propose_goal` and the same expectation.

```json
{
  "query": "query @goal { subscriptions(id:2, want:{status:\"active\"}) }",
  "propose_goal": true,
  "expect": {"metric_id":"REVISION","op":"lte","value":"300000","within_hours":2}
}
```

This requires a permitted route. A route marked impossible must never be bypassed by directly writing the state column. Goal steps can commit separately. The approval shows the current metric and labels the target **Follow-up only**. Core verifies the requested row state. A later observation determines whether the metric met the target. Earlier completed steps can survive an interruption. Use [goal recovery and replacement review](GOAL-PLANNING.md) for unfinished work.

For the same account, owner, goal approval and version, the serving instance allows one initial preparation at a time. Duplicate goal requests are turned away before reading the shared store. For a document submission the service first reads the stored query to identify a goal. A concurrent caller can receive HTTP 409 and should open the original approval to see its status. The durable store claim still decides between replicas and between approval and rejection. Use the existing resume controls for interrupted runs.

## Verify the later result

The service records a pending check and its due time in the same store transaction that records successful approval execution. `within_hours` must be positive and at most 720. By default a check runs once when due, subject to scheduler delay. The approval's `outcome` contains the status and observed value. For repeated checks across several metrics, opt into [scenario monitoring](SCENARIOS.md#monitor-every-limit-and-propose-recovery). For monitored scenarios, `outcome` reports the schedule and status. The owner reads individual measurements in decision history. Recovery always requires a separate approval. The owner receives an Inbox notice.

| Observed at the check | Status | Interpretation |
| --- | --- | --- |
| `"290000"` | `hit` | The bound held at this observation. |
| `"310000"` | `miss` | The balance was 10,000 cents over the bound. The agent may investigate in the originating thread. |
| Definition or access unavailable | `error` | There is no verified amount. Recheck the binding and permissions. |

A later observation cannot establish causation or prove the threshold held throughout the interval. A miss never authorizes a correction or a repeat of the original write.

## Watch the same metric over time

To be alerted whenever the balance crosses back above 300,000 cents, use the inclusive lower bound 300,001 and omit `query`, `saved_query_name` and `variables_json`. Supply `{"revision":"REVISION"}` as the GraphQL variables.

```graphql
mutation {
  gj_watch(insert: {
    name: "overdue_above_limit"
    schedule: {cron: "*/5 * * * *", timezone: "UTC"}
    metric: {metric_id: $revision, op: "gte", threshold: "300001"}
    delivery_json: {kind: "inbox"}
  }) { id metric metric_state }
}
```

Creation measures the current value to establish a baseline. The default `crossing` fires when the condition becomes true and rearms when it becomes false. Set `fire: "every_tick"` inside `metric` to fire on each matching tick. The watch uses the owner's current permissions in the default namespace. A failed check preserves the previous value and records an error. A watch event carries the measured value and condition, without the list of contributors. Reopen the explanation under current permissions to see the rows.

## Boundaries and tests

* Use `gte` or `lte` with integer stored units. Pass amounts as canonical decimal strings to preserve precision above 2^53. There is no currency conversion. Multi-currency groupings, floating-point sums and counts of nullable non-key columns cannot use this form.
* A saved metric can be explained on a physical SQLite, PostgreSQL, MySQL, MariaDB or SQL Server table with a single visible primary key. Core checks up to 1,000 contributors, or 16 with `want`. Use a narrower definition for larger populations. A partial page cannot substantiate a total.
* Routes are independent per row. The owner chooses which records and actions deserve review. A scenario can compare bounded combinations of one safe update. Every subsequent change requires a new decision.
* Run `go test ./serv -run '^TestMetricOutcome'` for explanations, exact watch crossings, permission changes, review, recovery and delayed verification. Run `go test ./tests/revision -run '^TestOutcomeSQL$'` for the SQLite driver contract and `go test ./agent -run '^TestSavedMetricNeedsReview$'` for worker enforcement.
