package serv

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Exercise the real lead, data agent and author on a disposable account.
func TestLiveDocumentThread(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("run scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		t.Run(author, func(t *testing.T) { liveDocumentThread(t, author) })
	}
}

func liveDocumentThread(t *testing.T, author string) {
	f := newShareFixture(t)
	s := f.svc
	// The watch fixture hides app from catalog discovery as its metadata DB.
	// This account instead uses it as an ordinary business source.
	s.setMetadataDB("")
	ctx := f.scoped(t, f.manager)
	if _, err := s.dbs()["app"].ExecContext(ctx, "INSERT INTO orders (id,status,updated_at) VALUES (1,'open','2026-05-04'),(2,'closed','2026-05-04'),(3,'open','2026-05-15')"); err != nil {
		t.Fatal(err)
	}
	cfg := gjagent.Config{DocumentAuthor: author, Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, Selection: gjagent.SelectionConfig{Documents: os.Getenv("GJ_DOCUMENT_JEV") != "off" && os.Getenv("TYPESAFE_API_KEY") != "", Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
	runner, err := s.agentRunnerBeforeBudget(cfg)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(goal string, wantDocument bool) gjagent.DocumentRef {
		t.Helper()
		req := gjagent.Request{Instruction: goal, Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error, e.Question, e.Args["query"]) }, Capabilities: s.agentCapabilityProfile(ctx)}
		r, err := s.prepareThreadRun(ctx, f.tid, &req)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := r.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
		t.Logf("status=%s answer=%s usage=%+v document=%+v", resp.Status, resp.Answer, gjagent.SummarizeUsage(resp.Usage), resp.Document)
		if err != nil || resp.Status != gjagent.StatusAnswered {
			t.Fatalf("turn failed: %v, errors=%v", err, resp.Errors)
		}
		if !wantDocument {
			if resp.Document != nil || !regexp.MustCompile(`(?i)\b(2|two)\b`).MatchString(resp.Answer) {
				t.Fatalf("expected a direct answer of two open orders, got %q document=%v", resp.Answer, resp.Document)
			}
			return gjagent.DocumentRef{}
		}
		if resp.Document == nil {
			t.Fatalf("missing document: %v, errors=%v data=%v", err, resp.Errors, resp.Data)
		}
		return *resp.Document
	}
	turn("How many orders are open?", false)
	if rows, err := s.listDocuments(ctx, ""); err != nil || len(rows) != 0 {
		t.Fatalf("ordinary question created a document: %v %v", rows, err)
	}
	ref := turn("Create a private document called Order status. Include a bar chart and a table of the number of orders by status, sorted by status. Both should use the same data.", true)
	v, err := s.loadDocument(ctx, "", ref)
	if err != nil || len(v.Document.Definitions) != 1 || len(v.Document.Blocks) < 2 {
		t.Fatal(v.Document, err)
	}
	var chart, table string
	for _, b := range v.Document.Blocks {
		if b.Kind == "chart" {
			chart = b.ID
		}
		if b.Kind == "table" {
			table = b.ID
		}
	}
	if chart == "" || table == "" {
		t.Fatal(v.Document)
	}
	next := turn(fmt.Sprintf("Edit document %s revision %d, selected block %s. Rename just this chart to Order volumes. Leave everything else unchanged.", ref.ID, ref.Revision, chart), true)
	if next.ID != ref.ID || next.Revision != 2 {
		t.Fatal(next)
	}
	live, err := s.documentCommand(ctx, "", documentCommand{DocumentRef: next, Action: "live"})
	if err != nil {
		t.Fatal(err)
	}
	view := live.(documentView)
	want := v.Document
	want.Revision++
	for i, b := range want.Blocks {
		if b.ID == chart {
			if b.Mark != "bar" {
				t.Fatal(b)
			}
			rows := view.Snapshot.Results[b.Source].Rows
			if len(rows) != 2 || string(rows[0][b.X]) != `"closed"` || string(rows[0][b.Y]) != "1" || string(rows[1][b.X]) != `"open"` || string(rows[1][b.Y]) != "2" {
				t.Fatalf("unexpected order counts: %+v", rows)
			}
			want.Blocks[i].Title = "Order volumes"
		}
	}
	if !reflect.DeepEqual(view.Document, want) {
		t.Fatalf("unexpected edit: %+v, want %+v", view.Document, want)
	}
	interactive := turn(`Create a separate private document called Order lookup with exactly two blocks. First a Status dropdown offering open and closed, starting on open. Then a metric called Matching orders that counts orders matching the chosen status.`, true)
	if interactive.ID == ref.ID || interactive.Revision != 1 {
		t.Fatal("expected another document", interactive)
	}
	out, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: interactive})
	if err != nil {
		t.Fatal(err)
	}
	initial := out.(documentView)
	blocks := initial.Document.Blocks
	if len(blocks) != 2 || blocks[0].Control == nil || blocks[0].Control.Type != "select" || blocks[0].Control.Default != "open" || blocks[1].Kind != "metric" {
		t.Fatalf("expected a status control and metric, got %+v", initial.Document)
	}
	metric := blocks[1]
	value := func(v documentView) string { return string(v.Snapshot.Results[metric.Source].Rows[0][metric.Field]) }
	out, err = s.documentCommand(ctx, "", documentCommand{Action: "change", DocumentRef: interactive, Inputs: map[string]any{blocks[0].Control.Variable: "closed"}})
	if err != nil || value(initial) != "2" || value(out.(documentView)) != "1" {
		t.Fatalf("incorrect interactive result %+v, %v", out, err)
	}

	// Reuse an existing named definition across all three views. Neither
	// the spreadsheet nor its selected edit may replace the user's chart.
	plan := turn(fmt.Sprintf(`Edit document %s revision %d. Keep the existing chart and table exactly as they are. Append a spreadsheet titled "Demand plan" using the same live orders-by-status data. Name its count column Volumes. In B1 put a 25%% growth rate formatted as a percent. In B2 total Volumes and in B3 apply the growth assumption in B1 to B2, rounding up to a whole order.`, next.ID, next.Revision), true)
	checkPlan := func(ref gjagent.DocumentRef, growth, total float64) gjagent.DocumentBlock {
		t.Helper()
		out, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		updated := out.(documentView)
		blocks := updated.Document.Blocks
		n := len(view.Document.Blocks)
		if ref.ID != next.ID || len(blocks) != n+1 || !reflect.DeepEqual(blocks[:n], view.Document.Blocks) || len(updated.Snapshot.Results) != 1 {
			t.Fatalf("forecast broke shared views: %+v", updated.Document)
		}
		b := blocks[n]
		values := updated.Snapshot.Sheets[b.ID].Values
		if b.Sheet == nil || b.Title != "Demand plan" || b.Source != view.Document.Definitions[0].ID || b.Sheet.Ranges["Volumes"] != "count_id" || b.Sheet.Formats["B1"] != "percent" || values["B1"] != growth || values["B2"] != 3.0 || values["B3"] != total {
			t.Fatalf("forecast mismatch: %+v %v", b, values)
		}
		return b
	}
	first := checkPlan(plan, 0.25, 4)
	revised := turn(fmt.Sprintf("Edit document %s revision %d, selected block %s. Change only the growth assumption in B1 to 50%%. Keep the formulas and formatting.", plan.ID, plan.Revision, first.ID), true)
	second := checkPlan(revised, 0.5, 5)
	first.Sheet.Cells["B1"] = 0.5
	if plan.Revision != next.Revision+1 || revised.Revision != plan.Revision+1 || !reflect.DeepEqual(first, second) {
		t.Fatal("non-target changes", first, second)
	}
}

