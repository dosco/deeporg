package qcode

import (
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// TestSelectDatabaseField verifies that Select has a Database field.
func TestSelectDatabaseField(t *testing.T) {
	sel := Select{
		Table:    "users",
		Database: "analytics",
	}

	if sel.Database != "analytics" {
		t.Errorf("Database = %q, want %q", sel.Database, "analytics")
	}
}

// TestSkipTypeDatabaseJoin verifies SkipTypeDatabaseJoin is defined correctly.
func TestSkipTypeDatabaseJoin(t *testing.T) {
	// Verify SkipTypeDatabaseJoin has a reasonable value (not 0 which is SkipTypeNone)
	if SkipTypeDatabaseJoin == SkipTypeNone {
		t.Error("SkipTypeDatabaseJoin should not equal SkipTypeNone")
	}

	// Verify it's distinct from other skip types
	types := []SkipType{
		SkipTypeNone,
		SkipTypeUserNeeded,
		SkipTypeBlocked,
		SkipTypeDrop,
		SkipTypeRemote,
	}

	for _, st := range types {
		if st == SkipTypeDatabaseJoin {
			t.Errorf("SkipTypeDatabaseJoin should be distinct from %v", st)
		}
	}
}

// TestSkipTypeDatabaseJoinString verifies String() for SkipTypeDatabaseJoin.
func TestSkipTypeDatabaseJoinString(t *testing.T) {
	s := SkipTypeDatabaseJoin.String()
	if s != "SkipTypeDatabaseJoin" {
		t.Errorf("SkipTypeDatabaseJoin.String() = %q, want %q", s, "SkipTypeDatabaseJoin")
	}
}

// TestQCodeSelectsWithDatabaseField verifies QCode Selects can use Database field.
func TestQCodeSelectsWithDatabaseField(t *testing.T) {
	qc := &QCode{
		Selects: []Select{
			{Table: "users", Database: "main"},
			{Table: "orders", Database: "analytics"},
			{Table: "products", Database: ""}, // default
		},
	}

	if qc.Selects[0].Database != "main" {
		t.Errorf("Selects[0].Database = %q, want %q", qc.Selects[0].Database, "main")
	}
	if qc.Selects[1].Database != "analytics" {
		t.Errorf("Selects[1].Database = %q, want %q", qc.Selects[1].Database, "analytics")
	}
	if qc.Selects[2].Database != "" {
		t.Errorf("Selects[2].Database = %q, want empty", qc.Selects[2].Database)
	}
}

// TestSkipRenderWithDatabaseJoin verifies SkipRender can be set to SkipTypeDatabaseJoin.
func TestSkipRenderWithDatabaseJoin(t *testing.T) {
	sel := Select{
		Field: Field{
			SkipRender: SkipTypeDatabaseJoin,
		},
		Table:    "orders",
		Database: "analytics",
	}

	if sel.SkipRender != SkipTypeDatabaseJoin {
		t.Errorf("SkipRender = %v, want %v", sel.SkipRender, SkipTypeDatabaseJoin)
	}
}

// TestMixedSkipTypes verifies different skip types can coexist.
func TestMixedSkipTypes(t *testing.T) {
	selects := []Select{
		{Field: Field{SkipRender: SkipTypeNone}},
		{Field: Field{SkipRender: SkipTypeRemote}},
		{Field: Field{SkipRender: SkipTypeDatabaseJoin}},
		{Field: Field{SkipRender: SkipTypeUserNeeded}},
	}

	// Count each type
	counts := make(map[SkipType]int)
	for _, sel := range selects {
		counts[sel.SkipRender]++
	}

	if counts[SkipTypeNone] != 1 {
		t.Errorf("SkipTypeNone count = %d, want 1", counts[SkipTypeNone])
	}
	if counts[SkipTypeRemote] != 1 {
		t.Errorf("SkipTypeRemote count = %d, want 1", counts[SkipTypeRemote])
	}
	if counts[SkipTypeDatabaseJoin] != 1 {
		t.Errorf("SkipTypeDatabaseJoin count = %d, want 1", counts[SkipTypeDatabaseJoin])
	}
}

// TestSelectFieldsForDatabaseJoin verifies a Select configured for DB join.
func TestSelectFieldsForDatabaseJoin(t *testing.T) {
	// A typical cross-database child select
	sel := Select{
		Field: Field{
			ID:         1,
			ParentID:   0,
			FieldName:  "orders",
			SkipRender: SkipTypeDatabaseJoin,
		},
		Table:    "orders",
		Database: "analytics",
	}

	if sel.ParentID != 0 {
		t.Errorf("ParentID = %d, want 0", sel.ParentID)
	}
	if sel.Database != "analytics" {
		t.Errorf("Database = %q, want %q", sel.Database, "analytics")
	}
	if sel.SkipRender != SkipTypeDatabaseJoin {
		t.Errorf("SkipRender = %v, want %v", sel.SkipRender, SkipTypeDatabaseJoin)
	}
}

// TestSelectTiDatabaseField verifies Ti.Database is accessible.
func TestSelectTiDatabaseField(t *testing.T) {
	sel := Select{
		Table:    "orders",
		Database: "analytics",
		Ti: sdata.DBTable{
			Name:     "orders",
			Database: "analytics",
		},
	}

	if sel.Ti.Database != "analytics" {
		t.Errorf("Ti.Database = %q, want %q", sel.Ti.Database, "analytics")
	}
}

func TestCompileDatabaseJoinPreservesSelection(t *testing.T) {
	op, err := graph.Parse([]byte(`query Orders {
		users { reserved: id buyer: orders(where: {total: {gt: $minimum}}, limit: 2) { key: id lines { sku } } }
	}`))
	if err != nil {
		t.Fatal(err)
	}
	qc := &QCode{Selects: []Select{{Fields: []Field{{FieldName: "__gj_db_join_1"}}}}}
	sel := Select{
		Field: Field{ID: 1, ParentID: 0, FieldName: "buyer"},
		Table: "orders",
		Ti:    sdata.DBTable{Name: "orders", Database: "analytics"},
		Rel: sdata.DBRel{
			Type:  sdata.RelDatabaseJoin,
			Left:  sdata.DBRelLeft{Col: sdata.DBColumn{Name: "id"}},
			Right: sdata.DBRelRight{Col: sdata.DBColumn{Name: "order_id"}},
		},
	}
	if err := (&Compiler{}).compileDatabaseJoin(qc, &op, &sel, op.Fields[2]); err != nil {
		t.Fatal(err)
	}
	if sel.DatabaseJoin.Marker != "__gj_db_join_1_" || qc.Selects[0].Fields[1].Col.Name != "order_id" ||
		sel.Database != "analytics" || sel.SkipRender != SkipTypeDatabaseJoin {
		t.Fatalf("join selector %+v, parent fields %+v", sel, qc.Selects[0].Fields)
	}
	fields := sel.DatabaseJoin.Operation.Fields
	if len(fields) != 4 || fields[0].Alias != "buyer" || len(fields[0].Args) != 3 ||
		fields[0].Args[0].Val.Children[0].Children[0].Val != "minimum" ||
		fields[0].Args[2].Val.Children[0].Children[0].Val != DatabaseJoinBinding ||
		fields[1].Alias != "key" || fields[3].Name != "sku" || fields[3].ParentID != 2 {
		t.Fatalf("child plan lost part of the selection: %+v", fields)
	}
	if len(op.Fields[2].Args) != 2 {
		t.Fatal("compiling the join modified the original AST")
	}
}
