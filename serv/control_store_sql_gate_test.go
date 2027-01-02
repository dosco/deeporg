package serv

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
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
		"store_ddl.go":         {"storeColumns": true, "createStoreTable": true},
		"store_settings.go":    {"ensureStoreSchema": true},
		"workspace_store.go":   {"workspaceTables": true},
		"managed_artifacts.go": {"configureManagedArtifactSQLite": true},
		"chat_receipt.go":      {"inspectChatReceiptTable": true, "sameChatSQLiteFile": true, "execute": true},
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
				case "Insert", "insertStoreRow":
					// New proposal producers must use the shared insert, including
					// aliases nested inside a change set. A direct store insert
					// would silently omit both the waiting interval and the actor.
					if fn.Name.Name != "approvalInsert" {
						var target ast.Node = sel.X
						if sel.Sel.Name == "insertStoreRow" && len(call.Args) > 1 {
							target = call.Args[1]
						}
						ast.Inspect(target, func(n ast.Node) bool {
							switch v := n.(type) {
							case *ast.BasicLit:
								if v.Value == `"approvals"` {
									t.Errorf("%s: create approvals with insertApproval or approvalInsert", fset.Position(v.Pos()))
								}
							case *ast.SelectorExpr:
								if v.Sel.Name == "Approvals" {
									t.Errorf("%s: use approvalInsert for proposals", fset.Position(v.Pos()))
								}
							}
							return true
						})
					}
					return true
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

// Compile even the fixed statements used only by another replica or during
// recovery. Metadata lives in a separate, unqualified SQLite database.
func TestStoreGraphQLDocuments(t *testing.T) {
	if len(fixedStoreDocuments) == 0 {
		t.Fatal("no fixed store documents registered")
	}
	for _, doc := range fixedStoreDocuments {
		schema := defaultStoreSchema
		kinds := []string{"sqlite", "postgres", "mysql", "mariadb"}
		if strings.HasPrefix(doc.String(), "mutation { gj_") {
			schema = ""
			kinds = kinds[:1]
		}
		for _, kind := range kinds {
			if kind == "sqlite" && (doc == authGetLocked || doc == lockBotForMemory || doc == lockExtensionBot || doc == lockExtensionScope) {
				continue // SQLite locks the transaction instead.
			}
			if (kind == "mysql" || kind == "mariadb") && doc == wsAuditReturning {
				continue // Access audits use LastInsertId here.
			}
			if err := storeStatement(kind, schema, doc).Err(); err != nil {
				t.Errorf("%s: %s: %v", kind, doc, err)
			}
		}
	}
}

// Keep the private compiler on the document path. Public requests and saved
// GraphQL continue to use the normal engine with the caller's permissions.
func TestFluentStoreBoundary(t *testing.T) {
	for _, pattern := range []string{"*.go", "../core/ddl/*.go"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("store sources %s: %v", pattern, err)
		}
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
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fn := call.Fun.(type) {
				case *ast.Ident:
					if fn.Name == "storeCompilerFor" && name != "store_graphql.go" {
						t.Errorf("%s: pass a document to storeStatement", fset.Position(call.Pos()))
					}
					if fn.Name == "storeGraphQL" || fn.Name == "storeObject" || fn.Name == "storeBatchInsert" {
						t.Errorf("%s: build a fluent store document", fset.Position(call.Pos()))
					}
				case *ast.SelectorExpr:
					switch fn.Sel.Name {
					case "NewStoreCompiler":
						if name != "store_graphql.go" && name != "../core/ddl/history.go" {
							t.Errorf("%s: use the existing store compiler", fset.Position(call.Pos()))
						}
					case "Prepare", "ParseDocument":
						// Other service code can parse public queries or prepare engine reads.
						if !strings.HasPrefix(name, "../core/ddl/") && !strings.HasPrefix(name, "store_") {
							return true
						}
						fallthrough
					case "gql":
						t.Errorf("%s: use fluent store documents and PrepareDocument", fset.Position(call.Pos()))
					}
				}
				return true
			})
		}
	}
}
