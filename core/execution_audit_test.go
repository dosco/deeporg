package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

const (
	auditNested = `query Study { customers: accounts { id name tier: plan { label: name } } }`
	auditFilter = `query StudyFilter { customers: accounts(where: {plan: {name: {eq: "growth"}}}) { revenue: sum_mrr_cents } }`
)

func auditFixture(t testing.TB, opts ...Option) (*GraphJin, context.Context) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE plans (id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE accounts (id INTEGER PRIMARY KEY, name TEXT, plan_id INTEGER REFERENCES plans(id), mrr_cents INTEGER);
INSERT INTO plans VALUES (1, 'growth');
INSERT INTO accounts VALUES (1, 'Meridian', 1, 480000);`); err != nil {
		t.Fatal(err)
	}
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: "public"}}}}, db, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	return gj, WithRequestAccess(context.Background(), RequestAccess{Sources: map[string]bool{"default": true}})
}

func BenchmarkExecutionAudit(b *testing.B) {
	gj, base := auditFixture(b)
	cache := newFakeStaleCache()
	cache.stale = false
	cache.staleData = []byte(`{"customers":[]}`)
	cached, _ := auditFixture(b, OptionSetResponseCache(cache))
	for _, tc := range []struct {
		name, query string
		engine      *GraphJin
	}{
		{"Simple", `query Simple { accounts { id } }`, gj},
		{"Nested", auditNested, gj},
		{"Filter", auditFilter, gj},
		{"CacheHit", auditFilter, cached},
	} {
		for _, mode := range []string{"off", "on"} {
			b.Run(tc.name+"/audit="+mode, func(b *testing.B) {
				ctx := base
				var last ExecutionAudit
				if mode == "on" {
					ctx = WithExecutionAudit(ctx, func(_ context.Context, a ExecutionAudit) { last = a })
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := tc.engine.GraphQL(ctx, tc.query, nil, nil); err != nil {
						b.Fatal(err)
					}
				}
				if mode == "on" && (len(last.Fragments) != 1 || last.Partial) {
					b.Fatalf("incomplete audit: %+v", last)
				}
				if mode == "on" && tc.engine == cached && last.Fragments[0].Cached != 1 {
					b.Fatal("cache miss")
				}
			})
		}
	}
}

func captureExecution(t *testing.T, gj *GraphJin, ctx context.Context, query string, wantErr bool) ExecutionAudit {
	t.Helper()
	var audits []ExecutionAudit
	ctx = WithExecutionAudit(ctx, func(_ context.Context, a ExecutionAudit) { audits = append(audits, a) })
	_, err := gj.GraphQL(ctx, query, nil, nil)
	if (err != nil) != wantErr || len(audits) != 1 || audits[0].Failed != wantErr {
		t.Fatalf("unexpected execution: %v %+v", err, audits)
	}
	return audits[0]
}

func TestExecutionAuditDependencies(t *testing.T) {
	gj, ctx := auditFixture(t)
	for _, tc := range []struct {
		query  string
		tables []AuditTable
	}{
		{auditNested, []AuditTable{
			{Table: "accounts", Path: []string{"customers"}, Columns: []AuditColumn{{Name: "plan_id", Via: "join"}}},
			{Table: "plans", Path: []string{"customers", "tier"}, Columns: []AuditColumn{{Name: "name", As: "label"}}}}},
		{auditFilter, []AuditTable{
			{Table: "accounts", Path: []string{"customers"}, Columns: []AuditColumn{{Name: "mrr_cents", Aggregate: "sum", As: "revenue"}}},
			{Table: "plans", Columns: []AuditColumn{{Name: "name", Via: "filter"}}}}},
		{`query Empty { a: accounts(where:{id:{eq:999}}) {name} b: accounts {id} }`, []AuditTable{
			{Table: "accounts", Path: []string{"a"}}, {Table: "accounts", Path: []string{"b"}}}},
	} {
		a := captureExecution(t, gj, ctx, tc.query, false)
		raw, _ := json.Marshal(a)
		if a.Partial || a.Operation != "query" || len(a.Fragments) != 1 || a.Fragments[0].Direct != 1 || a.Fragments[0].Source != "default" || strings.Contains(string(raw), "growth") || strings.Contains(string(raw), "Meridian") {
			t.Fatalf("bad audit %s", raw)
		}
		f := a.Fragments[0]
		if len(f.Uses) != len(tc.tables) {
			t.Fatalf("uses: %s", raw)
		}
		for _, want := range tc.tables {
			i := slices.IndexFunc(f.Uses, func(u AuditTable) bool {
				return u.Schema == "main" && u.Table == want.Table && slices.Equal(u.Path, want.Path) && u.Mode == "read"
			})
			if i < 0 {
				t.Errorf("missing %+v in %s", want, raw)
				continue
			}
			for _, col := range want.Columns {
				if !slices.Contains(f.Uses[i].Columns, col) {
					t.Errorf("missing %+v in %s", col, raw)
				}
			}
		}
	}
	denied := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{}})
	if a := captureExecution(t, gj, denied, auditNested, true); len(a.Fragments) != 0 {
		t.Fatal(a)
	}
}

func TestExecutionAuditCacheHit(t *testing.T) {
	fake := newFakeStaleCache()
	fake.staleData = []byte(`{"customers":[]}`)
	gj, ctx := auditFixture(t, OptionSetResponseCache(fake))
	a := captureExecution(t, gj, ctx, auditFilter, false)
	if len(a.Fragments) != 1 || a.Fragments[0].Direct != 0 || a.Fragments[0].Cached != 1 || len(a.Fragments[0].Uses) != 2 {
		t.Fatal(a)
	}
}

func TestExecutionAuditParallel(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	ctx := mutationContext(t)
	denied := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": true}})
	if a := captureExecution(t, e.gj, denied, crossDatabaseWrite, true); len(a.Fragments) != 0 {
		t.Fatal(a)
	}
	a := captureExecution(t, e.gj, ctx, strings.Replace(crossDatabaseWrite, "id: 2", "id: 1", 1), true)
	if len(a.Fragments) != 2 || a.Fragments[0].Source != "app" || a.Fragments[1].Source != "ledger" || a.Fragments[0].Failed != 0 || a.Fragments[1].Failed != 1 || a.Fragments[0].Uses[0].Mode != "write" {
		t.Fatalf("partial writes: %+v", a)
	}
}

func TestExecutionAuditJoin(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app", Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}}}
	})
	ctx := mutationContext(t)
	const query = `query { tickets(id: 1) { id details: notes { text: body id } } }`
	res, err := e.gj.GraphQL(ctx, query, nil, nil)
	if err != nil || !strings.Contains(string(res.Data), `"details":[{"text":"first","id":1}]`) {
		t.Fatalf("cross-source aliases: %+v, %v", res, err)
	}
	a := captureExecution(t, e.gj, ctx, `query { tickets { id details: notes { text: body } } }`, false)
	if len(a.Fragments) != 2 || a.Fragments[1].Source != "ledger" || a.Fragments[1].Direct != 2 || !slices.Equal(a.Fragments[1].Uses[0].Path, []string{"tickets", "details"}) {
		t.Fatalf("cross-source audit: %+v", a)
	}
}

func TestExecutionAuditFilterAndSelection(t *testing.T) {
	gj, ctx := auditFixture(t)
	a := captureExecution(t, gj, ctx, `query { accounts(where:{plan:{name:{eq:"growth"}}}) {id} plans {id} }`, false)
	if len(a.Fragments) != 1 || !slices.ContainsFunc(a.Fragments[0].Uses, func(u AuditTable) bool {
		return u.Table == "plans" && slices.Contains(u.Columns, AuditColumn{Name: "name", Via: "filter"})
	}) {
		t.Fatalf("lost filter when the same table is also selected: %+v", a)
	}
}

func TestExecutionAuditRoleAndVisibility(t *testing.T) {
	gj := relatedRulesEngine(t, relatedRulesDB(t), enterpriseAccounts())
	ctx := relatedRulesCaller("enterprise_team", "")
	a := captureExecution(t, gj, ctx, `query { subscriptions { seats } }`, false)
	f := a.Fragments[0]
	if !slices.ContainsFunc(f.Uses, func(u AuditTable) bool {
		return u.Table == "accounts" && slices.Contains(u.Columns, AuditColumn{Name: "plan", Via: "filter"})
	}) {
		t.Fatalf("inherited policy: %+v", a)
	}
	visible := gj.AuditVisibility(ctx)
	if !visible(f) {
		t.Fatalf("expected visible: %+v", a)
	}
	f.Uses[0].Schema = "missing"
	if visible(f) {
		t.Fatal("schema lookup silently fell back to another schema")
	}
}

func TestExecutionAuditSavedMutation(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	details := storedMutation(t, "Append", `mutation Append { notes(insert: $note) { id } }`, `{"note":{"id":0,"body":""}}`)
	var got []ExecutionAudit
	ctx := WithExecutionAudit(mutationContext(t), func(_ context.Context, a ExecutionAudit) { got = append(got, a) })
	for _, input := range []string{`{"note":{"id":2,"body":"private"}}`, `{"note":{"id":3,"body":"private"}}`} {
		if _, err := e.gj.GraphQLBySavedQuery(ctx, details, json.RawMessage(input), nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 {
		t.Fatal(got)
	}
	for _, a := range got {
		encoded, _ := json.Marshal(a)
		if strings.Contains(string(encoded), "private") || len(a.Fragments) != 1 || a.Fragments[0].Source != "ledger" || !slices.Contains(a.Fragments[0].Uses[0].Columns, AuditColumn{Name: "body", Via: "write"}) {
			t.Fatalf("saved: %s", encoded)
		}
	}
}

func TestExecutionAuditRemote(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "private.txt", []byte("private contents"))
	db := relatedRulesDB(t)
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{
		{Name: "app", Kind: "database", Type: "sqlite", Default: true},
		{Name: "avatars", Kind: "file", Backend: "local", Root: root},
	}}, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	ctx := context.Background()
	a := captureExecution(t, gj, ctx, `query { images: avatars(where:{key:{like:"private%"}}){ file: key size } }`, false)
	if len(a.Fragments) != 1 || a.Fragments[0].Source != "avatars" || !gj.AuditVisibility(ctx)(a.Fragments[0]) {
		t.Fatalf("remote: %+v", a)
	}
	raw, _ := json.Marshal(a)
	if strings.Contains(string(raw), "private") || !strings.Contains(string(raw), `"as":"file"`) {
		t.Fatalf("remote metadata: %s", raw)
	}
}

func TestExecutionAuditHiddenColumn(t *testing.T) {
	gj := relatedRulesEngine(t, relatedRulesDB(t), enterpriseAccounts(SourceAccessGrantTable{Name: "notes", Columns: []string{"id"}}))
	a := captureExecution(t, gj, relatedRulesCaller("user", ""), `query { notes { hiddenAlias: body } }`, false)
	if gj.AuditVisibility(relatedRulesCaller("enterprise_team", ""))(a.Fragments[0]) {
		t.Fatal("a column hidden from the viewer was visible in the audit")
	}
}

func TestExecutionAuditTableAlias(t *testing.T) {
	gj, err := NewGraphJin(&Config{
		Sources: []SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: "public"}}},
		Tables:  []Table{{Source: "default", Name: "customers", Table: "accounts"}},
	}, relatedRulesDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	a := captureExecution(t, gj, context.Background(), `query { customers { id } }`, false)
	if u := a.Fragments[0].Uses[0]; u.Table != "accounts" || !slices.Equal(u.Path, []string{"customers"}) {
		t.Fatalf("alias: %+v", a)
	}
}
