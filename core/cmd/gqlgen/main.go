// Command gqlgen generates typed gql tables and columns from GraphJin DDL.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/dosco/graphjin/core/v4/gql/generate"
)

func main() {
	pkg := flag.String("package", "tables", "Go package name")
	output := flag.String("o", "-", "output file (- for stdout)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gqlgen [-package tables] [-o tables.go] [schema.ddl ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := run(*pkg, *output, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "gqlgen:", err)
		os.Exit(1)
	}
}

func run(pkg, output string, paths []string) error {
	if len(paths) == 0 {
		paths = []string{"-"}
	}
	var files [][]byte
	for _, path := range paths {
		var data []byte
		var err error
		if path == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(path)
		}
		if err != nil {
			return err
		}
		files = append(files, data)
	}
	src, err := generate.Generate(pkg, files...)
	if err != nil {
		return err
	}
	if output == "-" {
		_, err = os.Stdout.Write(src)
		return err
	}
	return os.WriteFile(output, src, 0644)
}
