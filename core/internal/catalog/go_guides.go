package catalog

// Go-only capabilities have their own names so clients never mistake them
// for GraphQL syntax or attempt to execute them as application actions.
// Bind these instructions only to an isolated private planning worker.
// Keep sample numbers out of the runtime skill.
const privatePlanInput = `Call execute_graphql once with {objectives:{measures:[...]}}. Include every name in metrics_and_units once as {metric_name:"exact saved name",op:"lte",value:"integer"}. Use gte for floors and lte for ceilings. Convert strict integer limits to inclusive ones. Use quoted base-ten integers in stored units. Set prefer to min or max only for requested priorities, highest first. For ranking alone omit op and value. Omit reserve unless the person explicitly sets aside a separate integer amount. No queries, sources, metric IDs, approvals or writes.`
const privatePlanResult = "Use result.data.feasibility.answer exactly. The host verifies each calculation. Limited means unknown. A plan is advisory within the visible records and permitted assignments. Do not turn a hypothetical exclusion into an update or claim that data changed."

var goGuides = []Guide{
	{
		GuideSummary: GuideSummary{"go:plan_evidence", "Verify a plan and show its arithmetic", "Use VerifyObjectives to check a recommendation by record, reproduce each sum and inspect rejected alternatives."},
		Language:     "go", Summary: "ExplainObjectives and ExplainScenarios retain the exact visible contributions to each measured choice. Calculation returns a full outcome. VerifyArithmetic checks its arithmetic. VerifyObjectives repeats a search under current access.",
		Examples: []GuideExample{{Code: `report, proof, err := engine.ExplainObjectives(ctx, search)
if err == nil && report.Best != "" {
    reading, err := proof.Calculation(report.Best, "pages")
    if err == nil { err = reading.VerifyArithmetic() }
}`}},
		Outcome: "Compare choices and check the formula, contributors, inclusive bounds, order of preferences, cost and rejected alternatives. A fingerprint detects a different search. It grants no access.",
		Limits:  []string{privatePlanInput, "Use explain_plan for showing the arithmetic behind a recommendation. Ask for exact saved names and limits when missing. Report only recorded evidence. The private chat can verify again and inspect other choices.", privatePlanResult}, Related: []string{"go:explore_objectives", "go:protect_objectives", "go:feasibility"},
	},
	{
		GuideSummary: GuideSummary{"go:explore_objectives", "Explore alternative limits", "Recalculate eligible choices with a revised floor or ceiling."},
		Language:     "go", Summary: "ExploreObjectives runs an authorized search. Adjust existing limits in their original units. Inspect a choice only within the returned snapshot.",
		Examples: []GuideExample{{Code: `view, err := engine.ExploreObjectives(ctx, search, core.ObjectiveVariation{
    Limits: map[string]string{"minutes":"120"},
}, proof.Fingerprint)`}},
		Outcome: "The report reranks all permitted plans. Inspect the original and revised limits including any explicit reserve.",
		Limits:  []string{"A private chat can change limits or inspect a specific choice through the plan review. For a fresh standalone question name all metrics and limits. Never rely on private evidence from a prior turn. A changed fingerprint requires a new verification.", "Only bounds on existing constrained metrics can change. The aggregate, filters, eligibility rules and ranking priorities stay fixed."}, Related: []string{"go:plan_evidence", "go:protect_objectives"},
	},
	{
		GuideSummary: GuideSummary{"go:protect_objectives", "Protect future feasibility", "Use ProjectObjectives to find required records, conflicts between exclusions and ways to restore the last feasible plan."},
		Language:     "go", Summary: "ExploreObjectives excludes future assignments on unavailable records. ProjectObjectives instead simulates an actual filtered edit and rediscovers actions in one rollback-only transaction.",
		Examples: []GuideExample{{Code: `view, err := engine.ExploreObjectives(ctx, search, core.ObjectiveVariation{
    Unavailable: []core.ObjectiveRow{{Table:"lots",ID:"2"},{Table:"lots",ID:"4"}},
}, "")
projection, err := engine.ProjectObjectives(ctx, targets, update.String(), search)`}},
		Outcome: "Read Protection.Before, Remaining, Required, Conflicts and Restore. Every release group is a separate alternative. Unknown means the search was limited.",
		Limits:  []string{privatePlanInput, `For a record excluded from NEW assignments, the person supplies the record ID. This is enough to run the simulation. Do not ask for the current state, action, definition or table. Use execute_graphql({objectives:{unavailable:["<ID from question>"],measures:[{metric_name:"<exact name>",op:"lte",value:"<integer>",prefer:"min"}]}}) with all supplied measures and their actual directions. An infeasible answer with zero remaining plans is a successful search. Report it exactly. Use an array of quoted primary keys from the original request, at most four. For a numbered record use only the digits. Drop the noun before the number. Keep explicitly quoted text IDs intact. Omit the field when asking which records are essential with all candidates available. Do not supply a table name, invent an ID, remove existing amounts, or use a limit as an ID. A request to change stored quantities is a different question.`, privatePlanResult}, Related: []string{"go:plan_evidence", "go:explore_objectives", "go:impact_analysis"},
	},

	{
		GuideSummary: GuideSummary{"go:impact_analysis", "Analyze impact across saved metrics", "Measure direct and indirect effects, watch thresholds, objectives and pending decision limits."},
		Language:     "go", Summary: "AnalyzeImpact runs a filtered update in a rollback-only snapshot and measures all registered outcomes. A dependency identifies a condition to check. Only a measured difference establishes a change.",
		Examples: []GuideExample{{Code: `targets.Variables = bindings
report, err := engine.AnalyzeImpact(ctx, targets, update.String(), core.MetricRegistry{
    Measures: []core.ScenarioMeasure{{Name:"load", Outcome:core.ReviewQuery{Query:"query @outcome {batches(where:{shift:{eq:1}}){sum_grams}}"}}},
    Dependencies: []core.MetricDependency{{Measure:"load", Kind:"watch", Ref:"morning", Operator:"gt", Target:"12000"}},
})`}},
		Outcome: "Read the projected totals and changed keys, including offsetting contributions. Before and After are predicate matches, not proof of delivery or approval.",
		Limits: []string{
			`Private impact worker only. Use execute_graphql({analysis:{table:"batches",id:"3",set:{shift:"1"}}}). Replace every example value. Use exactly one table from inputs.context.tables, the record ID and the new column values explicitly given in the original question. Quote every value including integers. Do not include the key in set. No query, mutation, metrics, approvals or other arguments.`,
			"Ask for clarification if the record, field or new value is uncertain. The host measures eligible saved metrics on one source. Report the verified answer, scope and omissions. A projection never changes a record, sends an alert or approves a decision.",
			"Requires a scenario_safe table and 1–16 local outcomes. For choosing among alternatives see go:scenarios. For past observations use go:metric_history.",
		}, Related: []string{"go:metric_history", "go:scenarios", "language:directive.outcome"},
	},
	{
		GuideSummary: GuideSummary{"go:metric_history", "Explain historical metric changes by row", "Reconcile two temporal readings, including entries, exits and offsetting contributions."},
		Language:     "go", Summary: "ExplainMetricHistory applies one definition and current permissions to both recorded validity instants. Compare physical primary keys and exact integer differences.",
		Examples: []GuideExample{{Code: `report, err := engine.ExplainMetricHistory(ctx, "main", "", core.MetricRegistry{
    Measures: []core.ScenarioMeasure{{Name:"balance", Outcome:core.ReviewQuery{Query:"query @outcome {entries{sum_cents}}"}}},
}, core.HistoryWindow{From:"100", To:"200"})`}},
		Outcome: "Read the baseline, current total and signed groups. A recomposed total has different contributions with zero net change.",
		Limits: []string{
			`Private metric_history worker only. Use execute_graphql({analysis:{from:"100",to:"200"}}). Copy the two exact instants from the user's question in increasing order, as quoted integers or whole UTC seconds such as "2025-01-02T00:00:00Z". No metric IDs, query, edits or other arguments. The host selects the named saved metrics.`,
			"Use only verified temporal data. Ask for missing instants or a saved metric name. Current rows cannot stand in for a missing snapshot. Entered and left refer to the selection and physical key. Never infer deletion, who made an edit or why it happened.",
			"Requires readable validity columns and 1–16 local outcomes. For a hypothetical edit see go:impact_analysis. For approval history use the decision record.",
		}, Related: []string{"go:impact_analysis", "language:directive.outcome"},
	},
	{
		GuideSummary: GuideSummary{"go:feasibility", "Coordinate objectives and explain feasibility", "Find joint plans for coordinated objectives, competing constraints, capacity headroom and the smallest change to one limit."},
		Language:     "go", Summary: "PlanObjectives discovers permitted assignments and measures combinations in one rollback-only snapshot. It checks hard bounds before comparing preferences in priority order. There is no authorization to apply a plan.",
		Examples: []GuideExample{{Code: `report, err := engine.PlanObjectives(ctx, core.ObjectiveSearch{
    Source:"main", MaxSteps:2,
    Measures:[]core.ScenarioMeasure{
        {Name:"queue", Prefer:"min", Outcome:core.ReviewQuery{Query:"query @outcome(at_most:44){lots(where:{station:{eq:queue}}){sum_panels}}"}},
        {Name:"minutes", Outcome:core.ReviewQuery{Query:"query @outcome(at_most:90){lots(where:{station:{eq:inspect}}){sum_minutes}}"}},
    },
})`}},
		Outcome: "Best identifies a feasible choice, including baseline. Frontier retains undominated preferences or, when infeasible, deficit vectors. Conflicts are minimal incompatible sets of limits. An absent witness means changing that limit alone cannot work. Limited means unknown.",
		Limits: []string{
			`In a private feasibility delegation only, call execute_graphql({objectives:{measures:[{metric_name:"queued panels",op:"lte",value:"44",prefer:"min"},{metric_name:"inspection time",op:"lte",value:"90"}]}}). Replace the example with every supplied saved name and the user's actual limits. No query, variables, IDs, approvals or writes.`,
			"If asked for arithmetic, contributing records or why an alternative was rejected, add explain:true beside measures. If the person explicitly excludes records from future assignments, add unavailable beside measures with a list of quoted primary keys. For a numbered record send only the digits, without the noun. These are read-only comparisons.",
			"Each measure has an inclusive floor gte or ceiling lte with a quoted integer value in stored units. Below 45 means lte 44. Without going negative means gte 0. Only add prefer min or max when requested. Put preferences in priority order. For a ranking without a bound omit op and value together.",
			"How much can we spare? Omit reserve and read headroom from the result. Only add the reserve field when explicitly asked to hold back a separate amount within a limit. Keep the original limit in value and copy the extra amount from the question as a quoted nonnegative integer in stored units. If the required amount is unclear, ask.",
			"The host fixes the search limits. Do not supply a step or trial count. One to four measures, up to four distinct rows, at most 32 nonempty combinations of initially eligible actions on scenario_safe tables in one SQL source.",
			"Report the chosen actions and totals or the incompatible limits and conditional gaps. A gap is the smallest adjustment to one bound holding the others fixed. Each witness is a separate alternative. Headroom is the most spare capacity with the other limits held fixed. Never add headrooms together or claim a change was made.",
		}, Related: []string{"go:objectives", "go:scenarios", "language:directive.outcome", "go:plan_evidence", "go:explore_objectives", "go:protect_objectives"},
	},
	{
		GuideSummary: GuideSummary{"go:objectives", "Standing objectives and automatic opportunity discovery", "Maintain a target over time, detect drift and find achievable improvements under constraints."},
		Language:     "go", Summary: "DiscoverOpportunities simulates eligible registered actions on an authorized snapshot. DeepORG schedules the checks with gj_watch. The service asks the owner to review a single proposed action. Every decision rechecks the watch, the metrics and the comparison.",
		Examples: []GuideExample{{Code: `report, err := engine.DiscoverOpportunities(ctx, core.Objective{
    Source:"main", Improve:true,
    Measures:[]core.ScenarioMeasure{{Name:"queue", Prefer:"min", Outcome:core.ReviewQuery{
        Query:"query @outcome(at_most:44) { lots(where:{station:{eq:queue}}){sum_panels} }",
    }}},
})`}},
		Outcome: "Read status, current, trials and recommendation. Drift may have no feasible response. A healthy objective needs no action. An opportunity improves the primary total within all bounds. Limited means the candidate search exceeded a limit.",
		Limits: []string{
			`For a requested ongoing objective use execute_graphql with this mutation shape. Replace the names with the user's exact saved metric names or use metric_id for verified revision IDs. Omit constraints if none. mutation { gj_watch(insert:{name:"inspection_target",schedule:{cron:"*/15 * * * *",timezone:"UTC"},metric:{metric_name:"queued panels",op:"lte",threshold:"44",objective:{when:"on_drift",prefer:"min",constraints:[{metric_name:"inspection time",op:"lte",threshold:"90"}]}},delivery_json:{kind:"inbox"}}){id status enabled metric_state next_fire_at} }`,
			"Use when on_drift for proposals only on missed limits, including when asked to maximize or minimize. Use even_when_healthy only when explicitly asked to seek gains while all targets hold. Use min or max for the desired direction. Bounds are inclusive lte or gte in integer stored units. Below 45 means lte 44. Ask if a name, unit or cadence is unclear.",
			"Use the private Inbox only. Omit query, variables, digest, workflow and enrichment. Never replace a refused objective with an alert or a direct data write. An alert alone uses a regular metric watch.",
			"One scenario_safe SQL table, at most 64 visible rows, 32 single-step trials, three extra bounds. The worker may read gj_watch_event.data_json and must check current gj_approval status before describing a linked decision. Projections are simulations. Only the owner can approve.",
		}, Related: []string{"go:feasibility", "go:scenarios", "language:directive.outcome", "language:directive.goal"},
	},
	{
		GuideSummary: GuideSummary{"go:scenarios", "Compare scenarios and optimize a choice", "Compare options with doing nothing, monitor every limit, explain a decision or check a recovery proposal."},
		Language:     "go", Summary: "CompareScenarios runs each binding of a filtered update on one serializable snapshot and rolls it back. Each measure is one @outcome. Use min or max preferences in priority order. WithScenarios binds an owner's selection to all trial evidence for a durable row review. History reconstructs the decision from the saved comparison, receipt and later observation.",
		Examples: []GuideExample{{Code: `update := gql.From("orders").Where(gql.In("id", gql.Param("ids"))).
    Update(gql.Values{"status":"paid"}).Returning("id")
doc, a, err := update.Build(gql.Vars{"ids":[]int{1}})
if err != nil { return err }
_, b, err := update.Build(gql.Vars{"ids":[]int{2}})
if err != nil { return err }
targets, err := gql.ScenarioTargets(doc, "main", "", []string{"id"}, []string{"id","status","total"})
if err != nil { return err }
plan := core.ScenarioPlan{
    Mutation:doc.String(),
    Options:[]core.ScenarioOption{{Name:"a", Variables:a},{Name:"b", Variables:b}},
    Measures:[]core.ScenarioMeasure{{Name:"paid", Prefer:"max", Outcome:core.ReviewQuery{
        Query:"query @outcome(at_most:75) { orders(where:{status:{eq:paid}}) {sum_total} }",
    }}},
    Search:&core.ScenarioSearch{Combine:"ids",MaxPicks:2,MaxTrials:3,RequireBest:true},
}
report, err := engine.CompareScenarios(ctx, targets, plan)`}, {Code: `// After a verified commit, use the approved plan and selected option.
obs, event, err := engine.VerifyScenario(ctx, targets, plan, report, selected, checkedAt)
if err != nil { return err }
evidence.Observations = append(evidence.Observations, obs)
if event.Kind == "miss" && recoveryRequested {
    candidate, err := engine.PlanScenarioRecovery(ctx, targets, plan, report, selected)
    if err != nil { return err }
    // A proposed candidate still requires a new owner review.
    _ = candidate
}`}},
		Outcome: "Best names the first eligible choice by preference, then fewer members and lexical name. Baseline can win. An empty best means no tested option passed. Check Complete, Trials and Total before describing a result as optimal.",
		Limits: []string{
			"Use a trusted rollback-safe table, one filtered update, 1–16 options and 1–4 measures on one source.",
			`Give each option a unique GraphQL identifier of up to 48 bytes. Use letters, digits and underscores, starting with a letter or underscore. For a label like "Option 1" use "option_1" in name and select. Keep spaces for the human answer. The name "baseline" is reserved.`,
			"Worker examples below are complete execute_graphql arguments. Substitute the provided active revision IDs directly. They are not catalog IDs. Use where, supply top-level variables for preflight and repeat all bindings in each option. Core adds the no-change baseline automatically. Only list changes in options. Never write the old value back to simulate doing nothing.",
			`{"query":"mutation { invoices(where:{id:{eq:$id}},update:{amount:$value}) {id amount} }","variables":{"id":8,"value":60},"expect":{"metric_id":"PRIMARY","op":"lte","value":"75","within_hours":2,"scenarios":{"options":[{"name":"one","variables":{"id":8,"value":60}},{"name":"two","variables":{"id":8,"value":30}}],"prefer":"min","constraints":[{"metric_id":"OTHER","op":"gte","value":"500"}],"search":{"require_best":true}}}}`,
			"Choose op from the permitted totals first. A floor uses gte, a ceiling uses lte. Then use prefer to rank eligible choices. Minimize without going below zero with op=gte, value=0, prefer=min. Maximize without exceeding 75 with op=lte, value=75, prefer=max. Omit constraints entirely for one metric. Never repeat the primary metric. In combine mode put exactly one key in each option. Never add a pair or baseline option. Core generates every subset up to max_picks (1–4) within max_trials (1–32). The two options below produce three trials including the pair.",
			`{"query":"mutation { invoices(where:{id:{in:$ids}},update:{status:\"paid\"}) {id status} }","variables":{"ids":[8]},"expect":{"metric_id":"PRIMARY","op":"lte","value":"0","within_hours":1,"scenarios":{"options":[{"name":"a","variables":{"ids":[8]}},{"name":"b","variables":{"ids":[9]}}],"prefer":"min","search":{"combine":"ids","max_picks":2,"max_trials":3,"require_best":true}}}}`,
			`Only when asked to track all bounds, include "monitor":{"checks":3,"recover":true} inside expect.scenarios. Set checks to the requested count (1–32). within_hours is the interval (at least one minute, total at most 720 hours). Use recover:true only when asked for recovery proposals. Keep monitor on submission. A miss stops checks. Core may propose an original alternative, never execute it. Every recovery needs new owner approval. Read gj_approval.decision_history for events[].measures, recovery_status and recovery_approval. Check the linked approval's current status. An unavailable check is unknown.`,
			"For comparison alone, final from result.scenarios. When asked to submit an eligible choice, make two calls before final. First compare. Then call execute_graphql with the same query, options and bounds, adding expect.scenarios.select, rationale and any requested monitor. Match the selected variables at the top level. For a+b use ids [8,9]. Never submit the mutation alone.",
		},
		Related: []string{"language:directive.outcome", "go:impact", "go:preview"},
	},
	{
		GuideSummary: GuideSummary{"go:impact", "Measure the impact of an edit", "Check exactly which rows enter, leave or change a measured total before committing."},
		Language:     "go", Summary: "PreviewImpact measures a single outcome before and after a transactional mutation and rolls it back. ApplyReviewedImpact rechecks both selections during confirmation. For durable approvals use RowReview.WithOutcome with PreviewRowsTx and ApplyReviewedRowsTx. An empty preview digest cannot authorize a commit.",
		Examples: []GuideExample{{Code: `measure := gql.Outcome(gql.From("orders").Where(gql.Eq("status", "paid")).Select("sum_total")).AtLeast(100)
write := gql.From("orders").ByID(481).Require(gql.Eq("status", "new")).
    Update(gql.Values{"status":"paid"}).Returning("id")
review, err := write.PreviewImpact(ctx, engine, measure, nil, nil)`}, {Code: `result, err := engine.ApplyReviewedImpact(ctx, review)`}},
		Outcome: "Show review.Impact and require a separate owner decision before applying it. An unmet bound blocks confirmation. A mismatched result rolls back.",
		Limits:  []string{"Use trusted single-source operations with transactional effects only. A sequence can advance during preview. Enforce identity, expiry and single use in the host."},
		Related: []string{"language:directive.outcome", "go:preview"},
	},
	{
		GuideSummary: GuideSummary{"go:goal_policy", "Restrict planning with task evidence", "Protect a prerequisite or narrow the action set for a delegated task."},
		Language:     "go", Summary: "WithGoalPolicy filters actions before search and pins explicit read-only facts. Rebuild the same policy from trusted data for confirmation, resume and repair.",
		Examples: []GuideExample{{Code: `scoped, err := core.WithGoalPolicy(ctx, core.GoalPolicy{
    AllowedActions: []string{"shipOrder"},
    Require: []core.GoalFact{
        {Source:"main", Table:"orders", ID:481, Values:map[string]any{"invoice_id":72}},
        {Source:"main", Table:"invoices", ID:72, Values:map[string]any{"status":"paid"}},
    },
})
if err != nil { return err }
plan, err := engine.PlanGoal(scoped, query, vars, nil)`}},
		Outcome: "Only eligible actions compete. Each step checks the facts in its transaction, including after the mutation.",
		Limits:  []string{"Evidence requires a single source. An empty action list blocks all actions. A nil list imposes no extra action restriction. Host authorization still applies."},
		Related: []string{"language:directive.goal", "go:review_goal", "go:repair_goal"},
	},
	{
		GuideSummary: GuideSummary{"go:prepare_goal", "Prepare a goal query", "Reuse a raw or fluent goal with different inputs, current access and fresh row values."},
		Language:     "go", Summary: "Prepare checks the document and its visible targets. ResolveGoalTargets returns source, schema and table in request order. Each Run builds a new read-only plan. Use a literal alias with After or pass a Param for a variable.",
		Examples: []GuideExample{
			{Code: `q := gql.Goal(gql.From("orders").ByID(gql.Param("id")).
    Want(gql.Values{"status": gql.Param("state")}))
prepared, err := q.Prepare(ctx, engine)
if err != nil { return err }
result, err := prepared.Run(ctx, gql.Vars{"id": 481, "state": "shipped"})`},
			{Code: `doc, err := core.ParseDocument("query @goal { orders(id:$id, want:$changes) }")
if err != nil { return err }
targets, err := engine.ResolveGoalTargets(ctx, doc)
if err != nil { return err }
prepared, err := engine.Prepare(ctx, doc)`, Variables: []byte(`{"id":481,"changes":{"status":"shipped"}}`)},
		},
		Outcome: "Read data.goal on every run. A route can change between calls. Keep the exact input document, variables and fingerprint if a reviewer selects a proposal.",
		Limits:  []string{"Do not execute a proposal directly or reuse an earlier caller's plan. A prepared goal cannot join a transaction. Pass all unbound variables at execution."},
		Related: []string{"language:directive.goal", "go:review_goal", "go:recover_goal"},
	},
	{
		GuideSummary: GuideSummary{"go:review_goal", "Review and apply a goal", "Require human approval for a complete sequence of registered updates."},
		Language:     "go", Summary: "Preview the original query with PlanGoal. Persist the exact inputs, review scope, expiration and returned fingerprint. Apply only from a trusted decision handler.",
		Examples: []GuideExample{{Code: `doc, vars, err := gql.Goal(gql.From("orders").ByID(481).
    Want(gql.Values{"status":"shipped"})).Build()
if err != nil { return err }
proposal, err := engine.PlanGoal(ctx, doc.String(), vars, nil)`},
			{Code: `result, err := engine.ApplyReviewedGoal(ctx, stored.Query, stored.Variables,
    rc, stored.Fingerprint)`}},
		Outcome: "Inspect result.Completed even on error. Verified means fresh reads matched the expected final state. If Replan is present, show the new route for review.",
		Limits:  []string{"The host must authorize and claim the approval once. A fingerprint carries no permission. Never replay an unconfirmed step. Each step has a separate transaction."},
		Related: []string{"language:directive.goal", "go:prepare_goal", "go:recover_goal", "go:planning", "go:state_route"},
	},
	{
		GuideSummary: GuideSummary{"go:recover_goal", "Resume an interrupted goal", "Recover an approved route after a crash without repeating committed steps."},
		Language:     "go", Summary: "Provision MutationReceiptDDL on each write source. Prepare a run after the owner agrees. Store it privately in the same transaction that claims the approval. Authorize and serialize every attempt.",
		Examples: []GuideExample{
			{Code: `run, err := engine.PrepareGoalRun(ctx, stored.Query, stored.Variables, rc,
    stored.Fingerprint, stored.ID)
if err != nil { return err }
if err := approvals.ClaimWithRun(ctx, stored.ID, run); err != nil { return err }
result, err := engine.ResumeGoal(ctx, stored.Query, stored.Variables, rc, run)`},
			{Code: `result, err := engine.InspectGoalRun(ctx, stored.Query, stored.Variables, rc, stored.Run)`},
		},
		Outcome: "Completed lists confirmed steps, including earlier attempts. InspectGoalRun never runs a step. Verified requires a fresh final read.",
		Limits:  []string{"ClaimWithRun is an application callback. Supply the original caller, namespace and approval deadline. After expiry use inspection only.", "Keep the run on ErrGoalRecovery or an uncertain commit. Never create missing receipts. A changed plan needs a new review."},
		Related: []string{"go:review_goal", "go:repair_goal", "language:directive.goal", "language:directive.recover"},
	},
	{
		GuideSummary: GuideSummary{"go:repair_goal", "Repair a stale goal", "Compare the remaining steps after a change and use PrepareGoalRepair for the new approval."},
		Language:     "go", Summary: "PlanGoalRepair verifies the original receipts and proposes the cheapest remaining route that excludes committed actions on the same target. Show the changes to the owner. PrepareGoalRepair requires a separate approval.",
		Examples: []GuideExample{
			{Code: `repair, err := engine.PlanGoalRepair(ctx, stored.Query, stored.Variables,
    rc, stored.Run)
if err != nil { return err }
if repair.Status == "review" {
    return approvals.RequestReview(ctx, stored.ID, repair)
}`},
			{Code: `next, err := engine.PrepareGoalRepair(ctx, stored.Query, stored.Variables,
    rc, stored.Run, decision.Fingerprint, decision.ID)
if err != nil { return err }
if err := approvals.ReplaceAndClaim(ctx, stored.ID, decision.ID, next); err != nil {
    return err
}
result, err := engine.ResumeGoal(ctx, stored.Query, stored.Variables, rc, next)`},
		},
		Outcome: "Completed lists confirmed commits. Removed and Added use one-based positions in the original and proposed plans. Only review supplies a new fingerprint. Resume the original run only for resume and a valid approval.",
		Limits:  []string{"Trusted Go hosts only. RequestReview and ReplaceAndClaim are application callbacks. Serialize the decision, retire the predecessor and claim the new run atomically.", "Stop on uncertain receipts. Never infer a commit from current values. Repair cannot deduplicate external effects."},
		Related: []string{"go:recover_goal", "go:review_goal", "language:directive.goal"},
	},
	{
		GuideSummary: GuideSummary{"go:planning", "Deterministic goal planning", "Choose the cheapest sequence of allowed actions to reach a goal without making any writes."},
		Language:     "go", Summary: "In core/plan, model a fact as a bounded integer. Require tests a minimum, Consume spends units and Produce adds units. Only list permitted actions. Costs are nonnegative integers in a common unit.",
		Examples: []GuideExample{{Code: `result, err := plan.Solve(ctx, plan.Problem{
    Capacity: plan.Facts{"slot": 1, "free": 40, "reserved": 40},
    Initial: plan.Facts{"free": 40},
    Goal: plan.Facts{"reserved": 40},
    Actions: []plan.Action{
        {Name: "holdSlot", Produce: plan.Facts{"slot": 1}, Cost: 12},
        {Name: "reserveStock", Require: plan.Facts{"slot": 1},
            Consume: plan.Facts{"free": 40}, Produce: plan.Facts{"reserved": 40}, Cost: 80},
    },
})`}},
		Outcome: "The least-cost proposal is holdSlot then reserveStock for 92 units of cost. Check the error and status first. An exhausted search budget leaves feasibility unknown.",
		Limits:  []string{"Go API only. The host supplies facts and effects. Planning never executes a step or grants permission. Recheck the real state, authorization and guards before applying an approved change."},
		Related: []string{"go:state_route", "language:directive.action", "language:directive.atomic"},
	},
	{
		GuideSummary: GuideSummary{"go:state_route", "Plan a state transition", "Find a path from a row's current state to a target using a registered state machine."},
		Language:     "go", Summary: "Use the same trusted machine definition supplied to OptionSetStateMachines. List allowed transition names and their relative costs.",
		Examples: []GuideExample{{Code: `route, err := plan.StateRoute(ctx, engine, machine, 481, "shipped",
    map[string]int{"acceptOrder": 1, "shipOrder": 1})`}},
		Outcome: "If a new order must first be accepted and then shipped, the proposal contains those two names in order. A shipped order needs no steps.",
		Limits:  []string{"Only visible ID-only transitions participate. A route is advisory. A row can change and an actual write can still be denied."},
		Related: []string{"go:planning", "language:directive.action", "language:mutation.require"},
	},
	{
		GuideSummary: GuideSummary{"go:preview", "Review a proposed mutation", "Preview before and after values before approving a database write."},
		Language:     "go", Summary: "Select the data the reviewer must see. Run PreviewMutation on a trusted transactional source and retain its proof until the review is complete.",
		Examples: []GuideExample{{Code: `row := gql.From("orders").ByID(481)
preview, err := row.Require(gql.Eq("status", "paid")).
    Update(gql.Values{"status": "shipped"}).Returning("id", "status").
    PreviewMutation(ctx, engine, row.Select("id", "status"), nil, nil)`}},
		Outcome: "Compare preview.Before and preview.After. Applying the reviewed mutation rechecks the selected evidence. A changed selection requires a new review.",
		Limits:  []string{"Execution rolls back local changes. Avoid triggers and functions with external effects. Sequences can advance."},
		Related: []string{"language:directive.explain", "language:mutation.require"},
	},
	{
		GuideSummary: GuideSummary{"go:live", "Follow changes to a list", "Keep an ordered view current with keyed additions, edits and removals."},
		Language:     "go", Summary: "Use a stable unique key in each ordered root and scope the checkpoint to its caller.",
		Examples: []GuideExample{{Code: `orders := gql.From("orders").Select("id", "status").OrderBy(gql.Asc("id"))
stream, err := orders.Live(ctx, engine, map[string]string{"orders": "id"}, nil, time.Minute)`}},
		Outcome: "Apply the initial snapshot, then each set of changes and the current ordering. Cancel the context when done.",
		Limits:  []string{"Refreshes may coalesce edits. Use ReadMutationEvents with a durable checkpoint when every recorded commit matters."},
		Related: []string{"language:directive.fresh"},
	},
}
