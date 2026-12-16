package qcode_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
	"github.com/dosco/graphjin/core/v3/internal/sdata"
)

// Unknown SCALAR keys in mutation input used to be silently dropped while
// unknown object keys errored. A benchmark episode inserted a payment with
// created_at (the real column is recorded_at): the key vanished, the insert
// proceeded, and the failure surfaced two steps later as a NOT NULL
// constraint the model could not map back to its mistake. Unknown scalar
// keys now error at compile with the column named, exactly like object keys.

func strictMutationCompiler(t *testing.T) *qcode.Compiler {
	t.Helper()
	qc, err := qcode.NewCompiler(dbs, qcode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"products", "comments"} {
		if err := qc.AddRole("user", "public", table, qcode.TRConfig{
			Insert: qcode.InsertConfig{},
			Update: qcode.UpdateConfig{},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return qc
}

func TestMutationUnknownScalarColumnErrors(t *testing.T) {
	qc := strictMutationCompiler(t)

	// Inline insert input.
	_, err := qc.Compile([]byte(`mutation { products(insert: { id: 1, name: "a", zzz_missing: "x" }) { id } }`), nil, "user", "")
	if err == nil || !strings.Contains(err.Error(), "zzz_missing") {
		t.Fatalf("unknown scalar insert key must error naming the column, got: %v", err)
	}

	// Inline update input.
	_, err = qc.Compile([]byte(`mutation { products(where: { id: { eq: 1 } }, update: { pricee: 10 }) { id } }`), nil, "user", "")
	if err == nil || !strings.Contains(err.Error(), "pricee") {
		t.Fatalf("unknown scalar update key must error naming the column, got: %v", err)
	}

	// Variable-bound insert data flows through the same map.
	vars := map[string]json.RawMessage{"data": json.RawMessage(`{"id": 1, "name": "a", "zzz_missing": "x"}`)}
	_, err = qc.Compile([]byte(`mutation ($data: json) { products(insert: $data) { id } }`), vars, "user", "")
	if err == nil || !strings.Contains(err.Error(), "zzz_missing") {
		t.Fatalf("unknown scalar key in variable data must error, got: %v", err)
	}

	// A valid insert still compiles.
	if _, err := qc.Compile([]byte(`mutation { products(insert: { id: 1, name: "a", price: 10 }) { id } }`), nil, "user", ""); err != nil {
		t.Fatalf("valid insert regressed: %v", err)
	}
}

func TestMutationKeywordAndRelationshipKeysStillCompile(t *testing.T) {
	qc := strictMutationCompiler(t)

	// The scalar `find` keyword steers recursive relationship inserts and must
	// never be mistaken for a column.
	if _, err := qc.Compile([]byte(`mutation { comments(insert: { id: 1002, body: "hi", comments: { find: "children", id: 1003, body: "child" } }) { id } }`), nil, "user", ""); err != nil {
		t.Fatalf("recursive find insert regressed: %v", err)
	}

	// Object-valued relationship keys keep flowing to the nested compiler.
	if _, err := qc.Compile([]byte(`mutation { products(insert: { id: 2, name: "b", price: 5, user: { connect: { id: 4 } } }) { id } }`), nil, "user", ""); err != nil {
		t.Fatalf("nested connect regressed: %v", err)
	}

	// Unknown OBJECT keys keep their historical rejection.
	if _, err := qc.Compile([]byte(`mutation { products(insert: { id: 3, name: "c", price: 5, wormhole: { id: 9 } }) { id } }`), nil, "user", ""); err == nil {
		t.Fatal("unknown object key must still error")
	}
}

func TestMalformedMutationInput(t *testing.T) {
	qc := strictMutationCompiler(t)
	for _, tc := range []struct{ name, gql, data, want string }{
		{"duplicate root", `products(id: 1, update: $data)`, `{"products":{"name":"new"}}`, "remove the outer"},
		{"empty update", `products(id: 1, update: $data)`, `{}`, "no columns"},
		{"inline empty update", `products(id: 1, update: {})`, "", "no columns"},
		{"scalar update", `products(id: 1, update: $data)`, `42`, "object"},
		{"empty insert list", `products(insert: $data)`, `[]`, "empty"},
		{"bad insert row", `products(insert: $data)`, `[{"id":1},false]`, "row 2"},
		{"discarded field", `products(insert: $data)`, `[{"id":1},{"id":2,"name":"later"}]`, `row 2 sets "name"`},
		{"nested empty list", `products(insert: $data)`, `{"name":"ok","user":[]}`, "empty"},
		{"missing nested where", `users(id: 1, update: $data)`, `{"full_name":"new","products":{"name":"changed"}}`, "where"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := map[string]json.RawMessage{"data": json.RawMessage(tc.data)}
			_, err := qc.Compile([]byte("mutation { "+tc.gql+" { id } }"), vars, "user", "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSavedMutationRowShapes(t *testing.T) {
	compiler := strictMutationCompiler(t)
	for _, tc := range []struct {
		name, gql, example, data, want string
	}{
		{"nested fields", "users(insert: $data)", `{"id":1,"products":[{"name":"one"}]}`,
			`{"id":3,"products":[{"name":"tea"},{"name":"pear","unknown":4}]}`, "unknown"},
		{"nested list", "users(insert: $data)", `{"id":1,"products":[{"name":"one"}]}`,
			`{"id":3,"products":[]}`, "empty"},
		{"nested objects", "users(insert: $data)", `{"id":1,"products":[{"name":"one"}]}`,
			`{"id":3,"products":[{"name":"tea"},{"name":"coffee"}]}`, ""},
		{"connect", "products(insert: $data)", `{"name":"milk","user":{"connect":{"id":1}}}`,
			`{"name":"tea","user":{"connect":{"id":2}}}`, ""},
		{"optional insert column", "products(insert: $data)", `[{"id":1,"name":"milk","price":3}]`,
			`[{"name":"tea","id":3},{"price":0,"id":4}]`, ""},
		{"missing update field", "products(id: 1, update: $data)", `{"name":"one","price":3}`,
			`{"name":"tea"}`, "price"},
		{"explicit null", "products(id: 1, update: $data)", `{"name":"one","price":3}`,
			`{"name":"tea","price":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := []byte("mutation { " + tc.gql + " { id } }")
			qc, err := compiler.Compile(query, map[string]json.RawMessage{"data": json.RawMessage(tc.example)}, "user", "")
			if err != nil {
				t.Fatal(err)
			}
			err = qc.ValidateMutationInput(map[string]json.RawMessage{"data": json.RawMessage(tc.data)})
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestSavedMutationExpandedRows(t *testing.T) {
	compiler := compilerForDialect(t, "mongodb")
	const query = `mutation { products(insert: $data) { id } }`
	const example = `[{"id":1,"name":"milk"},{"id":2,"price":5}]`
	qc, err := compiler.Compile([]byte(query), map[string]json.RawMessage{"data": json.RawMessage(example)}, "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, want string }{
		{`[{"id":3,"name":"tea"},{"id":4,"price":3}]`, ""},
		{`[{"id":3,"name":"tea"},{"id":4,"unknown":3}]`, "unknown"},
		{`[{"id":3,"name":"tea"},null]`, "row 2"},
		{`[{"id":3,"name":"tea"}]`, "2 rows"},
	} {
		err := qc.ValidateMutationInput(map[string]json.RawMessage{"data": json.RawMessage(tc.data)})
		if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
			t.Fatalf("want %q for %s, got %v", tc.want, tc.data, err)
		}
	}
}

func TestSavedMutationColumnValues(t *testing.T) {
	di := sdata.NewDBInfo("postgres", 140000, "public", "app", []sdata.DBColumn{
		{Schema: "public", Table: "records", Name: "id", Type: "bigint", PrimaryKey: true},
		{Schema: "public", Table: "records", Name: "payload", Type: "jsonb"},
		{Schema: "public", Table: "records", Name: "tags", Type: "text[]", Array: true},
	}, nil, nil)
	schema, err := sdata.NewDBSchema(di, nil)
	if err != nil {
		t.Fatal(err)
	}
	compiler, err := qcode.NewCompiler(schema, qcode.Config{})
	if err != nil {
		t.Fatal(err)
	}
	const query = `mutation { records(insert: $data) { id } }`
	const example = `{"id":1,"payload":{"a":true},"tags":["tea"]}`
	qc, err := compiler.Compile([]byte(query), map[string]json.RawMessage{"data": json.RawMessage(example)}, "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	const data = `{"id":2,"payload":{"another":{"nested":[1,2]}},"tags":["coffee","milk"]}`
	if err := qc.ValidateMutationInput(map[string]json.RawMessage{"data": json.RawMessage(data)}); err != nil {
		t.Fatalf("column contents should not be treated as nested mutation fields: %v", err)
	}
}
