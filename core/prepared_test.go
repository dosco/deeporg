package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPreparedReadReusesOnlyCompatibleStatements(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	ctx := mutationContext(t)
	doc, err := ParseDocument(`query Tickets { tickets(where: {id:{eq:$id}}) { id status } }`)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.gj.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	initial := plan.plans[""].st.qc
	if initial == nil {
		t.Fatal("missing prepared statement")
	}
	for _, vars := range []string{`{"id":1}`, `{"id":2}`} {
		res, err := plan.Run(ctx, []byte(vars), nil)
		if err != nil || res.qc != initial || !strings.Contains(string(res.Data), vars[:len(vars)-1]) {
			t.Fatalf("reuse with %s: %s %v", vars, res.Data, err)
		}
	}
	if res, err := plan.Run(context.Background(), []byte(`{"id":1}`), nil); err == nil && strings.Contains(string(res.Data), "open") {
		t.Fatal("reused authenticated plan for anonymous read")
	}
	if err = e.gj.Reload(); err != nil {
		t.Fatal(err)
	}
	res, err := plan.Run(ctx, []byte(`{"id":1}`), nil)
	if err != nil || res.qc == initial || !strings.Contains(string(res.Data), "open") {
		t.Fatalf("after reload: %s %v", res.Data, err)
	}
}

func TestPreparedParallelRoots(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	ctx := mutationContext(t)
	doc, err := ParseDocument(`query { tickets(where:{id:{eq:$id}}) { status } notes { body } }`)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.gj.Prepare(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	first := plan.plans["app"].st.qc
	other := plan.plans["ledger"].st.qc
	res, err := plan.Run(ctx, []byte(`{"id":1}`), nil)
	if err != nil || !strings.Contains(string(res.Data), "open") || !strings.Contains(string(res.Data), "first") {
		t.Fatalf("parallel query: %s %v", res.Data, err)
	}
	if first == nil || other == nil || first != plan.plans["app"].st.qc || other != plan.plans["ledger"].st.qc {
		t.Fatal("plans not reused")
	}
	restricted := WithRequestAccess(ctx, RequestAccess{Sources: map[string]bool{"app": false}})
	if _, err := plan.Run(restricted, []byte(`{"id":1}`), nil); !errors.Is(err, errUnavailableSourceTable) {
		t.Fatalf("source restriction: %v", err)
	}
	tx, err := e.app.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := plan.Run(ctx, nil, &RequestConfig{Tx: tx}); !errors.Is(err, errCrossDatabaseTx) {
		t.Fatalf("cross-db transaction: %v", err)
	}
}
