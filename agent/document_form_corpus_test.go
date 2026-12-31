package agent

import (
	"slices"
	"strings"
	"testing"
)

func formCases() []documentCase {
	type field = DocumentFormField
	limit := func(n float64) *float64 { return &n }
	targets := []DocumentFormTarget{
		{Table: "orders", Key: "id", Columns: []string{"id", "status", "priority", "notes", "due", "rush"}},
		{Table: "adjustments", Key: "id", Columns: []string{"id", "sku", "units", "reason", "effective", "approved", "amount"}},
		{Table: "returns", Key: "id", Columns: []string{"id", "status", "notes", "amount"}},
	}
	form := func(id, title, table, op, key, button string, fields ...field) DocumentBlock {
		return DocumentBlock{ID: id, Kind: "form", Title: title, Form: &DocumentForm{Table: table, Operation: op, Key: key, Submit: button, Fields: fields}}
	}
	order := form("route", "Route order", "orders", "update", "id", "Route",
		field{Column: "id", Type: "integer", Label: "Order"},
		field{Column: "status", Type: "select", Label: "State", Options: []string{"open", "held", "closed"}, Default: "held"},
		field{Column: "notes", Type: "text", Label: "Notes", Optional: true})
	adjust := form("stock", "Stock correction", "adjustments", "insert", "", "Record",
		field{Column: "sku", Label: "SKU", Type: "text"},
		field{Column: "units", Label: "Units", Type: "integer", Min: limit(-50), Max: limit(50)},
		field{Column: "effective", Label: "Effective", Type: "date"},
		field{Column: "reason", Label: "Reason", Type: "text"})
	refund := form("refund", "Return review", "returns", "update", "id", "Submit return",
		field{Column: "id", Label: "Return", Type: "integer"}, field{Column: "amount", Label: "Refund", Type: "number", Min: limit(0), Max: limit(500)},
		field{Column: "status", Label: "Decision", Type: "select", Options: []string{"review", "accepted", "declined"}})
	queue := DocumentDefinition{"q57a76cfb91fcf172", "query { orders(order_by:{id:asc}){id status priority} }"}
	table := DocumentBlock{ID: "queue", Title: "Open queue", Kind: "table", Source: queue.ID, Fields: []string{"id", "status", "priority"}, Subscribe: true, PageSize: 25}
	base := salesDocFixture()
	base.Definitions = append(base.Definitions, queue)
	base.Blocks = append(base.Blocks, table, order, adjust, refund)
	create := func(name, title, instruction string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "forms", goal: DocumentGoal{Instruction: instruction, Available: []DocumentDefinition{queue}, FormTargets: targets}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	edit := func(name, instruction string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "forms", goal: DocumentGoal{Instruction: instruction, Document: base, FormTargets: targets}, want: DocumentPatch{Put: blocks}}
	}
	change := func(b DocumentBlock, fn func(*DocumentForm)) DocumentBlock {
		v := *b.Form
		v.Fields = slices.Clone(v.Fields)
		fn(&v)
		b.Form = &v
		return b
	}
	priority := change(order, func(f *DocumentForm) {
		f.Fields = slices.Insert(f.Fields, 2, field{Column: "priority", Label: "Priority", Type: "integer", Min: limit(1), Max: limit(5), Default: 3.0}, field{Column: "rush", Label: "Rush", Type: "checkbox", Default: false})
	})
	selected := edit("priority-and-flag", "Before Notes add Priority, an integer from 1 to 5 starting at 3, then Rush, a checkbox initially off. Keep the rest.", priority)
	selected.goal.Selected = order.ID
	lower := change(adjust, func(f *DocumentForm) {
		f.Fields[1].Min = limit(-10)
		f.Fields[1].Max = limit(25)
		f.Fields[3].Optional = true
		f.Submit = "Request correction"
	})
	raise := change(refund, func(f *DocumentForm) { f.Fields[1].Max = limit(750); f.Fields[2].Default = "review" })
	rebind := change(order, func(f *DocumentForm) { f.Table = "returns"; f.Fields[0].Label = "Return"; f.Submit = "Route return" })
	rebind.Title = "Route return"
	static := table
	static.Subscribe = false
	static.PageSize = 50
	reorder := change(adjust, func(f *DocumentForm) {
		f.Fields = []field{f.Fields[0], f.Fields[2], f.Fields[1], f.Fields[3]}
		f.Fields[2].Label = "Delta"
	})
	replace := change(order, func(f *DocumentForm) {
		f.Fields = f.Fields[:2]
		f.Fields[1].Options = []string{"queued", "packed", "sent"}
		f.Fields[1].Default = "queued"
	})
	retire := edit("retire-action", "Remove only the Return review form and rename the Route order form to Dispatch. Keep the queue and stock form intact.")
	retire.want = DocumentPatch{Remove: []string{"refund"}, Rename: map[string]string{"route": "Dispatch"}}
	return []documentCase{
		create("bounded-insert", "Inventory", "Create Inventory with just a form titled “Stock correction” that inserts into adjustments. In order, SKU text, Units integer from -50 to 50, a date labelled “Effective”, Reason text. Label the button Record. All fields required, no defaults.", adjust),
		create("approval-update", "Returns", "Create Returns with only a form titled “Return review” to update returns by id. In order use integer id labelled Return, amount labelled Refund from 0 to 500 allowing decimals, and a status dropdown labelled Decision with review, accepted, declined. All required without defaults. Button Submit return.", refund),
		create("live-dispatch", "Dispatch", "Create Dispatch with an automatically updating table titled Open queue listing order id, status, priority in that order, with cursor scrolling 25 rows at a time. Follow it with a Route order form to update orders by id. First integer id labelled Order, then status dropdown labelled State with open, held, closed starting at held, then optional Notes text. Button Route.", table, order),
		create("dual-action", "Operations", "Create Operations with two forms only. First “Stock correction” inserts adjustments, with SKU text, Units integer from -50 to 50, a date labelled “Effective”, Reason text, button Record. Next “Route order” updates orders by id, with integer id labelled Order, status dropdown labelled State showing open, held, closed initially held, and optional Notes text, button Route. Keep that order.", adjust, order),
		selected,
		edit("tighten-validation", "In Stock correction lower the Units range to -10 through 25, make Reason optional and change its button to Request correction. Leave all else alone.", lower),
		edit("two-actions", "Change the Return review refund maximum to 750 and start Decision on review. Also make Reason optional in Stock correction, restrict Units to -10 through 25, and relabel its button Request correction. Preserve everything else.", raise, lower),
		edit("retarget-action", "Change only Route order to update returns by id. Title it Route return, label the id Return and set the button to Route return. Preserve order and all remaining fields including the original status choices.", rebind),
		edit("queue-and-action", "Stop automatic updates on Open queue and double its scroll page size. Also raise the Refund ceiling on Return review to 750 and default its Decision to review. Keep everything else.", static, raise),
		edit("field-order", "In Stock correction move Effective directly before Units, then rename Units to Delta. Preserve column bindings, validation and other content.", reorder),
		edit("replace-options", "In Route order remove Notes. Replace State options with queued, packed, sent in that order and start with queued. Change nothing else.", replace),
		retire,
	}
}

