package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

const closeOpenOrders = `mutation { orders(where: { status: { eq: "open" } }, update: { status: "closed" }) { id status } }`

func TestApprovalTargetEvidence(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	read := func(ctx context.Context, query string) *proposalProof {
		t.Helper()
		p := new(proposalProof)
		out, err := rt.ExecuteGraphQL(context.WithValue(ctx, proposalReadsKey{}, p), map[string]any{"query": query})
		if err != nil || dryRunFailed(out) {
			t.Fatalf("read %s: %v %v", query, out, err)
		}
		return p
	}
	grouped := read(ctx, `query {orders(where:{status:{eq:"open"}}){id status count_id}}`)
	if len(grouped.snapshot()) != 1 || len(grouped.snapshot()[0].Fields) != 2 {
		t.Fatalf("grouped rows %v", grouped.snapshot())
	}
	one := read(ctx, `query { chosen: orders(where:{id:{eq:1}}){ key:id state:status } }`)
	for _, tc := range []struct {
		name     string
		p        *proposalProof
		mutation string
	}{
		{"none", new(proposalProof), approvalTestWrite},
		{"count", read(ctx, `query { orders { count_id } }`), approvalTestWrite},
		{"id only", read(ctx, `query { orders { id } }`), approvalTestWrite},
		{"wrong field", read(ctx, `query { orders { id updated_at } }`), approvalTestWrite},
		{"wrong record", read(ctx, `query { orders(where:{id:{eq:2}}){id status} }`), approvalTestWrite},
		{"wrong owner", read(approvalUserCtx("user_2"), `query { orders {id status} }`), approvalTestWrite},
		{"partial set", one, closeOpenOrders},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, a, err := rt.ProposeWrite(context.WithValue(ctx, proofKey{}, tc.p), map[string]any{"query": tc.mutation, "evidence": true})
			if !errors.Is(err, gjagent.ErrProposalEvidence) || a != nil {
				t.Fatalf("got %v %v", a, err)
			}
		})
	}
	if rows, err := s.listApprovals(ctx); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	// A recovered worker has exactly the same proof, without row contents.
	raw, err := json.Marshal(one.snapshot())
	var saved []proposalRead
	if err != nil || strings.Contains(string(raw), "open") || json.Unmarshal(raw, &saved) != nil {
		t.Fatal(string(raw), err)
	}
	verified := context.WithValue(ctx, proofKey{}, &proposalProof{reads: saved})
	if _, a, err := rt.ProposeWrite(verified, map[string]any{"query": approvalTestWrite}); err != nil || a == nil {
		t.Fatalf("recovered read %s: %v", raw, err)
	}
	if _, a, err := rt.ProposeWrite(context.WithValue(ctx, proofKey{}, grouped), map[string]any{"query": closeOpenOrders}); err != nil || a == nil {
		t.Fatalf("grouped read %v %v", a, err)
	}
	if _, err := db.Exec("UPDATE orders SET status='held' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, a, err := rt.ProposeWrite(verified, map[string]any{"query": approvalTestWrite}); !errors.Is(err, gjagent.ErrProposalEvidence) || a != nil {
		t.Fatalf("stale evidence: %v %v", a, err)
	}
}

func TestApprovalTargetChanged(t *testing.T) {
	for _, tc := range []struct{ name, query, edit string }{
		{"same key changed value", approvalTestWrite, "UPDATE orders SET status='held' WHERE id=1"},
		{"unreturned column", approvalTestWrite, "UPDATE orders SET updated_at='2026-12-01' WHERE id=1"},
		{"removed", approvalTestWrite, "DELETE FROM orders WHERE id=1"},
		{"same count different keys", closeOpenOrders, "UPDATE orders SET id=3 WHERE id=1"},
		{"new match", closeOpenOrders, "INSERT INTO orders (id,status) VALUES (3,'open')"},
		{"delete", `mutation { orders(where: {id:{eq:1}}, delete:true){ id } }`, "UPDATE orders SET status='held' WHERE id=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, s, rt := approvalFixture(t, tc.name == "delete")
			ctx := approvalUserCtx("user_1")
			out, a, err := rt.ProposeWrite(ctx, map[string]any{"query": tc.query, "expect": closedOrdersExpect})
			if err != nil || a == nil {
				t.Fatalf("preview %v %v %v", out, a, err)
			}
			row, err := s.approvalRow(ctx, a.ID)
			if err != nil || approvalDigest(row) == "" || strings.Contains(jsonText(approvalAPIRow(row, time.Now())), "target_digest") {
				t.Fatal("missing or exposed fingerprint", err)
			}
			if _, err = db.Exec(tc.edit); err != nil {
				t.Fatal(err)
			}
			if _, err = s.executeApprovalData(ctx, row); !errors.Is(err, errTargetChanged) {
				t.Fatalf("automatic execution %v", err)
			}
			settled, err := s.decideApproval(ctx, a.ID, "approve", a.Hash)
			if err != nil || settled["status"] != approvalStatusFailed || settled["error"] != errTargetChanged.Error() {
				t.Fatalf("settled %v %v", settled, err)
			}
			if n, err := s.sweepOutcomeChecks(ctx, time.Now().Add(24*time.Hour)); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM orders WHERE status='closed'").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if tc.name == "delete" && orderStatus(t, db, 1) != "held" {
				t.Fatal("deleted changed row")
			}
		})
	}
}

