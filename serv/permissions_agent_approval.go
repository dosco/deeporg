package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
)

const (
	routePermissionRequests = "/api/v1/access/requests"
	accessApprovalPrefix    = "apr_access_"
)

type permissionApprovalRequest struct {
	Sender  string                `json:"sender"`
	Review  string                `json:"review"`
	Command *permissionCommand    `json:"command,omitempty"`
	Patch   *workspaceAccessPatch `json:"patch,omitempty"`
	Managed bool                  `json:"managed,omitempty"`
	Chat    *chatArtifactOrigin   `json:"chat,omitempty"`
}

func (s1 *HttpService) permissionRequestHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Cache-Control", "private, no-store")
		chat := r.URL.Path == routePermissionRequests+"/chat"
		if r.Method != http.MethodPost && !(chat && r.Method == http.MethodGet) {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		requested, _ := r.Context().Value(workspaceRequestedKey{}).(int64)
		m, _ := r.Context().Value(workspaceContextKey{}).(workspaceMembership)
		if requested == 0 || requested != m.ID || isAgentCaller(r.Context()) || !consoleSameOrigin(r) {
			workspaceError(w, http.StatusNotFound, errAccessResourceUnavailable.Error())
			return
		}
		if chat {
			s.servePermissionChatRequest(w, r)
			return
		}
		var body struct {
			Draft  json.RawMessage `json:"draft"`
			Review string          `json:"review"`
		}
		if !decodePermissionBody(http.MaxBytesReader(w, r.Body, 8192), &body) {
			workspaceError(w, http.StatusBadRequest, errPermissionInput.Error())
			return
		}
		if r.URL.Path == routePermissionRequests+"/preview" {
			in, err := decodePermissionIntent(body.Draft)
			if err != nil || in.Kind != "section" || in.Nonce == "" || in.Minutes != 0 || body.Review != "" {
				workspaceError(w, 400, errPermissionInput.Error())
				return
			}
			ctx := r.Context()
			caller, err := s.currentPermissionMember(ctx)
			if err != nil {
				workspaceError(w, 404, errAccessResourceUnavailable.Error())
				return
			}
			config, err := s.workspaceAccessConfigRevision(ctx)
			if err != nil {
				workspaceError(w, 409, errWorkspacePolicyConflict.Error())
				return
			}
			p, err := s.planPermissions(ctx, caller, in, config)
			if err != nil || p.review.Review == "" || !s.workspaceRevisionCurrent(ctx, caller.member, config) {
				workspaceError(w, 409, "The section request is unavailable. Check the deadline and your preview in My access.")
				return
			}
			writeJSONStatus(w, 200, p.review)
			return
		}
		id, err := s.requestPermissionApproval(r.Context(), body.Draft, body.Review)
		switch {
		case err == nil:
			writeJSONStatus(w, http.StatusOK, map[string]string{"id": id})
		case errors.Is(err, errApprovalDecided):
			workspaceError(w, http.StatusConflict, "This request has already been reviewed. Check Inbox or My access for the result.")
		case errors.Is(err, errWorkspacePolicyConflict), errors.Is(err, errPermissionEnded):
			workspaceError(w, http.StatusConflict, "Access or the proposed effects changed. Ask for a fresh preview.")
		case errors.Is(err, errPermissionInput):
			workspaceError(w, http.StatusBadRequest, errPermissionInput.Error())
		case errors.Is(err, errAccessResourceUnavailable):
			workspaceError(w, http.StatusNotFound, errAccessResourceUnavailable.Error())
		default:
			workspaceError(w, http.StatusServiceUnavailable, "The approval request could not be verified. Try again.")
		}
	}), ah)
}

func (s *graphjinService) requestPermissionApproval(ctx context.Context, raw json.RawMessage, review string) (string, error) {
	return s.requestPermissionApprovalAt(ctx, raw, review, nil)
}

func (s *graphjinService) permissionApprovalID(ctx context.Context, member workspaceMembership, in permissionIntent, review string) (string, error) {
	account, sender := member.account(), member.owner()
	if in.Kind != "bot_check" {
		return accessApprovalPrefix + documentHash(account, sender, in, review)[:32], nil
	}
	// A new nonce, purpose or deadline must not re-file a denied bot request
	// for the same task revision and fixed calculation.
	bot, err := s.permissionBotID(ctx, in.Bot)
	if err != nil {
		return "", errAccessResourceUnavailable
	}
	task, err := s.currentGoalTask(ctx, sender, account, in.Task)
	if err != nil {
		return "", errAccessResourceUnavailable
	}
	return accessApprovalPrefix + documentHash(botCheckGrant, account, sender, bot, in.Task, task, in.Source, in.Record)[:32], nil
}

