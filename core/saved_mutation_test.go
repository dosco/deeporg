package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSavedMutationValidatesEachRequest(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	resolveDetails := storedMutation(t, "Resolve", `mutation Resolve { tickets(update: $rows) { id } }`, `{"rows":[{"id":0,"status":""}]}`)
	appendDetails := storedMutation(t, "Append", `mutation Append { notes(insert: $note) { id } }`, `{"note":{"id":0,"body":""}}`)

	ctx := mutationContext(t)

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
		_, err := e.gj.GraphQLBySavedQuery(ctx, resolveDetails, input, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected error containing %q for %s, got %v", tc.want, tc.rows, err)
		}
		if e.ticketStatus(t, 1) != "open" || e.ticketStatus(t, 2) != "open" {
			t.Fatal("invalid bulk update changed a row")
		}
	}

	good := json.RawMessage(`{"rows":[{"status":"done","id":1},{"id":2,"status":"closed"}]}`)
	if _, err := e.gj.GraphQLBySavedQuery(ctx, resolveDetails, good, nil); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "done" || e.ticketStatus(t, 2) != "closed" {
		t.Fatal("valid bulk update did not use the submitted values")
	}

	// Extra fields would be silently discarded by the saved statement.
	for _, input := range []string{`{"note":{"id":2,"body":"hi","typo":"lost"}}`, `{"note":[]}`, `{"note":null}`} {
		if _, err := e.gj.GraphQLBySavedQuery(ctx, appendDetails, json.RawMessage(input), nil); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	if e.noteCount(t) != 1 {
		t.Fatal("invalid insert wrote to the ledger")
	}
	if _, err := e.gj.GraphQLBySavedQuery(ctx, appendDetails, json.RawMessage(`{"note":{"id":2,"body":"hi"}}`), nil); err != nil {
		t.Fatal(err)
	}
	if e.noteCount(t) != 2 {
		t.Fatal("valid insert did not reach the ledger")
	}
}

func TestSavedMutationValidatesAllDatabasesBeforeWriting(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	closeDetails := storedMutation(t, "Close", `mutation Close {
			tickets(id: 1, update: $change) { id }
			notes(insert: $note) { id }
		}`, `{"change":{"status":""},"note":{"id":0,"body":""}}`)

	bad := json.RawMessage(`{"change":{"status":"done"},"note":{"id":2,"typo":"lost"}}`)
	if _, err := e.gj.GraphQLBySavedQuery(mutationContext(t), closeDetails, bad, nil); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("expected a field error, got %v", err)
	}
	if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
		t.Fatal("a rejected request partially committed")
	}
	good := json.RawMessage(`{"change":{"status":"done"},"note":{"id":2,"body":"fixed"}}`)
	if _, err := e.gj.GraphQLBySavedQuery(mutationContext(t), closeDetails, good, nil); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.ledger.QueryRow("SELECT body FROM notes WHERE id=2").Scan(&body); err != nil || body != "fixed" || e.ticketStatus(t, 1) != "done" {
		t.Fatalf("saved mutation did not bind the submitted fields: body=%q err=%v", body, err)
	}
}

func TestSavedMutationWithTwoVariables(t *testing.T) {
	const query = `mutation Pair {
		a: tickets(id: 1, update: $first) { id }
		b: tickets(id: 2, update: $second) { id }
	}`
	e := newCrossDatabaseEngine(t, nil)
	pairDetails := storedMutation(t, "Pair", query, `{"first":{"status":""},"second":{"status":""}}`)
	for _, status := range []string{"done", "closed"} {
		vars := json.RawMessage(`{"first":{"status":"` + status + `"},"second":{"status":"still open"}}`)
		if _, err := e.gj.GraphQLBySavedQuery(mutationContext(t), pairDetails, vars, nil); err != nil {
			t.Fatal(err)
		}
		if a, b := e.ticketStatus(t, 1), e.ticketStatus(t, 2); a != status || b != "still open" {
			t.Fatalf("saved mutation wrote %q and %q, want %q and still open", a, b, status)
		}
	}
}

func TestSavedMutationWithoutExample(t *testing.T) {
	const query = `mutation Change { tickets(id: 1, update: $change) { id } }`
	e := newCrossDatabaseEngine(t, nil)
	changeDetails := &SavedQueryDetails{Name: "Change", Query: query}
	for _, input := range []string{`{}`, `{"change":{}}`, `{"change":{"unknown":true}}`} {
		if _, err := e.gj.GraphQLBySavedQuery(mutationContext(t), changeDetails, json.RawMessage(input), nil); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	good := json.RawMessage(`{"change":{"status":"done"}}`)
	if _, err := e.gj.GraphQLBySavedQuery(mutationContext(t), changeDetails, good, nil); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "done" {
		t.Fatal("failed requests prevented a valid update")
	}
}

func storedMutation(t *testing.T, name, query, variables string) *SavedQueryDetails {
	t.Helper()
	d := &SavedQueryDetails{Name: name, Query: query}
	if err := json.Unmarshal([]byte(variables), &d.Variables); err != nil {
		t.Fatal(err)
	}
	return d
}