func TestApprovalTargetBinding(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	args := map[string]any{
		"query":     `mutation change($id:Int!, $patch:JSON!) { orders(where:{id:{eq:$id}},update:$patch){id status} }`,
		"variables": map[string]any{"id": 1, "patch": map[string]any{"status": "closed"}},
	}
	propose := func() string {
		t.Helper()
		result, a, err := rt.ProposeWrite(ctx, args)
		if err != nil || a == nil {
			t.Fatalf("proposal %v %v", result, err)
		}
		return a.Hash
	}
	first := propose()
	if _, err := db.Exec("UPDATE orders SET status='held' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	if first != propose() {
		t.Fatal("unrelated edit invalidated the approval")
	}
	if _, err := db.Exec("UPDATE orders SET status='held' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if first == propose() {
		t.Fatal("new state reused the old approval hash")
	}
	if _, err := s.executeApprovalData(ctx, map[string]any{"query": approvalTestWrite, "variables_json": "{}"}); !errors.Is(err, errTargetChanged) {
		t.Fatal("unguarded legacy update", err)
	}
}

func TestApprovalTargetLimit(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	if _, err := db.Exec("WITH RECURSIVE ids(id) AS (VALUES (3) UNION ALL SELECT id+1 FROM ids WHERE id<500) INSERT INTO orders(id,status) SELECT id,'open' FROM ids"); err != nil {
		t.Fatal(err)
	}
	_, full, err := rt.ProposeWrite(ctx, map[string]any{"query": closeOpenOrders})
	if err != nil || full == nil || intFromAny(full.Preview["rows"]) != 500 {
		t.Fatalf("expected a complete 500-row preview, got %v", err)
	}
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(501,'open')"); err != nil {
		t.Fatal(err)
	}
	if _, a, err := rt.ProposeWrite(ctx, map[string]any{"query": closeOpenOrders}); !errors.Is(err, errTargetUnavailable) || a != nil {
		t.Fatalf("partial preview %v %v", a, err)
	}
	settled, err := s.decideApproval(ctx, full.ID, "approve", full.Hash)
	if err != nil || settled["status"] != approvalStatusFailed || settled["error"] != errTargetChanged.Error() || orderStatus(t, db, 1) != "open" || orderStatus(t, db, 501) != "open" {
		t.Fatalf("new match must invalidate full-page approval: %v %v", settled, err)
	}
}

func TestApprovalReviewSurvivesReload(t *testing.T) {
	db, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || approval == nil {
		t.Fatalf("preview: %v %v", approval, err)
	}
	row, err := s.approvalRow(ctx, approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Approvals written before the Core migration use this exact digest.
	old := documentHash("app", "orders", "", []string{"id"}, []string{documentHash(map[string]any{"id": 1, "status": "open", "updated_at": nil})})
	if approvalDigest(row) != old {
		t.Fatal("preview changed the durable approval digest format")
	}
	if err := s.gj().Reload(); err != nil {
		t.Fatal(err)
	}
	settled, err := s.decideApproval(ctx, approval.ID, "approve", approval.Hash)
	if err != nil || settled["status"] != approvalStatusExecuted || orderStatus(t, db, 1) != "closed" {
		t.Fatalf("after reload: %v %v", settled, err)
	}
}