// Exercise the lead's separation between designing a form and submitting it.
// No agent call is made after the user supplies the values.
func TestLiveDocumentForms(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		t.Run(author, func(t *testing.T) {
			f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
			s := f.svc
			db := s.dbs()["app"]
			if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(1,'open'),(2,'open')"); err != nil {
				t.Fatal(err)
			}
			cfg := gjagent.Config{DocumentAuthor: author, Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, WriteApproval: gjagent.WriteApprovalRequired, Selection: gjagent.SelectionConfig{Documents: os.Getenv("GJ_DOCUMENT_JEV") != "off" && os.Getenv("TYPESAFE_API_KEY") != "", Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
			runner, err := s.agentRunnerBeforeBudget(cfg)
			if err != nil {
				t.Fatal(err)
			}
			turn := func(goal string) gjagent.WorkDocument {
				t.Helper()
				req := gjagent.Request{Instruction: goal, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error, e.Question, e.Args["query"]) }}
				r, err := s.prepareThreadRun(ctx, f.tid, &req)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := r.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
				if err != nil || resp.Document == nil || resp.Approval != nil || resp.Status != gjagent.StatusAnswered {
					t.Fatal(err, resp.Status, resp.Answer)
				}
				if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 || orderStatus(t, db, 1) != "open" {
					t.Fatal("authoring triggered write", err, approvals)
				}
				v, err := s.loadDocument(ctx, "", *resp.Document)
				if err != nil {
					t.Fatal(err)
				}
				return v.Document
			}
			d := turn(`Create a private document called Dispatch with two blocks. First a note saying exactly "Review before sending." Next a form titled "Route order" to update orders by id. Include integer id labelled Order and status dropdown labelled State with open, held, closed in that order, starting at held. Label its button Route. I just want the form, leave the data alone.`)
			if len(d.Blocks) != 2 || d.Blocks[0].Text != "Review before sending." || d.Blocks[1].Form == nil || len(d.Blocks[1].Form.Fields) != 2 || !reflect.DeepEqual(d.Blocks[1].Form.Fields[1].Options, []string{"open", "held", "closed"}) {
				t.Fatal(d)
			}
			v := turn(fmt.Sprintf("Edit document %s revision %d. In Route order, change the button to Request change and make closed the initial State. Leave the note, field labels and options unchanged.", d.ID, d.Revision))
			d.Revision++
			d.Blocks[1].Form.Submit = "Request change"
			d.Blocks[1].Form.Fields[1].Default = "closed"
			if !reflect.DeepEqual(d, v) {
				t.Fatalf("got %+v want %+v", v, d)
			}
			// A mixed document must obtain a real read from the data agent,
			// preserve the requested page boundary and keep the action inert.
			queue := turn(`Create a separate private document called Dispatch queue with two blocks. First, a table titled "Orders", showing order id and status from orders in ascending id order. Subscribe it to live updates and let me scroll with a page size of 1. Second, a form titled "Hold order" to update orders by id, with integer id labelled Order and a status dropdown labelled State offering open and held, initially held. Label the button Hold.`)
			if queue.ID == v.ID || len(queue.Blocks) != 2 || len(queue.Definitions) != 1 ||
				queue.Blocks[0].Kind != "table" || !queue.Blocks[0].Subscribe || queue.Blocks[0].PageSize != 1 ||
				queue.Blocks[1].Form == nil || queue.Blocks[1].Form.Operation != "update" || queue.Blocks[1].Form.Table != "orders" {
				t.Fatalf("incorrect dispatch queue: %+v", queue)
			}
			source := queue.Blocks[0].Source
			live, err := s.documentCommand(ctx, "", documentCommand{Action: "live", DocumentRef: queue.DocumentRef})
			if err != nil {
				t.Fatal(err)
			}
			first := live.(documentView)
			next, err := s.documentCommand(ctx, "", documentCommand{Action: "page", DocumentRef: queue.DocumentRef, Page: &documentPage{Source: source, Cursor: first.Cursors[source]}})
			if err != nil {
				t.Fatal(err)
			}
			for i, page := range []documentResult{first.Snapshot.Results[source], next.(documentPageResult).Result} {
				if len(page.Rows) != 1 || string(page.Rows[0]["id"]) != fmt.Sprint(i+1) || string(page.Rows[0]["status"]) != `"open"` {
					t.Fatalf("page %d: %+v", i+1, page)
				}
			}
			sub := documentCommand{Action: "submit", DocumentRef: v.DocumentRef, Submission: &documentSubmission{v.Blocks[1].ID, taskRandomHex(), map[string]any{"id": 1.0, "status": "closed"}}}
			result, err := s.documentCommand(ctx, "", sub)
			if err != nil {
				t.Fatal(err)
			}
			a := result.(documentActionReceipt)
			if a.Status != "pending" || orderStatus(t, db, 1) != "open" {
				t.Fatal(a)
			}
			if _, err := s.decideApproval(ctx, a.Approval.ID, "approve", a.Approval.Hash); err != nil || orderStatus(t, db, 1) != "closed" || orderStatus(t, db, 2) != "open" {
				t.Fatal("incorrect result", err)
			}
		})
	}
}

