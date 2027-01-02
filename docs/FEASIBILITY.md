# Can we meet these goals together?

A plan that works for one team may consume the time, stock or budget another team needs. A joint search checks the assignments together. It can also answer a useful question when no plan works. How much would one limit have to change while all the others stay fixed?

Use a private conversation with the primary agent. Name the saved metrics, give limits in their stored units and state any priorities. The examples below assume the [corresponding fixtures](../serv/scenario_domains_test.go) and [registered actions](../serv/objective_watch_test.go).

| Ask | What Core establishes in the fixture |
| --- | --- |
| “Which study reports fit together? Maximize assigned pages. We need at least 60 assigned pages and at most 310 review minutes.” | Assigning reports 1 and 2 brings the totals to 70 pages and 310 minutes. Neither assignment suffices alone. |
| “Can we reach 14,000 grams of morning load while keeping at least 10,000 grams of afternoon load at the roastery?” | No available combination meets both. Holding afternoon load fixed permits at most 11,000 grams in the morning. Holding the morning requirement fixed leaves at most 7,000 grams in the afternoon. |
| “Can we keep queued panels below 45 and inspection time at most 90 minutes? How much time could we spare?” | Yes. Lot 2 leaves 42 panels and uses 80 minutes. The most time we could spare is 10 minutes. |
| “Can we keep queued panels below 45 and inspection time at most 90 minutes, including a reserve of 20 minutes for a rush job?” | No. Holding back 20 minutes leaves only 70 minutes for inspection. Keeping the requested reserve requires a 100-minute limit. |
| “Can we keep matched balance at or above zero cents with at least three matched entries?” | Matching all three gives −1,500 cents. At most two entries can be matched without going negative. These figures explain the conflict. They provide no permission to violate the balance rule. |

## Reading an answer

Open **Show me…** on a completed private plan to inspect calculations, compare rejected choices, change a limit or mark records unavailable for future assignments. [Plan evidence](PLAN-EVIDENCE.md) explains the checks and the limits of historical replay.

Check the interpreted units, goals and limits first. “Minimize” and “maximize” rank choices. A floor or ceiling disqualifies choices. For example, the worker should minimize a balance without going negative by setting a floor of zero. It should translate fewer than 45 whole panels into at most 44. The lead and worker interpret natural language. Core uses typed inputs and deterministic integer comparisons with no LLM.

A **feasible** answer identifies a plan and its projected totals, or recommends keeping the current assignments. An **infeasible** answer lists incompatible limits. The hypothetical change for each limit assumes all the other limits still hold. If changing one limit alone cannot help, Core says so. Check which assignments produce each margin or gap. The best plan for your priorities may leave less spare capacity than another feasible plan. **Limited** means the search could not cover all combinations. Missing authority, missing definitions, a failed trial or a database error cannot establish infeasibility.

These are projections on the current authorized snapshot. A reserve is a calculation. It does not book capacity. No query in this mode creates a watch, sends an approval, calls a provider or commits a business change. Ask separately for a change through an authorized review workflow. Applying several separate approvals can change the assumptions of the original comparison.

## Shared capacity and trade-offs

Suppose a shared machine has 90 minutes available. Each job is indivisible. The first queue must process at least 20 urgent panels and the second at least 25 standard panels. Both teams want to process as many panels as possible.

| Lot | Urgent panels | Standard panels | Minutes |
| --- | ---: | ---: | ---: |
| 1 | 40 | 0 | 60 |
| 2 | 20 | 0 | 30 |
| 3 | 0 | 50 | 60 |
| 4 | 0 | 25 | 30 |

The two largest lots would take 120 minutes. Giving urgent work first priority selects lots 1 and 4. Giving standard work first priority selects lots 2 and 3. Both plans use 90 minutes. A third plan, lots 2 and 4, meets both floors using 60 minutes. It allows the largest reserve, 30 minutes. Asking for a 31-minute reserve creates a conflict between all three limits. Every pair of limits remains feasible.

The [executable example](../core/gql/feasibility_test.go) checks all 15 nonempty combinations and the baseline. For this data shape, represent the two outputs with sums over the assigned rows and represent shared time with one sum over those same rows. Include existing commitments. Core cannot infer that two differently named columns represent the same resource. A minimum shared across tables needs an explicit supported measure of that resource.

## Set up and use the planner

