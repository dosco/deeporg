package serv

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// ReviewDelegation is an operator's current binding for an external identity.
// It cannot grant a different role at consent time, or supply group claims.
type ReviewDelegation struct {
	UserID    string `mapstructure:"user_id" jsonschema:"required"`
	Role      string `mapstructure:"role" jsonschema:"required"`
	AccountID string `mapstructure:"account_id"`
	Namespace string `mapstructure:"namespace"`
}

func validateReviewDelegations(c *Config) error {
	seen := map[string]bool{}
	for _, d := range c.ReviewDelegations {
		key := reviewKey(d.UserID, d.AccountID, d.Namespace)
		if d.UserID == "" || d.Role == "" || seen[key] {
			return fmt.Errorf("review_delegations requires a unique user_id, account_id and namespace, and an explicit role")
		}
		seen[key] = true
		for _, field := range []string{d.UserID, d.AccountID, d.Namespace, d.Role} {
			if field != "" && (!validReviewText(field, 256) || strings.Contains(field, "*")) {
				return fmt.Errorf("review_delegations requires exact identities without wildcard values")
			}
		}
		if !configuredBackgroundRole(c, d.Role) {
			return fmt.Errorf("review_delegations role %q is unavailable", d.Role)
		}
	}
	return nil
}

// Only the proof of consent lives in the versioned review. Never persist
// credentials, a copy of the user's groups, or a role to replay later.
type reviewGrant struct {
	Local bool
	Pin   string
}

type reviewAuthority struct {
	grant reviewGrant
	owner context.Context
	runAs func(context.Context) context.Context
}

func (q humanReview) backgroundAs() string {
	if q.ServicePin != "" {
		return "service"
	}
	return "owner"
}

func (s *graphjinService) serviceReviewPin(profile string, instructions *gjagent.ProfileInstructions) string {
	id := s.conf().Agent.ServiceIdentity
	if !id.Configured() || instructions == nil || profile == "" {
		return ""
	}
	parts := []string{profile, instructions.Name, instructions.Instructions, id.UserID, id.Role}
	if instructions.Goals != "" || instructions.Knowledge != "" || len(instructions.Skills) != 0 {
		parts = append(parts, instructions.Goals, instructions.Knowledge)
		for _, skill := range instructions.Skills {
			parts = append(parts, skill.ID, skill.Name, skill.Description, skill.Content)
		}
	}
	return reviewKey(parts...)
}

func (s *graphjinService) delegatedReviewRole(ctx context.Context, q humanReview) string {
	user := q.Owner
	if s.workspaceDirectory != nil {
		g, err := s.workspaceDirectory.grant(ctx, q.Owner, q.Account)
		if err != nil || g.principal.localID != "" {
			return ""
		}
		user = fmt.Sprint(g.principal.id)
	}
	for _, d := range s.conf().ReviewDelegations {
		if d.UserID == user && d.AccountID == q.Account && d.Namespace == q.Namespace {
			return d.Role
		}
	}
	return ""
}

// Resolve a new owner context from the account store or the operator's
// current binding. No request context (including a reviewer's) is inherited.
func (s *graphjinService) reviewAuthority(q humanReview, local bool) *reviewAuthority {
	ctx := context.Background()
	if q.Owner == "" || q.Namespace != s.reviewNamespace(ctx) || !time.Now().Before(q.Expires) {
		return nil
	}
	var role, revision, email, instance string
	if local {
		if s.accounts == nil {
			return nil
		}
		a, scopedRole, err := s.localWorkLogin(ctx, q.Owner, q.Account)
		if err != nil || a == nil || a.Disabled {
			return nil
		}
		if a.Role != accountRoleAdmin && a.Role != accountRoleUser && !s.customRoleDefined(a.Role) {
			return nil
		}
		role, email = scopedRole, a.Email
		instance = a.InstanceID
		revision = reviewKey(fmt.Sprint(a.CreatedAt), fmt.Sprint(a.SessionsAfter), email, instance)
	} else {
		role = s.delegatedReviewRole(ctx, q)
	}
	if role == "" || strings.EqualFold(role, "anon") || !s.watchRoleAllowed(role) || trustedWatchOwnerRole(role, true) != role {
		return nil
	}
	ctx = s.ownerContext(ctx, q.Owner, role, q.Account)
	if ctx.Err() != nil {
		return nil
	}
	if local {
		ctx.Value(core.IdentityVarsKey).(map[string]any)[core.UserEmailVar] = email
		ctx = context.WithValue(ctx, localAccountInstanceKey{}, instance)
	}
	// In particular, a requester_group cannot be verified offline.
	if !s.canResumeReview(ctx, q) || !s.reviewWorkCurrent(ctx, q) {
		return nil
	}
	thread, err := s.threadStoreRow(ctx, q.Thread)
	if err != nil || !privateReviewThread(ctx, thread, q.WatchID) || stringMapValue(thread, "status") != "open" || stringMapValue(thread, "profile") != q.Profile {
		return nil
	}
	if q.Ranking != "" {
		route, _ := s.reviewRouteFor(ctx, q.Route)
		if _, pin, err := s.rankingRead(q.Namespace, route.Ranking); err != nil || pin != q.Ranking {
			return nil
		}
	}
	a := &reviewAuthority{}
	origin := runOrigin{Origin: approvalOriginContinuation, WatchID: q.WatchID, Profile: q.Profile}
	if q.Profile != "" || q.ServicePin != "" {
		// Only a routine that actually used the service may request it
		// again. Revalidate the profile, admin, account and service role.
		if q.WatchID == "" || q.ServicePin == "" || q.Profile == "" || !s.identityRoleIsAdmin(ctx) {
			return nil
		}
		svc := s.conf().Agent.ServiceIdentity
		profile, err := s.visibleProfileRow(ctx, q.Profile)
		if err != nil || profile == nil || stringMapValue(profile, "account_id") != q.Account || !s.watchRoleAllowed(svc.Role) || trustedWatchOwnerRole(svc.Role, true) != svc.Role ||
			s.serviceReviewPin(q.Profile, s.requestProfile(ctx, thread)) != q.ServicePin {
			return nil
		}
		run, err := s.runStoreRow(ctx, q.Run)
		if err != nil || !matchesThreadOwner(run, q.Owner, q.Account) || stringMapValue(run, "thread_id") != q.Thread ||
			stringMapValue(run, "delegated_by") != q.Owner || stringMapValue(run, "run_as_id") != svc.UserID {
			return nil
		}
		a.runAs = s.routineServiceIdentity(ctx, watchRuntimeDefinition{ID: q.WatchID, OwnerID: q.Owner, AccountID: q.Account}, watchAgentConfig{Profile: q.Profile})
		if a.runAs == nil {
			return nil
		}
		origin.DelegatedBy, origin.RunAsID, origin.RunAsRole = q.Owner, svc.UserID, svc.Role
	}
	a.owner = withRunOrigin(ctx, origin)
	a.grant = reviewGrant{Local: local, Pin: reviewKey(q.ID, q.WorkPin, q.ServicePin, q.Ranking, q.Route, q.Group, q.Owner, q.Account, q.Namespace, role, revision)}
	return a
}

