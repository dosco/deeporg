package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func orderDocument() documentCommand {
	return documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Orders", Period: &gjagent.DocumentPeriod{From: "2026-05-01", To: "2026-06-01"}, Put: []gjagent.DocumentBlock{
		{ID: "intro", Kind: "markdown", Text: "## Orders"},
		{ID: "metric", Kind: "metric", Source: "total", Field: "count_id"},
		{ID: "chart", Kind: "chart", Mark: "bar", X: "status", Y: "count_id", Source: "daily"},
		{ID: "detail", Kind: "table", Fields: []string{"status", "count_id"}, Source: "daily"},
	}}, Definitions: []gjagent.DocumentDefinition{
		{ID: "daily", Query: `query Orders($from:String!,$to:String!){orders(where:{updated_at:{gte:$from,lt:$to}},order_by:{status:asc},limit:32){status count_id}}`},
		{ID: "total", Query: `query Total($from:String!,$to:String!){orders(where:{updated_at:{gte:$from,lt:$to}}){count_id}}`},
	}}
}
func TestDocumentLifecycle(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	run := func(c documentCommand) documentView {
		t.Helper()
		out, err := s.documentCommand(ctx, "", c)
		if err != nil {
			t.Fatalf("%s: %v", c.Action, err)
		}
		return out.(documentView)
	}
	insert := func(id int, date string) {
		if _, err := s.dbs()["app"].ExecContext(ctx, "INSERT INTO orders (id,status,updated_at) VALUES (?, 'open',?)", id, date); err != nil {
			t.Fatal(err)
		}
	}
	insert(1, "2026-05-03")
	insert(2, "2026-05-31")
	v := run(orderDocument())
	if v.Head != 1 || len(v.Snapshot.Results) != 2 || len(v.evidence) != 2 {
		t.Fatal(v)
	}
	check := func(v documentView, want int) {
		t.Helper()
		if string(v.Snapshot.Results["total"].Rows[0]["count_id"]) != fmt.Sprint(want) {
			t.Fatal(v.Snapshot)
		}
	}
	check(v, 2)
	ref := v.Document.DocumentRef
	capture := documentCommand{Action: "capture", DocumentRef: ref, Digest: v.Snapshot.Digest}
	frozen := run(capture)
	insert(3, "2026-05-31")
	if _, err := s.documentCommand(ctx, "", capture); !errors.Is(err, errDocumentConflict) {
		t.Fatal("stale capture", err)
	}
	check(run(documentCommand{DocumentRef: ref, Action: "live"}), 3)
	check(run(documentCommand{DocumentRef: ref, Action: "live", Period: &gjagent.DocumentPeriod{From: "2026-05-31", To: "2026-06-01"}}), 2)
	open := documentCommand{DocumentRef: ref, Action: "frozen", Capture: frozen.Capture}
	historical := run(open)
	check(historical, 2)
	if historical.Snapshot.Mode != "frozen" || historical.Snapshot.ExecutionID != frozen.Snapshot.ExecutionID {
		t.Fatal("frozen report was rerun")
	}
	edit := documentCommand{DocumentRef: ref, Action: "edit", Patch: &gjagent.DocumentPatch{Title: "New title"}}
	next := run(edit)
	if next.Head != 2 || run(open).Document.Title != "Orders" {
		t.Fatal(next)
	}
	if _, err := s.documentCommand(ctx, "", edit); !errors.Is(err, errDocumentConflict) {
		t.Fatal("stale edit", err)
	}
	if err := s.commitDocument(ctx, "", next); !errors.Is(err, errDocumentConflict) {
		t.Fatal("CAS", err)
	}
	if rows, err := s.listDocuments(ctx, ""); err != nil || len(rows) != 1 || rows[0].Title != "New title" {
		t.Fatal(rows, err)
	}
	denied := func(ctx context.Context, ns string) {
		t.Helper()
		if _, err := s.documentCommand(ctx, ns, open); !errors.Is(err, errDocumentAccess) {
			t.Fatal("report disclosed", err)
		}
	}
	denied(f.scoped(t, f.reader), "")
	denied(ctx, "other")
	pol, err := s.workspaceDirectory.currentPolicy(ctx, f.owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(pol.Assignments, f.owner.owner())
	if _, err = s.workspaceDirectory.savePolicy(ctx, f.owner.ID, 0, pol); err != nil {
		t.Fatal(err)
	}
	denied(ctx, "")
	denied(f.scoped(t, f.manager), "")
}

func TestDocumentHTTP(t *testing.T) {
	f := newShareFixture(t)
	hs := &HttpService{}
	hs.Store(f.svc)
	route := hs.AgentDocuments(nil, nil)
	cmd := orderDocument()
	b, _ := json.Marshal(cmd)
	issue := func(ctx context.Context, body string, want int) string {
		t.Helper()
		rec := shareRequest(route, ctx, routeAgentDocuments, body)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	var v documentView
	if err := json.Unmarshal([]byte(issue(f.manager, string(b), 200)), &v); err != nil {
		t.Fatal(err)
	}
	if v.Document.ID == "" {
		t.Fatal(v)
	}
	ref := v.Document.DocumentRef
	issue(f.manager, `{"action":"create","unsafe":true}`, 400)
	issue(f.manager, `{}{}`, 400)
	req := func(action string) string {
		b, _ := json.Marshal(documentCommand{Action: action, DocumentRef: ref, Digest: v.Snapshot.Digest})
		return string(b)
	}
	issue(f.manager, req("capture"), 200)
	issue(f.manager, req("history"), 200)
	issue(f.reader, req("live"), 404)
	if strings.Contains(issue(f.reader, "", 200), v.Document.Title) {
		t.Fatal("listed another member's title")
	}
}
func TestDocumentReadGuards(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	for _, q := range []string{
		`mutation {orders(insert:{id:42}) {id}}`,
		`subscription {orders {id}}`,
		`query {gj_thread {id}}`,
		`query {orders {id} more:orders {id}}`,
		`query {orders(limit:1000){id}}`,
		`query {orders(order_by:{id:asc}){id}}`,
	} {
		c := orderDocument()
		c.Definitions[1].Query = q
		if _, err := f.svc.documentCommand(ctx, "", c); err == nil {
			t.Fatalf("accepted %s", q)
		}
	}
	// Check the compiler's final guard separately from validation of a patch.
	db := f.svc.dbs()["app"]
	if _, err := f.svc.gj().GraphQL(core.WithReportRead(ctx, "app"), `mutation {orders(insert:{id:42}){id}}`, nil, nil); err == nil {
		t.Fatal("report allowed a write")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM orders").Scan(&count); err != nil || count != 0 {
		t.Fatal("write ran", count, err)
	}
	if rows, err := f.svc.listDocuments(ctx, ""); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestDocumentTurnScope(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	runner := leadRunner{service: f.svc}
	req := gjagent.Request{}
	if runner.documentTools(ctx, req) != nil {
		t.Fatal("stateless turn got write tools")
	}
	ctx = withRunThread(ctx, f.tid, "run")
	docs := runner.documentTools(ctx, req)
	if docs == nil {
		t.Fatal("missing private tools")
	}
	for _, cfg := range []gjagent.Config{{ReadOnly: true}, {HeldWritesOnly: true}} {
		runner.conf = cfg
		if runner.documentTools(ctx, req) != nil {
			t.Fatal("write tools on restricted turn")
		}
	}
	runner.conf = gjagent.Config{}
	if runner.documentTools(withRunOrigin(ctx, runOrigin{RunAsID: "service"}), req) != nil {
		t.Fatal("service turn got tools")
	}
	reads := &docs.reads
	args := map[string]any{"query": `query {orders {count_id}}`}
	reads.record(args, map[string]any{"errors": []string{"denied"}})
	if len(reads.snapshot()) != 0 {
		t.Fatal("failed read retained")
	}
	reads.record(args, map[string]any{"data": map[string]any{"orders": []any{"private value"}}})
	b, _ := json.Marshal(reads.snapshot())
	if strings.Contains(string(b), "private value") || len(reads.snapshot()) != 1 {
		t.Fatal(string(b))
	}
}

// No provider or agent is configured. One late sale changes both views but
// the previously saved report retains exactly the reviewed USD amount.
func TestDocumentSouthwestSales(t *testing.T) {
	db, s := newSQLiteWatchServiceWithOptions(t, 10, func(c *Config) { c.Core.Threads = core.ThreadsConfig{Enabled: true} })
	if _, err := db.Exec(`CREATE TABLE sales(id INTEGER PRIMARY KEY,region TEXT,order_date DATE,net_price INTEGER,currency_code TEXT);
 INSERT INTO sales VALUES (1,'Southwest','2026-05-07',379,'USD'),(2,'Southwest','2026-05-30',120,'USD'),
 (3,'East','2026-05-30',1000,'USD'),(4,'Southwest','2026-06-01',400,'USD'),(5,'Southwest','2026-05-24',600,'EUR')`); err != nil {
		t.Fatal(err)
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	f := newShareFixtureWithService(t, s)
	hs := &HttpService{}
	hs.Store(s)
	api := hs.AgentDocuments(nil, nil)
	run := func(payload []byte) documentView {
		t.Helper()
		rec := shareRequest(api, f.manager, routeAgentDocuments, string(payload))
		var v documentView
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return v
	}
	body, err := os.ReadFile("testdata/documents/southwest-sales.json")
	if err != nil {
		t.Fatal(err)
	}
	v := run(body)
	ref := v.Document.DocumentRef
	apply := func(c documentCommand) documentView {
		t.Helper()
		c.DocumentRef = ref
		payload, _ := json.Marshal(c)
		return run(payload)
	}
	check := func(v documentView, total string, days int) {
		t.Helper()
		results := v.Snapshot.Results
		if len(results) != 2 || len(results["daily"].Rows) != days || string(results["total"].Rows[0]["sum_net_price"]) != total || v.Document.Revision != 1 {
			t.Fatalf("result mismatch %+v", v)
		}
		t.Logf("%s total=%s days=%d revision=%d", v.Snapshot.Mode, total, days, v.Document.Revision)
	}
	check(v, "499", 2)
	frozen := apply(documentCommand{Action: "capture", Digest: v.Snapshot.Digest})
	if _, err := db.Exec("INSERT INTO sales VALUES (6,'Southwest','2026-05-31',125,'USD')"); err != nil {
		t.Fatal(err)
	}
	check(apply(documentCommand{Action: "live"}), "624", 3)
	check(apply(documentCommand{Action: "live", Period: &gjagent.DocumentPeriod{From: "2026-05-31", To: "2026-06-01"}}), "125", 1)
	check(apply(documentCommand{Action: "frozen", Capture: frozen.Capture}), "499", 2)
	// The interactive version shares the same seeded data, including the late sale.
	body, err = os.ReadFile("testdata/documents/region-sales.json")
	if err != nil {
		t.Fatal(err)
	}
	ref = run(body).Document.DocumentRef
	live := apply(documentCommand{Action: "live"})
	if string(live.Snapshot.Results["total"].Rows[0]["sum_net_price"]) != "624" {
		t.Fatal(live)
	}
	east := apply(documentCommand{Action: "change", Inputs: map[string]any{"filter_region": "East"}})
	if len(east.Snapshot.CachedAt) != 1 || east.Snapshot.CachedAt["all"].IsZero() ||
		string(east.Snapshot.Results["all"].Rows[0]["sum_net_price"]) != "1624" ||
		string(east.Snapshot.Results["total"].Rows[0]["sum_net_price"]) != "1000" ||
		len(east.Snapshot.Results["daily"].Rows) != 1 {
		t.Fatal(east)
	}
	day := apply(documentCommand{Action: "change", Inputs: east.Snapshot.Inputs, Period: &gjagent.DocumentPeriod{From: "2026-05-31", To: "2026-06-01"}})
	if len(day.Snapshot.CachedAt) != 0 || len(day.Snapshot.Results["daily"].Rows) != 0 ||
		string(day.Snapshot.Results["all"].Rows[0]["sum_net_price"]) != "125" {
		t.Fatal(day)
	}
	payload, _ := json.Marshal(documentCommand{Action: "change", DocumentRef: ref, Inputs: map[string]any{"filter_region": true}})
	if rec := shareRequest(api, f.manager, routeAgentDocuments, string(payload)); rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}

}

func TestDocumentGroupedReadBound(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	cmd := orderDocument()
	cmd.Definitions[0].Query = strings.Replace(cmd.Definitions[0].Query, ",limit:32", "", 1)
	v, err := f.svc.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if l := v.(documentView).Snapshot.Results["daily"].Limit; l <= 0 || l > 500 {
		t.Fatal(l)
	}
}

func TestDocumentCheckpointRollbackAndReplay(t *testing.T) {
	s := newChatJournalService(t, filepath.Join(t.TempDir(), "installation.db"))
	f := newShareFixtureWithService(t, s)
	ctx := f.scoped(t, f.manager)
	req := gjagent.Request{Instruction: "Save a document"}
	run, err := s.prepareThreadRunWith(ctx, f.tid, &req, threadRunOptions{Interactive: true, Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	j := run.journal
	cmd := orderDocument()
	d, err := (gjagent.WorkDocument{DocumentRef: gjagent.DocumentRef{ID: taskRandomHex()}}).Apply(*cmd.Patch, cmd.Definitions)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.previewDocument(ctx, "", d, nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	record := func() error {
		attempt := s.chatJournal(j.id)
		attempt.token = j.token
		bound := attempt.lane(withRunThread(ctx, run.threadID, j.id), "lead")
		_, err := gjagent.CheckpointContext(bound, documentCheckpoint, d, true, func(ctx context.Context) (gjagent.DocumentRef, error) {
			writes++
			return d.DocumentRef, s.commitDocument(ctx, "", v)
		})
		return err
	}
	crashExec(t, j.st.db, `CREATE TRIGGER fail_doc BEFORE INSERT ON _graphjin_auth_sessions
 WHEN NEW.kind='chat_step_v1' AND NEW.state_key LIKE 'written:%'
 BEGIN SELECT RAISE(ABORT, 'document checkpoint interrupted'); END`)
	if err := record(); err == nil || !strings.Contains(err.Error(), "document checkpoint interrupted") {
		t.Fatal(err)
	}
	if _, err := s.loadDocument(ctx, "", d.DocumentRef); !errors.Is(err, errDocumentAccess) {
		t.Fatal("document survived rollback", err)
	}
	crashExec(t, j.st.db, "DROP TRIGGER fail_doc")
	for range 2 {
		if err := record(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.loadDocument(ctx, "", d.DocumentRef); err != nil || writes != 2 {
		t.Fatal("bad replay", writes, err)
	}
}

func TestDocumentMembershipAndAccount(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.reader)
	v, err := s.documentCommand(ctx, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := v.(documentView).Document.DocumentRef
	d := s.workspaceDirectory
	other, err := d.create(ctx, f.target, "Other account")
	if err != nil {
		t.Fatal(err)
	}
	cross := f.scoped(t, context.WithValue(f.reader, workspaceRequestedKey{}, other))
	if _, err = s.loadDocument(cross, "", ref); !errors.Is(err, errDocumentAccess) {
		t.Fatal("cross-account access", err)
	}
	for _, role := range []string{"", "member"} {
		if _, err = d.setMember(t.Context(), f.owner.ID, f.target.id, role, 0); err != nil {
			t.Fatal(err)
		}
		if _, err = s.loadDocument(ctx, "", ref); !errors.Is(err, errDocumentAccess) {
			t.Fatal("stale membership", err)
		}
	}
	if _, err = s.loadDocument(f.scoped(t, f.reader), "", ref); !errors.Is(err, errDocumentAccess) {
		t.Fatal("new grant inherited old work", err)
	}
}

func TestDocumentConcurrentRevisions(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	v, err := f.svc.documentCommand(ctx, "", orderDocument())
	if err != nil {
		t.Fatal(err)
	}
	ref := v.(documentView).Document.DocumentRef
	done := make(chan error, 2)
	for _, title := range []string{"East", "West"} {
		go func() {
			_, e := f.svc.documentCommand(ctx, "", documentCommand{Action: "edit", DocumentRef: ref, Patch: &gjagent.DocumentPatch{Title: title}})
			done <- e
		}()
	}
	a, b := <-done, <-done
	if !(a == nil && errors.Is(b, errDocumentConflict) || b == nil && errors.Is(a, errDocumentConflict)) {
		t.Fatal(a, b)
	}
}
