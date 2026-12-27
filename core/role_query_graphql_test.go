package core_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	_ "github.com/mattn/go-sqlite3"
)

func TestIdentityAdminRolesRejectFallbacks(t *testing.T) {
	for _, role := range []string{"", "user", " Anon ", "__internal"} {
		conf := &core.Config{Identity: core.IdentityConfig{AdminRoles: []string{role}}}
		if err := conf.ValidateSources(); err == nil || !strings.Contains(err.Error(), "identity.admin_roles") {
			t.Errorf("admin role %q: got %v", role, err)
		}
	}
}

func TestGraphQLRoleQueryMatchesConfiguredRole(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck

	conf := graphQLRoleTestConfig()
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
	res, err := gj.GraphQL(ctx, `{ users(id: 1) { id email } }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Role(); got != "admin" {
		t.Fatalf("role = %q, want admin", got)
	}
}

func TestGraphQLRoleQueryUnderSourceCeiling(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck
	gj, err := core.NewGraphJin(graphQLRoleTestConfig(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	ctx := context.WithValue(t.Context(), core.UserIDKey, 1)
	const query = `{ users(id: 1) { id email } }`
	for _, tc := range []struct {
		fixed string
		role  string
	}{{"", "admin"}, {"user", "user"}} {
		scoped := core.WithRequestAccess(ctx, core.RequestAccess{Role: tc.fixed, Sources: map[string]bool{"default": false}})
		res, err := gj.GraphQL(scoped, query, nil, nil)
		if err != nil || res.Role() != tc.role {
			t.Fatalf("fixed=%q: want %s role, got %+v, %v", tc.fixed, tc.role, res, err)
		}
	}
	identity := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{"default": false}, AllowedRoles: []string{"user"}})
	if _, err := gj.GraphQL(identity, query, nil, nil); err == nil || !strings.Contains(err.Error(), "data role is unavailable") {
		t.Fatalf("a role query granted an undelegated role: %v", err)
	}
	if _, err := gj.GraphQL(identity, `query IntrospectionQuery { __schema { types { name } } }`, nil, nil); err == nil || !strings.Contains(err.Error(), "data role is unavailable") {
		t.Fatalf("introspection accepted an undelegated role: %v", err)
	}
}

func TestGraphQLRoleQueryDefaultsToUser(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck

	conf := graphQLRoleTestConfig()
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	tests := []struct {
		name   string
		userID int
	}{
		{name: "row does not match", userID: 20},
		{name: "returned role name is not special", userID: 30},
		{name: "no row", userID: 999},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), core.UserIDKey, tt.userID)
			res, err := gj.GraphQL(ctx, `{ users(id: 20) { id email } }`, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Role(); got != "user" {
				t.Fatalf("role = %q, want user", got)
			}
		})
	}
}

func TestGraphQLRoleQueryMultipleRowsError(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck

	conf := &core.Config{
		Sources: []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		Identity: core.IdentityConfig{Query: `query {
			users(where: { id: { gt: $user_id } }) {
				userid: id
			}
		}`},
		Roles: []core.Role{
			{Name: "admin", Match: "userid = 1"},
		},
	}

	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(context.Background(), core.UserIDKey, 0)
	_, err = gj.GraphQL(ctx, `{ users(id: 1) { id } }`, nil, nil)
	if err == nil {
		t.Fatal("GraphQL() expected multiple rows error")
	}
	if !strings.Contains(err.Error(), "roles_query returned multiple rows") {
		t.Fatalf("GraphQL() error = %v, want multiple rows roles_query error", err)
	}
}

func TestGraphQLRoleQueryMalformedMatchErrorsAtInit(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck

	conf := &core.Config{
		Sources:  []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		Identity: core.IdentityConfig{Query: `query { users(id: $user_id) { userid: id } }`},
		Roles: []core.Role{
			{Name: "admin", Match: "userid <"},
		},
	}

	_, err := core.NewGraphJin(conf, db)
	if err == nil {
		t.Fatal("NewGraphJin() expected malformed match error")
	}
	if !strings.Contains(err.Error(), `role "admin" match`) {
		t.Fatalf("NewGraphJin() error = %v, want role match error", err)
	}
}

func TestSubscriptionGraphQLRoleQueryWithNilRequestConfig(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close() //nolint:errcheck

	conf := graphQLRoleTestConfig()
	conf.SubsPollDuration = 10 * time.Millisecond

	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
	m, err := gj.Subscribe(ctx, `subscription { users(id: 1) { id email } }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
}

func TestScopedRoleQueryIgnoresOperationVariables(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close()
	conf := graphQLRoleTestConfig()
	conf.Identity.Query = `query { users(where: {id: {eq: $lookup, lte: $user_id}}) { userid: id } }`
	conf.Roles = []core.Role{{Name: "billing", Match: "userid = 1"}}

	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	ctx := core.WithRequestAccess(context.WithValue(t.Context(), core.UserIDKey, 20), core.RequestAccess{
		Sources: map[string]bool{"default": false}, AllowedRoles: []string{"billing"},
	})
	const query = `query { users(id: 1) {id} }`
	if _, err := gj.GraphQL(ctx, query, []byte(`{"lookup":1}`), nil); err == nil || !strings.Contains(err.Error(), "lookup") {
		t.Fatal("an operation variable chose the identity lookup row")
	}
	trusted := context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"lookup": 1})
	if result, err := gj.GraphQL(trusted, query, []byte(`{"lookup":20}`), nil); err != nil || result.Role() != "billing" {
		t.Fatalf("trusted lookup failed: %+v, %v", result, err)
	}
}

