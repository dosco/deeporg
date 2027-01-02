# How did GraphJin choose this plan?

A recommendation should be possible to check. Start with the measurements, inspect the records behind each number, and vary one assumption. A different question matters just as much. Could an edit leave today's measurements unchanged while removing your last way to meet a future target?

GraphJin Core measures the choices, compares integers and identifies which assignments remain possible. It uses registered actions and the database. A language model can interpret a question for the worker. The calculations and the controls described here work without a model.

## Try it in a private thread

First [prepare the source and saved measurements](FEASIBILITY.md#set-up-and-use-the-planner). Use an interactive, owner-only primary web conversation in the default namespace. Name the saved metrics and give limits in their stored units. State what to optimize. Say explicitly if an amount must be kept in reserve.

| Question | What to check |
| --- | --- |
| Maximize assigned pages for study reports. Can we cover at least 20 assigned pages in at most 120 review minutes? Show me the arithmetic and a rejected alternative. | The contribution of each report to pages and review time. |
| Maximize morning load while keeping morning load and afternoon load each at least 10,000 grams. What if batch 1 is unavailable for reassignment? | Whether a feasible pair of readings survives. Grams already assigned stay in the totals. |
| Minimize queued panels. We need at most 44 queued panels and at most 90 minutes of inspection time. Which lots are essential? | Records needed in every feasible plan, including more expensive options. |
| Minimize matched balance. Keep matched balance at least 0 cents with at least 2 matched entries. Show the arithmetic. | The signed amounts and the count. A zero balance alone doesn't establish that two entries matched. |

Open **Show me…** beneath a saved planning answer. Only a completed search offers this control. On open, the service reads the current data and compares the evidence with the answer. The panel has three views.

- **Show me the math** lets you choose a plan and a measurement. Read the definition and the before, after and change columns. Zero is a contribution. A dash means the record is outside that selection. A page holds 25 records. Totals cover the full selection.
- **Why this plan?** shows the first priority that decided each comparison, or the constraints an option missed. Once all limits hold, preferences apply in the order shown, then lower action cost, fewer assignments and stable search order. The unchanged baseline can win.
- **What if…** lets you change integer limits and exclude up to four candidate records from new assignments. **Compare** runs a new check. A reserve still applies. Verify the original again to clear the edits.

An exclusion cannot move existing work or change a row's value. A simulation creates no approval, reservation, scheduled watch or source change. Request any real change separately through the usual review path. A recommendation doesn't establish that the work happened.

### Rechecking and debugging

The original private answer includes a compact specification and fingerprint. For owners with thread update access, Compare retains the latest 12 comparisons up to 16 KiB in total per answer. Each entry has a time, changed limits and unavailable record references, the evidence fingerprint, status, remaining count and selected plan identifier. Repeating the same comparison consecutively does not append another copy. Page reads and verification do not append anything. These entries belong to the message and disappear with it. There is no time-based cleanup.

Open **Previous comparisons** to recheck one. Core always reruns the search under current access. A fingerprint covers the base search, including contributing record identities and values, losing choices and the caller scope. It is a change detector. It cannot grant access, authenticate a claim independently or recover a past database. Comparing against a stale search stops with a conflict. Verify the original to see a fresh result. Older comparisons with different evidence show only their dates. A missing definition, changed revision or revoked permission can make the review unavailable.

The comparison list lives in a private installation-store column outside the transcript, worker context, notifications and shared message payloads. The service does not persist a copy of the full row sets for this feature. The answer itself may quote a few visible records and totals. To investigate past values use [historical explanations](METRIC-ANALYSIS.md) where the source has suitable history.

## A case where current totals tell you nothing

Suppose four queued lots can each move to inspection. Every assignment contributes the indicated quantities. We need at least 20 urgent panels and 25 standard panels in at most 90 minutes. Prefer more urgent panels first, then more standard panels.

| Lot | Urgent | Standard | Minutes |
| --- | ---: | ---: | ---: |
| 1 | 40 | 0 | 60 |
| 2 | 20 | 0 | 30 |
| 3 | 0 | 50 | 60 |
| 4 | 0 | 25 | 30 |

All current assigned totals are zero. Three combinations fit. Lots 1 and 4 take 90 minutes, lots 2 and 3 take 90, and lots 2 and 4 take 60. Lots 1 and 4 win on the first priority. Removing lot 2 leaves that winner unchanged, but two alternatives disappear. Removing lot 4 alone leaves lots 2 and 3. Removing **both** 2 and 4 leaves only lots 1 and 3 to meet both panel floors. They need 120 minutes. The 30-minute shortfall is the smallest increase to the time ceiling with both floors held fixed. Releasing either lot 2 or lot 4 is a separate way to restore feasibility.

This is the fixture in [TestExploreObjectivesAllHolds](../core/gql/explore_objectives_test.go). It checks every exclusion combination against a separate enumeration. The implementation tests all feasible assignments, including those outside the preferred trade-offs.

## Embed in Go

The full example in the test registers the guarded `inspect` action and marks `lots` safe for transactional simulation. The following snippets assume that engine and caller context. Use the same single-root integer count or sum as [ordinary outcomes](../core/DATA_OPERATIONS.md#explain-a-metric-and-verify-a-change). Raw GraphQL and the fluent builder can be mixed.

```go
timeDoc, vars, err := gql.Outcome(gql.From("lots").
    Where(gql.Eq("stage", "assigned")).Select("sum_minutes")).AtMost(90).Build()
if err != nil { return err }
q := core.ObjectiveSearch{
    Source: "main", Actions: []string{"inspect"},
    Measures: []core.ScenarioMeasure{
        {Name: "urgent", Prefer: "max", Outcome: core.ReviewQuery{
            Query: `query @outcome(at_least:20){lots(where:{stage:{eq:"assigned"}}){sum_urgent}}`}},
        {Name: "standard", Prefer: "max", Outcome: core.ReviewQuery{
            Query: `query @outcome(at_least:25){lots(where:{stage:{eq:"assigned"}}){sum_standard}}`}},
        {Name: "time", Outcome: core.ReviewQuery{Query: timeDoc.String(), Variables: vars}},
    },
}
r, proof, err := engine.ExplainObjectives(ctx, q)
if err != nil { return err }
if r.Status == "limited" { return core.ErrPlanEvidence }
if r.Best != "" {
    reading, err := proof.Calculation(r.Best, "time")
    if err != nil { return err }
    if err = reading.VerifyArithmetic(); err != nil { return err }
    fmt.Println(reading.Current.Total, r.Comparisons())
}
```

Inspect `"baseline"` or any measured choice by its exact name. The evidence holds the contributions in memory for this call. JSON serialization omits those private maps. `VerifyArithmetic` checks full counts or sums, contributions, deltas, gap and bound against one another, including negative values. It cannot establish where a supplied report came from. A changes-only list lacks the unchanged records needed for this check. To compare the whole search again use `engine.VerifyObjectives(ctx, q, proof.Fingerprint)`. Changed evidence returns `core.ErrReviewedDataChanged`.

For explicit alternative updates, call `engine.ExplainScenarios(ctx, targets, plan)` with the [scenario inputs](SCENARIOS.md) and an explicitly safe table. It returns the same calculation interface. A missing target has no measured reading. An incomplete search has no inspectable proof. Rerun the same call under current access to compare fingerprints.

### Vary limits and availability

```go
change := core.ObjectiveVariation{
    Unavailable: []core.ObjectiveRow{{Table: "lots", ID: "2"}, {Table: "lots", ID: "4"}},
}
x, err := engine.ExploreObjectives(ctx, q, change, proof.Fingerprint)
if err != nil { return err }
fmt.Println(x.Protection.Status, x.Protection.Restore, x.Report.Limits)
change.Limits = map[string]string{"time": "120"}
revised, err := engine.ExploreObjectives(ctx, q, change, proof.Fingerprint)
if err != nil { return err }
fmt.Println(revised.Report.Best)
```

Use an empty fingerprint for a fresh search. Each call measures the base choices again. Within that call, changed bounds and removals can be evaluated against those same readings. The fingerprint always refers to the underlying search. Only existing constrained measures can change. Specify the original inclusive bound before reserves. Supply exact scalar IDs as strings and disambiguate by schema and table. Unknown or duplicate keys fail.

`Original` contains every base choice. `Report` and `Evidence` describe the retained choices under the revised limits. `Protection` gives counts, lost and gained choice names, and rows required by every remaining feasible plan. If exclusions remove the last plan, each `Conflicts` group is independently sufficient to block all plans under the revised limits. Allowing any one entire `Restore` group permits at least one plan. Each group is minimal by inclusion. If the bounds themselves are impossible, allowing records alone cannot help.

### Test a real proposed edit without applying it

For a filtered update that changes eligibility, the embedding application can ask Core to rediscover actions on each side of the edit. Derive the target review from the very same document. Never accept a separate target query from an untrusted caller.

```go
doc, _, err := gql.From("lots").Where(gql.Eq("id", gql.Param("id"))).
    Update(gql.Values{"stage": gql.Param("stage")}).Returning("id").Build()
if err != nil { return err }
targets, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id", "stage"})
if err != nil { return err }
targets.Variables = json.RawMessage(`{"id":2,"stage":"held"}`)
projected, err := engine.ProjectObjectives(ctx, targets, doc.String(), q)
if err != nil { return err }
fmt.Println(projected.Impact.Metrics, projected.Protection)
```

The before and after searches and the proposed edit share one transaction. The edit and all trials roll back. Compare plans by registered action and target identity. An ordinal such as `plan_2` has meaning only within its own search. Lost choices refer to Before and gained choices to After. An edit may add choices, eliminate them, or exchange them at the same count. A limited search returns unknown. A failed trial or rollback returns an error.

## Boundaries and integration

- One transactional source, one to four current measures, at most four initially eligible assignments on distinct rows and at most 32 trial sets per search. Each measure permits up to 1,000 visible contributing records. Source, role, guarded action, timeout and call budgets still apply. See [feasibility limits](FEASIBILITY.md#scope). Only use fully transactional tables, triggers and functions. No external effects.
- Future feasibility means reachability within the declared action set, limits and visible records. This cannot predict arrival of new work, unregistered actions, other people's decisions or real-world completion. A limited search means unknown.
- The lead routes private questions to `explain_plan` or `protect` on the existing isolated feasibility worker. Core owns the searchable `go:plan_evidence`, `go:explore_objectives` and `go:protect_objectives` guides. The worker receives just the relevant skill, exact authorized names and units. Check the interpreted priorities and bounds in the answer. Use the UI for revised limits. The public MCP surface is unchanged.
- `protect` models unavailability for new assignments. Arbitrary projected edits followed by action rediscovery are available from Go through `ProjectObjectives`. The separate worker [impact](METRIC-ANALYSIS.md) mode measures the direct and indirect metric effects of edits.
- The console sends `POST /api/v1/agent/metrics?view=plan` with the thread and assistant message IDs. Subsequent requests include the returned snapshot. A comparison can supply a variation and `remember: true`. The server accepts typed bounds and keys, never a document or saved metric ID from the browser. It checks ownership, account, label, policy and current definitions again, including on every page.

## Verification

```sh
go test -count=1 ./core ./core/gql ./agent ./serv -run 'PlanEvidence|ExploreObjectives|Feasibility'
(cd serv/web && npm test -- PlanReview)
GJ_PLAN_WORKER_LIVE=1 GJ_SCENARIO_LEAD_LIVE=1 GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna \
  GJ_REVIEW_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
  go test -count=1 -timeout=25m -parallel=3 -v ./serv -run '^TestLivePlanEvidence(Worker|Lead)$'
```

The last command requires an OpenAI key and makes live calls. It checks the isolated worker directly and starts private lead conversations from ordinary questions in four domains. The tests check the resulting measurements, blocked plans, access checks and absence of source writes, approvals and watches. [SQL contracts](../tests/revision/outcome_test.go) exercise SQLite, PostgreSQL, MySQL, MariaDB and SQL Server.
