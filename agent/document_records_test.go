package agent

import (
	"strings"
	"testing"
)

func recordBlock(title, state string) DocumentBlock {
	return DocumentBlock{ID: "requests", Kind: "records", Title: "Queue", Records: &DocumentRecords{
		Columns: []RecordColumn{{ID: "name", Name: "Name", Type: "text"}, {ID: "state", Name: "State", Type: "tags", Options: []RecordOption{{Name: "New", Color: "blue"}, {Name: "Done", Color: "green"}}}},
		Rows:    []RecordRow{{ID: "first", Cells: map[string]RecordCell{"name": {Text: title}, "state": {Tags: []string{state}}}}},
		Views:   []RecordView{{ID: "all", Name: "All", Layout: "table"}, {ID: "gallery", Name: "Gallery", Layout: "gallery", Filter: "state", Value: "New", Sort: "name", Hidden: []string{"state"}}},
	}}
}

func TestDocumentRecords(t *testing.T) {
	base := WorkDocument{DocumentRef: DocumentRef{ID: "doc", Revision: 1}, Title: "Desk", Blocks: []DocumentBlock{recordBlock("Fix", "New")}}
	apply := func(name, tag string) WorkDocument {
		t.Helper()
		out, err := base.Apply(DocumentPatch{Put: []DocumentBlock{recordBlock(name, tag)}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	first, second := apply("Login", "New"), apply("Fix", "Done")
	merged, err := RebaseDocument(base, first, second)
	if err != nil {
		t.Fatal(err)
	}
	cells := merged.Blocks[0].Records.Rows[0].Cells
	if cells["name"].Text != "Login" || cells["state"].Tags[0] != "Done" {
		t.Fatal(cells)
	}
	if _, err := RebaseDocument(base, first, apply("Billing", "New")); err == nil {
		t.Fatal("overwritten concurrent edit")
	}
	for _, change := range []func(*DocumentRecords){
		func(r *DocumentRecords) { r.Columns[1].ID = "name" },
		func(r *DocumentRecords) { r.Rows = append(r.Rows, r.Rows[0]) },
		func(r *DocumentRecords) { r.Rows = nil },
		func(r *DocumentRecords) { r.Columns[1].Options[0].Color = "javascript" },
		func(r *DocumentRecords) { r.Rows[0].Cells["state"] = RecordCell{Tags: []string{"Unknown"}} },
		func(r *DocumentRecords) { r.Views[1].Hidden = []string{"name", "state"} },
		func(r *DocumentRecords) { r.Rows[0].Cells["name"] = RecordCell{Member: "123"} },
		func(r *DocumentRecords) { r.Views[1].Sort = "gone" },
	} {
		b := recordBlock("Printer", "New")
		change(b.Records)
		if _, err := base.Apply(DocumentPatch{Put: []DocumentBlock{b}}, nil); err == nil {
			t.Fatalf("accepted invalid table %+v", b.Records)
		}
	}
	file := DocumentFile{ID: strings.Repeat("a", 32), Name: "desk.png", Size: 128, Type: "image/png"}
	image := DocumentBlock{ID: "photo", Title: "Desk", Kind: "image", Image: &file}
	if _, err := base.Apply(DocumentPatch{Put: []DocumentBlock{image}}, nil); err != nil {
		t.Fatal(err)
	}
	other := image
	other.ID = "copy"
	if _, err := base.Apply(DocumentPatch{Put: []DocumentBlock{image, other}}, nil); err == nil {
		t.Fatal("accepted duplicate file")
	}
	file.Type = "application/pdf"
	if _, err := base.Apply(DocumentPatch{Put: []DocumentBlock{image}}, nil); err == nil {
		t.Fatal("accepted PDF as image")
	}
}
