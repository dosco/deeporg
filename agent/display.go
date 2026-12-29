package agent

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"golang.org/x/text/currency"
)

// Display hints. A reply carries markdown and raw rows, and a GUI had to
// guess which numbers were money, which column named the rows and whether a
// chart fits. The engine knows: the compiled query and the schema say which
// field is a key, a reference, a measure or a time. A hint is built from
// those facts and the rows of the query the answer rests on, never from the
// model's prose, and the model never sees it.

const maxDisplayRows = 50

// DisplayHint lays out one result root.
type DisplayHint struct {
	// Question is the delegated question the data answers, on a lead reply.
	Question string `json:"question,omitempty"`
	Root     string `json:"root"`
	// Kind suggests a form: value (one number), bar (one label against one
	// measure), line (measures over time) or table.
	Kind string `json:"kind"`
	// Label is the path of the column that names each bar.
	Label   string          `json:"label,omitempty"`
	Columns []DisplayColumn `json:"columns"`
	// Rows are the root's rows, at most maxDisplayRows; RowCount is how many
	// the query returned.
	Rows      []any `json:"rows"`
	RowCount  int   `json:"row_count"`
	Truncated bool  `json:"truncated,omitempty"`
}

// DisplayColumn is a field of the rows, named by its path inside a row.
type DisplayColumn struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Role      string `json:"role"`
	Aggregate string `json:"aggregate,omitempty"`
	// Unit preserves the schema unit across aliases. "number" prevents a
	// misleading alias from changing the scale of a plain measure.
	Unit string `json:"unit,omitempty"`
}

// Treat a scale as a schema convention, not a guess from a value or a
// business metric. A three-letter suffix on its own can also be an ordinary
// word (e.g. "all"), so only read a code alongside an explicit unit.
var moneySuffix = regexp.MustCompile(`(?:^|_)(?:([a-z]{3})_)?(cents|pence|minor_units|major_units)$`)

func displayUnit(c core.ResultColumn) string {
	source := strings.ToLower(c.SourceName)
	if c.Role == "text" && (source == "currency" || source == "currency_code") {
		return "currency_code"
	}
	if c.Role != "measure" {
		return ""
	}
	switch c.Aggregate {
	case "", "sum", "avg", "min", "max":
		if parts := moneySuffix.FindStringSubmatch(source); parts != nil {
			if _, err := currency.ParseISO(parts[1]); err == nil {
				return parts[1] + "_" + parts[2]
			}
			return parts[2]
		}
	}
	if moneySuffix.MatchString(strings.ToLower(c.Name)) {
		return "number"
	}
	return ""
}

// An installation can declare the currency of unqualified amounts. A
// returned currency (even one that is null or mixed) takes precedence.
func applyDisplayCurrency(hints []DisplayHint, code string) {
	if len(hints) == 0 || code == "" {
		return
	}
	iso, err := currency.ParseISO(strings.TrimSpace(code))
	if err != nil {
		return
	}
	prefix := strings.ToLower(iso.String()) + "_"
	for _, hint := range hints {
		specified := false
		for _, c := range hint.Columns {
			if c.Unit == "currency_code" || c.Name == "currency" || c.Name == "currency_code" {
				specified = true
				break
			}
		}
		if specified {
			continue
		}
		for i, c := range hint.Columns {
			switch c.Unit {
			case "cents", "minor_units", "major_units":
				hint.Columns[i].Unit = prefix + c.Unit
			}
		}
	}
}

// executionColumns reads the columns a runtime attached to a result.
func executionColumns(out any) []core.ResultColumn {
	switch v := out.(type) {
	case executeResult:
		return v.Columns
	case *executeResult:
		if v != nil {
			return v.Columns
		}
	}
	return nil
}

// displayHints describes the data of the run's last successful query.
func (s *discoveryState) displayHints() []DisplayHint {
	if s == nil || len(s.lastColumns) == 0 {
		return nil
	}
	data, ok := s.lastExecutionData()
	if !ok {
		return nil
	}
	return buildDisplayHints(s.lastColumns, mapValue(data))
}

// RankedDisplay builds a table from an already ordered query result. Keep
// that order even when a chart would normally be suggested for these columns.
func RankedDisplay(columns []core.ResultColumn, root string, rows []map[string]any) []DisplayHint {
	values := make([]any, len(rows))
	for i, row := range rows {
		values[i] = row
	}
	hints := buildDisplayHints(columns, map[string]any{root: values})
	for i := range hints {
		hints[i].Kind, hints[i].Label = "table", ""
	}
	return hints
}