// The two people use separate private chats. A direct edit lands after
// sharing and before the other person's agent submits its original draft.
func TestLiveDocumentCollaboration(t *testing.T) { liveDocumentCollaboration(t, false) }
func TestLiveDocumentRealtime(t *testing.T)      { liveDocumentCollaboration(t, true) }

func liveDocumentCollaboration(t *testing.T, sameNote bool) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		t.Run(author, func(t *testing.T) {
			f := newShareFixture(t)
			s := f.svc
			s.setMetadataDB("")
			owner, editor := f.scoped(t, f.manager), f.scoped(t, f.reader)
			thread, err := s.createThread(editor, threadSpec{Title: "Review session"})
			if err != nil {
				t.Fatal(err)
			}
			cfg := gjagent.Config{DocumentAuthor: author, Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, Selection: gjagent.SelectionConfig{Documents: os.Getenv("GJ_DOCUMENT_JEV") != "off" && os.Getenv("TYPESAFE_API_KEY") != "", Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
			runner, err := s.agentRunnerBeforeBudget(cfg)
			if err != nil {
				t.Fatal(err)
			}
			turn := func(ctx context.Context, id, goal string) documentView {
				t.Helper()
				req := gjagent.Request{Instruction: goal, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error) }}
				run, err := s.prepareThreadRun(ctx, id, &req)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := run.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
				if err != nil || resp.Document == nil || resp.Approval != nil || resp.Status != gjagent.StatusAnswered {
					t.Fatal(err, resp.Status, resp.Answer)
				}
				v, err := s.loadDocument(ctx, "", *resp.Document)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			first := turn(owner, f.tid, `Create a private document called "Shift briefing" with exactly three Markdown blocks in order. Title "Dispatch" with exact text "Check every hold." Title "Returns" with exact text "Inspect returned items." Title "Safety" with exact text "Read the shift log."`)
			if first.Head != 1 || len(first.Document.Blocks) != 3 || first.Document.Title != "Shift briefing" {
				t.Fatal(first.Document)
			}
			for i, b := range first.Document.Blocks {
				if b.Kind != "markdown" || b.Title != []string{"Dispatch", "Returns", "Safety"}[i] || b.Text != []string{"Check every hold.", "Inspect returned items.", "Read the shift log."}[i] {
					t.Fatal(b)
				}
			}
			ref := first.Document.DocumentRef
			if _, err = s.loadDocument(editor, "", ref); err == nil {
				t.Fatal("creation shared content")
			}
			a := docShare(t, f, ref, docEditor, "")
			peer := gjagent.DocumentPatch{Rename: map[string]string{first.Document.Blocks[2].ID: "Safety checklist"}}
			if sameNote {
				b := first.Document.Blocks[1]
				b.Text += " Photograph every carton."
				peer.Put = []gjagent.DocumentBlock{b}
			}
			if _, err = s.documentCommand(owner, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &peer}); err != nil {
				t.Fatal(err)
			}
			review := turn(editor, stringMapValue(thread, "id"), fmt.Sprintf(`Edit document %s revision 1. Rename Dispatch to "Evening dispatch" and change only the text of Returns to "Escalate damaged items." Preserve everything else.`, ref.ID))
			want := first.Document
			want.Revision = 3
			want.Blocks[2].Title = "Safety checklist"
			want.Blocks[0].Title = "Evening dispatch"
			want.Blocks[1].Text = "Escalate damaged items."
			if sameNote {
				want.Blocks[1].Text += " Photograph every carton."
			}
			back, err := s.loadDocument(owner, "", want.DocumentRef)
			if err != nil || !reflect.DeepEqual(want, review.Document) || !reflect.DeepEqual(want, back.Document) || back.Origin.Thread != "" || back.Origin.Author != f.member.owner() {
				t.Fatal("merged document", review.Document, err)
			}
			if _, err = s.documentCommand(owner, "", documentCommand{Action: "revoke", DocumentRef: ref, Sharing: &documentShareChange{Version: a.Version, Grant: a.Recipients[0].Grant}}); err != nil {
				t.Fatal(err)
			}
			if _, err = s.loadDocument(editor, "", review.Document.DocumentRef); err == nil {
				t.Fatal("retained access")
			}
		})
	}
}

