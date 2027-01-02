package catalog

import (
	"slices"

	"github.com/dosco/graphjin/core/v4/whereop"
)

type Feature struct {
	ID             string
	Kind           string
	Name           string
	Scope          string
	Summary        string
	Arguments      []FeatureArg
	AppliesTo      []string
	DialectSupport string
	Examples       []string
	CommonMistakes []string
	ReplacementFor []string
	SuggestedNext  []string
}

type FeatureArg struct {
	Name     string
	Type     string
	Required bool
	Values   []string
	Summary  string
}

func LanguageFeatures() []Feature {
	return cloneFeatures(languageFeatures)
}

func cloneFeatureArgs(in []FeatureArg) []FeatureArg {
	out := slices.Clone(in)
	for i := range out {
		out[i].Values = slices.Clone(in[i].Values)
	}
	return out
}

func cloneFeatures(in []Feature) []Feature {
	out := make([]Feature, len(in))
	copy(out, in)
	for i := range out {
		out[i].Arguments = cloneFeatureArgs(in[i].Arguments)
		out[i].AppliesTo = append([]string(nil), in[i].AppliesTo...)
		out[i].Examples = append([]string(nil), in[i].Examples...)
		out[i].CommonMistakes = append([]string(nil), in[i].CommonMistakes...)
		out[i].ReplacementFor = append([]string(nil), in[i].ReplacementFor...)
		out[i].SuggestedNext = append([]string(nil), in[i].SuggestedNext...)
	}
	return out
}

// Bindings pair with Examples by position. Keep identity, receipt and revision
// values illustrative. A reader must supply the real tokens at execution.
var languageBindings = map[string][]string{
	"directive.outcome":             {`{"state":"paid"}`, `{"state":"new"}`, `{"state":"paid","final":"shipped"}`},
	"directive.goal":                {`{"id":481}`, `{"order":481,"package":12}`, `{"id":481,"changes":{"status":"shipped"}}`, `{"id":481,"state":"paid"}`},
	"pattern.cursor":                {`{"products_cursor":null}`},
	"pattern.subscription":          {`{"cursor":null}`},
	"query_pattern.computed_filter": {`{"minimum":100}`},
	"directive.contract":            {`{"id":481}`},
	"directive.recover":             {`{"key":"close-pair-42"}`},
	"selector.as_of":                {`{"instant":"2026-01-01T00:00:00Z"}`},
	"directive.action":              {`{"id":481}`},
	"directive.fresh":               {`{"id":481}`},
	"directive.permissions":         {`{"id":481}`},
	"directive.history":             {`{"id":42,"seen":"<revision>"}`, `{"id":42,"instant":"2026-01-01T00:00:00Z"}`},
	"directive.merge":               {`{"id":42,"seen":"<revision>","patch":{"title":"Updated"}}`},
	"directive.receipt":             {`{"key":"save-order-481-1","id":481,"patch":{"status":"paid"}}`},
	"directive.object":              {`{"id":42}`},
	"directive.include":             {`{"showEmail":true}`},
	"directive.skip":                {`{"compact":true}`},
	"pattern.recursive":             {`{"id":42}`},
	"mutation.basic":                {"", `{"id":42}`},
	"mutation.require":              {`{"id":481,"expected":"paid"}`},
	"mutation.revision":             {`{"id":42,"seen":"<revision>","patch":{"title":"Updated"}}`, `{"id":42,"seen":"<revision>"}`},
	"mutation.restore":              {`{"id":42}`},
}

