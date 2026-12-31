package core

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func prepareEventFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	statements, err := MutationEventDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMutationEventsCommitAndReplay(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "events.db")+"?_busy_timeout=15000&_journal_mode=WAL")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prepareEventFixture(t, db)
	prepareReceiptFixture(t, db)
	if _, err := db.Exec("CREATE TABLE purchases(id INTEGER PRIMARY KEY, description TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Type: "sqlite", Kind: "database",
		Access: SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}, db, OptionSetMutationEvents("app"), OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := context.WithValue(t.Context(), UserIDKey, "alice")
	purchase := `mutation { purchases(insert:{description:$v}) {id} }`
	check := func(after int64, n int) {
		t.Helper()
		got, err := g.ReadMutationEvents(ctx, "app", after)
		if err != nil || len(got) != n {
			t.Fatalf("after %d got %+v, want %d events: %v", after, got, n, err)
		}
		for i, event := range got {
			if event.Position != after+int64(i)+1 || event.Source != "app" || event.Kind != "insert" ||
				len(event.Targets) != 1 || event.Targets[0].Table != "purchases" {
				t.Fatalf("event %d: %+v", i, event)
			}
		}
	}
	if _, err := g.GraphQL(ctx, purchase, nil, nil); err == nil {
		t.Fatal("write with missing input should fail")
	}
	check(0, 0)
	vars := []byte(`{"v":"first"}`)
	for i := range 2 {
		if _, r, err := g.GraphQLWithReceipt(ctx, "same operation", purchase, vars, nil); err != nil || r.Replay != (i == 1) {
			t.Fatalf("receipt %+v, %v", r, err)
		}
	}
	check(0, 1)
	check(1, 0)

	var writes sync.WaitGroup
	outcomes := make(chan error, 4)
	for range 4 {
		writes.Go(func() {
			_, err := g.GraphQL(ctx, purchase, vars, nil)
			outcomes <- err
		})
	}
	writes.Wait()
	close(outcomes)
	for err := range outcomes {
		if err != nil {
			t.Fatal(err)
		}
	}
	check(1, 4)
	check(5, 0)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.GraphQLTx(ctx, tx, purchase, vars, nil); err != nil {
		t.Fatal(err)
	}
	check(5, 0)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check(5, 0)
	if _, err := db.Exec("DELETE FROM _graphjin_change_head"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.GraphQL(ctx, purchase, vars, nil); !errors.Is(err, ErrMutationEventsUnavailable) {
		t.Fatalf("missing event counter: %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM purchases").Scan(&count); err != nil || count != 5 {
		t.Fatalf("outbox failure committed a purchase, count %d: %v", count, err)
	}
}

func TestMutationEventsAcrossIndependentSources(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	prepareEventFixture(t, e.app)
	prepareEventFixture(t, e.ledger)
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{
		{Name: "app", Type: "sqlite", Kind: "database", Default: true, Access: SourceAccessConfig{Read: "authenticated", Write: "authenticated"}},
		{Name: "ledger", Type: "sqlite", Kind: "database", Access: SourceAccessConfig{Read: "authenticated", Write: "authenticated"}},
	}}, e.app, OptionSetDatabases(map[string]*sql.DB{"app": e.app, "ledger": e.ledger}), OptionSetMutationEvents("app", "ledger"), OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	ctx := mutationContext(t)
	if _, err := gj.GraphQL(ctx, crossDatabaseWrite, nil, nil); err == nil {
		t.Fatal("multi-source change should fail before writes")
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("part of refused write committed")
	}
	for _, q := range []string{`mutation{tickets(id:1,update:{status:"done"}){id}}`, `mutation{notes(insert:{id:2,body:"done"}){id}}`} {
		if _, err := gj.GraphQL(ctx, q, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"app", "ledger"} {
		out, err := gj.ReadMutationEvents(ctx, source, 0)
		if err != nil || len(out) != 1 || out[0].Position != 1 || out[0].Source != source {
			t.Fatalf("%s: %+v, %v", source, out, err)
		}
	}
	if _, err := gj.ReadMutationEvents(ctx, "wrong", 0); !errors.Is(err, ErrMutationEventsUnavailable) {
		t.Fatal(err)
	}

	// Recompiling the app source must keep the ledger's change feed active.
	if err := gj.ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	if _, err := gj.GraphQL(ctx, `mutation{notes(insert:{id:3,body:"after reload"}){id}}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	out, err := gj.ReadMutationEvents(ctx, "ledger", 1)
	if err != nil || len(out) != 1 || out[0].Position != 2 || out[0].Source != "ledger" {
		t.Fatalf("ledger after app reload: %+v, %v", out, err)
	}
}

func TestMutationEventCommitFailureDiscardsTentativeData(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "events.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prepareEventFixture(t, db)
	// Let the statement return a row and the event append succeed. The
	// deferred constraint fails only when the enclosing transaction commits.
	if _, err := db.Exec(`CREATE TABLE vendors(id INTEGER PRIMARY KEY);
		CREATE TABLE purchases(id INTEGER PRIMARY KEY, vendor_id INTEGER NOT NULL REFERENCES vendors(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}, db, OptionSetMutationEvents("app"), OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	ctx := mutationContext(t)
	r, err := g.GraphQL(ctx, `mutation { purchases(insert:{id:1,vendor_id:1}){id} }`, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("expected deferred constraint error, got %v", err)
	}
	if len(r.Data) != 0 || r.Hash != [32]byte{} {
		t.Errorf("uncommitted response %s hash %x", r.Data, r.Hash)
	}
	if events, err := g.ReadMutationEvents(ctx, "app", 0); err != nil || len(events) != 0 {
		t.Fatalf("event survived rollback: %+v %v", events, err)
	}
}
