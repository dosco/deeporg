package serv

import (
	"context"
	"encoding/json"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type chatApprovalView struct {
	Origin     chatArtifactOrigin `json:"origin,omitzero"`
	Status     string             `json:"status,omitempty"`
	Error      string             `json:"error,omitempty"`
	CanCheck   bool               `json:"can_check_commit,omitempty"`
	Outcome    any                `json:"outcome,omitempty"`
	CanDecide  bool               `json:"can_decide,omitempty"`
	CanApprove bool               `json:"can_approve,omitempty"`
	Legacy     bool               `json:"legacy,omitempty"`
}

// Keep scheduled, delegated and specialized approvals on their existing
// surfaces. Only a private chat's own ordinary data mutations are anchored.
func ordinaryChatApproval(row map[string]any) bool {
	if stringMapValue(row, "origin") != approvalOriginChat || stringMapValue(row, "thread_id") == "" ||
		stringMapValue(row, "run_id") == "" || stringMapValue(row, "watch_id") != "" ||
		stringMapValue(row, "delegated_by") != "" || stringMapValue(row, "run_as_id") != "" ||
		stringMapValue(mapFromAny(parseJSONValue(stringMapValue(row, "preview_json"))), "kind") != "" {
		return false
	}
	var actions []string
	if json.Unmarshal([]byte(stringMapValue(row, "actions")), &actions) != nil || len(actions) == 0 {
		return false
	}
	for _, action := range actions {
		switch action {
		case gjagent.CapabilityActionDataInsert, gjagent.CapabilityActionDataUpdate, gjagent.CapabilityActionDataDelete:
		default:
			return false
		}
	}
	return true
}

func (s *graphjinService) loadChatApproval(ctx context.Context, id, thread, message string) (chatApprovalView, error) {
	var view chatApprovalView
	owner, ok := artifactUserID(ctx)
	if !ok || isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) ||
		!s.canReadChatArtifactThread(ctx, thread) {
		return view, errApprovalNotFound
	}
	row, err := s.approvalRow(ctx, id)
	if err != nil {
		return view, err
	}
	if !matchesThreadOwner(row, owner, workAccountID(ctx)) || stringMapValue(row, "thread_id") != thread {
		return view, errApprovalNotFound
	}
	ordinary := ordinaryChatApproval(row)
	if message == "" && !ordinary {
		return view, errApprovalNotFound
	}
	// Inbox only knows the approval ID. The run is bounded to the owned
	// thread, and the answer must carry the exact same proposal and hash.
	filters := []gql.Predicate{
		chatArtifactMessageScope(ctx, thread), gql.Eq("run_id", stringMapValue(row, "run_id")),
	}
	if message != "" {
		filters = append(filters, gql.Eq("id", message))
	}
	messages, err := s.internalStoreRows(ctx, s.storeQuery("messages", "id seq response_json").Where(filters...))
	if err != nil {
		return view, err
	}
	for _, entry := range messages {
		var resp gjagent.Response
		if json.Unmarshal([]byte(jsonMapString(entry, "response_json")), &resp) != nil ||
			resp.Status != gjagent.StatusNeedsApproval || resp.PermissionContext || resp.DocumentSelection != nil ||
			resp.Approval == nil || resp.Approval.ID != id || resp.Approval.Hash != stringMapValue(row, "hash") {
			continue
		}
		if !core.SourceAccessStillCurrent(ctx) {
			break
		}
		if !ordinary {
			return chatApprovalView{Legacy: true}, nil
		}
		status := approvalStatus(row, time.Now())
		view = chatApprovalView{
			Origin: chatArtifactOrigin{Thread: thread, Message: stringMapValue(entry, "id"), Seq: int64MapValue(entry, "seq")},
			Status: status, Error: stringMapValue(row, "error"), CanCheck: approvalCanCheckCommit(row), Outcome: approvalOutcomeAPI(row),
		}
		if message == "" {
			return chatApprovalView{Origin: view.Origin, Status: status}, nil
		}
		view.CanDecide = status == approvalStatusPending && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)
		view.CanApprove = view.CanDecide && s.approvalStillPermitted(withAgentCaller(ctx), row) == nil
		if view.CanApprove && approvalDigest(row) != "" {
			details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
			_, err := s.reviewedApprovalTargets(withAgentCaller(ctx), row, details, stringMapValue(row, "query"),
				stringMapValue(row, "variables_json"), stringMapValue(row, "namespace"))
			view.CanApprove = err == nil
		}
		return view, nil
	}
	return view, errApprovalNotFound
}
