package agent

import (
	"errors"
	"reflect"
	"testing"
)

// These are content tasks. The author never receives a recipient, a grant
// or a way to share. For edits the grader races an independent peer revision.
func collaborationCases() []documentCase {
	forms := formCases()
	dispatch := forms[2]
	queue, route := dispatch.want.Put[0], dispatch.want.Put[1]
	stock := forms[0].want.Put[0]
	refund := forms[1].want.Put[0]
	note := func(id, title, text string) DocumentBlock {
		return DocumentBlock{ID: id, Kind: "markdown", Title: title, Text: text}
	}
	shift := note("shift", "Shift handoff", "Review held orders before dispatch.")
	rules := note("rules", "Review rules", "Record exceptions before closing.")
	daily := salesDocFixture()
	line, table := daily.Blocks[8], daily.Blocks[9]
	available := append(daily.Definitions, dispatch.goal.Available...)
	create := func(name, title, goal string, blocks ...DocumentBlock) documentCase {
		return documentCase{name: name, group: "collaboration", goal: DocumentGoal{Available: available, Instruction: goal, FormTargets: dispatch.goal.FormTargets}, want: DocumentPatch{Title: title, Put: blocks}}
	}
	base := forms[4].goal.Document
	base.Blocks = append(base.Blocks, shift, rules)
	edit := func(name, goal string, p DocumentPatch) documentCase {
		return documentCase{name: name, group: "collaboration", goal: DocumentGoal{Document: base, Instruction: goal, FormTargets: dispatch.goal.FormTargets}, want: p, peer: &DocumentPatch{Rename: map[string]string{"b0": "Peer forecast", "b7": "Peer initiatives"}}}
	}
	newShift := shift
	newShift.Text = "Check every hold with dispatch."
	newRules := rules
	newRules.Text = "Escalate refunds over 250."
	bar := line
	bar.Mark = "bar"
	reverse := table
	reverse.Fields = []string{"sum_amount", "day"}
	manual := queue
	manual.PageSize = 40
	manual.Subscribe = false
	manual.Fields = []string{"priority", "status", "id"}
	selected := edit("handoff-selected", "On the selected table turn off automatic updates, scroll 40 rows at a time and show priority, status, id in that order. Preserve its title.", DocumentPatch{Put: []DocumentBlock{manual}})
	selected.goal.Selected = queue.ID
	review := forms[6].want.Put[0]
	resized := forms[5].want.Put[0]
	order := []string{"shift"}
	for _, b := range base.Blocks {
		if b.ID != "shift" && b.ID != "rules" {
			order = append(order, b.ID)
		}
	}
	return []documentCase{
		create("handoff-shift", "Shift change", `Create "Shift change" with three blocks for the next operator. A Markdown note titled "Shift handoff" with exact text "Review held orders before dispatch." Then an automatically updating orders table "Open queue" showing id, status, priority in order, scrolling 25 at a time. Finally a "Route order" form updating orders by id with integer id labelled Order, status dropdown labelled State (open, held, closed starting at held), optional Notes text and button Route.`, shift, queue, route),
		create("handoff-sales", "Sales review", `Create "Sales review" for our reviewers. First a Markdown note titled "Review rules" saying exactly "Record exceptions before closing." Next a line chart "Daily sales" of sales amount by day, then "Daily sales details", a table of day and amount from that same read. Finish with an automatically updating "Open queue" table of order id, status, priority in that order with 25 rows per scroll page.`, rules, line, table, queue),
		create("handoff-return", "Returns desk", `Create "Returns desk". Start with a Markdown note titled "Review rules" containing exactly "Record exceptions before closing." Follow with a "Return review" form to update returns by id. Integer id labelled Return, decimal amount labelled Refund from 0 to 500, then status dropdown labelled Decision with review, accepted, declined. Required, no defaults. Button Submit return. End with a "Daily sales details" table showing day then sales amount.`, rules, refund, table),
		create("handoff-inventory", "Stock desk", `Create "Stock desk" for two shifts. First a "Stock correction" form inserting adjustments. Required text SKU, integer Units bounded -50 to 50, date labelled Effective and text Reason. No defaults. Button Record. Second a Markdown note titled "Review rules" with exact text "Record exceptions before closing." Third a line chart "Daily sales" of sales amount by day.`, stock, rules, line),
		selected,
		edit("handoff-notes", `Replace only the body of Shift handoff with "Check every hold with dispatch." and the body of Review rules with "Escalate refunds over 250." Preserve everything else.`, DocumentPatch{Put: []DocumentBlock{newShift, newRules}}),
		edit("handoff-readouts", `Change Daily sales to bars and put amount before day in Daily sales details. Rename Shift handoff to "Evening handoff". Preserve every other detail.`, DocumentPatch{Put: []DocumentBlock{bar, reverse}, Rename: map[string]string{"shift": "Evening handoff"}}),
		edit("handoff-triage", `In Open queue disable automatic updates, scroll 40 rows at a time and order the columns priority, status, id. In Shift handoff replace just the text with "Check every hold with dispatch." Leave everything else as is.`, DocumentPatch{Put: []DocumentBlock{manual, newShift}}),
		edit("handoff-refunds", `In Return review set the refund maximum to 750 and default Decision to review. Change only the body of Review rules to "Escalate refunds over 250." Keep the rest intact.`, DocumentPatch{Put: []DocumentBlock{review, newRules}}),
		edit("handoff-stock", `Make Reason optional in Stock correction, restrict Units to -10 through 25 and label its button "Request correction". Retitle Review rules as "Adjustment review" without changing the text. Keep other blocks unchanged.`, DocumentPatch{Put: []DocumentBlock{resized}, Rename: map[string]string{"rules": "Adjustment review"}}),
		edit("handoff-order", `Move Shift handoff to the very beginning. Remove only Review rules. Rename the Open queue table "Next shift". Keep all remaining content, bindings and relative order.`, DocumentPatch{Order: order, Remove: []string{"rules"}, Rename: map[string]string{"queue": "Next shift"}}),
		edit("handoff-retire", `Remove the Route order and Return review forms. Rename the document "Inventory review" and retitle Shift handoff as "Shift notes". Preserve all other blocks, including Stock correction and the live queue.`, DocumentPatch{Title: "Inventory review", Remove: []string{"route", "refund"}, Rename: map[string]string{"shift": "Shift notes"}}),
	}
}

