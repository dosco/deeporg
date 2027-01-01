package core

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func prepareReceiptFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	ddl, err := MutationReceiptDDL("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
}

func TestMutationReceiptConcurrentAndRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "receipt.db") + "?_busy_timeout=15000&_journal_mode=WAL"
	open := func() *sql.DB {
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db, other := open(), open()
	prepareReceiptFixture(t, db)
	if _, err := db.Exec("CREATE TABLE purchases (id INTEGER PRIMARY KEY, description TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	newEngine := func(db *sql.DB) *GraphJin {
		t.Helper()
		g, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite",
			Access: SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}, db, OptionSetDBSchemaWatcherDisabled(true))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	a, b := newEngine(db), newEngine(other)
	ctx := context.WithValue(t.Context(), UserIDKey, "buyer")
	const purchase = `mutation Buy { purchases(insert: {description:$value}) {id description} }`
	start := make(chan struct{})
	var group sync.WaitGroup
	type reply struct {
		result  *Result
		receipt MutationReceipt
		err     error
	}
	replies := make(chan reply, 2)
	for _, engine := range []*GraphJin{a, b} {
		group.Go(func() {
			<-start
			result, receipt, err := engine.GraphQLWithReceipt(ctx, "checkout:123", purchase, []byte(`{"value":"one"}`), nil)
			replies <- reply{result, receipt, err}
		})
	}
	close(start)
	group.Wait()
	first, second := <-replies, <-replies
	if first.err != nil || second.err != nil || first.receipt.ID == "" || first.receipt.ID != second.receipt.ID ||
		first.receipt.Replay == second.receipt.Replay {
		t.Fatalf("concurrent replies: %+v %+v", first, second)
	}
	for _, reply := range []reply{first, second} {
		if reply.receipt.Replay && len(reply.result.Data) != 0 {
			t.Fatalf("replay disclosed old projection: %s", reply.result.Data)
		}
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM purchases").Scan(&n); err != nil || n != 1 {
		t.Fatalf("expected one purchase, got %d (%v)", n, err)
	}
	if _, _, err := b.GraphQLWithReceipt(ctx, "checkout:123", purchase, []byte(`{"value":"two"}`), nil); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected key conflict, got %v", err)
	}
	if _, err := a.GraphQL(ctx, `query { _graphjin_mutation_receipts { receipt_id } }`, nil, nil); err == nil {
		t.Fatal("receipt table should be private")
	}
	if _, _, err := a.GraphQLWithReceipt(ctx, "rollback", purchase, nil, nil); err == nil {
		t.Fatal("mutation requiring a variable should fail")
	}
	if _, receipt, err := a.GraphQLWithReceipt(ctx, "rollback", purchase, []byte(`{"value":"two"}`), nil); err != nil || receipt.ID == "" || receipt.Replay {
		t.Fatalf("rollback consumed the key: %+v (%v)", receipt, err)
	}
}

func TestMutationReceiptCrossDatabase(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	prepareReceiptFixture(t, e.app)
	prepareReceiptFixture(t, e.ledger)
	if err := e.gj.Reload(); err != nil {
		t.Fatal(err)
	}
	ctx := mutationContext(t)
	if _, _, err := e.gj.GraphQLWithReceipt(ctx, "multi", crossDatabaseWrite, nil, nil); !errors.Is(err, ErrIdempotencyUnavailable) {
		t.Fatalf("cross-source mutation must fail first: %v", err)
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("a source committed part of a refused mutation")
	}
	var id string
	for _, q := range []string{
		`mutation {tickets(id:1,update:{status:"resolved"}){id}}`,
		`mutation {notes(insert:{id:2,body:"receipt"}){id}}`,
	} {
		_, receipt, err := e.gj.GraphQLWithReceipt(ctx, "shared", q, nil, nil)
		if err != nil || receipt.Replay || receipt.ID == "" || receipt.ID == id {
			t.Fatalf("source isolation: %+v %v", receipt, err)
		}
		id = receipt.ID
	}
}

