package serv

import (
	"context"
	"database/sql"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Only the selected grant supplies the record and transition. The count
// author, watch payload and rows being counted cannot supply write inputs.
type countApproval struct {
	// Transient assignment proof for the proposal insert. The lease's
	// existing task and monitor pin still guard the decision.
	source          approvalSource
	Scheduled       bool        `json:",omitempty"`
	Goal            *policyGoal `json:",omitempty"`
	Task, Case, Pin string
	Started         time.Time
	Direction       string
	Threshold       int
	Record          string `json:",omitempty"`
	AutoRule        string `json:",omitempty"`
}

type countApprovalOwner struct{}

type countActionOption struct {
	blueprintGrant
	ActionPolicy *recordActionPolicy `json:"action_policy,omitempty"`
	Limit        int                 `json:"limit,omitempty"`
	Name         string              `json:"name"`
	Scope        recordScope         `json:"scope"`
	Expires      int64               `json:"expires"`
}

// The delegated update must be able to re-read the count in its transaction.
func (s *graphjinService) countActionSource(ctx context.Context, publication string) bool {
	pubs, err := s.blueprintPublications(ctx, "")
	if err != nil {
		return false
	}
	for _, p := range pubs {
		if blueprintPublicationID(p) == publication {
			return p.Rule.Database == s.gj().DefaultDatabase()
		}
	}
	return false
}

func (s *graphjinService) countActionMember(ctx context.Context) (workspaceMembership, bool) {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	store := s.blueprintStore()
	db, _, _, ready := s.artifactDB()
	return m, ok && ready && store != nil && store.db == db && s.workspaceDirectory != nil &&
		s.workspaceDirectory.db == db && m.owner() == workspaceScope(ctx).membership && m.account() == workAccountID(ctx) &&
		s.approvalsEnabled() && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) &&
		s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)
}

func (s *graphjinService) countGrantEligible(ctx context.Context, m workspaceMembership, p permission) bool {
	return (p.Kind == "record" && p.ActionPolicy == nil || p.Kind == recordPolicyGrant && p.ActionPolicy != nil) &&
		p.Issuer == m.MembershipID && p.Recipient == p.Issuer &&
		p.Trigger == "" && p.Scope.To != "" && len(p.Scope.Fields) == 1 &&
		p.Scope.Source == s.gj().DefaultDatabase() && p.Role != workspaceIdentityRole && p.Role == workspaceScope(ctx).role
}

func (s *graphjinService) countActionOptions(ctx context.Context) ([]countActionOption, error) {
	m, ok := s.countActionMember(ctx)
	if !ok {
		return nil, nil
	}
	d := s.workspaceDirectory
	var out []countActionOption
	after := ""
	for {
		page, err := d.listPermissions(ctx, permissionMemberActor(m), after)
		if err != nil {
			return nil, err
		}
		for _, p := range page {
			after = p.ID
			if s.countGrantEligible(ctx, m, p) && p.Proposal == "" && s.permissionActive(ctx, d.db, m.ID, p, s.conf().storeVersion, time.Now()) == "active" {
				out = append(out, countActionOption{blueprintGrant: blueprintGrant{p.ID, p.Authority}, Name: p.Name,
					Scope: p.Scope, Expires: p.Expires, ActionPolicy: p.ActionPolicy, Limit: p.Limit})
			}
		}
		if len(page) < 51 {
			return out, nil
		}
	}
}

func (s *graphjinService) unclaimedCountGrant(ctx context.Context, key blueprintGrant) (permission, error) {
	return s.countActionGrant(ctx, key, false)
}

func (s *graphjinService) countActionGrant(ctx context.Context, key blueprintGrant, runningPolicy bool) (permission, error) {
	m, ok := s.countActionMember(ctx)
	if !ok || key.ID == "" {
		return permission{}, errPermissionEnded
	}
	d := s.workspaceDirectory
	db := accessConnection(ctx, d.db)
	p, err := d.permission(ctx, db, m.ID, key.ID)
	if err != nil || p.Authority != key.Authority || !s.countGrantEligible(ctx, m, p) || p.Proposal != "" {
		return permission{}, errPermissionEnded
	}
	state := s.permissionActive(ctx, db, m.ID, p, s.conf().storeVersion, time.Now())
	if state != "active" && !(runningPolicy && p.Kind == recordPolicyGrant && state == "exhausted") {
		return permission{}, errPermissionEnded
	}
	return p, nil
}

func (s *graphjinService) readyCountGrant(ctx context.Context, key blueprintGrant, in standingInput, runningPolicy bool) (permission, error) {
	p, err := s.countActionGrant(ctx, key, runningPolicy)
	if err != nil || in.publication.Rule.Database != p.Scope.Source {
		return permission{}, errPermissionEnded
	}
	if p.Kind == recordPolicyGrant {
		return p, nil
	}
	_, err = s.permissionData(ctx, p)
	return p, err
}

func (s *graphjinService) requestCountAction(ctx context.Context, w standingWorkflow, m standingMonitor, in standingInput) error {
	p, err := s.readyCountGrant(ctx, m.Mapping.Count.Grant, in, m.PolicyAction)
	if err != nil {
		return err
	}
	b := countApproval{
		source: in.source,
		Task:   w.ReportTask, Case: m.Case, Pin: m.Pin, Started: m.Started,
		Direction: m.Mapping.Count.Direction, Threshold: m.Mapping.Count.Threshold,
	}
	if p.Kind == recordPolicyGrant {
		b.Scheduled = in.scheduled && len(p.ActionPolicy.Then) > 0
		return s.requestPolicyChanges(ctx, p, m, b)
	}
	p.Proposal = permissionApprovalPrefix + taskRandomHex()
	return s.proposePermissionUpdate(ctx, p, &b)
}

