package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
)

func TestConnectorWriteApproval(t *testing.T) {
	s, db, base := newMetricServiceWithConfig(t, func(c *Config) {
		c.storeSealKey = "test"
		c.Agent.WriteApproval = "required"
		c.MCP.AllowMutations = false
	})
	s.workspaceDirectory = nil
	member := func(account, mid int64, role string) context.Context {
		return context.WithValue(contextWithUserRole(base, "user"), workspaceContextKey{}, workspaceMembership{ID: account, MembershipID: mid, Role: role})
	}
	admin, user := member(3, 4, "admin"), member(3, 5, "member")
	old := connectorHTTP
	defer func() { connectorHTTP = old }()
	var calls atomic.Int32
	var accepted, respond chan struct{}
	changed, fail := false, false
	connectorHTTP = &http.Client{Transport: extensionTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "tickets.example" {
			t.Errorf("unexpected host %s", r.URL.Host)
			return nil, errConnector
		}
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			return nil, err
		}
		result := ""
		switch m["method"] {
		case "server/discover":
			return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"error":{"code":-32601,"message":"unknown"}}`, m["id"])), nil
		case "initialize":
			result = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"local","version":"1"}}`
		case "notifications/initialized":
			return extensionResponse(r, ""), nil
		case "tools/list":
			result = fmt.Sprintf(`{"tools":[{"name":"create_ticket","description":"Add %t","inputSchema":{"type":"object","properties":{"title":{"type":"string"}}},"annotations":{"readOnlyHint":false}}]}`, changed)
		case "tools/call":
			calls.Add(1)
			if accepted != nil {
				select {
				case accepted <- struct{}{}:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				<-respond
			}
			p := m["params"].(map[string]any)
			if p["name"] != "create_ticket" || p["arguments"].(map[string]any)["title"] != "private title" {
				t.Error("wrong payload", p)
			}
			if fail {
				return nil, errConnector
			}
			result = `{"content":[{"type":"text","text":"private result"}]}`
		default:
			t.Errorf("unexpected call %v", m["method"])
			return nil, errConnector
		}
		return extensionResponse(r, fmt.Sprintf(`{"jsonrpc":"2.0","id":%v,"result":%s}`, m["id"], result)), nil
	})}
	send := func(ctx context.Context, cmd extensionCommand, want int) {
		t.Helper()
		raw, _ := json.Marshal(cmd)
		w := httptest.NewRecorder()
		s.serveExtensions(ctx, w, httptest.NewRequest("POST", routeAgentProfiles+"/extensions", strings.NewReader(string(raw))), connectorHTTP)
		if w.Code != want {
			t.Fatalf("%s: %d %s", cmd.Action, w.Code, w.Body)
		}
	}
	if s.connectorWritesEnabled(user) {
		t.Fatal("external writes enabled by default")
	}
	s.conf().Core.System.Capabilities = map[string]bool{featurecap.KeyConnectorWrite: true}
	if !s.connectorWritesEnabled(user) || s.conf().MCP.AllowMutations {
		t.Fatal("external writes must be independent of incoming raw mutations")
	}
	def := extensionDefinition{Kind: "mcp", Name: "Tickets", Auth: "none", URL: "https://tickets.example/mcp", Target: "all", WriteMode: "approval"}
	send(user, extensionCommand{Action: "create", Scope: "personal", extensionDefinition: def}, 400)
	send(admin, extensionCommand{Action: "create", Scope: "account", extensionDefinition: def}, 201)
	st, _ := s.extensionStore(user)
	current := func() extensionView {
		t.Helper()
		rows, err := st.definitions(user)
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		v := rows[0]
		if _, err := st.grant(user, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := current()
	send(user, extensionCommand{Action: "connect", ID: v.ID, Version: v.Version}, 204)
	v = current()
	if len(v.WriteTools) != 1 {
		t.Fatal("missing classification")
	}
	selectTools := func() {
		t.Helper()
		send(user, extensionCommand{Action: "select", ID: v.ID, Version: v.Version, Revision: current().Revision, Tools: []string{"create_ticket"}}, 204)
	}
	selectTools()
	w := httptest.NewRecorder()
	s.serveEffectiveAccess(user, w, httptest.NewRequest("GET", "/", nil), "default")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"write_count":1`) {
		t.Fatal("missing write notice", w.Body)
	}
	thread, err := s.createThread(user, threadSpec{Channel: "web"})
	if err != nil {
		t.Fatal(err)
	}
	attach := func(ctx context.Context) *gjagent.Lead {
		t.Helper()
		l := &gjagent.Lead{}
		if err := (leadRunner{service: s}).attachExtensions(ctx, l, &gjagent.Request{}); err != nil {
			t.Fatal(err)
		}
		return l
	}
	if len(attach(botTestContext(user, map[string]any{"owner_id": "5"})).Connectors) > 0 {
		t.Fatal("test bot could propose writes")
	}
	propose := func() *gjagent.Approval {
		t.Helper()
		run := context.WithValue(withAgentCaller(withRunThread(user, stringMapValue(thread, "id"), taskRandomHex())), connectorAccessKey{}, connectorWebChat)
		l := attach(run)
		if len(l.Connectors) != 1 || l.Connectors[0].Call != nil || l.Connectors[0].Propose == nil {
			t.Fatal("write callable directly or missing", l.Connectors)
		}
		ap, err := l.Connectors[0].Propose(run, map[string]any{"title": "private title"})
		if err != nil || ap == nil || ap.Preview["arguments"] != `{"title":"private title"}` {
			t.Fatal("proposal", err, ap)
		}
		return ap
	}
	decide := func(ctx context.Context, ap *gjagent.Approval, decision string) (map[string]any, error) {
		return s.decideApproval(ctx, ap.ID, decision, ap.Hash)
	}
	a := propose()
	for _, actor := range []context.Context{admin, member(8, 5, "member"), member(3, 55, "member"), withAgentCaller(user)} {
		if _, err := decide(actor, a, "approve"); err == nil {
			t.Fatal("foreign approval")
		}
	}
	if _, err := s.decideApproval(user, a.ID, "approve", "wrong"); err == nil {
		t.Fatal("wrong hash")
	}
	if row, err := decide(user, a, "reject"); err != nil || row["status"] != "rejected" {
		t.Fatal("reject", row, err)
	}
	a = propose()
	selectTools()
	if _, err := decide(user, a, "approve"); err == nil {
		t.Fatal("stale grant")
	}
	a = propose()
	changed = true
	if row, err := decide(user, a, "approve"); err != nil || row["status"] != "failed" {
		t.Fatal("changed tool", row, err)
	}
	changed = false
	a = propose()
	send(admin, extensionCommand{Action: "suspend", ID: v.ID, Version: v.Version}, 204)
	if _, err := decide(user, a, "approve"); err == nil {
		t.Fatal("suspension bypass")
	}
	send(admin, extensionCommand{Action: "resume", ID: v.ID, Version: v.Version, RuleVersion: current().Rule.Version}, 204)
	if _, err := decide(user, a, "approve"); err == nil {
		t.Fatal("old approval after resume")
	}
	if calls.Load() != 0 {
		t.Fatal("write before approval")
	}
	a = propose()
	capabilities := s.conf().Core.System.Capabilities
	s.conf().Core.System.Capabilities = map[string]bool{featurecap.KeyConnectorWrite: false}
	if _, err := decide(user, a, "approve"); err == nil || calls.Load() != 0 {
		t.Fatal("overrode system restriction")
	}
	s.conf().Core.System.Capabilities = capabilities
	s.conf().Agent.ReadOnly = true
	if _, err := decide(user, a, "approve"); err == nil || calls.Load() != 0 {
		t.Fatal("read-only bypass")
	}
	s.conf().Agent.ReadOnly = false
	ttl := s.conf().Agent.WriteApprovalTTL
	s.conf().Agent.WriteApprovalTTL = "1ns"
	a = propose()
	s.conf().Agent.WriteApprovalTTL = ttl
	if _, err := decide(user, a, "approve"); err == nil || calls.Load() != 0 {
		t.Fatal("expired approval")
	}
	a = propose()
	// A reserved lock lets the approvers read the proposal, but briefly
	// prevents either connection from writing the claim.
	lock, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck
	if _, err := lock.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		status, message string
		err             error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			row, err := decide(user, a, "approve")
			results <- outcome{stringMapValue(row, "status"), stringMapValue(row, "error"), err}
		}()
	}
	var early *outcome
	select {
	case result := <-results:
		early = &result
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := lock.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	var first outcome
	if early != nil {
		first = *early
	} else {
		first = <-results
	}
	second := <-results
	firstExecuted := first.err == nil && first.status == "executed"
	secondExecuted := second.err == nil && second.status == "executed"
	if early != nil || firstExecuted == secondExecuted || calls.Load() != 1 || isInternalStoreSQLiteBusyError(first.err) || isInternalStoreSQLiteBusyError(second.err) {
		stored, readErr := s.approvalRow(user, a.ID)
		t.Fatalf("concurrent approvals returned (%q, %q, %v) and (%q, %q, %v) with %d provider calls; stored status %q (%v)",
			first.status, first.message, first.err, second.status, second.message, second.err, calls.Load(), stringMapValue(stored, "status"), readErr)
	}
	if _, err := decide(user, a, "approve"); err == nil || calls.Load() != 1 {
		t.Fatal("duplicate write")
	}
	// Hold the store past the standalone retry window after the provider
	// accepts the request. Only the store may retry.
	busyAfterProvider := func(t *testing.T, block func(*testing.T, *sql.DB) func()) {
		a := propose()
		accepted, respond = make(chan struct{}, 1), make(chan struct{})
		defer func() { accepted, respond = nil, nil }()
		count := func() int {
			page, err := st.activity(user, []extensionView{v}, false, "")
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, event := range page.Events {
				if event.Action == "write" && event.Outcome == "healthy" {
					n++
				}
			}
			return n
		}
		before, events := calls.Load(), count()
		done := make(chan error, 1)
		go func() { _, err := decide(user, a, "approve"); done <- err }()
		select {
		case <-accepted:
		case err := <-done:
			t.Fatalf("call did not reach provider: %v", err)
		}
		release := block(t, db)
		close(respond)
		time.Sleep(450 * time.Millisecond)
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		row, err := s.approvalRow(user, a.ID)
		if err != nil || row["status"] != approvalStatusExecuted || count() != events+1 || calls.Load() != before+1 {
			t.Fatalf("status %v, calls %d, error %v", row["status"], calls.Load()-before, err)
		}
		if _, err := decide(user, a, "approve"); err == nil || calls.Load() != before+1 {
			t.Fatal("provider replayed")
		}
	}
	t.Run("busy_after_provider", func(t *testing.T) {
		busyAfterProvider(t, lockConnectorStore)
	})
	t.Run("busy_commit_after_provider", func(t *testing.T) {
		// A read lock allows both the status change and the audit insert,
		// then forces the atomic settlement to roll back at COMMIT.
		busyAfterProvider(t, func(t *testing.T, db *sql.DB) func() {
			reader, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			release := func() { _ = reader.Rollback() }
			t.Cleanup(release)
			var n int
			if err := reader.QueryRow("SELECT count(*) FROM _graphjin_capability_activity").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return release
		})
	})
	a = propose()
	t.Run("audit_failure", func(t *testing.T) {
		if _, err := db.Exec("CREATE TRIGGER reject_activity BEFORE INSERT ON _graphjin_capability_activity BEGIN SELECT RAISE(ABORT,'audit unavailable'); END"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := db.Exec("DROP TRIGGER reject_activity"); err != nil {
				t.Error(err)
			}
		}()
		before := calls.Load()
		if _, err := decide(user, a, "approve"); err == nil || !strings.Contains(err.Error(), "audit unavailable") {
			t.Fatalf("missing audit error: %v", err)
		}
		row, err := s.approvalRow(user, a.ID)
		if err != nil || row["status"] != approvalStatusApproved || !strings.Contains(stringMapValue(row, "error"), "unconfirmed") {
			t.Fatalf("inconsistent decision %v: %v", row["status"], err)
		}
		if _, err := decide(user, a, "approve"); err == nil || calls.Load() != before+1 {
			t.Fatal("retried after failed audit")
		}
	})
	before := calls.Load()
	a = propose()
	fail = true
	row, err := decide(user, a, "approve")
	if err != nil || row["status"] != "failed" || calls.Load() != before+1 || !strings.Contains(stringMapValue(row, "error"), "Check the provider") {
		t.Fatal("ambiguous write", row, err, calls.Load())
	}
	if _, err := decide(user, a, "approve"); err == nil || calls.Load() != before+1 {
		t.Fatal("retried ambiguous write")
	}
	page, err := st.activity(user, []extensionView{v}, false, "")
	raw, _ := json.Marshal(page)
	if err != nil || strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"action":"write"`) {
		t.Fatal("activity metadata", err, string(raw))
	}
}

