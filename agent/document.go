package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/queryshape"
)

// DocumentRef is safe to attach to a thread. A reference never grants access.
type DocumentRef struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

type WorkDocument struct {
	DocumentRef
	Title       string               `json:"title"`
	Blocks      []DocumentBlock      `json:"blocks"`
	Definitions []DocumentDefinition `json:"definitions,omitempty"`
	Period      *DocumentPeriod      `json:"period,omitempty"`
}

type DocumentPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (p DocumentPeriod) Valid() bool {
	a, e := time.Parse(time.DateOnly, p.From)
	b, f := time.Parse(time.DateOnly, p.To)
	return e == nil && f == nil && b.After(a) && b.Sub(a) <= 31*24*time.Hour
}

// ValidReport also accepts whole reporting quarters and years. User-entered
// periods still go through Valid before binding a query.
func (p DocumentPeriod) ValidReport() bool {
	if p.Valid() {
		return true
	}
	a, err := time.Parse(time.DateOnly, p.From)
	if err != nil || a.Day() != 1 {
		return false
	}
	return p.To == a.AddDate(0, 3, 0).Format(time.DateOnly) || p.To == a.AddDate(1, 0, 0).Format(time.DateOnly)
}

type DocumentDefinition struct {
	ID    string `json:"id"`
	Query string `json:"query"`
}

type DocumentBlock struct {
	Plan      *DocumentPlan    `json:"plan,omitempty"`
	Image     *DocumentFile    `json:"image,omitempty"`
	Records   *DocumentRecords `json:"records,omitempty"`
	Subscribe bool             `json:"subscribe,omitempty"`
	PageSize  int              `json:"page_size,omitempty"`
	Form      *DocumentForm    `json:"form,omitempty"`
	Sheet     *DocumentSheet   `json:"sheet,omitempty"`
	Control   *DocumentControl `json:"control,omitempty"`
	ID        string           `json:"id"`
	Kind      string           `json:"kind"`
	Title     string           `json:"title,omitempty"`
	Text      string           `json:"text,omitempty"`
	Source    string           `json:"source,omitempty"`
	Field     string           `json:"field,omitempty"`
	Mark      string           `json:"mark,omitempty"`
	X         string           `json:"x,omitempty"`
	Y         string           `json:"y,omitempty"`
	Fields    []string         `json:"fields,omitempty"`
}

// A put replaces one whole block in place or appends a fresh ID. Definitions
// are immutable and supplied separately by the execution service.
type DocumentPatch struct {
	Sheets []DocumentSheetEdit `json:"sheets,omitempty"`
	// Rename touches only the title. A model need not reproduce prose or
	// binding details to retitle a block.
	Rename map[string]string `json:"rename,omitempty"`
	Title  string            `json:"title,omitempty"`
	Put    []DocumentBlock   `json:"put,omitempty"`
	Remove []string          `json:"remove,omitempty"`
	Order  []string          `json:"order,omitempty"`
	Period *DocumentPeriod   `json:"period,omitempty"`
}

var documentName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)

func (q DocumentDefinition) Inspect() (queryshape.Root, DocumentBindings, error) {
	bad := errors.New("expected one flat, ordered read with at most 500 rows or a single aggregate")
	if !documentName.MatchString(q.ID) || len(q.Query) > 8192 {
		return queryshape.Root{}, nil, bad
	}
	shape, err := queryshape.Inspect(q.Query)
	if err != nil || shape.Operation != "query" || len(shape.Roots) != 1 {
		return queryshape.Root{}, nil, bad
	}
	root := shape.Roots[0]
	if root.Nested || strings.HasPrefix(root.Name, "gj_") || len(root.Fields) == 0 || len(root.Fields) > 32 || root.Limit > 500 {
		return queryshape.Root{}, nil, bad
	}
	var bindings DocumentBindings
	// Inspect sees argument references and defaults. Also check declarations
	// without defaults and variables used only in directives. The lexer
	// distinguishes actual variables from dollar signs in comments and text.
	if strings.Contains(q.Query, "$") {
		bindings, err = queryshape.FilterVariables(q.Query)
		if err != nil {
			return queryshape.Root{}, nil, err
		}
		if err = bindings.validate(); err != nil {
			return queryshape.Root{}, nil, err
		}
	}
	return root, bindings, nil
}