1. Follow [source preparation](OBJECTIVES.md#prepare-the-source). Configure the approved actions or state transitions and set `scenario_safe` only after checking all participating tables for rollback safety. Do not use external effects, nontransactional writes or irreversible triggers.
2. Give the user read access to the measurements, keys, guards and relevant columns, and update permission for eligible assignments. Define unique saved metrics with known units. Keep all participating tables on one supported SQL source. Missing permissions can remove actions from consideration. The result only covers actions visible to that caller.
3. In DeepORG use a private, interactive primary chat in the default namespace, with mutations enabled and approval required. Give the exact saved metric names in the question. If two visible definitions use the same name, clarify the definition before planning. Ask for a single joint feasibility check. A new question obtains a new reading.
4. To embed the calculation in Go, use [PlanObjectives with raw and fluent outcomes](../core/DATA_OPERATIONS.md#coordinate-objectives-and-explain-feasibility). Call `core.SearchGuides("joint plans", 4)` or `core.LookupGuide("go:feasibility")`. Programmatic callers can restrict the action list and step count, inspect every trial and retrieve the alternative plans in `Frontier`.

The lead uses its existing data delegation with `mode:"feasibility"`. Only this local worker receives the `objective_feasibility` skill from the Core guide and the authorized metric names and units. Its internal `execute_graphql` accepts the following structured input for the rush job. This is a Go host operation. Public MCP clients continue to ask the lead in ordinary words.

```json
{
  "objectives": {
    "measures": [
      {"metric_name":"queued panels","op":"lte","value":"44","prefer":"min"},
      {"metric_name":"inspection time","op":"lte","value":"90","reserve":"20"}
    ]
  }
}
```

For “How much time could we spare?” omit `reserve` and read the maximum spare capacity from the result. A requested reserve reduces a ceiling or raises a floor. Give each reserve as a separate integer in stored units in the original question, such as “reserve 2,000 grams”. The service checks that each amount appears separately from the stated bounds before running a search. The worker still interprets which metric the amount belongs to.

Use inclusive `gte` and `lte` bounds. Quote integers in stored units. The first preference takes priority. For ranking alone omit both `op` and `value`. For a hard constraint alone omit `prefer`. Include every named metric exactly once. The service resolves and rechecks active revisions. The worker cannot supply SQL, mutation text, keys, action names, trial budgets or a selection. The service gives the worker a concise verified answer with exact record IDs and attaches the structured Core report to the delegation. The lead preserves this answer. Private simulation dependencies cannot be represented by a single shareable query, so the turn is excluded from automatic history reuse and shared evidence.

## Scope

* Core compares current counts or integer sums on SQLite, PostgreSQL, MySQL, MariaDB and SQL Server. Each trial applies a set of initially eligible fixed assignments in deterministic order. At most one action can target any one row. There is no sequence search for newly enabled actions, forecasting or planning across time.
* The worker searches up to four measures, four assignments, 64 visible rows per measured table and 32 nonempty combinations. Each outcome admits up to 1,000 contributors. Core planning in a worker operation has a 256-call database ceiling. The worker tests include four available assignments, three competing measures and 15 trials under that ceiling on SQLite. A more restrictive caller budget still applies.
* Use [standing objectives](OBJECTIVES.md) to schedule single-action checks. Joint searches are requested explicitly. They do not combine, change or supersede existing schedules. Use [scenarios](SCENARIOS.md) for a supplied update and alternative bindings, [goals](GOAL-PLANNING.md) for a route to a keyed state and [the resource planner](../core/DATA_OPERATIONS.md#plan-a-sequence-of-actions) for custom integer facts and prerequisites.

## Verification

Run from the repository root.

```sh
go test -count=1 -run 'Feasibility|Objective|TestOutcomeSQL|WorkerGuideDomains' ./core/... ./agent ./serv ./tests/revision
go test -race -count=2 -run 'Feasibility|Objective|LeadScenario|WorkerScenario' ./core ./core/gql ./agent ./serv
```

With the OpenAI key configured, exercise the private lead and worker across the four domains, including one additional spare-capacity case.

```sh
GJ_SCENARIO_LEAD_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna \
GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
go test -count=1 -v -timeout=20m -run '^TestLive(FeasibilityLead|DecisionLeadDomains|ObjectiveLead)$' ./serv
```

The [lead tests](../serv/feasibility_test.go) start from ordinary questions. They check the bound directions, projections, relevant assignments, actual Core result and absence of changes. They supply no candidate rows or metric IDs. [Driver checks](../tests/revision/outcome_test.go) exercise a joint choice that needs two visible rows, one hidden tenant, a one-unit capacity change and rollback on a single connection.