// Exercise actual tool selection without providing document IDs. No author,
// prefetch head or data agent is needed for either week.
func TestLiveDocumentRefresh(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("run scripts/agent-document-eval.sh")
	}
	t.Run("existing", func(t *testing.T) { liveDocumentRefresh(t, false) })
	t.Run("create", func(t *testing.T) { liveDocumentRefresh(t, true) })
}

func liveDocumentRefresh(t *testing.T, create bool) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.setMetadataDB("")
	day := 8
	s.agentNow = func() time.Time { return time.Date(2026, 6, day, 15, 0, 0, 0, time.UTC) }
	if _, err := s.dbs()["app"].Exec(`INSERT INTO orders (id,status,updated_at) VALUES (1,'open','2026-06-02'),(2,'open','2026-06-09'),(3,'open','2026-06-10')`); err != nil {
		t.Fatal(err)
	}
	runner, err := s.agentRunnerBeforeBudget(gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120})
	if err != nil {
		t.Fatal(err)
	}
	turn := func(goal string) gjagent.Response {
		t.Helper()
		req := gjagent.Request{Instruction: goal, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error) }}
		r, err := s.prepareThreadRun(ctx, f.tid, &req)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := r.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
		t.Log(resp.Answer, gjagent.SummarizeUsage(resp.Usage))
		if err != nil || resp.Status != gjagent.StatusAnswered || resp.Document == nil {
			t.Fatal(err, resp.Status, resp.Errors)
		}
		return resp
	}
	var template documentView
	source := "total"
	if create {
		resp := turn("Create a private document called Orders for my weekly report. Show one metric counting orders updated during the last completed week. I want to use this report each week.")
		template, err = s.loadDocument(ctx, "", *resp.Document)
		if err != nil || template.Document.Period == nil || template.Document.Period.From != "2026-06-01" || template.Document.Period.To != "2026-06-08" || len(template.Document.Definitions) != 1 || !datedSource(template.Document, template.Document.Definitions[0].ID) {
			t.Fatal("weekly report did not get reusable dates", err, template.Document)
		}
		source = template.Document.Definitions[0].ID
	} else {
		template = captureOrders(t, s, ctx, gjagent.DocumentRef{})
	}
	var prior string
	for i, goal := range []string{"Update my weekly Orders report for the last completed week.", "Refresh that same report for the latest completed week."} {
		resp := turn(goal)
		evidence := mapFromAny(resp.Evidence)
		id := stringMapValue(evidence, "document_capture")
		if *resp.Document != template.Document.DocumentRef || id == "" || evidence["delegations"] != nil {
			t.Fatalf("expected a direct refresh on revision 1, got %v %v %v", resp.Status, resp.Document, id)
		}
		v, err := s.openCapture(ctx, template, id)
		if err != nil || v.Snapshot.Window == nil || v.Snapshot.Window.Rolling != "last_week" || i > 0 && v.Snapshot.Window.Baseline != prior || len(v.Snapshot.Results[source].Rows) != 1 || string(v.Snapshot.Results[source].Rows[0]["count_id"]) != fmt.Sprint(i+1) {
			t.Fatal(v.Snapshot.Window, err)
		}
		prior = id
		day += 7
	}
	if docs, err := s.listDocuments(ctx, ""); err != nil || len(docs) != 1 || docs[0].DocumentRef != template.Document.DocumentRef {
		t.Fatal(docs, err)
	}
}

