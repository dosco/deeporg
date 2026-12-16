package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSavedMutationValidatesEachRequest(t *testing.T) {
	fs := NewOsFS(t.TempDir())
	for path, content := range map[string]string{
		"queries/Resolve.gql":  `mutation Resolve { tickets(update: $rows) { id } }`,
		"queries/Resolve.json": `{"rows":[{"id":0,"status":""}]}`,
		"queries/Append.gql":   `mutation Append { notes(insert: $note) { id } }`,
		"queries/Append.json":  `{"note":{"id":0,"body":""}}`,
	} {
		if err := fs.Put(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Production, c.DisableAllowList = true, false
	}, OptionSetFS(fs))
	ctx := t.Context()

	// Check the first call and cache hits. Bad rows must leave both tickets untouched.
	for _, tc := range []struct{ rows, want string }{
		{`[]`, "empty"},
		{`{"id":1,"status":"changed"}`, "list"},
		{`[{"id":1,"status":"changed"},null]`, "row 2"},
		{`[{"id":1,"status":"changed"},{"id":2}]`, "status"},
		{`[{"status":"changed"}]`, "id"},
		{`[{"id":1,"status":"changed","extra":true}]`, "extra"},
	} {
		input := json.RawMessage(`{"rows":` + tc.rows + `}`)
		_, err := e.gj.GraphQLByName(ctx, "Resolve", input, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected error containing %q for %s, got %v", tc.want, tc.rows, err)
		}
		if e.ticketStatus(t, 1) != "open" || e.ticketStatus(t, 2) != "open" {
			t.Fatal("invalid bulk update changed a row")
		}
	}

	good := json.RawMessage(`{"rows":[{"status":"done","id":1},{"id":2,"status":"closed"}]}`)
	if _, err := e.gj.GraphQLByName(ctx, "Resolve", good, nil); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "done" || e.ticketStatus(t, 2) != "closed" {
		t.Fatal("valid bulk update did not use the submitted values")
	}

	// Extra fields would be silently discarded by the saved statement.
	const query = `mutation Append { notes(insert: $note) { id } }`
	for _, input := range []string{`{"note":{"id":2,"body":"hi","typo":"lost"}}`, `{"note":[]}`, `{"note":null}`} {
		if _, err := e.gj.GraphQL(ctx, query, json.RawMessage(input), nil); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	if e.noteCount(t) != 1 {
		t.Fatal("invalid insert wrote to the ledger")
	}
	if _, err := e.gj.GraphQL(ctx, query, json.RawMessage(`{"note":{"id":2,"body":"hi"}}`), nil); err != nil {
		t.Fatal(err)
	}
	if e.noteCount(t) != 2 {
		t.Fatal("valid insert did not reach the ledger")
	}
}

func TestSavedMutationValidatesAllDatabasesBeforeWriting(t *testing.T) {
	fs := NewOsFS(t.TempDir())
	for path, content := range map[string]string{
		"queries/Close.gql": `mutation Close {
			tickets(id: 1, update: $change) { id }
			notes(insert: $note) { id }
		}`,
		"queries/Close.json": `{"change":{"status":""},"note":{"id":0,"body":""}}`,
	} {
		if err := fs.Put(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Production, c.DisableAllowList = true, false
	}, OptionSetFS(fs))
	bad := json.RawMessage(`{"change":{"status":"done"},"note":{"id":2,"typo":"lost"}}`)
	if _, err := e.gj.GraphQLByName(t.Context(), "Close", bad, nil); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("expected a field error, got %v", err)
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("a rejected request partially committed")
	}
	good := json.RawMessage(`{"change":{"status":"done"},"note":{"id":2,"body":"fixed"}}`)
	if _, err := e.gj.GraphQLByName(t.Context(), "Close", good, nil); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.ledger.QueryRow("SELECT body FROM notes WHERE id=2").Scan(&body); err != nil || body != "fixed" || e.ticketStatus(t, 1) != "done" {
		t.Fatalf("saved mutation did not bind the submitted fields: body=%q err=%v", body, err)
	}
}

func TestSavedMutationWithTwoVariables(t *testing.T) {
	fs := NewOsFS(t.TempDir())
	const query = `mutation Pair {
		a: tickets(id: 1, update: $first) { id }
		b: tickets(id: 2, update: $second) { id }
	}`
	learner := newCrossDatabaseEngine(t, func(c *Config) {
		c.DisableAllowList = false
	}, OptionSetFS(fs))
	example := json.RawMessage(`{"first":{"status":"sample one"},"second":{"status":"sample two"}}`)
	if _, err := learner.gj.GraphQL(t.Context(), query, example, nil); err != nil {
		t.Fatal(err)
	}
	saved, err := fs.Get("queries/Pair.json")
	if err != nil || strings.Contains(string(saved), "sample") || !strings.Contains(string(saved), "second") {
		t.Fatalf("expected both variable shapes without the sample values: %s, err=%v", saved, err)
	}
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Production, c.DisableAllowList = true, false
	}, OptionSetFS(fs))
	for _, status := range []string{"done", "closed"} {
		vars := json.RawMessage(`{"first":{"status":"` + status + `"},"second":{"status":"still open"}}`)
		if _, err := e.gj.GraphQLByName(t.Context(), "Pair", vars, nil); err != nil {
			t.Fatal(err)
		}
		if a, b := e.ticketStatus(t, 1), e.ticketStatus(t, 2); a != status || b != "still open" {
			t.Fatalf("saved mutation wrote %q and %q, want %q and still open", a, b, status)
		}
	}
}

func TestSavedMutationWithoutExample(t *testing.T) {
	fs := NewOsFS(t.TempDir())
	const query = `mutation Change { tickets(id: 1, update: $change) { id } }`
	if err := fs.Put("queries/Change.gql", []byte(query)); err != nil {
		t.Fatal(err)
	}
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Production, c.DisableAllowList = true, false
	}, OptionSetFS(fs))
	for _, input := range []string{`{}`, `{"change":{}}`, `{"change":{"unknown":true}}`} {
		if _, err := e.gj.GraphQLByName(t.Context(), "Change", json.RawMessage(input), nil); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	good := json.RawMessage(`{"change":{"status":"done"}}`)
	if _, err := e.gj.GraphQLByName(t.Context(), "Change", good, nil); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "done" {
		t.Fatal("failed requests prevented a valid update")
	}
}