// BEGIN IMMEDIATE allows readers to see the pending proposal, but no other
// connection can write until we release the lock within the retry window.
func lockConnectorStore(t *testing.T, db *sql.DB) func() {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	return func() {
		time.Sleep(50 * time.Millisecond)
		defer conn.Close() //nolint:errcheck
		if _, err := conn.ExecContext(t.Context(), "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConnectorWriteActivitySQLiteBusy(t *testing.T) {
	s, db, ctx := newMetricService(t)
	st, err := s.extensionStore(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v := extensionView{ID: "tickets", Scope: "account", instance: "instance"}
	for i, action := range []string{"write", "check", "call"} {
		withSQLiteWriter(t, db, func() error { return st.observe(ctx, v, action, "create_ticket", time.Now(), nil) })
		page, err := st.activity(ctx, []extensionView{v}, true, "")
		if err != nil || len(page.Events) != i+1 || page.Events[0].Action != action || page.Events[0].Outcome != "healthy" {
			t.Fatalf("expected one successful %s record, got %+v (%v)", action, page.Events, err)
		}
	}
}

func TestConnectorApprovedArguments(t *testing.T) {
	approved := approvedConnectorCall{tool: "edit", arguments: `{"id":9007199254740993,"title":"exact"}`}
	if !approved.matches(`{"params":{"name":"edit","arguments":{"title":"exact","id":9007199254740993}}}`) {
		t.Fatal("argument order should not matter")
	}
	for _, wire := range []string{
		`{"params":{"name":"edit","arguments":{"title":"exact","id":9007199254740992}}}`,
		`{"params":{"name":"send","arguments":{"title":"exact","id":9007199254740993}}}`,
		`{"params":{"name":"edit","arguments":{"id":9007199254740993}}}`,
	} {
		if approved.matches(wire) {
			t.Fatal("changed payload accepted")
		}
	}
}
