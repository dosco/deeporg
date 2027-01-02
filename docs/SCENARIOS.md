# Scenarios, decision history and optimization

For one specific edit or a past difference between two recorded instants, see [impact analysis and historical explanations](METRIC-ANALYSIS.md).

For automatic discovery of combinations across registered actions and explanations of conflicting limits, see [joint planning and feasibility](FEASIBILITY.md).

Use a scenario when an operator needs to choose between several changes. Each option runs against the same starting data. Core measures the results, checks limits and ranks the feasible choices. No model participates in that calculation. The worker can assemble options from an investigation and explain the comparison. A person decides whether to apply the proposed option.

For an integration that needs the actual record identifier, call `report, key, err := engine.CompareScenariosWithWinner(ctx, targets, plan)`. Build `targets` with the table's primary key columns. Core returns those key columns as a map from the authorized pre-update row in the same snapshot. A human-readable option name can differ from the record ID. A baseline, no eligible choice, multiple winning rows, an incomplete search or an error returns a nil key. The ordinary `CompareScenarios` report and approval receipts stay unchanged.

For recurring checks with no list of candidate changes, use [standing objectives](OBJECTIVES.md). Core finds eligible registered actions, measures each one and asks the owner to review a correction or an improvement.

## A worked decision

Suppose a team is correcting a subscription balance. The overdue subscription has 520,000 cents outstanding. Active subscriptions contribute another 1,460,000 cents. The team wants overdue revenue at or below 300,000 cents while retaining at least 1,700,000 cents of total revenue. Assume the two candidate amounts have independent supporting evidence.

| Option | Overdue | Total | Result |
| --- | ---: | ---: | --- |
| No change | 520,000 | 1,980,000 | Overdue exceeds the target by 220,000 |
| Partial credit | 290,000 | 1,750,000 | Both limits pass |
| Full credit | 100,000 | 1,560,000 | Revenue misses the floor by 140,000 |

Ranking only by overdue amount would favor the full credit. Core checks the revenue floor first and recommends the partial credit. This comparison predicts the database totals immediately after the edit. It cannot verify that a credit was earned, that a payment arrived or that a later change was caused by this decision. Keep required business rules in the source, role policy or a registered action. Use [goal planning](GOAL-PLANNING.md) when only a registered action may change a state.

## Ask the lead

In a private web conversation, ask for a choice and give the limits that matter.

> Which queued PCB lot should go into inspection next to leave as few panels waiting as possible? We need at most 45 panels left and can spend at most 90 machine minutes in inspection overall. Compare with doing nothing. Leave the schedule unchanged.

On the example data, lot 1 would reduce the queue further but take inspection time to 120 minutes. Lot 2 leaves 42 panels waiting and brings inspection time to 80 minutes. Counting the minutes of the remaining queue would give the wrong answer.

