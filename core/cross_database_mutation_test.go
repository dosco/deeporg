package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	_ "github.com/mattn/go-sqlite3"
)

// crossDatabaseEngine is two SQLite databases behind one engine: tickets in
// "app" and notes in "ledger". There is no transaction across them, which is
// the whole reason the tests below exist.
type crossDatabaseEngine struct {
	gj     *GraphJin
	app    *sql.DB
	ledger *sql.DB
}

func newCrossDatabaseEngine(t *testing.T, configure func(*Config), options ...Option) crossDatabaseEngine {
	t.Helper()
	open := func(name, ddl string) *sql.DB {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), name+".db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		return db
	}
	app := open("app", `CREATE TABLE tickets (id INTEGER PRIMARY KEY, status TEXT NOT NULL);
INSERT INTO tickets VALUES (1, 'open'), (2, 'open');`)
	ledger := open("ledger", `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL);
INSERT INTO notes VALUES (1, 'first');`)

	access := SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}
	conf := &Config{Sources: []SourceConfig{
		{Name: "app", Kind: "database", Type: "sqlite", Default: true, Access: access},
		{Name: "ledger", Kind: "database", Type: "sqlite", Access: access},
	}}
	if configure != nil {
		configure(conf)
	}
	options = append([]Option{OptionSetDatabases(map[string]*sql.DB{"app": app, "ledger": ledger})}, options...)
	gj, err := NewGraphJin(conf, app, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	return crossDatabaseEngine{gj: gj, app: app, ledger: ledger}
}

