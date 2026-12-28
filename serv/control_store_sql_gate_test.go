package serv

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Bootstrap and ordinary store migrations must use the same fluent schema.
func TestServiceDDLUsesCompiler(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	schemaFiles, err := filepath.Glob("internal/storeschema/*.go")
	if err != nil || len(schemaFiles) == 0 {
		t.Fatalf("missing store schema: %v", err)
	}
	files = append(files, schemaFiles...)
	ddl := regexp.MustCompile(`(?i)\b(create|alter|drop)\s+(unique\s+)?(table|index|schema)\b`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "FromDDL" || sel.Sel.Name == "CompileStoreDDL") {
				t.Errorf("%s: use the fluent store schema", fset.Position(sel.Pos()))
			}
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && ddl.MatchString(lit.Value) {
				t.Errorf("%s: define store migrations with core/ddl in serv/internal/storeschema", fset.Position(lit.Pos()))
			}
			return true
		})
	}
}

func TestControlStoreDirectSQLIsNarrowlyGated(t *testing.T) {
	// Gate the driver boundary, including new store files. Registered
	// source adapters and catalog samplers below do not use the store.
	infrastructure := map[string]map[string]bool{
		"store_ddl.go":              {"storeColumns": true, "createStoreTable": true},
		"store_settings.go":         {"ensureStoreSchema": true},
		"workspace_store.go":        {"workspaceTables": true},
		"managed_artifacts.go":      {"configureManagedArtifactSQLite": true},
		"control_store_internal.go": {"storeTransaction": true},
		"chat_receipt.go":           {"inspectChatReceiptTable": true, "sameChatSQLiteFile": true, "execute": true},
	}
	sources := map[string]bool{"catalog_column_values.go": true, "discovery_colstats.go": true, "discovery_indexes.go": true, "discovery_sample.go": true, "mcp_db_guard.go": true, "mcp_discover.go": true, "databricks.go": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || sources[name] {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "ExecContext", "QueryContext", "QueryRowContext", "QueryRow", "PrepareContext":
				case "Exec", "Query", "Prepare":
					// The compiled store statement uses Exec(ctx, db, ...).
					id, ok := sel.X.(*ast.Ident)
					if !ok || (id.Name != "db" && id.Name != "tx" && id.Name != "conn") {
						return true
					}
				default:
					return true
				}
				if !infrastructure[name][fn.Name.Name] {
					t.Errorf("%s: %s must use store GraphQL", fset.Position(call.Pos()), fn.Name.Name)
				}
				return true
			})
		}
	}
}

// Compile every literal private document even when the service path that
// executes it (e.g. an invite on another replica) isn't exercised in a test.
func TestStoreGraphQLDocuments(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var doc ast.Expr
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if fn.Sel.Name == "gql" && len(call.Args) == 1 {
					doc = call.Args[0]
				}
				if fn.Sel.Name == "internalStoreExec" && len(call.Args) > 3 {
					doc = call.Args[3]
				}
			case *ast.Ident:
				if fn.Name == "storeGraphQL" && len(call.Args) == 3 {
					doc = call.Args[2]
				}
			}
			lit, ok := doc.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			schema := defaultStoreSchema
			kinds := []string{"sqlite", "postgres", "mysql", "mariadb"}
			if name == "metadata.go" {
				schema = ""
				kinds = kinds[:1]
			}
			for _, kind := range kinds {
				if err := storeGraphQL(kind, schema, text).Err(); err != nil {
					t.Errorf("%s (%s): %v", fset.Position(lit.Pos()), kind, err)
				}
			}
			return true
		})
	}
}
