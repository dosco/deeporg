package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var errApprovalWatchLease = errors.New("the time-limited routine changed, was paused or expired. A new run must propose the change")

type approvalWatchLease struct {
	Count      *countApproval   `json:"count,omitempty"`
	Blueprint  *blueprintAction `json:"blueprint,omitempty"`
	Permission string           `json:"permission,omitempty"`
	WatchID    string           `json:"watch_id"`
	EventID    string           `json:"event_id"`
	Pin        string           `json:"pin"`
	Expires    time.Time        `json:"expires_at"`
}

func storedApprovalWatchLease(row map[string]any) *approvalWatchLease {
	var detail struct {
		Lease *approvalWatchLease `json:"watch_lease"`
	}
	_ = json.Unmarshal([]byte(stringMapValue(row, "summary_json")), &detail)
	return detail.Lease
}

func reviewedEffectDigest(target string, lease *approvalWatchLease) string {
	if lease == nil {
		return target
	}
	if lease.Blueprint != nil {
		target = reviewKey(target, "blueprint", documentHash(lease.Blueprint))
	}
	if lease.Count != nil {
		target = reviewKey(target, "count", documentHash(lease.Count))
	}
	if lease.Permission != "" {
		target = reviewKey(target, "permission", lease.Permission)
	}
	return reviewKey(target, lease.WatchID, lease.EventID, lease.Pin, lease.Expires.UTC().Format(time.RFC3339Nano))
}

func (s *graphjinService) proposalWatchLease(ctx context.Context, origin runOrigin, owner, account string) (*approvalWatchLease, error) {
	if grant, ok := ctx.Value(permissionProposalKey{}).(approvalWatchLease); ok {
		return &grant, nil
	}
	if origin.WatchID == "" || (origin.Origin != approvalOriginRoutine && origin.Origin != approvalOriginContinuation) {
		return nil, nil
	}
	watch, err := s.internalWatchStoreRow(ctx, origin.WatchID)
	if err != nil {
		return nil, err
	}
	ephemeral := watchLifecycle(stringMapValue(watch, "lifecycle")) == "ephemeral"
	if !ephemeral && origin.WatchLease != "" {
		return nil, errApprovalWatchLease
	}
	if !ephemeral {
		return nil, nil
	}
	end, ok := parseWatchTime(stringMapValue(watch, "lease_expires_at"))
	if !ok || !watchRowRunnable(watch) || !matchesThreadOwner(watch, owner, account) ||
		origin.WatchLease != "" && origin.WatchLease != stringMapValue(watch, "lease_expires_at") {
		return nil, errApprovalWatchLease
	}
	event, err := s.internalWatchEventStoreRow(ctx, origin.EventID)
	if err != nil {
		return nil, err
	}
	evidenceJSON := jsonMapString(event, "evidence_json")
	evidence := mapFromAny(parseJSONValue(evidenceJSON))
	if !matchesThreadOwner(event, owner, account) || stringMapValue(event, "watch_id") != origin.WatchID ||
		stringMapValue(evidence, "lease_expires_at") == "" || !watchEventLeaseMatches(watch, evidenceJSON) {
		return nil, errApprovalWatchLease
	}
	return &approvalWatchLease{WatchID: origin.WatchID, EventID: origin.EventID, Pin: watchReviewPin(watch, ""), Expires: end}, nil
}

func (s *graphjinService) checkApprovalWatchLease(ctx context.Context, row map[string]any, lease *approvalWatchLease) (*approvalCount, error) {
	if lease != nil && lease.Blueprint != nil {
		return nil, s.checkBlueprintLease(ctx, row, lease)
	}
	if strings.HasPrefix(stringMapValue(row, "id"), permissionApprovalPrefix) || lease != nil && lease.Permission != "" {
		return s.checkPermissionApproval(ctx, row, lease)
	}
	if lease == nil {
		return nil, nil
	}
	origin := runOrigin{Origin: stringMapValue(row, "origin"), WatchID: stringMapValue(row, "watch_id"), EventID: stringMapValue(row, "event_id")}
	current, err := s.proposalWatchLease(ctx, origin, stringMapValue(row, "owner_id"), stringMapValue(row, "account_id"))
	if err != nil {
		return nil, err
	}
	if current == nil || current.WatchID != lease.WatchID || current.EventID != lease.EventID ||
		current.Pin != lease.Pin || !current.Expires.Equal(lease.Expires) {
		return nil, errApprovalWatchLease
	}
	return nil, nil
}
