package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/whereop"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
)

const errNoDB = "No databases have been configured yet. " +
	"Use the discover_databases tool to find available databases, " +
	"then update_current_config to set up a connection."

// requireDB checks that GraphJin is initialized with a usable schema.
// Returns an error result if not ready, or nil if ready to proceed.
func (ms *mcpServer) requireDB() *mcp.CallToolResult {
	if ms.service.gj() == nil || !ms.service.gj().SchemaReady() {
		return mcp.NewToolResultError(errNoDB)
	}
	return nil
}

// registerSchemaTools registers the catalog-first schema action tools.
func (ms *mcpServer) registerSchemaTools() {
	// validate_where_clause - Validate where clause syntax and type compatibility
	ms.srv.AddTool(mcp.NewTool(
		"validate_where_clause",
		mcp.WithDescription("Validate a where clause for syntax and type compatibility. "+
			"Checks that operators match column types and returns detailed error messages with suggestions. "+
			"Use this to verify your filter logic before including it in a full query."),
		mcp.WithString("table",
			mcp.Required(),
			mcp.Description("Table name to validate against"),
		),
		mcp.WithObject("where",
			mcp.Required(),
			mcp.Description("The where clause object to validate (for example: { price: { gt: 50 } }). "+
				"Legacy callers may still pass a JSON string."),
		),
		mcp.WithString("database",
			mcp.Description("Optional database name. Omit to search all databases."),
		),
	), ms.handleValidateWhereClause)
}

// AggregationInfo describes available aggregation functions for a table
type AggregationInfo struct {
	Available   []string `json:"available"`
	Usage       string   `json:"usage"`
	Limitations []string `json:"limitations,omitempty"`
}

// TableSchemaWithAggregations extends TableSchema with aggregation information
type TableSchemaWithAggregations struct {
	*core.TableSchema
	Aggregations   AggregationInfo `json:"aggregations"`
	ExampleQueries []ExampleQuery  `json:"example_queries,omitempty"`
}

// ExampleQuery represents an example GraphQL query for a table
type ExampleQuery struct {
	Description string `json:"description"`
	Query       string `json:"query"`
}

// generateAggregations creates the list of available aggregation functions based on column types
func generateAggregations(schema *core.TableSchema) AggregationInfo {
	var available []string

	for _, col := range schema.Columns {
		// All columns support count
		available = append(available, fmt.Sprintf("count_%s", col.Name))

		if col.Array {
			continue
		}
		switch whereop.Classify(col.Type, false) {
		case whereop.Numeric:
			// Keys are numeric but summing or averaging them means nothing.
			if !col.PrimaryKey && col.ForeignKey == "" {
				available = append(available,
					fmt.Sprintf("sum_%s", col.Name),
					fmt.Sprintf("avg_%s", col.Name),
				)
			}
			available = append(available,
				fmt.Sprintf("min_%s", col.Name),
				fmt.Sprintf("max_%s", col.Name),
			)
		case whereop.Temporal:
			// Earliest / latest: min and max work on any ordered type.
			available = append(available,
				fmt.Sprintf("min_%s", col.Name),
				fmt.Sprintf("max_%s", col.Name),
			)
		}
	}

	return AggregationInfo{
		Available: available,
		Usage: fmt.Sprintf(
			"Single column: { %s { count_id sum_<numeric_col> avg_<numeric_col> } }. "+
				"Arithmetic across columns (revenue, margin, ratios): "+
				"{ %s { revenue: sum(expr: { mul: [col_a, col_b] }) } }. "+
				"For metric-by-dimension shape (revenue by category, etc.) root at the dimension table; inspect query_pattern catalog rows for examples. "+
				"On compile error, inspect errors[].extensions.graphjin_repair and the relevant catalog rows before retrying.",
			schema.Name, schema.Name),
		Limitations: aggregationLimitations(),
	}
}

// aggregationLimitations enumerates the known compose-failures small
// models might otherwise retry blindly. Static — same list for every
// table. Each entry pairs the constraint with how to detect/repair it,
// so the response is self-describing rather than requiring the agent to
// hit the failure first.
func aggregationLimitations() []string {
	return []string{
		"In a grouped selection, order_by must target an aggregate field or alias (order_by: { sum_price: desc }, or a sum(expr:) alias) or the grouping dimension — ordering by a raw ungrouped column pulls that column into GROUP BY and changes the grouping.",
		"Aggregates at non-root nested levels work but the GROUP BY happens at the root selection only. distinct: dedupes rows; it does not bucket.",
		"Nesting a join through a column that is not in distinct: of an aggregating select is rejected at compile time — root at the dimension table instead and inspect metric_by_dimension query_pattern catalog rows.",
		"Recursive (find:) selections cannot contain aggregate fields at the same level — fold via parent if needed.",
		"MongoDB does not support expression aggregates (sum(expr:)) in the v1 driver — fall back to per-column aggregates.",
	}
}