func (b DocumentBlock) validate(root queryshape.Root) error {
	if !documentName.MatchString(b.ID) || len(b.Title) > 160 {
		return errors.New("invalid block id or title")
	}
	fields := map[string]bool{}
	for _, f := range root.Fields {
		fields[f.Key] = true
	}
	data := b.Source != "" && len(fields) > 0 && b.Text == ""
	noChart := b.X == "" && b.Y == "" && b.Mark == ""
	if b.Subscribe && !data || b.PageSize < 0 || b.PageSize > 100 || b.PageSize != 0 && (b.Kind != "table" || len(root.OrderBy) == 0) {
		return errors.New("subscribe only on data views, page_size 1 to 100 only on ordered tables")
	}
	if b.Kind != "form" && b.Form != nil {
		return errors.New("only forms accept actions")
	}
	if b.Kind != "control" && b.Control != nil {
		return errors.New("only controls accept input")
	}
	if b.Kind != "spreadsheet" && b.Sheet != nil {
		return errors.New("only spreadsheets can have cells")
	}
	if b.Kind != "compare_plans" && b.Plan != nil {
		return errors.New("only Compare plans blocks accept plan criteria")
	}
	if b.Image != nil || b.Records != nil {
		if b.Source != "" || b.Field != "" || !noChart || len(b.Fields) > 0 || strings.TrimSpace(b.Title) == "" {
			return errors.New("invalid document media or table")
		}
		if b.Kind == "image" && b.Records == nil && b.Image.Valid() && strings.HasPrefix(b.Image.Type, "image/") && len(b.Text) <= 1024 {
			return nil
		}
		if b.Kind == "records" && b.Image == nil && b.Text == "" {
			return b.Records.validate()
		}
		return errors.New("unexpected image or record data")
	}
	switch b.Kind {
	case "compare_plans":
		if b.Plan != nil && !b.Subscribe && b.Source == "" && b.Text == "" && b.Field == "" && noChart && len(b.Fields) == 0 && strings.TrimSpace(b.Title) != "" {
			return b.Plan.Validate()
		}
	case "form":
		if b.Form != nil && b.Source == "" && b.Text == "" && b.Field == "" && noChart && len(b.Fields) == 0 && strings.TrimSpace(b.Title) != "" {
			return b.Form.validate()
		}
	case "spreadsheet":
		if b.Text == "" && b.Field == "" && noChart && len(b.Fields) == 0 && strings.TrimSpace(b.Title) != "" {
			return b.Sheet.validate(fields, b.Source != "")
		}
	case "control":
		if b.Control != nil && strings.TrimSpace(b.Title) != "" && b.Text == "" && b.Source == "" && b.Field == "" && noChart && len(b.Fields) == 0 {
			return nil
		}
	case "markdown":
		if b.Source == "" && b.Field == "" && noChart && len(b.Fields) == 0 && len(b.Text) <= 8192 && strings.TrimSpace(b.Text) != "" {
			return nil
		}
	case "metric":
		if data && fields[b.Field] && noChart && len(b.Fields) == 0 {
			return nil
		}
	case "chart":
		if data && b.Field == "" && len(b.Fields) == 0 && fields[b.X] && fields[b.Y] && b.X != b.Y && (b.Mark == "line" || b.Mark == "bar") {
			return nil
		}
	case "table":
		if data && b.Field == "" && noChart && len(b.Fields) > 0 {
			for _, k := range b.Fields {
				if !fields[k] {
					return fmt.Errorf("invalid or repeated table field %q", k)
				}
				delete(fields, k)
			}
			return nil
		}
	}
	return fmt.Errorf("invalid %s block or missing source fields for %s", b.Kind, b.ID)
}

