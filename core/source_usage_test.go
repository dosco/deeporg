package core

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSourceUsageObserver(t *testing.T) {
	cache := newFakeStaleCache()
	cache.staleData = []byte(`{"customers":[{"revenue":123}]}`)
	gj, ctx := auditFixture(t, OptionSetResponseCache(cache))
	var got []SourceUse
	observe := func(_ context.Context, uses []SourceUse) { got = append(got, uses...) }
	ctx = WithSourceUsage(ctx, observe)
	a := captureExecution(t, gj, ctx, auditFilter, false)
	if len(a.Fragments) == 0 || !slices.Equal(got, []SourceUse{{Source: "default", Cached: true}}) {
		t.Fatalf("cached aggregate and audit: %+v %+v", got, a)
	}
	got = nil
	captureExecution(t, gj, WithSourceUsage(ctx, nil), auditFilter, false)
	captureExecution(t, gj, WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{}}), auditNested, true)
	if len(got) != 0 {
		t.Fatal("probe or denial counted", got)
	}
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app", Columns: []Column{{Name: "id", ForeignKey: "ledger:notes.id"}}}}
	})
	ctx = WithSourceUsage(mutationContext(t), observe)
	if _, err := e.gj.GraphQL(ctx, `query { tickets { id details: notes { text: body } } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []SourceUse{{Source: "app"}, {Source: "ledger"}}) {
		t.Fatal("joined source", got)
	}
	got = nil
	details := storedMutation(t, "Append", `mutation Append { notes(insert: $note) { id } }`, `{"note":{"id":0,"body":""}}`)
	if _, err := e.gj.GraphQLBySavedQuery(ctx, details, []byte(`{"note":{"id":2,"body":"data"}}`), nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []SourceUse{{Source: "ledger", Write: true}}) {
		t.Fatal("saved write", got)
	}
}

func TestSourceUsageAfterCommit(t *testing.T) {
	gj, ctx := auditFixture(t)
	db, _, err := gj.DBForDatabase("default")
	if err != nil {
		t.Fatal(err)
	}
	var got []SourceUse
	ctx = WithSourceUsage(ctx, func(_ context.Context, uses []SourceUse) { got = append(got, uses...) })
	cancel := errors.New("roll back")
	for _, reject := range []bool{true, false} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = RunCacheTransaction(ctx, tx, func(c context.Context) error {
			if _, err := gj.GraphQLTx(c, tx, auditNested, nil, nil); err != nil {
				return err
			}
			if len(got) > 0 {
				t.Fatal("observed uncommitted work", got)
			}
			if reject {
				return cancel
			}
			return nil
		})
		if reject && (!errors.Is(err, cancel) || len(got) != 0) || !reject && (err != nil || !slices.Equal(got, []SourceUse{{Source: "default"}})) {
			t.Fatal(reject, err, got)
		}
	}
}

func TestSourceUsageRemoteAndSubscription(t *testing.T) {
	root := t.TempDir()
	mkfile(t, root, "private.txt", []byte("private contents"))
	gj, err := NewGraphJin(&Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Default: true}, {Name: "avatars", Kind: "file", Backend: "local", Root: root}}}, relatedRulesDB(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gj.Close)
	var got []SourceUse
	ctx := WithSourceUsage(t.Context(), func(_ context.Context, uses []SourceUse) { got = append(got, uses...) })
	if _, err := gj.GraphQL(ctx, `query { images: avatars(where:{key:{like:"private%"}}){ file: key size } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []SourceUse{{Source: "avatars"}}) {
		t.Fatal("remote result", got)
	}
	got = nil
	m := Member{roots: []SubscriptionRootInfo{{Database: "app", FieldName: "items"}, {Database: "ledger", FieldName: "unread"}}}
	m.ObserveDelivery(ctx, &Result{Data: []byte(`{"items":[{"id":1}],"unread":[]}`)})
	if !slices.Equal(got, []SourceUse{{Source: "app"}}) {
		t.Fatal("subscription", got)
	}
}

func TestSourceUsagePartialCommit(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	var got []SourceUse
	ctx := WithSourceUsage(mutationContext(t), func(_ context.Context, uses []SourceUse) { got = append(got, uses...) })
	if _, err := e.gj.GraphQL(ctx, strings.Replace(crossDatabaseWrite, "id: 2", "id: 1", 1), nil, nil); err == nil {
		t.Fatal("expected failure on second source")
	}
	if !slices.Equal(got, []SourceUse{{Source: "app", Write: true}}) {
		t.Fatal("partial effects", got)
	}
	if uses := confirmedSourceWrites(&ResultExtensions{ChangeSetWrites: []ChangeSetWrite{{Source: "app", Status: SourceWriteApplied, Replay: true}, {Source: "ledger", Status: SourceWriteUnknown}}}); len(uses) != 0 {
		t.Fatal("unknown or replayed effect", uses)
	}
}

func TestSourceUsageLiveDelivery(t *testing.T) {
	gj, ctx := auditFixture(t)
	events := make(chan []SourceUse, 4)
	ctx = WithSourceUsage(ctx, func(_ context.Context, uses []SourceUse) { events <- uses })
	m, err := gj.Subscribe(ctx, `subscription { customers: accounts {id} }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
	select {
	case res := <-m.Result:
		if res == nil || len(events) != 0 || !m.SourceAccessCurrent(ctx) {
			t.Fatal("unexpected delivery or poll counted as a read", res)
		}
		m.ObserveDelivery(ctx, res)
		if len(events) != 1 || !slices.Equal(<-events, []SourceUse{{Source: "default"}}) {
			t.Fatal("missing subscription use", string(res.Data))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no initial subscription result")
	}
}

func TestSourceUsageAPIWrite(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"a","name":"widget","enabled":true}`))
	}))
	defer upstream.Close()
	gj := newOpenAPIMutationTestEngine(t, upstream.URL, false)
	var got []SourceUse
	ctx := WithSourceUsage(t.Context(), func(_ context.Context, uses []SourceUse) { got = append(got, uses...) })
	ctx = context.WithValue(ctx, UserIDKey, "user-1")
	ctx = context.WithValue(ctx, IdentityRolesKey, []string{"api_executor"})
	query := `mutation ($request: JSON!) { new_item: create_widget(call: $request) { ok } }`
	if _, err := gj.GraphQL(ctx, query, []byte(`{"request":{"body":{"name":"widget","enabled":true}}}`), nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []SourceUse{{Source: "upstream", Write: true}}) {
		t.Fatal("API write attributed to the wrong source", got)
	}
}