func (s *graphjinService) requestPermissionApprovalAt(ctx context.Context, raw json.RawMessage, review string, chat *chatArtifactOrigin) (string, error) {
	if isAgentCaller(ctx) || !s.approvalsEnabled() || !s.notificationsEnabled() ||
		!s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead) {
		return "", errAccessResourceUnavailable
	}
	if len(review) != 64 {
		return "", errPermissionInput
	}
	in, err := decodePermissionIntent(raw)
	if err != nil {
		return "", err
	}
	if !permissionIntentFields[in.Kind].approval || in.Nonce == "" || in.Minutes != 0 {
		return "", errPermissionInput
	}
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		return "", errAccessResourceUnavailable
	}
	account, sender := caller.member.account(), caller.member.owner()
	id, err := s.permissionApprovalID(ctx, caller.member, in, review)
	if err != nil {
		return "", err
	}
	if row, err := s.approvalRow(ctx, id); err != nil {
		return "", err
	} else if row != nil {
		return s.deliverPermissionApproval(ctx, row, sender, review)
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return "", err
	}
	p, err := s.planPermissions(ctx, caller, in, config)
	if err != nil {
		return "", err
	}
	if p.review.Review != review {
		return "", errWorkspacePolicyConflict
	}
	if p.approver.member.owner() == sender && (!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) ||
		!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)) {
		return "", errAccessResourceUnavailable
	}
	if p.approver.member.owner() != sender && p.approver.principal.localID != "" {
		person, err := s.grantLogin(ctx, p.approver)
		if err != nil || person == nil {
			return "", errAccessResourceUnavailable
		}
	}
	if !s.workspaceRevisionCurrent(ctx, caller.member, config) {
		return "", errWorkspacePolicyConflict
	}
	now := time.Now().UTC()
	expires := now.Add(s.approvalTTL())
	if p.command != nil && p.command.Expires > 0 {
		expires = expires.Truncate(time.Second)
		if deadline := time.Unix(p.command.Expires, 0); deadline.Before(expires) {
			expires = deadline
		}
	}
	binding := permissionApprovalRequest{Sender: sender, Review: review, Command: p.command, Patch: p.patch, Managed: p.managed, Chat: chat}
	vars := mustMarshalString(binding)
	owner := p.approver.member.owner()
	summary := p.review.Title
	effects := p.review.Effects
	if owner != sender && p.command != nil {
		effects = []gjagent.PermissionEffect{{Label: "Requested by", Text: permissionPersonLabel("", sender)}}
		if caller.member.Role != "admin" && p.command.Action == "issue" {
			// Only the reviewing admin sees the private report definition.
			report, err := s.workspaceDirectory.permission(ctx, s.workspaceDirectory.db, caller.member.ID, p.command.Report)
			if err != nil || report.Kind != "report" || report.Revoked || report.Invalidated {
				return "", errAccessResourceUnavailable
			}
			summary = "Review " + report.Name
			scope := report.Scope
			effects = append(effects, gjagent.PermissionEffect{Label: "Report scope", Text: scope.Source + " / " + scope.Table + " / " + scope.Record + ". Fields: " + strings.Join(scope.Fields, ", ") + "."})
		}
		effects = append(effects, p.review.Effects...)
	}
	preview := mustMarshalString(map[string]any{"kind": "permissions", "effects": effects,
		"shared_profile": in.Kind == "profile_source" || in.Kind == "remove_profile"})
	digest := documentHash(preview, account, expires.Format(time.RFC3339Nano))
	row := map[string]any{
		"id": id, "owner_id": owner, "owner_role": p.approver.member.Role, "account_id": account, "origin": "permissions",
		"query": "", "variables_json": vars, "actions": "[]", "status": approvalStatusPending,
		"summary_json": mustMarshalString(map[string]string{"text": summary, "target_digest": digest}),
		"preview_json": preview, "created_at": now.Format(time.RFC3339Nano), "expires_at": expires.Format(time.RFC3339Nano),
		"hash": approvalHash("", vars, "", owner, p.approver.member.Role, digest),
	}
	if _, err := s.internalStoreRows(ctx, s.storeQuery("approvals", approvalStoreFields).Insert(row)); err != nil {
		// A racing request can store the same proposal. Reuse its receipt.
		stored, lookupErr := s.approvalRow(ctx, id)
		if lookupErr != nil || stored == nil {
			return "", err
		}
		row = stored
	}
	return s.deliverPermissionApproval(ctx, row, sender, review)
}

func (s *graphjinService) workspaceRevisionCurrent(ctx context.Context, m workspaceMembership, config string) bool {
	now, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil || now != config {
		return false
	}
	dir := s.workspaceDirectory
	header, err := dir.accessHeader(ctx, dir.db, m.ID)
	return err == nil && header.version == workspaceScope(ctx).version
}

func (s *graphjinService) deliverPermissionApproval(ctx context.Context, row map[string]any, sender, review string) (string, error) {
	var binding permissionApprovalRequest
	if json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &binding) != nil ||
		binding.Sender != sender || !s.workspaceRowAllowed(ctx, row) {
		return "", errAccessResourceUnavailable
	}
	status := approvalStatus(row, time.Now())
	if status == approvalStatusExpired {
		return "", errPermissionEnded
	}
	if status != approvalStatusPending {
		return "", errApprovalDecided
	}
	if binding.Review != review {
		return "", errWorkspacePolicyConflict
	}
	if _, err := s.workspaceDirectory.grant(ctx, stringMapValue(row, "owner_id"), workAccountID(ctx)); err != nil {
		return "", errAccessResourceUnavailable
	}
	// The list and notification never expose the requested record or
	// assignment. Click through the owner-scoped approval reader.
	n := approvalPendingNotification(row, "Open the access review to see who needs access, its limits, and the effects of approving it.")
	n.Title = "An access request needs your approval"
	if binding.Chat != nil && n.OwnerID == binding.Sender {
		n.Link = binding.Chat.url()
	}
	if err := s.storeNotification(ctx, n, time.Now()); err != nil {
		return "", err
	}
	return stringMapValue(row, "id"), nil
}

