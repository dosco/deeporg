package serv

import (
	"errors"
	"testing"

	"github.com/dosco/graphjin/core/v4"
)

func TestReviewedApprovalReceiptRecovery(t *testing.T) {
	for _, test := range []struct {
		name, query, committedStatus string
		allowDelete                  bool
	}{
		{"update", closeOpenOrders, "closed", false},
		{"delete", `mutation { orders(where: {id:{eq:1}}, delete:true){ id } }`, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, svc, rt := approvalFixture(t, test.allowDelete)
			ctx := approvalUserCtx("user_1")
			ddl, err := core.MutationReceiptDDL("sqlite")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ddl); err != nil {
				t.Fatal(err)
			}
			if err := svc.gj().ReloadDatabase("app"); err != nil {
				t.Fatal(err)
			}
			_, stale, err := rt.ProposeWrite(ctx, map[string]any{"query": test.query})
			if err != nil || stale == nil {
				t.Fatalf("propose stale write: %+v %v", stale, err)
			}
			if _, err := db.Exec(`UPDATE orders SET updated_at='2026-12-01' WHERE id=1`); err != nil {
				t.Fatal(err)
			}
			settled, err := svc.decideApproval(ctx, stale.ID, "approve", stale.Hash)
			if err != nil || settled["status"] != approvalStatusFailed || settled["error"] != errTargetChanged.Error() || orderStatus(t, db, 1) != "open" {
				t.Fatalf("stale review: %+v %v", settled, err)
			}
			staleRow, err := svc.approvalRow(ctx, stale.ID)
			if err != nil {
				t.Fatal(err)
			}
			if proof, err := svc.inspectApprovalReceipt(withAgentCaller(ctx), staleRow); err != nil || proof.ID != "" {
				t.Fatalf("stale write left proof: %+v %v", proof, err)
			}
			_, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": test.query})
			if err != nil || approval == nil {
				t.Fatalf("propose reviewed write: %+v %v", approval, err)
			}
			row, err := svc.approvalRow(ctx, approval.ID)
			if err != nil || !svc.canReceiptApproval(withAgentCaller(ctx), row) {
				t.Fatalf("receipt capability: %v %v", row, err)
			}
			if _, err := db.Exec(`CREATE TRIGGER lose_approval_settlement BEFORE UPDATE ON _graphjin_approvals
				WHEN NEW.status='executed' BEGIN SELECT RAISE(ABORT,'interrupted settlement'); END`); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.decideApproval(ctx, approval.ID, "approve", approval.Hash); err == nil {
				t.Fatal("settlement unexpectedly succeeded")
			}
			row, err = svc.approvalRow(ctx, approval.ID)
			if err != nil || !approvalCanCheckCommit(row) {
				t.Fatalf("commit not recoverable: %+v %v", row, err)
			}
			var status string
			if err := db.QueryRow(`SELECT coalesce((SELECT status FROM orders WHERE id=1), '')`).Scan(&status); err != nil || status != test.committedStatus {
				t.Fatalf("destination status %q: %v", status, err)
			}
			if _, err := db.Exec(`DROP TRIGGER lose_approval_settlement`); err != nil {
				t.Fatal(err)
			}
			if err := svc.gj().ReloadDatabase("app"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO orders (id, status) VALUES (1, 'open') ON CONFLICT (id) DO UPDATE SET status='open'`); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.decideApproval(approvalUserCtx("user_2"), approval.ID, "check_commit", approval.Hash); !errors.Is(err, errApprovalNotFound) {
				t.Fatalf("another user inspected receipt: %v", err)
			}
			settled, err = svc.decideApproval(ctx, approval.ID, "check_commit", approval.Hash)
			receipt := mapFromAny(mapFromAny(settled["result"])["receipt"])
			if err != nil || settled["status"] != approvalStatusExecuted || receipt["replay"] != true || orderStatus(t, db, 1) != "open" {
				t.Fatalf("receipt check reran the write or failed to settle: %+v %v", settled, err)
			}
		})
	}
}
