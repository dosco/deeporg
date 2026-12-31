package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/mongodriver"
	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestMongoRevisionUpdates(t *testing.T) {
	for _, fixture := range []struct {
		name, env  string
		standalone bool
	}{
		{"replica_set", "GJ_REVISION_MONGO_URI", false},
		{"standalone", "GJ_REVISION_MONGO_STANDALONE_URI", true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			uri := os.Getenv(fixture.env)
			if uri == "" {
				t.Skip(fixture.env + " selects a disposable MongoDB server")
			}
			mongoContract(t, uri, fixture.standalone)
		})
	}
}
func mongoContract(t *testing.T, uri string, standalone bool) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "Account-A"})
	schema := "revisions" + strings.ReplaceAll(uuid.NewString(), "-", "")
	db := client.Database(schema)
	defer db.Drop(ctx)
	hist := db.Collection("_gj_revision_items")
	coll, field := hist.Name(), "after.val"
	if standalone {
		coll, field = "items", "_gj_revision_history.after.val"
	}
	if err := db.CreateCollection(ctx, coll, options.CreateCollection().SetCollation(&options.Collation{Locale: "en", Strength: 2}).SetValidator(bson.M{field: bson.M{"$ne": "reject"}})); err != nil {
		t.Fatal(err)
	}
	_, err = db.Collection("items").InsertOne(ctx, bson.M{"_id": 1, "revision": "start", "val": "old"})
	if err != nil {
		t.Fatal(err)
	}
	cache := testCaches(t)
	newEngine := func() *core.GraphJin {
		pool := sql.OpenDB(mongodriver.NewConnector(client, schema))
		t.Cleanup(func() { pool.Close() })
		conf := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "mongodb", Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}}, Tables: []core.Table{{Name: "items", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"val"}}}}}
		g, err := core.NewGraphJin(&conf, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(cache()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	a, b := newEngine(), newEngine()
	if err := b.Reload(); err != nil {
		t.Fatal(err)
	}
	checkColdWarm(t, ctx, a, "items", "old")
	change := func(g *core.GraphJin, seen, val string, undo bool) error {
		op := `mutation { items(id:1,if_revision:$r,update:$data){id val revision} }`
		if undo {
			op = `mutation { items(id:1,undo:$r){id val revision} }`
		}
		vars, _ := json.Marshal(map[string]any{"r": seen, "data": map[string]string{"val": val}})
		result, err := g.GraphQL(ctx, op, vars, nil)
		if err == nil {
			var data struct{ Items *struct{ Revision string } }
			if e := json.Unmarshal(result.Data, &data); e != nil || data.Items == nil || data.Items.Revision == "" || data.Items.Revision == seen {
				return errors.New("write response did not return the committed revision: " + string(result.Data))
			}
		}
		return err
	}
	if err := change(a, "START", "wrong token", false); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("accepted a different textual revision: %v", err)
	}
	start := make(chan struct{})
	out := make(chan error, 2)
	for _, g := range []*core.GraphJin{a, b} {
		go func() { <-start; out <- change(g, "start", "win", false) }()
	}
	close(start)
	won, lost := 0, 0
	for range 2 {
		err := <-out
		if err == nil {
			won++
		} else if errors.Is(err, core.ErrRevisionConflict) {
			lost++
		} else {
			t.Fatal(err)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("wins %d losses %d", won, lost)
	}
	state := func(val string, entries int64) string {
		t.Helper()
		var row struct {
			Revision, Val string
			Entries       []struct{ Undo any } `bson:"_gj_revision_history"`
		}
		if err := db.Collection("items").FindOne(ctx, bson.M{}).Decode(&row); err != nil {
			t.Fatal(err)
		}
		n := int64(len(row.Entries))
		var err error
		if !standalone {
			n, err = hist.CountDocuments(ctx, bson.M{})
		}
		if err != nil || n != entries || row.Val != val {
			t.Fatalf("state %+v, history %d, %v", row, n, err)
		}
		return row.Revision
	}
	checkColdWarm(t, ctx, a, "items", "win")
	first := state("win", 1)
	const selection = `query {items(id:1){id val revision}}`
	history, err := a.ReadRowRevision(ctx, selection, nil, nil, first)
	if err != nil || !strings.Contains(string(history.After), "win") || history.Previous != "start" {
		t.Fatalf("MongoDB history: %+v, %v", history, err)
	}
	point := `query {items(id:1){val}}`
	at := time.Now().UTC().Add(time.Minute)
	snapshot, err := a.ReadRowRevisionAt(ctx, point, nil, nil, at)
	if err != nil || snapshot.Revision != first || !strings.Contains(string(snapshot.After), "win") {
		t.Fatalf("MongoDB timed history: %+v, %v", snapshot, err)
	}
	checkRevisionDirectives(t, ctx, a, "items", first, "start")
	if _, err := a.MergeRow(ctx, selection, nil, nil, history.Previous, []byte(`{"val":"stale value"}`)); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("MongoDB stale merge: %v", err)
	}
	if err := change(a, first, "reject", false); err == nil {
		t.Fatal("expected audit failure")
	}
	state("win", 1)
	if err := change(a, first, "second", false); err != nil {
		t.Fatal(err)
	}
	second := state("second", 2)
	checkColdWarm(t, ctx, a, "items", "second")
	if err := change(a, first, "", true); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("stale undo %v", err)
	}
	foreign := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "account-a"})
	if _, err := a.ReadRowRevision(foreign, selection, nil, nil, first); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		t.Fatalf("read another account's history: %v", err)
	}
	if _, err := a.ReadRowRevisionAt(foreign, point, nil, nil, at); !errors.Is(err, core.ErrRevisionHistoryUnavailable) {
		t.Fatalf("read another account's timed history: %v", err)
	}
	vars, _ := json.Marshal(map[string]string{"r": second})
	if _, err := b.GraphQL(foreign, `mutation {items(id:1,undo:$r){val}}`, vars, nil); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("undo with differently cased account: %v", err)
	}
	if err := change(b, second, "", true); err != nil {
		t.Fatal(err)
	}
	third := state("win", 3)
	checkColdWarm(t, ctx, a, "items", "win")
	editWon := raceEditUndo(t, func() error { return change(a, third, "edit-won", false) }, func() error { return change(b, third, "", true) })
	want := "second"
	if editWon {
		want = "edit-won"
	}
	current := state(want, 4)
	if current == third {
		t.Fatal("race winner reused the prior revision")
	}
	checkColdWarm(t, ctx, a, "items", want)
	restored := checkSameValueRevisions(t, ctx, a, b, "items", want, current)
	if state(want, 6) != restored {
		t.Fatal("database revision differs from the cached undo")
	}
}
