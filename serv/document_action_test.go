package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func formFixture(t *testing.T, mode string, configure ...func(*Config)) (*shareFixture, context.Context) {
	t.Helper()
	db, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {
		c.Core.Threads = core.ThreadsConfig{Enabled: true, HistoryTurns: 12, RunLeaseSeconds: 3, MaxPerOwner: 3}
		c.Agent.WriteApproval = mode
		c.MCP.AllowMutations = true
		c.MCP.IncludeToolsWithAgent = true
		c.MCP.AllowRawQueries = true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
		for _, apply := range configure {
			apply(c)
		}
	})
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	f := newShareFixtureWithService(t, s)
	s.setMetadataDB("")
	grantFormWrites(t, f, true)
	return f, f.scoped(t, f.manager)
}

func TestGoalDocumentForm(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired, func(c *Config) {
		c.GoalPlanning.Actions = []GoalActionConfig{{
			GoalTableConfig: GoalTableConfig{Source: "app", Table: "orders"},
			Name:            "holdQueuedOrder", Require: map[string]any{"status": "open"}, Set: map[string]any{"status": "held"},
		}}
	})
	s := f.svc
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(1,'open')"); err != nil {
		t.Fatal(err)
	}
	create := orderForm()
	create.Patch.Put[0].Form.Operation = "goal"
	direct := orderForm().Patch.Put[0]
	direct.ID = "direct"
	create.Patch.Put = append(create.Patch.Put, direct)
	v, err := s.documentCommand(ctx, "", create)
	if err != nil {
		t.Fatal(err)
	}
	sub := documentCommand{Action: "submit", DocumentRef: v.(documentView).Document.DocumentRef,
		Submission: &documentSubmission{"route", "request-1234567890", map[string]any{"id": 1.0, "status": "held"}}}
	submit := func() documentActionReceipt {
		t.Helper()
		result, err := s.documentCommand(ctx, "", sub)
		if err != nil {
			t.Fatal(err)
		}
		return result.(documentActionReceipt)
	}
	held := submit()
	if held.Status != "pending" || held.Approval.Preview["kind"] != "goal" || orderStatus(t, db, 1) != "open" {
		t.Fatalf("incorrect preview %+v", held)
	}
	if retry := submit(); retry.Approval.ID != held.Approval.ID || retry.Approval.Hash != held.Approval.Hash {
		t.Fatalf("retry changed the decision %+v", retry)
	}
	duplicate := sub
	duplicate.Submission = &documentSubmission{"direct", sub.Submission.RequestID, sub.Submission.Values}
	if _, err := s.documentCommand(ctx, "", duplicate); !errors.Is(err, errDocumentConflict) {
		t.Fatalf("accepted a goal submission ID for a direct write: %v", err)
	}
	// A pending goal created by an earlier build also occupies this submission ID.
	legacy := legacyGoalDocumentApprovalPrefix + held.Approval.ID[len(documentApprovalPrefix):]
	if _, err := db.Exec("UPDATE _graphjin_approvals SET id = ? WHERE id = ?", legacy, held.Approval.ID); err != nil {
		t.Fatal(err)
	}
	if retry := submit(); retry.Approval.ID != legacy || retry.Approval.Hash != held.Approval.Hash {
		t.Fatalf("retry lost the existing goal approval %+v", retry)
	}
	if _, err := s.documentCommand(ctx, "", duplicate); !errors.Is(err, errDocumentConflict) {
		t.Fatalf("accepted a legacy goal submission ID for a direct write: %v", err)
	}
	result, err := s.decideApproval(ctx, legacy, "approve", held.Approval.Hash)
	if err != nil || result["status"] != "executed" || orderStatus(t, db, 1) != "held" {
		t.Fatalf("incorrect approval outcome %+v %v", result, err)
	}
	sub.Submission.RequestID = "request-next-123456"
	if already := submit(); already.Status != "satisfied" || already.Approval.ID != "" {
		t.Fatalf("already satisfied %+v", already)
	}
}
func grantFormWrites(t *testing.T, f *shareFixture, write bool) {
	t.Helper()
	d := f.svc.workspaceDirectory
	p, err := d.currentPolicy(t.Context(), f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.SourceCeiling["app"] = write
	p.Labels[0].Sources["app"] = write
	if _, err = d.savePolicy(t.Context(), f.owner.ID, 0, p); err != nil {
		t.Fatal(err)
	}
}
func orderForm() documentCommand {
	return documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Orders", Put: []gjagent.DocumentBlock{{ID: "route", Kind: "form", Title: "Route", Form: &gjagent.DocumentForm{Table: "orders", Operation: "update", Key: "id", Submit: "Save", Fields: []gjagent.DocumentFormField{
		{Column: "id", Label: "Order", Type: "integer"}, {Column: "status", Label: "State", Type: "select", Options: []string{"open", "held", "closed"}},
	}}}}}}
}
func TestDocumentFormActions(t *testing.T) {
	for _, mode := range []string{gjagent.WriteApprovalRequired, gjagent.WriteApprovalOff, "auto"} {
		t.Run(mode, func(t *testing.T) {
			conf := mode
			if mode == "auto" {
				conf = gjagent.WriteApprovalRequired
			}
			f, ctx := formFixture(t, conf)
			s := f.svc
			if mode == "auto" {
				s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: gjagent.CapabilityActionDataUpdate, Table: "orders", Level: gjagent.AutonomyAuto, MaxRows: 1}}
			}
			db := s.dbs()["app"]
			if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(1,'open'),(2,'open')"); err != nil {
				t.Fatal(err)
			}
			run := func(c documentCommand) any {
				t.Helper()
				v, err := s.documentCommand(ctx, "", c)
				if err != nil {
					t.Fatal(c.Action, err)
				}
				return v
			}
			v := run(orderForm()).(documentView)
			ref := v.Document.DocumentRef
			run(documentCommand{Action: "live", DocumentRef: ref})
			if orderStatus(t, db, 1) != "open" {
				t.Fatal("authored a write")
			}
			values := map[string]any{"id": 1.0, "status": "held"}
			sub := documentCommand{Action: "submit", DocumentRef: ref, Submission: &documentSubmission{"route", "request-1234567890", values}}
			deny := func(c context.Context) {
				t.Helper()
				if _, err := s.documentCommand(c, "", sub); err == nil {
					t.Fatal("accepted invalid submission")
				}
			}
			check := sub
			check.Action = "form_access"
			if access := run(check).(formAccess); !access.Allowed || len(access.Editable) != 1 || access.Editable[0] != "status" {
				t.Fatal(access)
			}
			if _, err := s.documentCommand(f.scoped(t, f.reader), "", check); err == nil {
				t.Fatal("cross-owner form access")
			}
			check.Submission = &documentSubmission{Block: "route", Values: map[string]any{"id": 999.0, "status": "held"}}
			if access, err := s.documentCommand(ctx, "", check); err == nil && access.(formAccess).Allowed {
				t.Fatal("missing row writable")
			}
			deny(f.scoped(t, f.reader))
			deny(withAgentCaller(ctx))
			values["status"] = "other"
			deny(ctx)
			values["status"] = "held"
			values["unexpected"] = true
			deny(ctx)
			delete(values, "unexpected")
			result := run(sub).(documentActionReceipt)
			if result.Actor != f.owner.owner() || result.Approval.ID == "" || result.Approval.Hash == "" || result.Approval.Preview["available"] != true {
				t.Fatal(result)
			}
			if mode == gjagent.WriteApprovalRequired {
				if result.Status != "pending" || orderStatus(t, db, 1) != "open" {
					t.Fatal("write before decision", result)
				}
				decide := func(c context.Context, decision string) error {
					_, err := s.decideApproval(c, result.Approval.ID, decision, result.Approval.Hash)
					return err
				}
				if decide(f.scoped(t, f.reader), "approve") == nil {
					t.Fatal("cross-owner decision")
				}
				for _, decision := range []string{"reject", "approve"} {
					if decide(withAgentCaller(ctx), decision) == nil {
						t.Fatal("agent decided a form action", decision)
					}
				}
				if err := decide(ctx, "approve"); err != nil {
					t.Fatal(err)
				}
				if decide(ctx, "approve") == nil {
					t.Fatal("duplicate decision")
				}
			} else if result.Status != "executed" {
				t.Fatal(result)
			}
			again := run(sub).(documentActionReceipt)
			if again.Approval.ID != result.Approval.ID || again.Status != "executed" || orderStatus(t, db, 1) != "held" || orderStatus(t, db, 2) != "open" {
				t.Fatal(again)
			}
			values["status"] = "closed"
			if _, err := s.documentCommand(ctx, "", sub); !errors.Is(err, errDocumentConflict) {
				t.Fatal("reused request", err)
			}
			if mode != gjagent.WriteApprovalRequired {
				return
			}
			sub.Submission.RequestID = taskRandomHex()
			reject := run(sub).(documentActionReceipt)
			if _, err := s.decideApproval(ctx, reject.Approval.ID, "reject", reject.Approval.Hash); err != nil || run(sub).(documentActionReceipt).Status != "rejected" {
				t.Fatal("rejection", err)
			}
			sub.Submission.RequestID = taskRandomHex()
			pending := run(sub).(documentActionReceipt)
			grantFormWrites(t, f, false)
			revoked := f.scoped(t, f.manager)
			if _, err := s.decideApproval(revoked, pending.Approval.ID, "approve", pending.Approval.Hash); err == nil {
				t.Fatal("revoked approval")
			}
			deny(revoked)
			deny(ctx)
			grantFormWrites(t, f, true)
			ctx = f.scoped(t, f.manager)
			run(documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: "Replacement"}})
			deny(ctx)
			if _, err := s.decideApproval(ctx, pending.Approval.ID, "approve", pending.Approval.Hash); err == nil || orderStatus(t, db, 1) != "held" {
				t.Fatal("approved superseded version")
			}
		})
	}
}