func (b countApproval) matches(m standingMonitor) bool {
	return m.Active && !m.Unknown && b.Case != "" && m.Case == b.Case && b.Pin == m.Pin &&
		m.Started.Equal(b.Started) && m.Report != nil && m.Report.ID == b.Task &&
		m.Mapping.Count.Direction == b.Direction && m.Mapping.Count.Threshold == b.Threshold
}

// Reserve the case, record the permission use and insert the Inbox item
// in the existing Blueprint approval transaction. A failed preview, stale
// revision or rolled back insert leaves the grant available for a later tick.
func (s *graphjinService) claimCountApproval(ctx context.Context, tx *sql.Tx, l *approvalWatchLease) (permission, error) {
	b := l.Count
	w := reportMonitor(b.Task)
	m, rev, err := s.loadStanding(ctx, w)
	if err != nil || !b.matches(m) || !m.CountBreach || m.CountApproval != "" || len(m.Outcomes) == 0 {
		return permission{}, errPermissionEnded
	}
	p, err := s.unclaimedCountGrant(ctx, m.Mapping.Count.Grant)
	if err != nil || l.Permission != p.ID {
		return permission{}, errPermissionEnded
	}
	if p.Kind == recordPolicyGrant {
		if err := s.reservePolicyChange(ctx, &p, &m, l); err != nil {
			return permission{}, err
		}
	} else {
		if b.Goal != nil || b.Record != "" || b.AutoRule != "" || l.Pin != documentHash(p.ID, p.Authority, p.Scope) {
			return permission{}, errPermissionEnded
		}
		m.CountApproval = l.EventID
	}
	m.Outcomes[len(m.Outcomes)-1].Requests++
	local := *s.blueprintStore()
	local.tx = tx
	return p, saveStandingMonitor(ctx, &local, w, m, rev)
}

// A fresh, permitted reading from the same check that validates the
// request. Keep the underlying record, grant and calculation private.
type approvalCount struct {
	Name      string `json:"name"`
	Count     string `json:"count"`
	Direction string `json:"direction"`
	Threshold int    `json:"threshold"`
}

// Permission approvals already guard the old field value and verify the new
// one before commit. Also require the same open case and a fresh breach on
// the reviewed write's snapshot. A case in its recovery interval is not
// sufficient evidence to make a change.
func (s *graphjinService) checkCountApproval(ctx context.Context, p permission, b countApproval, completed int) (*approvalCount, error) {
	owner, deciding := ctx.Value(countApprovalOwner{}).(context.Context)
	if !deciding {
		owner = ctx
	}
	db := s.dbs()[p.Scope.Source]
	if db == nil || !core.SourceAccessStillCurrent(ctx) || ctx.Err() != nil {
		return nil, errPermissionEnded
	}
	if tx, ok := accessConnection(ctx, db).(*sql.Tx); ok {
		owner = s.blueprintTxContext(owner, db, tx)
		owner = context.WithValue(owner, metricReadTxKey{}, tx)
	}
	member, ok := s.countActionMember(owner)
	if !ok || !s.countGrantEligible(owner, member, p) {
		return nil, errPermissionEnded
	}
	w := reportMonitor(b.Task)
	m, _, err := s.loadStanding(owner, w)
	if err != nil || !b.matches(m) || m.PolicyAction != (p.Kind == recordPolicyGrant) || m.Mapping.Count.Grant != (blueprintGrant{p.ID, p.Authority}) {
		return nil, errPermissionEnded
	}
	if p.Kind == recordPolicyGrant {
		if err := s.checkPolicyRecord(owner, p, m, b, completed); err != nil {
			return nil, err
		}
	} else if m.CountApproval != p.Proposal {
		return nil, errPermissionEnded
	}
	in, err := s.standingInput(owner, w, m, !deciding || b.AutoRule != "")
	if err != nil || in.pin != m.Pin || in.publication.Rule.Database != p.Scope.Source {
		return nil, errPermissionEnded
	}
	r, err := s.readStanding(owner, w, m, in, time.Now().UTC())
	if err != nil || !r.Breach || !core.SourceAccessStillCurrent(owner) {
		return nil, errPermissionEnded
	}
	return &approvalCount{Name: in.publication.Rule.Name, Count: r.Count, Direction: b.Direction, Threshold: b.Threshold}, nil
}

func (s *graphjinService) countActionStatus(ctx context.Context, m standingMonitor) string {
	key := m.Mapping.Count.Grant
	if key.ID == "" {
		return ""
	}
	if m.CountApproval == "" {
		if _, err := s.unclaimedCountGrant(ctx, key); err != nil {
			return "unavailable"
		}
		if m.CountBreach {
			return "blocked"
		}
		return "ready"
	}
	member, ok := s.countActionMember(ctx)
	if !ok {
		return "unavailable"
	}
	row, err := s.approvalRow(ctx, m.CountApproval)
	if err != nil || !matchesThreadOwner(row, member.owner(), member.account()) {
		return "unavailable"
	}
	l := storedApprovalWatchLease(row)
	if l == nil || l.Count == nil || l.Permission != key.ID {
		return "unavailable"
	}
	status := approvalStatus(row, time.Now())
	if status == approvalStatusPending {
		if _, err := s.approvalGrant(ctx, row, l); err != nil || !l.Count.matches(m) {
			return "unavailable"
		}
		if !m.CountBreach {
			return "waiting"
		}
	}
	return status
}
