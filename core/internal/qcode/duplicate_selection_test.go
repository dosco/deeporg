package qcode_test

import (
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3/internal/qcode"
)

// A result is a JSON object, so two selections with one name cannot both be
// returned: the engine wrote the key twice and a reader kept only one. Asking
// for an aggregate and a row of the same table without aliases lost the row.
func TestDuplicateSelectionNamesAreRefused(t *testing.T) {
	qc, _ := qcode.NewCompiler(dbs, qcode.Config{})
	for _, query := range []string{
		`query { products { id } products(limit: 1) { name } }`,
		`query { products { id } products { name } }`,
		`query { users { id products { id } products(limit: 1) { name } } }`,
	} {
		_, err := qc.Compile([]byte(query), nil, "user", "")
		if err == nil || !strings.Contains(err.Error(), "selected twice") || !strings.Contains(err.Error(), "alias") {
			t.Errorf("%s: err = %v, want a duplicate-selection error that suggests aliases", query, err)
		}
	}
	for _, query := range []string{
		`query { a: products { id } b: products(limit: 1) { name } }`,
		`query { products { id id name } }`,
		`query { users { id a: products { id } b: products(limit: 1) { name } } }`,
	} {
		if _, err := qc.Compile([]byte(query), nil, "user", ""); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
}
