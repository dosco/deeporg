package agent

import (
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Files are immutable references. The service owns their bytes and authorizes
// each fetch against the revision containing the reference.
type DocumentFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int    `json:"size"`
}

type DocumentRecords struct {
	Columns []RecordColumn `json:"columns"`
	Rows    []RecordRow    `json:"rows"`
	Views   []RecordView   `json:"views"`
}
type RecordColumn struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Options []RecordOption `json:"options,omitempty"`
}
type RecordOption struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}
type RecordRow struct {
	ID    string                `json:"id"`
	Cells map[string]RecordCell `json:"cells"`
}
type RecordCell struct {
	Text   string         `json:"text,omitempty"`
	Member string         `json:"member,omitempty"`
	Tags   []string       `json:"tags,omitempty"`
	Files  []DocumentFile `json:"files,omitempty"`
}
type RecordView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Layout     string   `json:"layout"`
	Filter     string   `json:"filter,omitempty"`
	Value      string   `json:"value,omitempty"`
	Sort       string   `json:"sort,omitempty"`
	Descending bool     `json:"descending,omitempty"`
	Hidden     []string `json:"hidden,omitempty"`
}

var recordRequest = regexp.MustCompile(`(?i)editable table|interactive table|kanban|airtable|notion|record table|gallery view`)

const recordContract = `For an editable table owned by the document, use a put block like {"id":"tasks","title":"Tasks","kind":"records","records":{"columns":[{"id":"task","type":"text","name":"Task"},{"id":"status","type":"tags","name":"Status","options":[{"name":"Open","color":"blue"}]}],"rows":[{"id":"r1","cells":{"task":{"text":"Review"},"status":{"tags":["Open"]}}}],"views":[{"id":"all","name":"All tasks","layout":"table"}]}}. Each view has layout table or gallery and may have filter (column ID) plus value (substring), sort (column ID), descending (boolean), hidden (column IDs). Column types are text, number, date (YYYY-MM-DD), checkbox ("true" or "false"), person (name), all with string text values, tags (gray, blue, green, purple, yellow, red, orange, pink), or files. Preserve unchanged IDs, members and file references. Never invent an upload or a member ID. Users add files and images in the document. Use query tables for live data.`

var fileID = regexp.MustCompile("^[0-9a-f]{32}$")
var memberID = regexp.MustCompile("^[1-9][0-9]{0,18}$")

func (f DocumentFile) Valid() bool {
	if !fileID.MatchString(f.ID) || strings.TrimSpace(f.Name) == "" || len(f.Name) > 255 || strings.ContainsAny(f.Name, "/\\\r\n\x00") || f.Size < 1 || f.Size > 4<<20 {
		return false
	}
	switch f.Type {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "text/plain", "text/csv":
		return true
	}
	return false
}

func (d WorkDocument) Files() map[string]DocumentFile {
	files, _ := d.documentFiles()
	return files
}

func (d WorkDocument) documentFiles() (map[string]DocumentFile, bool) {
	files := map[string]DocumentFile{}
	for _, b := range d.Blocks {
		if b.Image != nil {
			if files[b.Image.ID].ID != "" {
				return nil, false
			}
			files[b.Image.ID] = *b.Image
		}
		if b.Records == nil {
			continue
		}
		for _, row := range b.Records.Rows {
			for _, cell := range row.Cells {
				for _, file := range cell.Files {
					if files[file.ID].ID != "" {
						return nil, false
					}
					files[file.ID] = file
				}
			}
		}
	}
	return files, true
}

func recordLabel(text string) bool { return len(text) <= 100 && strings.TrimSpace(text) != "" }