func TestDocumentFormInputs(t *testing.T) {
	for _, c := range formCases() {
		d, err := c.goal.Document.Apply(c.want, c.goal.Available)
		if err != nil {
			t.Fatal(c.name, err)
		}
		for _, b := range d.Blocks {
			if b.Form != nil {
				if err = b.Form.CheckTarget(c.goal.FormTargets); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	f := formCases()[0].want.Put[0].Form
	v := map[string]any{"sku": "K", "units": -50.0, "effective": "2028-02-29", "reason": "usage"}
	if _, err := f.Values(v); err != nil {
		t.Fatal(err)
	}
	for k, x := range map[string]any{"units": -51.0, "effective": "2027-02-29", "sku": "", "reason": true, "override": "x"} {
		old := v[k]
		v[k] = x
		if _, err := f.Values(v); err == nil {
			t.Fatal("accepted", k, x)
		}
		if old == nil {
			delete(v, k)
		} else {
			v[k] = old
		}
	}
	for _, op := range []string{"delete", "upsert", "mutation"} {
		bad := *f
		bad.Operation = op
		if _, err := bad.Values(v); err == nil {
			t.Fatal(op)
		}
	}
}

func TestDocumentFormContext(t *testing.T) {
	id := "99ab9e275a024231b377c3eb6fc932da"
	edit := explicitDocumentEdit("Edit document " + id + " revision 9, selected block route. Update the choices.")
	if edit == nil || edit.ID != id || edit.Revision != 9 || edit.Selected != "route" || explicitDocumentEdit("Open document "+id+" revision 9. What does it show?") != nil {
		t.Fatal(edit)
	}
	d := formCases()[4].goal.Document
	for _, b := range d.Blocks {
		if b.ID != "route" {
			continue
		}
		summary := documentCandidates([]DocumentBlock{b})[0].summary
		if !strings.Contains(summary, "State") || strings.Contains(summary, "closed") || strings.Contains(summary, "held") {
			t.Fatal(summary)
		}
	}
}
