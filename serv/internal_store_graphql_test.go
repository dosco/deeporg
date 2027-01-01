package serv

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestPermissionDisabledConversationStore(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			s := newArtifactOverlayTestServiceWithOptions(t, nil, core.ArtifactsConfig{Enabled: true, Source: "main", Schema: "_graphjin"}, func(c *Config) {
				c.Core.Threads.Enabled = false
				if existing {
					db, err := sql.Open("sqlite", c.Core.Sources[0].Path)
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					if err = migrateThreadSchema(t.Context(), db, "sqlite", "_graphjin"); err != nil {
						t.Fatal(err)
					}
				}
			})
			db, _, _, ok := s.artifactDB()
			if !ok || s.threadsEnabled() {
				t.Fatal("expected a public data source with threads disabled")
			}
			for _, table := range threadStoreTables {
				name := "_graphjin_" + table
				columns, err := storeColumns(t.Context(), db, name)
				if (err == nil && len(columns) > 0) != existing {
					t.Fatal("unexpected physical table state", table, err)
				}
				for _, ctx := range []context.Context{t.Context(), artifactUserCtx("user_1")} {
					schema, err := s.gj().GetTableSchemaFor(ctx, "main", name)
					if err == nil && schema != nil && !schema.Blocked {
						t.Fatal("disabled chat exposed", table)
					}
				}
			}
		})
	}
}

func TestInternalStoreRoleCanQueryBlockedArtifactTable(t *testing.T) {
	svc := newArtifactOverlayTestService(t, nil)
	ctx := artifactUserCtx("user_1")

	res, err := svc.gj().GraphQL(ctx, `query { _graphjin_artifacts { id name } }`, nil, nil)
	if err == nil && len(res.Errors) == 0 {
		t.Fatalf("user role queried physical artifact table: %s", res.Data)
	}
	if err == nil {
		err = graphQLError(res)
	}
	if !strings.HasPrefix(err.Error(), "table not found: main._graphjin_artifacts") {
		t.Fatalf("physical artifact table should read as missing for user role, got %v", err)
	}

	res, err = svc.gj().GraphQL(svc.internalStoreContext(ctx), `query { _graphjin_artifacts { id name } }`, nil, nil)
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("internal role query failed: err=%v errors=%+v", err, res.Errors)
	}
}

func TestExternalReservedInternalStoreRoleCannotQueryBlockedArtifactTable(t *testing.T) {
	svc := newArtifactOverlayTestService(t, nil)
	ctx := artifactUserCtx("attacker")
	ctx = context.WithValue(ctx, core.UserRoleKey, graphjinInternalStoreRole)
	ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{graphjinInternalStoreRole})

	res, err := svc.gj().GraphQL(ctx, `query { _graphjin_artifacts { id name owner_id } }`, nil, nil)
	if err == nil && len(res.Errors) == 0 {
		t.Fatalf("external context assumed internal store role: %s", res.Data)
	}
	if err == nil {
		err = graphQLError(res)
	}
	if !strings.HasPrefix(err.Error(), "table not found: main._graphjin_artifacts") {
		t.Fatalf("external internal-role claim should see the store table as missing, got %v", err)
	}
}

