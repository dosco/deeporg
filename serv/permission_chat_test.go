package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestLiveChatArtifactSmoke(t *testing.T) {
	if os.Getenv("GJ_CHAT_ARTIFACT_LIVE") != "1" {
		t.Skip("set GJ_CHAT_ARTIFACT_LIVE=1 for the billable Luna smoke test")
	}
	cfg := liveLoadConfig(t)
	model := cfg.LeadModelConfig()
	if model.Provider != "openai" || model.Model != "gpt-6-luna" {
		t.Fatalf("chat artifact smoke requires Luna, got %s/%s", model.Provider, model.Model)
	}
	t.Logf("lead and Blueprint drafts use %s/%s", model.Provider, model.Model)
	t.Run("permission_approval", func(t *testing.T) { testPermissionChatResumesAfterAnotherMemberApproves(t, &cfg) })
	t.Run("recurring_blueprint", func(t *testing.T) { testRecurringBlueprintDraftFromLeadChat(t, &cfg) })
}

func TestPermissionChatResumesAfterAnotherMemberApproves(t *testing.T) {
	testPermissionChatResumesAfterAnotherMemberApproves(t, nil)
}

func testPermissionChatResumesAfterAnotherMemberApproves(t *testing.T, live *gjagent.Config) {
	t.Helper()
	f, admin, report := permissionReportFixture(t)
	s := f.service
	login := externalWorkspaceContext(t, s, workspaceAccessFixtureClaims())
	requester := f.scope(login, f.ops)
	reviewer := s.workspaceContext(t.Context(), admin.principal, admin.member)
	intent := permissionIntent{Kind: "temporary", Reviewer: admin.member.owner(), Report: report.ID,
		Purpose: "Cover the support queue", Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Limit: 3}
	thread, err := s.createThread(requester, threadSpec{Title: "Cover the queue"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := stringMapValue(thread, "id")
	account, sender := f.ops.account(), f.ops.owner()
	message := permissionSmokeMessage(t, s, requester, threadID, intent, live)
	call := permissionChatClient(t, s, threadID, stringMapValue(message, "id"))
	if v := call(requester, "", 200); v.Status != "draft" || v.Review == nil {
		t.Fatal("draft", jsonText(v))
	} else if proposed, err := decodePermissionIntent(v.Review.Draft); err != nil || proposed.Kind != intent.Kind || proposed.Report != intent.Report ||
		proposed.Limit != intent.Limit || proposed.Expires != intent.Expires || v.Review.CanDecide {
		t.Fatal("draft changed the report, limits or approver", jsonText(v), err)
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

func permissionSmokeMessage(t *testing.T, s *graphjinService, ctx context.Context, thread string, intent permissionIntent, live *gjagent.Config) map[string]any {
	t.Helper()
	if live != nil {
		s.conf().Agent.Provider, s.conf().Agent.Model, s.conf().Agent.APIKeyEnv = live.Provider, live.Model, live.APIKeyEnv
		s.conf().Agent.TimeoutSeconds = live.TimeoutSeconds
		lead, err := newGraphJinLeadRunner(s, agentConfigFromService(s.conf()), &statelessWorker{})
		if err != nil {
			t.Fatal(err)
		}
		req := gjagent.Request{Instruction: fmt.Sprintf("I’m covering the support queue. Please help me request three opens of the published Ticket status report before %s. Report ID %s. Reviewing admin membership %s.", intent.Expires, intent.Report, intent.Reviewer)}
		run, err := s.prepareThreadRunWith(ctx, thread, &req, threadRunOptions{Interactive: true, Chat: &chatInput{}})
		if err != nil {
			t.Fatal(err)
		}
		reply, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, lead, "", time.Now())(nil)
		if err != nil || !reply.PermissionContext || len(reply.PermissionReviews) != 1 {
			t.Fatal("live access draft", reply.Status, reply.Answer, reply.Errors, err)
		}
		rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("run_id", run.runID), gql.Eq("role", "assistant")))
		if err != nil || len(rows) != 1 {
			t.Fatal("stored approval draft", err)
		}
		return rows[0]
	}
	agent := permissionsAgent{s: s}
	_, review, err := agent.PermissionTool(withAgentCaller(ctx), "plan_permissions", json.RawMessage(jsonText(intent)))
	if err != nil || review == nil || review.CanDecide || !permissionChatDraft(*review) {
		t.Fatal("preview", review, err)
	}
	owner, _ := artifactUserID(ctx)
	response := gjagent.Response{Status: gjagent.StatusAnswered, Answer: "I prepared a private access review.", PermissionContext: true,
		PermissionBinding: s.permissionChatBinding(ctx), PermissionReviews: []gjagent.PermissionReview{*review}}
	message, err := s.appendMessage(ctx, messageSpec{ThreadID: thread, Role: "assistant", Status: "answered",
		Content: permissionChatPlaceholder, ResponseJSON: s.storedResponseJSON(response), AccountID: workAccountID(ctx), OwnerID: owner})
	if err != nil {
		t.Fatal(err)
	}
	return message
}