// generateExampleQueries creates example GraphQL queries for a table
func generateExampleQueries(schema *core.TableSchema) []ExampleQuery {
	var examples []ExampleQuery
	name := schema.Name

	// Collect column names for the basic query (up to 5)
	var colNames []string
	for _, col := range schema.Columns {
		colNames = append(colNames, col.Name)
		if len(colNames) >= 5 {
			break
		}
	}
	colList := "id"
	if len(colNames) > 0 {
		colList = strings.Join(colNames, " ")
	}

	// 1. Basic fetch
	examples = append(examples, ExampleQuery{
		Description: fmt.Sprintf("Fetch %s with limit", name),
		Query:       fmt.Sprintf("{ %s(limit: 10) { %s } }", name, colList),
	})

	// 2. Relationship join (if any relationships exist)
	allRels := append(schema.Relationships.Outgoing, schema.Relationships.Incoming...)
	if len(allRels) > 0 {
		rel := allRels[0]
		examples = append(examples, ExampleQuery{
			Description: fmt.Sprintf("Fetch %s with related %s", name, rel.Table),
			Query:       fmt.Sprintf("{ %s(limit: 10) { %s %s { id } } }", name, colList, rel.Table),
		})
	}

	// 3. Aggregation (if numeric columns exist)
	for _, col := range schema.Columns {
		normalizedType := normalizeColumnType(col.Type)
		if normalizedType == "numeric" {
			examples = append(examples, ExampleQuery{
				Description: fmt.Sprintf("Aggregate %s statistics", name),
				Query:       fmt.Sprintf("{ %s { count_id sum_%s avg_%s } }", name, col.Name, col.Name),
			})
			break
		}
	}

	return examples
}

// getNamespace returns the configured namespace
func (ms *mcpServer) getNamespace() string {
	if ms.service.namespace != nil {
		return *ms.service.namespace
	}
	return ""
}

// WorkflowGuide contains the recommended workflow for using GraphJin MCP tools
type WorkflowGuide struct {
	QueryWorkflow    []string          `json:"query_workflow"`
	MutationWorkflow []string          `json:"mutation_workflow"`
	Tips             []string          `json:"tips"`
	QueryPatterns    []QueryPattern    `json:"query_patterns,omitempty"`
	ToolSequences    map[string]string `json:"tool_sequences"`
}

// EnhancedError represents an error with recovery suggestions
type EnhancedError struct {
	Message     string `json:"message"`
	Suggestion  string `json:"suggestion,omitempty"`
	RelatedTool string `json:"related_tool,omitempty"`
	// Kind, Table, Column are populated by enhanceExecError when the
	// error came from SQL execution and the dialect was identifiable.
	// Consumers can switch on Kind without parsing the prose.
	Kind   string `json:"kind,omitempty"`
	Table  string `json:"table,omitempty"`
	Column string `json:"column,omitempty"`
	// Hint carries a structured rewrite when the schema cross-check
	// detects that the error is misleading (e.g. column actually exists
	// on the table but was dropped by a CTE projection).
	Hint string `json:"hint,omitempty"`
}

