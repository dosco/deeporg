package serv

import (
	"fmt"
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

func storeStatement(kind, schema string, doc core.Document) core.StoreStatement {
	return storeCompilerFor(kind, schema).PrepareDocument(doc)
}

func (d *workspaceDirectory) statement(doc core.Document) core.StoreStatement {
	return storeStatement(d.dbType, d.schema, doc)
}

// Collected only during package initialization so every fixed statement can
// be compiled for each supported database in TestStoreGraphQLDocuments.
var fixedStoreDocuments []core.Document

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
	fixedStoreDocuments = append(fixedStoreDocuments, doc)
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
	return storeStatement(st.dbType, st.schema, doc)
}

// Fixed row operations are built once from trusted schema identifiers.
func mustStoreRows(q gql.RowQuery) core.Document {
	doc, err := q.Build()
	if err != nil {
		panic(err)
	}
	fixedStoreDocuments = append(fixedStoreDocuments, doc)
	return doc
}

func rowParams(cols ...storeColumn) []gql.Argument {
	args := make([]gql.Argument, len(cols))
	for i, c := range cols {
		args[i] = gql.Set(c, gql.Param(fmt.Sprintf("v%d", i+1)))
	}
	return args
}

func rowField(alias string, col storeColumn) gql.FieldBuilder {
	return gql.Field(col).Arg("from", gql.Enum(alias))
}

func rowExpression(name string, expr any) gql.FieldBuilder {
	return gql.Field(name).Arg("expr", expr)
}

func rowCase(yes, no any, when ...gql.Argument) any {
	return gql.Object(gql.Arg("case", gql.Object(
		gql.Arg("when", gql.Object(when...)), gql.Arg("then", yes), gql.Arg("else", no))))
}

func insertColumns(table gql.Table, cols ...storeColumn) gql.RowQuery {
	return gql.Rows(table).Insert(rowParams(cols...)...)
}

func rowCoalesce(values ...any) any {
	return gql.Object(gql.Arg("coalesce", gql.List(values...)))
}
