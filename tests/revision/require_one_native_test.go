package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dosco/graphjin/cassandradriver"
	"github.com/dosco/graphjin/clickhousedriver"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/mongodriver"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func newMatchEngine(t *testing.T, kind string, pool *sql.DB, tables ...core.Table) *core.GraphJin {
	t.Helper()
	t.Cleanup(func() { pool.Close() })
	conf := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: kind,
		Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}}}, Tables: tables}
	gj, err := core.NewGraphJin(&conf, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(testCaches(t)()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	return gj
}

func checkNativeFeatureRead(t *testing.T, ctx context.Context, gj *core.GraphJin) func(int) {
	t.Helper()
	p, err := gj.InspectRowPermissions(ctx, `query {items(id:1){id val}}`, nil, nil)
	if err != nil || !p.Visible || !p.Update {
		t.Fatalf("row permission %+v: %v", p, err)
	}
	const list = `query {items(where:{id:{eq:1}}){id val}}`
	keys := map[string]string{"items": "id"}
	changes, checkpoint, err := gj.SyncQuery(ctx, list, nil, nil, keys, nil)
	if err != nil || !changes.Reset || len(changes.Roots["items"].Upserted) != 1 {
		t.Fatalf("initial sync %+v: %v", changes, err)
	}
	return func(want int) {
		t.Helper()
		changes, _, err := gj.SyncQuery(ctx, list, nil, nil, keys, checkpoint)
		if err != nil || changes.Reset || len(changes.Roots["items"].Upserted) != want {
			t.Fatalf("incremental sync %+v: %v", changes, err)
		}
	}
}

// Use the same query as checkColdWarm so an archived row must evict the
// old value and restoring the row must evict a cached miss.
func checkHiddenArchive(t *testing.T, ctx context.Context, gj *core.GraphJin) {
	t.Helper()
	for _, hit := range []bool{false, true} {
		res, err := gj.GraphQL(ctx, "query RevisionValue { archives(id:1){val} }", nil, nil)
		if err != nil || res.CacheHit() != hit || !matchResultHas(t, res, `"archives":null`) {
			t.Fatalf("hidden archive, want cache hit %t: %+v, %v", hit, res, err)
		}
	}
}

func TestRequireOneMongo(t *testing.T) {
	for _, env := range []string{"GJ_REVISION_MONGO_URI", "GJ_REVISION_MONGO_STANDALONE_URI"} {
		t.Run(env, func(t *testing.T) {
			uri := os.Getenv(env)
			if uri == "" {
				t.Skip("disposable MongoDB address required")
			}
			standalone := env == "GJ_REVISION_MONGO_STANDALONE_URI"
			client, err := mongo.Connect(options.Client().ApplyURI(uri))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { client.Disconnect(context.Background()) })
			ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
			schema := "matches" + strings.ReplaceAll(uuid.NewString(), "-", "")
			db := client.Database(schema)
			t.Cleanup(func() { db.Drop(context.Background()) })
			if err := db.CreateCollection(ctx, "_graphjin_mutation_receipts"); err != nil {
				t.Fatal(err)
			}
			items := db.Collection("items")
			objectKey := bson.NewObjectID()
			if _, err := db.Collection("object_archives").InsertOne(ctx, bson.M{"_id": objectKey, "archived": false, "val": "ObjectId image"}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Collection("archives").InsertMany(ctx, []bson.M{
				{"_id": 1, "archived": false, "val": "before"},
				{"_id": 2, "val": "unset marker"},
			}); err != nil {
				t.Fatal(err)
			}
			_, err = items.InsertMany(ctx, []bson.M{
				{"_id": 1, "grp": "single", "val": "old"},
				{"_id": 2, "grp": "multiple", "val": "old"},
				{"_id": 3, "grp": "multiple", "val": "old"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !standalone {
				if _, err := items.InsertOne(ctx, bson.M{"_id": bson.NewObjectID(), "grp": "objectid", "val": "old"}); err != nil {
					t.Fatal(err)
				}
			}
			gj := newMatchEngine(t, "mongodb", sql.OpenDB(mongodriver.NewConnector(client, schema)),
				core.Table{Name: "archives", Source: "app", SoftDelete: &core.SoftDeletePolicy{Column: "archived"}},
				core.Table{Name: "object_archives", Source: "app", SoftDelete: &core.SoftDeletePolicy{Column: "archived"}})
			checkColdWarm(t, ctx, gj, "archives", "before")
			const archive = `mutation {archives(id:1,delete:true){id val}}`
			const restore = `mutation {archives(id:1,restore:true){id val}}`
			const list = `query {archives {id val}}`
			{
				if res, err := gj.GraphQL(ctx, archive, nil, nil); err != nil || !matchResultHas(t, res, `"val":"before"`) {
					t.Fatalf("archive preimage %+v: %v", res, err)
				}
				if res, err := gj.GraphQL(ctx, list, nil, nil); err != nil ||
					!matchResultHas(t, res, `"val":"unset marker"`) || strings.Contains(string(res.Data), "before") {
					t.Fatalf("archived row visibility %+v: %v", res, err)
				}
				checkHiddenArchive(t, ctx, gj)
				if res, err := gj.GraphQL(ctx, restore, nil, nil); err != nil || !matchResultHas(t, res, `"val":"before"`) {
					t.Fatalf("restored row %+v: %v", res, err)
				}
			}
			checkColdWarm(t, ctx, gj, "archives", "before")
			objectVars, _ := json.Marshal(map[string]string{"key": objectKey.Hex()})
			if res, err := gj.GraphQL(ctx, `mutation {object_archives(id:$key,delete:true){id val}}`, objectVars, nil); err != nil ||
				!matchResultHas(t, res, `"val":"ObjectId image"`) {
				t.Fatalf("ObjectId archive image %+v: %v", res, err)
			}
			if _, err := gj.GraphQL(ctx, `mutation {object_archives(id:$key,delete:true){id}}`, objectVars, nil); !errors.Is(err, core.ErrMatchCount) {
				t.Fatalf("ObjectId archived twice: %v", err)
			}
			checkColdWarm(t, ctx, gj, "items", "old")
			verifySync := checkNativeFeatureRead(t, ctx, gj)
			update := func(where string) (*core.Result, error) {
				return gj.GraphQL(ctx, "mutation { items(require_one:true,where:"+where+",update:$patch){id grp val} }",
					[]byte(`{"patch":{"val":"new","grp":"updated"}}`), nil)
			}
			if standalone {
				if _, err := update(`{grp:{eq:"multiple"}}`); err == nil || !strings.Contains(err.Error(), "scalar id") {
					t.Fatalf("standalone collection-wide count must fail closed: %v", err)
				}
			} else {
				for _, group := range []string{"none", "multiple"} {
					if _, err := update(`{grp:{eq:"` + group + `"}}`); !errors.Is(err, core.ErrMatchCount) {
						t.Fatalf("%s: expected match rejection, got %v", group, err)
					}
				}
			}
			if _, err := update("{id:{eq:99}}"); !errors.Is(err, core.ErrMatchCount) {
				t.Fatalf("missing id: %v", err)
			}
			filter := `{grp:{eq:"single"}}`
			if standalone {
				filter = `{id:{eq:1},grp:{eq:"single"}}`
			}
			result, err := update(filter)
			if err != nil || !matchResultHas(t, result, `"val":"new"`, `"id":1`) {
				t.Fatalf("single match failed, data %v, error %v", result, err)
			}
			verifySync(1)
			checkColdWarm(t, ctx, gj, "items", "new")
			if _, err := gj.GraphQL(ctx, `mutation {items(id:1,require:{val:{eq:"old"}},update:{val:"never"}){id}}`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
				t.Fatalf("stale dynamic requirement: %v", err)
			}
			if !standalone {
				result, err = update(`{grp:{eq:"objectid"}}`)
				if err != nil || !matchResultHas(t, result, `"val":"new"`) {
					t.Fatalf("ObjectId match failed, data %v, error %v", result, err)
				}
			}
			n, err := items.CountDocuments(ctx, bson.M{"grp": "multiple", "val": "old"})
			if err != nil || n != 2 {
				t.Fatalf("rejected update changed data: %d, %v", n, err)
			}
			const request = `mutation {items(id:1,require:{val:{eq:"new"}},update:{val:"receipted"}){id val}}`
			if standalone {
				if _, _, err := gj.GraphQLWithReceipt(ctx, "edit", request, nil, nil); !errors.Is(err, core.ErrIdempotencyUnavailable) {
					t.Fatalf("standalone receipt: %v", err)
				}
				if res, err := gj.GraphQL(ctx, `query {items(id:1){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"new"`) {
					t.Fatalf("rejected receipt changed document %v: %v", res, err)
				}
				return
			}
			type attempt struct {
				receipt core.MutationReceipt
				err     error
			}
			both := make(chan attempt, 2)
			start := make(chan struct{})
			for range 2 {
				go func() {
					<-start
					_, receipt, err := gj.GraphQLWithReceipt(ctx, "edit", request, nil, nil)
					both <- attempt{receipt, err}
				}()
			}
			close(start)
			a, b := <-both, <-both
			if a.err != nil || b.err != nil || a.receipt.ID == "" || a.receipt.ID != b.receipt.ID || a.receipt.Replay == b.receipt.Replay {
				t.Fatalf("concurrent MongoDB receipts %+v; %+v", a, b)
			}
			if res, err := gj.GraphQL(ctx, `query {items(id:1){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"receipted"`) {
				t.Fatalf("receipted document %v: %v", res, err)
			}
		})
	}
}

func TestRequireOneCassandra(t *testing.T) {
	addr := os.Getenv("GJ_REVISION_CASSANDRA_ADDR")
	if addr == "" {
		t.Skip("disposable Cassandra address required")
	}
	cl := gocql.NewCluster(addr)
	cl.ProtoVersion = 4
	session, err := cl.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	schema := "matches" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(q string, args ...any) {
		t.Helper()
		if err := session.Query(q, args...).Exec(); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE KEYSPACE " + schema + " WITH replication={'class':'SimpleStrategy','replication_factor':1}")
	defer exec("DROP KEYSPACE " + schema)
	table := schema + ".items"
	exec("CREATE TABLE " + table + " (id int PRIMARY KEY, val text, tag text)")
	exec("INSERT INTO " + table + " (id,val) VALUES(1,'old')")
	exec("INSERT INTO " + table + " (id,val) VALUES(2,'old')")
	exec("INSERT INTO " + table + " (id) VALUES(3)")
	exec("INSERT INTO " + table + " (id) VALUES(4)")
	exec("INSERT INTO " + table + " (id,tag) VALUES(5,'present')")
	exec("CREATE TABLE " + schema + ".archives (id int PRIMARY KEY, val text, archived boolean)")
	exec("INSERT INTO " + schema + ".archives(id,val,archived) VALUES (1,'before',false)")
	exec("CREATE TABLE " + schema + ".clustered (tenant int, id int, label text static, val text, PRIMARY KEY(tenant,id))")
	exec("INSERT INTO " + schema + ".clustered(tenant,id,label,val) VALUES (1,1,'shared','before')")
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	gj := newMatchEngine(t, "cassandra", sql.OpenDB(cassandradriver.NewConnector(session, schema)),
		core.Table{Name: "archives", Source: "app", Cassandra: &core.CassandraConfig{AllowFiltering: true}, SoftDelete: &core.SoftDeletePolicy{Column: "archived"}})
	checkColdWarm(t, ctx, gj, "items", "old")
	verifySync := checkNativeFeatureRead(t, ctx, gj)
	update := func(where string) (*core.Result, error) {
		return gj.GraphQL(ctx, "mutation { items(require_one:true,where:"+where+",update:{val:\"new\"}){id val} }", nil, nil)
	}
	if _, err := update("{id:{eq:99}}"); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("missing id: %v", err)
	}
	if _, err := update(`{id:{eq:1},val:{eq:"missing"}}`); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("no match on existing id: %v", err)
	}
	if _, err := update(`{val:{eq:"old"}}`); err == nil || !strings.Contains(err.Error(), "every primary key") {
		t.Fatalf("Cassandra non-key predicate must fail closed: %v", err)
	}
	result, err := update(`{id:{eq:1},val:{eq:"old"}}`)
	if err != nil || !matchResultHas(t, result, `"id":1`, `"val":"new"`) {
		t.Fatalf("single match failed, data %v, error %v", result, err)
	}
	verifySync(1)
	checkColdWarm(t, ctx, gj, "items", "new")
	if _, err := gj.GraphQL(ctx, `mutation {items(id:1,require:{val:{eq:"old"}},update:{val:"never"}){id}}`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("stale dynamic requirement: %v", err)
	}
	var val string
	if err := session.Query("SELECT val FROM " + table + " WHERE id=2").Scan(&val); err != nil || val != "old" {
		t.Fatalf("other row changed: %q, %v", val, err)
	}
	result, err = update(`{id:{eq:2}}`)
	if err != nil || !matchResultHas(t, result, `"id":2`, `"val":"new"`) {
		t.Fatalf("key-only match failed, data %v, error %v", result, err)
	}
	if res, err := update(`{id:{eq:3}}`); err != nil || !matchResultHas(t, res, `"val":"new"`) {
		t.Fatalf("key-only match on a nullable column: %v, %v", res, err)
	}
	if _, err := gj.GraphQL(ctx, `mutation {items(id:1,require:{val:{eq:"old"}},delete:true){id val}}`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("stale delete: %v", err)
	}
	if res, err := gj.GraphQL(ctx, `mutation {items(id:1,require_one:true,delete:true){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"new"`) {
		t.Fatalf("conditional delete preimage: %v, %v", res, err)
	}
	if _, err := gj.GraphQL(ctx, `mutation {items(id:1,require_one:true,delete:true){id}}`, nil, nil); !errors.Is(err, core.ErrMatchCount) {
		t.Fatalf("missing delete: %v", err)
	}
	if res, err := gj.GraphQL(ctx, `query {items(id:4){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"id":4`, `"val":null`) {
		t.Fatalf("Cassandra read replaced NULL with a zero value: %v, %v", res, err)
	}
	if _, err := gj.GraphQL(ctx, `mutation {items(id:4,require_one:true,delete:true){id val}}`, nil, nil); err == nil || !strings.Contains(err.Error(), "non-null comparison") {
		t.Fatalf("conditional delete with a NULL-only preimage must fail: %v", err)
	}
	if res, err := gj.GraphQL(ctx, `mutation {items(id:4,require_one:true,delete:true){id}}`, nil, nil); err != nil || !matchResultHas(t, res, `"id":4`) {
		t.Fatalf("key-only delete of the row with NULL values: %v, %v", res, err)
	}
	if res, err := gj.GraphQL(ctx, `mutation {items(id:5,require_one:true,delete:true){id val tag}}`, nil, nil); err != nil || !matchResultHas(t, res, `"id":5`, `"val":null`, `"tag":"present"`) {
		t.Fatalf("conditional delete with a non-NULL guard and a NULL field: %v, %v", res, err)
	}
	if _, err := gj.GraphQL(ctx, `mutation {clustered(where:{tenant:{eq:1},id:{eq:2}},require:{label:{eq:"shared"}},update:{val:"must not insert"}){id}}`, nil, nil); err == nil || !strings.Contains(err.Error(), "non-null comparison on a regular column") {
		t.Fatalf("partition-level condition must not create a missing clustered row: %v", err)
	}
	if err := session.Query("SELECT val FROM " + schema + ".clustered WHERE tenant=1 AND id=2").Scan(&val); !errors.Is(err, gocql.ErrNotFound) {
		t.Fatalf("guard matched a partition-only value: %v", err)
	}
	checkColdWarm(t, ctx, gj, "archives", "before")
	if res, err := gj.GraphQL(ctx, `mutation {archives(id:1,delete:true){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"before"`) {
		t.Fatalf("soft delete preimage: %v, %v", res, err)
	}
	if res, err := gj.GraphQL(ctx, `query {archives(id:1){id}}`, nil, nil); err != nil || !matchResultHas(t, res, `"archives":null`) {
		t.Fatalf("archived row visibility: %v, %v", res, err)
	}
	checkHiddenArchive(t, ctx, gj)
	if res, err := gj.GraphQL(ctx, `mutation {archives(id:1,restore:true){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"before"`) {
		t.Fatalf("restore: %v, %v", res, err)
	}
	checkColdWarm(t, ctx, gj, "archives", "before")
	if _, err := gj.GraphQL(ctx, `mutation {archives(insert:$data){id}}`, []byte(`{"data":{"id":2,"val":"new archive"}}`), nil); err != nil {
		t.Fatal(err)
	}
	if res, err := gj.GraphQL(ctx, `query {archives(id:2){id val}}`, nil, nil); err != nil || !matchResultHas(t, res, `"val":"new archive"`) {
		t.Fatalf("new lifecycle row defaults active: %v, %v", res, err)
	}
}

func TestRequireOneClickHouseFailsClosed(t *testing.T) {
	addr := os.Getenv("GJ_REVISION_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("disposable ClickHouse address required")
	}
	db, err := sql.Open("clickhouse", "clickhouse://"+addr)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema := "matches" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE DATABASE " + schema)
	defer db.Exec("DROP DATABASE " + schema)
	table := schema + ".items"
	exec("CREATE TABLE " + table + " (id Int32, val String) ENGINE=MergeTree ORDER BY id")
	exec("INSERT INTO " + table + " VALUES(1,'only'),(2,'both'),(2,'both')")
	ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
	gj := newMatchEngine(t, "clickhouse", sql.OpenDB(clickhousedriver.NewConnector(db, schema)))
	checkColdWarm(t, ctx, gj, "items", "only")
	verifySync := checkNativeFeatureRead(t, ctx, gj)
	for _, value := range []string{"none", "only", "both"} {
		query := "mutation { items(require:{val:{eq:$val}},where:{val:{eq:$val}},update:{val:\"never\"}){id val} }"
		if _, err := gj.GraphQL(ctx, query, []byte(`{"val":"`+value+`"}`), nil); err == nil || !strings.Contains(err.Error(), "cannot enforce") {
			t.Fatalf("%s: expected unsupported precondition, got %v", value, err)
		}
	}
	verifySync(0)
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE val='never'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unsupported writes changed %d rows: %v", n, err)
	}
}
