package agent

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A form is a description of a single user-initiated action. The author
// cannot supply a query, credentials, an approval mode or hidden parameters.
type DocumentForm struct {
	Table     string              `json:"table"`
	Operation string              `json:"operation"`
	Key       string              `json:"key,omitempty"`
	Submit    string              `json:"submit"`
	Fields    []DocumentFormField `json:"fields"`
}

type DocumentFormField struct {
	Column   string   `json:"column"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Options  []string `json:"options,omitempty"`
	Default  any      `json:"default,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Optional bool     `json:"optional,omitempty"`
}

// DocumentFormTarget is a projection of visible schema metadata. The
// service resolves it again before saving, submitting and approving.
type DocumentFormTarget struct {
	Table   string   `json:"table"`
	Key     string   `json:"key"`
	Columns []string `json:"columns"`
	Goal    bool     `json:"goal,omitempty"`
}

var formName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z_0-9]{0,62}$`)
var documentStreamRequest = regexp.MustCompile(`(?i)subscri|automatic|scroll|cursor|pag(e|ing)|real.time|live update`)
var formRequest = regexp.MustCompile(`(?i)\b(forms?|actions?|submit|submission|button|input fields?)\b`)

func (g DocumentGoal) UsesForms() bool {
	return formRequest.MatchString(g.Instruction) || slices.ContainsFunc(g.Document.Blocks, func(b DocumentBlock) bool { return b.Form != nil })
}

func (f DocumentFormField) accepts(value any) bool {
	if f.Type == "date" {
		s, ok := value.(string)
		if !ok {
			return false
		}
		_, err := time.Parse(time.DateOnly, s)
		return err == nil
	}
	c := DocumentControl{Type: f.Type, Options: f.Options}
	if !c.accepts(value) {
		return false
	}
	if n, ok := value.(float64); ok {
		return (f.Min == nil || n >= *f.Min) && (f.Max == nil || n <= *f.Max)
	}
	if s, ok := value.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return true
}

func (f DocumentFormField) validate() error {
	if !formName.MatchString(f.Column) || strings.TrimSpace(f.Label) == "" || len(f.Label) > 100 {
		return errors.New("provide a column and a short label for each form field")
	}
	if !slices.Contains([]string{"text", "date", "select", "checkbox", "number", "integer"}, f.Type) {
		return fmt.Errorf("unknown input type for %s", f.Column)
	}
	if (f.Type == "select") != (len(f.Options) > 0) || len(f.Options) > 50 {
		return fmt.Errorf("only select fields take 1 to 50 options for %s", f.Column)
	}
	for i, opt := range f.Options {
		if strings.TrimSpace(opt) == "" || !validControlValue("String", opt) || slices.Contains(f.Options[:i], opt) {
			return errors.New("use distinct, nonempty form options")
		}
	}
	for _, limit := range []*float64{f.Min, f.Max} {
		if limit != nil && ((f.Type != "integer" && f.Type != "number") || !validControlValue((DocumentControl{Type: f.Type}).scalar(), *limit) || math.Abs(*limit) > 9007199254740991) {
			return fmt.Errorf("invalid bounds for %s", f.Column)
		}
	}
	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		return errors.New("minimum exceeds maximum")
	}
	if f.Default != nil && !f.accepts(f.Default) {
		return fmt.Errorf("invalid default for %s", f.Column)
	}
	return nil
}

func (f DocumentForm) validate() error {
	if !formName.MatchString(f.Table) || strings.HasPrefix(strings.ToLower(f.Table), "gj_") || len(f.Fields) == 0 || len(f.Fields) > 16 || strings.TrimSpace(f.Submit) == "" || len(f.Submit) > 80 {
		return errors.New("use one business table, a submit label and 1 to 16 fields")
	}
	if !slices.Contains([]string{"insert", "update", "goal"}, f.Operation) || f.Operation == "insert" && f.Key != "" {
		return errors.New("use insert without a key, or update or goal by primary key")
	}
	seen := map[string]bool{}
	for _, field := range f.Fields {
		if err := field.validate(); err != nil {
			return err
		}
		if seen[field.Column] {
			return errors.New("duplicate form column")
		}
		seen[field.Column] = true
		if field.Column == f.Key && (field.Optional || field.Type != "integer" && field.Type != "text" && field.Type != "select") {
			return errors.New("use a required integer, text or select key")
		}
	}
	if f.Operation != "insert" && (!seen[f.Key] || len(seen) < 2) {
		return errors.New("include the primary key field and at least one changed column")
	}
	return nil
}

func (f DocumentForm) CheckTarget(targets []DocumentFormTarget) error {
	if err := f.validate(); err != nil {
		return err
	}
	for _, target := range targets {
		if f.Table != target.Table {
			continue
		}
		if f.Operation != "insert" && target.Key != f.Key {
			return errors.New("update and goal must match the listed primary key")
		}
		if f.Operation == "goal" && !target.Goal {
			return errors.New("choose a table with registered actions for a goal form")
		}
		for _, v := range f.Fields {
			if !slices.Contains(target.Columns, v.Column) {
				return fmt.Errorf("unavailable column %s", v.Column)
			}
		}
		return nil
	}
	return errors.New("choose a listed form target")
}

// Values validates an explicit submission. Defaults only initialize the UI.
// A missing optional field is omitted from the mutation, never set to NULL.
func (f DocumentForm) Values(inputs map[string]any) (map[string]any, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, field := range f.Fields {
		x, ok := inputs[field.Column]
		if !ok && field.Optional {
			continue
		}
		if !ok || !field.accepts(x) {
			return nil, fmt.Errorf("invalid input for %s", field.Column)
		}
		out[field.Column] = x
	}
	if len(out) != len(inputs) || len(out) == 0 || f.Operation != "insert" && len(out) < 2 {
		return nil, errors.New("unexpected or missing form inputs")
	}
	return out, nil
}

const documentFormContract = `Use kind form with a title and nested form. The form describes an explicit submit only. It never executes during authoring. Example:
{"id":"change","kind":"form","title":"Change priority","form":{"table":"tickets","operation":"update","key":"id","submit":"Save priority","fields":[{"column":"id","type":"integer","label":"Ticket"},{"column":"priority","type":"select","label":"Priority","options":["Low","High"],"default":"Low"}]}}
Copy table and column names from form_targets. For insert omit key. For update or goal set key to the primary key and include its required field plus the requested values. Use operation goal only when the user wants to reach a desired state through registered actions and the target has goal:true. Goal forms always prepare a plan for approval. Keep fields in requested order. Types: text, integer, number, date (YYYY-MM-DD), checkbox (boolean), select (options array). All required unless optional:true. Omit defaults unless requested. Numeric min and max are inclusive. Use put with the complete block and existing id to edit. Preserve every unspecified setting. Never add a query, source, hidden value or approval setting to a form. Form inputs are separate from filters and spreadsheet cells.`
