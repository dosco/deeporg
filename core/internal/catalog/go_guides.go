package catalog

// Go-only capabilities have their own names so clients never mistake them
// for GraphQL syntax or attempt to execute them as application actions.
var goGuides = []Guide{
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
		Related: []string{"language:directive.goal", "go:planning", "go:state_route"},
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
