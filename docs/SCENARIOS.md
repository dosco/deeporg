# Scenarios, decision history and optimization

Use a scenario when an operator needs to choose between several changes. Each option runs against the same starting data. Core measures the results, checks limits and ranks the feasible choices. No model participates in that calculation. The worker can assemble options from an investigation and explain the comparison. A person decides whether to apply the proposed option.

## A worked decision

Suppose a team is correcting a subscription balance. The overdue subscription has 520,000 cents outstanding. Active subscriptions contribute another 1,460,000 cents. The team wants overdue revenue at or below 300,000 cents while retaining at least 1,700,000 cents of total revenue. Assume the two candidate amounts have independent supporting evidence.

| Option | Overdue | Total | Result |
| --- | ---: | ---: | --- |
| No change | 520,000 | 1,980,000 | Overdue exceeds the target by 220,000 |
| Partial credit | 290,000 | 1,750,000 | Both limits pass |
| Full credit | 100,000 | 1,560,000 | Revenue misses the floor by 140,000 |

Ranking only by overdue amount would favor the full credit. Core checks the revenue floor first and recommends the partial credit. This comparison predicts the database totals immediately after the edit. It cannot verify that a credit was earned, that a payment arrived or that a later change was caused by this decision. Keep required business rules in the source, role policy or a registered action. Use [goal planning](GOAL-PLANNING.md) when only a registered action may change a state.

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

With `select` absent, the worker gets `scenarios`, `executed:false` and `approval_created:false`. The top-level variables supply a valid binding for preflight. Each trial uses its own complete variables. Sending only the mutation to a normal GraphQL execution endpoint can perform a write.

For an explicit request to submit the partial credit, repeat the entire comparison with the same constraints, adding `"select":"partial"` and `"rationale":"Both limits pass and this matches the verified credit"` inside `expect.scenarios`. The top-level variables must exactly match the selected option. The service recomputes the comparison and presents a new pending approval. Changing the choice requires a fresh proposal. The worker cannot supply an owner decision or use an autonomy rule to bypass review.

## Use Core directly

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

`ScenarioReport.History` takes trusted `core.DecisionEvidence`. A proposal can expire or be rejected. An approval can fail or remain unconfirmed. Only a receipt supports a committed event. At the scheduled check the service measures the primary target again. The other constraints cover the immediate projected state. If 290,000 was projected and the later amount is 310,000, the recorded difference is +20,000 and the target was missed by 10,000. An unavailable reading is an error, never a zero.

## Search combinations deterministically

Suppose two verified payments can be reconciled in a single update. Use `where:{id:{in:$ids}}` with a fixed assignment. Provide `first` with `{"ids":[1]}` and `second` with `{"ids":[2]}`, then use

```json
{"combine":"ids","max_picks":2,"max_trials":3,"require_best":true}
```

Core tries `first`, `second` and `first+second` in that order. Each combination runs as one update against the original snapshot. Its effect is measured independently. Core never assumes individual savings add up. To select the pair, bind `{"ids":[1,2]}` in member order. The same search in Go is `&core.ScenarioSearch{Combine:"ids", MaxPicks:2, MaxTrials:3, RequireBest:true}`.

* Every bound must pass. The engine compares eligible results in measure order using exact signed integers. Set `prefer` to `min` or `max` on the objectives. Leave it empty for a constraint only. Ties favor fewer members, then lexical name. The baseline has zero members and can win.
* One update template accepts 1–16 named options and 1–4 single-root measures. Names must be GraphQL identifiers up to 48 characters. `baseline` is reserved. The worker accepts up to three extra saved-metric constraints. It limits the scenario request to 32 KiB and the proposal rationale to 512 bytes.
* Combine mode requires a single primary key filter, one distinct scalar key per input list, identical remaining variables, 1–4 picks bounded by the option count, and 1–32 trials. Enumeration proceeds by subset size and then name. Missing or filtered keys invalidate a combination. No candidate synthesis occurs outside those inputs.
* `total` counts possible trials within the pick limit. `trials` counts those considered. `complete:false` limits any claim to the tested options. `require_best:true` blocks confirmation of an incomplete search, a losing choice or a win by the baseline. An empty `best` means no tested option qualified. Database errors and exhausted call budgets abort the comparison entirely.
* Core limits each trial to 500 reviewed targets and each outcome selection to 1,000 contributors. A shared 1,024-call budget bounds the scenario operation. Tighter caller budgets still apply. Worker comparison calls have a 256-call ceiling. No whole-source snapshot is copied or maintained after rollback.

## Verify

Run `go test ./core ./core/gql ./core/internal/psql ./agent ./serv -run 'Scenario|DecisionEvidence|WorkerOptimizes|GuideExamples'` and `go test ./tests/revision -run '^TestOutcomeSQL$/Scenarios'`. The revision fixture defaults to SQLite. Use a disposable database with `GJ_REVISION_DB` and `GJ_REVISION_DSN` for other drivers. The tests cover account isolation, rollback, multiple constraints, deterministic search, stale evidence, interrupted settlement and actual observations. Console tests live in `serv/web/src/components/ApprovalCard.test.jsx`.

### Live worker verification

The optional live test uses synthetic subscriptions in an isolated SQLite fixture and sends prompts to the configured OpenAI model. It supplies the worker with rows verified by a preceding investigation. It checks the returned answer against the real Core comparison, the contents of any pending approval, the unchanged source rows and a separate owner-confirmed history. It does not evaluate how the lead chooses to delegate.

With `OPENAI_API_KEY` available, run the following from the repository root.

```sh
GJ_SCENARIO_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
  go test ./serv -count=1 -timeout=26m -v -run '^TestLiveDecisionWorker$'
```

Core tests and applications using `CompareScenarios` directly require no model or provider credentials.
