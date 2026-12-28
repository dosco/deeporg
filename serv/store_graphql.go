package serv

import (
	"fmt"
	"strings"
	"sync"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

//go:generate go run ./internal/storecols/generate

// Private bootstrap, identity and coordination tables must stay outside the
// application's schema. Only service-owned documents may use this compiler.
var storeCompilers sync.Map

func storeCompilerFor(kind, schema string) *core.StoreCompiler {
	kind = normalizeDBType(kind)
	key := [2]string{kind, schema}
	v, ok := storeCompilers.Load(key)
	if !ok {
		v, _ = storeCompilers.LoadOrStore(key, sync.OnceValue(func() *core.StoreCompiler {
			var plans []core.StoreTableDDL
			for _, group := range storeschema.Names() {
				if group == "anchor" || group == "metadata" && (schema != "" || kind != "sqlite") {
					continue
				}
				tables, err := storePlans(kind, schema, group)
				if err != nil {
					panic(fmt.Errorf("compile store group %s: %w", group, err))
				}
				if kind == "sqlite" && group == "receipt" {
					tables[0].Qualified = "main." + tables[0].Qualified
				}
				plans = append(plans, tables...)
			}
			return core.NewStoreCompiler(kind, plans)
		}))
	}
	return v.(func() *core.StoreCompiler)()
}

func storeGraphQL(kind, schema, doc string) core.StoreStatement {
	return storeCompilerFor(kind, schema).Prepare(doc)
}

// Only use at package initialization for fixed, service-owned statements.
// The caller passes all row data to Row, Query or Exec at execution time.
func mustStoreDocument(query gql.Query) core.Document {
	doc, values, err := query.Build()
	if err != nil {
		panic(err)
	}
	if len(values) != 0 {
		panic("store documents require positional parameters")
	}
	return doc
}

type storeColumn interface{ ColumnName() string }

// storeBindings assigns $v1, $v2, ... in the order of the Exec arguments.
func storeBindings(cols ...storeColumn) gql.Bindings {
	b := make(gql.Bindings, len(cols))
	for i, c := range cols {
		b[c.ColumnName()] = gql.Param(fmt.Sprintf("v%d", i+1))
	}
	return b
}

func (st *sqlAuthStore) statement(doc core.Document) core.StoreStatement {
	return storeCompilerFor(st.dbType, st.schema).PrepareDocument(doc)
}

func (d *workspaceDirectory) gql(doc string) core.StoreStatement {
	return storeGraphQL(d.dbType, d.schema, doc)
}

func (st *sqlAuthStore) gql(doc string) core.StoreStatement {
	return storeGraphQL(st.dbType, st.schema, doc)
}

// Columns and table names here are trusted schema constants. Row values are
// always bound separately, including when batching audit or metadata rows.
func storeObject(columns []string, start int) string {
	fields := make([]string, len(columns))
	for i, col := range columns {
		fields[i] = fmt.Sprintf("%s: $v%d", col, start+i)
	}
	return "{" + strings.Join(fields, ", ") + "}"
}

func storeBatchInsert(table string, columns []string, count int) string {
	rows := make([]string, count)
	for i := range rows {
		rows[i] = storeObject(columns, 1+i*len(columns))
	}
	return "mutation { " + table + "(insert: [" + strings.Join(rows, ", ") + "]) { affected_rows } }"
}
