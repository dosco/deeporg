package catalog

// Keep syntax, arguments and executable examples in language.go. Lessons add
// the choice a caller faces, what to expect, and nearby alternatives. Search
// terms are local to documentation so they cannot displace real schema hits.
type lesson struct {
	when, outcome, limit, related, terms string
}

var languageLessons = map[string]lesson{
	"directive.outcome": {
		"Explain a metric, reconcile two totals or identify actionable records and blockers.",
		"Read data.outcome.current.total and contributions. With two roots the delta is the second total minus the first. An optional threshold returns check.met and check.gap. With want, read routes for totals grouped by reachability. Each row lists the modeled measure inputs changed by its route.",
		"Read totals as integer strings. Keep membership, units and windows explicit. Contributions explain the arithmetic of a change. Establishing its cause requires separate evidence. Use a fresh @goal for a selected row before requesting a decision. In DeepORG, use a verified active metric_id in execute_graphql expect with op gte or lte, value in stored units and within_hours. A reviewed update or delete must meet its projected target. A goal checks the metric later. For ongoing checks use gj_watch with schedule and metric {metric_id, op, threshold}, omitting query.",
		"directive.goal directive.budget pattern.aggregate", "metric explanation reconciliation threshold remaining gap contributors attribution change breakdown compare measures actionable records blockers saved metric_id approval watch follow-up"},
	"directive.goal": {
		"Move an order to shipped or coordinate desired states across several tables or sources.",
		"Read data.goal.status, steps and cost. A found route with zero steps is already satisfied. The worker can submit the same query with propose_goal set to true in execute_graphql for human approval.",
		"Use the caller's catalog first. Only request review when asked to change data. If evidence changes, inspect the fresh plan and obtain new approval. Check completed steps even on failure.",
		"directive.action directive.budget mutation.require", "goal desired state reach route ship order plan across sources automatic planning replan review"},
	"pattern.cursor": {
		"Fetch the next page of products without scanning earlier pages.",
		"Start with a null cursor. Pass the returned products_cursor as the next request's variable. Stop when the page is empty.",
		"Keep the filter and order stable. Treat each cursor as opaque and use separate variables for separate lists.",
		"pattern.order pattern.subscription", "paging paginate pagination next page cursor first after"},
	"pattern.order": {
		"Find the five most expensive products.",
		"The database sorts by descending price and then ascending ID before taking five rows.",
		"Ordering a limited page in client code can miss the true top results.",
		"pattern.cursor pattern.grouped_summary", "sort order by top highest lowest limit"},
	"pattern.nested": {
		"Load users and their related products in one query.",
		"Each user has up to three products. The outer limit applies to users.",
		"Verify the relationship first. If several paths exist, specify the intended one with @through.",
		"directive.through pattern.order", "relationship nested join parent child include related tables"},
	"pattern.subscription": {
		"Follow new messages as they arrive.",
		"Start from a null cursor for the beginning of the ordered list. Use a subscription client to receive updates.",
		"This reads rows past a cursor. Edits to older rows may not appear. For a synchronized list, see the Go live query API.",
		"pattern.cursor directive.fresh", "subscription realtime stream watch new rows"},
	"query_pattern.computed_filter": {
		"Find line items worth at least a minimum amount before paging.",
		"For a configured quantity times unit price field, a minimum of 100 keeps a line of five units at 20 each. The database filters before applying the page limit.",
		"Requires a configured numeric field and readable input columns. Use a database column or view for grouping, sorting and write guards.",
		"pattern.expression_aggregate operator.filters", "derived calculated computed column filter formula"},
	"directive.contract": {
		"Build an edit screen that adapts to the selected row.",
		"Read extensions.contract to decide which controls to offer and whether to fetch a revision.",
		"Use one flat row by ID. The result describes the current policy and grants no future write permission.",
		"directive.permissions mutation.revision", "inspect support policies capabilities"},
	"directive.explain": {
		"Check routing and guards before running an unfamiliar operation.",
		"Inspect the sources and root aliases in extensions.plan. A role lookup may still run.",
		"This gives no affected row counts or before and after images.",
		"directive.budget directive.contract", "preflight dry run inspect plan compile"},
	"directive.budget": {
		"Bound how many database calls a query can make, including cross-source fan-out.",
		"The example allows four dispatches. A fifth returns DATABASE_CALL_BUDGET_EXCEEDED. Retries and transaction boundaries count.",
		"Cleanup may still run. External calls and driver-internal requests fall outside the counter. A previously committed source stays committed.",
		"directive.explain directive.database", "cap limit maximum round trips cost timeout hard budget"},
	"directive.recover": {
		"Resume a partially committed write across multiple databases after interruption.",
		"Check extensions.changeSetWrites even on error. Resubmit identical inputs, key, routes and caller to resume. A replay acknowledges the commit and omits prior row data.",
		"Sources commit independently. An unknown outcome may have applied. Automatic compensation requires a registered guarded inverse and a durable rejection.",
		"directive.receipt directive.atomic directive.action", "saga cross database compensation compensate partial failure restart retry cross source rollback"},
	"selector.as_of": {
		"Look up the rate valid on the invoice date.",
		"The matching interval includes its start and excludes its end. Supply the instant on each relevant selector.",
		"Requires configured validity columns. Use @history for a row as recorded in the audit journal.",
		"directive.history", "temporal point in time effective date validity range"},
	"directive.action": {
		"Expose a business operation such as shipping a paid order.",
		"The host registers shipOrder with its stored-state check and return fields. Bind the order ID and read the result under shipOrder.",
		"Use one named action. Discover the application's actual argument contract before invoking it. A registered name does not grant access.",
		"mutation.require directive.atomic", "state machine transition invariant business rule precondition postcondition"},
	"directive.atomic": {
		"Save multiple related changes together so a failed guard rolls back the entire batch.",
		"The second root observes the first write. If either order is missing, both changes roll back.",
		"One transactional source only. Allocate shared IDs before execution. Arguments cannot refer to an earlier response.",
		"directive.receipt directive.recover mutation.require", "transaction all or nothing batch rollback same database"},
	"directive.fresh": {
		"Verify a recent write or read data that another process may have changed.",
		"The read skips cached fragments and leaves them unchanged.",
		"A fresh read across sources has no common snapshot.",
		"directive.cache_control directive.database", "bypass stale cache uncached refresh latest"},
	"directive.permissions": {
		"Decide whether to show the edit button for one record.",
		"Inspect editable fields in extensions.permissions and still submit the write under current permissions.",
		"Read one flat row by ID. Use @contract for policy and storage information.",
		"directive.contract", "authorization access allowed editable fields"},
	"directive.history": {
		"Recover the recorded value of a field at an earlier revision or timestamp.",
		"Supply the seen token for revision details, or an RFC3339 instant for the latest recorded snapshot at or before it. Check extensions.history.",
		"Requires journal coverage and a currently visible row. Deleted rows, past table membership and unrecorded writes cannot be reconstructed.",
		"selector.as_of mutation.revision directive.merge", "audit log reconstruction point in time past value history old snapshot"},
	"directive.merge": {
		"Save non-overlapping edits after another person updated the same row.",
		"Send the revision you edited and a patch containing only changed fields. Independent edits survive. Resolve overlapping edits against a fresh read.",
		"Requires revision history. Group fields that must change together.",
		"mutation.revision directive.history", "three way optimistic concurrent conflict stale edit merge"},
	"directive.receipt": {
		"Retry a mutation after a lost response without duplicating a write.",
		"Keep the original key with the request. On replay inspect extensions.receipt and reread if you need current row data.",
		"Requires receipt storage. A new key requests a new write. This does not deduplicate external effects.",
		"directive.atomic directive.recover", "idempotent idempotency duplicate timeout retry safely twice network failure"},
	"directive.object": {
		"Return one record to a client expecting an object.",
		"The response field holds a single object. Select a unique key or order candidates explicitly.",
		"A one-row limit cannot prove uniqueness.", "mutation.require", "array single result first"},
	"directive.through": {
		"Choose the correct relationship when two foreign keys reach the same table.",
		"Inspect the relationship card, then select the component product through its foreign key.",
		"Use table for a join table and column for a particular foreign key.",
		"directive.not_related", "ambiguous many to many join path"},
	"directive.schema": {
		"Distinguish equally named tables within one database.",
		"The example selects the users table in tenant_a.",
		"Use @database to choose a different source.", "directive.database", "namespace schema qualify"},
	"directive.database": {
		"Compare the same table across two data sources.",
		"The response has distinct east and west keys. Each source evaluates its own permissions.",
		"Use literal source names. Independent sources have no shared snapshot or automatic distributed rollback.",
		"directive.schema directive.recover", "cross database multi source federated routing alias"},
	"directive.include": {
		"Let a caller opt into extra fields on a reusable query.",
		"Set showEmail to true to request the email field.",
		"Enforce sensitive column access in policy.", "directive.skip", "conditional optional fields"},
	"directive.skip": {
		"Use a smaller selection for compact mode.",
		"Set compact to true to skip the email field.",
		"A client variable cannot enforce access policy.", "directive.include", "conditional omit hide fields"},
	"directive.not_related": {
		"Nest an independent list where an inferred join would narrow the results.",
		"The product selection ignores the inferred link to the parent user.",
		"Check cardinality before requesting an independent list for every parent.", "directive.through", "disable inferred join unrelated nested"},
	"directive.cache_control": {
		"Set the cache lifetime for a relatively stable query.",
		"The example requests a maximum age of 60 seconds.",
		"Use @fresh for verification after external changes.", "directive.fresh", "ttl cache expiration max age"},
	"directive.running": {
		"Show a cumulative total alongside each month's sales.",
		"Each account starts a new total. Each later month includes the preceding amounts.",
		"Use a stable order within each partition.", "directive.moving pattern.aggregate", "cumulative sum year to date running balance"},
	"directive.moving": {
		"Smooth a series with a rolling average.",
		"Each output row includes an average over up to six consecutive rows for its account.",
		"Six rows equal six months only with one row per month and no gaps.", "directive.running directive.previous", "rolling moving average trailing window"},
	"directive.previous": {
		"Compare a value with the preceding period in its group.",
		"Read previous_total alongside total for each account in month order.",
		"The previous row may skip missing months.", "directive.next directive.moving", "lag month over month prior period"},
	"directive.next": {
		"Compare a record with the following observation in its group.",
		"The next value comes from the same partition in the specified order.",
		"Define a deterministic ordering for ties.", "directive.previous", "lead following period"},
	"directive.first": {
		"Compare each row with its group's opening value.",
		"The opening amount repeats alongside each order in the account.",
		"Choose a chronological ordering for time comparisons.", "directive.last", "first value baseline"},
	"directive.last": {
		"Show the closing value alongside each row in a group.",
		"The closing amount comes from the last order in the account's ordering.",
		"Use a stable ordering within each group.", "directive.first", "last value closing"},
	"directive.rank": {
		"Rank amounts within each account and leave gaps after ties.",
		"Amounts 9, 9 and 7 receive positions 1, 1 and 3 in descending order.",
		"Use @denseRank to remove gaps.", "directive.dense_rank directive.row_number", "ranking leaderboard ties"},
	"directive.dense_rank": {
		"Assign consecutive ranks to distinct values within a group.",
		"Amounts 9, 9 and 7 receive positions 1, 1 and 2 in descending order.",
		"Use @rowNumber when each row needs a unique position.", "directive.rank directive.row_number", "rank no gaps tied scores"},
	"directive.row_number": {
		"Give each row its own position within a group.",
		"The first order for each account gets position 1.",
		"Break ties to make positions repeatable.", "directive.rank directive.dense_rank", "number sequence unique position"},
	"deprecated.window": {
		"Repair a query that still uses the old @window syntax.",
		"The replacement computes the running total on each order using @running.",
		"Select a supported analytics directive for the calculation.", "directive.running directive.previous directive.moving", "deprecated window syntax error"},
	"operator.filters": {
		"Filter rows by a numeric threshold, text match or date range.",
		"The date example includes the beginning of 2025 and excludes the beginning of 2026.",
		"Inspect the column type and validate the where clause first.", "query_pattern.computed_filter", "between comparisons where dates contains null"},
	"pattern.aggregate": {
		"Compute totals, counts and averages over all matching records.",
		"Read the aggregate fields directly. Keep page limits and ordinary row selections out of the totals query.",
		"Counting the rows on one page undercounts larger results.", "pattern.grouped_summary pattern.expression_aggregate", "sum count average minimum maximum total"},
	"pattern.grouped_summary": {
		"Count orders and sum totals per account.",
		"The result contains one summary per account. Select only the grouping keys and aggregate fields.",
		"Order explicitly when ranking groups.", "pattern.aggregate directive.rank", "group by breakdown grouped per category"},
	"pattern.expression_aggregate": {
		"Compute revenue from quantity times unit price across all lines.",
		"The database multiplies each pair and sums the products. Use the relationship form for a price on the related row.",
		"Verify the join's cardinality before adding related amounts.", "pattern.aggregate query_pattern.computed_filter", "weighted sum arithmetic margin ratio multiply"},
	"pattern.recursive": {
		"Follow a self-referencing hierarchy to its descendants.",
		"The example traverses child comments. Use parents for ancestors.",
		"Verify the self-reference in the catalog.", "directive.through", "tree recursive hierarchy ancestors descendants"},
	"mutation.basic": {
		"Create a record or change known fields by ID.",
		"Select the fields needed to verify the result and bind user input as variables.",
		"Guard writes against stale or missing rows where necessary.", "mutation.require mutation.revision", "insert update upsert delete create"},
	"mutation.require": {
		"Ship an order only if it is still paid.",
		"Bind expected to paid. A missing order or changed status fails the guarded write. Recheck the row before deciding what to do next.",
		"Keep the expected value in the mutation to avoid a race after a separate read.", "mutation.revision directive.atomic", "compare and swap match count exactly one guard conditional update"},
	"mutation.revision": {
		"Prevent lost updates or undo a specific edit.",
		"Read the revision before editing. Save with that token and retain the new token for a possible undo.",
		"Undo needs history. Resolve stale edits against a fresh read.", "directive.merge directive.history", "optimistic locking stale overwrite revision undo revert"},
	"mutation.restore": {
		"Bring back an archived row after an accidental soft delete.",
		"Use the row key with restore and verify that the record is visible again.",
		"Verify soft delete before relying on recovery.", "mutation.revision", "undelete recover deleted row archive"},
	"mutation.insert_conflict_get": {
		"Create a record if absent and otherwise keep the existing values.",
		"A matching email returns the existing user unchanged, including their original name.",
		"Supply one unambiguous unique key.", "mutation.basic directive.receipt", "get or create find existing conflict duplicate unique"},
}
