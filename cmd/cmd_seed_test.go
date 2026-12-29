package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4"
)

func TestSourceSeedFilesSortedBySource(t *testing.T) {
	oldCpath := cpath
	defer func() { cpath = oldCpath }()
	cpath = t.TempDir()

	seedDir := filepath.Join(cpath, "seed")
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"warehouse.sql", "ops.js", "alpha.js", "README.md"} {
		if err := os.WriteFile(filepath.Join(seedDir, name), []byte("// seed"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, err := sourceSeedFiles()
	if err != nil {
		t.Fatalf("sourceSeedFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("len(files) = %d, want 2", len(files))
	}
	if files[0].Source != "alpha" || files[1].Source != "ops" {
		t.Fatalf("sources = %q, %q; want alpha, ops", files[0].Source, files[1].Source)
	}
}

func TestSeedCoreConfigScopesAllBindings(t *testing.T) {
	oldConf := conf
	defer func() { conf = oldConf }()
	conf = &serv.Config{Core: core.Config{
		DefaultBlock:  true,
		Tables:        []core.Table{{Name: "beans", Source: "ops"}, {Name: "samples", Source: "other"}},
		Relationships: []core.RelationshipConfig{{From: "other:samples.bean_id", To: "ops:beans.id"}},
		Sources:       []core.SourceConfig{{Name: "ops"}, {Name: "other"}, {Name: "docs"}, {Name: "business_code"}},
		Resolved: core.ResolvedSources{
			Databases:   map[string]core.DatabaseConfig{"ops": {Type: "postgres"}, "other": {Type: "postgres"}, "business_code": {Type: core.DBTypeCodeSQL}},
			Filesystems: []core.FilesystemConfig{{}},
		},
	}}
	cfg, err := seedCoreConfig("ops")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].Name != "ops" || len(cfg.Resolved.Databases) != 1 || cfg.Resolved.Databases["ops"].Type != "postgres" || len(cfg.Resolved.Filesystems) != 0 || !cfg.DefaultBlock {
		t.Fatal("expected only the named database and unchanged default permissions")
	}
	if len(cfg.Tables) != 1 || cfg.Tables[0].Name != "beans" || len(cfg.Relationships) != 0 || len(conf.Tables) != 2 || len(conf.Relationships) != 1 {
		t.Fatal("seed leaked or changed a cross-source binding")
	}
	if len(conf.Sources) != 4 || len(conf.Resolved.Databases) != 3 {
		t.Fatal("seed changed the service config")
	}
	for _, name := range []string{"missing", "business_code", "docs", ""} {
		if _, err := seedCoreConfig(name); err == nil || demoDBWritable(name) {
			t.Errorf("unexpected seed access to %q", name)
		}
	}
}

func TestSeedFileCannotSwitchSources(t *testing.T) {
	ctx := seedJSContext{Source: "app", DB: new(sql.DB)}
	dir := t.TempDir()
	if err := compileAndRunJSWithContext(filepath.Join(dir, "other.js"), ctx); err == nil || !strings.Contains(err.Error(), "does not match source") {
		t.Fatal("accepted a file for another source")
	}
	for _, script := range []string{
		`seed.insert("users", [{id:1}], {source:"other"})`,
		`graphql("query { users { id } }", {}, {source:"other"})`,
	} {
		path := filepath.Join(dir, "app.js")
		if err := os.WriteFile(path, []byte(script), 0600); err != nil {
			t.Fatal(err)
		}
		if err := compileAndRunJSWithContext(path, ctx); err == nil || !strings.Contains(err.Error(), "may only use source") {
			t.Fatalf("expected source mismatch, got %v", err)
		}
	}
}
