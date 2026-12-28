// Command generate writes private store bindings from the Go schema.
package main

import (
	"log"
	"os"

	"github.com/dosco/graphjin/core/v4/gql/generate"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func main() {
	src, err := generate.FromTables("storecols", storeschema.All()...)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("internal/storecols/columns_gen.go", src, 0644); err != nil {
		log.Fatal(err)
	}
}