// Exercise the whole private thread, including the held approval and the
// service commit. The paired corpus separately scores the resulting patches.
func TestLiveDocumentMaintenance(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("run scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		for _, jev := range []bool{false, true} {
			if jev && (os.Getenv("GJ_DOCUMENT_JEV") == "off" || os.Getenv("TYPESAFE_API_KEY") == "") {
				continue
			}
			t.Run(fmt.Sprintf("%s/jev=%t", author, jev), func(t *testing.T) {
				t.Parallel()
				f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
				s := f.svc
				v := maintenanceFixture(t, f, ctx, "review", "chat")
				cfg := gjagent.Config{DocumentAuthor: author, Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, WriteApproval: gjagent.WriteApprovalRequired, Selection: gjagent.SelectionConfig{Documents: jev, Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
				runner, err := s.agentRunnerBeforeBudget(cfg)
				if err != nil {
					t.Fatal(err)
				}
				req := gjagent.Request{Instruction: fmt.Sprintf("Edit document %s revision %d, selected block intro. Replace its text with exactly 'Check delayed orders before dispatch.' Keep every other block and the reporting dates unchanged.", v.Document.ID, v.Head), Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error) }}
				run, err := s.prepareThreadRun(ctx, f.tid, &req)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := run.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
				t.Log(resp.Answer, gjagent.SummarizeUsage(resp.Usage))
				if err != nil || resp.Status != gjagent.StatusNeedsApproval || resp.Approval == nil || resp.Document == nil || *resp.Document != v.Document.DocumentRef {
					t.Fatal(err, resp.Status, resp.Errors)
				}
				a := resp.Approval
				if _, err := s.documentCommand(ctx, "", documentCommand{Action: "proposal", DocumentRef: *resp.Document, ApprovalID: a.ID}); err != nil {
					t.Fatal(err)
				}
				if _, err := s.decideApproval(ctx, a.ID, "approve", a.Hash); err != nil {
					t.Fatal(err)
				}
				saved, err := s.loadDocument(ctx, "", gjagent.DocumentRef{ID: v.Document.ID})
				if err != nil || saved.Head != v.Head+1 || saved.Origin.Checkpoint.Approval != a.ID || saved.Document.Blocks[0].Text != "Check delayed orders before dispatch." || !reflect.DeepEqual(saved.Document.Blocks[1:], v.Document.Blocks[1:]) || !reflect.DeepEqual(saved.Document.Period, v.Document.Period) {
					t.Fatal(err, saved.Document)
				}
			})
		}
	}
}

