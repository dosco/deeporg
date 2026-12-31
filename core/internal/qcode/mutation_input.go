package qcode

import (
	"encoding/json"
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// ValidateMutationInput checks the request against the rows the saved
// statement actually binds. A cached compile only saw the saved example.
// Neither actual values nor validation errors belong in the cached plan.
func (qc *QCode) ValidateMutationInput(vars map[string]json.RawMessage) error {
	if qc.SType == QTOpenAPICall || (qc.Revision != nil && qc.Revision.Undo) {
		// OpenAPI owns its request body. Undo takes only a revision token.
		return nil
	}
	parsed := make(map[string]*graph.Node)
	for i := range qc.Mutates {
		m := &qc.Mutates[i]
		if m.ParentID != -1 || m.Data == nil {
			continue
		}
		key := qc.Selects[m.SelID].FieldName
		arg := qc.actionArgs[key].Val
		if arg == nil || arg.Type != graph.NodeVar {
			continue
		}
		data := parsed[arg.Val]
		if data == nil {
			md, err := parseMutationDataFromArg(qc, key, vars)
			if err != nil {
				return fmt.Errorf("mutation variable $%s: %w", arg.Val, err)
			}
			data = md.Data
			parsed[arg.Val] = data
		}
		if err := qc.validateSavedRows(m, data); err != nil {
			return fmt.Errorf("mutation variable $%s: %w", arg.Val, err)
		}
	}
	return nil
}

func (qc *QCode) validateSavedRows(m *Mutate, data *graph.Node) error {
	if m.Array || m.expandedRow != 0 {
		if data.Type != graph.NodeList {
			return fmt.Errorf("%q requires a list of rows", m.Key)
		}
		if len(data.Children) == 0 {
			return fmt.Errorf("%q: the list of rows is empty", m.Key)
		}
		start, end := 0, len(data.Children)
		if m.expandedRow != 0 {
			if want := len(m.Data.Parent.Children); end != want {
				return fmt.Errorf("%q requires %d rows in the saved mutation", m.Key, want)
			}
			start, end = m.expandedRow-1, m.expandedRow
		}
		for i := start; i < end; i++ {
			if err := qc.validateSavedRow(m, data.Children[i]); err != nil {
				return fmt.Errorf("%q row %d: %w", m.Key, i+1, err)
			}
		}
		return nil
	}
	if err := qc.validateSavedRow(m, data); err != nil {
		return fmt.Errorf("%q: %w", m.Key, err)
	}
	return nil
}

func (qc *QCode) validateSavedRow(m *Mutate, row *graph.Node) error {
	if row.Type != graph.NodeObj {
		return fmt.Errorf("expected an object")
	}
	if len(row.Children) == 0 && len(m.Data.Children) != 0 {
		return fmt.Errorf("empty mutation row")
	}
	for _, field := range row.Children {
		if m.Data.CMap[field.Name] == nil {
			return fmt.Errorf("field %q is absent from the saved mutation", field.Name)
		}
	}
	// A missing field on an update would overwrite the stored value with
	// NULL. Inserts can omit optional fields in the saved projection.
	if m.Type == MTUpdate || m.Type == MTUpsert {
		for _, field := range m.Data.Children {
			if row.CMap[field.Name] == nil {
				return fmt.Errorf("missing field %q required by the saved mutation", field.Name)
			}
		}
	}
	// Only relationship inputs describe more rows. The contents of JSON
	// and array columns are values and have no fixed set of keys.
	for _, id := range m.children {
		child := &qc.Mutates[id]
		key := child.Data.Name
		if child.Array || child.expandedRow != 0 {
			key = child.Data.Parent.Name
		}
		value := row.CMap[key]
		if value == nil {
			return fmt.Errorf("missing nested mutation %q", key)
		}
		if err := qc.validateSavedRows(child, value); err != nil {
			return err
		}
	}
	return nil
}
