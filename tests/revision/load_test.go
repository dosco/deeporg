package revision_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4"
	"github.com/google/uuid"
)

const mutationDrivers = "sqlite,postgres,mysql,mariadb,mssql,oracle,mongodb,cassandra,clickhouse,bigquery,redshift,snowflake"

func TestMutationDriverLoad(t *testing.T) {
	if os.Getenv("GJ_DATA_STRESS") != "1" {
		t.Skip("scripts/test-data-stress.sh provisions the disposable sources")
	}
	drivers := mutationDrivers
	if list := os.Getenv("GJ_STRESS_DBS"); list != "" {
		drivers = list
	}
	var sources []loadSource
	seen := make(map[string]bool)
	for i, kind := range strings.Split(drivers, ",") {
		if kind == "" || !strings.Contains(","+mutationDrivers+",", ","+kind+",") {
			t.Fatalf("unknown mutation source %q", kind)
		}
		if seen[kind] {
			t.Fatalf("duplicate driver %s", kind)
		}
		seen[kind] = true
		sources = append(sources, loadSource{kind: kind, index: i, links: "links" + kind, nodes: "nodes" + kind, edits: "edits" + kind})
	}
	if len(sources) < 2 {
		t.Fatal("choose at least two drivers")
	}
	rows, keys, hot, reads := 1024, 8, 16, 4096
	if os.Getenv("GJ_STRESS_QUICK") == "1" {
		rows, keys, hot, reads = 32, 2, 2, 64
	}

	ctx := context.WithValue(t.Context(), core.UserIDKey, int64(42))
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "stress"})
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			t.Setenv("DEEPORG_TASK_QUEUE", "load-"+uuid.NewString())
			for _, s := range sources {
				sources[s.index].pools = s.fixture(t, sources, rows, keys, hot)
				for _, pool := range sources[s.index].pools {
					pool.SetMaxOpenConns(8)
					pool.SetMaxIdleConns(8)
				}
			}
			var engines [2]*core.GraphJin
			var memory *serv.MemoryCache
			for i := range engines {
				cfg := core.Config{CacheTrackingEnabled: true}
				pools := map[string]*sql.DB{}
				for _, s := range sources {
					pools[s.kind] = s.pools[i]
					cfg.Sources = append(cfg.Sources, core.SourceConfig{Name: s.kind, Kind: "database", Type: s.kind, Default: s.index == 0, Access: core.SourceAccessConfig{Read: "authenticated", Write: "authenticated", Delete: "authenticated"}})
					links := core.Table{Name: s.links, Source: s.kind}
					if s.kind == "cassandra" {
						links.Cassandra = &core.CassandraConfig{AllowFiltering: true}
					}
					for _, target := range sources {
						if s.kind != target.kind {
							links.Columns = append(links.Columns, core.Column{Name: "to" + target.kind, ForeignKey: target.kind + ":" + target.nodes + ".id"})
						}
					}
					cfg.Tables = append(cfg.Tables, links, core.Table{Name: s.edits, Source: s.kind, Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"val"}}})
				}
				conf := serv.CachingConfig{TTL: 900}
				var cache serv.ResponseCache
				var err error
				if backend == "redis" {
					cache, err = serv.NewRedisCache(loadSetting(t, "GJ_REVISION_REDIS_URL"), conf)
				} else {
					if i == 0 {
						memory, err = serv.NewMemoryCache(conf, 4096)
					}
					cache = memory
				}
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 || backend == "redis" {
					t.Cleanup(func() { cache.Close() })
				}
				engines[i], err = core.NewGraphJin(&cfg, sources[0].pools[i], core.OptionSetDatabases(pools), core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(cache))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(engines[i].Close)
			}
			// Only disjoint cases run together. A table-level invalidation by a
			// second pair would invalidate the very warm hit being asserted.
			locks := make([]sync.Mutex, len(sources))
			// Redis rejects in-flight fills across a generation change, even
			// for unrelated tables. Keep only the exact hit checks quiescent.
			var generation sync.RWMutex
			for _, s := range sources {
				t.Run(s.kind, func(t *testing.T) {
					t.Parallel()
					locks[s.index].Lock()
					defer locks[s.index].Unlock()
					stressEdits(t, ctx, engines, &generation, s, hot, reads)
				})
			}
			for gap := 1; gap < len(sources); gap++ {
				for i, a := range sources[:len(sources)-gap] {
					b := sources[i+gap]
					t.Run(a.kind+"_"+b.kind, func(t *testing.T) {
						t.Parallel()
						locks[a.index].Lock()
						defer locks[a.index].Unlock()
						locks[b.index].Lock()
						defer locks[b.index].Unlock()
						stressPair(t, ctx, engines, &generation, a, b, rows, keys)
					})
				}
			}
		})
	}
}