// enhanceError adds helpful suggestions to common error messages
func enhanceError(errMsg, currentTool string) string {
	enhanced := EnhancedError{Message: errMsg}

	// Pattern matching for common errors
	switch {
	case contains(errMsg, "@through"):
		enhanced.Suggestion = "@through(table:) takes the name of an intermediate join table (for many-to-many). @through(column:) takes the name of the FK column to follow when the parent has multiple foreign keys to the same target table — for composite FKs, naming any one column of the composite is sufficient. Check the spelling of the table or column name."
		enhanced.RelatedTool = "query_catalog"
	case contains(errMsg, "table not found", "unknown table", "does not exist", "no such table", "table doesn't exist"):
		enhanced.Suggestion = "Check spelling or use query_catalog(where: {kind: {eq: 'table'}}) to see available tables. The table may exist in a different database - filter by database if needed."
		enhanced.RelatedTool = "query_catalog"
	case contains(errMsg, "column not found", "unknown column", "column does not exist", "no such column", "unknown field"):
		enhanced.Suggestion = "Check spelling or use query_catalog(where: {kind: {eq: 'column'}}) to see available columns"
		enhanced.RelatedTool = "query_catalog"
	case contains(errMsg, "invalid operator", "unknown operator", "unsupported operator"):
		enhanced.Suggestion = "Use query_catalog(where: {kind: {eq: 'operator_set'}}) to see valid operators for each type"
		enhanced.RelatedTool = "query_catalog"
	case contains(errMsg, "syntax error", "parse error", "unexpected"):
		enhanced.Suggestion = "Check query_catalog language-feature and query-pattern items for correct syntax"
		enhanced.RelatedTool = "query_catalog"
	case contains(errMsg, "permission", "access denied", "not allowed"):
		enhanced.Suggestion = "Check if mutations are enabled in config or if the operation requires authentication"
		enhanced.RelatedTool = ""
	default:
		// No enhancement for unrecognized errors
		return errMsg
	}

	data, err := json.Marshal(enhanced)
	if err != nil {
		return errMsg
	}
	return string(data)
}

// contains checks if the message contains any of the substrings (case-insensitive)
func contains(msg string, substrs ...string) bool {
	msgLower := stringToLower(msg)
	for _, s := range substrs {
		if stringContains(msgLower, stringToLower(s)) {
			return true
		}
	}
	return false
}

// stringToLower converts a string to lowercase
func stringToLower(s string) string {
	result := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		result[i] = c
	}
	return string(result)
}

// stringContains checks if s contains substr
func stringContains(s, substr string) bool {
	return len(substr) <= len(s) && (s == substr || len(substr) == 0 ||
		(len(substr) <= len(s) && findSubstring(s, substr) >= 0))
}

