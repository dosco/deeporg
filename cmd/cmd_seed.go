package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type sourceSeedFile struct {
	Source string
	Path   string
}

// The filename alone selects the connection. Only demo provisioning accepts
// these trusted fixtures. A fixture cannot opt into a privileged writer.
type seedFixture struct {
	UserID  string      `json:"user_id,omitempty"`
	Role    string      `json:"role,omitempty"`
	Anchor  string      `json:"anchor,omitempty"`
	Batches []seedBatch `json:"batches"`
}

type seedBatch struct {
	Table        string            `json:"table"`
	DatePrefixes map[string]string `json:"date_prefixes,omitempty"`
	WeekStart    string            `json:"week_start,omitempty"`
	Rows         []map[string]any  `json:"rows"`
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
		name := entry.Name()
		if filepath.Ext(name) == ".js" {
			return nil, fmt.Errorf("seed/%s: convert JavaScript to seed/%s.json with ordered table batches", name, strings.TrimSuffix(name, ".js"))
		}
		if filepath.Ext(name) != ".json" {
			continue
		}
		source := strings.TrimSuffix(name, ".json")
		if source == "" || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("expected a regular seed/<source>.json file, got %s", name)
		}
		files = append(files, sourceSeedFile{Source: source, Path: filepath.Join(dir, name)})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Source < files[j].Source })
	return files, nil
}

func readSeedFixture(r io.Reader) (seedFixture, error) {
	var f seedFixture
	dec := json.NewDecoder(r)
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return f, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return f, fmt.Errorf("expected a single JSON fixture")
	}
	if len(f.Batches) == 0 {
		return f, fmt.Errorf("no seed batches")
	}
	for i, b := range f.Batches {
		if !fixtureName.MatchString(b.Table) || len(b.Rows) == 0 {
			return f, fmt.Errorf("batch %d requires a table and rows", i+1)
		}
		if f.Anchor == "" && (b.WeekStart != "" || len(b.DatePrefixes) > 0) {
			return f, fmt.Errorf("%s: date options require an anchor", b.Table)
		}
		for j, row := range b.Rows {
			if len(row) == 0 {
				return f, fmt.Errorf("%s: empty row %d", b.Table, j+1)
			}
		}
	}
	return f, nil
}

// Shift ISO date prefixes on DDL temporal columns. Explicit layouts also
// support dates embedded in text identifiers and schemaless documents.
// Calendar weeks move by the distance between the two weeks' Mondays.
func (f seedFixture) shiftDates(today time.Time, cols map[string][]core.TemporalColumn) error {
	if f.Anchor == "" {
		return nil
	}
	anchor, err := time.Parse(time.DateOnly, f.Anchor)
	if err != nil {
		return fmt.Errorf("anchor: %w", err)
	}
	today = today.UTC()
	days, err := demoAnchorDelta(f.Anchor, today.Format(time.DateOnly))
	if err != nil {
		return err
	}
	mondayOffset := func(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }
	weekDays := days + mondayOffset(anchor) - mondayOffset(today)
	for _, b := range f.Batches {
		formats := map[string]string{}
		for _, c := range cols[b.Table] {
			formats[c.Name] = time.DateOnly
		}
		for name, layout := range b.DatePrefixes {
			formats[name] = layout
		}
		if b.WeekStart != "" {
			formats[b.WeekStart] = time.DateOnly
		}
		for i, row := range b.Rows {
			for name, layout := range formats {
				if row[name] == nil {
					continue
				}
				s, ok := row[name].(string)
				if !ok || len(layout) == 0 || len(s) < len(layout) {
					return fmt.Errorf("%s.%s row %d: expected date prefix %q", b.Table, name, i+1, layout)
				}
				t, err := time.Parse(layout, s[:len(layout)])
				if err != nil {
					return fmt.Errorf("%s.%s row %d: %w", b.Table, name, i+1, err)
				}
				delta := days
				if name == b.WeekStart {
					if t.Weekday() != time.Monday {
						return fmt.Errorf("%s.%s row %d: week must begin on Monday", b.Table, name, i+1)
					}
					delta = weekDays
				}
				row[name] = t.AddDate(0, 0, delta).Format(layout) + s[len(layout):]
			}
		}
	}
	return nil
}

