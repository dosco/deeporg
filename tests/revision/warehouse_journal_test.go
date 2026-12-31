package revision_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/tests/v4/hostedemu"
	"github.com/dosco/graphjin/tests/v4/hostedemu/bigquery"
	"github.com/dosco/graphjin/tests/v4/hostedemu/redshift"
	"github.com/dosco/graphjin/tests/v4/hostedemu/snowflake"
)

func TestWarehouseMutationJournals(t *testing.T) {
	kind := os.Getenv("GJ_REVISION_DB")
	var adapter hostedemu.Adapter
	ddl := "CREATE TABLE jobs (id INTEGER NOT NULL PRIMARY KEY, val VARCHAR(64));"
	switch kind {
	case "bigquery":
		adapter = bigquery.NewAdapter()
		ddl = "CREATE TABLE jobs (id INT64 NOT NULL PRIMARY KEY NOT ENFORCED, val STRING);"
	case "snowflake":
		adapter = snowflake.NewAdapter()
	case "redshift":
		adapter = redshift.NewLegacyAdapter()
	default:
		t.Skip("requires a warehouse simulator")
	}
	path := filepath.Join(t.TempDir(), "seed.sql")
	if err := os.WriteFile(path, []byte(ddl+"\nINSERT INTO jobs(id,val) VALUES(1,'ready');"), 0600); err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(hostedemu.NewConnector(hostedemu.Config{SeedPath: path, Backend: hostedemu.BackendDuckDB, Fallback: hostedemu.FallbackStrict}, adapter))
	defer db.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	receipt, err := core.MutationReceiptDDL(kind)
	if err != nil {
		t.Fatal(err)
	}
	events, err := core.MutationEventDDL(kind)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range append(events, receipt) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("provision %s: %v", stmt, err)
		}
	}
	cache := testCaches(t)
	conf := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind,
		Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}}
	gj, err := core.NewGraphJin(&conf, db, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetMutationEvents("app"), core.OptionSetResponseCache(cache()))
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	checkColdWarm(t, ctx, gj, "jobs", "ready")
	const query = `mutation {jobs(id:1,require:{val:{eq:$current}},update:{val:$next}){id val}}`
	failed := []byte(`{"current":"missing","next":"uncommitted"}`)
	if _, _, err := gj.GraphQLWithReceipt(ctx, "once", query, failed, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("failed precondition: %v", err)
	}
	if rows, err := gj.ReadMutationEvents(ctx, "app", 0); err != nil || len(rows) != 0 {
		t.Fatalf("failed write published an event: %+v, %v", rows, err)
	}
	succeeded := []byte(`{"current":"ready","next":"applied"}`)
	var id string
	for i := range 2 {
		res, receipt, err := gj.GraphQLWithReceipt(ctx, "once", query, succeeded, nil)
		if err != nil || receipt.ID == "" || receipt.Replay != (i == 1) || i == 1 && receipt.ID != id {
			t.Fatalf("receipt %d: %+v, %v", i, receipt, err)
		}
		if i == 0 && !matchResultHas(t, res, `"val":"applied"`) {
			t.Fatalf("mutation result %v", res)
		}
		id = receipt.ID
	}
	if _, _, err := gj.GraphQLWithReceipt(ctx, "once", query, failed, nil); !errors.Is(err, core.ErrIdempotencyConflict) {
		t.Fatalf("receipt key reused: %v", err)
	}
	checkColdWarm(t, ctx, gj, "jobs", "applied")
	if rows, err := gj.ReadMutationEvents(ctx, "app", 0); err != nil || len(rows) != 1 || rows[0].Position != 1 || rows[0].Kind != "update" {
		t.Fatalf("committed change event: %+v, %v", rows, err)
	}
	if rows, err := gj.ReadMutationEvents(ctx, "app", 1); err != nil || len(rows) != 0 {
		t.Fatalf("event cursor: %+v, %v", rows, err)
	}
	if _, err := gj.GraphQL(ctx, `mutation {jobs(id:1,update:{val:"without guard"}){id}}`, nil, nil); !errors.Is(err, core.ErrMutationEventsUnavailable) {
		t.Fatalf("accepted a mutation with scratch DDL: %v", err)
	}
	type attempt struct {
		receipt core.MutationReceipt
		err     error
	}
	start := make(chan struct{})
	outcomes := make(chan attempt, 2)
	for range 2 {
		go func() {
			<-start
			_, ack, err := gj.GraphQLWithReceipt(ctx, "parallel", query, []byte(`{"current":"applied","next":"concurrent"}`), nil)
			outcomes <- attempt{ack, err}
		}()
	}
	close(start)
	a, b := <-outcomes, <-outcomes
	if a.err != nil || b.err != nil || a.receipt.ID == "" || a.receipt.ID != b.receipt.ID || a.receipt.Replay == b.receipt.Replay {
		t.Fatalf("concurrent receipts: %+v, %+v", a, b)
	}
	checkColdWarm(t, ctx, gj, "jobs", "concurrent")
	if rows, err := gj.ReadMutationEvents(ctx, "app", 1); err != nil || len(rows) != 1 || rows[0].Position != 2 {
		t.Fatalf("concurrent event: %+v, %v", rows, err)
	}
}
