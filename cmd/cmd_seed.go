package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dop251/goja"
	"github.com/dosco/graphjin/core/v4"
)

type sourceSeedFile struct {
	Source string
	Path   string
}

func sourceSeedFiles() ([]sourceSeedFile, error) {
	dir := filepath.Join(cpath, "seed")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var files []sourceSeedFile
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".js" {
			continue
		}
		source := strings.TrimSuffix(entry.Name(), ".js")
		files = append(files, sourceSeedFile{
			Source: source,
			Path:   filepath.Join(dir, entry.Name()),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Source < files[j].Source })
	return files, nil
}

type seedJSContext struct {
	DB         *sql.DB
	Source     string
	ConfigPath string
}

// The file selects the only connection. An option may confirm that name,
// but cannot select another source.
func (ctx seedJSContext) checkSource(opt map[string]string) error {
	if source := opt["source"]; source != "" && source != ctx.Source {
		return fmt.Errorf("seed file may only use source %q", ctx.Source)
	}
	return nil
}

func compileAndRunJSWithContext(seed string, seedCtx seedJSContext) error {
	if filepath.Base(seed) != seedCtx.Source+".js" {
		return fmt.Errorf("seed file does not match source %q", seedCtx.Source)
	}
	if seedCtx.DB == nil || seedCtx.Source == "" {
		return fmt.Errorf("seed file has no open database for source %q", seedCtx.Source)
	}
	b, err := os.ReadFile(seed)
	if err != nil {
		return fmt.Errorf("failed to read seed file %s: %s", seed, err)
	}

	var gj *core.GraphJin
	defer func() {
		if gj != nil {
			gj.Close()
		}
	}()

	graphQLFn := func(query string, data interface{}, opt map[string]string) (map[string]interface{}, error) {
		if err := seedCtx.checkSource(opt); err != nil {
			return nil, err
		}
		if gj == nil {
			cfg, err := seedCoreConfig(seedCtx.Source)
			if err != nil {
				return nil, err
			}
			gj, err = core.NewGraphJin(&cfg, nil, core.OptionSetDataDir(seedCtx.ConfigPath), core.OptionSetDatabases(map[string]*sql.DB{seedCtx.Source: seedCtx.DB}))
			if err != nil {
				return nil, fmt.Errorf("initialize seed compiler: %w", err)
			}
		}
		return graphQLFunc(gj, query, data, opt)
	}

	seedInsertFn := func(table string, rows interface{}, opt map[string]string) (int64, error) {
		return seedInsertRows(seedCtx, table, rows, opt)
	}

	vm := goja.New()
	if err := vm.Set("graphql", graphQLFn); err != nil {
		return err
	}

	seedObj := vm.NewObject()
	if err := seedObj.Set("insert", seedInsertFn); err != nil {
		return err
	}
	if err := vm.Set("seed", seedObj); err != nil {
		return err
	}

	_, err = vm.RunScript(filepath.Base(seed), string(b))
	return err
}

func seedInsertRows(seedCtx seedJSContext, table string, rows interface{}, opt map[string]string) (int64, error) {
	if err := seedCtx.checkSource(opt); err != nil {
		return 0, err
	}
	insertDB := seedCtx.DB
	normalized, err := normalizeSeedRows(rows)
	if err != nil {
		return 0, fmt.Errorf("seed insert: %w", err)
	}
	if len(normalized) == 0 {
		return 0, nil
	}

	dbType := strings.ToLower(strings.TrimSpace(conf.Resolved.Databases[seedCtx.Source].Type))
	if dbType == "mongodb" {
		return seedInsertMongoRows(insertDB, table, normalized)
	}

	cols := seedInsertColumns(normalized)
	if len(cols) == 0 {
		return 0, nil
	}

	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = seedQuoteIdent(dbType, col)
		placeholders[i] = "?"
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		seedQuoteIdent(dbType, table),
		strings.Join(quotedCols, ", "),
		strings.Join(placeholders, ", "))

	var total int64
	for _, row := range normalized {
		args := make([]interface{}, len(cols))
		for i, col := range cols {
			args[i] = row[col]
		}
		res, err := insertDB.ExecContext(context.Background(), stmt, args...)
		if err != nil {
			return 0, fmt.Errorf("seed insert: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil {
			total += n
		}
	}
	return total, nil
}