func TestReviewedMutationReceipt(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	prepareReceiptFixture(t, e.app)
	if err := e.gj.ReloadDatabase("app"); err != nil {
		t.Fatal(err)
	}
	e.app.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(mutationContext(t), 5*time.Second)
	defer cancel()
	ctx = WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": true}, Current: func(ctx context.Context, _ string) bool {
		var version int
		var err error
		if tx := SourceAccessTransaction(ctx, e.app); tx != nil {
			err = tx.QueryRowContext(ctx, "SELECT 1").Scan(&version)
		} else {
			err = e.app.QueryRowContext(ctx, "SELECT 1").Scan(&version)
		}
		return err == nil && version == 1
	}})
	doc := func(query string) Document {
		t.Helper()
		document, err := ParseDocument(query)
		if err != nil {
			t.Fatal(err)
		}
		return document
	}
	review := RowReview{Source: "app", Root: "tickets", Keys: []string{"id"},
		Count: doc(`query {tickets(where:{id:{eq:1},status:{eq:"open"}}){count_id}}`),
		Rows:  doc(`query {tickets(where:{id:{eq:1},status:{eq:"open"}}){id status}}`)}
	tx, err := e.app.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := e.gj.PreviewRowsTx(withSourceAccessTransaction(ctx, e.app, tx), tx, review, func(context.Context, []map[string]any) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	const query = `mutation {tickets(where:{id:{eq:1},status:{eq:"open"}},update:{status:"resolved"}){id}}`
	const key = "reviewed-ticket"
	if _, receipt, err := e.gj.GraphQLWithReviewedReceipt(ctx, key, query, nil, nil, review, "stale"); !errors.Is(err, ErrReviewedDataChanged) || receipt.ID != "" {
		t.Fatalf("stale review: %+v %v", receipt, err)
	}
	if proof, err := e.gj.InspectReviewedMutationReceipt(ctx, key, query, nil, nil, "app", "stale"); err != nil || proof.ID != "" || e.ticketStatus(t, 1) != "open" {
		t.Fatalf("stale review committed: %+v %v", proof, err)
	}
	_, receipt, err := e.gj.GraphQLWithReviewedReceipt(ctx, key, query, nil, nil, review, digest)
	if err != nil || receipt.ID == "" || receipt.Replay || e.ticketStatus(t, 1) != "resolved" {
		t.Fatalf("apply: %+v %v", receipt, err)
	}
	if _, err := e.gj.InspectReviewedMutationReceipt(ctx, key, query, nil, nil, "app", "stale"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("review digest was not bound: %v", err)
	}
	if _, err := e.gj.InspectReviewedMutationReceipt(ctx, key, query, nil, nil, "ledger", digest); !errors.Is(err, ErrReviewedDataChanged) {
		t.Fatalf("review source was not bound: %v", err)
	}
	result, replay, err := e.gj.GraphQLWithReviewedReceipt(ctx, key, query, nil, nil, review, digest)
	if err != nil || !replay.Replay || replay.ID != receipt.ID || len(result.Data) != 0 {
		t.Fatalf("replay after target left filter: %+v %+v %v", result, replay, err)
	}
}

func TestMutationReceiptUsesEffectiveNamespace(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetNamespace("shop"), OptionSetDBSchemaWatcherDisabled(true))
	prepareReceiptFixture(t, e.app)
	if err := e.gj.Reload(); err != nil {
		t.Fatal(err)
	}
	ctx := mutationContext(t)
	const query = `mutation {tickets(id:1,update:{status:"resolved"}){id}}`
	_, first, err := e.gj.GraphQLWithReceipt(ctx, "checkout", query, nil, nil)
	if err != nil || first.Replay {
		t.Fatalf("initial receipt %+v: %v", first, err)
	}
	rc := &RequestConfig{}
	rc.SetNamespace("shop")
	_, retry, err := e.gj.GraphQLWithReceipt(ctx, "checkout", query, nil, rc)
	if err != nil || !retry.Replay || retry.ID != first.ID {
		t.Errorf("explicit default repeated the write: %+v %+v %v", first, retry, err)
	}
	rc.SetNamespace("another")
	_, other, err := e.gj.GraphQLWithReceipt(ctx, "checkout", query, nil, rc)
	if err != nil || other.Replay || other.ID == first.ID {
		t.Errorf("receipt carried over to another namespace: %+v %v", other, err)
	}
}