func TestDocumentFormInsertRetry(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalOff)
	s := f.svc
	cmd := orderForm()
	form := cmd.Patch.Put[0].Form
	form.Operation = "insert"
	form.Key = ""
	form.Fields = []gjagent.DocumentFormField{{Column: "status", Label: "State", Type: "text"}, {Column: "updated_at", Label: "Date", Type: "date", Optional: true}}
	result, err := s.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	sub := documentCommand{Action: "submit", DocumentRef: result.(documentView).Document.DocumentRef, Submission: &documentSubmission{Block: "route", RequestID: taskRandomHex(), Values: map[string]any{"status": "pending"}}}
	type outcome struct {
		v   any
		err error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() { v, err := s.documentCommand(ctx, "", sub); results <- outcome{v, err} }()
	}
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
	}
	repeated, err := s.documentCommand(ctx, "", sub)
	if err != nil || repeated.(documentActionReceipt).Status != "executed" {
		t.Fatal(repeated, err)
	}
	var n int
	if err = s.dbs()["app"].QueryRow("SELECT count(*) FROM orders WHERE status='pending'").Scan(&n); err != nil || n != 1 {
		t.Fatal("expected exactly one new row", n, err)
	}
}

func TestDocumentFormBindingGuards(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	for _, key := range []string{"status", "missing"} {
		c := orderForm()
		c.Patch.Put[0].Form.Key = key
		if _, err := f.svc.documentCommand(ctx, "", c); err == nil {
			t.Fatal("bound a non-primary key", key)
		}
	}
	for _, name := range []string{"gj_approval", "orders)", "not_a_table", "gj_artifacts", "orders.update"} {
		c := orderForm()
		c.Patch.Put[0].Form.Table = name
		if _, err := f.svc.documentCommand(ctx, "", c); err == nil {
			t.Fatal("bound an unauthorized root", name)
		}
	}
	c := orderForm()
	c.Patch.Put[0].Form.Fields[1].Column = "unknown"
	if _, err := f.svc.documentCommand(ctx, "", c); err == nil {
		t.Fatal("unknown column")
	}
	f.svc.conf().MCP.AllowMutations = false
	if _, err := f.svc.documentCommand(ctx, "", orderForm()); err == nil {
		t.Fatal("mutation disabled")
	}
}

