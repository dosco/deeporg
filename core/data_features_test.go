package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestWritePreconditionsAndRowPermissions(t *testing.T) {
	e := newCrossDatabaseEngine(t, func(c *Config) {
		c.Tables = []Table{{Name: "tickets", Source: "app", WritePreconditions: &WritePreconditions{
			Update: `{status:{eq:"open"}}`, Delete: `{status:{eq:"closed"}}`,
		}}}
	}, OptionSetDBSchemaWatcherDisabled(true))
	ctx := mutationContext(t)
	const selected = `query {tickets(id:1){id status}}`
	p, err := e.gj.InspectRowPermissions(ctx, selected, nil, nil)
	if err != nil || !p.Visible || !p.Update || p.Delete || len(p.EditableFields) != 1 || p.EditableFields[0] != "status" {
		t.Fatalf("initial permissions %+v: %v", p, err)
	}
	if _, err := e.gj.GraphQL(ctx, `mutation {tickets(id:1,update:{status:"closed"},require_one:true){status}}`, nil, nil); err != nil {
		t.Fatal(err)
	}
	p, err = e.gj.InspectRowPermissions(ctx, selected, nil, nil)
	if err != nil || !p.Visible || p.Update || !p.Delete {
		t.Fatalf("closed permissions %+v: %v", p, err)
	}
	if _, err := e.gj.GraphQL(ctx, `mutation {tickets(id:1,update:{status:"reopen"},require_one:true){status}}`, nil, nil); !errors.Is(err, ErrMatchCount) {
		t.Fatalf("closed ticket edit: %v", err)
	}
	limited := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": false}})
	p, err = e.gj.InspectRowPermissions(limited, selected, nil, nil)
	if err != nil || !p.Visible || p.Update || p.Delete {
		t.Fatalf("read-only source grant: %+v %v", p, err)
	}
	p, err = e.gj.InspectRowPermissions(ctx, `query {notes(id:1){id body}}`, nil, nil)
	if err != nil || !p.Visible || !p.Update || !p.Delete {
		t.Fatalf("independent source permissions %+v: %v", p, err)
	}
}

func TestMutationPreviewAndReviewedRows(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	ctx := mutationContext(t)
	const mutation = `mutation Close {tickets(id:1,update:{status:"closed"}){id status}}`
	review := ReviewQuery{Query: `query Review {tickets(order_by:{id:asc}){id status}}`}
	p, err := e.gj.PreviewMutation(ctx, review, mutation, nil, nil)
	if err != nil || !strings.Contains(string(p.Before), "open") || !strings.Contains(string(p.After), "closed") ||
		e.ticketStatus(t, 1) != "open" || len(p.Targets) != 1 || p.Targets[0].Table != "tickets" {
		t.Fatalf("preview: before %s after %s targets %+v error %v", p.Before, p.After, p.Targets, err)
	}
	if _, err := e.app.Exec("UPDATE tickets SET status='changed' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.gj.ApplyReviewedMutation(ctx, p); !errors.Is(err, ErrReviewedDataChanged) {
		t.Fatalf("stale preview: %v", err)
	}
	if e.ticketStatus(t, 1) != "open" {
		t.Fatal("stale preview changed the target")
	}
	p, err = e.gj.PreviewMutation(ctx, review, mutation, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.gj.ApplyReviewedMutation(ctx, p); err != nil {
		t.Fatal(err)
	}
	if e.ticketStatus(t, 1) != "closed" {
		t.Fatal("confirmed write did not commit")
	}
	if _, err := e.gj.PreviewMutation(ctx, ReviewQuery{Query: `query {notes{id}}`}, mutation, nil, nil); err == nil {
		t.Fatal("cross-source preview accepted")
	}
	other := context.WithValue(ctx, UserIDKey, "someone else")
	if _, err := e.gj.ApplyReviewedMutation(other, p); !errors.Is(err, ErrReviewedDataChanged) {
		t.Fatal(err)
	}
}

func TestSyncQueryAcrossSources(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil, OptionSetDBSchemaWatcherDisabled(true))
	ctx := mutationContext(t)
	const read = `query LiveView {tickets(order_by:{id:asc}){id status} notes(order_by:{id:asc}){id body}}`
	keys := map[string]string{"tickets": "id", "notes": "id"}
	result, last, err := e.gj.SyncQuery(ctx, read, nil, nil, keys, nil)
	if err != nil || !result.Reset || len(result.Roots["tickets"].Upserted) != 2 || len(result.Roots["notes"].Upserted) != 1 {
		t.Fatalf("initial delta %+v, %v", result, err)
	}
	if _, err := e.app.Exec("DELETE FROM tickets WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ledger.Exec("INSERT INTO notes VALUES(2,'new')"); err != nil {
		t.Fatal(err)
	}
	result, last, err = e.gj.SyncQuery(ctx, read, nil, nil, keys, last)
	if err != nil || result.Reset || len(result.Roots["tickets"].Upserted) != 0 || len(result.Roots["tickets"].Deleted) != 1 ||
		string(result.Roots["tickets"].Deleted[0]) != "1" || len(result.Roots["notes"].Upserted) != 1 {
		t.Fatalf("cross-source delta %+v, %v", result, err)
	}
	removed := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": false}})
	result, next, err := e.gj.SyncQuery(removed, read, nil, nil, keys, last)
	if err == nil || !result.Reset || next != nil || len(result.Roots) != 0 {
		t.Fatalf("revoked scope: %+v, %v", result, err)
	}
}
