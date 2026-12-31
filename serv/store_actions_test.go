package serv

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func checkPrivateStoreActions(t *testing.T, svc *graphjinService, ctx context.Context) {
	t.Helper()
	// The service can settle work without granting business-source access.
	scoped := core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}})
	if actions, err := svc.gj().Actions(ctx); err != nil || len(actions) != 0 {
		t.Fatalf("private actions disclosed: %v %v", actions, err)
	}
	for _, caller := range []context.Context{ctx, context.WithValue(ctx, core.UserRoleKey, graphjinInternalStoreRole)} {
		for _, name := range []string{deleteWatchAction, completeWorkflowStepAction, failWorkflowStepAction, approvalMoves[0].action(false)} {
			if _, err := gql.Call(caller, svc.gj(), name, nil); err == nil || !strings.Contains(err.Error(), "unknown action") {
				t.Fatalf("exposed action %q: %v", name, err)
			}
		}
	}
	for step, success := range map[string]bool{"prepare": true, "resume": false} {
		if err := svc.claimWorkflowStep(scoped, "review", step, "fingerprint"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.internalStoreRows(scoped, svc.storeQuery(workflowReceipts, "id").ByID(reviewKey("review", step)).
			Update(gql.Values{"state": "completed"})); err == nil || !strings.Contains(err.Error(), "transition") {
			t.Fatalf("unguarded receipt state: %v", err)
		}
		if err := svc.finishWorkflowStep(scoped, "review", step, []byte("answer"), success); err != nil {
			t.Fatal(err)
		}
		if err := svc.finishWorkflowStep(scoped, "review", step, nil, !success); !errors.Is(err, errStepClaimed) {
			t.Fatalf("step was settled again: %v", err)
		}
		state, digest := "failed", ""
		if success {
			state, digest = "completed", hashString("answer")
		}
		r, err := svc.workflowReceipt(scoped, "review", step)
		if err != nil || r["state"] != state || r["result_hash"] != digest || stringMapValue(r, "finished_at") == "" {
			t.Fatalf("wrong receipt: %v %v", r, err)
		}
	}
	row := map[string]any{
		"id": "approval", "hash": "reviewed", "query": "proposal", "status": approvalStatusPending,
		"account_id": "acct_1", "owner_id": "store_owner", "variables_json": "{}", "actions": "[]",
		"summary_json": "{}", "preview_json": "{}", "result_json": "", "error": "",
	}
	if err := svc.insertStoreRow(scoped, "approvals", row); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"owner_id", "account_id", "hash"} {
		original := row[field]
		row[field] = "different"
		_, err := svc.transitionApproval(scoped, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved})
		if !errors.Is(err, errApprovalDecided) {
			t.Fatalf("mismatched %s: %v", field, err)
		}
		row[field] = original
	}
	if _, err := svc.transitionApproval(scoped, row, approvalChange{from: approvalStatusPending, status: approvalStatusExecuted}); err == nil {
		t.Fatal("executed a pending approval without a claim")
	}
	if _, err := svc.transitionApproval(scoped, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved}); err != nil {
		t.Fatal(err)
	}
	settle := approvalChange{from: approvalStatusApproved, status: approvalStatusExecuted, activity: []any{"activity", "acct_1", "store_owner", "write", "member", "service", "{}"}}
	if _, err := svc.transitionApproval(scoped, row, settle); err != nil {
		t.Fatal(err)
	}
	row["id"] = "second"
	if err := svc.insertStoreRow(scoped, "approvals", row); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.transitionApproval(scoped, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.transitionApproval(scoped, row, settle); err == nil {
		t.Fatal("duplicate event should roll back settlement")
	}
	db, kind, _, _ := svc.artifactDB()
	if kind == "sqlite" {
		if _, err := db.Exec("CREATE TRIGGER skip_activity BEFORE INSERT ON _graphjin_capability_activity BEGIN SELECT RAISE(IGNORE); END"); err != nil {
			t.Fatal(err)
		}
		settle.activity[0] = "skipped"
		if _, err := svc.transitionApproval(scoped, row, settle); err == nil {
			t.Fatal("ignored activity should roll back settlement")
		}
	}
	if after, err := svc.approvalRow(scoped, "second"); err != nil || after["status"] != approvalStatusApproved {
		t.Fatalf("failed activity committed approval: %v %v", after, err)
	}
	insertWatchEventFixture(t, svc, scoped, "evt_remove", "expired", storeNow())
	if n, err := svc.deleteWatchAndEvents(scoped, "expired"); err != nil || n != 1 {
		t.Fatalf("remove expired watch events: n=%d %v", n, err)
	}
	if row, err := svc.internalWatchEventStoreRow(scoped, "evt_remove"); err != nil || row != nil {
		t.Fatalf("orphaned event: %+v %v", row, err)
	}
}
