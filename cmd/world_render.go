package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// renderWorldConfig writes the project config for a generated world.
//
// It is deliberately the same shape a hand-written project has: one SQLite
// source, dev identity, no special casing. A generated world that needed its
// own boot path would stop being a test of the real one.
func renderWorldConfig(world worldSpec) string {
	var out strings.Builder
	fmt.Fprintf(&out, "app_name: %s\n", world.Name)
	out.WriteString(`mode: agentic
host_port: 127.0.0.1:8084
web_ui: true
log_level: "info"
log_format: "plain"
default_block: false
default_limit: 50

identity:
  role_claims: ["roles"]
  admin_roles: ["admin"]

auth:
  type: jwt

mcp:
  allow_schema_updates: false

sources:
  - name: app
    kind: database
    default: true
    type: sqlite
    access:
      read: public
      write: authenticated
      delete: blocked
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false
`)
	// Document roots are read-only on purpose. A written standard an agent could
	// rewrite is not a standard, and a task graded against one would be gradeable
	// by editing the answer.
	for _, source := range world.FileSources {
		fmt.Fprintf(&out, `
  - name: %s
    kind: file
    backend: local
    root: %s
    read_only: true
    max_list_page_size: 25
    capabilities:
      files.list: true
      files.read: true
      files.write: false
      files.delete: false
      files.watch: false
`, source.Name, source.Root)
	}
	return out.String()
}

// Using a fixed Monday keeps generated files byte-identical for a given
// seed. The loader moves the DDL date columns to the demo day on first boot.
var worldAnchor = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func worldSeed(world worldSpec) seedFixture {
	rng := rand.New(rand.NewSource(world.Seed))
	f := seedFixture{UserID: "world-seed", Role: "user", Anchor: worldAnchor.Format(time.DateOnly)}
	for _, table := range world.Tables {
		f.Batches = append(f.Batches, seedBatch{Table: table.Name, Rows: renderWorldRows(rng, world, table)})
	}
	return f
}

func renderWorldRows(rng *rand.Rand, world worldSpec, table worldTable) []map[string]any {
	parentRows := 0
	for _, candidate := range world.Tables {
		if candidate.Name == table.Parent {
			parentRows = candidate.RowCount
		}
	}
	rows := make([]map[string]any, 0, table.RowCount)
	for index := 1; index <= table.RowCount; index++ {
		fields := make(map[string]any, len(table.Columns))
		for _, column := range table.Columns {
			// Core determines batch columns from row one. Keep intentional
			// nullable gaps explicit even when the first row has one.
			fields[column.Name] = worldValue(rng, table, column, index, parentRows)
		}
		rows = append(rows, fields)
	}
	return rows
}

func worldValue(rng *rand.Rand, table worldTable, column worldColumn, index, parentRows int) any {
	switch {
	case column.Name == "id":
		return index
	case column.Ref != nil:
		// An imported schema can point at several parents from one table, so the
		// target is carried per column rather than per table.
		if column.Ref.Rows <= 0 {
			return 1
		}
		return 1 + rng.Intn(column.Ref.Rows)
	case strings.HasSuffix(column.Name, "_id") && table.Parent != "":
		if parentRows <= 0 {
			return 1
		}
		return 1 + rng.Intn(parentRows)
	case column.Name == table.Label:
		label := worldLabel(rng, table.Name, index)
		if column.Unique {
			// A unique column cannot risk two rows drawing the same name; the
			// row number makes it certain rather than probable.
			label = fmt.Sprintf("%s %d", label, index)
		}
		return label
	case len(column.Values) != 0:
		// A nullable column with a closed set is left unset on some rows, which
		// is what makes counting rows and counting values different questions.
		if column.Nullable && rng.Intn(3) == 0 {
			return nil
		}
		return column.Values[rng.Intn(len(column.Values))]
	case strings.HasPrefix(column.Type, "Bigint"):
		if column.Nullable && rng.Intn(2) == 0 {
			return nil
		}
		return 100 + rng.Intn(90000)
	case strings.HasPrefix(column.Type, "TimestampWithTimeZone"), strings.HasPrefix(column.Type, "Timestamp"):
		return fmt.Sprintf("%sT%02d:%02d:00Z", worldAnchor.AddDate(0, 0, -rng.Intn(180)).Format(time.DateOnly), rng.Intn(24), rng.Intn(60))
	case strings.HasPrefix(column.Type, "Date"):
		return worldAnchor.AddDate(0, 0, -rng.Intn(180)).Format(time.DateOnly)
	case strings.HasPrefix(column.Type, "Boolean"):
		if rng.Intn(2) == 0 {
			return false
		}
		return true
	case strings.HasPrefix(column.Type, "Numeric"), strings.HasPrefix(column.Type, "Decimal"),
		strings.HasPrefix(column.Type, "Real"), strings.HasPrefix(column.Type, "Float"),
		strings.HasPrefix(column.Type, "Double"):
		if column.Nullable && rng.Intn(2) == 0 {
			return nil
		}
		return float64(rng.Intn(9000)*100+rng.Intn(100)) / 100
	case strings.HasPrefix(column.Type, "Int"):
		if column.Nullable && rng.Intn(2) == 0 {
			return nil
		}
		return 1 + rng.Intn(9000)
	case column.Nullable:
		if rng.Intn(3) != 0 {
			return nil
		}
		return "recorded by operations"
	default:
		return fmt.Sprintf("value-%d", index)
	}
}

