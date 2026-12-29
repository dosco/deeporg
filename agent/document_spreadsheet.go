package agent

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
)

// DocumentSheet holds local inputs and formulas only. Each range names one
// immutable output field of the block's source. Rows live in the snapshot.
type DocumentSheet struct {
	Cells   map[string]any    `json:"cells"`
	Formats map[string]string `json:"formats,omitempty"`
	Ranges  map[string]string `json:"ranges,omitempty"`
}

// DocumentSheetEdit changes only the listed addresses. Null clears a cell.
// "general" removes a number format. Rebinding requires replacing the block.
type DocumentSheetEdit struct {
	ID      string            `json:"id"`
	Cells   map[string]any    `json:"cells,omitempty"`
	Formats map[string]string `json:"formats,omitempty"`
}

func (s DocumentSheet) edited(e DocumentSheetEdit) *DocumentSheet {
	s.Cells = maps.Clone(s.Cells)
	for address, value := range e.Cells {
		if value == nil {
			delete(s.Cells, address)
		} else {
			s.Cells[address] = value
		}
	}
	s.Formats = maps.Clone(s.Formats)
	if len(e.Formats) > 0 && s.Formats == nil {
		s.Formats = map[string]string{}
	}
	for address, format := range e.Formats {
		if format == "general" {
			delete(s.Formats, address)
		} else {
			s.Formats[address] = format
		}
	}
	return &s
}

var (
	sheetAddress = regexp.MustCompile(`^[A-Z]([1-9][0-9]?|100)$`)
	sheetName    = regexp.MustCompile(`^[A-Za-z][A-Za-z_]{1,31}$`)
)

func (s *DocumentSheet) validate(fields map[string]bool, bound bool) error {
	if s == nil || len(s.Cells) == 0 || len(s.Cells) > 512 || len(s.Formats) > 512 {
		return errors.New("a spreadsheet requires sheet.cells with 1 to 512 local cells")
	}
	if bound != (len(s.Ranges) > 0) || len(s.Ranges) > 16 {
		return errors.New("supply source and sheet.ranges together, up to 16 named columns")
	}
	names := map[string]bool{"TRUE": true, "FALSE": true}
	for name, field := range s.Ranges {
		key := strings.ToUpper(name)
		if names[key] || !sheetName.MatchString(name) || !fields[field] {
			return fmt.Errorf("invalid range %q, map a unique alphabetic name to an exact source field", name)
		}
		names[key] = true
	}
	for addr, v := range s.Cells {
		if !sheetAddress.MatchString(addr) {
			return errors.New("use uppercase addresses A1 through Z100")
		}
		switch x := v.(type) {
		case float64:
			if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 9007199254740991 {
				return fmt.Errorf("invalid number at %s", addr)
			}
		case bool:
		case string:
			if len(x) > 512 || strings.ContainsRune(x, 0) {
				return fmt.Errorf("invalid cell %s, use bounded deterministic local formulas and named columns", addr)
			}
		default:
			return fmt.Errorf("expected number, text, boolean or formula at %s", addr)
		}
	}
	for addr, f := range s.Formats {
		if !sheetAddress.MatchString(addr) || !slices.Contains([]string{"number", "percent", "currency", "date", "integer"}, f) {
			return errors.New("expected a cell address and number, percent, currency, date or integer format")
		}
	}
	_, err := s.Calculate(nil)
	return err
}

var spreadsheetRequest = regexp.MustCompile(`(?i)spreadsheet|workbook|worksheet|grid|sheet|formula|cell|[a-z][0-9]+:[a-z][0-9]+`)

const spreadsheetContract = `A spreadsheet is a titled block with kind spreadsheet and a nested sheet. Create example:
{"title":"Review","put":[{"id":"plan","kind":"spreadsheet","title":"Plan","source":"s1","sheet":{"ranges":{"Sales":"sum_amount"},"cells":{"A1":"Rate","B1":0.1,"B2":"=SUM(Sales)*(1+B1)"},"formats":{"B1":"percent","B2":"currency"}}},{"id":"note","kind":"markdown","text":"Review the forecast."}]}
When a metric and a spreadsheet are both requested, keep the metric as a separate kind metric block with source and field. A local sheet needs no source. Example with quoted text inside a formula:
{"title":"Status","put":[{"id":"sales","kind":"metric","title":"Sales","source":"s1","field":"sum_amount"},{"id":"plan","kind":"spreadsheet","title":"Plan","sheet":{"cells":{"A1":5,"B1":"=IF(A1>0,\"Yes\",\"No\")"}}}]}
Close the formats, sheet and block objects before the next block. Only include a note if requested.
source is on the block. sheet.ranges maps each alphabetic name to its exact source field. Read-only columns are external to A1:Z100, referenced by name. Omit source and ranges on local-only sheets. Put only requested local text, numbers, booleans or Excel-style formulas starting with = into cells. Use A1 references and ranges. Format individual addresses only with percent, currency, number, date or integer. Supported functions include SUM, COUNT, AVERAGE, MIN, MAX, SUMIF, COUNTIF, AVERAGEIF, SUMPRODUCT, IF, IFERROR, ROUND, ROUNDUP, ROUNDDOWN, DATE and ABS. Use SUMIF for named conditional totals. Never copy query data into cells.
Check each reference against the input's position and units. A projected value includes the base plus its change. COUNTIF counts matching rows, whereas SUMIF totals their values, including pre-aggregated counts. Guard ratios when a denominator can be zero.
Edit example for an existing sheet with id plan:
{"sheets":[{"id":"plan","cells":{"B1":0.15,"C3":null},"formats":{"C3":"general"}}]}
Use one list entry per changed spreadsheet, with the existing block id. Use just changed addresses, null clears a cell, general removes formatting. Preserve untouched formulas and labels exactly. To rebind or retitle and change content together use put with the complete updated block.`

// A generated formula can lose the closing quote of a final text argument
// when nested in JSON. Restore it only if the request supplies that exact
// quoted literal. This runs only on model output, before ordinary validation.
func (p DocumentPatch) closeFormulaLiterals(instruction string) {
	check := func(cells map[string]any) {
		for address, v := range cells {
			s, ok := v.(string)
			if !ok || !strings.HasPrefix(s, "=") || !strings.HasSuffix(s, ")") || strings.Count(s, `"`)%2 == 0 {
				continue
			}
			start := strings.LastIndexByte(s, '"')
			end := len(strings.TrimRight(s, ")"))
			if start < 1 || end <= start+1 || !strings.HasSuffix(strings.TrimSpace(s[:start]), ",") {
				continue
			}
			literal := s[start+1 : end]
			if strings.Contains(instruction, `"`+literal+`"`) || strings.Contains(instruction, "“"+literal+"”") {
				cells[address] = s[:end] + `"` + s[end:]
			}
		}
	}
	for _, b := range p.Put {
		if b.Sheet != nil {
			check(b.Sheet.Cells)
		}
	}
	for _, e := range p.Sheets {
		check(e.Cells)
	}
}