// Use the same CAS, cache and audit checks on every driver. Group contenders
// by key and start them together. Each engine has its own connection pool.
func stressEdits(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, generation *sync.RWMutex, s loadSource, hot, reads int) {
	type record struct {
		ID            int
		Val, Revision string
	}
	decode := func(res *core.Result, err error) (record, error) {
		if err != nil {
			return record{}, err
		}
		var obj map[string]record
		if err := json.Unmarshal(res.Data, &obj); err != nil {
			return record{}, err
		}
		r := obj[s.edits]
		if r.Revision == "" {
			return r, fmt.Errorf("missing revision: %s", res.Data)
		}
		return r, nil
	}
	row := gql.From(s.edits).Select("id", "val", "revision")
	var plans [2]*gql.Prepared
	for i, g := range engines {
		p, err := row.ByID(gql.Param("id")).Named("Contested").Prepare(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		plans[i] = p
	}
	read := func(i int, id int, want record) (bool, error) {
		res, err := plans[i].Run(ctx, gql.Vars{"id": id})
		got, err := decode(res, err)
		if err != nil || got != want {
			return false, fmt.Errorf("read %+v, want %+v: %v", got, want, err)
		}
		return res.CacheHit(), nil
	}
	const contenders = 4
	winners := make([]record, hot)
	for i := range winners {
		id := i + 1
		start := record{id, "start", fmt.Sprintf("rev%d", id)}
		func() {
			generation.RLock()
			defer generation.RUnlock()
			for engine := range engines {
				if hit, err := read(engine, id, start); err != nil || hit != (engine == 1) {
					t.Fatalf("warm hit=%t: %v", hit, err)
				}
			}
		}()
		type attempt struct {
			result record
			err    error
		}
		var results, overlap [contenders]attempt
		var acknowledged atomic.Bool
		var afterCommit [contenders]bool
		var group sync.WaitGroup
		begin := make(chan struct{})
		for client := range results {
			group.Go(func() {
				<-begin
				patch := gql.Values{"val": fmt.Sprintf("writer%d", client)}
				results[client].result, results[client].err = decode(row.ByID(id).IfRevision(start.Revision).Update(patch).Run(ctx, engines[client%2]))
				if results[client].err == nil {
					acknowledged.Store(true)
				}
			})
			group.Go(func() {
				<-begin
				afterCommit[client] = acknowledged.Load()
				overlap[client].result, overlap[client].err = decode(plans[client%2].Run(ctx, gql.Vars{"id": id}))
			})
		}
		generation.Lock()
		close(begin)
		group.Wait()
		generation.Unlock()
		wins := 0
		for j, a := range results {
			if errors.Is(a.err, core.ErrRevisionConflict) {
				continue
			}
			if a.err != nil || a.result.ID != id || a.result.Revision == start.Revision || a.result.Val != fmt.Sprintf("writer%d", j) {
				t.Fatalf("write %d/%d: %+v %v", id, j, a.result, a.err)
			}
			wins++
			winners[i] = a.result
		}
		if wins != 1 {
			t.Fatalf("row %d: %d winners", id, wins)
		}
		for j, a := range overlap {
			if a.err != nil || (a.result != winners[i] && (afterCommit[j] || a.result != start)) {
				t.Fatalf("reader %d/%d saw %+v, winner %+v, after commit %t: %v", id, j, a.result, winners[i], afterCommit[j], a.err)
			}
		}
		if _, err := read(1, id, winners[i]); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise both prepared plans concurrently after the conflicts settle.
	var group sync.WaitGroup
	const clients = 16
	var hits atomic.Int64
	var failures [clients]error
	for client := range failures {
		group.Go(func() {
			for i := client; i < reads; i += clients {
				r := winners[i%hot]
				hit, err := read((client+i/hot)%2, r.ID, r)
				if err != nil {
					failures[client] = err
					return
				}
				if hit {
					hits.Add(1)
				}
			}
		})
	}
	group.Wait()
	for _, err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if hits.Load() < int64(reads)/2 {
		t.Fatalf("only %d/%d hits", hits.Load(), reads)
	}
	for _, winner := range winners {
		point := row.ByID(winner.ID)
		history, err := point.History(winner.Revision).Run(ctx, engines[1])
		if err != nil || history.CacheHit() || history.Extensions == nil || history.Extensions.History == nil {
			t.Fatalf("history: %v", err)
		}
		h := history.Extensions.History
		var before, after record
		if json.Unmarshal(h.Before, &before) != nil || json.Unmarshal(h.After, &after) != nil || before.Val != "start" || after.Val != winner.Val || h.Previous != fmt.Sprintf("rev%d", winner.ID) {
			t.Fatalf("bad history %+v", h)
		}
		undo := point.Undo(winner.Revision)
		generation.Lock()
		restored, err := decode(undo.Run(ctx, engines[0]))
		generation.Unlock()
		if err != nil || restored.ID != winner.ID || restored.Val != "start" || restored.Revision == winner.Revision || restored.Revision == h.Previous {
			t.Fatalf("undo %+v: %v", restored, err)
		}
		if _, err := undo.Run(ctx, engines[1]); !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("stale undo: %v", err)
		}
		for i := range engines {
			if _, err := read(i, winner.ID, restored); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("%d writes, %d winners, %d/%d hits, %d stale undos rejected", hot*contenders, hot, hits.Load(), reads, hot)
}

func stressPair(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, generation *sync.RWMutex, a, b loadSource, rows, keys int) {
	// Both sides are parents and children in a single operation.
	query := fmt.Sprintf(`query Linked {
  forward:%s(limit:%d){id child:%s{id label:val}}
  reverse:%s(limit:%d){id child:%s{id label:val}}
 }`, a.links, rows, b.nodes, b.links, rows, a.nodes)
	plan, err := gql.Prepare(ctx, engines[0], query)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := gql.Prepare(ctx, engines[0], strings.Replace(query, "query Linked", "query Linked @fresh", 1))
	if err != nil {
		t.Fatal(err)
	}
	agent, err := gjagent.NewCoreRuntime(engines[1], gjagent.Config{})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID    int
		Child []struct {
			ID    int
			Label string
		}
	}
	// A nil plan sends the same query through the dynamic worker.
	read := func(prepared *gql.Prepared, warm, changed bool) {
		t.Helper()
		var audit core.ExecutionAudit
		c := core.WithExecutionAudit(ctx, func(_ context.Context, r core.ExecutionAudit) { audit = r })
		var data struct{ Forward, Reverse []row }
		if prepared == nil {
			out, err := agent.ExecuteGraphQL(c, map[string]any{"query": query})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &struct {
				Data *struct{ Forward, Reverse []row }
			}{&data}); err != nil {
				t.Fatal(err)
			}
		} else {
			res, err := prepared.Run(c)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(res.Data, &data); err != nil {
				t.Fatal(err)
			}
			if res.Hash != sha256.Sum256(res.Data) || res.CacheHit() != warm {
				t.Fatalf("hit=%t want=%t or wrong hash, audit %+v", res.CacheHit(), warm, audit.Fragments)
			}
		}
		for i, list := range [][]row{data.Forward, data.Reverse} {
			parent := []loadSource{a, b}[i]
			if len(list) != rows {
				t.Fatalf("%s returned %d/%d rows", parent.kind, len(list), rows)
			}
			seen := make([]bool, rows+1)
			for _, r := range list {
				if r.ID < 1 || r.ID > rows || seen[r.ID] {
					t.Fatalf("bad parent %d", r.ID)
				}
				seen[r.ID] = true
				key := parent.index*keys + (r.ID-1)%keys + 1
				val := fmt.Sprintf("seed%d", key)
				if changed && (r.ID-1)%keys == 0 {
					val = [2]string{"right", "left"}[i]
				}
				if len(r.Child) != 1 || r.Child[0].ID != key || r.Child[0].Label != val {
					t.Fatalf("%s parent %d got %+v, want %d %s", parent.kind, r.ID, r.Child, key, val)
				}
			}
		}
		counts, direct := map[string]int{}, map[string]int{}
		for _, f := range audit.Fragments {
			if f.Failed != 0 || prepared != plan && f.Cached != 0 || warm && f.Direct != 0 {
				t.Fatalf("wrong cache behavior %+v", f)
			}
			counts[f.Source] += f.Direct + f.Cached
			direct[f.Source] += f.Direct
		}
		if !warm && (direct[a.kind] == 0 || direct[b.kind] == 0) {
			t.Fatalf("expected cold reads on both sources, got %v", direct)
		}
		if len(counts) != 2 || counts[a.kind] != keys+1 || counts[b.kind] != keys+1 {
			t.Fatalf("expected one parent read and %d child lookups per source, got %v", keys, counts)
		}
	}
	outcomes := func(res *core.Result, want core.SourceWriteStatus) {
		t.Helper()
		if res == nil || res.Extensions == nil || len(res.Extensions.SourceWrites) != 2 {
			t.Fatalf("missing write outcomes: %+v", res)
		}
		first, last := a.kind, b.kind
		if first > last {
			first, last = last, first
		}
		for i, o := range res.Extensions.SourceWrites {
			if o.Source != [2]string{first, last}[i] || o.Status != want || o.ResponseFailed {
				t.Fatalf("unexpected outcome %+v, want %s", o, want)
			}
		}
	}
	checkCache := func(changed bool) {
		t.Helper()
		generation.RLock()
		defer generation.RUnlock()
		read(plan, false, changed)
		read(plan, true, changed)
	}
	checkCache(false)
	// An unbound variable must fail preflight on both sides. The worker
	// reads the actual stores even if a failed write missed invalidation.
	invalid := fmt.Sprintf(`mutation Reject { %s(id:%d,update:$patch){id} %s(id:$missing,update:$patch){id} }`, a.nodes, b.index*keys+1, b.nodes)
	rejected, err := engines[1].GraphQL(ctx, invalid, []byte(`{"patch":{"val":"rejected"}}`), nil)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("preflight: %v", err)
	}
	outcomes(rejected, core.SourceWriteNotRun)
	read(nil, false, false)
	write := fmt.Sprintf(`mutation Apply { %s(id:%d,update:$left){id val} %s(id:%d,update:$right){id val} }`, a.nodes, b.index*keys+1, b.nodes, a.index*keys+1)
	generation.Lock()
	res, err := engines[1].GraphQL(ctx, write, []byte(`{"left":{"val":"left"},"right":{"val":"right"}}`), nil)
	generation.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	outcomes(res, core.SourceWriteApplied)
	// A worker must neither serve stale data nor repopulate the shared cache.
	read(nil, false, true)
	read(fresh, false, true)
	checkCache(true)
}
