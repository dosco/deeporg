package qcode

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

func TestMutationPlanChecksRelatedTablePermissions(t *testing.T) {
	info := sdata.NewDBInfo("postgres", 0, "public", "ops", []sdata.DBColumn{
		{Schema: "public", Table: "projects", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "tickets", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "tickets", Name: "status", Type: "text"},
	}, nil, nil)
	schema, err := sdata.NewDBSchema(info, nil)
	if err != nil {
		t.Fatal(err)
	}
	compiler, err := NewCompiler(schema, Config{})
	if err != nil {
		t.Fatal(err)
	}
	const role = "operations_analyst"
	if err := compiler.AddRole(role, "public", "tickets", TRConfig{
		Insert: InsertConfig{Block: true}, Upsert: UpsertConfig{Block: true}, Delete: DeleteConfig{Block: true},
		Update: UpdateConfig{Columns: []string{"status"}, Filters: []string{`{id: {gt: 10}}`}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		kind MType
		want string
	}{
		{"update", MTUpdate, ""},
		{"insert", MTInsert, "Insert blocked: tickets"},
		{"upsert", MTUpsert, "Upsert blocked: tickets"},
		{"delete", MTDelete, "Delete blocked: tickets"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan := &QCode{SType: QTUpdate, Mutates: []Mutate{
				{ParentID: -1, Type: tt.kind, Ti: sdata.DBTable{Schema: "public", Name: "projects"}},
				{ParentID: 0, Type: tt.kind, Ti: sdata.DBTable{Schema: "public", Name: "tickets"}},
			}}
			err := compiler.checkMutationPermissions(plan, role)
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("wanted %q, got %v", tt.want, err)
			}
			if tt.kind == MTUpdate && (plan.Mutates[0].Where.Exp != nil || plan.Mutates[1].Where.Exp == nil || !plan.Mutates[1].WritesTable) {
				t.Fatal("the child table's row policy was not included in its write")
			}
		})
	}
	plan := &QCode{SType: QTUpdate, Mutates: []Mutate{
		{ParentID: 0, Type: MTUpdate, Ti: sdata.DBTable{Schema: "public", Name: "tickets"},
			Cols: []MColumn{{Col: sdata.DBColumn{Name: "id"}}}},
	}}
	if err := compiler.checkMutationPermissions(plan, role); err == nil || !strings.Contains(err.Error(), "column blocked: tickets.id") {
		t.Fatalf("nested write to a restricted column resolved to %v", err)
	}
}
