package tests_test

import (
	"database/sql"
	"flag"
	"fmt"
	"sync"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/stretchr/testify/require"
)

var useSchemaSnapshots = flag.Bool("schema-snapshots", true, "reuse discovery for tests that only use the seeded tables")

// TestMain owns one fixture per database run. Only the raw schema is
// shared across engines, never the compiler, permissions or query results.
type fixtureSchema struct {
	pool    *sql.DB
	dialect string
	mu      sync.Mutex
	files   schemaFiles
	reuses  int
}

type schemaFiles map[string][]byte

func (f schemaFiles) Exists(name string) (bool, error)   { _, ok := f[name]; return ok, nil }
func (f schemaFiles) Get(name string) ([]byte, error)    { return f[name], nil }
func (f schemaFiles) Put(name string, data []byte) error { f[name] = data; return nil }

// newFixtureGraphJin is for the shared SQL fixture only. Tests that change or
// inspect the physical schema must call core.NewGraphJin directly.
func newFixtureGraphJin(conf *core.Config) (*core.GraphJin, error) {
	if sharedSchema == nil || !*useSchemaSnapshots {
		return core.NewGraphJin(conf, db)
	}
	return sharedSchema.engine(conf)
}

func (s *fixtureSchema) engine(conf *core.Config) (*core.GraphJin, error) {
	// Discovery applies the global blocklist before writing the snapshot.
	// Table settings, permissions and compiler options are applied afterwards.
	if len(conf.Blocklist) != 0 || len(conf.Sources) != 1 || conf.DBSchemaPollDuration >= 0 {
		return core.NewGraphJin(conf, s.pool)
	}
	source := conf.Sources[0]
	if source.Name != core.DefaultDBName || source.Kind != "database" || source.Type != s.dialect {
		return core.NewGraphJin(conf, s.pool)
	}

	// Only serialize the first discovery. Core writes the raw schema before
	// applying this engine's config and decodes a new copy for each reader.
	s.mu.Lock()
	if s.files == nil {
		defer s.mu.Unlock()
		files := schemaFiles{}
		engine, err := core.NewGraphJin(conf, s.pool, core.OptionSetSchemaCache(files))
		if err != nil {
			return nil, err
		}
		key := core.RuntimeSchemaSnapshotPath(source.Name)
		if len(files[key]) == 0 {
			engine.Close()
			return nil, fmt.Errorf("missing %s fixture schema snapshot", s.dialect)
		}
		// Keep the snapshot separate from any future writes by the first engine.
		s.files = schemaFiles{key: files[key]}
		return engine, nil
	}
	s.reuses++
	s.mu.Unlock()
	return core.NewGraphJin(conf, s.pool, core.OptionSetSchemaCache(s.files),
		core.OptionSetRuntimeSchemaCacheFirst(true), core.OptionSetRuntimeSchemaCacheRequired(true))
}

// Deliberately change a private SQLite database after discovery. A reader
// must see new rows, but only live discovery should see a new table.
func TestFixtureSchemaReuse(t *testing.T) {
	t.Parallel()
	pool, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	_, err = pool.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY); INSERT INTO items VALUES (1)")
	require.NoError(t, err)
	fixture := fixtureSchema{pool: pool, dialect: "sqlite"}
	config := func() *core.Config {
		return &core.Config{DBSchemaPollDuration: -1, Sources: []core.SourceConfig{{
			Name: core.DefaultDBName, Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"},
		}}}
	}
	first, err := fixture.engine(config())
	require.NoError(t, err)
	first.Close()
	_, err = pool.Exec("INSERT INTO items VALUES (2); CREATE TABLE later (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)

	for _, limit := range []int{1, 2} {
		conf := config()
		conf.DefaultLimit = limit
		reader, err := fixture.engine(conf)
		require.NoError(t, err)
		defer reader.Close()
		require.Len(t, reader.GetTables(), 1)
		result, err := reader.GraphQL(t.Context(), `query { items(order_by: {id: desc}) { id } }`, nil, nil)
		require.NoError(t, err)
		if limit == 1 {
			require.JSONEq(t, `{"items":[{"id":2}]}`, string(result.Data))
		} else {
			require.JSONEq(t, `{"items":[{"id":2},{"id":1}]}`, string(result.Data))
		}
	}

	// A different discovery filter must neither use nor replace the snapshot.
	filtered := config()
	filtered.Blocklist = []string{"unused"}
	live, err := fixture.engine(filtered)
	require.NoError(t, err)
	defer live.Close()
	require.Len(t, live.GetTables(), 2)
	require.Equal(t, 2, fixture.reuses)
	again, err := fixture.engine(config())
	require.NoError(t, err)
	defer again.Close()
	require.Len(t, again.GetTables(), 1)

	next := fixtureSchema{pool: pool, dialect: "sqlite"}
	fresh, err := next.engine(config())
	require.NoError(t, err)
	defer fresh.Close()
	require.Len(t, fresh.GetTables(), 2)

	// A broken snapshot must fail instead of silently rediscovering the schema.
	fixture.files[core.RuntimeSchemaSnapshotPath(core.DefaultDBName)] = []byte("invalid")
	_, err = fixture.engine(config())
	require.ErrorContains(t, err, "required runtime schema cache")
}

// BenchmarkFixtureSchema measures engine setup against the same running
// database. The snapshot case excludes the one-time live discovery.
func BenchmarkFixtureSchema(b *testing.B) {
	if sharedSchema == nil {
		b.Skip("select a SQL fixture that supports schema snapshots")
	}
	conf := newConfig(&core.Config{})
	b.Run("live", func(b *testing.B) {
		for b.Loop() {
			engine, err := core.NewGraphJin(conf, db)
			if err != nil {
				b.Fatal(err)
			}
			engine.Close()
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		fixture := fixtureSchema{pool: db, dialect: dbType}
		first, err := fixture.engine(conf)
		if err != nil {
			b.Fatal(err)
		}
		first.Close()
		for b.Loop() {
			engine, err := fixture.engine(conf)
			if err != nil {
				b.Fatal(err)
			}
			engine.Close()
		}
	})
}
