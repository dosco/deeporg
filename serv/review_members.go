package serv

import "context"

type reviewRecipient struct {
	ID       string
	Created  int64
	Instance string
}

func reviewerValue(recipient *reviewRecipient) reviewRecipient {
	if recipient == nil {
		return reviewRecipient{}
	}
	return *recipient
}

func (q humanReview) namedReviewer() reviewRecipient {
	if q.Reviewer != nil {
		return *q.Reviewer
	}
	if p := q.RoutineSetup; p != nil {
		return reviewRecipient{ID: p.Recipient, Created: p.RecipientCreated, Instance: p.RecipientInstance}
	}
	return reviewRecipient{}
}

func (q humanReview) audienceKey() string {
	if q.BotSkill != nil {
		if q.needsSkillSharing() {
			return reviewKey("skill-owner", q.Account, q.Namespace, q.Owner)
		}
		if !q.BotSkill.ChangedAt.IsZero() && q.BotSkill.Proposal.Previous != nil {
			return skillHistoryKey(q.Account, q.BotSkill.Proposal.ID)
		}
		if q.Decider != "" {
			return reviewKey("skill-publisher", q.Account, q.Namespace)
		}
		return reviewKey("skill-owner", q.Account, q.Namespace, q.BotSkill.Owner)
	}
	if q.Blueprint != nil && q.Decider != "" {
		return reviewKey("blueprint", q.Account, q.Namespace, q.Decider)
	}
	if reviewer := q.namedReviewer(); reviewer.ID != "" {
		return memberReviewAudience(q.Account, q.Namespace, reviewer.ID)
	}
	return reviewKey(q.Account, q.Namespace, q.Route, q.Group)
}

func memberReviewAudience(account, ns, recipient string) string {
	// Retain the key already stored for pending named routine reviews.
	return reviewKey(account, ns, "routine_setup", recipient)
}

func (s *graphjinService) canReviewAsRole(role string) bool {
	return role != "" && systemRootAllowed(s.conf(), reviewsRootTable, systemActionRead, role) &&
		systemRootAllowed(s.conf(), reviewsRootTable, systemActionUpdate, role)
}

func (s *graphjinService) reviewRecipientForEmail(ctx context.Context, owner, email string) (*localAccount, string) {
	if s.accounts == nil || !validAccountEmail(email) {
		return nil, ""
	}
	person, recipient, role, err := s.localRecipient(ctx, email)
	if err != nil || person == nil || recipient == owner || !s.canReviewAsRole(role) {
		return nil, ""
	}
	return person, recipient
}

func (s *graphjinService) namedReviewerCurrent(ctx context.Context, q humanReview) bool {
	reviewer := q.namedReviewer()
	if reviewer.ID == "" || reviewer.ID == q.Owner {
		return false
	}
	person, role, err := s.localWorkLogin(ctx, reviewer.ID, q.Account)
	return err == nil && person.matchesInstance(reviewer.Created, reviewer.Instance) && s.canReviewAsRole(role)
}

func (s *graphjinService) notifyNamedReviewer(ctx context.Context, q humanReview, title string) {
	s.notifyReviewMember(ctx, q, q.namedReviewer().ID, title)
}

func (s *graphjinService) notifyReviewMember(ctx context.Context, q humanReview, recipient, title string) {
	s.notify(ctx, notification{OwnerID: recipient, AccountID: q.Account, Kind: "review", Severity: notificationSeverityAction,
		Title: title, RefKind: "review", RefID: q.ID, Link: "/user/inbox", DedupeKey: "review:" + q.ID})
}