func (c documentCase) checkConcurrent(draft WorkDocument) error {
	base := c.goal.Document
	peer, err := base.Apply(*c.peer, nil)
	if err != nil {
		return err
	}
	merged, err := RebaseDocument(base, draft, peer)
	if err != nil {
		return err
	}
	expected := c.want
	if c.concurrent != nil {
		expected = *c.concurrent
	}
	want, err := peer.Apply(expected, c.goal.Available)
	if err != nil || !reflect.DeepEqual(merged, want) {
		return errors.New("merged revision lost peer or author changes")
	}
	// An incompatible competing edit must stop, even when the other
	// changes in the same batch would have been safe.
	if _, err := RebaseDocument(base, draft, draft); err == nil {
		return errors.New("accepted overlapping edits")
	}
	return nil
}

func TestDocumentConcurrentDependencies(t *testing.T) {
	base := salesDocFixture()
	apply := func(p DocumentPatch) WorkDocument {
		d, err := base.Apply(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	chart := base.Blocks[8]
	chart.Mark = "bar"
	draft := apply(DocumentPatch{Put: []DocumentBlock{chart}})
	newTable := base.Blocks[9]
	newTable.ID = "other"
	for _, peer := range []WorkDocument{
		apply(DocumentPatch{Put: []DocumentBlock{newTable}}),
		apply(DocumentPatch{Remove: []string{chart.ID}}),
		apply(DocumentPatch{Rename: map[string]string{chart.ID: "Concurrent"}}),
	} {
		if _, err := RebaseDocument(base, draft, peer); err == nil {
			t.Fatal("overlap")
		}
	}
}