// findSubstring finds the index of substr in s, returns -1 if not found
func findSubstring(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// WhereValidationResult represents the result of where clause validation
type WhereValidationResult struct {
	Valid          bool                      `json:"valid"`
	Errors         []WhereValidationError    `json:"errors,omitempty"`
	Warnings       []string                  `json:"warnings,omitempty"`
	CompilerErrors []string                  `json:"compiler_errors,omitempty"`
	ValidatedBy    string                    `json:"validated_by,omitempty"`
	ExampleQuery   string                    `json:"example_query,omitempty"`
	ColumnInfo     map[string]ColumnTypeInfo `json:"column_info,omitempty"`
}

// WhereValidationError represents a single validation error
type WhereValidationError struct {
	Path       string `json:"path"`
	Error      string `json:"error"`
	Message    string `json:"message"`
	ColumnType string `json:"column_type,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

// ColumnTypeInfo provides information about a column's type and valid operators
type ColumnTypeInfo struct {
	Type           string   `json:"type"`
	ValidOperators []string `json:"valid_operators"`
}

// handleValidateWhereClause validates a where clause for syntax and type compatibility
func (ms *mcpServer) handleValidateWhereClause(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if err := ms.requireDB(); err != nil {
		return err, nil
	}
	args := req.GetArguments()
	table, _ := args["table"].(string)
	rawWhere, hasWhere := args["where"]
	database, _ := args["database"].(string)

	if table == "" {
		return mcp.NewToolResultError("table name is required"), nil
	}
	if !hasWhere || rawWhere == nil {
		return mcp.NewToolResultError("where clause is required"), nil
	}

	// Get table schema. A table the caller may not read reads as missing.
	schema, err := ms.service.gj().GetTableSchemaFor(ctx, database, table)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("failed to get schema for table '%s': %v", table, err)), nil
	}

	// Build column info map
	columnTypes := make(map[string]core.ColumnInfo)
	for _, col := range schema.Columns {
		columnTypes[col.Name] = col
	}

	role, allowed := ms.service.gj().DiscoveryRole(ctx)
	if !allowed {
		return mcp.NewToolResultError("table not found"), nil
	}
	if core.HasSourceAccessRestriction(ctx) {
		table, database = schema.Name, schema.Database
	}
	compileResult := ms.validateWhereClauseByCompilation(table, database, rawWhere, schema, role)
	whereData := compileResult.WhereData
	err = compileResult.ParseErr
	if err != nil {
		// Return parse error
		result := WhereValidationResult{
			Valid: false,
			Errors: []WhereValidationError{
				{
					Path:       "",
					Error:      "parse_error",
					Message:    fmt.Sprintf("Failed to parse where clause: %v", err),
					Suggestion: "Pass the where clause as an object like { price: { gt: 50 } }, or as a valid JSON string for legacy callers.",
				},
			},
		}
		return ms.toolResultJSON("validate_where_clause", args, result)
	}

	// Validate the where clause with the lightweight advisory validator.
	var errors []WhereValidationError
	if whereData != nil {
		errors = validateWhereClause(whereData, columnTypes, "")
	}
	for _, compilerErr := range compileResult.CompilerErrors {
		errors = append(errors, WhereValidationError{
			Path:       "",
			Error:      "compiler_error",
			Message:    compilerErr,
			Suggestion: "Inspect query_catalog for valid columns and relationships, then use errors[].extensions.graphjin_repair before retrying.",
		})
	}

	// Build column info for response
	columnInfo := make(map[string]ColumnTypeInfo)
	for name, col := range columnTypes {
		columnInfo[name] = ColumnTypeInfo{
			Type:           col.Type,
			ValidOperators: getValidOperators(col.Type, col.Array),
		}
	}

	result := WhereValidationResult{
		Valid:          len(errors) == 0,
		Errors:         errors,
		Warnings:       compileResult.Warnings,
		CompilerErrors: compileResult.CompilerErrors,
		ValidatedBy:    "compiler",
		ExampleQuery:   compileResult.ExampleQuery,
		ColumnInfo:     columnInfo,
	}
	return ms.toolResultJSON("validate_where_clause", args, result)
}

type whereCompileValidationResult struct {
	WhereData      map[string]any
	WhereLiteral   string
	ParseErr       error
	ExampleQuery   string
	CompilerErrors []string
	Warnings       []string
}

func (ms *mcpServer) validateWhereClauseByCompilation(table, database string, rawWhere any, schema *core.TableSchema, role string) whereCompileValidationResult {
	var result whereCompileValidationResult

	whereData, whereLiteral, err := parseWhereClauseInput(rawWhere)
	if err != nil {
		result.ParseErr = err
		return result
	}
	result.WhereData = whereData
	result.WhereLiteral = whereLiteral

	field := validationSelectField(schema)
	query, err := buildWhereValidationQuery(table, database, whereLiteral, field)
	if err != nil {
		result.ParseErr = err
		return result
	}
	result.ExampleQuery = query

	if ms == nil || ms.service == nil || ms.service.gj() == nil {
		result.CompilerErrors = append(result.CompilerErrors, "GraphJin compiler is not initialized")
		return result
	}

	var exp *core.QueryExplanation
	if database != "" {
		exp, err = ms.service.gj().ExplainQueryForDatabase(database, query, nil, role)
	} else {
		exp, err = ms.service.gj().ExplainQuery(query, nil, role)
	}
	if err != nil {
		result.CompilerErrors = append(result.CompilerErrors, err.Error())
		return result
	}
	if exp != nil && len(exp.Errors) != 0 {
		result.CompilerErrors = append(result.CompilerErrors, exp.Errors...)
	}
	if database != "" && !strings.Contains(query, "@database") {
		result.Warnings = append(result.Warnings, "database was used for schema lookup; compile validation follows GraphJin's configured database routing for the generated query")
	}
	return result
}

func parseWhereClauseInput(value any) (map[string]any, string, error) {
	switch v := value.(type) {
	case map[string]any:
		literal, err := graphQLInputLiteral(v)
		if err != nil {
			return nil, "", err
		}
		return v, literal, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return nil, "", fmt.Errorf("empty where clause")
		}
		var whereData map[string]any
		if err := json.Unmarshal([]byte(trimmed), &whereData); err == nil {
			literal, err := graphQLInputLiteral(whereData)
			if err != nil {
				return nil, "", err
			}
			return whereData, literal, nil
		} else if looksLikeMalformedJSONObject(trimmed) {
			return nil, "", err
		}
		if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
			return nil, "", fmt.Errorf("where literal must be an object")
		}
		return nil, trimmed, nil
	default:
		return nil, "", fmt.Errorf("unsupported where clause type %T", value)
	}
}

func looksLikeMalformedJSONObject(value string) bool {
	if !strings.HasPrefix(value, "{") {
		return false
	}
	rest := strings.TrimLeft(value[1:], " \t\r\n")
	return strings.HasPrefix(rest, `"`)
}

func graphQLInputLiteral(value any) (string, error) {
	value = catalogJSONAny(value)
	switch v := value.(type) {
	case nil:
		return "null", nil
	case string:
		return catalogQuote(v), nil
	case bool:
		if v {
			return "true", nil
		}
		return "false", nil
	case float64:
		return fmt.Sprintf("%v", v), nil
	case []any:
		items := make([]string, 0, len(v))
		for _, item := range v {
			literal, err := graphQLInputLiteral(item)
			if err != nil {
				return "", err
			}
			items = append(items, literal)
		}
		return "[" + strings.Join(items, ", ") + "]", nil
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			if !catalogValidName(key) {
				return "", fmt.Errorf("unsupported where field %q", key)
			}
			literal, err := graphQLInputLiteral(v[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, key+": "+literal)
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	default:
		return "", fmt.Errorf("unsupported where value %T", value)
	}
}

func validationSelectField(schema *core.TableSchema) string {
	if schema == nil {
		return ""
	}
	if schema.PrimaryKey != "" {
		return schema.PrimaryKey
	}
	for _, col := range schema.Columns {
		if !col.Array {
			return col.Name
		}
	}
	if len(schema.Columns) != 0 {
		return schema.Columns[0].Name
	}
	return ""
}

func buildWhereValidationQuery(table, database, whereLiteral, field string) (string, error) {
	if !catalogValidName(table) {
		return "", fmt.Errorf("unsupported table name %q", table)
	}
	if !catalogValidName(field) {
		return "", fmt.Errorf("no selectable scalar field found for table %q", table)
	}
	directive := ""
	if database != "" {
		directive = fmt.Sprintf(" @database(name: %s)", catalogQuote(database))
	}
	return fmt.Sprintf("query __gj_validate_where { %s(where: %s, limit: 1)%s { %s } }", table, whereLiteral, directive, field), nil
}

// validateWhereClause recursively validates a where clause structure
func validateWhereClause(where map[string]any, columnTypes map[string]core.ColumnInfo, path string) []WhereValidationError {
	var errors []WhereValidationError

	// Logical operators
	logicalOps := map[string]bool{"and": true, "or": true, "not": true}

	whereKeys := make([]string, 0, len(where))
	for key := range where {
		whereKeys = append(whereKeys, key)
	}
	sort.Strings(whereKeys)
	for _, key := range whereKeys {
		value := where[key]
		currentPath := key
		if path != "" {
			currentPath = path + "." + key
		}

		// Handle logical operators
		if logicalOps[key] {
			switch v := value.(type) {
			case []any:
				// and/or with array of conditions
				for i, item := range v {
					if itemMap, ok := item.(map[string]any); ok {
						errors = append(errors, validateWhereClause(itemMap, columnTypes, fmt.Sprintf("%s[%d]", currentPath, i))...)
					}
				}
			case map[string]any:
				// not with single condition, or or with object
				errors = append(errors, validateWhereClause(v, columnTypes, currentPath)...)
			}
			continue
		}

		// Handle column conditions
		col, colExists := columnTypes[key]
		if !colExists {
			// Check if this might be a nested relationship
			// We'll skip validation for potential relationship filters
			if valueMap, ok := value.(map[string]any); ok {
				// Check if any key looks like an operator
				hasOperator := false
				for k := range valueMap {
					if isOperator(k) {
						hasOperator = true
						break
					}
				}
				if !hasOperator {
					// Likely a relationship filter, skip
					continue
				}
			}

			errors = append(errors, WhereValidationError{
				Path:       currentPath,
				Error:      "unknown_column",
				Message:    fmt.Sprintf("Column '%s' does not exist in table", key),
				Suggestion: "Check column name spelling or use query_catalog(where: {kind: {eq: 'column'}}) to see available columns",
			})
			continue
		}

		// Validate operator and value type
		if valueMap, ok := value.(map[string]any); ok {
			colErrors := validateColumnOperators(valueMap, col, currentPath)
			errors = append(errors, colErrors...)
		}
	}

	return errors
}

// isOperator returns true if the string is a known GraphJin operator
func isOperator(s string) bool {
	return canonicalWhereOperator(s) != ""
}

func canonicalWhereOperator(op string) string {
	return whereop.Canonical(op)
}

// validateColumnOperators validates operators and values for a column
func validateColumnOperators(operators map[string]any, col core.ColumnInfo, path string) []WhereValidationError {
	var errors []WhereValidationError

	validOps := getValidOperators(col.Type, col.Array)
	normalizedType := string(whereop.Classify(col.Type, col.Array))

	opKeys := make([]string, 0, len(operators))
	for op := range operators {
		opKeys = append(opKeys, op)
	}
	sort.Strings(opKeys)
	for _, op := range opKeys {
		value := operators[op]
		opPath := path + "." + op
		canonicalOp, allowed := whereop.Allowed(op, col.Type, col.Array)
		if canonicalOp == "" {
			errors = append(errors, WhereValidationError{
				Path:       opPath,
				Error:      "unknown_operator",
				Message:    fmt.Sprintf("'%s' is not a GraphJin where operator", op),
				ColumnType: col.Type,
				Suggestion: fmt.Sprintf("Valid operators for %s: %v. Express a range as two bounds, e.g. { gte: a, lt: b }.", col.Type, validOps),
			})
			continue
		}
		if !allowed {
			errors = append(errors, WhereValidationError{
				Path:       opPath,
				Error:      "invalid_operator",
				Message:    fmt.Sprintf("Operator '%s' is not valid for column type '%s'", op, col.Type),
				ColumnType: col.Type,
				Suggestion: fmt.Sprintf("Valid operators for %s: %v", col.Type, validOps),
			})
			continue
		}

		// Validate value type matches operator expectations
		valueErr := validateOperatorValue(canonicalOp, value, normalizedType, opPath)
		if valueErr != nil {
			errors = append(errors, *valueErr)
		}
	}

	return errors
}

// validateOperatorValue checks that the value type is appropriate for the operator and column type
func validateOperatorValue(op string, value any, colType string, path string) *WhereValidationError {
	// Handle is_null specially - must be boolean
	if op == "is_null" {
		if _, ok := value.(bool); !ok {
			return &WhereValidationError{
				Path:       path,
				Error:      "type_mismatch",
				Message:    fmt.Sprintf("Operator 'is_null' expects boolean value, got %T", value),
				ColumnType: colType,
				Suggestion: "Use: { is_null: true } or { is_null: false }",
			}
		}
		return nil
	}

	// Handle in/nin - must be arrays
	if op == "in" || op == "nin" {
		if _, ok := value.([]any); !ok {
			return &WhereValidationError{
				Path:       path,
				Error:      "type_mismatch",
				Message:    fmt.Sprintf("Operator '%s' expects array value, got %T", op, value),
				ColumnType: colType,
				Suggestion: fmt.Sprintf("Use: { %s: [value1, value2, ...] }", op),
			}
		}
		return nil
	}

	// Validate numeric operators require numeric values
	numericOps := map[string]bool{"gt": true, "gte": true, "lt": true, "lte": true}
	if numericOps[op] && colType == "numeric" {
		switch v := value.(type) {
		case float64, int, int64:
			// Valid
		case string:
			// Large integers and decimals are often passed as strings to keep
			// their precision; only reject strings that are not numbers.
			if _, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				break
			}
			return &WhereValidationError{
				Path:       path,
				Error:      "type_mismatch",
				Message:    fmt.Sprintf("Operator '%s' expects a numeric value, got %q", op, v),
				ColumnType: colType,
				Suggestion: fmt.Sprintf("Use a number: { %s: 50 } not { %s: \"50\" }", op, op),
			}
		}
	}

	// Validate text operators require string values
	textOps := map[string]bool{
		"like": true, "nlike": true, "ilike": true, "nilike": true,
		"regex": true, "nregex": true, "iregex": true, "niregex": true,
		"similar": true, "nsimilar": true,
	}
	if textOps[op] {
		if _, ok := value.(string); !ok {
			return &WhereValidationError{
				Path:       path,
				Error:      "type_mismatch",
				Message:    fmt.Sprintf("Operator '%s' expects string value, got %T", op, value),
				ColumnType: colType,
				Suggestion: fmt.Sprintf("Use a string: { %s: \"pattern\" }", op),
			}
		}
	}

	// Validate boolean column with eq/neq requires boolean value
	if colType == "boolean" && (op == "eq" || op == "neq") {
		if _, ok := value.(bool); !ok {
			return &WhereValidationError{
				Path:       path,
				Error:      "type_mismatch",
				Message:    fmt.Sprintf("Boolean column with '%s' expects boolean value, got %T", op, value),
				ColumnType: colType,
				Suggestion: fmt.Sprintf("Use: { %s: true } or { %s: false }", op, op),
			}
		}
	}

	return nil
}