var languageFeatures = []Feature{
	{
		ID: "directive.outcome", Kind: "directive", Name: "@outcome", Scope: "query",
		Summary: "Explain a count or integer sum using its visible contributing rows. Compare two selections or investigate which rows can reach a desired state without performing writes. See go:impact_analysis for one edit across metrics, go:metric_history for historical changes, go:scenarios for alternative updates and go:feasibility for joint assignments, go:plan_evidence for the arithmetic, go:explore_objectives for revised limits and go:protect_objectives for remaining options.",
		Arguments: []FeatureArg{
			{Name: "at_least", Type: "integer", Summary: "Optional inclusive minimum for the current total. Use at most one bound on the directive."},
			{Name: "at_most", Type: "integer", Summary: "Optional inclusive maximum for the current total. The check reports met and the remaining gap."},
			{Name: "where", Type: "object", Summary: "Optional scalar comparisons on a root. The database evaluates the filter."},
			{Name: "as_of", Type: "scalar", Summary: "Select versions valid at this instant on a configured temporal table."},
			{Name: "want", Type: "object", Summary: "On one current root, check registered actions independently for each contributor."},
		},
		Examples: []string{
			`query Explain @outcome(at_least:100) { orders(where:{status:{eq:$state}}){sum_total} }`,
			`query Compare @outcome { allOrders:orders {sum_total} selected:orders(where:{status:{eq:$state}}){sum_total} }`,
			`query Options @outcome @budget(max_db_calls:80) { orders(where:{status:{eq:$state}},want:{status:$final}){count_id} }`,
		},
		CommonMistakes: []string{"Select one count of the primary key or one sum of a physical integer column per root. Compare the same measure and table using unique aliases. Use one consistent unit.", "Only @budget can accompany @outcome. Never supply limit, order_by, joins or pagination. The result needs every contributor, up to 1,000 per selection or 16 with want.", "Route summaries cannot authorize writes. A limited search is inconclusive. A route can reach a state without improving the measure. A change in contribution alone cannot establish causality."},
		DialectSupport: "SQLite, PostgreSQL, MySQL, MariaDB and SQL Server with one visible primary key.",
	},
	{
		ID: "directive.goal", Kind: "directive", Name: "@goal", Scope: "query",
		Summary: "Ask Core for a least-cost sequence of registered actions that reaches desired row values. Planning is read-only.",
		Arguments: []FeatureArg{
			{Name: "id", Type: "scalar", Required: true, Summary: "Primary key on each target root."},
			{Name: "want", Type: "object", Required: true, Summary: "Desired non-null scalar column values on that row."},
			{Name: "after", Type: "string", Summary: "Another root alias whose goal must hold before any action on this row."},
		},
		Examples: []string{
			`query Ship @goal { orders(id:$id, want:{status:"shipped"}) }`,
			`query Dispatch @goal {
  purchase: orders(id:$order, want:{status:"paid"}) @database(name:"east")
  box: packages(id:$package, want:{status:"packed"}, after:"purchase") @database(name:"west")
}`,
			`query Preview @goal @budget(max_db_calls:40) { orders(id:$id, want:$changes) }`,
			`query Transition @goal { orders(id:$id, want:{status:$state}) }`,
		},
		CommonMistakes: []string{"Use id and want on each root without a selection. Only @budget can accompany @goal. Omit after for independent targets. A plan never authorizes a write.", "Registered actions can use id or a single primary-key equality in where. Put equality guards in require. Keep id on the goal itself. Inspect reason on impossible or limited results. A limited search is inconclusive.", "After an interruption, direct the owner to the original approval in Reviews. Never resubmit the goal or replay a step."},
		DialectSupport: "Use SQLite, PostgreSQL, MySQL, MariaDB or SQL Server with transactional tables. Each approved step commits separately.",
	},
	{
		ID: "pattern.cursor", Kind: "query_pattern", Name: "Cursor pagination", Scope: "query",
		Summary:  "Use first and after with an explicit, stable order. Select the matching cursor alongside the list.",
		Examples: []string{`query Page { products(first: 3, after: $products_cursor, order_by: { id: asc }) { id name } products_cursor }`},
	},
	{
		ID: "pattern.order", Kind: "query_pattern", Name: "Order and limit rows", Scope: "query",
		Summary:  "Place order_by and limit on the selector being ranked. Include a unique key to break ties.",
		Examples: []string{`{ products(order_by: { price: desc, id: asc }, limit: 5) { id name price } }`},
	},
	{
		ID: "pattern.nested", Kind: "query_pattern", Name: "Nested relationships", Scope: "query",
		Summary:  "Select a related table inside its parent. GraphJin uses the relationship from the schema and applies each selector's filters and limits.",
		Examples: []string{`{ users(limit: 10, order_by: { id: asc }) { id products(limit: 3, order_by: { id: desc }) { id name } } }`},
	},
	{
		ID: "pattern.subscription", Kind: "query_pattern", Name: "Cursor subscription", Scope: "subscription",
		Summary:  "Subscribe to an ordered stream of new rows using a cursor on an increasing key.",
		Examples: []string{`subscription Messages { chats(first: 1, after: $cursor, order_by: { id: asc }) { id body } }`},
	},
	{
		ID: "query_pattern.computed_filter", Kind: "query_pattern", Name: "Computed-field filters", Scope: "query",
		Summary:  "Filter on a configured numeric computation with ordinary where comparisons and null checks. The caller needs read access to the input columns.",
		Examples: []string{`query Lines($minimum: Float!) { order_items(where: { total: { gte: $minimum } }) { id } }`},
	},
	{
		ID: "directive.contract", Kind: "directive", Name: "@contract", Scope: "query",
		Summary:  "Include a visible row's permission flags and configured data policies in extensions.contract.",
		Examples: []string{`query Edit @contract { orders(id: $id) { id status } }`},
	},
	{
		ID: "directive.explain", Kind: "directive", Name: "@explain", Scope: "operation",
		Summary:  "Compile and authorize a query or mutation, then return extensions.plan without executing roots.",
		Examples: []string{`query Orders @explain { orders { id } }`},
	},
	{
		ID: "directive.budget", Kind: "directive", Name: "@budget", Scope: "operation",
		Summary:   "Limit operation roots, GraphJin database calls or elapsed time in milliseconds.",
		Arguments: []FeatureArg{{Name: "max_roots", Type: "integer"}, {Name: "timeout_ms", Type: "integer"}, {Name: "max_db_calls", Type: "integer"}},
		Examples:  []string{`query Orders @budget(max_db_calls: 4, timeout_ms: 500) { orders { id } }`},
	},
	{
		ID: "directive.recover", Kind: "directive", Name: "@recover", Scope: "mutation",
		Summary:   "Commit roots with durable receipts. Replay the identical operation to resume. A registered compensating action can reverse earlier committed roots after a recorded precondition rejection. The coordinator and every write source require provisioned receipt storage.",
		Arguments: []FeatureArg{{Name: "key", Type: "string", Required: true}, {Name: "coordinator", Type: "string", Required: true}},
		Examples:  []string{`mutation Close @recover(key: $key, coordinator: "east") { a: orders(id: 1, require_one: true, update: {status:"closed"}) @database(name: "east") { id } b: orders(id: 2, require_one: true, update: {status:"closed"}) @database(name: "west") { id } }`},
	},
	{
		ID: "selector.as_of", Kind: "selector_arg", Name: "as_of", Scope: "query",
		Summary:  "Select intervals containing a point on a table with a configured validity range.",
		Examples: []string{`query Past { ledger(as_of: $instant) { id } }`},
	},
	{
		ID: "directive.action", Kind: "directive", Name: "@action", Scope: "mutation",
		Summary:  "Invoke one registered action with its declared arguments. The registered mutation determines its result and runs with the caller's permissions.",
		Examples: []string{`mutation Ship @action { shipOrder(id: $id) }`},
	},
	{
		ID: "directive.atomic", Kind: "directive", Name: "@atomic", Scope: "mutation",
		Summary:  "Run mutation roots in document order in one source transaction. Rolls back all roots on failure. Requires a transactional source and local tables.",
		Examples: []string{`mutation Close @atomic { first: orders(id: 1, require_one: true, update: {status: "closed"}) { id } second: orders(id: 2, require_one: true, update: {status: "closed"}) { id } }`},
	},
	{
		ID: "directive.fresh", Kind: "directive", Name: "@fresh", Scope: "query",
		Summary: "Bypass data cache reads and fills for this query, including joined sources.",

		Examples: []string{`query Latest @fresh { orders(id: $id) { id status } }`},
	},
	{
		ID: "directive.permissions", Kind: "directive", Name: "@permissions", Scope: "query",
		Summary: "Return the current row and extensions.permissions for one flat read by id. The mutation checks permissions again.",

		Examples: []string{`query Access @permissions { orders(id: $id) { id status } }`},
	},
	{
		ID: "directive.history", Kind: "directive", Name: "@history", Scope: "query",
		Summary:   "Read recorded fields for one currently visible row by primary key. Supply a revision token for extensions.history or an RFC3339 as_of time to return the latest audit snapshot as data.",
		Arguments: []FeatureArg{{Name: "revision", Type: "string"}, {Name: "as_of", Type: "RFC3339 string"}},
		Examples: []string{`query History @history(revision: $seen) { items(id: $id) { id title revision } }`,
			`query HistoricalTitle @history(as_of: $instant) { items(id: $id) { title } }`},
	},
	{
		ID: "directive.merge", Kind: "directive", Name: "@merge", Scope: "mutation",
		Summary:   "Merge if selected edited fields and their dependent groups are unchanged since base. Requires revision history. On conflict resolve the fields in errors[].extensions.fields.",
		Arguments: []FeatureArg{{Name: "base", Type: "string", Required: true}, {Name: "groups", Type: "[[string]]", Summary: "Lists of fields to compare together."}},
		Examples:  []string{`mutation Merge @merge(base: $seen) { items(id: $id, update: $patch) { id title revision } }`},
	},
	{
		ID: "directive.receipt", Kind: "directive", Name: "@receipt", Scope: "mutation",
		Summary:   "Use a provisioned single-source receipt store. Retry with the same authenticated identity, key, document and variables. A replay returns extensions.receipt without the original data.",
		Arguments: []FeatureArg{{Name: "key", Type: "string", Required: true}},
		Examples:  []string{`mutation Save @receipt(key: $key) { orders(id: $id, require_one: true, update: $patch) { id } }`},
	},
	{
		ID:      "directive.object",
		Kind:    "directive",
		Name:    "@object",
		Scope:   "selector",
		Summary: "Return a single object instead of an array and implicitly limit the selector to one row.",
		Examples: []string{
			`{ users(where: { id: { eq: $id } }) @object { id email } }`,
		},
		SuggestedNext: []string{"validate_where_clause", "execute_graphql"},
	},
	{
		ID:      "directive.through",
		Kind:    "directive",
		Name:    "@through",
		Scope:   "selector",
		Summary: "Disambiguate many-to-many joins or multiple foreign keys by naming the join table or FK column.",
		Arguments: []FeatureArg{
			{Name: "table", Type: "string", Summary: "Intermediate join table."},
			{Name: "column", Type: "string", Summary: "Foreign key column to follow."},
		},
		Examples: []string{
			`{ billofmaterials { product @through(column: "componentid") { name } } }`,
		},
		CommonMistakes: []string{"Guessing the FK path instead of asking the catalog for relationship items."},
		SuggestedNext:  []string{"query_catalog", "query_catalog(id)"},
	},
	{
		ID:        "directive.schema",
		Kind:      "directive",
		Name:      "@schema",
		Scope:     "selector",
		Summary:   "Route a selector to a specific database schema when names are ambiguous.",
		Arguments: []FeatureArg{{Name: "name", Type: "string", Required: true}},
		Examples:  []string{`{ users @schema(name: "tenant_a") { id email } }`},
	},
	{
		ID:        "directive.database",
		Kind:      "directive",
		Name:      "@database",
		Scope:     "schema_or_selector",
		Summary:   "Route a root read or write to a named source with a literal name. Give same-named roots distinct aliases. A nested selector must follow the configured relationship. In a schema definition this assigns the table to its source.",
		Arguments: []FeatureArg{{Name: "name", Type: "string", Required: true}},
		Examples:  []string{`query { east: orders @database(name: "east") { id } west: orders @database(name: "west") { id } }`, `type users @database(name: "warehouse") { id: ID! }`},
	},
	{
		ID:       "directive.include",
		Kind:     "directive",
		Name:     "@include",
		Scope:    "selector_or_field",
		Summary:  "Conditionally include a selector or field by role or variable.",
		Examples: []string{`query Details { users { id email @include(ifVar: $showEmail) } }`},
		Arguments: []FeatureArg{
			{Name: "ifRole", Type: "string", Summary: "Include when the current role matches."},
			{Name: "ifVar", Type: "string", Summary: "Include when the named variable is true."},
		},
	},
	{
		ID:       "directive.skip",
		Kind:     "directive",
		Name:     "@skip",
		Scope:    "selector_or_field",
		Summary:  "Conditionally skip a selector or field by role or variable.",
		Examples: []string{`query Compact { users { id email @skip(ifVar: $compact) } }`},
		Arguments: []FeatureArg{
			{Name: "ifRole", Type: "string", Summary: "Skip when the current role matches."},
			{Name: "ifVar", Type: "string", Summary: "Skip when the named variable is true."},
		},
	},
	{
		ID:       "directive.not_related",
		Kind:     "directive",
		Name:     "@notRelated",
		Scope:    "selector",
		Summary:  "Disable automatic relationship detection for a selector.",
		Examples: []string{`{ users { id products(limit: 3) @notRelated { id } } }`},
	},
	{
		ID:       "directive.cache_control",
		Kind:     "directive",
		Name:     "@cacheControl",
		Scope:    "operation",
		Summary:  "Set cache behavior for a query operation.",
		Examples: []string{`query Products @cacheControl(maxAge: 60) { products { id name } }`},
		Arguments: []FeatureArg{
			{Name: "maxAge", Type: "integer", Summary: "TTL in seconds."},
			{Name: "scope", Type: "string", Summary: "Cache scope."},
		},
	},
	{
		ID:             "directive.running",
		Kind:           "directive",
		Name:           "@running",
		Scope:          "field",
		Summary:        "Create a running aggregate while keeping each input row visible.",
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments: []FeatureArg{
			{Name: "aggregate", Type: "enum", Required: true, Values: []string{"sum", "avg", "count", "min", "max"}},
			{Name: "by", Type: "column|string|string[]", Summary: "Optional partition columns."},
			{Name: "orderBy", Type: "order_by", Required: true, Summary: "Deterministic row ordering."},
			{Name: "order", Type: "asc|desc", Summary: "Shorthand for ordering by the annotated field."},
		},
		AppliesTo: []string{"numeric_column", "ordered_rows"},
		Examples:  []string{`{ orders { account_id month total running_total: total @running(aggregate: sum, by: "account_id", orderBy: { month: asc }) } }`},
		CommonMistakes: []string{
			"Using plain aggregates when the original rows must remain visible.",
			"Omitting orderBy/order, which makes reporting rows nondeterministic.",
		},
		SuggestedNext: []string{"query_catalog", "validate_where_clause", "execute_graphql"},
	},
	{
		ID:             "directive.moving",
		Kind:           "directive",
		Name:           "@moving",
		Scope:          "field",
		Summary:        "Create a trailing moving aggregate over a fixed number of rows.",
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments: []FeatureArg{
			{Name: "aggregate", Type: "enum", Required: true, Values: []string{"sum", "avg", "count", "min", "max"}},
			{Name: "rows", Type: "integer", Required: true, Summary: "Positive trailing row count."},
			{Name: "by", Type: "column|string|string[]", Summary: "Optional partition columns."},
			{Name: "orderBy", Type: "order_by", Required: true},
			{Name: "order", Type: "asc|desc"},
		},
		AppliesTo:      []string{"numeric_column", "ordered_rows"},
		Examples:       []string{`{ orders { account_id month total moving_avg_total: total @moving(aggregate: avg, rows: 6, by: "account_id", orderBy: { month: asc }) } }`},
		SuggestedNext:  []string{"query_catalog", "validate_where_clause", "execute_graphql"},
		CommonMistakes: []string{"Using @moving without rows."},
	},
	{
		ID:             "directive.previous",
		Kind:           "directive",
		Name:           "@previous",
		Scope:          "field",
		Summary:        "Return the previous row value for period comparisons.",
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments: []FeatureArg{
			{Name: "by", Type: "column|string|string[]", Summary: "Optional partition columns."},
			{Name: "orderBy", Type: "order_by", Required: true},
			{Name: "order", Type: "asc|desc"},
		},
		Examples: []string{`{ orders { account_id month total previous_total: total @previous(by: "account_id", orderBy: { month: asc }) } }`},
	},
	{
		ID:             "directive.next",
		Kind:           "directive",
		Name:           "@next",
		Scope:          "field",
		Summary:        "Return the next row value for period comparisons.",
		Examples:       []string{`{ orders { account_id month total following: total @next(by: "account_id", orderBy: { month: asc }) } }`},
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments: []FeatureArg{
			{Name: "by", Type: "column|string|string[]"},
			{Name: "orderBy", Type: "order_by", Required: true},
			{Name: "order", Type: "asc|desc"},
		},
	},
	{
		ID:             "directive.first",
		Kind:           "directive",
		Name:           "@first",
		Scope:          "field",
		Summary:        "Return the first value in an ordered group.",
		Examples:       []string{`{ orders { account_id opening: total @first(by: "account_id", orderBy: { id: asc }) } }`},
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments:      []FeatureArg{{Name: "by", Type: "column|string|string[]"}, {Name: "orderBy", Type: "order_by", Required: true}, {Name: "order", Type: "asc|desc"}},
	},
	{
		ID:             "directive.last",
		Kind:           "directive",
		Name:           "@last",
		Scope:          "field",
		Summary:        "Return the last value in an ordered group.",
		Examples:       []string{`{ orders { account_id closing: total @last(by: "account_id", orderBy: { id: asc }) } }`},
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments:      []FeatureArg{{Name: "by", Type: "column|string|string[]"}, {Name: "orderBy", Type: "order_by", Required: true}, {Name: "order", Type: "asc|desc"}},
	},
	{
		ID:             "directive.rank",
		Kind:           "directive",
		Name:           "@rank",
		Scope:          "field",
		Summary:        "Rank rows inside an optional group.",
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments:      []FeatureArg{{Name: "by", Type: "column|string|string[]"}, {Name: "orderBy", Type: "order_by"}, {Name: "order", Type: "asc|desc", Required: true}},
		Examples:       []string{`{ orders { account_id total rank_by_total: total @rank(by: "account_id", order: desc) } }`},
	},
	{
		ID:             "directive.dense_rank",
		Kind:           "directive",
		Name:           "@denseRank",
		Scope:          "field",
		Summary:        "Dense-rank rows inside an optional group.",
		Examples:       []string{`{ orders { account_id total position: total @denseRank(by: "account_id", order: desc) } }`},
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments:      []FeatureArg{{Name: "by", Type: "column|string|string[]"}, {Name: "orderBy", Type: "order_by"}, {Name: "order", Type: "asc|desc", Required: true}},
	},
	{
		ID:             "directive.row_number",
		Kind:           "directive",
		Name:           "@rowNumber",
		Scope:          "field",
		Summary:        "Number rows inside an optional ordered group.",
		Examples:       []string{`{ orders { account_id id position: id @rowNumber(by: "account_id", order: asc) } }`},
		DialectSupport: "SQL databases with window-function support. MongoDB is unsupported.",
		Arguments:      []FeatureArg{{Name: "by", Type: "column|string|string[]"}, {Name: "orderBy", Type: "order_by"}, {Name: "order", Type: "asc|desc", Required: true}},
	},
	{
		ID:             "deprecated.window",
		Kind:           "deprecated_feature",
		Name:           "@window",
		Scope:          "field",
		Summary:        "Deprecated raw window directive. Use GraphJin analytics directives instead.",
		ReplacementFor: []string{"@window"},
		CommonMistakes: []string{"Using partition/frame/lag_/lead_ syntax copied from older examples."},
		Examples:       []string{`running_total: total @running(aggregate: sum, by: "account_id", orderBy: { month: asc })`},
		SuggestedNext:  []string{"query_catalog", "graphjin_repair"},
	},
	{
		ID:      "operator.filters",
		Kind:    "operator_set",
		Name:    "filter operators",
		Scope:   "where",
		Summary: "GraphJin where operators are typed by column shape.",
		// Kept out of Summary: Summary is search-indexed, and the full lists
		// pull this row into unrelated seed searches.
		Arguments: []FeatureArg{
			{Name: "numeric and date/timestamp columns", Values: whereop.FamilyOperators(whereop.Temporal)},
			{Name: "text columns", Values: whereop.FamilyOperators(whereop.Text)},
			{Name: "boolean and uuid columns", Values: whereop.FamilyOperators(whereop.Boolean)},
			{Name: "json columns", Values: whereop.FamilyOperators(whereop.JSON)},
			{Name: "array columns", Values: whereop.FamilyOperators(whereop.Array)},
			{Name: "spatial columns", Values: whereop.FamilyOperators(whereop.Geometry)},
		},
		Examples: []string{
			`where: { price: { gt: 50 }, name: { ilike: "%shoe%" }, id: { in: [1, 2, 3] } }`,
			`where: { created_at: { gte: "2025-01-01", lt: "2026-01-01" } }`,
		},
		CommonMistakes: []string{
			"in/nin require arrays even for one value.",
			"There is no between operator; express a range as two bounds, e.g. { gte: a, lt: b }.",
			"Numeric operators need numbers (or numeric strings); boolean operators need true/false.",
		},
		SuggestedNext: []string{"query_catalog", "validate_where_clause"},
	},
	{
		ID:      "pattern.aggregate",
		Kind:    "query_pattern",
		Name:    "database aggregate",
		Scope:   "query",
		Summary: "Compute aggregates in the database using native GraphJin fields or the supported Hasura-compatible aggregate query shape.",
		Examples: []string{
			`{ products { count_id sum_price avg_price min_price max_price } }`,
			`{ products_aggregate(where: { active: { eq: true } }) { aggregate { count sum { price } avg { price } min { price } max { price } } } }`,
		},
		CommonMistakes: []string{
			"Hasura-compatible nodes, count(columns:/distinct:), inner aliases, and subscription roots are not supported.",
		},
	},
	{
		ID:      "pattern.grouped_summary",
		Kind:    "query_pattern",
		Name:    "grouped summary",
		Scope:   "query",
		Summary: "Use distinct plus aggregate fields for one-row-per-group summaries; group_by does not exist.",
		Examples: []string{
			`{ orders(distinct: [account_id]) { account_id count_id sum_total } }`,
		},
		CommonMistakes: []string{"Trying to use group_by."},
	},
	{
		ID:      "pattern.expression_aggregate",
		Kind:    "query_pattern",
		Name:    "expression aggregate",
		Scope:   "query",
		Summary: "Use aggregate expr trees for arithmetic metrics such as revenue, margins, ratios, and weighted sums. A column of a related table is its table and column joined by a dot, such as products.price.",
		Examples: []string{
			`{ order_items { revenue: sum(expr: { mul: [unit_price, quantity] }) } }`,
			`{ order_items { revenue: sum(expr: { mul: [quantity, products.price] }) } }`,
		},
	},
	{
		ID:      "pattern.recursive",
		Kind:    "query_pattern",
		Name:    "recursive relationship query",
		Scope:   "query",
		Summary: "Use find: parents or find: children on self-referencing tables.",
		Examples: []string{
			`{ comments(find: "children", where: { id: { eq: $id } }) { id body } }`,
		},
	},
	{
		ID:      "mutation.basic",
		Kind:    "mutation_pattern",
		Name:    "insert/update/upsert/delete",
		Scope:   "mutation",
		Summary: "GraphJin mutations use insert, update, upsert, and delete arguments on table selectors.",
		Examples: []string{
			`mutation { users(insert: { email: "a@example.com" }) { id email } }`,
			`mutation { users(id: $id, update: { name: "Ada" }) { id name } }`,
		},
	},
	{
		ID:      "mutation.require",
		Kind:    "mutation_pattern",
		Name:    "require / require_one",
		Scope:   "mutation",
		Summary: "Require exactly one eligible row for an update or delete. Add require with an inline where filter to check stored values in the same write.",
		Arguments: []FeatureArg{
			{Name: "require", Type: "where input", Summary: "A condition combined with the id or where selector and the configured write rules."},
			{Name: "require_one", Type: "boolean", Summary: "Set to true to require exactly one row without adding a condition."},
		},
		Examples: []string{
			`mutation { orders(id: $id, require: {status: {eq: $expected}}, update: {status: "shipped"}) { id status } }`,
		},
		DialectSupport: "ClickHouse rejects this check. Cassandra requires a complete key and standalone MongoDB requires an exact scalar ID. Keep the guard if a request fails.",
	},
	{
		ID:      "mutation.revision",
		Kind:    "mutation_pattern",
		Name:    "if_revision / undo",
		Scope:   "mutation",
		Summary: "On a revision-enabled table, read the token and supply it for a single keyed update. Undo uses the current token and requires recorded history. Both operations return a new revision when selected. On conflict reread and reconcile.",
		Arguments: []FeatureArg{
			{Name: "if_revision", Type: "string", Summary: "Revision from the row that was edited."},
			{Name: "undo", Type: "string", Summary: "Revision produced by the edit to reverse."},
		},
		Examples: []string{
			`mutation { items(id: $id, if_revision: $seen, update: $patch) { id revision } }`,
			`mutation { items(id: $id, undo: $seen) { id revision } }`,
		},
	},
	{
		ID:             "mutation.restore",
		Kind:           "mutation_pattern",
		Name:           "soft delete / restore",
		Scope:          "mutation",
		Summary:        "On a table with a soft delete policy, delete hides the row and restore makes it visible again. Both require delete permission. Verify the policy before deleting.",
		Arguments:      []FeatureArg{{Name: "restore", Type: "boolean", Summary: "Use true with the archived row's key."}},
		Examples:       []string{`mutation { items(id: $id, restore: true) { id } }`},
		DialectSupport: "Separate from revision history. ClickHouse does not support this policy.",
	},
	{
		ID:      "mutation.insert_conflict_get",
		Kind:    "mutation_pattern",
		Name:    "insert or get existing row",
		Scope:   "mutation",
		Summary: "Use on_conflict: get on a single insert to return the unchanged existing row for exactly one inferred supplied unique key. This is not an upsert and never updates the row.",
		Examples: []string{
			`mutation { users(insert: { email: "a@example.com", name: "Submitted" }, on_conflict: get) { id email name } }`,
		},
	},
}
