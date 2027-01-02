package catalog

// Task examples are searchable, part of the public guide detail, and never
// taken from a caller's catalog. Leave IDs, access and business rules to the
// host. Questions describe what a user wants, not the syntax they must know.
var guideQuestions = map[string][]string{
	"go:plan_evidence":      {"Show the arithmetic behind this plan", "Why was that assignment rejected?", "Which records explain the projected review minutes?"},
	"go:explore_objectives": {"What if I increase the time limit?", "Can I verify again with a different capacity limit?", "Compare alternative limits"},
	"go:protect_objectives": {"Which lots are essential to keep a feasible plan?", "Can we still meet both targets without these records?", "What would eliminate the last feasible plan?"},
	"go:impact_analysis": {
		"What would change if we moved this batch to another shift?",
		"Which saved metrics, alerts or pending decisions would this change affect?",
		"Would assigning this report to the review team cross a limit?",
	},
	"go:metric_history": {
		"Why did the matched balance change between two dates?",
		"Which panels entered or left the inspection queue?",
		"Did the same records contribute even though the total stayed flat?",
	},
	"go:feasibility": {
		"Which objectives can we meet together with shared capacity?",
		"Why are these limits infeasible and which constraints conflict?",
		"How many more inspection minutes would make this feasible?",
		"Which study reports can we review together with the available staff time?",
		"How much roasting capacity could we reserve for a rush order?",
		"Can we reconcile these entries together without a negative balance?",
	},
	"go:objectives": {
		"Keep inspection backlog below 45 panels.",
		"Find opportunities to improve roast capacity every morning.",
		"Maintain our review workload within its limits and flag drift.",
		"Watch the matched balance and propose corrections for my approval.",
	},
	"go:scenarios": {
		"Which assignment clears most of the backlog within the available hours?",
		"Which option keeps revenue above our minimum while reducing overdue balances?",
		"Would a full credit, a partial credit or no change meet both limits?",
		"Which combination of changes works best within our constraints?",
		"Why did the owner approve this choice and did it work?",
		"Show the decision history and check every limit after approval.",
		"Can I monitor a change and propose a recovery for review?",
		"Which target did we miss and how large was the shortfall?",
		"Was the linked recovery approval rejected or is it still pending?",
	},
	"language:directive.outcome": {
		"Why did revenue drop between these two periods?",
		"Which records explain the difference between these totals?",
		"How much more do we need to reach our target?",
	},
	"go:impact": {
		"What happens if I issue a credit?",
		"How would this edit affect the total?",
	},
	"language:directive.goal": {
		"How do I get this order shipped?",
		"Can we reach the desired state without changing any data yet?",
	},
	"go:planning":                            {"Which permitted actions can achieve this goal at the lowest cost?"},
	"go:repair_goal":                         {"Can we replace a stale plan after the data changed?"},
	"go:recover_goal":                        {"Which steps committed before the crash and can we resume the interrupted goal?"},
	"language:directive.receipt":             {"Did my write go through before the connection timed out?"},
	"language:directive.recover":             {"Can we reverse an earlier write if the second database rejects its step?"},
	"language:directive.history":             {"What was the value of this audited field last Monday?"},
	"language:query_pattern.computed_filter": {"Can I filter on a calculated total before paging?"},
	"language:directive.budget":              {"How can I put a hard limit on database calls?"},
}
