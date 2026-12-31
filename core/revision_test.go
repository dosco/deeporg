package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestAuditSnapshotsWithEqualTimestamps(t *testing.T) {
	at := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var snapshots revisionAtCandidates
	snapshots.add(RowRevision{Revision: "earlier-sort", Previous: "later-sort", At: &at})
	snapshots.add(RowRevision{Revision: "later-sort", Previous: "base", At: &at})
	got, err := snapshots.result()
	if err != nil || got.Revision != "earlier-sort" {
		t.Fatalf("same-time audit reconstruction: %+v %v", got, err)
	}
	snapshots.add(RowRevision{Revision: "branch", Previous: "later-sort", At: &at})
	if _, err := snapshots.result(); !errors.Is(err, ErrRevisionHistoryUnavailable) {
		t.Fatalf("ambiguous same-time audit history: %v", err)
	}
}

func TestRevisionAccountScope(t *testing.T) {
	if id, err := revisionAccountScope(t.Context()); err != nil || id != "" {
		t.Fatalf("unscoped history: %q %v", id, err)
	}
	scope := func(v any) (string, error) {
		return revisionAccountScope(context.WithValue(t.Context(), IdentityVarsKey, map[string]any{"account_id": v}))
	}
	for _, v := range []any{"42", int64(42), uint(42), float64(42), json.Number("42")} {
		if id, err := scope(v); err != nil || id != "42" {
			t.Errorf("account %T: %q %v", v, id, err)
		}
	}
	for _, v := range []any{"", " ", nil, []string{"42"}, json.Number("4.2"), 4.2, float64(1 << 53)} {
		if _, err := scope(v); err == nil {
			t.Errorf("accepted invalid account %#v", v)
		}
	}
}

// The revision-only path needs no history table. A role that knows the
// current revision still has to satisfy the normal UPDATE row filter.
func TestRevisionOnlyRespectsRole(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, owner TEXT NOT NULL, val TEXT, revision TEXT NOT NULL); INSERT INTO items VALUES(1,'alice','old','start')")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Sources: []SourceConfig{{
		Name: "app", Kind: "database", Type: "sqlite",
		Access: SourceAccessConfig{Read: AccessModeOwner, Write: AccessModeOwner, OwnerColumn: "owner"},
	}}, Tables: []Table{{Name: "items", Source: "app", Revision: &RevisionPolicy{Column: "revision"}}}}
	g, err := NewGraphJin(&cfg, db, OptionSetDBSchemaWatcherDisabled(true))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	run := func(user, op string) (*Result, error) {
		ctx := context.WithValue(t.Context(), UserIDKey, user)
		return g.GraphQL(ctx, op, json.RawMessage(`{"seen":"start","patch":{"val":"new"}}`), nil)
	}
	const update = `mutation { items(id:1,if_revision:$seen,update:$patch){id val revision} }`
	res, err := run("bob", update)
	if !errors.Is(err, ErrRevisionConflict) || len(res.Errors) != 1 || res.Errors[0].Extensions["code"] != "PRECONDITION_FAILED" {
		t.Fatalf("other owner: res=%+v err=%v", res, err)
	}
	if _, err = run("alice", `mutation {items(id:1,undo:$seen){val}}`); err == nil {
		t.Fatal("undo accepted without history")
	}
	if _, err = run("alice", update); err != nil {
		t.Fatal(err)
	}
	if _, err = run("alice", update); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("second write: %v", err)
	}
	if _, err = db.Exec("UPDATE items SET val='old',revision='new-lifetime'; CREATE TRIGGER broken_revision AFTER UPDATE ON items BEGIN UPDATE items SET revision='broken' WHERE id=NEW.id; END"); err != nil {
		t.Fatal(err)
	}
	if _, err = run("alice", `mutation {items(id:1,if_revision:"new-lifetime",update:{val:"discard"}){val}}`); err == nil {
		t.Fatal("accepted an overwritten revision")
	}
	var rev, val string
	if err = db.QueryRow("SELECT revision,val FROM items").Scan(&rev, &val); err != nil || rev != "new-lifetime" || val != "old" {
		t.Fatalf("failed write persisted %s/%s, %v", rev, val, err)
	}
}

func TestRevisionHistoryUsesFullKeyAndCurrentPolicy(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE items(tenant INTEGER NOT NULL, item INTEGER NOT NULL, val TEXT, other TEXT, revision TEXT NOT NULL, PRIMARY KEY(tenant,item));
        CREATE TABLE _gj_revision_items(gj_change TEXT NOT NULL, gj_phase TEXT, gj_previous TEXT, gj_undo TEXT, gj_actor TEXT, gj_role TEXT, gj_scope TEXT, gj_shape TEXT, gj_at TEXT, tenant INTEGER, item INTEGER, val TEXT, other TEXT, PRIMARY KEY(gj_change,gj_phase));
        INSERT INTO items VALUES(1,1,'first',NULL,'one'),(2,1,'second',NULL,'two');`)
	if err != nil {
		t.Fatal(err)
	}
	engine := func(fields ...string) *GraphJin {
		cfg := Config{Sources: []SourceConfig{{Name: "app", Kind: "database", Type: "sqlite", Access: SourceAccessConfig{Read: AccessModeAuthenticated, Write: AccessModeAuthenticated}}}, Tables: []Table{{Name: "items", Source: "app", Revision: &RevisionPolicy{Column: "revision", HistoryColumns: fields}}, {Source: "app", Name: "other_name", Table: "items"}}}
		g, err := NewGraphJin(&cfg, db, OptionSetDBSchemaWatcherDisabled(true))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	ctx := context.WithValue(t.Context(), UserIDKey, "alice")
	a := engine("val")
	for _, doc := range []string{
		`mutation {items(id:{item:1},if_revision:"one",update:{val:"bad"}){val}}`,
		`mutation {other_name(id:{tenant:1,item:1},update:{val:"bad"}){val}}`,
	} {
		if _, err := a.GraphQL(ctx, doc, nil, nil); err == nil {
			t.Fatalf("accepted %s", doc)
		}
	}
	_, err = a.GraphQL(ctx, `mutation {items(id:{tenant:1,item:1},if_revision:"one",update:{val:"changed"}){val revision}}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var token string
	if err := db.QueryRow("SELECT revision FROM items WHERE tenant=1 AND item=1").Scan(&token); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"seen": token})
	const undo = `mutation {items(id:{tenant:1,item:1},undo:$seen){val revision}}`
	changed := engine("val", "other")
	if _, err := changed.GraphQL(ctx, undo, args, nil); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("undo with different history fields: %v", err)
	}
	if _, err := a.GraphQL(ctx, undo, args, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM items WHERE (tenant=1 AND val='first' AND revision<>?) OR (tenant=2 AND val='second' AND revision='two')", token).Scan(&n); err != nil || n != 2 {
		t.Fatalf("unexpected rows after undo: %d %v", n, err)
	}
	if err := db.QueryRow("SELECT count(*) FROM _gj_revision_items WHERE tenant=1 AND item=1").Scan(&n); err != nil || n != 4 {
		t.Fatalf("history entries: %d %v", n, err)
	}
	if _, err := db.Exec("ALTER TABLE _gj_revision_items RENAME COLUMN val TO original_val; ALTER TABLE _gj_revision_items ADD COLUMN val INTEGER"); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(); err == nil {
		t.Fatal("accepted a history column with the wrong native type")
	}

}
