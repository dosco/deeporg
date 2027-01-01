// Run from the repo root with go test docs/proposals/testdata/permission_framework_test.go.
// These examples check the proposal. They never substitute for service authorization.
package tasks_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Compare the coverage table with the actual agent vocabulary.
// Keep the experiment self-contained and independent of a running installation.
func TestPermissionCaseCoverage(t *testing.T) {
	source, err := parser.ParseFile(token.NewFileSet(), "../../../serv/permissions_agent.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	ast.Inspect(source, func(n ast.Node) bool {
		decl, ok := n.(*ast.ValueSpec)
		if !ok || len(decl.Names) != 1 || decl.Names[0].Name != "permissionIntentFields" {
			return true
		}
		if len(decl.Values) != 1 {
			t.Fatal("expected one permission intent registry")
		}
		registry, ok := decl.Values[0].(*ast.CompositeLit)
		if !ok {
			t.Fatal("update the case check for the new intent registry")
		}
		for _, field := range registry.Elts {
			entry, ok := field.(*ast.KeyValueExpr)
			if !ok {
				t.Fatal("expected keyed permission intents")
			}
			lit, ok := entry.Key.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Fatal("expected literal permission names")
			}
			key, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			names[key] = true
		}
		return false
	})
	if len(names) == 0 {
		t.Fatal("no permission intents found")
	}
	raw, err := os.ReadFile("../permission-framework-cases.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := regexp.MustCompile("(?m)^[|] ([0-9]{2}|[GBDP][0-9]+) [|].*$").FindAllStringSubmatch(string(raw), -1)
	ids := map[string]bool{}
	counts := map[string]int{}
	for _, row := range rows {
		id := row[1]
		if ids[id] {
			t.Fatalf("duplicate case %s", id)
		}
		ids[id] = true
		cells := strings.Split(strings.Trim(row[0], "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
			if cells[i] == "" {
				t.Fatalf("missing evidence or outcome in %s", id)
			}
		}
		if strings.ContainsAny(id, "GBDP") {
			if len(cells) != 4 {
				t.Fatalf("malformed boundary case %s", id)
			}
			switch id {
			case "B1":
				if _, ok := names["bot_check"]; ok {
					names["bot_check"] = false
				}
			case "D2":
				if _, ok := names["section"]; ok {
					names["section"] = false
				}
			}
			continue
		}
		if len(cells) != 5 {
			t.Fatalf("malformed request %s", id)
		}
		route := strings.Trim(cells[2], "`")
		switch {
		case strings.HasPrefix(route, "@"):
			counts["other"]++
			continue
		case strings.HasPrefix(route, "!"):
			counts["stop"]++
			continue
		case strings.HasPrefix(route, "?"):
			counts["ask"]++
		case strings.Contains(route, " + "):
			counts["combine"]++
		default:
			counts["single"]++
		}
		// Alternative routes for one check count as one case. Validate
		// every alternative against the production intent registry.
		routes := strings.ReplaceAll(strings.TrimPrefix(route, "?"), "` or `", " + ")
		for _, name := range strings.Split(routes, " + ") {
			if _, ok := names[name]; !ok {
				t.Errorf("%s has unknown intent %s", id, name)
			}
			names[name] = false
		}
	}
	for prefix, count := range map[string]int{"": 50, "G": 4, "B": 3, "D": 5, "P": 1} {
		for i := 1; i <= count; i++ {
			id := fmt.Sprint(prefix, i)
			if prefix == "" {
				id = fmt.Sprintf("%02d", i)
			}
			if !ids[id] {
				t.Errorf("missing case %s", id)
			}
			delete(ids, id)
		}
	}
	if len(ids) > 0 {
		t.Errorf("unclassified cases %v", ids)
	}
	for name, missing := range names {
		if missing {
			t.Errorf("no example exercises %s", name)
		}
	}
	if !maps.Equal(counts, map[string]int{"single": 28, "combine": 7, "ask": 2, "other": 7, "stop": 6}) {
		t.Errorf("revisit the design counts: %v", counts)
	}
	t.Logf("50 original requests, 13 boundary cases, %d existing intents", len(names))
}

// Each original question should have one primary deciding check in the design.
func TestPermissionReduction(t *testing.T) {
	raw, err := os.ReadFile("../permission-framework.md")
	if err != nil {
		t.Fatal(err)
	}
	checks := regexp.MustCompile("(?m)^[|] ([0-9]{2}(?:, [0-9]{2})*) [|]").FindAllStringSubmatch(string(raw), -1)
	counts := map[string]int{}
	for _, check := range checks {
		for _, id := range strings.Split(check[1], ", ") {
			counts[id]++
		}
	}
	for i := 1; i <= 50; i++ {
		id := fmt.Sprintf("%02d", i)
		if counts[id] != 1 {
			t.Errorf("case %s has %d deciding checks", id, counts[id])
		}
	}
	if len(counts) != 50 {
		t.Errorf("expected 50 requests in the reduction, found %d", len(counts))
	}
}

// A finite example of the exact-match subset. All other checks are held
// constant. No clock, account lookup, mutable claims or production policy.
type exampleOperation struct {
	member, executor, action, target, field, destination string
}
type exampleGrant struct {
	covered               exampleOperation
	start, end, remaining int
}

func covered(op exampleOperation, minute int, grants ...exampleGrant) bool {
	for _, g := range grants {
		if op == g.covered && g.start <= minute && minute < g.end && g.remaining > 0 {
			return true
		}
	}
	return false
}

func TestPermissionDistinctions(t *testing.T) {
	op := exampleOperation{"casey/1", "person", "view", "report/83", "repair", "private"}
	const now = 11*60 + 15
	notes := exampleGrant{op, 11 * 60, 11*60 + 30, 1}
	if !covered(op, now, notes) {
		t.Fatal("lost approved view")
	}
	// Same operation, different authority or facts.
	spent := notes
	spent.remaining = 0
	if covered(op, now) || covered(op, now, spent) || covered(op, notes.start-1, notes) || !covered(op, notes.start, notes) || covered(op, notes.end, notes) {
		t.Fatal("G2/D2: approval, independent uses and exact start/end must matter")
	}
	// Same grant. Each operation changes exactly one dimension.
	changes := map[string]func(*exampleOperation){
		"G1 reenrollment": func(x *exampleOperation) { x.member = "casey/2" },
		"B1 executor":     func(x *exampleOperation) { x.executor = "dispatch" },
		"D4 action":       func(x *exampleOperation) { x.action = "share" },
		"D2 capture":      func(x *exampleOperation) { x.target = "report/84" },
		"D1 field":        func(x *exampleOperation) { x.field = "contract" },
		"D5 destination":  func(x *exampleOperation) { x.destination = "memory" },
	}
	for name, change := range changes {
		other := op
		change(&other)
		if covered(other, now, notes) {
			t.Errorf("widened operation: %s", name)
		}
	}
	// Case 50: taking the union of matching targets and the union of
	// matching fields creates two extra combinations in this 2x2 product.
	a := exampleGrant{exampleOperation{"m", "person", "write", "42", "status", "private"}, 0, 1440, 1}
	b := a
	b.covered.target, b.covered.field = "43", "priority"
	for _, row := range []string{"42", "43"} {
		for _, field := range []string{"status", "priority"} {
			want := (row == "42" && field == "status") || (row == "43" && field == "priority")
			request := a.covered
			request.target, request.field = row, field
			if covered(request, now, a, b) != want || covered(request, now, b, a) != want {
				t.Errorf("wrong scope for %s.%s", row, field)
			}
		}
	}
}
