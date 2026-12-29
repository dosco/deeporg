package agent

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// The web console imports the same module. Only the embedded interpreter is
// compiled. Cell contents and query rows enter the runtime as JSON data.
//
//go:embed document_formula.mjs
var formulaSource string

var formulaProgram = sync.OnceValues(func() (*goja.Program, error) {
	body, _, ok := strings.Cut(formulaSource, "\nexport {")
	if !ok {
		return nil, errors.New("invalid sheet module")
	}
	return goja.Compile("document_formula.mjs", body+`
const input = JSON.parse(sheetInput);
JSON.stringify(calculateSheet(input.sheet, input.rows, input.trace_cell));`, true)
})

// SheetResult is saved with a frozen report. Error values are explicit so
// they cannot be confused with query strings such as "#DIV/0!".
type SheetResult struct {
	References []string          `json:"references,omitempty"`
	Values     map[string]any    `json:"values"`
	Errors     map[string]string `json:"errors,omitempty"`
}

func (s DocumentSheet) Calculate(rows any) (SheetResult, error) {
	return s.CalculateWithReferences(rows, "")
}

// CalculateWithReferences includes only the specified cell's direct local
// dependencies. An empty address preserves the ordinary snapshot format.
func (s DocumentSheet) CalculateWithReferences(rows any, cell string) (SheetResult, error) {
	var result SheetResult
	p, err := formulaProgram()
	if err != nil {
		return result, err
	}
	input, err := json.Marshal(struct {
		Sheet     DocumentSheet `json:"sheet"`
		Rows      any           `json:"rows"`
		TraceCell string        `json:"trace_cell,omitempty"`
	}{s, rows, cell})
	if err != nil {
		return result, err
	}
	vm := goja.New()
	vm.SetMaxCallStackSize(1024)
	if err := vm.Set("sheetInput", string(input)); err != nil {
		return result, err
	}
	timer := time.AfterFunc(time.Second, func() { vm.Interrupt("calculation budget exceeded") })
	defer timer.Stop()
	out, err := vm.RunProgram(p)
	if err != nil {
		var exception *goja.Exception
		if errors.As(err, &exception) {
			return result, fmt.Errorf("spreadsheet: %s", exception.Value().String())
		}
		return result, errors.New("spreadsheet calculation limit reached")
	}
	err = json.Unmarshal([]byte(out.String()), &result)
	return result, err
}