func TestInternalStorePreparedRoleIsRequestScoped(t *testing.T) {
	svc := newArtifactOverlayTestService(t, nil)
	external := artifactUserCtx("user_1")
	internal := svc.internalStoreContext(external)
	doc, vars, err := svc.storeQuery("artifacts", "id").Where(gql.Eq("owner_id", "user_1")).Build()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := svc.storeReads.plan(internal, svc.gj(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = plan.Run(internal, vars, nil); err != nil {
		t.Fatal(err)
	}
	forged := context.WithValue(external, core.IdentityRolesKey, []string{graphjinInternalStoreRole})
	if _, err = plan.Run(forged, vars, nil); err == nil || !strings.Contains(err.Error(), "table not found") {
		t.Fatalf("cached store access should require the service context, got %v", err)
	}
	next, _, err := svc.storeQuery("artifacts", "id").Where(gql.Eq("owner_id", "user_2")).Build()
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.storeReads.plan(svc.internalStoreContext(artifactUserCtx("user_2")), svc.gj(), next)
	if err != nil || other != plan {
		t.Fatalf("expected the same parameterized plan: %v", err)
	}
}

func TestExtractClaimRolesStripsReservedRoles(t *testing.T) {
	roles := extractClaimRoles(map[string]interface{}{
		"roles": []interface{}{graphjinInternalStoreRole, "analyst", "__other_reserved", "analyst"},
	}, []string{"roles"})
	if len(roles) != 1 || roles[0] != "analyst" {
		t.Fatalf("extractClaimRoles roles = %#v, want analyst only", roles)
	}
}

func TestSQLiteInternalStoreMutationSupportsTextPrimaryKeys(t *testing.T) {
	svc := newArtifactOverlayTestService(t, nil)
	ctx := svc.internalStoreContext(artifactUserCtx("user_1"))
	input := gql.Values{
		"id":           "artifact:text-key",
		"name":         "text_key",
		"kind":         "artifact",
		"path":         "",
		"source":       "database",
		"visibility":   "user",
		"read_only":    false,
		"account_id":   "acct_1",
		"owner_id":     "user_1",
		"content":      "hello",
		"content_hash": "hash",
		"status":       "approved",
	}
	res, err := svc.internalStoreResult(ctx, svc.storeQuery("artifacts", "id name owner_id").Insert(input))
	if err != nil {
		t.Fatalf("insert text-key artifact: %v", err)
	}
	if !strings.Contains(string(res), "artifact:text-key") {
		t.Fatalf("insert response missing text key: %s", res)
	}
	if _, err := svc.internalStoreResult(ctx, svc.storeQuery("artifacts", "id content").Where(gql.Eq("id", "artifact:text-key")).Update(gql.Values{"content": "updated"})); err != nil {
		t.Fatalf("update text-key artifact: %v", err)
	}
	if _, err := svc.internalStoreResult(ctx, svc.storeQuery("artifacts", "id").Where(gql.Eq("id", "artifact:text-key")).Delete()); err != nil {
		t.Fatalf("delete text-key artifact: %v", err)
	}
}

func graphQLError(res *core.Result) error {
	if res == nil || len(res.Errors) == 0 {
		return nil
	}
	return fmt.Errorf("%s", res.Errors[0].Message)
}

// DeepORG's own tables are read only through its gj_* roots. A table the
// store left behind when its feature was switched off, or one that holds
// sign-in state, is never readable as a plain table: not by a signed-in user,
// not by an admin, not anonymously.
func TestStoreTablesAreUnreadableAsPlainTables(t *testing.T) {
	svc := newArtifactOverlayTestServiceWithOptions(t, nil, core.ArtifactsConfig{
		Enabled: true, Source: "main",
	}, func(conf *Config) {
		// This fixture represents a leftover notifications table with its
		// producers turned off, including approval notifications.
		conf.Agent.WriteApproval = gjagent.WriteApprovalOff
		db, err := sql.Open("sqlite", conf.Core.Sources[0].Path)
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer db.Close() //nolint:errcheck
		for _, stmt := range []string{
			`CREATE TABLE _graphjin_notifications (id TEXT PRIMARY KEY, body TEXT)`,
			`CREATE TABLE _graphjin_schema_migrations (id VARCHAR(191) PRIMARY KEY, checksum VARCHAR(64) NOT NULL, applied_at VARCHAR(64))`,
			`CREATE TABLE _graphjin_chat_receipt_cleanup (id TEXT PRIMARY KEY, proof TEXT)`,
			`CREATE TABLE _graphjin_chat_receipts (id TEXT PRIMARY KEY, proof TEXT, created_at TEXT)`,
			`INSERT INTO _graphjin_notifications (id, body) VALUES ('n1', 'left over')`,
			`CREATE TABLE _graphjin_auth_sessions (kind TEXT NOT NULL, id TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY (kind, id))`,
			`INSERT INTO _graphjin_auth_sessions (kind, id, data) VALUES ('chat_step_v1', 'worker-step', '{"answer":"private sales total"}')`,
			`INSERT INTO _graphjin_auth_sessions (kind, id, data) VALUES ('account', 'a1', '{"password_hash":"$2a$10$secret"}')`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
	})

	identities := map[string]context.Context{
		"user":  artifactUserCtx("user_1"),
		"admin": context.WithValue(artifactUserCtx("admin_1"), core.UserRoleKey, "admin"),
		"anon":  context.Background(),
	}
	queries := []string{
		`query { _graphjin_artifacts { id } }`,
		`query { _graphjin_notifications { id body } }`,
		`query { _graphjin_schema_migrations { id checksum } }`,
		`query { _graphjin_chat_receipts { id proof } }`,
		`query { _graphjin_chat_receipt_cleanup { id proof } }`,
		`query { _graphjin_auth_sessions { id data } }`,
	}
	for who, ctx := range identities {
		for _, query := range queries {
			res, err := svc.gj().GraphQL(ctx, query, nil, nil)
			if err == nil && len(res.Errors) == 0 {
				t.Errorf("%s read a store table with %s: %s", who, query, res.Data)
			}
		}
	}

	res, err := svc.gj().GraphQL(svc.internalStoreContext(context.Background()), `query { _graphjin_artifacts { id } }`, nil, nil)
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("internal role lost the store: err=%v errors=%+v", err, res.Errors)
	}
}