func (c RecordColumn) valid(cell RecordCell) bool {
	if len(cell.Text) > 2048 || c.Type != "person" && cell.Member != "" || c.Type != "files" && len(cell.Files) > 0 || c.Type != "tags" && len(cell.Tags) > 0 {
		return false
	}
	switch c.Type {
	case "text":
		return true
	case "person":
		return recordLabel(cell.Text) && (cell.Member == "" || memberID.MatchString(cell.Member))
	case "number":
		n, err := strconv.ParseFloat(cell.Text, 64)
		return err == nil && !strings.ContainsAny(cell.Text, "xXpP_") && n >= -1e15 && n <= 1e15
	case "date":
		_, err := time.Parse(time.DateOnly, cell.Text)
		return err == nil
	case "checkbox":
		return cell.Text == "true" || cell.Text == "false"
	case "tags":
		seen := map[string]bool{}
		for _, tag := range cell.Tags {
			if seen[tag] || !slices.ContainsFunc(c.Options, func(o RecordOption) bool { return o.Name == tag }) {
				return false
			}
			seen[tag] = true
		}
		return cell.Text == ""
	case "files":
		for _, f := range cell.Files {
			if !f.Valid() {
				return false
			}
		}
		return cell.Text == "" && len(cell.Files) <= 12
	}
	return false
}

func (t *DocumentRecords) validate() error {
	bad := errors.New("invalid record table, field or view")
	if t.Rows == nil || len(t.Columns) < 1 || len(t.Columns) > 24 || len(t.Rows) > 500 || len(t.Views) < 1 || len(t.Views) > 16 {
		return bad
	}
	columns := map[string]RecordColumn{}
	for _, c := range t.Columns {
		if !documentName.MatchString(c.ID) || columns[c.ID].ID != "" || !recordLabel(c.Name) || !slices.Contains([]string{"text", "number", "date", "checkbox", "person", "tags", "files"}, c.Type) || len(c.Options) > 48 || c.Type != "tags" && len(c.Options) > 0 {
			return bad
		}
		tags := map[string]bool{}
		for _, o := range c.Options {
			if !recordLabel(o.Name) || tags[o.Name] || !slices.Contains([]string{"gray", "blue", "green", "purple", "yellow", "red", "orange", "pink"}, o.Color) {
				return bad
			}
			tags[o.Name] = true
		}
		columns[c.ID] = c
	}
	rows := map[string]bool{}
	for _, r := range t.Rows {
		if !documentName.MatchString(r.ID) || rows[r.ID] || r.Cells == nil {
			return bad
		}
		rows[r.ID] = true
		for id, cell := range r.Cells {
			if !columns[id].valid(cell) {
				return bad
			}
		}
	}
	views := map[string]bool{}
	for _, v := range t.Views {
		if !documentName.MatchString(v.ID) || views[v.ID] || !recordLabel(v.Name) || (v.Layout != "table" && v.Layout != "gallery") ||
			v.Sort != "" && columns[v.Sort].ID == "" || v.Filter != "" && columns[v.Filter].ID == "" || (v.Filter == "") != (strings.TrimSpace(v.Value) == "") || len(v.Value) > 255 {
			return bad
		}
		views[v.ID] = true
		hidden := map[string]bool{}
		for _, id := range v.Hidden {
			if hidden[id] || columns[id].ID == "" {
				return bad
			}
			hidden[id] = true
		}
		if len(hidden) == len(columns) {
			return bad
		}
	}
	return nil
}

// Merge disjoint cell changes by stable row/column IDs. Concurrent schema or
// row changes require a new read rather than applying an edit at a new index.
func mergeRecords(base, draft, head *DocumentRecords) (*DocumentRecords, bool) {
	if base == nil || draft == nil || head == nil || !reflect.DeepEqual(base.Columns, draft.Columns) || !reflect.DeepEqual(base.Columns, head.Columns) ||
		!reflect.DeepEqual(base.Views, draft.Views) || len(base.Rows) != len(head.Rows) || len(draft.Rows) != len(base.Rows) {
		return nil, false
	}
	out := *head
	out.Rows = slices.Clone(head.Rows)
	for i, row := range base.Rows {
		if draft.Rows[i].ID != row.ID || head.Rows[i].ID != row.ID {
			return nil, false
		}
		out.Rows[i].Cells = maps.Clone(head.Rows[i].Cells)
		for _, c := range base.Columns {
			original, had := row.Cells[c.ID]
			value, has := draft.Rows[i].Cells[c.ID]
			if had == has && reflect.DeepEqual(original, value) {
				continue
			}
			if current, ok := head.Rows[i].Cells[c.ID]; ok != had || !reflect.DeepEqual(current, original) {
				return nil, false
			}
			if has {
				out.Rows[i].Cells[c.ID] = value
			} else {
				delete(out.Rows[i].Cells, c.ID)
			}
		}
	}
	return &out, true
}
