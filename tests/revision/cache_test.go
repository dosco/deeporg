package revision_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4"
	"github.com/google/uuid"
)

func testCaches(t *testing.T) func() core.ResponseCacheProvider {
	t.Helper()
	conf := serv.CachingConfig{TTL: 120}
	if url := os.Getenv("GJ_REVISION_REDIS_URL"); url != "" {
		// Each fixture is a separate installation, including concurrent test processes.
		t.Setenv("DEEPORG_TASK_QUEUE", "revision-test-"+uuid.NewString())
		return func() core.ResponseCacheProvider {
			c, err := serv.NewRedisCache(url, conf)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
			return c
		}
	}
	c, err := serv.NewMemoryCache(conf, 128)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return func() core.ResponseCacheProvider { return c }
}

// A successful edit and its undo must each invalidate the token a reader
// cached, even when neither operation changes the visible field value.
func checkSameValueRevisions(t *testing.T, ctx context.Context, reader, writer *core.GraphJin, table, value, initial string) string {
	t.Helper()
	query := "query CachedRevision { " + table + "(id:1){val revision} }"
	edit := "mutation { " + table + "(id:1,if_revision:$r,update:$patch){val revision} }"
	undo := "mutation { " + table + "(id:1,undo:$r){val revision} }"
	token := func(res *core.Result, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var rows map[string]struct{ Val, Revision string }
		if err := json.Unmarshal(res.Data, &rows); err != nil || rows[table].Val != value || rows[table].Revision == "" {
			t.Fatalf("expected value %q and revision: %s (%v)", value, res.Data, err)
		}
		return rows[table].Revision
	}
	read := func(want string) {
		t.Helper()
		for _, hit := range []bool{false, true} {
			res, err := reader.GraphQL(ctx, query, nil, nil)
			if got := token(res, err); got != want || res.CacheHit() != hit {
				t.Fatalf("read revision %s hit=%t, want %s hit=%t", got, res.CacheHit(), want, hit)
			}
		}
	}
	args := func(seen string) json.RawMessage {
		b, err := json.Marshal(map[string]any{"r": seen, "patch": map[string]string{"val": value}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	read(initial)
	edited := token(writer.GraphQL(ctx, edit, args(initial), nil))
	if edited == initial {
		t.Fatal("same-value edit reused its revision")
	}
	read(edited)
	if _, err := writer.GraphQL(ctx, undo, args(initial), nil); !errors.Is(err, core.ErrRevisionConflict) {
		t.Fatalf("superseded cached revision accepted for undo: %v", err)
	}
	restored := token(writer.GraphQL(ctx, undo, args(edited), nil))
	if restored == edited || restored == initial {
		t.Fatal("undo reused a previous revision")
	}
	read(restored)
	return restored
}

func checkColdWarm(t *testing.T, ctx context.Context, g *core.GraphJin, table, want string) {
	t.Helper()
	query := "query RevisionValue { " + table + "(id:1){val} }"
	for i, hit := range []bool{false, true, false, true} {
		c := ctx
		if i == 2 {
			c = core.WithoutDataCache(ctx)
		}
		res, err := g.GraphQL(c, query, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var rows map[string]struct{ Val string }
		if err := json.Unmarshal(res.Data, &rows); err != nil || rows[table].Val != want || res.CacheHit() != hit {
			t.Fatalf("read %d: data=%s hit=%v want value=%q hit=%v: %v", i, res.Data, res.CacheHit(), want, hit, err)
		}
	}
}