func buildDisplayHints(columns []core.ResultColumn, data map[string]any) []DisplayHint {
	byRoot := map[string][]DisplayColumn{}
	var roots []string
	for _, c := range columns {
		if _, seen := byRoot[c.Root]; !seen {
			roots = append(roots, c.Root)
		}
		byRoot[c.Root] = append(byRoot[c.Root], DisplayColumn{
			Name: strings.TrimPrefix(c.Path, c.Root+"."), Type: c.Type, Role: c.Role, Aggregate: c.Aggregate, Unit: displayUnit(c),
		})
	}
	var out []DisplayHint
	for _, root := range roots {
		rows := displayRows(data[root])
		if rows == nil {
			continue
		}
		hint := DisplayHint{Root: root, Columns: byRoot[root], RowCount: len(rows)}
		if len(rows) > maxDisplayRows {
			rows, hint.Truncated = rows[:maxDisplayRows], true
		}
		hint.Rows = rows
		markTextTimes(hint.Columns, rows)
		hint.Kind, hint.Label = hint.displayKind()
		out = append(out, hint)
	}
	return out
}

// isoTime matches an ISO 8601 date or timestamp.
var isoTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}([T ]\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}(:?\d{2})?)?)?$`)

// markTextTimes marks a text column as a time when every value it holds is an
// ISO date. Databases like SQLite keep dates in TEXT columns, so the declared
// type alone would call them labels.
func markTextTimes(columns []DisplayColumn, rows []any) {
	for i, c := range columns {
		if c.Role != "text" {
			continue
		}
		seen := false
		dates := true
		for _, row := range rows {
			v := rowValue(row, c.Name)
			if v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok || !isoTime.MatchString(s) {
				dates = false
				break
			}
			seen = true
		}
		if seen && dates {
			columns[i].Role = "time"
		}
	}
}

// rowValue reads a column by its path inside a row ("plan.name").
func rowValue(row any, path string) any {
	v := row
	for _, key := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[key]
	}
	return v
}

func displayRows(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case map[string]any:
		return []any{v}
	}
	return nil
}

// Keys never decide the chart. Keep all columns and the query's order for
// the table even when a chart can use a subset of the result.
func (h DisplayHint) displayKind() (kind, label string) {
	var measures, times int
	var labels []DisplayColumn
	for _, c := range h.Columns {
		switch c.Role {
		case "measure":
			measures++
		case "time":
			times++
		case "text", "reference":
			if c.Unit == "currency_code" || c.Name == "currency" || c.Name == "currency_code" {
				if !singleCurrency(c.Name, h.Rows) || h.Truncated {
					return "table", ""
				}
				continue
			}
			labels = append(labels, c)
		}
	}
	switch {
	case h.RowCount == 1 && measures >= 1 && len(labels) == 0 && times == 0:
		return "value", ""
	case h.RowCount > 1 && times == 1 && measures >= 1 && len(labels) == 0:
		return "line", ""
	case h.RowCount >= 2 && h.RowCount <= 30 && measures == 1 && times == 0:
		if name := barLabel(labels, h.Rows); name != "" {
			return "bar", name
		}
	}
	return "table", ""
}

// A single currency describes the measure. Different currencies cannot
// share an axis, even if each row has a distinct name.
func singleCurrency(path string, rows []any) bool {
	var currency string
	for _, row := range rows {
		code, _ := rowValue(row, path).(string)
		code = strings.ToUpper(strings.TrimSpace(code))
		if len(code) != 3 || (currency != "" && code != currency) {
			return false
		}
		currency = code
	}
	return currency != ""
}

// A plan, status or foreign key can accompany an account name. Prefer an
// unambiguous name, then a unique text label, then a reference. Ties stay
// tabular. Never group rows together or invent names for missing values.
func barLabel(labels []DisplayColumn, rows []any) string {
	var best string
	var rank int
	for _, c := range labels {
		if !distinctLabels(c.Name, rows) {
			continue
		}
		priority := 1
		if c.Role == "text" {
			priority = 2
			field := strings.ToLower(c.Name[strings.LastIndexByte(c.Name, '.')+1:])
			if field == "name" || strings.HasSuffix(field, "_name") {
				priority = 3
			}
		}
		switch {
		case priority > rank:
			best, rank = c.Name, priority
		case priority == rank:
			best = ""
		}
	}
	return best
}

func distinctLabels(path string, rows []any) bool {
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		value := rowValue(row, path)
		switch value.(type) {
		case nil, map[string]any, []any:
			return false
		}
		key := strings.TrimSpace(fmt.Sprint(value))
		if key == "" || seen[key] {
			return false
		}
		seen[key] = true
	}
	return len(seen) >= 2
}
