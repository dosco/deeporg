# Standing objectives and opportunity discovery

For a one-time question about several goals, shared capacity or conflicting limits, see [joint planning and feasibility](FEASIBILITY.md).

A team may know the outcome it wants long before it knows which record to change. A scheduled objective checks that outcome, finds allowed actions and compares their effects. DeepORG sends the owner a proposal when one action satisfies all the limits. **Only the owner can approve a correction.** Running the check never commits a business data change.

For example, an inspection team has 70 panels queued and 10 minutes already assigned. It wants fewer than 45 panels queued and no more than 90 minutes assigned. Moving the biggest lot looks attractive until you check the second limit.

| Simulated decision | Queued panels | Inspection minutes | Result |
| --- | ---: | ---: | --- |
| Leave the queue alone | 70 | 10 | Misses the queue target |
| Send lot 1 to inspection | 28 | 120 | Exceeds capacity |
| Send lot 2 to inspection | 42 | 80 | Meets both limits |

The person supplies the limits. Core finds the two lots, tries each permitted action in isolation and recommends lot 2. If both lots would exceed capacity, the owner sees the missed target with no proposal. For a fixed list of alternatives, use a [one-time scenario comparison](SCENARIOS.md). For a notification alone, use a regular [metric watch](METRIC-OUTCOMES.md).

## Ask in a private conversation

Use the names of your saved metrics, the units, the schedule and the limits. Choose when you want the agent to suggest a change.

> Every 15 minutes in UTC, check my saved metrics. Minimize queued panels. Keep queued panels below 45 and inspection time at most 90 minutes. Only if a limit is missed, send a proposed correction to my Inbox for approval.

> Every 15 minutes in UTC, look for opportunities to minimize queued panels. Keep queued panels at most 75 and inspection time at most 90 minutes. Send improvements for my approval even when both limits are met.

In the second request, 70 panels is already acceptable. The same simulation still finds a way to get to 42. With the first request's timing rule and a limit of 75, the check would finish without simulating any moves.

Other teams can use the same mechanism with different definitions and registered actions.

| Team | Example request |
| --- | --- |
| Study report review | Every hour in UTC maximize assigned pages. If we miss 20 assigned pages or exceed 120 review minutes, suggest a reassignment for my approval. |
| Coffee roasting | At 06:00 UTC daily, maximize morning load while keeping morning load and afternoon load at or above 10,000 grams each. Propose a better shift allocation even when both limits hold. |
| Accounting | Every 30 minutes in UTC, minimize matched balance without going below zero cents. Keep at least two matched entries. If either limit fails, propose a match for me to review. |

The lead can set up one objective in a private interactive turn with approvals required. The setup worker receives only the matching saved names from the request and a guide. It can insert a new watch and cannot replace an existing one or execute a correction. Use unique, active metric names. If names are ambiguous, resolve the definitions first. Review the saved cadence, limits and mode. Setup stays on the lead's local worker even when other questions can run on remote workers. A resumed turn checks the same metric revisions before reusing the setup result. The lead and worker interpret the request. **The scheduler, discovery, simulations, ranking and final checks run without a model.**

## Prepare the source