func TestDocumentFormDispatch(t *testing.T) {
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(123,'open')"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile("testdata/documents/order-dispatch.json")
	if err != nil {
		t.Fatal(err)
	}
	var c documentCommand
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	out, err := s.documentCommand(ctx, "", c)
	if err != nil {
		t.Fatal(err)
	}
	v := out.(documentView)
	if len(v.Snapshot.Results["orders"].Rows) != 1 || v.Snapshot.Results["orders"].Limit != 25 {
		t.Fatal(v.Snapshot.Results)
	}
	submit := documentCommand{Action: "submit", DocumentRef: v.Document.DocumentRef, Submission: &documentSubmission{
		Block: "route", RequestID: "dispatch-request-01", Values: map[string]any{"id": 123.0, "status": "held"},
	}}
	result, err := s.documentCommand(ctx, "", submit)
	if err != nil {
		t.Fatal(err)
	}
	receipt := result.(documentActionReceipt)
	if receipt.Status != "pending" || orderStatus(t, db, 123) != "open" {
		t.Fatal(receipt)
	}
	// Removing the target between review and decision must never show success.
	if _, err := db.Exec("DELETE FROM orders WHERE id=123"); err != nil {
		t.Fatal(err)
	}
	r, err := s.decideApproval(ctx, receipt.Approval.ID, "approve", receipt.Approval.Hash)
	if err != nil || r["status"] != "failed" {
		t.Fatal(r, err)
	}
}