func (file sourceSeedFile) load(ctx context.Context, db *sql.DB, today time.Time) error {
	if file.Source == "" || filepath.Base(file.Path) != file.Source+".json" {
		return fmt.Errorf("seed file does not match source %q", file.Source)
	}
	cfg, ok := conf.Resolved.Databases[file.Source]
	if !ok || db == nil {
		return fmt.Errorf("no database for source %q", file.Source)
	}
	mongo := strings.EqualFold(cfg.Type, "mongodb")
	warehouse := cfg.ReadOnly && demoWarehouseSimType(cfg.Type)
	if !mongo && !warehouse && !demoDBWritable(file.Source) {
		return fmt.Errorf("source %q is not writable", file.Source)
	}
	in, err := os.Open(file.Path)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := readSeedFixture(in)
	if err != nil {
		return err
	}
	if f.Anchor != "" {
		var columns map[string][]core.TemporalColumn
		if !mongo {
			columns, err = demoTemporalColumns(file.Source)
			if err != nil {
				return err
			}
		}
		if err = f.shiftDates(today, columns); err != nil {
			return err
		}
	}
	if mongo || warehouse {
		if f.UserID != "" || f.Role != "" {
			return fmt.Errorf("direct demo fixture cannot specify a GraphQL identity")
		}
		for _, b := range f.Batches {
			if mongo {
				err = seedInsertMongoRows(ctx, db, b)
			} else {
				err = seedWarehouseRows(ctx, db, cfg.Type, b)
			}
			if err != nil {
				return fmt.Errorf("insert %s: %w", b.Table, err)
			}
		}
		return nil
	}
	c, err := seedCoreConfig(file.Source)
	if err != nil {
		return err
	}
	gj, err := core.NewGraphJin(&c, nil, core.OptionSetDataDir(cpath), core.OptionSetDatabases(map[string]*sql.DB{file.Source: db}))
	if err != nil {
		return fmt.Errorf("initialize seed compiler: %w", err)
	}
	defer gj.Close()
	if f.UserID != "" {
		ctx = context.WithValue(ctx, core.UserIDKey, f.UserID)
	}
	if f.Role != "" {
		ctx = context.WithValue(ctx, core.UserRoleKey, f.Role)
	}
	for _, b := range f.Batches {
		res, err := gql.From(b.Table).Insert(gql.Bind(b.Rows)).Returning("id").Run(ctx, gj)
		if err != nil {
			return fmt.Errorf("insert %s: %w", b.Table, err)
		}
		if len(res.Errors) > 0 {
			return fmt.Errorf("insert %s: %v", b.Table, res.Errors)
		}
	}
	return nil
}

// The read-only warehouse simulators expose their fixture writer only
// during provisioning. Core has no mutation dialect for these sources.
func seedWarehouseRows(ctx context.Context, db *sql.DB, dbType string, b seedBatch) error {
	cols := seedInsertColumns(b.Rows)
	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, col := range cols {
		quotedCols[i] = seedQuoteIdent(dbType, col)
		placeholders[i] = "?"
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", seedQuoteIdent(dbType, b.Table), strings.Join(quotedCols, ", "), strings.Join(placeholders, ", "))
	for _, row := range b.Rows {
		args := make([]any, len(cols))
		for i, col := range cols {
			args[i] = row[col]
		}
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			return err
		}
	}
	return nil
}

// Mongo demo collections are created by their first insert, before Core
// has a discovered schema. Use the driver's existing insertMany envelope.
func seedInsertMongoRows(ctx context.Context, db *sql.DB, b seedBatch) error {
	payload := map[string]any{"operation": "insertMany", "collection": b.Table, "documents": b.Rows}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, string(data))
	return err
}

func seedInsertColumns(rows []map[string]any) []string {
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