[Configure the worker](#configure-a-worker) and save the definitions the question depends on. For this example they measure panels at the queue station and machine minutes at the inspection station. The user supplies neither candidate rows nor metric IDs. The database needs real definitions for terms such as “morning” and “afternoon” when the records store only numeric shift codes.

1. The lead uses its internal `compare` mode. A read-only worker looks up the actual records, their keys, current assignments and quantities. The lead can also direct a comparison to an investigation it [kept open](THREAD-TASKS.md#following-up-with-a-specialist).
2. The service matches the investigated tables to visible, active personal, team and organization measures. It passes short references and formulas for this comparison. Only the service knows how those references map to saved revisions. The answer can use the source aggregate to interpret a generic numeric unit and the winning record key to identify the original row. The worker interprets the question and builds the alternatives. Missing or conflicting definitions require clarification.
3. Core checks each target against the addressed investigation, including its source, schema, exact key and observed values. The worker sends every alternative together as variable bindings on one filtered update template. Changing a literal in that template requires a new comparison. In this private preview, the service converts spaces in option names to underscores. Core rejects invalid or duplicate names, including names that collide after conversion. Core runs the rollback trials against the same starting snapshot. If the worker splits the options across requests, the service requires a new comparison covering them together. An incomplete search or a failed correction cannot supply a recommendation. It checks every bound and ranks the eligible options. The lead uses the returned comparison to answer. Earlier estimates cannot replace a missing comparison.

The interactive path requires an owner chat, enabled metrics, mandatory write approval, permitted updates and an explicitly safe table. It excludes shared conversations, unattended runs, task context, access history and selected documents. It considers at most 16 matching definitions, excluding measures with a variable currency column. A comparison creates no approval or monitoring schedule. Ask separately to propose a change. Proposals and recovery still require human review. Core itself uses no language model.

For a one-time comparison, keep the full list of candidates through the investigation. Even an entry that looks likely to overdraw the balance belongs in the trial if it matches the starting group. If a summary contains only a preliminary winner, the worker can see the largest row count from the addressed investigation and read the candidates again. This count can include several states. Only the original evidence can prove the targets. The worker should ask to narrow an incomplete list. A complete Core report covers the supplied alternatives. It cannot establish that the worker found every relevant record.

Distinguish a requirement from a preference. “Get the matched balance as close to zero as possible without going negative” sets a floor of zero (`gte`) and ranks eligible balances from smallest to largest (`min`). “Maximize output up to 75” uses `lte` and `max`. A negative balance fails the first request even if it is numerically smaller.

The private comparison worker receives the stored filter values and types for authorized definitions on the investigated tables. If a report group is stored as `team`, use that code even when the user calls it “the review team”. Ask when the destination is ambiguous. Only send actual alternatives. Core includes doing nothing in every comparison.

## Ask the worker

Assume the account has saved definitions of overdue balance and revenue and the investigation has verified the available credits. Try asking the worker in ordinary language.

> Would a partial credit keep revenue above our minimum? Compare it with the full credit and leaving things alone. Show both totals. Do not submit anything.

> Which credit did we choose on my approval, why did the owner sign off and did it work? Show the actual figures and the shortfall.

> Is that recovery still pending, or has someone already decided? Include its approval ID.

Supply the record or approval ID when it is missing from the conversation. If a business rule, limit or amount is ambiguous, clarify it before requesting a proposal. For a read-only question the comparison leaves the rows untouched.

The worker can search `graphql_help` for the question, then fetch the matching `go:scenarios` guide. The on-demand `decision_history` skill appears only for callers with the `gj_approval` read view. It points to the current `help:gj_approval` catalog card. Reading the original history establishes that a recovery was proposed. Reading the linked ID separately establishes its current status. Missing evidence stays unknown. Neither the guide nor the skill authorizes reads or decisions.

### Passing exact metric revisions to the worker

An integration that already has authorized saved definitions can include each identifier as `saved metric revision <ID>` or `metric_id: <ID>` beside the corresponding bound in the worker request. The worker exposes up to eight explicitly labelled 32-digit hexadecimal IDs from that instruction in order as `inputs.context._graphjin_metric_ids`. The worker can use the array values directly for `expect.metric_id` and `expect.scenarios.constraints[i].metric_id`. Repeated labels retain their positions. Extra references beyond the bound disable this convenience for the request.

The service still checks each exact active revision and the caller's grants. A failed comparison can point out a field whose identifier differs from the supplied ones. It never guesses a replacement, drops a limit or resubmits the change. Unlabelled IDs and other formats keep the existing literal path. Applications embedding Core directly supply the plan and measurement definitions themselves.

## Configure a worker

Use an interactive, signed-in account with write proposals and owner approvals enabled. The caller needs current read and update access to the target, the relevant columns, and the saved metrics. Declare the table in the existing Core configuration only after checking its SQL behavior. For a Go configuration the table entry looks like this.

```go
core.Table{Name: "subscriptions", Source: "app", ScenarioSafe: true}
```

The serialized field is `scenario_safe`. An operator must verify that the update, triggers, functions and any cascading operations are transactional and safe to repeat under rollback. Never opt in a table that sends a message, calls a provider, advances a nontransactional sequence or modifies a nontransactional table during a trial. Keep time, exchange rates and other changing inputs fixed. Use a single currency or other consistent unit per metric.

For owner approvals, provision the source receipt table using `core.MutationReceiptDDL(kind)` through the application's normal migration process. Reload discovery after adding storage. The comparison alone does not require receipt storage. The service refuses to propose or execute a scenario without it.

| Source | Compare | Service approval with a receipt |
| --- | --- | --- |
| SQLite, PostgreSQL | Yes | Yes |
| MySQL and MariaDB | InnoDB | InnoDB |
| SQL Server | Yes | Unavailable for reviewed receipts |
| Other sources, managed roots, connectors | Unavailable | Unavailable |

## Compare with the worker

Use the [saved metric workflow](METRIC-OUTCOMES.md) to obtain the active revisions for `sum mrr_cents on subscriptions where status = past_due` and `sum mrr_cents on subscriptions`. Pass the revision IDs to the worker if they are absent from its authorized context. A name or an example ID is insufficient. For an investigated change, first read the primary key and every changed field for all candidate rows. The worker checks that evidence inside the snapshot.

An example instruction is “Compare the two supported credits on subscription 2. Keep overdue revenue under or equal to 300,000 cents and total revenue at or above 1,700,000. Show what happens if we leave it alone. Do not submit a change yet.”

The worker can fetch both ready-to-use argument examples with `graphql_help({id:"go:scenarios"})`. That guide covers single options and combinations. Saved metric revision IDs belong in `expect`. They are separate from catalog IDs. List each metric once, with only additional limits in `constraints`. Core already includes the no-change baseline.

The internal worker sends the following arguments to `execute_graphql`. Substitute the two actual revision IDs. The public MCP entry remains `ask_graphjin_agent`. The longer reference is available through `query_catalog({id:"help:data_operations"})`.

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

With `select` absent, the worker gets `scenarios`, `executed:false` and `approval_created:false`. If it tries to finish on that comparison, the worker runtime gives it one chance to check whether the original request also asked for submission. The reminder never submits a choice or repeats a write. The top-level variables supply a valid binding for preflight. Each trial uses its own complete variables. Sending only the mutation to a normal GraphQL execution endpoint can perform a write.

For an explicit request to submit the partial credit, repeat the entire comparison with the same constraints, adding `"select":"partial"` and `"rationale":"Both limits pass and this matches the verified credit"` inside `expect.scenarios`. The top-level variables must exactly match the selected option. The service recomputes the comparison and presents a new pending approval. Changing the choice requires a fresh proposal. The worker cannot supply an owner decision or use an autonomy rule to bypass review.

## Use Core directly

For exact contributions to each measured option, [explain the scenarios](PLAN-EVIDENCE.md#embed-in-go) with `ExplainScenarios` and check the arithmetic. For the effect of a proposed edit on *other possible plans*, use `ProjectObjectives`.

The application owns the SQL connection, identity, policy, lifetime and single-use claim. Core owns the isolated trials, exact arithmetic and review digest. Here is the raw form for the same example. It assumes an initialized `engine` and authorized `ctx`.

```go
doc, err := core.ParseDocument(`mutation { subscriptions(where:{id:{eq:$id}}, update:{mrr_cents:$amount}) {id status mrr_cents} }`)
if err != nil { return err }
targets, err := gql.ScenarioTargets(doc, "app", "", []string{"id"}, []string{"id","status","mrr_cents"})
if err != nil { return err }
plan := core.ScenarioPlan{
    Mutation: doc.String(), RequireSafeTable: true,
    Options: []core.ScenarioOption{
        {Name:"partial", Variables:json.RawMessage(`{"id":2,"amount":290000}`)},
        {Name:"full", Variables:json.RawMessage(`{"id":2,"amount":100000}`)},
    },
    Measures: []core.ScenarioMeasure{
        {Name:"overdue", Prefer:"min", Outcome:core.ReviewQuery{
            Query:`query @outcome(at_most:300000) { subscriptions(where:{status:{eq:"past_due"}}) {sum_mrr_cents} }`,
        }},
        {Name:"total", Outcome:core.ReviewQuery{
            Query:`query @outcome(at_least:1700000) { subscriptions {sum_mrr_cents} }`,
        }},
    },
    Search: &core.ScenarioSearch{RequireBest:true},
}
comparison, err := engine.CompareScenarios(ctx, targets, plan)
if err != nil { return err }
fmt.Println(comparison.Best, comparison.Complete) // partial true
```

The fluent form can replace the parsed document and the two variable objects. Keep the full bindings returned by `Build`. They include values generated by the builder for literal arguments.

```go
q := gql.From("subscriptions")
update := q.Where(gql.Eq("id", gql.Param("id"))).
    Update(gql.Values{"mrr_cents": gql.Param("amount")}).Returning("id","status","mrr_cents")
doc, partial, err := update.Build(gql.Vars{"id":2,"amount":290000})
if err != nil { return err }
_, full, err := update.Build(gql.Vars{"id":2,"amount":100000})
if err != nil { return err }
measure, vars, err := gql.Outcome(q.Where(gql.Eq("status","past_due")).Select("sum_mrr_cents")).AtMost(300000).Build()
if err != nil { return err }
plan.Mutation = doc.String()
plan.Options[0].Variables, plan.Options[1].Variables = partial, full
plan.Measures[0].Outcome = core.ReviewQuery{Query:measure.String(), Variables:vars}
targets, err = gql.ScenarioTargets(doc,"app","",[]string{"id"},[]string{"id","status","mrr_cents"})
if err != nil { return err }
comparison, err = engine.CompareScenarios(ctx, targets, plan)
```

### Bind a review and confirm it once

1. Derive the count and target projection from the exact mutation. Include all primary keys, changed columns and evidence the decision relies on. Supply a side-effect-free `CheckTarget` to enforce additional in-memory evidence before every trial if needed.
2. For a selected option, set `targets.Variables` to its full bindings. Use `review := targets.WithScenarios(plan, choice, &report)` with `engine.PreviewRowsTx` on a new serializable transaction. The callback must run the exact selected mutation on that same transaction. Core rolls back the preview. Only a successful return publishes the report and digest.
3. Privately persist the original plan, bindings, selection, report, digest, scope, expiration and rationale. Never accept a comparison or stored digest supplied by an untrusted client. An empty digest grants nothing.
4. At confirmation, reauthorize the owner and atomically claim the pending decision. Rebuild the review from trusted inputs. Call `engine.GraphQLWithReviewedReceipt(ctx, key, plan.Mutation, targets.Variables, rc, review, digest)` with the same identity and namespace. Core compares every tested target and every measure's keyed contributions, including losing trials. It checks the selected result again after the real update. Any mismatch aborts the transaction.
5. Store the receipt with the outcome. After an interrupted response, use `InspectReviewedMutationReceipt` with the original request, source and digest. A replay confirms a commit and omits the original payload. Missing proof leaves the commit unconfirmed. Never retry an external effect.

## Read a decision

In an authorized session the worker can inspect `query_catalog({id:"help:gj_approval"})` for the owner-only history query. The catalog describes the fields. The worker must query the current record to answer a question about a particular decision. A missing history proves nothing about the decision.

The Inbox and chat approval cards present the original comparison and an optional owner note. In the REST API send `{"decision":"approve","hash":"REVIEW_HASH","decision_reason":"Verified against the credit memo"}` to `POST /api/v1/agent/approvals/ID`. The reason is optional, up to 512 UTF-8 bytes, and also supported on rejection. Read `GET /api/v1/agent/approvals/ID` to refresh the decision. A current owner can also query

```graphql
query { gj_approval(where:{id:{eq:$id}}) { id status decision_history } }
```

The JSON history contains the original comparison, selection, proposal rationale, timestamped events and a follow-up due time when available. Private inputs for other options stay in the installation store. The service checks the owner, account, data scope and active definitions again. A stale revision or lost access can make history unavailable. The presentation is a view over the approval record. It follows that record's retention policy.

`ScenarioReport.History` takes trusted `core.DecisionEvidence`. A proposal can expire or be rejected. An approval can fail or remain unconfirmed. Only a receipt supports a committed event. By default the service measures the primary target once after commit. The other constraints cover the immediate projected state. Opt into [monitoring](#monitor-every-limit-and-propose-recovery) to check them again. If 290,000 was projected and the later amount is 310,000, the recorded difference is +20,000 and the target was missed by 10,000. An unavailable reading is an error, never a zero.

## Monitor every limit and propose recovery

“Use a two-hour follow-up window” sets `expect.within_hours` to 2. Omit `expect.scenarios.monitor` for this request. The service checks the primary target once. “Check both limits in two hours” asks for one observation of all limits, so include `"monitor":{"checks":1}`. Ask separately for recovery proposals to enable `recover`.

A credit can meet both limits when approved. A separate cancellation tomorrow might leave the overdue balance under its ceiling while total revenue falls below the agreed floor. The original decision should still say what the owner approved. The follow-up should show which limit failed and what can be done with today's data.

For the [worker example](#compare-with-the-worker), suppose finance also verified that subscription 1 may be restored to 1,460,000 cents if its recorded value changes. Read both rows first. Supply only alternatives that the owner may legitimately consider. The worker can take this instruction together with the two saved metric revision IDs.

> Compare the partial and full credits on subscription 2 and the verified correction on subscription 1. Submit the eligible partial credit for my review. Check both limits every two hours for three checks after it commits. If either fails, prepare a new recovery proposal for me to approve. Do not execute it.

The internal worker request for the approval is below. For comparison alone remove `select` and `rationale`. No schedule starts from a comparison, a pending proposal or a rejection.

```json
{
  "query":"mutation { subscriptions(where:{id:{eq:$id}}, update:{mrr_cents:$amount}) {id status mrr_cents} }",
  "variables":{"id":2,"amount":290000},
  "expect":{
    "metric_id":"OVERDUE_REVISION","op":"lte","value":"300000","within_hours":2,
    "scenarios":{
      "monitor":{"checks":3,"recover":true},
      "prefer":"min","search":{"require_best":true},
      "options":[
        {"name":"partial","variables":{"id":2,"amount":290000}},
        {"name":"full","variables":{"id":2,"amount":100000}},
        {"name":"restore","variables":{"id":1,"amount":1460000}}
      ],
      "constraints":[{"metric_id":"REVENUE_REVISION","op":"gte","value":"1700000"}],
      "select":"partial","rationale":"Retain the agreed revenue floor."
    }
  }
}
```

* `monitor.checks` is the total number of observations, including the first. Use 1 to check every bound once, or up to 32 for repeated checks. Set `expect.within_hours` to the interval. The minimum interval is one minute. The planned duration cannot exceed 720 hours. The host uses its existing outcome checker. Delayed jobs observe the current state once and set the next due time from that observation. They cannot reconstruct missed samples.
* `recover` defaults to false. Enable it explicitly to ask for a fresh proposal on the first miss. All monitored limits must hold in the same uncached snapshot. Each hit schedules the next observation until the count is exhausted. A miss or unreadable snapshot ends this series. No observation proves what happened between checks.
* A miss triggers a new comparison using the original filtered update, alternatives, constraints and ranking. This may include combinations. No new parameters or external effects are invented. Trials use the same table safety checks and roll back. If all limits hold again when recovery starts, Core skips trials and returns `restored`. An incomplete search, missing access or no feasible option yields no proposal.
* The new proposal and terminal observation are stored together. The owner must review a new ID, hash, selection and comparison. Autonomy rules cannot approve it. Reject it or let it expire to end the process. Approval checks current permissions, active metric revisions, all options and the row proof again. A stale proposal cannot apply. A committed recovery gets its own receipt and the same monitoring settings. Each subsequent change needs a new human decision.
* The worker can read the original and linked `gj_approval` records under current owner permissions. It cannot decide them. The approval guide explains the query. Only the authorized read can establish the status of a record. If the worker stops after reading just the exact guide, the runtime reminds it once to use the supplied ID for a requested lookup. The original decision keeps `recovery_status: proposed` even after rejection or expiry. A worker that stops on this record gets one reminder to follow the link when asked for current status. If a script reads a missing property and sends an undefined identifier, the worker retains the original evidence and receives a correction before any lookup. Without verification the reply should say the current status is unknown. After two linked reads, the reply can retain the original event kinds alongside the verified status. The runtime does not copy the owner’s notes or the receipt into that summary. No model runs in the background to check or rank these scenarios. No additional public MCP tool is required.

### Read the evidence

If subscription 1 falls to 1,360,000 after the first hit, the second check should show the following results in `decision_history.events[].measures`. All amounts are cents. The difference is actual minus projected. The gap is the distance beyond a bound.

| Measure | Projected | Actual | Difference | Bound | Gap |
| --- | ---: | ---: | ---: | --- | ---: |
| Overdue | 290,000 | 290,000 | 0 | At most 300,000 | 0 |
| Total revenue | 1,750,000 | 1,650,000 | −100,000 | At least 1,700,000 | 50,000 |

The check is a `miss` even though overdue met its target. An `error` supplies no readings. If access or the saved definition changed, the entire history can be unavailable. A future reading never rewrites the original comparison or proves causality.

| `recovery_status` on the parent | Meaning |
| --- | --- |
| Absent | No recovery was requested or no miss occurred. |
| `proposed` | A new approval was created. Read its current status using `recovery_approval`. The child links back with `recovery_of`. |
| `restored` | A fresh comparison found every limit already holds. |
| `infeasible` | No reviewed option passed every limit. |
| `incomplete` | The search budget prevented a complete ranking. |
| `unavailable` | The new comparison or proposal could not be verified. |

### Embed the check in Go

Both [raw and fluent](#use-core-directly) mutations use the same `RowReview` and `ScenarioPlan`. The caller retains the original authorized plan, approved projection, selection and receipt. Pass the original unwrapped targets, before `WithScenarios`. Revalidate the same identity, scope and saved metric definitions before each invocation. Require `ScenarioSafe` in the table configuration for recovery. Supply the observation time from the host.

```go
obs, event, err := engine.VerifyScenario(ctx, targets, plan, comparison, "partial", checkedAt)
if err != nil {
    return err
}
evidence.Observations = append(evidence.Observations, obs)
if event.Kind == "miss" {
    candidate, err := engine.PlanScenarioRecovery(ctx, targets, plan, comparison, "partial")
    if err != nil { return err }
    if candidate.Status == "proposed" {
        // Use only for a separate preview and review. Never execute here.
        next := targets
        next.Variables = candidate.Variables
        var preview core.ScenarioReport
        review := next.WithScenarios(plan, candidate.Selection, &preview)
        // Supply review to the host's existing PreviewRowsTx workflow.
        _ = review
    }
}
```

Core returns an observation and recomputes each verdict from exact integers when rebuilding `ScenarioReport.History`. Persist `DecisionEvidence.Observations` in order. For intermediate hits set `Observation` to `pending`, with the next `DueAt`. On the terminal check set `Observation` to its kind and `CheckedAt` to its time. Leave the legacy scalar `Actual` empty. For an unavailable snapshot record only `ScenarioObservation{At: checkedAt, Unavailable: true}` and a terminal `error`. The embedding host owns scheduling, persistence, authorization and review. It must not use a recommendation as permission to write.

## Search combinations deterministically

Suppose two verified payments can be reconciled in a single update. Use `where:{id:{in:$ids}}` with a fixed assignment. Provide `first` with `{"ids":[1]}` and `second` with `{"ids":[2]}`, then use

```json
{"combine":"ids","max_picks":2,"max_trials":3,"require_best":true}
```

Core tries `first`, `second` and `first+second` in that order. Each combination runs as one update against the original snapshot. Its effect is measured independently. Core never assumes individual savings add up. To select the pair, bind `{"ids":[1,2]}` in member order. The same search in Go is `&core.ScenarioSearch{Combine:"ids", MaxPicks:2, MaxTrials:3, RequireBest:true}`.

* Every bound must pass. The engine compares eligible results in measure order using exact signed integers. Set `prefer` to `min` or `max` on the objectives. Leave it empty for a constraint only. Ties favor fewer members, then lexical name. The baseline has zero members and can win.
* One update template accepts 1–16 named options and 1–4 single-root measures. Option names must be unique GraphQL identifiers of at most 48 bytes. Use a name like `option_1` for “Option 1” and reuse that name in `select`. Core reserves `baseline`. The worker accepts up to three extra saved-metric constraints. It limits the scenario request to 32 KiB and the proposal rationale to 512 bytes.
* Combine mode requires a single primary key filter, one distinct scalar key per input list, identical remaining variables, 1–4 picks bounded by the option count, and 1–32 trials. Enumeration proceeds by subset size and then name. Missing or filtered keys invalidate a combination. No candidate synthesis occurs outside those inputs.
* `total` counts possible trials within the pick limit. `trials` counts those considered. `complete:false` limits any claim to the tested options. `require_best:true` blocks confirmation of an incomplete search, a losing choice or a win by the baseline. An empty `best` means no tested option qualified. Database errors and exhausted call budgets abort the comparison entirely.
* Core limits each trial to 500 reviewed targets and each outcome selection to 1,000 contributors. A shared 1,024-call budget bounds the scenario operation. Tighter caller budgets still apply. Worker comparison calls have a 256-call ceiling. No whole-source snapshot is copied or maintained after rollback.

## Verify

Run `go test ./core ./core/gql ./core/internal/psql ./agent ./serv -run 'Scenario|DecisionEvidence|WorkerOptimizes|GuideExamples'` and `go test ./tests/revision -run '^TestOutcomeSQL$/Scenarios'`. The revision fixture defaults to SQLite. Use a disposable database with `GJ_REVISION_DB` and `GJ_REVISION_DSN` for other drivers. The tests cover account isolation, rollback, multiple constraints, deterministic search, stale evidence, interrupted settlement and actual observations. Console tests live in `serv/web/src/components/ApprovalCard.test.jsx`.

### Comparisons across domains

The same comparison should work when an organization changes the vocabulary, units and rules. Run the following checks from the repository root without a model or credentials.

```sh
go test ./agent ./serv -count=1 -run '^Test(WorkerGuideDomains|ScenarioDomains|ScenarioDomainAnswers|LeadScenario.*|LeadCompar.*|Specialist.*|TurnWorkers.*|LeadRetainsOnly.*)$'
```

`TestWorkerGuideDomains` asks 12 questions about history, permitted steps and comparisons. Each intended guide must appear among the four suggestions and open with an example. Finding help cannot establish access to a table.

`TestScenarioDomains` runs Core on synthetic SQLite tables. Each case has two candidate rows and a no-change baseline. The tempting alternative scores better on the objective but breaks a limit. The tests check both totals for every choice, eligibility, the winner and rollback. The following are the expected results for the worker questions.

| Work | Question | Expected recommendation |
| --- | --- | --- |
| Study report review | Which assignment covers the most pages within 120 minutes? | Task 2 brings the team to 30 pages and 120 minutes. |
| Coffee roasting | Which batch can move to the morning while keeping at least 10,000 grams on each shift? | Batch 1 leaves 11,000 grams on each shift. |
| PCB inspection | Which lot reduces the queue most without using more than 90 machine minutes? | Lot 2 leaves 42 panels queued and uses 80 minutes in total. |
| Accounting | Which entry gets the matched balance closest to zero without going negative? | Entry 1 balances two matched entries at zero cents. |

Core also tests a morning load between 10,000 and 12,000 grams and a ledger balance bounded above and below at zero. Each uses two checks on one aggregate. A worker comparison accepts each saved metric revision once, so the worker uses the two shift loads or the balance and entry count.

### Live lead verification

`TestLiveDecisionLeadDomains` starts a new private web thread for each of the four domains above. Each HTTP request contains a natural question and the thread identifier. The fixture creates the data and saved definitions in the service before the request. No prior answer, verified rows, tool names, metric IDs or suggested alternatives go into the request.

The grader checks the authorized read, its link to a real comparison, the baseline, both trials and their limits, the winner and the two projected totals with units in the final answer. It independently checks that the source stayed unchanged and no proposal exists. A plausible answer obtained by mental arithmetic fails. These synthetic examples test end-to-end behavior on SQLite, including how the lead delegates. They do not measure expertise in any particular field.

Set `OPENAI_API_KEY` to enable billable OpenAI requests. The test checks that both the lead and worker use Luna. Run from the repository root, using `-parallel=1` if the provider needs serial requests.

```sh
GJ_SCENARIO_LEAD_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
  go test ./serv -count=3 -timeout=40m -v -run '^TestLiveDecisionLeadDomains$'
```

### Live worker verification

`TestLiveDecisionWorkerDomains` gives the data worker the questions above in everyday language, the active metric revision IDs and the candidate rows from an authorized investigation. The prompts leave the tool choice to the worker. A correct recommendation requires a real Core comparison, the right choice and both projected totals with units. The test checks that the rows stayed unchanged and no approval exists. These fixtures cover document scheduling and operational decisions on synthetic data. They do not evaluate the lead’s delegation or industry-specific expertise.

With `OPENAI_API_KEY` available, run all four cases three times. Each repetition must pass. Use `-parallel=1` to run one domain at a time.

```sh
GJ_SCENARIO_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
  go test ./serv -count=3 -timeout=35m -v -run '^TestLiveDecisionWorkerDomains$'
```

The separate approval and recovery suite uses synthetic subscriptions in an isolated SQLite fixture and sends prompts to the configured OpenAI model. It supplies the worker with rows verified by a preceding investigation. It checks the returned answer against the real Core comparison, the contents of any pending approval, the unchanged source rows and a separate owner-confirmed history. It also tests requesting repeated monitoring and querying a linked pending recovery after an independent revenue drop. It does not evaluate how the lead chooses to delegate.

With `OPENAI_API_KEY` available, run the following from the repository root.

```sh
GJ_SCENARIO_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
  go test ./serv -count=1 -timeout=26m -v -run '^TestLiveDecisionWorker(PlainLanguage)?$'
```

`TestLiveDecisionWorkerPlainLanguage` runs the comparison, history and two recovery cases without naming tools. Both recovery questions use identical wording. The fixture changes the linked approval from pending to rejected for the last case. The answer and the actual read must match that state. The prior investigation supplies the verified subscription row for the comparison.

Core tests and applications using `CompareScenarios` directly require no model or provider credentials.
