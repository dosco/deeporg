package serv

import (
	"context"
	"errors"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

// Keep existing deterministic run IDs so a redelivered trigger always finds
// its own run. The replica token distinguishes journalled attempts from older
// runs which have no input or checkpoints to resume.
const backgroundTokenPrefix = "bg_"

type backgroundTurn struct {
	Origin                           runOrigin
	Routine, Changed                 bool
	ReviewID, ApprovalID             string
	Fallback, NotifyTitle, NotifyKey string
	NotifyAlways                     bool
}

type backgroundAuthority struct {
	runAs    func(context.Context) context.Context
	review   *humanReview
	approval map[string]any
	watch    watchRuntimeDefinition
	event    watchDeliveryEvent
	cfg      watchAgentConfig
}

type backgroundAuthorityKey struct{}

func backgroundAgent(ctx context.Context) context.Context {
	if auth, _ := ctx.Value(backgroundAuthorityKey{}).(*backgroundAuthority); auth != nil && auth.runAs != nil {
		return auth.runAs(ctx)
	}
	return ctx
}

// Re-open current records on every takeover. Neither the queue message nor
// the saved input grants permission to use a watch or a service identity.
func (s *graphjinService) backgroundOwner(in chatInput) (context.Context, string, error) {
	ctx := context.Background()
	b := in.Background
	origin := b.Origin
	a := &backgroundAuthority{}
	var pin string
	if b.ReviewID != "" {
		q, err := s.loadReview(ctx, b.ReviewID)
		if err != nil {
			return nil, "", err
		}
		if q == nil || q.Status != reviewRunning || q.Owner != in.Owner || q.Account != in.Account {
			return nil, "", errChatAccess
		}
		authority := s.checkedReviewAuthority(*q)
		if authority == nil {
			return nil, "", errChatAccess
		}
		a.review, a.runAs = q, authority.runAs
		ctx = authority.owner
		pin = reviewKey(q.Version, authority.grant.Pin)
	} else {
		if !s.backgroundWorkspaceMember(ctx, in.Owner, in.Account, in.Role) {
			return nil, "", errChatAccess
		}
		ctx = withRunOrigin(s.ownerContext(ctx, in.Owner, in.Role, in.Account), origin)
		if ctx.Err() != nil {
			return nil, "", errChatAccess
		}
		if b.Routine {
			if !s.watchesEnabled() {
				return nil, "", errChatAccess
			}
			row, err := s.internalWatchStoreRow(ctx, origin.WatchID)
			if err != nil {
				return nil, "", err
			}
			event, err := s.internalWatchEventStoreRow(ctx, origin.EventID)
			if err != nil {
				return nil, "", err
			}
			if row == nil || event == nil || !matchesThreadOwner(row, in.Owner, in.Account) || !matchesThreadOwner(event, in.Owner, in.Account) || stringMapValue(event, "watch_id") != origin.WatchID {
				return nil, "", errChatAccess
			}
			a.watch = watchScheduleDefinition(s, row)
			a.watch.SavedQueryName = stringMapValue(row, "saved_query_name")
			a.event = watchDeliveryEventFromRow(event)
			if !watchEventCanRun(row, a.event.EvidenceJSON) {
				return nil, "", errChatAccess
			}
			a.event.claim = stringMapValue(event, "delivery_status")
			delivery, ok, err := parseWatchDeliveryConfig(a.event.DeliveryJSON)
			if err != nil || !ok || !delivery.threadDelivery() || delivery.Agent.Profile != origin.Profile || !strings.HasPrefix(a.event.claim, "sending:") {
				return nil, "", errChatAccess
			}
			a.cfg = delivery.Agent
			pin = reviewKey(a.watch.runtimeKey(), a.event.claim, a.event.DataHash, a.event.DeliveryJSON)
		} else if b.ApprovalID != "" {
			row, err := s.approvalRow(ctx, b.ApprovalID)
			if err != nil {
				return nil, "", err
			}
			if !s.approvalsEnabled() || row == nil || !matchesThreadOwner(row, in.Owner, in.Account) || approvalOutcomeText(row) == "" {
				return nil, "", errChatAccess
			}
			a.approval = row
			pin = reviewKey(approvalRef(row).Version, stringMapValue(row, "hash"))
		} else {
			return nil, "", errChatAccess
		}
		if origin.RunAsID != "" {
			identity := s.conf().Agent.ServiceIdentity
			if identity.UserID != origin.RunAsID || identity.Role != origin.RunAsRole || origin.DelegatedBy != in.Owner {
				return nil, "", errChatAccess
			}
			a.runAs = s.routineServiceIdentity(ctx, watchRuntimeDefinition{ID: origin.WatchID, OwnerID: in.Owner, AccountID: in.Account}, watchAgentConfig{Profile: origin.Profile})
			if a.runAs == nil {
				return nil, "", errChatAccess
			}
		}
	}
	ctx = context.WithValue(ctx, backgroundAuthorityKey{}, a)
	agent := backgroundAgent(ctx)
	if agent.Err() != nil || !core.SourceAccessStillCurrent(agent) {
		return nil, "", errChatAccess
	}
	return ctx, reviewKey(pin, in.Owner, in.Account, chatScope(agent)), nil
}

func (s *graphjinService) checkRunGrant(in chatInput) func() bool {
	return func() bool {
		owner, grant, err := s.chatOwner(in)
		return err == nil && in.Config == s.conf().storeVersion && grant == in.Grant && chatScope(owner) == in.Scope && core.SourceAccessStillCurrent(owner)
	}
}

func (s *graphjinService) resumeBackgroundRun(ctx, owner context.Context, in chatInput, run *threadRun, req gjagent.Request) taskqueue.Outcome {
	a := owner.Value(backgroundAuthorityKey{}).(*backgroundAuthority)
	run.runAs = a.runAs
	agent := backgroundAgent(owner)
	req.Capabilities = s.agentCapabilityProfile(agent)
	req.ChangeAlreadyMade = in.Background.Changed
	var err error
	switch {
	case a.review != nil:
		runner, e := s.reviewContinuationRunner(a.review)
		if e != nil {
			return taskqueue.Outcome{Err: errChatUnavailable}
		}
		_, err = s.executeReviewRun(owner, a.review, run, req, runner)
	case a.approval != nil:
		b := in.Background
		s.executeApprovalRun(owner, agent, a.approval, approvalTurn{runID: run.runID, fallback: b.Fallback, notifyTitle: b.NotifyTitle, notifyKey: b.NotifyKey, notifyAlways: b.NotifyAlways}, run, req)
	default:
		var receipt map[string]any
		receipt, err = s.executeRoutineRun(owner, agent, a.watch, a.event, a.cfg, run, req)
		if run.committed {
			status := "delivered"
			if err != nil {
				status = "failed"
			}
			if e := s.completeWatchDelivery(ctx, a.event, status, 1, receipt); e != nil {
				return taskqueue.Outcome{Err: errChatUnavailable}
			}
			if status == "delivered" && a.cfg.Once {
				s.retireFollowUpWatch(ctx, a.watch.ID)
			}
		}
	}
	if !run.committed && !errors.Is(err, errChatFenced) {
		return taskqueue.Outcome{Err: errChatUnavailable}
	}
	return taskqueue.Outcome{}
}