func TestScopedSubscriptionRechecksRoleQuery(t *testing.T) {
	db := newGraphQLRoleTestDB(t)
	defer db.Close()
	conf := graphQLRoleTestConfig()
	conf.SubsPollDuration = 200 * time.Millisecond
	conf.Roles = []core.Role{{Name: "billing", Match: "role = 'the_admin_dude'"}}
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()

	ctx := core.WithRequestAccess(context.WithValue(t.Context(), core.UserIDKey, 1), core.RequestAccess{
		Sources: map[string]bool{"default": false}, AllowedRoles: []string{"billing", "user"},
	})
	m, err := gj.Subscribe(ctx, `subscription { users(id: 20) { id email } }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Unsubscribe()
	select {
	case result := <-m.Result:
		if result.Role() != "billing" {
			t.Fatalf("role = %q, want billing", result.Role())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the authorized subscription produced no result")
	}
	if _, err := db.Exec(`UPDATE users SET role = 'member' WHERE id = 1;
		UPDATE users SET email = 'new@test.com' WHERE id = 20`); err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.Result:
		t.Fatal("the poll returned results using a role that the caller lost")
	case <-time.After(2 * conf.SubsPollDuration):
	}
	if m.SourceAccessCurrent(ctx) {
		t.Fatal("a buffered subscription result would be accepted after the role changed")
	}
}

func graphQLRoleTestConfig() *core.Config {
	return &core.Config{
		Sources:   []core.SourceConfig{{Name: "default", Kind: "database", Type: "sqlite", Access: core.SourceAccessConfig{Read: "public"}}},
		SecretKey: "not_a_real_secret",
		Identity: core.IdentityConfig{Query: `query {
			users(id: $user_id) {
				role
				userid: id
			}
		}`},
		Roles: []core.Role{
			{Name: "admin", Match: "role = 'the_admin_dude' or userid < 10"},
		},
	}
}

func newGraphQLRoleTestDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open("sqlite3", t.TempDir()+"/roles_graphql.sqlite3")
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			email TEXT,
			role TEXT
		);
		INSERT INTO users (id, email, role) VALUES
			(1, 'admin@test.com', 'the_admin_dude'),
			(20, 'member@test.com', 'member'),
			(30, 'role-name-only@test.com', 'admin');
	`)
	if err != nil {
		db.Close() //nolint:errcheck
		t.Fatal(err)
	}
	return db
}
