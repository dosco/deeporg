package serv

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

// BenchmarkWorkspaceAccess5000Tables exercises the real compiler and SQLite
// with a shared source, 5,000 physical tables, and 100 independent accounts.
func BenchmarkWorkspaceAccess5000Tables(b *testing.B) {
	const tables, accounts = 5000, 100
	ctx := context.Background()
	dirPath := b.TempDir()
	warehouse, err := sql.Open("sqlite", filepath.Join(dirPath, "warehouse.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer warehouse.Close()
	installation, err := sql.Open("sqlite", filepath.Join(dirPath, "installation.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer installation.Close()
	d := &workspaceDirectory{db: installation, dbType: "sqlite", schema: "_graphjin"}
	if err := d.init(ctx); err != nil {
		b.Fatal(err)
	}
	dbTx, err := warehouse.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer dbTx.Rollback()
	for i := range tables {
		if _, err := dbTx.Exec(fmt.Sprintf("CREATE TABLE table_%04d (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, value INTEGER NOT NULL)", i)); err != nil {
			b.Fatal(err)
		}
	}

	conf := core.Config{Sources: []core.SourceConfig{{Name: "warehouse", Kind: "database", Type: "sqlite", Default: true,
		Access: core.SourceAccessConfig{Read: core.AccessModeAccount, NamespaceColumn: "account_id"}}}}
	s := seedRuntime(&graphjinService{workspaceDirectory: d}, runtimeSnapshot{conf: &Config{Core: conf}})
	principal, err := d.register(ctx, workspacePrincipal{key: "bench-operator"})
	if err != nil {
		b.Fatal(err)
	}
	members := make([]workspaceMembership, 0, accounts)
	for i := range accounts {
		account, err := d.create(ctx, principal, fmt.Sprintf("Account %03d", i), true)
		if err != nil {
			b.Fatal(err)
		}
		var mid int64
		if err := d.db.QueryRowContext(ctx, d.bind(`SELECT id FROM {members} WHERE account_id=?`), account).Scan(&mid); err != nil {
			b.Fatal(err)
		}
		member := workspaceMembership{ID: account, MembershipID: mid, Role: "admin"}
		members = append(members, member)
		p, err := d.currentPolicy(ctx, account)
		if err != nil {
			b.Fatal(err)
		}
		p.SourceCeiling = map[string]bool{"warehouse": false}
		p.LabelRoles = []string{"user"}
		p.Labels = []workspaceAccessLabel{{ID: "reader", Name: "Reader", Role: "user", Sources: map[string]bool{"warehouse": false}}}
		p.Assignments[member.owner()] = "reader"
		if _, err := d.savePolicy(ctx, account, 0, p); err != nil {
			b.Fatal(err)
		}
		if _, err := dbTx.Exec("INSERT INTO table_4999(id,account_id,value) VALUES(?,?,?)", i+1, account, i+1); err != nil {
			b.Fatal(err)
		}
	}
	if err := dbTx.Commit(); err != nil {
		b.Fatal(err)
	}
	gj, err := core.NewGraphJin(&conf, warehouse)
	if err != nil {
		b.Fatal(err)
	}
	defer gj.Close()
	const query = `query BenchmarkScope { table_4999 { value } }`
	read := func(context context.Context, value int) {
		result, err := gj.GraphQL(context, query, nil, nil)
		if err != nil || len(result.Errors) != 0 || string(result.Data) != fmt.Sprintf(`{"table_4999":[{"value":%d}]}`, value) {
			b.Fatalf("account read %d failed: %+v, %v", value, result, err)
		}
	}
	for i, m := range members {
		read(s.workspaceContext(ctx, principal, m), i+1)
	}

	b.Run("ScopedRead", func(b *testing.B) {
		b.ReportAllocs()
		for i := range b.N {
			index := i % len(members)
			read(s.workspaceContext(ctx, principal, members[index]), index+1)
		}
	})
	b.Run("EditOneLabel", func(b *testing.B) {
		member := members[0]
		p, err := d.currentPolicy(ctx, member.ID)
		if err != nil {
			b.Fatal(err)
		}
		label := p.Labels[0]
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			label.Description = fmt.Sprint("Benchmark edit ", i)
			p, err = s.applyAccessPatch(ctx, member.ID, accessAuditActor{userID: principal.id, membershipID: member.MembershipID},
				workspaceAccessPatch{Version: p.Version, Labels: []workspaceAccessLabel{label}})
			if err != nil {
				b.Fatal(err)
			}
		}

	})
	b.Run("RevokeWarmGrant", func(b *testing.B) {
		member := members[0]
		p, err := d.currentPolicy(ctx, member.ID)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			p.Assignments = map[string]string{member.owner(): "reader"}
			p, err = d.savePolicy(ctx, member.ID, 0, p)
			if err != nil {
				b.Fatal(err)
			}
			warm := s.workspaceContext(ctx, principal, member)
			read(warm, 1)
			b.StartTimer()
			p.Assignments = map[string]string{}
			p, err = d.savePolicy(ctx, member.ID, 0, p)
			if err != nil {
				b.Fatal(err)
			}
			result, err := gj.GraphQL(warm, query, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "account source access changed") {
				b.Fatalf("stale scope returned data: %+v, %v", result, err)
			}
			read(s.workspaceContext(ctx, principal, members[1]), 2)
		}
	})
	b.Run("LoadCompilerSettings", func(b *testing.B) {
		store, closeStore, err := openStoreSettings(ctx, filepath.Join(dirPath, "role-benchmark.db"))
		if err != nil {
			b.Fatal(err)
		}
		defer closeStore()
		var config strings.Builder
		config.WriteString("sources:\n  - name: warehouse\n    kind: database\n    type: sqlite\n    path: /tmp/warehouse.db\n    access:\n      read: account\n      grants:\n        - role: user\n          tables:\n")
		for i := range tables {
			fmt.Fprintf(&config, "            - name: table_%04d\n              filter: '{ value: { gt: 0 } }'\n", i)
		}
		if err := writeStoredConfig(ctx, store, testSealKey, config.String()); err != nil {
			b.Fatal(err)
		}
		var rowCount, maxRow int
		if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*),MAX(LENGTH(sealed_rule)) FROM "+artifactTableName(store.dbType, store.schema, storedCompilerRulesTable)).Scan(&rowCount, &maxRow); err != nil {
			b.Fatal(err)
		}
		if rowCount != tables+2 {
			b.Fatalf("expected %d rows, got %d", tables+2, rowCount)
		}
		raw, err := store.get(ctx, storedConfigKind, storedConfigID)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			loaded, err := readStoredConfig(ctx, store, testSealKey)
			if err != nil || !strings.Contains(loaded, "table_4999") {
				b.Fatalf("rule reconstruction failed: %v", err)
			}
		}
		b.ReportMetric(float64(len(raw.data)), "settings-bytes")
		b.ReportMetric(float64(maxRow), "max-rule-bytes")
	})

}
