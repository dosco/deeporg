package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func queueDocument() documentCommand {
	return documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: "Dispatch", Put: []gjagent.DocumentBlock{
		{ID: "filter", Kind: "control", Title: "Status", Control: &gjagent.DocumentControl{Variable: "filter_status", Type: "select", Default: "open", Options: []string{"open", "closed"}}},
		{ID: "queue", Kind: "table", Title: "Orders", Source: "orders", Fields: []string{"id", "status"}, PageSize: 2, Subscribe: true},
	}}, Definitions: []gjagent.DocumentDefinition{{ID: "orders", Query: `query Queue($filter_status:String!){orders(where:{status:{eq:$filter_status}},order_by:{id:asc}){id status}}`}}}
}

func TestDocumentCursor(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(1,'open'),(2,'closed'),(3,'open'),(4,'open'),(5,'open'),(6,'open')"); err != nil {
		t.Fatal(err)
	}
	run := func(c documentCommand) any {
		t.Helper()
		x, err := s.documentCommand(ctx, "", c)
		if err != nil {
			t.Fatal(c.Action, err)
		}
		return x
	}
	v := run(queueDocument()).(documentView)
	ref := v.Document.DocumentRef
	check := func(res documentResult, expected string) {
		t.Helper()
		var ids []json.RawMessage
		for _, r := range res.Rows {
			ids = append(ids, r["id"])
		}
		if string(mustJSONForm(ids)) != expected {
			t.Fatalf("page %s want %s, %+v", mustJSONForm(ids), expected, res)
		}
	}
	check(v.Snapshot.Results["orders"], "[1,3]")
	if v.Cursors["orders"] == "" {
		t.Fatal("no cursor", v.Snapshot.Results["orders"])
	}
	cmd := documentCommand{DocumentRef: ref, Action: "page", Page: &documentPage{Source: "orders", Cursor: v.Cursors["orders"]}}
	if _, err := s.documentCommand(f.scoped(t, f.reader), "", cmd); err == nil {
		t.Fatal("foreign cursor received rows")
	}
	second := run(cmd).(documentPageResult)
	check(second.Result, "[4,5]")
	cmd.Page.Cursor = second.Cursor
	third := run(cmd).(documentPageResult)
	check(third.Result, "[6]")
	if third.Cursor != "" {
		t.Fatal("continued after final page")
	}
	closed := run(documentCommand{Action: "change", DocumentRef: ref, Inputs: map[string]any{"filter_status": "closed"}}).(documentView)
	check(closed.Snapshot.Results["orders"], "[2]")
	frozen := run(documentCommand{Action: "capture", DocumentRef: ref, Digest: v.Snapshot.Digest}).(documentView)
	if len(frozen.Cursors) > 0 {
		t.Fatal("cursor in frozen report")
	}
	check(frozen.Snapshot.Results["orders"], "[1,3]")
}
func mustJSONForm(x any) []byte { b, _ := json.Marshal(x); return b }

func TestDocumentStream(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	ctx := f.scoped(t, f.manager)
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(1,'open')"); err != nil {
		t.Fatal(err)
	}
	cmd := queueDocument()
	x, err := s.documentCommand(ctx, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd = documentCommand{DocumentRef: x.(documentView).Document.DocumentRef, Action: "subscribe"}
	if s.streamDocument(f.scoped(t, f.reader), "", httptest.NewRecorder(), cmd) == nil {
		t.Fatal("foreign subscription")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w := &documentStreamRecorder{ResponseRecorder: httptest.NewRecorder(), frames: make(chan string, 8)}
	done := make(chan error, 1)
	go func() { done <- s.streamDocument(ctx, "", w, cmd) }()
	wait := func() {
		t.Helper()
		select {
		case frame := <-w.frames:
			if !strings.Contains(frame, "event: change") || strings.Contains(frame, "open") {
				t.Fatal(frame)
			}
		case err := <-done:
			t.Fatal("stream ended", err)
		case <-ctx.Done():
			t.Fatal("no invalidation")
		}
	}
	wait()
	if _, err := s.dbs()["app"].Exec("INSERT INTO orders(id,status) VALUES(2,'open')"); err != nil {
		t.Fatal(err)
	}
	wait()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type documentStreamRecorder struct {
	*httptest.ResponseRecorder
	frames chan string
}

func (r *documentStreamRecorder) WriteString(s string) (int, error) {
	r.frames <- s
	return len(s), nil
}
