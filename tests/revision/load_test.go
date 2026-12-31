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
	"time"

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
				var actions []core.Action
				var machines []core.StateMachine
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
					nodes := core.Table{Name: s.nodes, Source: s.kind, Temporal: &core.TemporalPolicy{From: "valid_from", To: "valid_to"}}
					if hasComputed(s.kind) {
						nodes.Computed = map[string]string{"next_id": "{add:[id,1]}"}
					}
					cfg.Tables = append(cfg.Tables, links, nodes, core.Table{Name: s.edits, Source: s.kind, Revision: &core.RevisionPolicy{Column: "revision", HistoryColumns: []string{"val"}}})
					action, err := gql.Action("edit"+s.kind, gql.From(s.edits).Database(s.kind).
						ByID(gql.Param("id")).IfRevision(gql.Param("seen")).
						Update(gql.Values{"val": "action"}).Returning("id", "revision"), "id", "seen")
					if err != nil {
						t.Fatal(err)
					}
					actions = append(actions, action)
					machines = append(machines, core.StateMachine{Source: s.kind, Table: s.nodes, Column: "state", Initial: "new",
						Transitions: []core.StateTransition{{Name: "finish" + s.kind, From: "new", To: "done"}}})
					if hasActionChecks(s.kind) {
						change := gql.From(s.edits).Database(s.kind).ByID(gql.Param("id")).
							IfRevision(gql.Param("seen")).Update(gql.Values{"val": "checked"}).Returning("id", "revision")
						check, err := gql.ActionCheck(gql.From(s.edits).Database(s.kind).As("verified").Select("id").
							Where(gql.Eq("id", gql.Param("id")), gql.Eq("val", gql.Param("expected"))).Limit(1), "verified", true, false)
						if err != nil {
							t.Fatal(err)
						}
						checked, err := gql.Action("check"+s.kind, gql.ChangeSet(change), "id", "seen", "expected")
						if err != nil {
							t.Fatal(err)
						}
						checked.Checks = []core.MutationCheck{check}
						actions = append(actions, checked)
					}
				}
				for left, a := range sources {
					for _, b := range sources[left+1:] {
						if !hasActionChecks(a.kind) || !hasActionChecks(b.kind) {
							continue
						}
						action, err := stressCompensationAction(a, b, keys)
						if err != nil {
							t.Fatal(err)
						}
						actions = append(actions, action)
					}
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
				engines[i], err = core.NewGraphJin(&cfg, sources[0].pools[i], core.OptionSetDatabases(pools), core.OptionSetDBSchemaWatcherDisabled(true), core.OptionSetResponseCache(cache), core.OptionSetActions(actions...), core.OptionSetStateMachines(machines...))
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
	// A stale second root must roll back the first root without invalidating
	// the warm response or advancing its audit token.
	readRevision := func(id int) record {
		t.Helper()
		got, err := decode(plans[1].Run(ctx, gql.Vars{"id": id}))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	generation.Lock()
	before := readRevision(1)
	right := readRevision(2)
	readRevision(1)
	leftOp := row.As("leftEdit").ByID(1).IfRevision(before.Revision).Update(gql.Values{"val": "atomic"})
	rightOp := row.As("rightEdit").ByID(2).IfRevision(right.Revision).Update(gql.Values{"val": "atomic"})
	stale := row.As("rightEdit").ByID(2).IfRevision("stale").Update(gql.Values{"val": "rejected"})
	_, err := gql.ChangeSet(leftOp, stale).Run(ctx, engines[0])
	rollbackHit, rollbackReadErr := read(1, 1, before)
	generation.Unlock()
	if s.kind == "cassandra" || s.kind == "clickhouse" {
		if !errors.Is(err, core.ErrAtomicChangeSetUnavailable) {
			t.Fatalf("expected unsupported atomic change set: %v", err)
		}
	} else {
		if !errors.Is(err, core.ErrRevisionConflict) {
			t.Fatalf("expected change set rollback: %v", err)
		}
		if rollbackReadErr != nil || !rollbackHit {
			t.Fatalf("rollback disturbed the warm cache: hit=%t %v", rollbackHit, rollbackReadErr)
		}
		generation.Lock()
		_, err := gql.ChangeSet(leftOp, rightOp).Run(ctx, engines[0])
		generation.Unlock()
		if err != nil {
			t.Fatalf("atomic change set: %v", err)
		}
		for _, old := range []record{before, right} {
			got := readRevision(old.ID)
			if got.Val != "atomic" || got.Revision == old.Revision {
				t.Fatalf("cached row after change set: %+v", got)
			}
		}
	}

	final := readRevision(1)
	contract, err := row.ByID(1).Contract().Run(ctx, engines[1])
	if err != nil || contract.Extensions == nil || contract.Extensions.Contract == nil ||
		!contract.Extensions.Contract.RevisionRequired || !contract.Extensions.Contract.Undo {
		t.Fatalf("revision contract: %+v %v", contract, err)
	}
	preview := row.ByID(1).IfRevision(final.Revision).Update(gql.Values{"val": "explain"})
	plan, err := preview.Explain(ctx, engines[0])
	if err != nil || len(plan.Roots) != 1 || !plan.Roots[0].Revision {
		t.Fatalf("revision plan: %+v %v", plan, err)
	}
	liveCtx, cancelLive := context.WithTimeout(ctx, 15*time.Second)
	defer cancelLive()
	view, err := row.Where(gql.Eq("id", 1)).Limit(1).Live(liveCtx, engines[0], map[string]string{s.edits: "id"}, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-view; first.Err != nil || !first.Changes.Reset || len(first.Changes.Roots[s.edits].Upserted) != 1 {
		t.Fatalf("initial live view %+v", first)
	}
	generation.Lock()
	_, err = gql.Call(ctx, engines[0], "edit"+s.kind, gql.Vars{"id": 1, "seen": final.Revision})
	generation.Unlock()
	if err != nil {
		t.Fatalf("named action: %v", err)
	}
	select {
	case next := <-view:
		if next.Err != nil || next.Changes.Reset ||
			len(next.Changes.Roots[s.edits].Upserted) != 1 ||
			!jsonFieldMatches(next.Changes.Roots[s.edits].Upserted[0], "val", "action") {
			t.Fatalf("action did not refresh live query: %+v", next)
		}
	case <-liveCtx.Done():
		t.Fatal("action did not notify live query")
	}

	temporal := gql.From(s.nodes).ByID(1).Select("id").AsOf(10)
	if hasComputed(s.kind) {
		temporal = temporal.Select("next_id")
	}
	result, err := temporal.Run(ctx, engines[1])
	if s.kind == "cassandra" {
		if err == nil || !strings.Contains(err.Error(), "validity intervals") {
			t.Fatalf("expected explicit temporal limit: %v", err)
		}
	} else {
		var obj map[string]json.RawMessage
		if err != nil || json.Unmarshal(result.Data, &obj) != nil || !jsonFieldMatches(obj[s.nodes], "id", 1.0) {
			t.Fatalf("temporal point read: %+v %v", result, err)
		}
		if hasComputed(s.kind) && !jsonFieldMatches(obj[s.nodes], "next_id", 2.0) {
			t.Fatalf("computed result: %s", result.Data)
		}
		if hasComputed(s.kind) {
			for _, threshold := range []int{2, 3} {
				filtered := gql.From(s.nodes).ByID(1).Select("id").Where(gql.Gte("next_id", gql.Bind(threshold)))
				got, err := filtered.Run(ctx, engines[1])
				if err != nil || json.Unmarshal(got.Data, &obj) != nil ||
					(threshold == 2) != jsonFieldMatches(obj[s.nodes], "id", 1.0) {
					t.Fatalf("%s computed filter for %d: %+v %v", s.kind, threshold, got, err)
				}
			}
		}
		// The upper bound is exclusive. A plan that silently drops as_of
		// would also return the expected row in the positive case above.
		expired, err := gql.From(s.nodes).Where(gql.Eq("id", 1)).Select("id").AsOf(100).Run(ctx, engines[1])
		var lists map[string][]json.RawMessage
		if err != nil || json.Unmarshal(expired.Data, &lists) != nil {
			t.Fatalf("expired interval read: %+v %v", expired, err)
		}
		// ClickHouse serializes an empty root list as null. In every case
		// require the actual root and reject even one matching row.
		if rows, present := lists[s.nodes]; !present || len(rows) != 0 || rows == nil && s.kind != "clickhouse" {
			t.Fatalf("unexpected expired interval result: %s", expired.Data)
		}
	}

	// State guards and postconditions are exercised after the cache timing
	// assertions so their writes do not disturb another workload.
	generation.Lock()
	defer generation.Unlock()
	if hasActionChecks(s.kind) {
		start := readRevision(2)
		args := gql.Vars{"id": 2, "seen": start.Revision, "expected": "unmet"}
		if _, err := gql.Call(ctx, engines[0], "check"+s.kind, args); !errors.Is(err, core.ErrMatchCount) {
			t.Fatalf("failed postcondition: %v", err)
		}
		if got := readRevision(2); got != start {
			t.Fatalf("failed postcondition changed state: %+v", got)
		}
		args["expected"] = "checked"
		if _, err := gql.Call(ctx, engines[0], "check"+s.kind, args); err != nil {
			t.Fatalf("passed postcondition: %v", err)
		}
	}
	if _, err := gql.From(s.nodes).ByID(1).Update(gql.Values{"state": "done"}).Returning("id").Run(ctx, engines[0]); err == nil {
		t.Fatal("ordinary mutation bypassed the state machine")
	}
	transition := func() error {
		_, err := gql.Call(ctx, engines[0], "finish"+s.kind, gql.Vars{"id": 1})
		return err
	}
	if err := transition(); s.kind == "clickhouse" {
		if err == nil || !strings.Contains(err.Error(), "cannot enforce") {
			t.Fatalf("unsupported transition: %v", err)
		}
	} else {
		if err != nil {
			t.Fatalf("state transition: %v", err)
		}
		if err := transition(); !errors.Is(err, core.ErrMatchCount) {
			t.Fatalf("repeated transition: %v", err)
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
	explained, err := engines[0].GraphQL(ctx, strings.Replace(query, "query Linked", "query Linked @explain", 1), nil, nil)
	if err != nil || explained.Extensions == nil || explained.Extensions.Plan == nil ||
		!explained.Extensions.Plan.CrossSource || len(explained.Extensions.Plan.Sources) != 2 || len(explained.Data) != 0 {
		t.Fatalf("cross-source plan: %+v %v", explained, err)
	}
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
	atomic := strings.Replace(write, "mutation Apply", "mutation Apply @atomic", 1)
	vars := json.RawMessage(`{"left":{"val":"left"},"right":{"val":"right"}}`)
	if _, err := engines[1].GraphQL(ctx, atomic, vars, nil); err == nil || !strings.Contains(err.Error(), "can only cover one database") {
		t.Fatalf("atomic cross-source write: %v", err)
	}
	read(nil, false, false)

	liveDoc := fmt.Sprintf(`query LivePair {
		forward:%s(where:{id:{eq:1}}) {id child:%s{id val}}
		reverse:%s(where:{id:{eq:1}}) {id child:%s{id val}}
	}`, a.links, b.nodes, b.links, a.nodes)
	liveCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	live, err := engines[1].LiveQuery(liveCtx, liveDoc, nil, map[string]string{"forward": "id", "reverse": "id"}, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-live; first.Err != nil || !first.Changes.Reset {
		t.Fatalf("cross-source live snapshot: %+v", first)
	}

	generation.Lock()
	res, err := engines[1].GraphQL(ctx, write, vars, nil)
	generation.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	outcomes(res, core.SourceWriteApplied)
	seen := make(map[string]bool)
	for len(seen) != 2 {
		select {
		case update, open := <-live:
			if !open || update.Err != nil || update.Changes.Reset {
				t.Fatalf("cross-source live update: %+v", update)
			}
			for root, delta := range update.Changes.Roots {
				for _, item := range delta.Upserted {
					var parent struct{ Child []struct{ Val string } }
					if json.Unmarshal(item, &parent) != nil || len(parent.Child) != 1 {
						t.Fatalf("unexpected live row: %s", item)
					}
					if parent.Child[0].Val == map[string]string{"forward": "right", "reverse": "left"}[root] {
						seen[root] = true
					}
				}
			}
		case <-liveCtx.Done():
			t.Fatalf("cross-source live changes only arrived from %v", seen)
		}
	}
	cancel()

	// A worker must neither serve stale data nor repopulate the shared cache.
	read(nil, false, true)
	read(fresh, false, true)
	checkCache(true)
	budgeted := gql.Roots(
		gql.From(a.nodes).Database(a.kind).As("left").ByID(b.index*keys+2).Select("id"),
		gql.From(b.nodes).Database(b.kind).As("right").ByID(a.index*keys+2).Select("id"),
	).Fresh()
	if _, err := budgeted.BudgetWithDatabaseCalls(0, 0, 1).Run(ctx, engines[0]); !errors.Is(err, core.ErrDatabaseCallBudgetExceeded) {
		t.Fatalf("one-call budget accepted two sources: %v", err)
	}
	if res, err := budgeted.BudgetWithDatabaseCalls(0, 0, 2).Run(ctx, engines[1]); err != nil || len(res.Data) == 0 {
		t.Fatalf("two-call budget rejected two sources: %+v %v", res, err)
	}
	stressRecovery(t, ctx, engines, generation, a, b, keys)
	if hasActionChecks(a.kind) && hasActionChecks(b.kind) {
		stressCompensation(t, ctx, engines, generation, a, b, keys)
	}
}

func stressCompensationAction(a, b loadSource, keys int) (core.Action, error) {
	left := gql.From(a.nodes).Database(a.kind).ByID(b.index*keys + 2)
	right := gql.From(b.nodes).Database(b.kind).ByID(a.index*keys + 2)
	forward := gql.Roots(
		left.As("reserve").Require(gql.Eq("val", "recovered")).Update(gql.Values{"val": "reserved"}).Returning("id"),
		right.As("complete").Require(gql.Eq("val", "impossible")).Update(gql.Values{"val": "completed"}).Returning("id"),
	).Recoverable(a.kind, gql.Param("key"))
	return gql.CompensatingAction("compensate"+a.kind+b.kind, forward, map[string]gql.Query{
		"reserve":  left.Require(gql.Eq("val", "reserved")).Update(gql.Values{"val": "recovered"}).Returning("id"),
		"complete": right.Require(gql.Eq("val", "completed")).Update(gql.Values{"val": "recovered"}).Returning("id"),
	}, "key")
}

func stressCompensation(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, generation *sync.RWMutex, a, b loadSource, keys int) {
	t.Helper()
	generation.Lock()
	defer generation.Unlock()
	for i, engine := range engines {
		res, err := gql.Call(ctx, engine, "compensate"+a.kind+b.kind, gql.Vars{"key": "compensation:" + a.kind + ":" + b.kind})
		if !errors.Is(err, core.ErrMatchCount) || res.Extensions == nil || len(res.Extensions.ChangeSetWrites) != 2 ||
			res.Extensions.ChangeSetWrites[0].Compensation != core.SourceWriteApplied || res.Extensions.ChangeSetWrites[0].CompensationReplay != (i == 1) {
			t.Fatalf("compensation replay=%t: %+v %v", i == 1, res, err)
		}
	}
	left := gql.From(a.nodes).Database(a.kind).ByID(b.index*keys + 2).Select("val").Fresh()
	res, err := left.Run(ctx, engines[1])
	var data map[string]json.RawMessage
	if err != nil || json.Unmarshal(res.Data, &data) != nil || !jsonFieldMatches(data[a.nodes], "val", "recovered") {
		t.Fatalf("compensated row: %+v %v", res, err)
	}
}

func stressRecovery(t *testing.T, ctx context.Context, engines [2]*core.GraphJin, generation *sync.RWMutex, a, b loadSource, keys int) {
	t.Helper()
	left := gql.From(a.nodes).Database(a.kind).As("left").ByID(b.index*keys+2).
		RequireOne().Update(gql.Values{"val": "recovered"}).Returning("id", "val")
	rightRow := gql.From(b.nodes).Database(b.kind).As("right").ByID(a.index*keys + 2)
	right := rightRow.Require(gql.Eq("val", "ready")).
		Update(gql.Values{"val": "recovered"}).Returning("id", "val")
	op := gql.Roots(left, right).Recoverable(a.kind, "matrix:"+a.kind+":"+b.kind)
	generation.Lock()
	defer generation.Unlock()
	run := func(e *core.GraphJin) (*core.Result, error) { return op.Run(ctx, e) }
	first, err := run(engines[0])
	unsupported := func(s loadSource) bool { return s.kind == "cassandra" || s.kind == "clickhouse" }
	if unsupported(a) || unsupported(b) {
		if !errors.Is(err, core.ErrIdempotencyUnavailable) {
			t.Fatalf("recovery must fail before dispatch: %v", err)
		}
		return
	}
	if !errors.Is(err, core.ErrMatchCount) || first.Extensions == nil || len(first.Extensions.ChangeSetWrites) != 2 ||
		first.Extensions.ChangeSetWrites[0].Status != core.SourceWriteApplied || first.Extensions.ChangeSetWrites[1].Status != core.SourceWriteNotRun {
		t.Fatalf("interrupted change set: %+v %v", first, err)
	}
	if _, err := rightRow.Update(gql.Values{"val": "ready"}).Returning("id").Run(ctx, engines[1]); err != nil {
		t.Fatal(err)
	}
	resumed, err := run(engines[1])
	if err != nil || resumed.Extensions == nil || len(resumed.Extensions.ChangeSetWrites) != 2 ||
		!resumed.Extensions.ChangeSetWrites[0].Replay || resumed.Extensions.ChangeSetWrites[1].Replay ||
		resumed.Extensions.ChangeSetWrites[1].Status != core.SourceWriteApplied {
		t.Fatalf("resume change set: %+v %v", resumed, err)
	}
	replay, err := run(engines[0])
	if err != nil || replay.Extensions == nil || len(replay.Extensions.ChangeSetWrites) != 2 ||
		!replay.Extensions.ChangeSetWrites[0].Replay || !replay.Extensions.ChangeSetWrites[1].Replay ||
		string(replay.Data) != "{}" {
		t.Fatalf("completed replay: %+v %v", replay, err)
	}
	other := rightRow.Require(gql.Eq("val", "ready")).
		Update(gql.Values{"val": "changed"}).Returning("id", "val")
	conflict := gql.Roots(left, other).Recoverable(a.kind, "matrix:"+a.kind+":"+b.kind)
	if _, err := conflict.Run(ctx, engines[1]); !errors.Is(err, core.ErrIdempotencyConflict) {
		t.Fatalf("changed inputs reused a recovery key: %v", err)
	}
}

func jsonFieldMatches(raw json.RawMessage, field string, want any) bool {
	var obj map[string]any
	return json.Unmarshal(raw, &obj) == nil && obj[field] == want
}

func hasComputed(kind string) bool {
	return kind != "cassandra" && kind != "mongodb" && kind != "clickhouse"
}

func hasActionChecks(kind string) bool {
	switch kind {
	case "sqlite", "postgres", "mysql", "mariadb", "mssql", "oracle":
		return true
	default:
		return false
	}
}