func (s *graphjinService) decidePermissionApproval(ctx context.Context, row map[string]any, decision string) (map[string]any, error) {
	if isAgentCaller(ctx) || !s.approvalsEnabled() || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) ||
		!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
		return nil, errApprovalNotFound
	}
	current, err := s.currentPermissionMember(ctx)
	if err != nil || !matchesThreadOwner(row, current.member.owner(), current.member.account()) {
		return nil, errApprovalNotFound
	}
	var binding permissionApprovalRequest
	if json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &binding) != nil ||
		(binding.Command == nil) == (binding.Patch == nil) ||
		approvalDigest(row) != documentHash(stringMapValue(row, "preview_json"), current.member.account(), stringMapValue(row, "expires_at")) {
		return nil, errApprovalStale
	}
	if binding.Managed && current.member.Role != "admin" {
		return nil, errApprovalNotFound
	}
	if decision == "reject" {
		out, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusRejected})
		if err == nil {
			s.notifyPermissionDecision(ctx, row, binding, current.member, approvalStatusRejected)
		}
		return out, err
	}
	if decision != "approve" {
		return nil, errApprovalNotFound
	}
	if _, err := s.workspaceDirectory.grant(ctx, binding.Sender, current.member.account()); err != nil {
		return nil, errApprovalStale
	}
	if err := s.claimApproval(ctx, row); err != nil {
		return nil, err
	}
	// After claiming, let the domain transaction finish even if the
	// browser disconnects. The exact preview is still verified by the
	// domain commit. A claimed approval is never executed twice.
	applyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalSettlementTimeout)
	defer cancel()
	m := current.member
	if c := binding.Command; c != nil {
		actor := permissionMemberActor(m)
		if binding.Managed {
			actor = managedPermissionActor(current)
		}
		_, err = s.changePermission(applyCtx, actor, *c, false)
	} else {
		patch := *binding.Patch
		actor := accessAuditActor{userID: current.principal.id, membershipID: m.MembershipID, comment: patch.Comment}
		_, err = s.applyAccessPatch(applyCtx, m.ID, actor, patch)
	}
	status, message := approvalStatusExecuted, ""
	if err != nil {
		status, message = approvalStatusFailed, "The access change could not be confirmed. Open My access or Account access to check the result before preparing a new review."
		if errors.Is(err, errWorkspacePolicyConflict) || errors.Is(err, errPermissionEnded) || errors.Is(err, errAccessResourceUnavailable) || errors.Is(err, errPermissionInput) {
			message = "Access or the proposed effects changed. Prepare and review a fresh request."
		}
	}
	out, err := s.transitionApproval(applyCtx, row, approvalChange{from: approvalStatusApproved, status: status, message: message})
	if err == nil {
		s.notifyPermissionDecision(applyCtx, row, binding, m, status)
	}
	return out, err
}

func (s *graphjinService) notifyPermissionDecision(ctx context.Context, row map[string]any, binding permissionApprovalRequest, reviewer workspaceMembership, status string) {
	sender := binding.Sender
	if sender == reviewer.owner() && binding.Chat == nil {
		return
	}
	account := reviewer.account()
	if _, err := s.workspaceDirectory.grant(ctx, sender, account); err != nil {
		return
	}
	title, body := "Your access request needs a fresh review", "Check My access before preparing another request."
	switch status {
	case approvalStatusExecuted:
		title, body = "Your access request was approved", "Open My access to use the approved permission."
	case approvalStatusRejected:
		title, body = "Your access request was declined", ""
	}
	link := ""
	if binding.Chat != nil {
		link = binding.Chat.url()
		body = "Return to the original chat to see the decision."
	}
	s.notify(ctx, notification{OwnerID: sender, AccountID: account, Kind: "permission_review",
		Title: title, Body: body, Link: link, DedupeKey: "access-decision:" + stringMapValue(row, "id")})
}

// Management approvals must not remain readable after demotion, even when
// the person still has access to their original Inbox and ordinary approvals.
func (s *graphjinService) permissionApprovalReadable(ctx context.Context, row map[string]any) bool {
	if !strings.HasPrefix(stringMapValue(row, "id"), accessApprovalPrefix) {
		return true
	}
	if isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) {
		return false
	}
	var binding permissionApprovalRequest
	if json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &binding) != nil {
		return false
	}
	caller, err := s.currentPermissionMember(ctx)
	return err == nil && (!binding.Managed || caller.member.Role == "admin")
}