// worldNameParts is the vocabulary synthetic names are drawn from.
//
// It must share nothing with the shipped demos. A clone's whole promise is that
// no real value crosses over, and the way anyone checks that is to grep the
// output for a name they recognise — so a synthetic name that collides with a
// real one produces a false alarm at exactly the moment someone is auditing.
// Four of these were originally lifted from the demo's own accounts, which is
// how that was found.
var worldNameParts = []string{
	"Northwind", "Stonebridge", "Falconridge", "Hollowmere", "Blackpine", "Evergate",
	"Silverbrook", "Brackenfield", "Redcedar", "Fairmount", "Longwater", "Ashford",
	"Kingsway", "Thornbury", "Westmoor", "Calder", "Draycott", "Pellham",
}

func worldLabel(rng *rand.Rand, table string, index int) string {
	if strings.Contains(table, "shipment") || strings.Contains(table, "order") ||
		strings.Contains(table, "claim") || strings.Contains(table, "appointment") ||
		strings.Contains(table, "return") || strings.Contains(table, "consignment") {
		return fmt.Sprintf("%s-%04d", strings.ToUpper(singular(table))[:3], 1000+index)
	}
	part := worldNameParts[rng.Intn(len(worldNameParts))]
	suffixes := []string{"Group", "Holdings", "Partners", "Works", "Collective", "Industries"}
	return fmt.Sprintf("%s %s", part, suffixes[rng.Intn(len(suffixes))])
}

// writeWorld lays the project out on disk.
func writeWorld(world worldSpec, directory string) error {
	if entries, err := os.ReadDir(directory); err == nil && len(entries) != 0 {
		return fmt.Errorf("%s is not empty; generated worlds are written to a fresh directory", directory)
	}
	data, err := json.MarshalIndent(worldSeed(world), "", "  ")
	if err != nil {
		return fmt.Errorf("encode world seed: %w", err)
	}
	files := map[string]string{
		"schema-ddl/app.ddl": renderWorldDDL(world),
		"seed/app.json":      string(data) + "\n",
		"README.md":          renderWorldReadme(world),
	}
	for _, source := range world.FileSources {
		for _, file := range source.Files {
			files[filepath.Join(source.Root, file.Name)] = file.Contents
		}
	}
	for name, contents := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func renderWorldReadme(world worldSpec) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\nA generated GraphJin world: domain %s, seed %d.\n\n",
		world.Name, world.Domain, world.Seed)
	out.WriteString("Regenerate exactly:\n\n```bash\ndeeporg env new-world " +
		worldRegenerateFlags(world) + fmt.Sprintf(" --tables %d", len(world.Tables)))
	if len(world.Applied) != 0 {
		out.WriteString(" --pathologies " + strings.Join(world.Applied, ","))
	}
	out.WriteString("\n```\n\n")
	fmt.Fprintf(&out, "## Tables\n\n")
	for _, table := range world.Tables {
		fmt.Fprintf(&out, "- `%s` (%d rows)", table.Name, table.RowCount)
		if table.Parent != "" {
			fmt.Fprintf(&out, " → `%s`", table.Parent)
		}
		out.WriteString("\n")
	}
	if len(world.Applied) != 0 {
		out.WriteString("\n## Deliberate awkwardness\n\nReal schemas are hard in specific ways. " +
			"This world was asked to be hard in these:\n\n")
		for _, name := range world.Applied {
			fmt.Fprintf(&out, "- **%s** — %s\n", name, pathologyDescription(name))
		}
	}
	out.WriteString("\n## Use\n\n```bash\ndeeporg eval create --path . --writable --scale 300 --composition coverage\ndeeporg env serve --path . --suite eval/suite.yml --pool 4\n```\n")
	return out.String()
}

func pathologyDescription(name string) string {
	switch name {
	case PathologyDistractorColumns:
		return "a column one word away from the one that matters, so the right choice needs the catalog rather than the name"
	case PathologySynonymCollision:
		return "one word meaning two things in one schema, with nothing marking which is which"
	case PathologyLegacyColumns:
		return "a column that looks authoritative and is stale, so answering from it is wrong and nothing flags it"
	case PathologyNullableGaps:
		return "fields unset on some rows, so counting rows and counting values are different questions"
	}
	return ""
}
