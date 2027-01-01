package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type permissionChatView struct {
	Status   string                    `json:"status"`
	Review   *gjagent.PermissionReview `json:"review,omitempty"`
	Approval map[string]any            `json:"approval,omitempty"`
}

func permissionChatDraft(review gjagent.PermissionReview) bool {
	return review.PanelAction == "" && len(review.Draft) != 0 && len(review.Review) == 64
}

func (s *graphjinService) permissionChatStatus(ctx context.Context, resp gjagent.Response, card gjagent.PermissionReview) (permissionChatView, error) {
	stale := permissionChatView{Status: "stale"}
	if !resp.PermissionContext || resp.PermissionBinding == "" || !permissionChatDraft(card) {
		return stale, errThreadNotFound
	}
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		return stale, errThreadNotFound
	}
	in, err := decodePermissionIntent(card.Draft)
	if err != nil || !permissionIntentFields[in.Kind].approval || in.Nonce == "" || in.Minutes != 0 {
		return stale, errThreadNotFound
	}
	current := s.permissionChatBinding(ctx)
	if current == "" || !core.SourceAccessStillCurrent(ctx) {
		return stale, errThreadNotFound
	}
	id := card.ApprovalRef
	if in.Kind != "bot_check" || id == "" {
		id, err = s.permissionApprovalID(ctx, caller.member, in, card.Review)
		if err != nil {
			return stale, nil
		}
	}
	if !strings.HasPrefix(id, accessApprovalPrefix) {
		return stale, errThreadNotFound
	}
	row, err := s.approvalRow(ctx, id)
	if err != nil {
		return stale, err
	}
	if row != nil {
		var receipt permissionApprovalRequest
		if !s.workspaceRowAllowed(ctx, row) || json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &receipt) != nil ||
			receipt.Sender != caller.member.owner() {
			return stale, errThreadNotFound
		}
		if receipt.Review != card.Review {
			// A different draft for this task revision already used its
			// single approval slot. Its receipt belongs to that draft.
			return stale, nil
		}
		own := matchesThreadOwner(row, caller.member.owner(), caller.member.account())
		if own && receipt.Managed && caller.member.Role != "admin" {
			return stale, nil
		}
		now := time.Now()
		view := permissionChatView{Status: approvalStatus(row, now)}
		if current == resp.PermissionBinding {
			view.Review = &card
			if own && view.Status == approvalStatusPending && s.permissionApprovalReadable(ctx, row) &&
				s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
				if _, ok := s.verifyPermissionChatDraft(ctx, caller, in, card.Review); !ok {
					return stale, nil
				}
				view.Approval = s.approvalReviewDetail(ctx, row, now)
			}
		} else if own && view.Status == approvalStatusPending {
			return stale, nil
		}
		return view, nil
	}
	if current != resp.PermissionBinding {
		return stale, nil
	}
	verified, ok := s.verifyPermissionChatDraft(ctx, caller, in, card.Review)
	if !ok {
		return stale, nil
	}
	return permissionChatView{Status: "draft", Review: verified}, nil
}

func (s *graphjinService) verifyPermissionChatDraft(ctx context.Context, caller workspaceGrant, in permissionIntent, review string) (*gjagent.PermissionReview, bool) {
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return nil, false
	}
	plan, err := s.planPermissions(ctx, caller, in, config)
	if err != nil || plan.review.Review != review || !s.workspaceRevisionCurrent(ctx, caller.member, config) {
		return nil, false
	}
	return &plan.review, true
}

func (s *graphjinService) servePermissionChatRequest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	query := r.URL.Query()
	slot, err := strconv.Atoi(query.Get("slot"))
	if err != nil || slot < 0 {
		workspaceError(w, http.StatusBadRequest, errPermissionInput.Error())
		return
	}
	origin, resp, err := s.readChatArtifactMessage(ctx, query.Get("thread"), query.Get("message"))
	if err != nil || slot >= len(resp.PermissionReviews) || resp.DocumentSelection != nil {
		workspaceError(w, http.StatusNotFound, errAccessResourceUnavailable.Error())
		return
	}
	if r.Method == http.MethodPost && !decodePermissionBody(http.MaxBytesReader(w, r.Body, 1024), &struct{}{}) {
		workspaceError(w, http.StatusBadRequest, errPermissionInput.Error())
		return
	}
	card := resp.PermissionReviews[slot]
	view, err := s.permissionChatStatus(ctx, resp, card)
	if r.Method == http.MethodPost && err == nil && view.Review != nil &&
		(view.Status == "draft" || view.Status == approvalStatusPending) {
		_, requestErr := s.requestPermissionApprovalAt(ctx, card.Draft, card.Review, &origin)
		view, err = s.permissionChatStatus(ctx, resp, card)
		if view.Status == "draft" && err == nil {
			err = requestErr
		}
	}
	switch {
	case errors.Is(err, errThreadNotFound) || !core.SourceAccessStillCurrent(ctx):
		workspaceError(w, http.StatusNotFound, errAccessResourceUnavailable.Error())
	case err != nil:
		workspaceError(w, http.StatusConflict, "Couldn’t verify this access request. Reload the card to check its status.")
	default:
		writeJSONStatus(w, http.StatusOK, view)
	}
}
