package storecols_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/dosco/graphjin/core/v4/gql/generate"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

// Keep the checked-in bindings reproducible directly from the migration DDL.
func TestGeneratedColumns(t *testing.T) {
	generated, err := generate.FromTables("storecols", storeschema.All()...)
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile("columns_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(generated, current) {
		t.Fatal("stale store bindings, run go generate ./serv/store_graphql.go")
	}
}