1. Use a writable SQL base table with one primary key. Check that updates, triggers, functions and cascades can safely run and roll back. Exclude external calls, nontransactional writes and irreversible effects. Only after this review, explicitly mark the primary table `scenario_safe`. In a Go configuration add `core.Table{Name: "pcb_lots", Source: "app", ScenarioSafe: true}` to the existing table list.
2. Configure a [registered action or state transition](GOAL-PLANNING.md). For the example, add this action in Goal planning or use the equivalent settings fragment below. The guard requires a queued lot. The assignment is fixed by the operator.
3. Enable schedules, owner approvals and the relevant data permissions. The owner needs current access to the saved metrics, the source, the rows, the guard fields and the authorized update. Use the existing goal execution receipt storage for the source. MySQL and MariaDB require transactional InnoDB tables.
4. Save the [metric definitions](METRIC-OUTCOMES.md#pick-the-exact-definition) on the same source. Set the column units in the installation’s operating settings before saving the metrics. Use integer limits in those stored units. A generic numeric definition cannot establish a conversion between kilograms and grams. The example uses `queued panels` defined as `sum panels on pcb_lots where station = queue` and `inspection time` defined as `sum machine_minutes on pcb_lots where station = inspect`.

```yaml
goal_planning:
  actions:
    - name: sendToInspection
      source: app
      table: pcb_lots
      require: {station: queue}
      set: {station: inspect}
```

## Create the watch directly

Run this mutation on the authorized DeepORG account API. The same example is available to agents in the Core guide `go:objectives`. A successful insert probes the objective and returns the initial reading. The first scheduled check can create a proposal even if the limit was already missed at setup.

```graphql
mutation {
  gj_watch(insert: {
    name: "inspection_target"
    schedule: {cron: "*/15 * * * *", timezone: "UTC"}
    metric: {
      metric_name: "queued panels", op: "lte", threshold: "44"
      objective: {
        when: "on_drift"
        prefer: "min"
        constraints: [
          {metric_name: "inspection time", op: "lte", threshold: "90"}
        ]
      }
    }
    delivery_json: {kind: "inbox"}
  }) {
    id status enabled metric_state next_fire_at
  }
}
```

* `when` selects `on_drift` for a missed bound or `even_when_healthy` for an explicit search for further gains. `prefer` ranks feasible choices by the primary total, using `min` or `max`.
* `gte` and `lte` are inclusive. For whole panels, below 45 means at most 44. Use quoted base-10 integers to preserve exact values. Omit `constraints` when the primary bound is sufficient. Add up to three other bounds.
* Each measure takes a unique visible `metric_name` or an active `metric_id`. Setup pins each revision. Replacing a definition requires an explicit watch edit. The watch cannot silently follow a new meaning.
* Optionally add `actions: ["sendToInspection"]` inside `objective` to narrow the search. Omitting it considers all eligible registered actions on the primary table. An action name grants no permission.
* Use a durable private Inbox schedule. Leave out query text, variables, scripts, digest delivery, enrichment, tasks and workflow actions. To stop checks, pause or delete the watch. The ordinary watch edit and revision checks apply.

For the equivalent fluent insert use `gql.From("gj_watch").Insert(gql.Values{...}).Returning("id", "status", "enabled", "metric_state", "next_fire_at").Run(ctx, engine)` with the same input fields. [TestObjectiveWatchAPI](../serv/objective_safety_test.go) runs both forms through the managed API.

## Read the result and decide

Read `gj_watch.metric_state.objective` for the most recent status, trial count, rejected count and any `approval_id`. The watch event in `gj_watch_event.data_json` records the observed metrics and, for a proposal, the projected totals. The Inbox summary explains what would change. Read the linked `gj_approval` for the **current decision status**. A historical event only establishes that the proposal existed.

| Status | Meaning |
| --- | --- |
| `healthy` | All limits hold. The check either stopped there or found no strictly better choice. |
| `opportunity` | All limits hold and a feasible action improves the primary total. |
| `drift` | At least one limit failed. A proposal exists only if a single action restores every bound. |
| `limited` | The search exceeded a candidate limit. No partial winner is offered. |
| `unavailable` | The service could not verify the check. Inspect access, metric revisions, source health and action configuration. An old linked decision cannot execute on this reading. |

A successful check saves the reading, event and pending decision together when a proposal is due. Unchanged evidence produces no repeated request, including after rejection or expiry. Edit the watch to request a fresh review of the same conditions. A return to healthy after drift is recorded. Transient failures preserve the prior decision reference to prevent duplicate requests.

Use the normal owner review in Inbox. On approval the service rechecks the active watch, its revision, the linked decision and current access. Core repeats the comparison in the goal transaction, including the alternatives that lost. A changed winner, changed evidence, superseded proposal or paused watch stops the old decision. There is no automatic repair or fallback write. Check later readings for the observed outcome. A projection describes the database snapshot and cannot guarantee future demand or real-world effects.

## Embed discovery in Go

Call Core directly for a single check. Supply the caller's authorized context and the same registered actions and table configuration. The first measure sets the direction and primary table. Build each current `@outcome` with the fluent API or a raw document.

```go
queue, vars, err := gql.Outcome(gql.From("pcb_lots").Database("app").
    Where(gql.Eq("station", "queue")).Select("sum_panels")).AtMost(44).Build()
if err != nil {
    return err
}
objective := core.Objective{
    Source: "app", Improve: true,
    Measures: []core.ScenarioMeasure{
        {Name: "queued", Prefer: "min", Outcome: core.ReviewQuery{
            Query: queue.String(), Variables: vars,
        }},
        {Name: "minutes", Outcome: core.ReviewQuery{
            Query: `query @outcome(at_most:90) {
                pcb_lots(where:{station:{eq:"inspect"}}) @database(name:"app") {
                    sum_machine_minutes
                }
            }`,
        }},
    },
}
report, err := engine.DiscoverOpportunities(ctx, objective)
if err != nil {
    return err
}
// Use report.Status and report.Current even when report.Recommendation is nil.
// If present, report.Recommendation has Step and Projected.
```

The host owns the schedule and approval. To implement reviewed execution, pin the instruction and the report fingerprint in `GoalPolicy.ReviewKey`, narrow `AllowedActions` to the chosen action and verify the one-step plan with `Opportunity.Matches`. In `WithGoalStepCheck`, revalidate the standing instruction and call `VerifyOpportunityTx` with the original comparison scope and supplied database transaction. Keep the full candidate set for that check. See the [service implementation](../serv/objective_approval.go).

### Search limits

Core uses one authorized snapshot on one SQL source. It checks the full visible primary table, including rows outside the aggregate that an action could move into it. The search admits up to 64 visible primary rows and 32 applicable row/action pairs. Each current outcome is subject to the 1,000-row reconciliation limit. A 1,024 database-call budget and any tighter caller limits also apply. A failed read or trial aborts the comparison.

Only single, local, fixed updates are eligible. Core checks guards and permissions, runs each trial under a savepoint, verifies the effect, recomputes all measures and rolls the trial back. Of the choices meeting every bound, the best primary total wins. Ties favor doing nothing if already healthy, then lower action cost, action name and canonical row key. This search does not compose multiple steps, coordinate sources, invoke connectors or optimize over unseen records.

## Reproduce the checks

```sh
go test -count=1 -run 'Objective|TestOutcomeSQL|WorkerGuideDomains' ./core/gql ./agent ./serv ./tests/revision
go test -race -count=2 -run '^TestObjective' ./core/gql ./agent ./serv
```

For the opt-in live lead and worker evaluation, configure `OPENAI_API_KEY` and run the following from the repo root.

```sh
GJ_SCENARIO_LEAD_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
go test -v -count=1 -timeout=20m -run '^TestLiveObjectiveLead$' ./serv
```

The five live cases use ordinary questions with saved metric names across four domains, including one explicit request for improvements while healthy. Each checks the actual saved bounds and cadence, runs a scheduled check, verifies the proposed record and checks for duplicate requests and unintended writes. Separate deterministic tests exercise approval, rejection, changed evidence, concurrent schedulers and rollback.