// Consent requires the authenticated owner's current role and account instance.
func (s *graphjinService) reviewOffer(ctx context.Context, q humanReview) *reviewAuthority {
	if q.Delegation != nil || q.Status != reviewWaiting || len(q.History) >= reviewCoordinationLimit || !q.owned(ctx) || !s.canResumeReview(ctx, q) {
		return nil
	}
	localID, local := localWorkOwner(ctx)
	if local && localID != q.Owner {
		return nil
	}
	a := s.reviewAuthority(q, local)
	if a == nil || runtimeRoleClass(a.owner) != runtimeRoleClass(ctx) ||
		(local && localAccountInstance(a.owner) != localAccountInstance(ctx)) {
		return nil
	}
	return a
}

func (s *graphjinService) checkedReviewAuthority(q humanReview) *reviewAuthority {
	if q.Delegation == nil {
		return nil
	}
	a := s.reviewAuthority(q, q.Delegation.Local)
	if a == nil || a.grant != *q.Delegation {
		return nil
	}
	return a
}

// Losing authority never spends a model attempt or silently changes identity.
func (s *graphjinService) requireManualReview(ctx context.Context, q *humanReview) error {
	q.Delegation, q.ManualOnly = nil, true
	q.Status, q.RetryAt = reviewReady, time.Time{}
	q.addEvent("background_unavailable", "", "", time.Now().UTC())
	if err := s.saveReview(ctx, q); err != nil {
		return err
	}
	s.recordTaskReview(ctx, *q)
	s.reviewNotice(ctx, *q)
	return nil
}

// In embedded mode a review runs in its own loop so a slow read cannot
// delay recovery of other expired runs.
func (s *graphjinService) runReviewQueue(ctx context.Context) {
	defer s.revisionConsumerWG.Done()
	ticker := time.NewTicker(threadSweepInterval)
	defer ticker.Stop()
	for {
		if err := s.continueQueuedReviews(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil && s.log != nil {
			s.log.Warnf("review continuation failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *graphjinService) continueQueuedReviews(ctx context.Context, now time.Time) error {
	if s.conf().artifactSourceReadOnly() || ctx.Err() != nil {
		return nil
	}
	rows, err := s.readReviews(ctx, gql.Eq("state", "queued"))
	if err != nil {
		return err
	}
	var first error
	for i := range rows {
		q := &rows[i]
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if q.Namespace != s.reviewNamespace(context.Background()) || now.Before(q.RetryAt) {
			continue
		}
		err = s.continueQueuedReview(ctx, q, now)
		if err != nil && !errors.Is(err, errReviewStale) && first == nil {
			first = err
		}
	}
	return first
}

func (s *graphjinService) continueQueuedReview(ctx context.Context, q *humanReview, now time.Time) error {
	if q.BotSkill != nil && q.BotSkill.Run != nil {
		return s.checkRunningBlueprintSkill(ctx, q, now)
	}
	a := s.checkedReviewAuthority(*q)
	if a == nil || !now.Before(q.Expires) {
		return s.requireManualReview(ctx, q)
	}
	_, err := s.resumeReview(a.owner, q, "", a)
	return err
}
