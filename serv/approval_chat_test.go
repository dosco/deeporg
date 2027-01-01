package serv

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestDataApprovalChatResumesExactReview(t *testing.T) {
	t.Run("chat decision", func(t *testing.T) { testDataApprovalChatResumesExactReview(t, false) })
	t.Run("Inbox decision", func(t *testing.T) { testDataApprovalChatResumesExactReview(t, true) })
}

func testDataApprovalChatResumesExactReview(t *testing.T, fromInbox bool) {
	t.Helper()
	f, ctx := formFixture(t, gjagent.WriteApprovalRequired)
	s := f.svc
	db := s.dbs()["app"]
	if _, err := db.Exec("INSERT INTO orders(id,status) VALUES(1,'open')"); err != nil {
		t.Fatal(err)
	}
	thread, err := s.createThread(ctx, threadSpec{Title: "Approve order change"})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(thread, "id")
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	const run = "run_order"
	_, approval, err := rt.(*serviceAgentRuntime).ProposeWrite(withRunThread(ctx, tid, run), map[string]any{"query": approvalTestWrite})
	if err != nil || approval == nil {
		t.Fatal("propose", err)
	}
	owner, _ := artifactUserID(ctx)
	appendReply := func(resp gjagent.Response) map[string]any {
		t.Helper()
		row, err := s.appendMessage(ctx, messageSpec{
			ThreadID: tid, RunID: run, Role: "assistant", Status: resp.Status, Content: "Review the order change",
			OwnerID: owner, AccountID: workAccountID(ctx), ResponseJSON: s.storedResponseJSON(resp),
		})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	hs := &HttpService{}
	hs.Store(s)
	handler := hs.AgentApprovals(nil, nil)
	call := func(ctxID, thread, message, body string, code int) chatApprovalView {
		t.Helper()
		actor := ctx
		if ctxID == "reader" {
			actor = f.scoped(t, f.reader)
		}
		path := routeAgentApprovals + "/" + approval.ID + "?" + url.Values{
			"view": {"chat"}, "thread": {thread}, "message": {message},
		}.Encode()
		result := shareRequest(handler, actor, path, body)
		var view chatApprovalView
		if result.Code != code || json.Unmarshal(result.Body.Bytes(), &view) != nil {
			t.Fatal(result.Code, result.Body.String())
		}
		return view
	}
	// A notice can arrive before the answer commits. The first reply in the
	// run is never enough to identify the card for this particular approval.
	unrelated := appendReply(gjagent.Response{Status: gjagent.StatusAnswered})
	call("", tid, "", "", http.StatusNotFound)
	message := appendReply(gjagent.Response{Status: gjagent.StatusNeedsApproval, Approval: approval})
	mid := stringMapValue(message, "id")
	seq := int64MapValue(message, "seq")

	view := call("", tid, "", "", http.StatusOK)
	if view.Origin.Message != mid || view.Origin.Seq != seq || view.CanDecide {
		t.Fatal("Inbox link did not resolve to the exact message", view)
	}
	if persisted := call("", tid, mid, "", http.StatusOK); persisted.Status != approvalStatusPending || !persisted.CanDecide || !persisted.CanApprove {
		t.Fatal("reload lost the pending approval", persisted)
	}
	call("reader", tid, mid, "", http.StatusNotFound)
	call("", "other-thread", mid, "", http.StatusNotFound)
	approve := jsonText(map[string]string{"decision": "approve", "hash": approval.Hash})
	call("", tid, stringMapValue(unrelated, "id"), approve, http.StatusNotFound)
	call("", tid, mid, `{"decision":"approve","hash":"stale"}`, http.StatusConflict)
	if got := orderStatus(t, db, 1); got != "open" {
		t.Fatal("invalid decision applied a change", got)
	}

	decisionPath := routeAgentApprovals + "/" + approval.ID
	if !fromInbox {
		decisionPath += "?" + url.Values{"view": {"chat"}, "thread": {tid}, "message": {mid}}.Encode()
	}
	decision := shareRequest(handler, ctx, decisionPath, approve)
	if decision.Code != http.StatusOK || orderStatus(t, db, 1) != "closed" {
		t.Fatal("decision did not apply", decision.Code, decision.Body.String())
	}
	if v := call("", tid, mid, "", http.StatusOK); v.Status != approvalStatusExecuted || v.CanDecide || v.Origin.Seq != seq {
		t.Fatal("original card did not resume the decision", v)
	}
	call("", tid, mid, approve, http.StatusConflict)
}
