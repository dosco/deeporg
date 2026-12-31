package revision_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/mongodriver"
	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestMongoMutationJournals(t *testing.T) {
	for _, env := range []string{"GJ_REVISION_MONGO_URI", "GJ_REVISION_MONGO_SHARDED_URI"} {
		t.Run(env, func(t *testing.T) {
			uri := os.Getenv(env)
			if uri == "" {
				t.Skip("requires a disposable transactional MongoDB source")
			}
			ctx := context.WithValue(t.Context(), core.UserIDKey, "alice")
			client, err := mongo.Connect(options.Client().ApplyURI(uri))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { client.Disconnect(context.Background()) })
			name := "journals" + strings.ReplaceAll(uuid.NewString(), "-", "")
			db := client.Database(name)
			t.Cleanup(func() { db.Drop(context.Background()) })
			for _, collection := range []string{"items", "_graphjin_mutation_receipts", "_graphjin_change_head", "_graphjin_change_events", "_gj_revision_items"} {
				if err := db.CreateCollection(ctx, collection); err != nil {
					t.Fatal(err)
				}
			}
			if env == "GJ_REVISION_MONGO_SHARDED_URI" {
				// Put the source document on a shard other than the primary
				// that owns the unsharded receipt and outbox collections.
				admin := client.Database("admin")
				var layout struct{ Primary string }
				if err := client.Database("config").Collection("databases").FindOne(ctx, bson.M{"_id": name}).Decode(&layout); err != nil {
					t.Fatal(err)
				}
				var cluster struct {
					Shards []struct {
						ID string `bson:"_id"`
					}
				}
				if err := admin.RunCommand(ctx, bson.D{{Key: "listShards", Value: 1}}).Decode(&cluster); err != nil {
					t.Fatal(err)
				}
				other := ""
				for _, shard := range cluster.Shards {
					if shard.ID != layout.Primary {
						other = shard.ID
						break
					}
				}
				if other == "" {
					t.Fatal("sharded journal test needs two shards")
				}
				if err := admin.RunCommand(ctx, bson.D{{Key: "shardCollection", Value: name + ".items"}, {Key: "key", Value: bson.M{"_id": 1}}}).Err(); err != nil {
					t.Fatal(err)
				}
				if err := admin.RunCommand(ctx, bson.D{{Key: "moveChunk", Value: name + ".items"}, {Key: "find", Value: bson.M{"_id": 1}}, {Key: "to", Value: other}}).Err(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.Collection("items").InsertOne(ctx, bson.M{"_id": 1, "val": "before", "revision": "start"}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Collection("_graphjin_change_head").InsertOne(ctx, bson.M{"_id": "changes", "seq": int64(0)}); err != nil {
				t.Fatal(err)
			}
			pool := sql.OpenDB(mongodriver.NewConnector(client, name))
			defer pool.Close()
			cache := testCaches(t)
			cfg := core.Config{CacheTrackingEnabled: true, Sources: []core.SourceConfig{{Name: "app", Kind: "database", Type: "mongodb",
				Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated"}}},
				Tables: []core.Table{{Name: "items", Source: "app", Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"val"}}}}}
			gj, err := core.NewGraphJin(&cfg, pool, core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetMutationEvents("app"), core.OptionSetResponseCache(cache()))
			if err != nil {
				t.Fatal(err)
			}
			defer gj.Close()
			checkColdWarm(t, ctx, gj, "items", "before")
			const write = `mutation {items(id:1,if_revision:$revision,update:{val:$val}){id val revision}}`
			const point = `query {items(id:1){id val revision}}`
			vars := []byte(`{"revision":"start","val":"committed"}`)
			for i := range 2 {
				_, receipt, err := gj.GraphQLWithReceipt(ctx, "once", write, vars, nil)
				if err != nil || receipt.ID == "" || receipt.Replay != (i == 1) {
					t.Fatalf("mutation receipt %d: %+v, %v", i, receipt, err)
				}
			}
			checkColdWarm(t, ctx, gj, "items", "committed")
			events, err := gj.ReadMutationEvents(ctx, "app", 0)
			if err != nil || len(events) != 1 || events[0].Position != 1 || events[0].Targets[0].Table != "items" {
				t.Fatalf("events: %+v, %v", events, err)
			}
			var row struct{ Revision string }
			if err := db.Collection("items").FindOne(ctx, bson.M{"_id": 1}).Decode(&row); err != nil {
				t.Fatal(err)
			}
			vars, _ = json.Marshal(map[string]string{"revision": row.Revision, "val": "reviewed"})
			preview, err := gj.PreviewMutation(ctx, core.ReviewQuery{Query: point}, write, vars, nil)
			if err != nil || !strings.Contains(string(preview.Before), "committed") || !strings.Contains(string(preview.After), "reviewed") {
				t.Fatalf("preview: %+v, %v", preview, err)
			}
			warm, err := gj.GraphQL(ctx, `query RevisionValue { items(id:1){val} }`, nil, nil)
			if err != nil || !warm.CacheHit() || !matchResultHas(t, warm, `"val":"committed"`) {
				t.Fatalf("preview disturbed the committed cached row: %v %v", warm, err)
			}
			if events, err := gj.ReadMutationEvents(ctx, "app", 1); err != nil || len(events) != 0 {
				t.Fatalf("preview appended an event: %+v, %v", events, err)
			}
			if _, err := gj.ApplyReviewedMutation(ctx, preview); err != nil {
				t.Fatal(err)
			}
			if _, err := gj.ApplyReviewedMutation(ctx, preview); !errors.Is(err, core.ErrReviewedDataChanged) {
				t.Fatalf("replayed stale review: %v", err)
			}
			checkColdWarm(t, ctx, gj, "items", "reviewed")
			if events, err := gj.ReadMutationEvents(ctx, "app", 1); err != nil || len(events) != 1 || events[0].Position != 2 {
				t.Fatalf("committed preview event: %+v, %v", events, err)
			}
			if err := db.Collection("items").FindOne(ctx, bson.M{"_id": 1}).Decode(&row); err != nil {
				t.Fatal(err)
			}
			vars, _ = json.Marshal(map[string]string{"revision": row.Revision, "val": "recovered"})
			eventCollection := db.Collection("_graphjin_change_events")
			if _, err := eventCollection.InsertOne(ctx, bson.M{"_id": int64(3), "source": "other"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := gj.GraphQLWithReceipt(ctx, "recover", write, vars, nil); err == nil {
				t.Fatal("a failed event append committed the mutation")
			}
			if _, err := eventCollection.DeleteOne(ctx, bson.M{"_id": int64(3)}); err != nil {
				t.Fatal(err)
			}
			if _, ack, err := gj.GraphQLWithReceipt(ctx, "recover", write, vars, nil); err != nil || ack.Replay {
				t.Fatalf("failed event retained its receipt or write: %+v, %v", ack, err)
			}
			checkColdWarm(t, ctx, gj, "items", "recovered")
			if events, err := gj.ReadMutationEvents(ctx, "app", 2); err != nil || len(events) != 1 || events[0].Position != 3 {
				t.Fatalf("failed append advanced the cursor: %+v, %v", events, err)
			}
			if env == "GJ_REVISION_MONGO_SHARDED_URI" {
				if err := client.Database("admin").RunCommand(ctx, bson.D{{Key: "shardCollection", Value: name + "._graphjin_mutation_receipts"}, {Key: "key", Value: bson.M{"_id": 1}}}).Err(); err != nil {
					t.Fatal(err)
				}
				if _, _, err := gj.GraphQLWithReceipt(ctx, "unsafe", write, vars, nil); !errors.Is(err, core.ErrIdempotencyUnavailable) {
					t.Fatalf("sharded receipt collection was accepted: %v", err)
				}
			}
		})
	}
}
