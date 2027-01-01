package serv

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestPermissionChatResumesAfterAnotherMemberApproves(t *testing.T) {
	f, admin, report := permissionReportFixture(t)
	s := f.service
	login := externalWorkspaceContext(t, s, workspaceAccessFixtureClaims())
	requester := f.scope(login, f.ops)
	reviewer := s.workspaceContext(t.Context(), admin.principal, admin.member)
	intent := permissionIntent{Kind: "temporary", Reviewer: admin.member.owner(), Report: report.ID,
		Purpose: "Cover the support queue", Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Limit: 3}
	agent := permissionsAgent{s: s}
	_, review, err := agent.PermissionTool(withAgentCaller(requester), "plan_permissions", json.RawMessage(jsonText(intent)))
	if err != nil || review == nil || review.CanDecide || !permissionChatDraft(*review) {
		t.Fatal("preview", review, err)
	}
	thread, err := s.createThread(requester, threadSpec{Title: "Cover the queue"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := stringMapValue(thread, "id")
	account, sender := f.ops.account(), f.ops.owner()
	response := gjagent.Response{Status: gjagent.StatusAnswered, Answer: "I prepared a private access review.", PermissionContext: true,
		PermissionBinding: s.permissionChatBinding(requester), PermissionReviews: []gjagent.PermissionReview{*review}}
	message, err := s.appendMessage(requester, messageSpec{ThreadID: threadID, Role: "assistant", Status: "answered",
		Content: permissionChatPlaceholder, ResponseJSON: s.storedResponseJSON(response), AccountID: account, OwnerID: sender})
	if err != nil {
		t.Fatal(err)
	}
	call := permissionChatClient(t, s, threadID, stringMapValue(message, "id"))
	if v := call(requester, "", 200); v.Status != "draft" || v.Review == nil {
		t.Fatal("draft", jsonText(v))
	}
	if v := call(requester, "{}", 200); v.Status != approvalStatusPending || v.Approval != nil || v.Review == nil {
		t.Fatal("requester received a decision action or lost the draft", jsonText(v))
	}
	if v := call(requester, "", 200); v.Status != approvalStatusPending || v.Approval != nil {
		t.Fatal("pending request not recovered", jsonText(v))
	}
	if v := call(f.scope(login, f.finance), "", 404); v.Review != nil {
		t.Fatal("another account could get the requester chat", jsonText(v))
	}
	if _, response, err := s.readChatArtifactMessage(reviewer, threadID, stringMapValue(message, "id")); err == nil || response.PermissionContext {
		t.Fatal("reviewer could get requester chat")
	}
	approvals, err := s.listApprovals(reviewer)
	if err != nil || len(approvals) != 1 {
		t.Fatal(approvals, err)
	}
	id := stringMapValue(approvals[0], "id")
	if strings.Contains(jsonText(approvalAPIRow(approvals[0], time.Now())), threadID) {
		t.Fatal("reviewer saw the private thread address")
	}
	owner := admin.member.owner()
	notice, err := s.notificationForOwner(reviewer, notificationID(owner, account, approvalPendingKey(id)), owner, account)
	if err != nil || stringMapValue(notice, "link") != "/user/inbox" {
		t.Fatal("reviewer notification", notice, err)
	}
	decision, err := s.decideApproval(reviewer, id, "approve", stringMapValue(approvals[0], "hash"))
	if err != nil || decision["status"] != approvalStatusExecuted {
		t.Fatal("owner decision", decision, err)
	}
	view := call(requester, "", 200)
	if view.Status != approvalStatusExecuted || view.Approval != nil || strings.Contains(jsonText(view), "tickets / 42") {
		t.Fatal("requester could not reopen their receipt or saw reviewer-only scope", jsonText(view))
	}
	notice, err = s.notificationForOwner(requester, notificationID(sender, account, "access-decision:"+id), sender, account)
	if err != nil || stringMapValue(notice, "link") != chatArtifactURL(threadID, int64MapValue(message, "seq")) {
		t.Fatal("requester notification missing original message", notice, err)
	}
	if v := call(requester, "{}", 200); v.Status != approvalStatusExecuted {
		t.Fatal("retry reopened a completed request", jsonText(v))
	}
}
