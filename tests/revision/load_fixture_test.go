package revision_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dosco/graphjin/cassandradriver"
	"github.com/dosco/graphjin/clickhousedriver"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/mongodriver"
	"github.com/dosco/graphjin/tests/v4/hostedemu"
	"github.com/dosco/graphjin/tests/v4/hostedemu/bigquery"
	"github.com/dosco/graphjin/tests/v4/hostedemu/redshift"
	"github.com/dosco/graphjin/tests/v4/hostedemu/snowflake"
	"github.com/gocql/gocql"
	"github.com/google/uuid"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Every directed edge owns a disjoint range of keys, so one failing write
// cannot make the baseline for another pair depend on test order.
type loadSource struct {
	kind, links, nodes, edits string
	index                     int
	pools                     [2]*sql.DB
}

func loadSetting(t *testing.T, name string) string {
	t.Helper()
	if v := os.Getenv(name); v != "" {
		return v
	}
	t.Fatalf("%s required by the disposable driver matrix", name)
	return ""
}

func (s loadSource) fixture(t *testing.T, sources []loadSource, rows, keys, hot int) [2]*sql.DB {
	t.Helper()
	ctx := t.Context()
	schema := "load" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var peers []string
	for _, peer := range sources {
		if peer.kind != s.kind {
			peers = append(peers, "to"+peer.kind)
		}
	}
	// A set of parent rows with repeated child keys, a writable child
	// table and a separate table with immutable before/after history.
	links := func(id int) int { return s.index*keys + 1 + (id-1)%keys }
	tables := []string{s.links, s.nodes, s.edits}
	counts := []int{rows, len(sources) * keys, hot}
	linkCols := "id," + strings.Join(peers, ",")
	columns := []string{linkCols, "id,val,valid_from,valid_to,state", "id,val,revision"}
	tuples := func(k, id int) string {
		switch k {
		case 0:
			return strconv.Itoa(id) + strings.Repeat(","+strconv.Itoa(links(id)), len(peers))
		case 1:
			return fmt.Sprintf("%d,'seed%d',0,100,'new'", id, id)
		default:
			return fmt.Sprintf("%d,'start','rev%d'", id, id)
		}
	}
	exec := func(db *sql.DB, q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s %.90s: %v", s.kind, q, err)
		}
	}
	open := func(driver, dsn string) *sql.DB {
		db, err := sql.Open(driver, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	pools := func(connect func() *sql.DB) [2]*sql.DB {
		var pair [2]*sql.DB
		for i := range pair {
			db := connect()
			t.Cleanup(func() { db.Close() })
			pair[i] = db
		}
		return pair
	}
	switch s.kind {
	case "mongodb":
		client, err := mongo.Connect(options.Client().ApplyURI(loadSetting(t, "GJ_REVISION_MONGO_URI")))
		if err != nil {
			t.Fatal(err)
		}
		db := client.Database(schema)
		t.Cleanup(func() { db.Drop(context.Background()); client.Disconnect(context.Background()) })
		if err := db.CreateCollection(ctx, "_graphjin_mutation_receipts"); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateCollection(ctx, "_gj_revision_"+s.edits); err != nil {
			t.Fatal(err)
		}
		for k, table := range tables {
			docs := make([]any, counts[k])
			for i := range docs {
				id := i + 1
				doc := bson.M{"_id": id}
				switch k {
				case 0:
					for _, col := range peers {
						doc[col] = links(id)
					}
				case 1:
					doc["val"] = fmt.Sprintf("seed%d", id)
					doc["valid_from"], doc["valid_to"], doc["state"] = 0, 100, "new"
				case 2:
					doc["val"] = "start"
					doc["revision"] = fmt.Sprintf("rev%d", id)
				}
				docs[i] = doc
			}
			if _, err := db.Collection(table).InsertMany(ctx, docs); err != nil {
				t.Fatal(err)
			}
		}
		return pools(func() *sql.DB { return sql.OpenDB(mongodriver.NewConnector(client, schema)) })
	case "cassandra":
		cl := gocql.NewCluster(loadSetting(t, "GJ_REVISION_CASSANDRA_ADDR"))
		cl.ProtoVersion = 4
		session, err := cl.CreateSession()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(session.Close)
		run := func(q string) {
			if err := session.Query(q).Exec(); err != nil {
				t.Fatal(err)
			}
		}
		run("CREATE KEYSPACE " + schema + " WITH replication={'class':'SimpleStrategy','replication_factor':1}")
		t.Cleanup(func() { run("DROP KEYSPACE " + schema) })
		defs := []string{strings.Join(peers, " int,") + " int", "val text,valid_from int,valid_to int,state text", `val text,revision text,"_gj_revision_history" text`}
		for k, table := range tables {
			run("CREATE TABLE " + schema + "." + table + " (id int PRIMARY KEY," + defs[k] + ")")
			for i := 1; i <= counts[k]; {
				batch := session.NewBatch(gocql.UnloggedBatch)
				for end := min(i+32, counts[k]+1); i < end; i++ {
					batch.Query("INSERT INTO " + schema + "." + table + " (" + columns[k] + ") VALUES (" + tuples(k, i) + ")")
				}
				if err := session.ExecuteBatch(batch); err != nil {
					t.Fatal(err)
				}
			}
		}
		return pools(func() *sql.DB { return sql.OpenDB(cassandradriver.NewConnector(session, schema)) })
	}
	var adapter hostedemu.Adapter
	switch s.kind {
	case "bigquery":
		adapter = bigquery.NewAdapter()
	case "snowflake":
		adapter = snowflake.NewAdapter()
	case "redshift":
		adapter = redshift.NewLegacyAdapter()
	}
	history := "_gj_revision_" + s.edits
	if s.kind == "oracle" {
		history = `"` + strings.ToUpper(history) + `"`
	}
	ts := "TIMESTAMP"
	if s.kind == "mssql" {
		ts = "DATETIME2"
	}
	defs := []string{strings.Join(peers, " INTEGER,") + " INTEGER", "val VARCHAR(64),valid_from INTEGER,valid_to INTEGER,state VARCHAR(64)", "val VARCHAR(64),revision VARCHAR(64) NOT NULL"}
	var ddl []string
	for k, name := range tables {
		def := "id INTEGER NOT NULL PRIMARY KEY," + defs[k]
		if s.kind == "clickhouse" {
			def = strings.NewReplacer("INTEGER NOT NULL PRIMARY KEY", "Int32", "INTEGER", "Int32", "VARCHAR(64) NOT NULL", "String", "VARCHAR(64)", "String").Replace(def)
			if k == 2 {
				def += ",_gj_revision_history String DEFAULT '{}'"
			}
			ddl = append(ddl, "CREATE TABLE "+schema+"."+name+" ("+def+") ENGINE=MergeTree ORDER BY id")
		} else {
			ddl = append(ddl, "CREATE TABLE "+name+" ("+def+")")
		}
	}
	if s.kind != "clickhouse" {
		ddl = append(ddl, "CREATE TABLE "+history+" (gj_change VARCHAR(64) NOT NULL, gj_phase VARCHAR(8) NOT NULL, gj_previous VARCHAR(64), gj_undo VARCHAR(64), gj_actor VARCHAR(128), gj_role VARCHAR(128), gj_scope VARCHAR(128), gj_shape VARCHAR(64), gj_at "+ts+", id INTEGER NOT NULL, val VARCHAR(64), PRIMARY KEY(gj_change,gj_phase))")
	}
	if s.kind == "bigquery" {
		for i := range ddl {
			ddl[i] = strings.NewReplacer("INTEGER", "INT64", "VARCHAR(64)", "STRING", "VARCHAR(128)", "STRING", "PRIMARY KEY(gj_change,gj_phase)", "PRIMARY KEY(gj_change,gj_phase) NOT ENFORCED", "PRIMARY KEY", "PRIMARY KEY NOT ENFORCED").Replace(ddl[i])
		}
	}
	var db *sql.DB
	switch {
	case s.kind == "clickhouse":
		db = open("clickhouse", "clickhouse://"+loadSetting(t, "GJ_REVISION_CLICKHOUSE_ADDR"))
		exec(db, "CREATE DATABASE "+schema)
		t.Cleanup(func() {
			if _, err := db.Exec("DROP DATABASE " + schema); err != nil {
				t.Error(err)
			}
		})
		s.pools = pools(func() *sql.DB { return sql.OpenDB(clickhousedriver.NewConnector(db, schema)) })
		for i := range tables {
			tables[i] = schema + "." + tables[i]
		}
	case adapter != nil:
		path := filepath.Join(t.TempDir(), "seed.sql")
		if err := os.WriteFile(path, []byte(strings.Join(ddl[:3], ";\n")+";"), 0600); err != nil {
			t.Fatal(err)
		}
		ddl = ddl[3:]
		connector := hostedemu.NewConnector(hostedemu.Config{SeedPath: path, Backend: hostedemu.BackendDuckDB, Fallback: hostedemu.FallbackStrict}, adapter)
		s.pools = pools(func() *sql.DB { return sql.OpenDB(connector) })
		db = s.pools[0]
	default:
		driver := s.kind
		var dsn string
		if s.kind == "sqlite" {
			driver = "sqlite3"
			dsn = filepath.Join(t.TempDir(), "stress.db") + "?_busy_timeout=15000&_journal_mode=WAL"
		} else {
			dsn = loadSetting(t, "GJ_STRESS_"+strings.ToUpper(s.kind))
		}
		switch s.kind {
		case "mariadb":
			driver = "mysql"
		case "mssql":
			driver = "sqlserver"
		}
		db = open(driver, dsn)
		s.pools = [2]*sql.DB{db, open(driver, dsn)}
	}
	for i, q := range ddl {
		exec(db, q)
		if adapter == nil && s.kind != "clickhouse" {
			table := history
			if i < len(tables) {
				table = tables[i]
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			})
		}
	}
	if s.kind != "clickhouse" {
		receipt, err := core.MutationReceiptDDL(s.kind)
		if err != nil {
			t.Fatal(err)
		}
		exec(db, receipt)
		if adapter == nil {
			t.Cleanup(func() {
				table := "_graphjin_mutation_receipts"
				if s.kind == "oracle" {
					table = `"_GRAPHJIN_MUTATION_RECEIPTS"`
				}
				if _, err := db.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			})
		}
	}
	for k, table := range tables {
		into := " INTO " + table + " (" + columns[k] + ") VALUES "
		for i := 1; i <= counts[k]; {
			var values []string
			for end := min(i+256, counts[k]+1); i < end; i++ {
				values = append(values, "("+tuples(k, i)+")")
			}
			if s.kind == "oracle" {
				exec(db, "INSERT ALL "+into+strings.Join(values, into)+" SELECT 1 FROM dual")
			} else {
				exec(db, "INSERT"+into+strings.Join(values, ","))
			}
		}
	}
	return s.pools
}