func (e crossDatabaseEngine) ticketStatus(t *testing.T, id int) string {
	t.Helper()
	var status string
	if err := e.app.QueryRow(`SELECT status FROM tickets WHERE id = ?`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func (e crossDatabaseEngine) noteCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.ledger.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const crossDatabaseWrite = `mutation {
	notes(insert: { id: 2, body: "sorted out" }) { id }
	tickets(where: { id: { eq: 1 } }, update: { status: "resolved" }) { id status }
}`

func TestCrossDatabaseTransaction(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}}}
	})
	ctx := mutationContext(t)
	tx, err := e.app.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, query := range []string{
		crossDatabaseWrite,
		`query { tickets { id } notes { id } }`,
		`query { tickets(id: 1) { id notes { body } } }`,
		`mutation { tickets(id: 1, update: {status: "changed"}) { id notes { body } } }`,
	} {
		if _, err := e.gj.GraphQLTx(ctx, tx, query, nil, nil); err == nil || !strings.Contains(err.Error(), "transaction") {
			t.Errorf("expected a transaction error for %s, got %v", query, err)
		}
	}
	// Refusal leaves the transaction open and untouched. A request that
	// only uses its database can still write and roll back normally.
	var status string
	if err := tx.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "open" {
		t.Fatalf("refused request changed the transaction: status=%q err=%v", status, err)
	}
	if _, err := e.gj.GraphQLTx(ctx, tx, `mutation { tickets(id: 1, update: {status: "changed"}) { id } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow("SELECT status FROM tickets WHERE id=1").Scan(&status); err != nil || status != "changed" {
		t.Fatalf("single-database mutation: status=%q err=%v", status, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("a write escaped the transaction")
	}
}

// Both halves run, each as its database's own script, and the answer carries
// both roots.
func TestCrossDatabaseMutationWritesBothDatabases(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	res, err := e.gj.GraphQL(mutationContext(t), crossDatabaseWrite, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(res.Data)
	if !strings.Contains(got, `"tickets"`) || !strings.Contains(got, `"resolved"`) || !strings.Contains(got, `"notes"`) {
		t.Fatalf("the answer is missing a root: %s", got)
	}
	if status := e.ticketStatus(t, 1); status != "resolved" {
		t.Fatalf("ticket 1 is %q, want resolved", status)
	}
	if n := e.noteCount(t); n != 2 {
		t.Fatalf("the ledger has %d notes, want 2", n)
	}
	// The connections the scripts ran on are clean: the same write runs again.
	if _, err := e.gj.GraphQL(mutationContext(t),
		`mutation { tickets(where: { id: { eq: 2 } }, update: { status: "resolved" }) { id status } }`, nil, nil); err != nil {
		t.Fatalf("a write after the cross-database mutation failed: %v", err)
	}
}

// A mutation that is going to be refused is refused before any of it runs.
//
// It used to run every database's half at once and report the errors
// afterwards, so the half that was allowed committed while the caller was told
// the mutation had been blocked. An agent given that answer reports a failure,
// or tries again, for a write that happened.
func TestCrossDatabaseMutationRefusedRunsNothing(t *testing.T) {
	cases := []struct {
		name      string
		configure func(*Config)
		query     string
		wantErr   string
	}{
		{
			name: "read-only database",
			configure: func(c *Config) {
				c.Sources[1].ReadOnly = true
			},
			query:   crossDatabaseWrite,
			wantErr: "database ledger is read-only",
		},
		{
			name: "read-only table",
			configure: func(c *Config) {
				c.Tables = append(c.Tables, Table{Name: "notes", Source: "ledger", ReadOnly: true})
			},
			query:   crossDatabaseWrite,
			wantErr: "notes is read-only",
		},
		{
			name: "one half does not compile",
			query: `mutation {
	notes(insert: { id: 2, no_such_column: "sorted out" }) { id }
	tickets(where: { id: { eq: 1 } }, update: { status: "resolved" }) { id status }
}`,
			wantErr: "no_such_column",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newCrossDatabaseEngine(t, tc.configure)
			_, err := e.gj.GraphQL(mutationContext(t), tc.query, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want an error naming %q, got %v", tc.wantErr, err)
			}
			if status := e.ticketStatus(t, 1); status != "open" {
				t.Errorf("the mutation was refused, but ticket 1 is now %q", status)
			}
			if n := e.noteCount(t); n != 1 {
				t.Errorf("the mutation was refused, but the ledger now has %d notes", n)
			}
		})
	}
}

// Two databases share no transaction, so one half can still fail while it runs
// after the other has committed. The error then says which writes stand.
func TestCrossDatabaseMutationSaysWhatWasApplied(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	// Note 1 exists, so the ledger half fails on its primary key when it runs.
	_, err := e.gj.GraphQL(mutationContext(t), `mutation {
	notes(insert: { id: 1, body: "again" }) { id }
	tickets(where: { id: { eq: 1 } }, update: { status: "resolved" }) { id status }
}`, nil, nil)
	if err == nil {
		t.Fatal("a duplicate primary key was accepted")
	}
	if status := e.ticketStatus(t, 1); status != "resolved" {
		t.Fatalf("ticket 1 is %q: this test needs the app half to have committed", status)
	}
	if !strings.Contains(err.Error(), "database ledger") {
		t.Errorf("the error does not name the database that failed: %v", err)
	}
	if !strings.Contains(err.Error(), "app") || !strings.Contains(err.Error(), "applied") {
		t.Errorf("the error does not say the app database's write was applied: %v", err)
	}
}

func TestCrossDatabaseWriteOutcomeSurvivesFailedResponseJoin(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:main.notes.id"}},
		}}
	}, OptionSetDBSchemaWatcherDisabled(true))
	// Keep compiler metadata from discovery while making the target unavailable
	// at execution time. The app can commit even though the response join fails.
	if _, err := e.ledger.Exec("DROP TABLE notes"); err != nil {
		t.Fatal(err)
	}
	res, err := e.gj.GraphQL(mutationContext(t), `mutation {
		tickets(id:1,update:{status:"resolved"}) { notes { body } }
		notes(id:1,update:{body:"closed"}) { id }
	}`, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "database join") || e.ticketStatus(t, 1) != "resolved" {
		t.Fatalf("write status or join failure lost: %v", err)
	}
	want := []SourceWriteOutcome{
		{Source: "app", Status: SourceWriteApplied, ResponseFailed: true},
		{Source: "ledger", Status: SourceWriteUnknown},
	}
	if res.Extensions == nil || !slices.Equal(res.Extensions.SourceWrites, want) {
		t.Fatalf("outcomes %+v, want %+v", res.Extensions, want)
	}
	data, err := json.Marshal(res)
	if err != nil || !strings.Contains(string(data), `"sourceWrites":[{"source":"app","status":"applied","responseFailed":true},{"source":"ledger","status":"unknown"}]`) {
		t.Fatalf("wire outcomes %s: %v", data, err)
	}
}

func TestCrossDatabaseJoinFailureOmitsUnresolvedData(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:main.notes.id"}},
		}}
	}, OptionSetDBSchemaWatcherDisabled(true))
	if _, err := e.ledger.Exec("DROP TABLE notes"); err != nil {
		t.Fatal(err)
	}
	res, err := e.gj.GraphQL(mutationContext(t), `query {
		tickets { status notes { body } }
	}`, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "database join") {
		t.Fatalf("wanted a join error, got %v", err)
	}
	if len(res.Data) != 0 {
		t.Fatalf("failed join exposed the unhydrated parent result: %s", res.Data)
	}
}

func TestCrossDatabaseWriteOutcomeWhenScriptStopsAtEmptySelect(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	engine, err := e.gj.getEngine()
	if err != nil {
		t.Fatal(err)
	}
	db, _ := engine.GetDatabase("app")
	state := gstate{gj: engine, database: "app", writeStatus: SourceWriteNotRun}
	plan := databaseRoots{
		dbName: "app", dbCtx: db, qc: &qcode.QCode{Type: qcode.QTMutation},
		sql: "SELECT status FROM tickets WHERE id = 0; UPDATE tickets SET status = 'resolved' WHERE id = 1;",
	}
	if err := state.bindDatabaseRoots(mutationContext(t), &plan); err != nil {
		t.Fatal(err)
	}
	data, err := state.runDatabaseRoots(mutationContext(t), &plan)
	if err != nil || string(data) != "{}" || e.ticketStatus(t, 1) != "open" {
		t.Fatalf("expected the empty select to stop the script: data=%s err=%v", data, err)
	}
	if state.writeStatus != SourceWriteUnknown {
		t.Fatalf("script reported %q without completing its writes", state.writeStatus)
	}
}

// notesControlPlane stands in for the service's control plane: it owns the
// ledger's notes table, as the service owns gj_task_entry, and counts the
// writes that reach it.
type notesControlPlane struct{ writes *int }

func (notesControlPlane) ManagedMutationTables() []string { return []string{"notes"} }

func (h notesControlPlane) ExecuteManagedMutation(context.Context, ManagedMutationRequest) (json.RawMessage, error) {
	*h.writes++
	return json.RawMessage(`{"notes":[{"id":2}]}`), nil
}

// A system root and a database table cannot share a mutation, and the refusal
// says that, naming both.
//
// It used to say "mutations blocked: database ... is read-only". That is true
// of SQL and false of the table: the same write, sent alone, is accepted. A
// model that wrote a task note and a ticket update in one mutation read the
// refusal as a policy it could not get past, and told the user the database
// was read-only.
func TestCrossDatabaseMutationWithSystemRootSaysToSplit(t *testing.T) {
	writes := 0
	e := newCrossDatabaseEngine(t, func(c *Config) {
		// The control plane's database takes no SQL writes.
		c.Sources[1].ReadOnly = true
	}, OptionSetManagedMutationHandler("ledger", notesControlPlane{&writes}))

	_, err := e.gj.GraphQL(mutationContext(t), crossDatabaseWrite, nil, nil)
	if err == nil {
		t.Fatal("a system root and a database table were written in one mutation")
	}
	for _, want := range []string{"notes", "tickets", "separate mutations"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q: %v", want, err)
		}
	}
	// The service marks any error containing these as a final policy denial
	// ("retry only after the access policy changes"), which this is not.
	for _, misleading := range []string{"read-only", "blocked", "denied", "unauthorized"} {
		if strings.Contains(err.Error(), misleading) {
			t.Errorf("the refusal reads as an access denial (%q): %v", misleading, err)
		}
	}
	if status := e.ticketStatus(t, 1); status != "open" || writes != 0 {
		t.Fatalf("the mutation was refused, but ticket 1 is %q and %d system writes ran", status, writes)
	}

	// Sent separately, as the refusal says to, both are accepted.
	if _, err := e.gj.GraphQL(mutationContext(t),
		`mutation { notes(insert: { id: 2, body: "sorted out" }) { id } }`, nil, nil); err != nil || writes != 1 {
		t.Fatalf("the system root on its own: err %v, %d writes", err, writes)
	}
	if _, err := e.gj.GraphQL(mutationContext(t),
		`mutation { tickets(where: { id: { eq: 1 } }, update: { status: "resolved" }) { id status } }`, nil, nil); err != nil {
		t.Fatalf("the database table on its own: %v", err)
	}
	if status := e.ticketStatus(t, 1); status != "resolved" {
		t.Fatalf("ticket 1 is %q, want resolved", status)
	}
}

func mutationContext(t *testing.T) context.Context {
	ctx := context.WithValue(t.Context(), UserIDKey, 1)
	return context.WithValue(ctx, IdentityVarsKey, map[string]any{"account_id": 1})
}

func TestAccountSourceAccessChecksEveryRootBeforeWriting(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}}}
	})
	user := mutationContext(t)
	restricted := WithRequestAccess(user, RequestAccess{Sources: map[string]bool{"app": true}})
	for _, query := range []string{
		`query { notes { body } }`,
		`query { tickets(id: 1) { id notes { body } } }`,
	} {
		if _, err := e.gj.GraphQL(restricted, query, nil, nil); !errors.Is(err, errUnavailableSourceTable) {
			t.Fatalf("expected source refusal for %s: %v", query, err)
		}
	}
	if _, err := e.gj.Subscribe(restricted, `subscription { notes { body } }`, nil, nil); err == nil {
		t.Fatal("subscription read from a denied source")
	}
	if res, err := e.gj.GraphQL(restricted, "query IntrospectionQuery { __schema { types { name } } }", nil, nil); err != nil || strings.Contains(string(res.Data), `"notes"`) {
		t.Fatalf("introspection exposed denied source: %v", err)
	}
	readLedger := WithRequestAccess(user, RequestAccess{Sources: map[string]bool{"app": true, "ledger": false}})
	res, err := e.gj.GraphQL(readLedger, crossDatabaseWrite, nil, nil)
	if err == nil {
		t.Fatal("a read-only source accepted a write")
	}
	if res.Extensions != nil {
		t.Fatalf("the refused write exposed source outcomes: %+v", res.Extensions)
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("the approved half ran before the denied half was checked")
	}
	if _, err := e.gj.GraphQL(readLedger, `mutation { tickets(id: 1, update: {status: "resolved"}) { id notes { body } } }`, nil, nil); err != nil {
		t.Fatalf("write to app with read-only ledger join: %v", err)
	}
	if e.ticketStatus(t, 1) != "resolved" || e.noteCount(t) != 1 {
		t.Fatal("the source policy did not distinguish read and write")
	}
}

func TestCrossDatabaseOperationsEnforceDelegatedIdentityRole(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Identity.Query = `query { tickets(id: $user_id) { status } }`
		c.Roles = []Role{{Name: "operator", Match: "status = 'open'"}}
	})
	user := mutationContext(t)
	sources := map[string]bool{"app": true, "ledger": true}
	notDelegated := WithRequestAccess(user, RequestAccess{Sources: sources, AllowedRoles: []string{"user"}})
	const query = `query { tickets { id } notes { id } }`
	for _, operation := range []string{query, crossDatabaseWrite} {
		if _, err := e.gj.GraphQL(notDelegated, operation, nil, nil); err == nil || !strings.Contains(err.Error(), "data role is unavailable") {
			t.Fatalf("an undelegated role reached a cross-database operation: %v", err)
		}
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("a write ran before the request was authorized")
	}
	delegated := WithRequestAccess(user, RequestAccess{Sources: sources, AllowedRoles: []string{"operator"}})
	res, err := e.gj.GraphQL(delegated, query, nil, nil)
	if err != nil || res.Role() != "operator" || !strings.Contains(string(res.Data), "notes") {
		t.Fatalf("compiler denied a delegated cross-database read: %+v, %v", res, err)
	}
}

func newJoinedTicketEngine(t *testing.T) crossDatabaseEngine {
	t.Helper()
	return newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app",
			Columns: []Column{{Name: "id", ForeignKey: "ledger:main.notes.id"}}}}
	}, OptionSetDBSchemaWatcherDisabled(true))
}

func TestCrossDatabaseWritePreflight(t *testing.T) {
	for _, tc := range []struct {
		name, query, want string
		singleRoot        bool
	}{
		{"root variable", `mutation {
			tickets(id:1,update:{status:"changed"}){id}
			notes(id:$missing,update:{body:"changed"}){id}
		}`, "missing", false},
		{"nested variable", `mutation {
			tickets(id:1,update:{status:"changed"}){notes(where:{body:{eq:$missing}}){id}}
		}`, "missing", true},
		{"nested variable with second write", `mutation {
			tickets(id:1,update:{status:"changed"}){notes(where:{body:{eq:$missing}}){id}}
			notes(id:1,update:{body:"changed"}){id}
		}`, "missing", false},
		{"duplicate response key", `mutation {
			dup:tickets(id:1,update:{status:"changed"}){id}
			dup:notes(id:1,update:{body:"changed"}){id}
		}`, "selected twice", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newJoinedTicketEngine(t)
			for _, rc := range []*RequestConfig{nil, {}} {
				res, err := e.gj.GraphQL(mutationContext(t), tc.query, nil, rc)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("wanted %q before dispatch, got %v", tc.want, err)
				}
				want := []SourceWriteOutcome{{Source: "app", Status: SourceWriteNotRun}}
				if !tc.singleRoot {
					want = append(want, SourceWriteOutcome{Source: "ledger", Status: SourceWriteNotRun})
				}
				if res.Extensions == nil || !slices.Equal(res.Extensions.SourceWrites, want) {
					t.Fatalf("preflight reported dispatched writes: %+v", res.Extensions)
				}
				var note string
				if err := e.ledger.QueryRow("SELECT body FROM notes WHERE id=1").Scan(&note); err != nil || note != "first" || e.ticketStatus(t, 1) != "open" {
					t.Fatalf("a refused operation changed its targets: note=%q, err=%v", note, err)
				}
			}
		})
	}
}

func TestCrossDatabaseSubscriptionRequiresQuerySync(t *testing.T) {
	e := newJoinedTicketEngine(t)
	for _, query := range []string{
		`subscription {tickets{id notes{body}}}`,
		`subscription {tickets{id} notes{body}}`,
	} {
		member, err := e.gj.Subscribe(mutationContext(t), query, nil, nil)
		if member != nil {
			member.Unsubscribe()
		}
		if member != nil || err == nil || !strings.Contains(err.Error(), "WatchQueryChanges") {
			t.Errorf("subscription %s returned a raw poller or unexpected error: %v", query, err)
		}
	}
}

func TestPreparedDatabaseJoinBindsOncePerRun(t *testing.T) {
	e := newJoinedTicketEngine(t)
	ctx := mutationContext(t)
	doc, err := ParseDocument(`query Joined {
		tickets(order_by:{id:asc}){ id notes(where:{body:{eq:$body}}){body} }
		notes(id:1){id}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.gj.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"first", "unmatched", "first"} {
		var calls atomic.Int32
		rc := &RequestConfig{Vars: map[string]any{"body": func() string { calls.Add(1); return body }}}
		result, err := plan.Run(ctx, nil, rc)
		if err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 1 || strings.Contains(string(result.Data), `"body":"first"`) != (body == "first") {
			t.Fatalf("bound %q %d times, got %s", body, calls.Load(), result.Data)
		}
	}
}

