# Reusable data operations

GraphJin Core can run named mutations with the caller's role, execute several roots in one transaction, and resume a sequence of receipt-backed writes. These APIs reuse the schema, filters and permissions of ordinary operations. Register trusted definitions with the Go engine. GraphQL clients supply parameter values.

The Core catalog embeds this guide. Where the low-level tools are available, request `graphql_help(for: "data_operations")` or look up `help:data_operations` with `query_catalog`. Check the client’s tool list first. An agent-only endpoint handles a request through its agent.

| Need | GraphQL | Go |
| --- | --- | --- |
| Commit a set of mutations together | @atomic | gql.ChangeSet(first, second) |
| Invoke an application-defined mutation | @action | gql.Action, core.OptionSetActions, gql.Call |
| Enforce conditions before or after writing | Invoke the registered action | core.Action.Checks, gql.ActionCheck |
| Enforce a state transition | Invoke the registered transition with @action | core.OptionSetStateMachines, gql.Call |
| Follow an authorized list | Use an ordinary GraphQL read document | engine.LiveQuery, query.Live |
| Select or filter by a reusable computation | Select the configured field or use it in `where` | `core.Table.Computed`, `.Select("total")`, `.Where(gql.Gte("total", 100))` |
| Get the current row's data contract | @contract | .Contract() |
| Inspect a plan or set a budget | `@explain`, `@budget(max_roots: 2, timeout_ms: 500, max_db_calls: 8)` | `.Explain(...)`, `.BudgetWithDatabaseCalls(2, 500, 8)` |
| Read versions valid at a point | rates(as_of: $instant) | core.Table.Temporal, .AsOf(instant) |
| Reconstruct an audited row | `@history(as_of: $instant)` | `.HistoryAt(instant)`, `engine.ReadRowRevisionAt(...)` |
| Resume a partially applied operation | @recover(key: $key, coordinator: "east") | gql.Roots(first, second).Recoverable("east", key) |
| Reverse writes after a recorded rejection | Invoke a registered action with `@action` | `gql.CompensatingAction`, `core.Action.Compensations` |
| [Explain a metric and check a target](#explain-a-metric-and-verify-a-change) | `query @outcome` | `gql.Outcome`, `.AtLeast`, `.AtMost` |
| [Verify a plan, vary limits and find essential records](../docs/PLAN-EVIDENCE.md) | Current `@outcome` measures and an optional filtered update | `ExplainObjectives`, `ExplainScenarios`, `VerifyObjectives`, `ExploreObjectives`, `ProjectObjectives` |
| [Plan joint assignments or diagnose conflicting limits](#coordinate-objectives-and-explain-feasibility) | One current `@outcome` per measure | `PlanObjectives`, `ObjectiveSearch`, `FeasibilityReport` |
| [Compare and optimize alternative updates](#compare-scenarios) | Supply a filtered update and one to four outcome queries to the host | `CompareScenarios`, `CompareScenariosWithWinner`, `ScenarioSearch`, `WithScenarios`, `ScenarioReport.History` |
| [Preview an edit against a metric](#preview-and-confirm-an-impact) | Supply one outcome and a mutation to the host | `PreviewImpact`, `ApplyReviewedImpact` |
| [Trace impact or explain a historical difference](#trace-impact-and-explain-history) | One current `@outcome` per metric, plus either an update or two instants | `MetricRegistry`, `AnalyzeImpact`, `ExplainMetricHistory` |
| [Protect evidence and restrict actions](#restrict-a-goal-to-a-task-and-protect-evidence) | Host policy on a goal or investigation | `core.WithGoalPolicy` |
| Plan from the current rows and registered actions | [`query @goal`](#plan-from-registered-actions) | `gql.Goal`, `PlanGoal`, `ApplyReviewedGoal` |
| [Resume an interrupted goal](#recover-an-interrupted-goal) | Owner decision on the original approval | `PrepareGoalRun`, `ResumeGoal`, `InspectGoalRun` |
| [Repair a stale goal](#repair-a-stale-goal) | Compare the remaining steps, then obtain a separate approval | `PlanGoalRepair`, `PrepareGoalRepair` |
| Supply a custom resource model or transition allowlist | Go only | `plan.Solve`, `plan.StateRoute` |

## Find an example by task

Use `graphql_help(search: "retry a lost write")` to find a technique even when you don't know its name. The tool returns up to four short matches. Open one with `graphql_help(id: "language:directive.receipt")`. A guide explains when to choose the technique, shows code and sample variables, describes the result, and links to related guides. In a single call use one of `search`, `id` or the existing `for` topic.

The same guides work in Go without a connection or model. A client can show just the titles and use cases until someone selects an entry.

```go
hits := core.SearchGuides("retry a lost write", 4)
if len(hits) > 0 {
    if guide, ok := core.LookupGuide(hits[0].ID); ok {
        fmt.Print(guide.Markdown())
        // A tool can read guide.Examples[0].Code and .Variables directly.
    }
}
```

`core.SearchGuides("", 0)` lists all guides by ID. Use `core.GuidePrompt` as a short routing hint for clients that expose `graphql_help`. IDs beginning with `language:` also identify catalog cards. IDs beginning with `go:` describe Go APIs. Names, keys and revision tokens in examples are illustrative. Discover real tables and permissions under the caller's identity before using any example.

For guides with business examples, `guide.Questions` contains plain-language prompts. The structured response uses the optional `questions` array. The same questions appear in `guide.Markdown()` and help rank search results. Keep the short list in the prompt and fetch the chosen guide when needed. A guide never grants access to a table or proves that a record exists.

| Ask | Start with | What it helps establish |
| --- | --- | --- |
| How do we get this order shipped? | `language:directive.goal` | A route through permitted actions, if one exists |
| Why did revenue drop? | `language:directive.outcome` | Which records account for a difference between two totals. A cause needs separate evidence. |
| What happens if I issue a credit? | `go:impact` | How a single proposed edit changes a metric |
| Show me the math behind this recommendation. | `go:plan_evidence` | Full contributions, arithmetic checks and why an alternative lost |
| Can we still meet both targets if these records are unavailable? | `go:protect_objectives` | Critical records and combinations of exclusions that remove every feasible plan |
| What if we change the time ceiling? | `go:explore_objectives` | A fresh comparison with the revised limit and the same priorities |
| How much extra capacity would make both goals possible? | `go:feasibility` | Joint assignments, minimum changes to limits and alternative plans |
| Which option protects revenue while reducing overdue balances? | `go:scenarios` | How alternatives compare against several limits |
| Is the recovery still pending? | `go:scenarios` | How to check a decision and then read the linked approval in a host that provides this view |

See [the worker walkthrough](../docs/SCENARIOS.md#ask-the-worker) for how the same guides lead to authorized checks.

## Explain a metric and verify a change

For saved definitions, watch schedules and human approvals in DeepORG, see [Using a saved metric to review a change](../docs/METRIC-OUTCOMES.md). The examples below also work in an embedded Core application.

Suppose a support team wants zero overdue tickets. The team can raise a ticket’s severity today. Will that bring the count down? Start with a precise definition. Here an overdue ticket is open and has a due time before a supplied cutoff. Use the same cutoff when comparing alternatives.

```graphql
query Overdue @outcome(at_most: 0) @budget(max_db_calls: 80) {
  support_tickets(
    where: {status: {eq: "open"}, sla_due_at: {lt: $now}}
    want: {severity: "urgent"}
  ) { count_id }
}
```

Use a value for `$now` in the table’s time format. The [runnable SQLite example](../tests/revision/example_outcome_test.go) uses integer timestamps and supplies `{"now":100}`. Ticket 2 is high severity and overdue. Another ticket is due later and a third is already resolved. The response includes these values.

| Field in `data.outcome` | Value | Meaning |
| --- | --- | --- |
| `current.total` | `"1"` | One visible ticket qualifies. |
| `check.met`, `check.gap` | `false`, `"1"` | One ticket still needs to leave this selection. |
| `contributions[0].id` | `2` | The physical primary key identifies the contributor. |
| `contributions[0].route.actions` | `["raiseOpenTicketToUrgent"]` | A permitted action can reach urgent severity. |
| `contributions[0].route.measureInputs` | `[]` | It changes neither status nor due time. |
| `routes[0].label`, `routes[0].total` | `"found"`, `"1"` | The rows with a route currently contribute one ticket. |

In this example, asking for `want: {status: "resolved"}` returns `impossible` because the host has registered only escalation. Previewing the escalation shows a delta of zero. Confirmation with this bound fails. A team can still send a separate escalation for review if that is useful in its own right.

Run the example with `go test -count=1 ./tests/revision -run '^Example_outcome$'`. The same measure in Go can be used with or without a route request.

```go
tickets := gql.From("support_tickets")
overdue := tickets.Where(gql.And(
    gql.Eq("status", "open"), gql.Lt("sla_due_at", gql.Param("now")),
)).Select("count_id")
measure := gql.Outcome(overdue).AtMost(0)
options := gql.Outcome(overdue.Want(gql.Values{"severity": "urgent"})).AtMost(0)
prepared, err := options.Prepare(ctx, engine)
if err != nil { return err }
result, err := prepared.Run(ctx, gql.Vars{"now": 100})
```

For raw queries use `engine.GraphQL` or `gql.Prepare(ctx, engine, text)`. Each run uses current bindings and permissions and bypasses the response cache. The worker can investigate through its authorized query runtime. It can find examples in `language:directive.outcome`, `go:impact` and `go:goal_policy` with the Core guide lookup. A route carries no approval or executable proof. To propose a change to a selected record, plan a fresh [keyed goal](#plan-from-registered-actions) and follow the normal owner review.

### Reconcile two totals

Use one root for a breakdown. Supply two distinct root labels to compare the same measure on the same table, schema and source. The first root is the baseline. The second is current. For example, a finance team might ask how including past-due subscriptions changes a monthly total. Assume one currency and integer cents per month.

```graphql
query Compare @outcome(at_least: $target) {
  active: subscriptions(where: {status: {eq: "active"}}) { sum_monthly_cents }
  expanded: subscriptions(where: {or: [
    {status: {eq: "active"}}, {status: {eq: "past_due"}}
  ]}) { sum_monthly_cents }
}
```

```go
subs := gql.From("subscriptions").Select("sum_monthly_cents")
active := gql.Eq("status", "active")
compare := gql.Outcome(
    subs.As("active").Where(active),
    subs.As("expanded").Where(gql.Or(active, gql.Eq("status", "past_due"))),
).AtLeast(gql.Param("target"))
result, err := compare.Run(ctx, engine, gql.Vars{"target": 20000})
```

With 14,600 active cents and two past-due rows of 4,800 and 400, the expanded total is 19,800. The delta is +5,200 and the gap to the threshold is 200. This answers a question about membership. It cannot establish that any past-due amount will be collected.

* `baseline` and `current` each have `label`, `rows` and `total`. `delta` is current minus baseline. Totals, contributions, deltas, targets and gaps are exact decimal integer strings. Row counts are JSON numbers. An empty selection totals zero.
* `contributions` is sorted by the encoded key. A single selection has kind `included`. A comparison returns `entered`, `left`, `changed` or `unchanged` for every key in either set. An absent side omits its value. An actual zero is `"0"`. The signed row deltas add up to the total delta.
* Choose one optional inclusive integer bound, `at_least` or `at_most`. `check` describes the current total with `operator`, `target`, `met` and the remaining nonnegative `gap`. A missed threshold still returns the read result.
* To compare dates, use `as_of: $then` and `as_of: $now` on a table with configured, visible validity columns. In Go use `.AsOf(...)`. Core compares physical keys. If two versions use different keys, expect a departure and an entry. A filtered comparison of today’s data alone cannot reconstruct yesterday’s state.

### Find permitted actions for contributors

On a single current selection, add `want` to run the existing deterministic goal planner separately for each row. The `routes` array groups **current** totals by status. `found` gives action names and cost, `satisfied` means the row already matches, `impossible` describes the eligible actions under current permissions, and `limited` leaves reachability unresolved. A reason such as `no_eligible_action` can help explain a blocker without exposing hidden actions.

`measureInputs` lists explicitly filtered or summed fields whose values would change in a modeled step. A changed amount can move in either direction. A changed filter field can still pass the filter. Triggers, timing, effects on other rows and interactions between plans require separate verification. Routes are independent fresh observations, so check again before acting. Core does not pick a combination of rows, forecast a future result or perform any writes during investigation.

For an explanation, Core asks the database for the aggregate, count and ordered contributions together. It verifies that the distinct visible keys and integer contributions account for the result. A truncated result, missing key, null contribution or mismatch fails with `core.ErrOutcomeIncomplete`. A selection beyond the caps returns `core.ErrOutcomeLimit`. Database errors, including overflow, propagate. Keep the same units, time window and access scope in any figures you compare.

| Boundary | Supported scope |
| --- | --- |
| Sources | Ordinary physical tables with one visible primary key on SQLite, PostgreSQL, MySQL, MariaDB and SQL Server. Use literal `@database` and `@schema` names when needed. |
| Measures | One count of the primary key or one sum of a visible physical integer column. Both `sum_amount` and `sum(column: amount)` work. Use minor units for money. |
| Filters | Visible scalar columns with one `eq`, `neq`, `gt`, `gte`, `lt` or `lte` comparison each. Use `and` or `or` lists for groups, up to eight levels deep. Keep filter bindings within 64 across both roots. |
| Size | Up to 1,000 contributors per selection. With `want` the limit is 16 and historical reads are unavailable. Narrow the predicate instead of paging, ordering or joining. |
| Execution | Only `@budget` may accompany `@outcome`. The root budget counts supplied selections. Route, policy and authorization reads can cost additional database calls. Use a normal data request without a caller transaction or variable overrides. |

### Trace impact and explain history

“Which limits would moving this batch cross?” and “Why did the afternoon load fall?” need different evidence. Both use `core.MetricRegistry` with 1–16 named single-root outcomes on one SQL source. Use the same raw documents or fluent `gql.Outcome` builder as above. Keep `as_of`, `want` and ranking preferences out of the definitions.

* For a hypothetical edit, build the update, derive `gql.ScenarioTargets` from that exact document and set `targets.Variables`. Call `engine.AnalyzeImpact(ctx, targets, update.String(), registry)`. The target needs `scenario_safe`. Core checks each metric before and after a rollback-only update, including effects beyond directly referenced columns. The result cannot authorize a write. See `go:impact_analysis`.
* For a recorded difference, call `engine.ExplainMetricHistory(ctx, "main", "", registry, core.HistoryWindow{From:"90", To:"100"})`. Each table needs readable temporal columns. Both endpoints use today's definition and permissions. Compare physical keys, even when different versions represent one logical object. See `go:metric_history`.

Read `Metrics[].Report` for totals and changed keys, `Groups` for signed contributions by kind and `Dependencies` for before/after predicates supplied by the host. A `recomposed` total stayed flat despite changes in contributions. A matching watch condition cannot prove delivery. An observed difference cannot identify its cause. Check the error before quoting any number. See [impact and history examples](../docs/METRIC-ANALYSIS.md) for the tested limits and worker skills.

### Preview and confirm an impact

A trusted Go host can measure the same selection immediately before and after a **local transactional mutation**. The preview runs the mutation and rolls it back. Check every trigger and function first. Sequences may advance. External requests and other nontransactional effects cannot be undone. Keep them out of this path.

```go
measure := gql.Outcome(gql.From("orders").
    Where(gql.Eq("status", "paid")).Select("sum_total")).AtLeast(100)
write := gql.From("orders").ByID(481).Require(gql.Eq("status", "new")).
    Update(gql.Values{"status": "paid"}).Returning("id")
preview, err := write.PreviewImpact(ctx, engine, measure, nil, nil)
if err != nil { return err }
// Present preview.Impact and preview.Mutation for a separate owner decision.
// Retain the original preview privately. After authorizing and claiming that decision:
result, err := engine.ApplyReviewedImpact(ctx, preview)
```

For raw documents call `engine.PreviewImpact(ctx, core.ReviewQuery{Query: text, Variables: bindings}, mutation, mutationBindings, nil)`. Use a single selection without `want`. Choose an explicit mutation guard such as `.Require(...)` or a revision as well. The measure covers only its contributors. The host still checks the mutation’s scope and permissions, binds the owner, sets an expiry and claims the decision once.

A missed bound returns a preview with `check.met` false. Confirmation rejects it with `core.ErrOutcomeUnmet`. For an eligible preview, Core rechecks the original selection, executes the original mutation and verifies the exact resulting selection before committing. A different set of keys or contributions can fail even when the total agrees. On `core.ErrReviewedDataChanged` get a fresh review. The private proof is tied to the running engine and caller. JSON and an edited display report cannot recreate it. For longer workflows use the durable goal and approval paths and measure again after the final step.

### Keep a metric check with a durable row approval

When a decision can outlive the process, derive a `core.RowReview` from `gql.MutationTargets` for the exact update or delete. Use the same source, namespace, identity and bindings for review and confirmation. Attach a single current `@outcome` selection on that source without `want`. The host owns authorization, a single-use decision and the expiry.

```go
measure := core.ReviewQuery{
    Query: `query @outcome(at_most:$cap) { orders(where:{status:{eq:"open"}}){sum_total} }`,
    Variables: json.RawMessage(`{"cap":300000}`),
}
var report core.OutcomeReport
review := targets.WithOutcome(measure, &report)
digest, err := engine.PreviewRowsTx(ctx, previewTx, review, previewWrite)
if err != nil { return err }
if digest == "" { return core.ErrOutcomeUnmet }
```

Supply a serializable `previewTx`. The trusted callback receives its context and the selected rows and runs only the intended transaction-safe mutation on that transaction. Core rolls back before returning. Display the totals, delta and check. A missed bound has a report and an empty digest. Persist a successful digest with the exact operation, definition and owner. Keep the contributor list private.

For confirmation, rebuild `targets.WithOutcome(measure, nil)` from trusted storage. Call `ApplyReviewedRowsTx` inside a new serializable transaction using the persisted digest. Run the approved mutation once on that transaction and propagate every error to the transaction owner. Use `RunSQLiteTransaction` for SQLite or `RunCacheTransaction` with an existing SQL transaction. Alternatively, use `GraphQLWithReviewedReceipt` where receipt storage is provisioned. The same proof covers the commit. Recover an ambiguous commit with `InspectReviewedMutationReceipt`. A changed baseline prevents dispatch, and a changed projection rolls back the mutation even if the target still holds. See [the driver tests](../tests/revision/outcome_test.go).

### Restrict a goal to a task and protect evidence

An order may ship only while its invoice is paid. Pin **both** the order’s invoice reference and the evidence on that invoice. Otherwise the order could point elsewhere while the original invoice stays paid. Supply the policy in trusted host code, with fully qualified keys where needed.

```go
scoped, err := core.WithGoalPolicy(ctx, core.GoalPolicy{
    AllowedActions: []string{"shipOrder"},
    Require: []core.GoalFact{
        {Source: "main", Table: "orders", ID: 481,
            Values: map[string]any{"invoice_id": 72}},
        {Source: "main", Table: "invoices", ID: 72,
            Values: map[string]any{"status": "paid"}},
    },
})
if err != nil { return err }
const goal = `query @goal { orders(id:481, want:{status:"shipped"}) }`
plan, err := engine.PlanGoal(scoped, goal, nil, nil)
```

Use the same scoped context with `gql.Goal(...).Run`, a prepared query or an outcome investigation. A nil action list leaves existing permissions in force. An explicitly empty list blocks all actions. Core removes disallowed actions before choosing a route and excludes modeled assignments that would break a required fact, even temporarily. The policy can only narrow planning. It grants no permissions and does not govern unrelated mutations. Keep database constraints for rules that apply to every writer.

Core copies the policy, binds it to the review fingerprint and durable run, and checks visible evidence on the same source as the targets. Use the stored scalar type for each key and value. Up to 128 allowed action names, 16 evidence rows and 128 expected fields are supported. Facts test current values. Include a revision if an intervening change and reversal must invalidate review.

Rebuild the same policy from trusted stored inputs in the same fact order for confirmation, inspection, resume and repair. Each serializable step checks evidence before writing and after the action, including changes made by triggers. A failed check rolls back that step. Earlier committed steps remain committed. Changed or unreadable evidence can also block recovery inspection. Keep the original run and receipts, reconcile committed work and obtain a new review before continuing. Never retry an uncertain external effect.

## Coordinate objectives and explain feasibility

Use `engine.PlanObjectives` to discover combinations of registered actions when multiple objectives compete for the same capacity. For example, the best inspection assignment for either of two queues may leave too little time for the other. Represent their shared time with **one** sum over assigned work, including existing commitments. Measure the quantities for each queue separately. Each trial adds one assignment inside a nested savepoint and reads all the totals together. Core rolls the new assignment back before trying its sibling. It checks earlier assignments again after each addition.

The following Go example mixes a fluent outcome with a raw outcome. Both forms use the same compiler, access checks and snapshot. Use the [inspection configuration](../docs/OBJECTIVES.md#prepare-the-source) with a registered action moving a lot from `queue` to `inspect`. A rush job would consume 20 of 90 available minutes. Reserving them in the search reduces the effective ceiling to 70, without creating an order or a reservation.

```go
queued, vars, err := gql.Outcome(gql.From("pcb_lots").Database("app").
    Where(gql.Eq("station", "queue")).Select("sum_panels")).AtMost(44).Build()
if err != nil {
    return err
}
report, err := engine.PlanObjectives(ctx, core.ObjectiveSearch{
    Source: "app", MaxSteps: 2, MaxTrials: 32,
    Reserve: map[string]string{"minutes": "20"},
    Measures: []core.ScenarioMeasure{
        {Name: "queue", Prefer: "min", Outcome: core.ReviewQuery{
            Query: queued.String(), Variables: vars,
        }},
        {Name: "minutes", Outcome: core.ReviewQuery{
            Query: `query @outcome(at_most:90) {
                pcb_lots(where:{station:{eq:"inspect"}}) @database(name:"app") {
                    sum_machine_minutes
                }
            }`,
        }},
    },
})
if err != nil {
    return err
}
// Check report.Status before reading Best or Limits.
```

* `feasible` selects `Best` by name in `Choices`. The unchanged `baseline` can win. Hard bounds come first. Among eligible choices Core compares the requested `min` and `max` totals in measure order, then registered action cost, number of steps and stable enumeration order. A measure can have just a bound, just a preference or both. Use a common unit for action costs. No weights or unit conversions are inferred.
* `infeasible` leaves `Best` empty. Each group in `Conflicts` is an inclusion-minimal set of limits that cannot hold together in this search. Every proper subset has a witness. This can reveal a three-way conflict even if every pair works.
* Each `Limits` entry holds all other bounds fixed and maximizes a floor's total or minimizes a ceiling's total. `Witness` points to the choice achieving `Attainable`. A positive `Gap` is the smallest adjustment to that single bound. With no witness the other bounds already conflict. For a met limit `Headroom` measures the largest margin. The witnesses can differ. Do not add margins together.
* `Reserve` uses nonnegative integer strings in stored units. It raises a floor or lowers a ceiling. `Original` records the original bound. `RequiredLimit` includes the reserve. `MaxReserve` is absent when even zero would fail. A hypothetical gap never changes a policy or permits an action.
* `Frontier` lists the choices where improving one preference requires sacrificing another. On infeasibility it instead lists the undominated vectors of shortfalls. Equivalent vectors collapse to a single witness. The calculation compares exact integers within each measure.
* `limited` gives no winner, conflicts or gaps. Failed authorizations, malformed inputs, failed trials and exhausted call budgets return an error with no report. A missing feasible plan only describes the supplied action model, current visible rows and step limit.

Use one SQL source and one to four current, single-root counts or integer sums. Every measured table must have a single key and be explicitly `scenario_safe`. Core considers up to 64 visible rows per table, including rows outside a filtered total, and up to 32 nonempty combinations of at most four distinct rows. The defaults are those maximums. The baseline costs no trial. A combination makes at most one assignment per row in deterministic order. Every action must be initially eligible. A nil `Actions` allows every eligible action under the caller's policy, an empty list checks only the baseline. Goal policies with additional prerequisite facts are rejected. For dependent transitions on the same row use [goal planning](#plan-from-registered-actions).

The comparison checks final totals. Model constraints that must hold between writes as transactional invariants. Each outcome is limited to 1,000 contributors. The search uses at most 1,024 budgeted database calls and respects tighter caller budgets. Use only rollback-safe local updates without external effects. A projection cannot authorize changes. There is no joint execution or multi-source transaction. See [private agent questions, trade-offs and tests](../docs/FEASIBILITY.md).

### Verify a recommendation and protect future options

Use `engine.ExplainObjectives(ctx, search)` for the same report plus inspectable calculations. Call `proof.Calculation(choiceName, measureName)` and `reading.VerifyArithmetic()` on a full contribution list. `report.Comparisons()` explains the decisive constraint, preference or tie break. A fresh `engine.VerifyObjectives(ctx, search, proof.Fingerprint)` also checks for changed evidence. Use `engine.ExplainScenarios` for explicit alternative updates.

`engine.ExploreObjectives` can vary inclusive limits and exclude specific records from future assignments. It counts every feasible plan, even when the winner stays the same. Use `engine.ProjectObjectives` for an actual proposed edit that might enable or disable actions. Both searches run under current permissions. An incomplete search cannot establish impossibility. [Plan evidence](../docs/PLAN-EVIDENCE.md) walks through a four-lot example, the private thread controls, raw queries and fluent Go.

## Compare scenarios

A team can clear the same overdue balance by making two different corrections. One may reduce revenue below an agreed minimum. Compare the current state with both changes, require both limits and rank only the options that pass. Use real, authorized alternatives. A projected balance cannot prove that money arrived.

The Go host supplies one filtered update, named bindings and one to four single-root `@outcome` measures. Derive the reviewed count and rows with `gql.ScenarioTargets`. Call `engine.CompareScenarios(ctx, targets, plan)` for a rollback-only evaluation. Use `report, key, err := engine.CompareScenariosWithWinner(ctx, targets, plan)` to identify the original record when a complete search picks one row. The key contains only the reviewed key columns. It is nil for a baseline, no match, multiple rows, an incomplete search or an error. Look up `go:scenarios` for a builder example. SQL sources must support serializable transactions and savepoints. Use only tables with fully transactional effects. Keep external calls and side-effecting functions out of the trial.

An internal data worker can use this `execute_graphql` argument object with approvals enabled. Obtain the active saved metric revision IDs from the authorized account first. The table needs the operator's `scenario_safe` declaration. Read the affected keys and values before proposing a change.

```json
{
  "query": "mutation { subscriptions(where:{id:{eq:$id}}, update:{mrr_cents:$amount}) {id status mrr_cents} }",
  "variables": {"id":2,"amount":290000},
  "expect": {
    "metric_id":"OVERDUE_REVISION", "op":"lte", "value":"300000", "within_hours":2,
    "scenarios": {
      "options":[
        {"name":"partial","variables":{"id":2,"amount":290000}},
        {"name":"full","variables":{"id":2,"amount":100000}}
      ],
      "prefer":"min",
      "constraints":[{"metric_id":"REVENUE_REVISION","op":"gte","value":"1700000"}],
      "search":{"require_best":true}
    }
  }
}
```

* Without `select` this returns a comparison with `executed:false` and `approval_created:false`. Use the baseline, totals, deltas, gaps and eligibility. Never submit the update alone to inspect an option.
* Only for an explicit change request, keep the constraints, set `expect.scenarios.select` to a passing name and add `expect.scenarios.rationale`. Pass its exact variables at the top level. This creates a pending owner review after another preview. A baseline win needs no write.
* To test subsets, use a single primary key predicate such as `where:{id:{in:$ids}}`, identical assignments and one distinct key in each option's `ids` list. Set `search` to `{"combine":"ids","max_picks":2,"max_trials":10,"require_best":true}`. A result such as `a+c` combines keys in member order. If `complete` is false, identify the best among the tested options and disclose the limit. A required optimum needs a complete search.
* The host uses `RowReview.WithScenarios` and the reviewed mutation receipt. Changes to losing options can invalidate the choice. The worker can read `query { gj_approval { id status decision_history } }` with current owner access. Distinguish the proposal, the owner's decision, a confirmed commit and the later observation. Never approve, retry a write or infer causality from a follow-up.

### Verify all bounds after a decision

By default the later check measures only the primary target once. For an explicit monitoring request add `"monitor":{"checks":3,"recover":true}` inside `expect.scenarios` and keep it on the submitted selection. Check every bound together at each `within_hours` interval (1–32 checks, minimum one minute, at most 720 planned hours). Omit `recover` for observation only. The first miss or unavailable check stops the series. An unavailable reading is unknown. A miss may trigger a fresh bounded comparison. Only a complete search with a failing baseline and eligible option can create a separate pending approval. No change runs until the owner approves again.

Go applications call `VerifyScenario` with the original targets, pinned plan, approved comparison, selection and time. Keep the returned observations in `DecisionEvidence`. On a miss, `PlanScenarioRecovery` can return a new selection and private variable bindings for a fresh review. The worker reads `decision_history.events[].measures` and can look up `recovery_approval` by ID for current status. The service rechecks scope, active revisions and receipts. Never infer execution from a linked proposal.

See [Scenarios, decision history and optimization](../docs/SCENARIOS.md) for the full contract, opt-in and examples.

## Plan from registered actions

Use `@goal` when you know how a few records should end up, but several routes could get them there. For example, an order can ship by going through payment and dispatch, or by using an expensive express action. A client can ask for the shipped state without hardcoding the route. Core computes the route from the current rows and the application's registered mutations. The same inputs, permissions and registrations give the same choice without an LLM.

### Register what the application can do

```go
machine := core.StateMachine{
    Source: "main", Table: "orders", Column: "status", Initial: "new",
    Transitions: []core.StateTransition{
        {Name: "acceptOrder", From: "new", To: "paid"},
        {Name: "shipOrder", From: "paid", To: "shipped"},
        {Name: "expressOrder", From: "new", To: "shipped"},
    },
}
costs := map[string]int{"expressOrder": 4}
engine, err := core.NewGraphJin(conf, db,
    core.OptionSetStateMachines(machine),
    core.OptionSetGoalCosts(costs))
```

Each action costs one unless the host overrides it with a nonnegative integer. Register costs after the actions. For an embedded service, pass `serv.OptionSetGoalPlanning(actions, []core.StateMachine{machine}, costs)` at startup. Pass nil for an empty list. Register each name once. This also installs the normal actions and state-machine protection. Treat these definitions as trusted application code.

```graphql
query Ship @goal {
  orders(id: $id, want: {status: "shipped"})
}
```

With variables `{"id":481}`, a new order and the configuration above, `data.goal.steps` contains `acceptOrder` followed by `shipOrder` at a total cost of two. If the order is already paid, the route starts at `shipOrder`. If express also costs two, the single express step wins. Core first minimizes cost, then step count. It considers actions in sorted target alias and action name order with stable discovery order for remaining ties.

| Result in `data.goal` | What to do |
| --- | --- |
| `found` with steps | Show the source, table, ID, before and after values and cost for every step. The query made no writes. |
| `found` with an empty list | The requested values already hold. No approval is needed. |
| `impossible` | No route exists in the current eligible action set. Check registrations, permissions and unsupported guards. |
| `limited` | Search stopped at a limit. Narrow the goal. Feasibility is unknown. |
| Error | Check the caller's access, target, variables, deadline and database budget. An invisible row cannot be used for planning. |

The optional `reason` in `data.goal` explains a failed search without listing hidden actions or policies.

| Status | Reason | Next check |
| --- | --- | --- |
| `impossible` | `no_eligible_action` | At least one unsatisfied target has no relevant, permitted action left. Check its source, key, registered assignments and any exclusions from a repaired run. |
| `impossible` | `unreachable` | The available actions cannot reach the requested values from the current state. Check their guards and intermediate transitions. |
| `limited` | `state_limit` or `step_limit` | The search exhausted its state budget or the chosen route exceeded the step limit. Narrow the request. |

A failed search never supplies a partial route or review fingerprint. A direct edit to the same field may violate the intended workflow. Ask the owner to check the rules when no route is available.

### Reuse a raw or fluent preview

Suppose a shipping screen previews different orders as the operator changes the selection. Reuse one prepared document. Each run reads today's row with the current caller's permissions, and the operator can see a new route if another person has already taken a step.

A raw query can bind a single desired field. Run the following with `{"id":481,"state":"shipped"}`.

```graphql
query Preview @goal @budget(max_roots: 1, timeout_ms: 5000, max_db_calls: 40) {
  orders(id: $id, want: {status: $state})
}
```

The Go builder creates the same request shape. Supply request values to `Run`. Fixed values become separate bound variables.

```go
q := gql.Goal(gql.From("orders").ByID(gql.Param("id")).
    Want(gql.Values{"status": gql.Param("state")})).
    Named("Preview").BudgetWithDatabaseCalls(1, 5000, 40)
prepared, err := q.Prepare(ctx, engine)
if err != nil { return err }
inputs := gql.Vars{"id": 481, "state": "shipped"}
res, err := prepared.Run(ctx, inputs)
if err != nil { return err }
var data struct{ Goal core.GoalPlan }
if err := json.Unmarshal(res.Data, &data); err != nil { return err }
// Display data.Goal.Status, Reason, Steps and Cost.
```

For a form that can request different columns on each submission, bind the entire object. Keep the same query across calls.

```go
const text = "query Preview @goal { orders(id:$id, want:$changes) }"
prepared, err := gql.Prepare(ctx, engine, text)
if err != nil { return err }
res, err := prepared.Run(ctx, gql.Vars{
    "id": 481, "changes": gql.Values{"status": "shipped"},
})
```

Use `.Want(gql.Param("changes"))` for the fluent equivalent. Mix fixed and varying fields with `.Want(gql.Values{"priority": "high", "status": gql.Param("state")})`. Keep parameters at the top level of the object. Ordinary values are captured when building the query. If the action set cannot produce all required changes, the goal is impossible.

**Preparation and execution.** Preparation checks the document and the caller's visible targets without reading business rows. Values supplied through variables, including the columns inside a bound object, are checked when the request runs. A missing row, revoked source, invalid field, duplicate physical row or cyclic dependency can still fail at execution. Each run resolves the current engine, permissions, namespace, inputs, action definitions and database budget. Concurrent callers can share a prepared document. Avoid reusing a result between callers. Goals reject a caller-owned transaction or request-config variable overrides. Only `@budget` can accompany `@goal`. The operation name `IntrospectionQuery` is reserved.

**Discovery.** For a raw document, call `core.ParseDocument(text)`. For a fluent document, use `doc, vars, err := q.Build(inputs)`. Pass either document to `engine.ResolveGoalTargets(ctx, doc)` to get the resolved source, schema and table for every root in document order. Inspect details for each qualified table, even if two sources use the same table name. The older `core.GoalTargets(text)` returns only bare names. For offline syntax checks use `core.ValidateGoalDocument(doc, nil)`. It can also check known bindings supplied as a map of JSON values. Neither metadata nor validation authorizes a write.

For the lower-level prepared API use `engine.Prepare(ctx, doc)`, then `prepared.Run(ctx, vars, rc)` with JSON variables. To review a proposal, save the **exact** document text, variables and namespace used to produce its fingerprint. An equivalent reformatted query or different variable names can produce a different fingerprint. See [review and apply](#review-apply-and-replan).

### What Core can infer

A registered action can also be an ordinary keyed update. This example can participate in a plan for a different table.

```go
pack, err := gql.Action("pack", gql.From("packages").Database("west").
    ByID(gql.Param("id")).Require(gql.Eq("status", "ready")).
    Update(gql.Values{"status": "packed"}).Returning("id"), "id")
```

Check the error and register `pack` with `core.OptionSetActions(pack)`. Core reads its actual document, binds the primary key and fixed variables, and checks the compiled mutation under the caller's role. It models direct scalar assignments and conjunctions of equality guards in `require`. A variable assigned to a column can take that column's requested value. For instance a transition that also takes a tracking number needs that value in `want`. Account and owner presets must reassert an identity value already on the row. Core checks source visibility, readable columns, current row permissions, protected transitions and the actual write again when executing.

Core skips actions with unknown arguments, arbitrary patch variables, multi-root writes, action checks, nested writes, unsupported guards or other presets. It never guesses the effect of an insert, delete, custom function, trigger, API call or external provider. Only register actions for planning where all effects are transactional and the modeled columns capture what matters. A matching visible projection cannot prove an unobserved side effect. Keep business invariants in mutation guards and database constraints.

An existing action written with a primary-key filter can participate too. For a table whose sole primary key is `code`, the following two alternatives register the same guarded effect. Choose one definition. The action key can be a variable or a fixed scalar.

```graphql
mutation Pack {
  packages(where: {code: {eq: $key}}, require: {status: {eq: "ready"}},
           require_one: true, update: {status: "packed"}) { code }
}
```

Parse that text with `core.ParseDocument` and register `core.Action{Name: "pack", Document: doc, Arguments: []string{"key"}}` using `core.OptionSetActions`. The equivalent fluent action uses the same key and guard.

```go
pack, err := gql.Action("pack", gql.From("packages").
    Where(gql.Eq("code", gql.Param("key"))).
    Require(gql.Eq("status", "ready")).RequireOne().
    Update(gql.Values{"status": "packed"}).Returning("code"), "key")
```

Keep the goal itself keyed with `packages(id: $key, want: {status: "packed"})` or `.ByID(gql.Param("key"))`. Core checks that the action filter and the compiled mutation both constrain the actual primary key to the requested value. The filter must be exactly one equality. A non-key column named `id`, a list, a range, an extra term or a combined `id` and `where` is ineligible. Express additional stored-value conditions in `require`. Core still checks the caller's write permissions and verifies each postcondition in the step transaction.

### Coordinate several targets

```graphql
query Dispatch @goal @budget(max_roots: 2, max_db_calls: 80, timeout_ms: 5000) {
  purchase: orders(id: $order, want: {status: "paid"}) @database(name: "east")
  box: packages(id: $package, want: {status: "packed"}, after: "purchase") @database(name: "west")
}
```

Register the order machine on `east` and `pack` on `west`. Supply both keys, for example `{"order":481,"package":12}`. `after` means the referenced row must satisfy its goal before acting on this row. Omit it for independent targets. Supply any business ordering explicitly. Core cannot infer that payment must precede packing from a foreign key alone.

The fluent form can refer to the prerequisite by alias even if the dependent root appears first.

```go
purchase := gql.From("orders").As("purchase").Database("east").
    ByID(gql.Param("order")).Want(gql.Values{"status": "paid"})
box := gql.From("packages").As("box").Database("west").
    ByID(gql.Param("package")).Want(gql.Values{"status": "packed"})
dispatch := gql.Goal(box.After("purchase"), purchase).
    Named("Dispatch").BudgetWithDatabaseCalls(2, 5000, 80)
```

**Compatibility.** In a goal, `.After("purchase")` now emits the literal `after: "purchase"`. If your previous code supplied an alias through a variable, write `.After(gql.Param("parent"))` for `after: $parent` and pass `{"parent":"purchase"}` alongside the keys. Cursor reads still treat `.After("cursor")` as the variable `$cursor`. Existing saved documents retain their original bindings.

Core solves one row at a time. Each eligible action changes just that row, and the only modeled cross-row condition is an acyclic `after` requirement. Any valid solution must pay at least the minimum cost for each row. Finishing those minimum-cost routes in prerequisite order achieves that total. Core skips satisfied targets, chooses the alphabetically first ready alias, and finishes it before selecting another. A prerequisite that is already satisfied needs no write. If the business requires shared stock, capacity or a cross-row invariant, model those constraints explicitly with the resource planner or enforce them in a transactional action.

Use a unique alias per target and one target per physical row. Each root needs `id` and a nonempty `want` object of non-null scalar column values. There is no selection set. The only root directives are `@database` and `@schema`. Use exact stored scalar representations. A string and a number compare differently. Reads bypass the data cache.

The SQL path supports transactional base tables with a single primary key on SQLite, PostgreSQL, MySQL, MariaDB and SQL Server. A request can model 16 rows, 128 projected fields including keys, and 128 bound actions. Each scalar is limited to 4,096 encoded bytes. Oversized inputs return errors. Search retains at most 4,096 states and returns at most 32 steps. Exceeding either search limit returns `limited` without a partial route. Use a deadline or `@budget` for further bounds.

`States` counts the initial state once plus newly discovered states across the component searches. The limit applies across the whole route. For 16 independent records with one possible update each, the planner visits 17 states. Enumerating every combination would require 65,536. These are search states in memory. Reads, authorization, postconditions and receipts still make database calls.

**Upgrade behavior.** Ordering among equally good plans can change. Ties use the discovery order of the best path to a state. A more expensive path that reached it earlier loses its place. Existing receipts remain readable. If the current route differs from a stored approval, Core stops and requires a new decision.

### Review, apply and replan

```go
doc, vars, err := gql.Goal(gql.From("orders").ByID(481).
    Want(gql.Values{"status": "shipped"})).Build()
if err != nil { return err }
proposal, err := engine.PlanGoal(ctx, doc.String(), vars, nil)
if err != nil { return err }
```

Persist the exact query, variables, namespace, caller and account grant, expiration, displayed steps and `proposal.Fingerprint` for a nonempty found route. The fingerprint binds the observed state, scope, action registrations, bound inputs and chosen route. It grants no permission. Keep the decision in a trusted host, check its owner and expiry, and atomically claim it once. Pass a context with the approval deadline. A reload invalidates pending routes even when the same database name points at identical records.

```go
// Inside the trusted handler after it claims the stored approval.
result, err := engine.ApplyReviewedGoal(ctx, stored.Query, stored.Variables,
    rc, stored.Fingerprint)
```

Core recomputes the route, rechecks the modeled rows between steps and verifies the final state with fresh reads. Each step reads the target, runs the registered mutation and checks its postcondition in one serializable transaction. Use `core.WithGoalTransactionScope` when a host's grant checks must share that connection. A trusted host can install a read-only `core.WithGoalStepCheck` callback on the execution context to verify the exact step and local permissions before the receipt and mutation. Use the supplied transaction for reads on that database. Returning an error stops this step. Install the check again on every resume and repair execution. The stored run carries no callback.

Cross-source reads are separate observations. A prerequisite on another database can change concurrently. Put any invariant requiring atomic enforcement on one source.

**Inspect the result even on error.** `Completed` lists confirmed commits. A later failure leaves those commits in place. `Verified` confirms the final read. If evidence changes, Core returns `core.ErrReviewedDataChanged` and recomputes `Replan` when the targets remain readable. Show that route for a new decision. If `Unconfirmed` is set, reconcile the database before taking further action. Never automatically replay a step. Use an atomic change set for an all-or-nothing operation on one source, or a receipt-backed recoverable change set for a fixed sequence requiring durable recovery.

### Recover an interrupted goal

Suppose the order was paid, the service stopped and the package still needs to be packed. The order's current status alone cannot tell you whether this approval caused the payment. Each write source keeps a receipt indicating the last step this run committed there. Core compares all receipts with the approved sequence. If only the payment committed, it can run the packing step. If both committed and only the response was lost, it checks the final state without writing again.

For a Go host that needs restart recovery, choose this path when the owner accepts the plan. Provision the private table returned by `core.MutationReceiptDDL(kind)` in each write source before starting the engine. Use transactional tables, including InnoDB on MySQL and MariaDB. A trusted host can adapt an existing private table with `core.WithGoalReceipts`. Give the service permission to read, insert and conditionally update receipts. Keep these tables private and retain their rows while recovery is possible.

```go
// The caller has authorized this exact review. ctx includes its deadline.
run, err := engine.PrepareGoalRun(ctx, stored.Query, stored.Variables, rc,
    stored.Fingerprint, stored.ID)
if err != nil { return err }

// This application method atomically claims the pending approval and
// saves the JSON-encoded core.GoalRun. Only the winner may continue.
if err := approvals.ClaimWithRun(ctx, stored.ID, run); err != nil { return err }
result, err := engine.ResumeGoal(ctx, stored.Query, stored.Variables, rc, run)
```

Use a unique, stable approval ID. Preparation revalidates the original review and reserves private receipt rows without running any business actions. A lost claim may leave unused reservations. Keep the run in trusted storage alongside the exact request and grant. Never accept a run from a client. A plain `ApplyReviewedGoal` execution has no recovery receipts and cannot be converted after the fact.

After a restart, serialize attempts and reauthorize the owner, original caller and account grant. Load the stored run and call `ResumeGoal` with the same inputs and the original deadline. Each step advances its receipt in the same transaction as the update and postcondition check. On a transient SQLite lock during a step, Core can retry within the original deadline and budget. It reads the receipts and current rows again before continuing. A step check can run more than once. An uncertain commit stops execution. Inspect the outcome even on error.

| Outcome | Host action |
| --- | --- |
| `Verified` | Record success. `Completed` includes confirmed steps from earlier attempts. |
| `ErrReviewedDataChanged` with a confirmed prefix | Show the completed steps. A changed row, action or route requires a new review. Core never applies `Replan` automatically. |
| `ErrGoalRecovery` or `Unconfirmed` | Keep the run. Check grants, source availability and receipts. An empty result here gives no evidence about prior commits. Never replace a missing receipt or repeat an action by hand. |
| Approval expired | Call `engine.InspectGoalRun(ctx, stored.Query, stored.Variables, rc, stored.Run)` with a fresh read deadline. It reports prior commits without starting another step. |

Each source that receives a write must have its original receipt. A prerequisite on a source with no writes has no receipt to identify that source, so a reload requires a fresh review. The host must protect receipts against tampering and restore related databases consistently. Steps on different sources commit independently. Recovery neither reverses earlier steps nor retries external calls.

### Repair a stale goal

Suppose an approval covered three steps to approve, complete and sign a job. The first step committed. While the service was down, another person completed the job. The original second step is now stale. A fresh plan alone cannot tell you which updates this approval made. `PlanGoalRepair` reads the original receipts and the caller's current rows, then computes the least-cost eligible replacement. It runs no actions and reserves no receipts. It needs no language model.

For that example, `Completed` contains the original first step, `Removed` is `[2]`, and `Added` is empty. The new plan contains only the original signing step. Compare `PreviousCost` (uncommitted steps in the original route) with `Plan.Cost`. Present the exact old and new steps to the reviewer. The two index lists use **one-based** positions in the complete old plan and the replacement plan respectively. A change to a step's values, cost, guards or action definition counts as a removal and an addition. Unchanged steps retain their relative order.

```go
// Load the trusted original request, caller, grant and run. Serialize all
// recovery and repair attempts on the same approval.
repair, err := engine.PlanGoalRepair(ctx, stored.Query, stored.Variables,
    rc, stored.Run)
if err != nil { return err }
if repair.Status == "review" {
    // Your host stores this exact proposal and fingerprint for a new decision.
    return approvals.RequestReview(ctx, stored.ID, repair)
}
```

| Repair status | What the host should do |
| --- | --- |
| `resume` | The remaining approved steps still match. Resume the original run only if authorized and unexpired. |
| `verified` | The original receipts cover every step and fresh reads confirm the result. Record success without replay. |
| `satisfied` | The desired values already hold. Attribute only the steps in `Completed` to this run. No new write is needed. |
| `review` | The proposal has a new fingerprint. Request a separate owner decision before preparing it. |
| `impossible` | No eligible route remains. Check guards, permissions and previously committed actions. |
| `limited` | The solver reached a limit. No partial route can be approved. |

`Reason` is empty for a current approval. A stale approval reports `state_changed` for changed row evidence, `route_changed` for a changed remaining route or action proof, or `prerequisite_reloaded` when a read-only prerequisite cannot be bound across an engine reload. A missing, inconsistent or tampered receipt fails with `ErrGoalRecovery`. Keep the original run for investigation. A repair must never guess what committed.

**Previously committed actions stay excluded.** If a row was changed back after a commit, the ordinary cheapest route might repeat that action. Use `PlanGoalRepair` for a durable run even if `GoalExecution.Replan` already shows a fresh preview. Repair excludes each confirmed target alias and action name from that run and its predecessors. The same action remains eligible for another target. A different registered action may achieve the same effect, so review its business meaning and side effects. The guarantee covers the modeled action identity. It cannot deduplicate unrelated external calls.

```go
// In a separate decision handler, authenticate the owner, recheck scope and
// expiry, and load the newly approved fingerprint and a unique new ID.
next, err := engine.PrepareGoalRepair(ctx, stored.Query, stored.Variables,
    rc, stored.Run, decision.Fingerprint, decision.ID)
if err != nil { return err }
if err := approvals.ReplaceAndClaim(ctx, stored.ID, decision.ID, next); err != nil {
    return err
}
result, err := engine.ResumeGoal(ctx, stored.Query, stored.Variables, rc, next)
```

`RequestReview` and `ReplaceAndClaim` stand for application operations. The host serializes decisions, retires the old approval and stores the new run in one atomic claim before execution. Save both runs for the audit history. The replacement's `Completed` counts only its own commits. Keep the full private run, including `Excluded`, across restarts. Always check errors, unconfirmed steps and final verification. An expired approval still permits inspection only. A later write needs independent authorization.

`PrepareGoalRepair` recomputes the proposal and checks the original run, receipt position, current evidence and selected actions against the reviewed fingerprint. A change requires another review. An ordinary preview fingerprint cannot approve a repair. These are trusted Go APIs. The GraphQL `@goal` query remains read-only. Find the Go examples with `core.LookupGuide("go:repair_goal")`.

### Check crash recovery and planner scaling

`TestGoalCrashBoundaries` kills a child immediately before or immediately after the driver commits each of three steps on two SQLite files. The route returns to its first database for step three. The parent reopens both files, checks receipts and trigger history, tests revoked access, races two connection pools on the last step and verifies that replay adds no effects. Both WAL and rollback journals run. The after-commit case loses the driver's acknowledgement before Core sees it. `TestGoalRevocationBeforeCommit` withdraws access after the receipt and row change and verifies that both roll back. These tests exercise process loss and transaction boundaries. Power loss and restoring databases to mismatched points in time require separate operational safeguards.

```sh
go test -race -count=3 -run '^TestGoal' ./core ./core/gql
go test -count=1 -run '^Test(Solve|Fulfillment|InvalidPlan)' ./core/plan
go test -run '^$' -bench '^Benchmark(GoalTargets|SolveResources)$' -benchmem ./core ./core/plan
```

The benchmarks isolate in-memory planning. Compare `states/op` and `steps/op` alongside timings. The small exhaustive tests independently enumerate reachable states, replay the chosen routes and check cost and step count. `TestGoalSQL` in `tests/revision` exercises interrupted execution, a changed row, a new decision and replay on each supported SQL driver using disposable databases.

### Use the worker

After discovering each target with `query_catalog`, the worker can call `graphql_help(id: "language:directive.goal")` for examples. For a preview it uses the usual `execute_graphql` call with the goal query and variables. When the user requests a change, it can submit the same query with `propose_goal: true`. This example requests approval to ship one order.

```js
await execute_graphql({
  query: 'query @goal { orders(id:$id, want:{status:"shipped"}) }',
  variables: {id: 481},
  propose_goal: true
})
```

The service requires update access, enabled mutations, a writable worker, an artifact store and required write approvals. A proposal holds every step for the owner in one review. The worker cannot approve it. Autonomy rules never apply a goal automatically. A rejected or expired decision starts no steps. The stored result includes the committed prefix and any replacement plan. If execution stops after the claim, the owner can open **Reviews** or the original chat card after the one-minute attempt window. Choose **Resume plan** to check receipts and run the remaining approved steps. Once the approval expires, **Check committed steps** can only reconcile existing commits. The worker cannot resume the plan.

For API clients, read `GET /api/v1/agent/approvals/{id}`. An interrupted goal stays `approved` and exposes `result.resumeAfter`. After that time, the owner can send `{"decision":"resume","hash":"<original approval hash>"}` to `POST /api/v1/agent/approvals/{id}`, or update `gj_approval` with `decision: "resume"` and the same `expected_hash`. If the response is lost, read the original approval again. Never propose a second goal to recover the first.

In the console, check the ordered steps, full row IDs, costs, required values and changes before approving. The review displays each value as a JSON literal, so `"42"` and `42` stay distinct. After a failure, check the confirmed steps and resolve any uncertain commit before proposing a new plan.

### Verify the contract

Run `go test ./core/plan ./core/gql ./core ./agent ./serv -run 'Test(Goal|Guide|Solve|Fulfillment)'` for registered actions, example coverage, permissions, cross-source execution, stale data, rollback and human review. Run `go test ./tests/revision -run '^TestGoalSQL$'` on SQLite or set `GJ_REVISION_DB` and `GJ_REVISION_DSN` for a disposable SQL database. The dialect test creates a temporary fixture table, checks isolation across accounts, interrupts a three-step execution and verifies recovery. Use a disposable database because the test creates and drops the private receipt table as well as the fixture.

## Plan a sequence of actions

Use `github.com/dosco/graphjin/core/v4/plan` when a caller knows the desired state and has a choice of actions. For example, a warehouse can reserve stock cheaply after arranging a slot, or pay more to use a different warehouse. A host can derive the available quantities from authorized Core reads and offer only eligible choices.

```go
result, err := plan.Solve(ctx, plan.Problem{
    Capacity: plan.Facts{"free": 50, "slot": 1, "reserved": 40},
    Initial:  plan.Facts{"free": 50},
    Preserve: plan.Facts{"free": 10},
    Goal:     plan.Facts{"reserved": 40},
    Actions: []plan.Action{
        {Name: "holdSlot", Produce: plan.Facts{"slot": 1}, Cost: 12},
        {Name: "reserveLocal", Require: plan.Facts{"slot": 1},
            Consume: plan.Facts{"free": 40}, Produce: plan.Facts{"reserved": 40}, Cost: 80},
        {Name: "reserveElsewhere", Produce: plan.Facts{"reserved": 40}, Cost: 120},
    },
})
```

Here the cheapest plan is `holdSlot` followed by `reserveLocal` at a total cost of 92. Increasing the slot fee to 41 selects `reserveElsewhere`. A fact is a bounded nonnegative integer. Missing counts start at zero. Each named action can repeat while its requirements, consumption, capacity and preserved minimum allow it. Model a one-time choice by consuming a fact initialized to one. Express all costs in the same integer unit. Ties favor fewer steps and then deterministic discovery order.

Check `err` first. For `plan.Found`, `result.Actions` lists the proposal in order. An empty list means the goal already holds. `plan.Impossible` means the supplied model has no solution. `plan.Limited` means the search hit `MaxStates` (default 10,000) and feasibility remains unknown. Use a context deadline for a time limit.

Core groups facts connected by an action's requirements, consumption or production. Two reservations drawing from the same stock or requiring the same permission stay in the same search. Independent groups run in order of their smallest fact name. A group already meeting every minimum needs no actions. Groups share one state budget. A limit, an impossible group or an overflowing total cost never returns a partial proposal. A tightly connected model can still grow exponentially.

For a single row, reuse the trusted state machine passed to `core.OptionSetStateMachines` and the names and costs of transitions the application allows.

```go
route, err := plan.StateRoute(ctx, engine, machine, 481, "shipped",
    map[string]int{"acceptOrder": 1, "shipOrder": 1})
```

This reads the current state without the data cache and considers visible transitions taking only an ID. Keep the machine definition in sync with registration. The model cannot infer external effects or arbitrary business rules. Both APIs return proposals only. Before any change, recheck permission and the conditions on the actual write. Route reviewed operations through the application's approval path. A sequence of separate action calls has no shared transaction. Verify the goal with a fresh read.

## Atomic change sets

    mutation ResolveBoth @atomic {
      first: tickets(id: $first, require_one: true, update: {state: "closed"}) { id state }
      second: tickets(id: $second, require_one: true, update: {state: "closed"}) { id state }
    }

The roots run in document order. All roots must write to the same source. Use distinct response aliases. A later root observes earlier writes. A mutation error or failed match or revision rolls back the batch. Cache invalidation follows commit. Audits and durable events retain per-root entries in the same transaction.

Add @receipt(key: $key) or .Receipt(key) for one batch receipt. A replay acknowledges the commit and omits the original payload. The batch normally owns its transaction and uses bound variables. To commit other store changes alongside a batch, a verified reserved role can pass a source transaction managed by `RunCacheTransaction` or `RunSQLiteTransaction`. The host supplies the required isolation and rolls back on errors. Database role queries require an already fixed role. Cross-source and remote selections cannot take part in the transaction. Allocate IDs in the application when multiple roots need to share one. Root arguments cannot reference previous response fields.

## Actions, invariants and state transitions

    ship := gql.From("orders").ByID(gql.Param("id")).
        Require(gql.Eq("status", "paid")).
        Update(gql.Values{"status": "shipped"}).
        Returning("id", "status")
    action, err := gql.Action("shipOrder", ship, "id")
    if err != nil {
        return err
    }
    engine, err := core.NewGraphJin(cfg, db, core.OptionSetActions(action))

Call gql.Call with the argument map or send the equivalent GraphQL operation.

    mutation Ship @action { shipOrder(id: $id) }

An action has a fixed return selection under its response name. Supply a non-null value for each declared argument. GraphQL variable defaults must be constants. Registered definitions can contain revision, receipt and atomic directives. Set separate role rules for ordinary writes when an action is meant to be the sole way to change data.

An atomic action can declare core.MutationCheck entries using ordinary GraphQL queries. Build them with gql.ActionCheck(query, rootAlias, after, empty). Select one list root. A limit of one suffices for an existence or absence check. For a postcondition that forbids a result, use After and Empty together and select violating rows. The check runs inside the mutation transaction under the current role. Use database constraints for rules that must include rows the caller cannot see or apply to writers outside GraphJin.

Register a table's state column, initial state and named transitions with core.OptionSetStateMachines. Each transition becomes an action taking an ID. List any additional required scalar columns in `StateTransition.Fields`. For example, a completion transition with `Fields: []string{"finished_at"}` takes `id` and `finished_at` and writes the time with the new state. The state column and primary key cannot be inputs to the patch. It compares the prior state and changes exactly one authorized row. Ordinary updates cannot assign the state column. Both @permissions and @contract omit it from editable fields. Inserts must explicitly provide the initial state. Upsert and undo are rejected for a state-controlled table. The transition actions use guarded matches. Composition with a revision-protected state column or arbitrary side effects requires further support.

Use `Action.ReservedRole` or `StateMachine.ReservedRole` for a private host operation. Core omits it from discovery and requires the named role verified by `OptionSetReservedRoleAuthorizer`. Keep the underlying tables private and authorize the caller in the service before running a private operation. DeepORG embeds public business actions with `serv.OptionSetActions` and state transitions with `serv.OptionSetStateMachines`.

## Live lists, computed fields and temporal reads

query.Live takes a stable, selected unique key per ordered list root. Receive the initial snapshot, then apply row additions, edits, removal keys and current ordering. The Go host owns the stream, cancellation and caller-scoped checkpoint. Local writes wake affected views through cache dependencies even when no response cache is installed. Reconciliation refreshes views periodically to cover external writes and other engine instances. Views can coalesce intermediate updates. Use the existing durable event API when every commit matters.

Configure a numeric SQL projection in `core.Table.Computed`, for example `"{mul: [quantity, unit_price]}"` for the `total` field. Use `where: {total: {gte: $minimum}}` to filter rows in the database. Numeric comparisons and null checks can be combined with the ordinary boolean filters. The compiler checks read access to every input column even when the computed field is absent from the selection. MariaDB and SQL Server support filters on the selected table, including a nested selection with its own `where`. Their related-table filter syntax requires a database-defined column for computations. Grouping, ordering and mutation conditions also require a database-defined column or view.

Use a computed filter when the same rule drives both a list and a displayed value. For example, a billing screen can show only line items worth at least `$minimum` and apply pagination to those matches in the database.

    query BillableLines($minimum: Float!) {
      order_items(where: {total: {gte: $minimum}}, limit: 50) { id total }
    }

Configure `core.Table.Temporal` with `From` and `To` columns. A selector's `as_of` argument applies the half-open interval filter `from <= instant AND (to > instant OR to IS NULL)`. Keep interval values comparable, give stored versions separate keys, and maintain the intervals in the application. Add `as_of` to each selection that needs the same point in time.

For a revision-protected table, run `query Past @history(as_of: $instant) { orders(id: $id) { status } }` to return the latest recorded snapshot at or before the RFC3339 instant. The result data contains the historical projection, and `extensions.history` identifies its revision and audit timestamp. The caller must be able to read the current row and every selected recorded column. The lookup checks the journal's account scope and policy shape. Equal timestamps are resolved by the recorded predecessor chain. An absent or ambiguous snapshot produces an error.

Use the audit timestamp when you know when an event happened and need to check the values GraphJin had recorded by then. For example, a reviewer can look up an order's recorded status at the time a customer inquiry arrived.

The revision journal captures guarded edits and undo. Its coverage starts with the first recorded after-image and follows the source's audit timestamp precision. Reconstruction covers recorded columns on a currently visible row. Reconstructing deleted rows, full historical tables, relationships, or out-of-band writes requires a log that records those changes and the authorization needed to read them.

## Contracts, plans and budgets

Use @contract with a flat query by ID. Read extensions.contract for current permissions and configured revision, history, undo, soft delete, atomic change and event flags. The write still evaluates its own role, filters, policy and storage requirements.

Use `@explain` on an ordinary query or mutation. Read `extensions.plan` for authorized sources, root aliases, tables, cache eligibility and guards. The engine compiles the request without executing its roots. A database role lookup may run. The plan excludes SQL and bound values.

Use `@budget(max_db_calls: 8)` to refuse the ninth database dispatch. The counter is shared by parallel sources and nested operations. It includes role lookups, session statements, generated statements, retries, native driver operations, and transaction begins and commits. Cached reads spend zero calls and suppress background refresh for the budgeted operation. GraphJin can still issue transaction cleanup after reaching the limit. Connections, driver-internal network traffic, and external service calls fall outside the counter. Budgeted multi-statement mutations require a transaction, and a source that already committed keeps its outcome. Managed queries and mutations require their own budget enforcement.

Set an application-side limit with `core.WithDatabaseCallBudget(ctx, maxCalls)`. A GraphQL directive can tighten that limit. `max_roots` still covers registered action roots, and `timeout_ms` sets a deadline. An exhausted call budget returns `DATABASE_CALL_BUDGET_EXCEEDED`.

Use a host-side budget for workloads such as agent tools and public endpoints. A query can have one root and still make many database calls when it joins distinct keys across sources. The call limit bounds that work alongside the deadline. Hosts with managed handlers can use `WithPhysicalDatabaseCallBudget` to cap Core database calls while retaining each handler's own limits. An explicit directive still requires a budget for the whole operation.

## Recovery across sources

    mutation Close @recover(key: $key, coordinator: "east") {
      a: orders(id: $left, require_one: true, update: {status: "closed"})
        @database(name: "east") { id }
      b: orders(id: $right, require_one: true, update: {status: "closed"})
        @database(name: "west") { id }
    }

Provision mutation receipt storage on every write source and on the named coordinator. GraphJin records a manifest binding the key to the immutable request and resolved routes. Each root commits with a distinct durable receipt. Inspect extensions.changeSetWrites on success or error. A root marked applied with replay true was committed on an earlier attempt. A root marked not_run was undispatched or failed a precondition. An unknown root may have an ambiguous outcome. Submit the identical document, inputs, identity, scope, namespace, key and coordinator to resume. Receipt replays omit original row data. Preserve the manifest and receipts for the retry window and keep source mappings stable.

A failed precondition on an ordinary recoverable change set may require a change in the underlying data before the root can proceed. Different requests using the same key conflict, and sources commit independently.

To compensate automatically, register a `gql.CompensatingAction` with a recoverable forward document and one compensating mutation per forward root alias. Each inverse uses the action's inputs and runs on the source of the corresponding forward write. Protect it with a revision check or a `require` predicate and an exactly-one match. For example, release a reservation only if the order is still in the reserved state.

```go
stock := gql.From("orders").Database("east").ByID(gql.Param("orderID"))
billing := gql.From("orders").Database("west").ByID(gql.Param("orderID"))
forward := gql.Roots(
    stock.As("reserve").Require(gql.Eq("status", "open")).
        Update(gql.Values{"status": "reserved"}).Returning("id"),
    billing.As("confirm").Require(gql.Eq("status", "approved")).
        Update(gql.Values{"status": "confirmed"}).Returning("id"),
).Recoverable("east", gql.Param("key"))

action, err := gql.CompensatingAction("confirmOrder", forward, map[string]gql.Query{
    "reserve": stock.Require(gql.Eq("status", "reserved")).
        Update(gql.Values{"status": "open"}).Returning("id"),
    "confirm": billing.Require(gql.Eq("status", "confirmed")).
        Update(gql.Values{"status": "approved"}).Returning("id"),
}, "orderID", "key")
```

Register `action` with `core.OptionSetActions` and invoke `mutation @action { confirmOrder(orderID: $orderID, key: $key) }`. Reuse the key and inputs when retrying.

After a match or revision precondition rejects a forward step, GraphJin rolls back that step to a savepoint and records the rejection with its receipt. It then runs compensation for the earlier committed steps in reverse order. Every compensation commits with a separate receipt. Resend the same action and key after interruption to resume from the recorded decision. The action continues to report the original precondition error, and `extensions.changeSetWrites` reports the compensation outcome for each earlier step. Ambiguous commits and driver failures remain eligible for ordinary recovery. Compensation waits for a durable rejection and stops if an inverse's own authorization or guard fails.

## Database guarantees

- SQLite, PostgreSQL, MySQL, MariaDB, SQL Server and Oracle support atomic batches and recovery with the required storage. MySQL and MariaDB require InnoDB. Action checks use serializable transactions on these drivers. Oracle locks base tables in the check.
- Automatic compensation uses savepoints on SQLite, PostgreSQL, MySQL, MariaDB, SQL Server and Oracle. It uses the same receipt tables as cross-source recovery.
- MongoDB batches and recovery require a replica set or sharded deployment. Use transactional receipt storage. BigQuery, Snowflake and legacy SQL Redshift support guarded and revision roots in batches. Ordinary warehouse plans can use scratch DDL that prevents transaction composition. Multi-row action checks use the six transactional SQL drivers above.
- Cassandra and ClickHouse reject atomic batches and durable recovery. Cassandra transitions require a complete key and supported scalar guards. ClickHouse lacks the general atomic match-count operation for transitions. Cassandra cannot express the general OR predicate for open-ended validity intervals.
- Audit-time reconstruction on MongoDB, Cassandra and ClickHouse projects the configured history columns. Supply the primary key as a lookup argument. SQL history also stores the key columns and can return them in the projection.
- The reusable SQL projection compiler currently excludes Cassandra, ClickHouse and MongoDB. Native Redshift and Databricks are read-only. BigQuery, Snowflake and legacy SQL Redshift tests use strict simulators. Live warehouse concurrency and service limits need separate qualification.

Run the [driver matrix](../scripts/test-data-stress.sh) for twelve mutation drivers, all 66 pairs and memory and Redis. Set `GJ_STRESS_QUICK=1` to shorten the workload. The full run verifies audit reconstruction in the driver contracts, computed filters on supported sources, database budgets for every pair, and compensation and receipt replay for pairs of savepoint-capable sources. It also checks atomic rollback, recovery, contracts, plans, named actions, live reads, concurrent writes, and dynamic-worker cache bypass.

See the [core data feature guide](DATA_FEATURES.md) for storage and permissions and the [Go embedding guide](../docs/GO.md) for document building and bound parameters.