func seedInsertMongoRows(db *sql.DB, collection string, rows []map[string]interface{}) (int64, error) {
	payload := map[string]interface{}{
		"operation":  "insertMany",
		"collection": collection,
		"documents":  rows,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("seed insert: %w", err)
	}
	res, err := db.ExecContext(context.Background(), string(data))
	if err != nil {
		return 0, fmt.Errorf("seed insert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return int64(len(rows)), nil
	}
	return n, nil
}

func normalizeSeedRows(rows interface{}) ([]map[string]interface{}, error) {
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil, nil
	}
	if data[0] == '[' {
		var out []map[string]interface{}
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	var row map[string]interface{}
	if err := json.Unmarshal(data, &row); err != nil {
		return nil, err
	}
	return []map[string]interface{}{row}, nil
}

func seedInsertColumns(rows []map[string]interface{}) []string {
	seen := make(map[string]bool)
	for _, row := range rows {
		for col := range row {
			seen[col] = true
		}
	}
	cols := make([]string, 0, len(seen))
	for col := range seen {
		cols = append(cols, col)
	}
	sort.Strings(cols)
	return cols
}

func seedQuoteIdent(dbType, ident string) string {
	ident = strings.TrimSpace(ident)
	switch strings.ToLower(strings.TrimSpace(dbType)) {
	case "mysql", "mariadb", "bigquery":
		return "`" + strings.ReplaceAll(ident, "`", "``") + "`"
	default:
		return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
	}
}

// graphQLFunc is a helper function to run a GraphQL query
func graphQLFunc(gj *core.GraphJin, query string, data interface{}, opt map[string]string) (map[string]interface{}, error) {
	ct := context.Background()

	if v, ok := opt["user_id"]; ok && v != "" {
		ct = context.WithValue(ct, core.UserIDKey, v)
	}

	if v, ok := opt["role"]; ok && v != "" {
		ct = context.WithValue(ct, core.UserRoleKey, v)
	}
	var vars []byte
	var err error

	if vars, err = json.Marshal(data); err != nil {
		return nil, fmt.Errorf("seed query: %w", err)
	}

	res, err := gj.GraphQL(ct, query, vars, nil)
	if err != nil {
		return nil, fmt.Errorf("seed query: %w", err)
	}

	val := make(map[string]interface{})

	if err = json.Unmarshal(res.Data, &val); err != nil {
		return nil, fmt.Errorf("seed query: %w", err)
	}

	return val, nil
}

func seedCoreConfig(name string) (core.Config, error) {
	cfg := conf.Core
	src, ok := cfg.SourceByName(name)
	db, open := cfg.Resolved.Databases[name]
	if !ok || !open || db.Type == core.DBTypeCodeSQL {
		return core.Config{}, fmt.Errorf("missing demo database %q", name)
	}
	cfg.DBSchemaPollDuration = -1
	cfg.Sources = []core.SourceConfig{src}
	// A single-source seed compiler cannot resolve tables or relationships
	// owned by a different provider. Leave the service's full schema untouched.
	cfg.Tables = nil
	for _, t := range conf.Core.Tables {
		if (t.Source == "" || t.Source == name) && (t.Database == "" || t.Database == name) {
			cfg.Tables = append(cfg.Tables, t)
		}
	}
	local := func(ref string) bool {
		source, _, qualified := strings.Cut(ref, ":")
		return !qualified || source == name
	}
	cfg.Relationships = nil
	for _, r := range conf.Core.Relationships {
		if local(r.From) && local(r.To) {
			cfg.Relationships = append(cfg.Relationships, r)
		}
	}
	cfg.Resolved = core.ResolvedSources{DBType: db.Type, Databases: map[string]core.DatabaseConfig{name: db}}
	return cfg, nil
}
