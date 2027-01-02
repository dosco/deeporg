# What would change? What changed?

An edit can leave all current readings unchanged and still eliminate an assignment. [Check the plans that would remain](PLAN-EVIDENCE.md#test-a-real-proposed-edit-without-applying-it) when the question concerns future choices.

An edit can solve one problem and create another. A roasting team might move a batch to fill the morning shift and leave too little work for the afternoon. A stable total can also hide turnover. Two different lots can each contribute 40 panels to a queue at different times.

GraphJin Core answers both questions by comparing the visible contributors to each registered measure. It computes exact totals and checks the arithmetic in a single database transaction. It uses no language model. A DeepORG agent can translate a question into a request. The host supplies the definitions, verifies access and formats the answer from Core's result.

| Ask in a private conversation | Evidence to expect |
| --- | --- |
| What would happen to my saved metrics if I moved roasting batch 2 to shift 1? | The change to each eligible shift total and which saved limits would cease to hold. |
| Would assigning study report 2 to reviewer 'team' affect my review limits? | Projected pages and minutes, with each applicable objective checked separately. |
| Why did queued panels change between recorded instants 90 and 100? | The visible PCB lot keys that entered and left the queue and the signed change in panels. |
| Why did the unmatched balance change between 2025-01-01T00:00:00Z and 2025-01-02T00:00:00Z? | The two readings of the saved definition in stored units and the entries accounting for their difference. This requires matching timestamp history. |

## A proposal with a tradeoff

Suppose batches 1 and 2 weigh 7,000 and 11,000 grams and are on shift 2. Batch 3 weighs 4,000 grams and is on shift 1. The morning floor and afternoon floor are both 10,000 grams.

Moving batch 2 to shift 1 would change the morning load from 4,000 to 15,000 grams. The afternoon would drop from 18,000 to 7,000 grams, missing its floor by 3,000. Both changes involve the same batch. The database rolls the edit back. To choose among several batches, use [scenario comparison](SCENARIOS.md). To find combinations of registered actions under competing limits, use [joint planning](FEASIBILITY.md).

### Prepare the registry

Use the caller's scoped context throughout. Assume an engine with an ordinary SQL source named `main` and a table `roast_batches(id, shift_no, grams)`. The primary key is `id`. All three columns are integers. Enable `scenario_safe` only after checking that triggers, functions and other effects are transactional. Rollback cannot cancel an external call or restore an independent sequence.

The example combines a raw GraphQL outcome and a fluent one. A registry is an explicit selection for this request. Names are unique GraphQL identifiers. A host can attach a display label, unit and immutable revision ID.

```go
batches := gql.From("roast_batches")
morning, vars, err := gql.Outcome(
    batches.Where(gql.Eq("shift_no", gql.Param("shift"))).Select("sum_grams"),
).AtLeast(10000).Build(gql.Vars{"shift": 1})
if err != nil { return err }
registry := core.MetricRegistry{
    Measures: []core.ScenarioMeasure{
        {Name: "morning", Unit: "grams", Outcome: core.ReviewQuery{
            Query: morning.String(), Variables: vars,
        }},
        {Name: "afternoon", Unit: "grams", Outcome: core.ReviewQuery{
            Query: "query @outcome(at_least:10000) { roast_batches(where:{shift_no:{eq:2}}){sum_grams} }",
        }},
    },
    Dependencies: []core.MetricDependency{
        {Measure: "afternoon", Kind: "watch", Ref: "low_load", Operator: "lt", Target: "10000"},
    },
}
```

For application code, import `github.com/dosco/graphjin/core/v4` and `github.com/dosco/graphjin/core/v4/gql`. The examples assume an enclosing Go function returning an error. Each measure must have a single current `@outcome` root. Leave `Prefer` empty. Use the optional inclusive bound to see `BeforeCheck` and `Report.Check` with a nonnegative gap.

### Measure the edit

```go
update, bindings, err := batches.Where(gql.Eq("id", gql.Param("id"))).
    Update(gql.Values{"shift_no": gql.Param("shift")}).
    Returning("id").Build(gql.Vars{"id": 2, "shift": 1})
if err != nil { return err }
targets, err := gql.ScenarioTargets(update, "main", "",
    []string{"id"}, []string{"id", "shift_no", "grams"})
if err != nil { return err }
targets.Variables = bindings
report, err := engine.AnalyzeImpact(ctx, targets, update.String(), registry)
if err != nil { return err }
fmt.Println(report.Metrics[1].Report.Delta)     // -11000
fmt.Println(report.Metrics[1].Report.Check.Gap) // 3000
fmt.Println(report.Dependencies[0].After)       // true
```

For a raw update, parse the document with `core.ParseDocument` and use the same `gql.ScenarioTargets` and `AnalyzeImpact` calls. Set `targets.Variables` to the JSON bindings, here `{"id":2,"shift":1}`. Derive the count and complete row selection from the same trusted document. Never accept a separate review from the worker.

```graphql
mutation MoveBatch {
  roast_batches(where: {id: {eq: $id}}, update: {shift_no: $shift}) { id }
}
```

Core compiles and authorizes a filtered local update, checks the complete target set, reads the baseline, measures again inside a savepoint, discards the edit and verifies the restored baseline. It measures every registered definition on the source. An update to one table can change another through a transactional trigger. `Direct` lists explicitly edited columns also used by the definition. It can be empty even when a total changes. A direct reference alone cannot prove a change.

A preview supplies no permission, approval or execution token. Use a separate [reviewed operation](../core/DATA_OPERATIONS.md#preview-and-confirm-an-impact) for a real change. A column protected by a state machine still requires the registered transition.

## Explaining a recorded change

Suppose `pcb_lots` contains the following retained versions. The table has an integer primary key and integer validity columns.

| id | station | panels | valid_from | valid_to |
| --- | --- | ---: | ---: | ---: |
| 1 | queue | 42 | 0 | 100 |
| 2 | queue | 28 | 100 | NULL |
| 3 | inspect | 3 | 0 | NULL |

Configure `core.Table{Name:"pcb_lots", Source:"main", Temporal:&core.TemporalPolicy{From:"valid_from", To:"valid_to"}}`. The source must maintain the versions. GraphJin reads the rows valid at each instant, inclusive at the start and exclusive at the end. A null end stays open.

```go
history, err := engine.ExplainMetricHistory(ctx, "main", "", core.MetricRegistry{
    Measures: []core.ScenarioMeasure{{
        Name: "queue", Unit: "panels", Outcome: core.ReviewQuery{
            Query: `query @outcome {pcb_lots(where:{station:{eq:"queue"}}){sum_panels}}`,
        },
    }},
}, core.HistoryWindow{From:"90", To:"100"})
if err != nil { return err }
fmt.Println(history.Metrics[0].Report.Delta) // -14
```

At instant 90 the queue contributed 42 panels. At 100 it contributed 28. Key 1 left, contributing −42 to the difference. Key 2 entered, contributing +28. The net change was −14. If both lots had contributed 42, the report would say `recomposed` with a zero delta. Two versions with different primary keys appear as a departure and an entry even if they describe the same physical object.

The same definition and current access rules apply to both instants. A later correction to recorded validity can change a subsequent explanation. Core cannot detect missing historical versions, infer an actor, prove that an earlier approval caused a change or reconstruct a past definition from the current one. A valid empty selection totals zero. A source without temporal configuration cannot answer this question. Use [decision history](SCENARIOS.md) for an approval record, or [audit history](../core/DATA_OPERATIONS.md) for a known row.

### Reading the result

* `Kind` is `projected` or `historical`. `Metrics` follows registry order. `Report.Baseline` and `Report.Current` give row counts and exact totals. `Delta` is later minus earlier. Integer amounts and differences are decimal strings.
* `Report.Contributions` includes only changed physical keys in deterministic order. `entered`, `left` and `changed` distinguish membership from an amount change. An omitted value means absent. An actual zero is `"0"`. `Groups` gives each nonempty category's signed delta and count.
* `Status` is `changed`, `recomposed` or `unchanged`. The last means all selected keys and values agreed. Other fields or unregistered measures may still differ.
* `Dependencies` evaluates up to 128 caller-supplied predicates of kind `watch`, `objective` or `decision` with `gt`, `gte`, `lt`, `lte` or `eq`. A true watch predicate may signal a problem. A true objective condition means that bound holds. A transition cannot show that an alert fired or another proposal will succeed. For historical reads, any supplied predicates apply to both instants. They do not establish which rules were in force then.

### Limits and failure behavior

* Use one SQLite, PostgreSQL, MySQL, MariaDB or SQL Server source per report. The existing [outcome limits](../core/DATA_OPERATIONS.md#explain-a-metric-and-verify-a-change) apply, including a visible single primary key, count or integer sum and at most 1,000 contributors per measure per endpoint. One report covers 1–16 measures. Avoid managed roots, joins, cross-source queries, nested reviews and caller-managed transactions.
* Use increasing, canonical signed integer instants in the source's units or UTC strings formatted as `YYYY-MM-DDTHH:MM:SSZ`. Use consistent UTC storage. Text validity columns require the same sortable format. Native timestamp handling depends on the source's date and timezone settings. Do not mix types or add `as_of` to the measure. Core binds both endpoints.
* An invalid definition, denied access, incomplete aggregate, unmatched edit, failed rollback or exhausted budget returns an error and no partial report. Check errors before indexing results. Narrow a large definition or split the question explicitly. Several separate reports may observe different database states.

## How the worker finds and uses the features

Core publishes two independently searchable guides through `core.SearchGuides` and `core.LookupGuide`. Each includes questions, limits and examples. The lead makes one private, read-only delegation. The host gives the worker only the applicable skill and the inputs it needs. The public MCP surface stays unchanged.

| Core guide | Lead mode and worker skill | Private worker input |
| --- | --- | --- |
| `go:impact_analysis` | `impact`, `metric_impact` | `execute_graphql({analysis:{table:"roast_batches",id:"2",set:{shift_no:"1"}}})` |
| `go:metric_history` | `metric_history`, `metric_history` | `execute_graphql({analysis:{from:"90",to:"100"}})` |

In a private interactive chat, give the exact new value and record ID, or name the saved metric and two exact instants. The worker cannot submit a raw query, select a revision by ID, create an approval, schedule a check or execute a write through these skills. Unclear input needs clarification. Check the displayed record, field, values and units against the question.

For impact, the service checks current write eligibility, human review configuration, a single visible key, at most 32 visible columns and up to eight integer or text assignments. It offers at most 32 unambiguous eligible tables. It measures eligible visible saved revisions on the chosen source, including private definitions and permitted publications. Ambiguous names and measures requiring a currency dimension are excluded. It checks pinned integer predicates for the owner's readable active watches, standing objectives and current pending metric decisions. The owner lookup is bounded to 64 active watches and 64 candidate pending decisions. These records are checked again before returning an answer. They live outside the source snapshot. The numbers assigned to pending decisions in the answer are local to that answer.

For history, the host resolves the saved names in the original request. The worker supplies only the two instants. Today's watches and pending decisions are excluded. The answer shows up to eight changed keys per metric and counts any remainder. Both skills use the private journal and current access checks. The host preserves the verified result. Changing the underlying data requires a separate request and the normal authorization path.

### Reproduce the checks

```sh
go test -count=1 ./core/... ./agent/... ./tests/revision
go test -count=1 ./serv -run 'TestMetricAnalysis|TestMetricHistoryBoundaries|TestMCPLeadOnly|TestMCPModernAxDiscoveryAndCacheMetadata'
```

`TestOutcomeSQL/MetricAnalysis` also runs in the [driver matrix](../core/DATA_FEATURES.md#stress-testing-data-features). The optional live evaluation uses a fresh private thread for each question, without metric IDs, verified rows or tool instructions. It requires an OpenAI credential in `OPENAI_API_KEY`.

```sh
GJ_SCENARIO_LEAD_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
go test -v -count=1 -timeout 15m -run '^TestLiveMetricAnalysisLead$' ./serv
```