// Exercise the real lead with frozen comparisons, a named save, then a
// scheduled edit and owner approval on a single disposable report.
func TestLiveDocumentWorkspace(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("run scripts/agent-document-eval.sh")
	}
	for _, author := range []string{gjagent.DocumentAuthorGen, gjagent.DocumentAuthorAgent} {
		for _, jev := range []bool{false, true} {
			if jev && (os.Getenv("GJ_DOCUMENT_JEV") == "off" || os.Getenv("TYPESAFE_API_KEY") == "") {
				continue
			}
			t.Run(fmt.Sprintf("%s/jev=%t", author, jev), func(t *testing.T) {
				t.Parallel()
				f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
				s := f.svc
				cfg := s.conf().Agent
				cfg.DocumentAuthor, cfg.Provider, cfg.Model, cfg.APIKeyEnv, cfg.TimeoutSeconds = author, "openai", os.Getenv("GJ_DOCUMENT_MODEL"), "OPENAI_API_KEY", 120
				cfg.Selection = gjagent.SelectionConfig{Documents: jev, Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}
				s.conf().Agent = cfg
				v := maintenanceFixture(t, f, ctx, "review", "scheduled")
				pin := captureOrders(t, s, ctx, v.Document.DocumentRef)
				runner, err := s.agentRunnerBeforeBudget(cfg)
				if err != nil {
					t.Fatal(err)
				}
				turn := func(instruction string) gjagent.Response {
					t.Helper()
					req := gjagent.Request{Instruction: instruction, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error) }}
					run, e := s.prepareThreadRun(ctx, f.tid, &req)
					if e != nil {
						t.Fatal(e)
					}
					resp, e := run.execute(ctx, runner, req, func(_ context.Context, r gjagent.Response, err error) (gjagent.Response, error) { return r, err }, nil)
					t.Log(resp.Status, resp.Answer, gjagent.SummarizeUsage(resp.Usage))
					if e != nil || resp.Status != gjagent.StatusAnswered || resp.Document == nil || *resp.Document != v.Document.DocumentRef {
						t.Errorf("lead response %v %v", e, resp.Errors)
					}
					return resp
				}
				db := s.dbs()["app"]
				if _, err = db.Exec("INSERT INTO orders(id,status,updated_at) VALUES(1,'pending','2026-05-15'),(2,'open','2026-05-10'),(3,'open','2026-05-10')"); err != nil {
					t.Fatal(err)
				}
				turn("Save a named checkpoint called Dispatch review on my existing Orders document using its saved dates and filters. Leave its layout alone.")
				saved, err := s.latestDocumentCapture(ctx, v)
				if err != nil || saved.Capture == pin.Capture || saved.Snapshot.Checkpoint == nil || saved.Snapshot.Checkpoint.Label != "Dispatch review" {
					t.Errorf("missing named checkpoint %v %v", err, saved.Snapshot.Checkpoint)
				}
				if _, err = db.Exec("DELETE FROM orders WHERE id<=3"); err != nil {
					t.Fatal(err)
				}
				answer := turn("Compare the original saved report with Dispatch review in Orders. How did the order count change? Use only those two historical points, even if the live data has changed.").Answer
				if !regexp.MustCompile(`(?i)\b(0|zero)\b`).MatchString(answer) || !regexp.MustCompile(`(?i)\b(3|three)\b`).MatchString(answer) {
					t.Error("did not use frozen order counts")
				}
				report := scheduledDocumentReport{DocumentRef: v.Document.DocumentRef, Capture: pin.Capture, Rule: &reportRule{Metric: "metric", Operator: "changed", Investigate: true, Maintain: "intro"}}
				workspaceRun(t, ctx, s, report, "review", true)
				if docs, e := s.listDocuments(ctx, ""); e != nil || len(docs) != 1 {
					t.Error("duplicate document", e)
				}
			})
		}
	}
}
