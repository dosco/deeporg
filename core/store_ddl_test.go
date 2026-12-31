package core

import (
	"strings"
	"testing"
)

func TestStoreDDLKeysAndQualification(t *testing.T) {
	ddl := []byte(`
		type parent {
			id: Bigint @id @generated
			email: Varchar! @type(args: "64") @unique
		}
		type child
			@primaryKey(columns: "owner,seq")
			@foreignKey(columns: "owner", table: "parent", references: "id", onDelete: "cascade")
			@index(name: "by_ref", columns: "ref,owner", mysqlPrefix: "ref", unique:true) {
			owner: Bigint!
			seq: Integer! @default(value: "1")
			ref: Text! @mysql(type: "VARCHAR(512)")
		}
	`)
	for _, test := range []struct{ kind, parent, generated, index string }{
		{"postgres", `"a""b"."parent"`, "BIGSERIAL PRIMARY KEY", `("ref", "owner")`},
		{"sqlite", `"a""b_parent"`, "INTEGER PRIMARY KEY AUTOINCREMENT", `("ref", "owner")`},
		{"mysql", "`a\"b_parent`", "BIGINT AUTO_INCREMENT PRIMARY KEY", "(`ref`(191), `owner`)"},
		{"mariadb", "`a\"b_parent`", "BIGINT AUTO_INCREMENT PRIMARY KEY", "(`ref`(191), `owner`)"},
	} {
		t.Run(test.kind, func(t *testing.T) {
			plans, err := CompileStoreDDL(test.kind, `a"b`, ddl)
			if err != nil || len(plans) != 2 {
				t.Fatalf("compile: %v, %v", plans, err)
			}
			parent, child := plans[0], plans[1]
			if parent.Qualified != test.parent || !strings.Contains(parent.Create, test.generated) || !strings.Contains(parent.Create, "VARCHAR(64) NOT NULL UNIQUE") {
				t.Fatal(parent.Create)
			}
			if !strings.Contains(child.Create, "PRIMARY KEY (") || !strings.Contains(child.Create, "REFERENCES "+test.parent) || !strings.Contains(child.Create, "ON DELETE CASCADE") {
				t.Fatal(child.Create)
			}
			if len(child.Columns) != 3 || !strings.Contains(child.Columns[1].SQL, "NOT NULL DEFAULT 1") {
				t.Fatal(child.Columns)
			}
			if len(child.Indexes) != 1 || !strings.HasPrefix(child.Indexes[0].SQL, "CREATE UNIQUE INDEX ") || !strings.HasSuffix(child.Indexes[0].SQL, test.index) {
				t.Fatal(child.Indexes)
			}
		})
	}
}

func TestStoreDDLRejectsInvalidDefinitions(t *testing.T) {
	for _, ddl := range []string{
		`type bad { id: Text @id @generated }`,
		`type bad @index(name:"broken", columns:"missing") { id: Text @id }`,
		`type bad @foreignKey(columns:"id",table:"other", references:"id,name") { id: Text @id }`,
		`type bad @unknown(columns:"id") { id: Text @id }`,
	} {
		if _, err := CompileStoreDDL("sqlite", "store", []byte(ddl)); err == nil {
			t.Errorf("accepted %s", ddl)
		}
	}
}

func TestStoreDDLJournalUsesPhysicalTableName(t *testing.T) {
	ddl := []byte(`
		type records { id: Bigint @id }
		type _gj_revision_records
			@foreignKey(columns:"id", table:"records", references:"id", onDelete:"cascade") {
			change: Bigint @id
			id: Bigint!
		}
	`)
	for _, kind := range []string{"postgres", "sqlite", "mysql", "mariadb"} {
		plans, err := CompileStoreDDL(kind, "tenant", ddl)
		if err != nil || len(plans) != 2 {
			t.Fatalf("%s: %v", kind, err)
		}
		base, journal := plans[0], plans[1]
		if journal.Physical != "_gj_revision_"+base.Physical || !strings.Contains(journal.Create, "REFERENCES "+base.Qualified) {
			t.Errorf("%s: %s", kind, journal.Create)
		}
	}
}