func TestDocumentFormHTTP(t *testing.T) {
	f, _ := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(1,'open')"); err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(s)
	route := hs.AgentDocuments(nil, nil)
	created := shareRequest(route, f.manager, routeAgentDocuments, jsonText(orderForm()))
	var view documentView
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &view) != nil {
		t.Fatal(created.Code, created.Body)
	}
	submit := documentCommand{Action: "submit", DocumentRef: view.Document.DocumentRef, Submission: &documentSubmission{
		Block: "route", RequestID: taskRandomHex(), Values: map[string]any{"id": 1.0, "status": "held"},
	}}
	raw, err := json.Marshal(submit)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", routeAgentDocuments, bytes.NewReader(raw)).WithContext(f.manager)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://other.invalid")
	w := httptest.NewRecorder()
	route.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body)
	}
	if rec := shareRequest(route, f.manager, routeAgentDocuments, string(bytes.Replace(raw, []byte(`"values":`), []byte(`"query":"mutation","values":`), 1))); rec.Code != 400 {
		t.Fatal(rec.Code, rec.Body)
	}
	rec := shareRequest(route, f.manager, routeAgentDocuments, string(raw))
	var receipt documentActionReceipt
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || receipt.Status != "pending" || orderStatus(t, db, 1) != "open" {
		t.Fatal(rec.Code, rec.Body)
	}
	path := routeAgentApprovals + "/" + receipt.Approval.ID
	approve := hs.AgentApprovals(nil, nil)
	row := shareRequest(approve, f.manager, path, "")
	if row.Code != 200 {
		t.Fatal(row.Code, row.Body)
	}
	decide := jsonText(map[string]string{"decision": "approve", "hash": receipt.Approval.Hash})
	if foreign := shareRequest(approve, f.reader, path, decide); foreign.Code != 404 {
		t.Fatal(foreign.Code, foreign.Body)
	}
	result := shareRequest(approve, f.manager, path, decide)
	if result.Code != 200 || orderStatus(t, db, 1) != "held" {
		t.Fatal(result.Code, result.Body)
	}
}