func (d WorkDocument) Apply(p DocumentPatch, available []DocumentDefinition) (WorkDocument, error) {
	bad := func(s string) (WorkDocument, error) { return WorkDocument{}, errors.New(s) }
	out := WorkDocument{DocumentRef: d.DocumentRef, Title: d.Title, Period: d.Period}
	if p.Title != "" {
		out.Title = strings.TrimSpace(p.Title)
	}
	if p.Period != nil {
		out.Period = p.Period
	}
	if out.Title == "" || len(out.Title) > 160 || len(p.Put) > 32 {
		return bad("a title and at most 32 blocks are required")
	}
	ids := []string{}
	blocks := map[string]DocumentBlock{}
	changed := map[string]bool{}
	for _, b := range d.Blocks {
		blocks[b.ID] = b
		ids = append(ids, b.ID)
	}
	for _, edit := range p.Sheets {
		id := edit.ID
		if changed[id] {
			return bad("duplicate spreadsheet edit")
		}
		b, ok := blocks[id]
		if !ok || b.Sheet == nil || len(edit.Cells)+len(edit.Formats) == 0 {
			return bad("target an existing spreadsheet and include changed cells or formats")
		}
		for address := range edit.Cells {
			if !sheetAddress.MatchString(address) {
				return bad("invalid cell address")
			}
		}
		for address := range edit.Formats {
			if !sheetAddress.MatchString(address) {
				return bad("invalid format address")
			}
		}
		b.Sheet = b.Sheet.edited(edit)
		blocks[id] = b
		changed[id] = true
	}
	for id, title := range p.Rename {
		b, ok := blocks[id]
		if changed[id] || !ok || strings.TrimSpace(title) == "" {
			return bad("invalid block rename")
		}
		b.Title = strings.TrimSpace(title)
		blocks[id] = b
		changed[id] = true
	}
	for _, id := range p.Remove {
		if changed[id] {
			return bad("duplicate edit")
		}
		if _, ok := blocks[id]; !ok {
			return bad("missing block")
		}
		delete(blocks, id)
		changed[id] = true
		ids = slices.DeleteFunc(ids, func(k string) bool { return k == id })
	}
	for _, b := range p.Put {
		if changed[b.ID] {
			return bad("duplicate edit")
		}
		if _, ok := blocks[b.ID]; !ok {
			ids = append(ids, b.ID)
		}
		blocks[b.ID] = b
		changed[b.ID] = true
	}
	if p.Order != nil {
		ids = p.Order
	}
	if len(blocks) == 0 || len(blocks) > 32 || len(ids) != len(blocks) {
		return bad("invalid block count or order")
	}
	defs := map[string]DocumentDefinition{}
	for _, q := range slices.Concat(d.Definitions, available) {
		if prev, ok := defs[q.ID]; ok && prev.Query != q.Query {
			return bad("cannot replace a definition")
		}
		defs[q.ID] = q
	}
	used := map[string]queryshape.Root{}
	pageSizes := map[string]int{}
	dates := false
	required := map[string]string{}
	for _, id := range ids {
		b, ok := blocks[id]
		if !ok {
			return bad("invalid block order")
		}
		delete(blocks, id)
		if b.Source != "" {
			if _, ok := used[b.Source]; !ok {
				q, ok := defs[b.Source]
				if !ok {
					return bad("unknown source id")
				}
				root, bound, err := q.Inspect()
				if err != nil {
					return bad(err.Error())
				}
				dates = dates || bound.Dated()
				for name, binding := range bound {
					typ := binding.Type
					if name == "from" || name == "to" {
						continue
					}
					if prev, ok := required[name]; ok && prev != typ {
						return bad("conflicting control types")
					}
					required[name] = typ
				}
				used[q.ID] = root
				out.Definitions = append(out.Definitions, q)
			}
		}
		if b.Source != "" {
			if size, ok := pageSizes[b.Source]; ok && size != b.PageSize {
				return bad("use a dedicated source for cursor tables")
			}
			pageSizes[b.Source] = b.PageSize
			if b.PageSize > 0 {
				aggs, err := queryshape.Aggregates(defs[b.Source].Query)
				if err != nil || len(aggs) > 0 || used[b.Source].Limit != -1 {
					return bad("cursor tables require an ordered row query without aggregates or a limit")
				}
			}
		}
		if err := b.validate(used[b.Source]); err != nil {
			return bad(err.Error())
		}
		out.Blocks = append(out.Blocks, b)
	}
	if _, ok := out.documentFiles(); !ok {
		return bad("duplicate document file")
	}
	if _, err := out.Inputs(nil); err != nil {
		return bad(err.Error())
	}
	for _, b := range out.Blocks {
		if c := b.Control; c != nil {
			if required[c.Variable] != c.scalar() {
				return bad("control must match a used filter and type: " + c.Variable)
			}
			delete(required, c.Variable)
		}
	}
	if len(required) != 0 {
		return bad("include one control block per used filter variable")
	}
	if !dates && p.Period == nil {
		out.Period = nil
	}
	if (out.Period != nil) != dates || dates && !out.Period.Valid() {
		return bad("dated sources require a period of 1 to 31 days, exclusive end")
	}
	body, err := json.Marshal(out)
	old, _ := json.Marshal(d)
	if len(used) > 8 || err != nil || len(body) > 65536 {
		return bad("document exceeds 8 definitions or 64 KiB")
	}
	if bytes.Equal(body, old) {
		return bad("no changes")
	}
	out.Revision++
	return out, nil
}

func (p DocumentPatch) targetsOnly(id string) bool {
	if p.Title != "" || p.Period != nil || p.Order != nil || len(p.Sheets)+len(p.Rename)+len(p.Remove)+len(p.Put) != 1 {
		return false
	}
	_, rename := p.Rename[id]
	sheet := len(p.Sheets) == 1 && p.Sheets[0].ID == id
	return sheet || rename || len(p.Remove) == 1 && p.Remove[0] == id || len(p.Put) == 1 && p.Put[0].ID == id
}

func decodeDocumentPatch(data string) (DocumentPatch, error) {
	var p DocumentPatch
	dec := json.NewDecoder(strings.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return p, errors.New("unexpected trailing patch")
	}
	return p, nil
}
