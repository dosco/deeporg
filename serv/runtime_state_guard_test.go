package serv

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// runtimeConstructionWriters are the only functions allowed to change the
// live runtime in place (s.conf().X = ..., s.dbs()[k] = ..., and so on).
// Each runs while newGraphJinService builds the service, before it serves
// and before anything it starts reads the runtime. Everything else publishes
// a copy: patchConf, the setters, or a config apply's commit.
//
// Adding a function here means checking that every caller runs during
// construction.
var runtimeConstructionWriters = map[string]bool{
	"OptionSetDB":                  true,
	"OptionSetDatabases":           true,
	"newGraphJinService":           true,
	"initAllDBs":                   true,
	"initConfig":                   true,
	"initLegacyDB":                 true,
	"initResponseCache":            true,
	"validateConf":                 true,
	"initManagedArtifactStore":     true,
	"initManagedPostgresStore":     true,
	"ensureRuntimeDatabaseEntries": true,
	"ensureSystemHostDBBeforeCore": true,
	"initSystemNanoDBBeforeCore":   true,
}

// runtimeContainers are the accessors whose result can be written through.
var runtimeContainers = map[string]bool{"conf": true, "dbs": true, "managedDBs": true, "runtimeCore": true}

// writesThroughAccessor reports which accessor the target of a write goes
// through, as in s.conf().MCP.AllowRawQueries or s.dbs()[name].
func writesThroughAccessor(e ast.Expr) string {
	for {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && len(x.Args) == 0 && runtimeContainers[sel.Sel.Name] {
				return sel.Sel.Name
			}
			return ""
		default:
			return ""
		}
	}
}

func TestRuntimeSnapshotIsNotWrittenInPlace(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var bad []string
	used := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			report := func(pos token.Pos, via string) {
				if runtimeConstructionWriters[fn.Name.Name] {
					used[fn.Name.Name] = true
					return
				}
				bad = append(bad, fset.Position(pos).String()+" in "+fn.Name.Name+" writes through "+via+"()")
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for _, lhs := range x.Lhs {
						if via := writesThroughAccessor(lhs); via != "" {
							report(x.Pos(), via)
						}
					}
				case *ast.IncDecStmt:
					if via := writesThroughAccessor(x.X); via != "" {
						report(x.Pos(), via)
					}
				case *ast.CallExpr:
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "delete" && len(x.Args) > 0 {
						if via := writesThroughAccessor(x.Args[0]); via != "" {
							report(x.Pos(), via)
						}
					}
				}
				return true
			})
		}
	}
	sort.Strings(bad)
	for _, b := range bad {
		t.Errorf("%s: requests may be reading the live runtime; change a copy (patchConf, the set* setters) instead", b)
	}
	var stale []string
	for name := range runtimeConstructionWriters {
		if !used[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("runtimeConstructionWriters lists functions that no longer write the runtime in place: %v", stale)
	}
}