func TestCrossDatabaseHashTracksChildEdits(t *testing.T) {
	e := newJoinedTicketEngine(t)
	ctx := mutationContext(t)
	for _, query := range []string{
		`query Joined { tickets(id:1) { id notes { body } } }`,
		`query Both { tickets(id:1) { id } notes(id:1) { body } }`,
	} {
		read := func() *Result {
			t.Helper()
			res, err := e.gj.GraphQL(ctx, query, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		before := read()
		if _, err := e.ledger.Exec("UPDATE notes SET body = body || '!' WHERE id = 1"); err != nil {
			t.Fatal(err)
		}
		after := read()
		if string(before.Data) == string(after.Data) || before.Hash == after.Hash || after.Hash != read().Hash {
			t.Errorf("response hash failed to track source change: %s (%x) -> %s (%x)", before.Data, before.Hash, after.Data, after.Hash)
		}
	}
}

func TestCrossDatabaseSingleWriteWithResponseJoin(t *testing.T) {
	e := newJoinedTicketEngine(t)
	ctx := mutationContext(t)
	// A failed SQL statement has been dispatched, but never reached the join.
	res, err := e.gj.GraphQL(ctx, `mutation {tickets(insert:{id:1,status:"duplicate"}) {id notes{body}}}`, nil, nil)
	wantFailure := []SourceWriteOutcome{{Source: "app", Status: SourceWriteUnknown}}
	if err == nil || res == nil || res.Extensions == nil || !slices.Equal(res.Extensions.SourceWrites, wantFailure) || e.ticketStatus(t, 1) != "open" {
		t.Fatalf("unexpected result for rejected insert: %+v, %v", res, err)
	}
	const write = `mutation {tickets(id:1,update:{status:$status}) { id notes { body } }}`
	for _, outcome := range []struct {
		status  string
		failure bool
	}{{"first", false}, {"second", true}} {
		if outcome.failure {
			if _, err := e.ledger.Exec("DROP TABLE notes"); err != nil {
				t.Fatal(err)
			}
		}
		res, err := e.gj.GraphQL(ctx, write, []byte(`{"status":"`+outcome.status+`"}`), nil)
		if (err != nil) != outcome.failure || e.ticketStatus(t, 1) != outcome.status {
			t.Fatalf("wrong write or join result: %v", err)
		}
		if outcome.failure && (len(res.Data) != 0 || res.Hash != [32]byte{}) {
			t.Fatalf("incomplete response after join error: %+v", res)
		}
		want := []SourceWriteOutcome{{Source: "app", Status: SourceWriteApplied, ResponseFailed: outcome.failure}}
		if res.Extensions == nil || !slices.Equal(res.Extensions.SourceWrites, want) {
			t.Errorf("missing single-source outcome for write with cross-source response: %+v, want %+v", res.Extensions, want)
		}
	}
}

func TestCrossDatabaseReturningLargeID(t *testing.T) {
	e := newJoinedTicketEngine(t)
	ctx := mutationContext(t)
	const query = `mutation {
		tickets(insert:{id:9007199254740993,status:"new"}){id status}
		notes(insert:{id:9007199254740993,body:"also new"}){id body}
	}`
	res, err := e.gj.GraphQL(ctx, query, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(res.Data), "9007199254740993") != 2 {
		t.Fatalf("incorrect large ID in returned rows: %s", res.Data)
	}
}

func TestCrossDatabaseExplicitRootRouting(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	ctx := mutationContext(t)
	if _, err := e.ledger.Exec("CREATE TABLE tickets (id INTEGER PRIMARY KEY, status TEXT NOT NULL); INSERT INTO tickets VALUES(1,'ledger')"); err != nil {
		t.Fatal(err)
	}
	if err := e.gj.Reload(); err != nil {
		t.Fatal(err)
	}
	const read = `query Both {
		a:tickets(id:1) @database(name:"app") {status}
		b:tickets(id:1) @database(name:"ledger") {status}
	}`
	doc, err := ParseDocument(read)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.gj.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		res, err := plan.Run(ctx, nil, nil)
		var rows map[string]struct{ Status string }
		if err != nil || json.Unmarshal(res.Data, &rows) != nil || rows["a"].Status != "open" || rows["b"].Status != want {
			t.Fatalf("explicit root routing: %+v %v", res, err)
		}
	}
	check("ledger")
	restricted := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": true}})
	if _, err := plan.Run(restricted, nil, nil); !errors.Is(err, errUnavailableSourceTable) {
		t.Fatalf("prepared query ignored source restriction: %v", err)
	}
	for _, directive := range []string{`@database(name:"missing")`, `@database(name:"app") @database(name:"ledger")`, `@database(name:$source)`} {
		query := `mutation {tickets(id:1,update:{status:"wrong"}) ` + directive + ` {id}}`
		if _, err := e.gj.GraphQL(ctx, query, nil, nil); err == nil {
			t.Errorf("accepted ambiguous or unknown target %s", directive)
		}
	}
	const write = `mutation {tickets(id:1,update:{status:"edited"}) @database(name:"ledger") {id}}`
	if _, err := e.gj.GraphQL(restricted, write, nil, nil); !errors.Is(err, errUnavailableSourceTable) {
		t.Fatalf("write ignored source restriction: %v", err)
	}
	check("ledger")
	if _, err := e.gj.GraphQL(ctx, write, nil, nil); err != nil {
		t.Fatal(err)
	}
	check("edited")
}

func TestCrossDatabaseRecheckGrantAfterBinding(t *testing.T) {
	for _, query := range []string{
		`mutation {tickets(id:$key,update:{status:"changed"}){id}}`,
		`mutation {tickets(id:$key,update:{status:"changed"}){id} notes(id:1,update:{body:"changed"}){id}}`,
		`mutation {tickets(id:1,update:{status:"changed"}){id notes(where:{id:{eq:$key}}){body}}}`,
	} {
		e := newJoinedTicketEngine(t)
		var stale atomic.Bool
		ctx := WithRequestAccess(mutationContext(t), RequestAccess{Version: "1", Current: func(context.Context, string) bool { return !stale.Load() }})
		rc := &RequestConfig{Vars: map[string]any{"key": func() int { stale.Store(true); return 1 }}}
		res, err := e.gj.GraphQL(ctx, query, nil, rc)
		if !stale.Load() || err == nil || e.ticketStatus(t, 1) != "open" || len(res.Data) != 0 {
			t.Fatalf("grant revoked while binding %s: result %+v, error %v", query, res, err)
		}
		if res.Extensions != nil {
			for _, outcome := range res.Extensions.SourceWrites {
				if outcome.Status != SourceWriteNotRun {
					t.Fatalf("dispatched stale request: %+v", outcome)
				}
			}
		}
		var note string
		if err := e.ledger.QueryRow("SELECT body FROM notes WHERE id=1").Scan(&note); err != nil || note != "first" {
			t.Fatalf("ledger changed after revocation: %q, %v", note, err)
		}
	}
}
