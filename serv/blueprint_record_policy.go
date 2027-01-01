package serv

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

// A policy's counters belong to the permission, across all schedules and
// cases. The case separately remembers every attempted record, including
// rejections. Keep the key out of the permission journal and the watch.
func (s *graphjinService) requestPolicyChanges(ctx context.Context, p permission, m standingMonitor, b countApproval) error {
	remaining := p.remainingToday(time.Now())
	if remaining == 0 {
		return nil
	}
	keys, err := s.policyRecords(ctx, p)
	if err != nil {
		return err
	}
	decision := s.policyAutonomy(p)
	var blocked bool
	for _, record := range keys {
		key := record.key
		if remaining == 0 {
			break
		}
		ref := documentHash(p.ID, key)
		if m.Requests[ref].ID != "" || !s.policyRecordFree(ctx, p, ref, b) {
			continue
		}
		target := p
		target.Scope.Record = key
		if err := s.checkPermissionTransition(ctx, target); err != nil {
			// A visible record need not be writable by this role.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		target.Proposal = permissionApprovalPrefix + taskRandomHex()
		b.Record, b.AutoRule = key, decision.Rule
		if len(p.ActionPolicy.Then) > 0 {
			meta, err := s.permissionTable(ctx, target.Scope, false)
			if err != nil {
				return err
			}
			b.Goal = &policyGoal{Source: p.Scope.Source, Schema: meta.Schema, Table: p.Scope.Table, Key: record.literal, Changes: p.changes()}
			target.Proposal = goalApprovalPrefix + taskRandomHex()
		}
		if err := s.proposePermissionUpdate(ctx, target, &b); err != nil {
			// A record can meet the filters but have no permitted route.
			// Keep looking for other matches without spending its allowance.
			if errors.Is(err, errBlueprintRoute) {
				blocked = true
				continue
			}
			return err
		}
		remaining--
		// An earlier automatic change may itself have ended the breach.
		// Each proposal and update independently checks the live count.
		if b.AutoRule != "" && remaining > 0 {
			input, err := s.standingInput(ctx, reportMonitor(b.Task), m, true)
			if err != nil || input.pin != m.Pin {
				return errPermissionEnded
			}
			reading, err := s.readStanding(ctx, reportMonitor(b.Task), m, input, time.Now())
			if err != nil || !reading.Breach {
				return err
			}
		}
	}
	if blocked {
		return errBlueprintRoute
	}
	return nil
}

func (s *graphjinService) policyRecordFree(ctx context.Context, p permission, ref string, b countApproval) bool {
	id := p.Claims[ref]
	if id == "" {
		return true
	}
	row, err := s.approvalRow(ctx, id)
	if err != nil || !matchesThreadOwner(row, p.issuer(), workAccountID(ctx)) {
		return false
	}
	l := storedApprovalWatchLease(row)
	if l == nil || l.Count == nil || l.Permission != p.ID || l.Count.Case == b.Case {
		return false
	}
	switch approvalStatus(row, time.Now()) {
	case approvalStatusExecuted, approvalStatusExpired, approvalStatusRejected:
		return true
	case approvalStatusPending:
		// A stopped or recovered monitor permanently fences that proposal.
		prior, _, err := s.loadStanding(ctx, reportMonitor(l.Count.Task))
		return err == nil && (!prior.Active || prior.Case != l.Count.Case || !prior.Started.Equal(l.Count.Started))
	default:
		// A claimed write without a confirmed result needs reconciliation.
		return false
	}
}

func (s *graphjinService) reservePolicyChange(ctx context.Context, p *permission, m *standingMonitor, l *approvalWatchLease) error {
	b := *l.Count
	ref := documentHash(p.ID, b.Record)
	bound := p.Scope
	bound.Record = b.Record
	if p.ActionPolicy == nil || (len(p.ActionPolicy.Then) > 0) != (b.Goal != nil) {
		return errPermissionEnded
	}
	if b.Goal != nil {
		target := *p
		target.Scope = bound
		if !l.policyGoal() || !b.Goal.matches(target) {
			return errPermissionEnded
		}
	}
	if b.Record == "" || l.Pin != documentHash(p.ID, p.Authority, bound) || m.Requests[ref].ID != "" ||
		!s.policyRecordFree(ctx, *p, ref, b) || p.remainingToday(time.Now()) == 0 {
		return errPermissionEnded
	}
	if p.Claims == nil {
		p.Claims = make(map[string]string)
	}
	if m.Requests == nil {
		m.Requests = make(map[string]standingRequest)
	}
	p.Claims[ref] = l.EventID
	m.Requests[ref] = standingRequest{ID: l.EventID, Evidence: documentHash(b.Started)}
	return nil
}

func (s *graphjinService) checkPolicyRecord(ctx context.Context, p permission, m standingMonitor, b countApproval, completed int) error {
	scope := p.Scope
	target, ok := s.documentFormTarget(ctx, scope.Table)
	scope.Record = ""
	if !ok || p.Pin != documentHash(target.Key, scope, p.ActionPolicy) ||
		(b.Goal != nil) != (len(p.ActionPolicy.Then) > 0) || b.Goal != nil && (!b.Goal.matches(p) || b.AutoRule != "") ||
		m.Requests[documentHash(p.ID, b.Record)].ID != p.Proposal ||
		b.AutoRule != "" && s.policyAutonomy(p).Rule != b.AutoRule {
		return errPermissionEnded
	}
	// Recheck exact values even on case-insensitive database collations.
	// The mutation also carries the same conditions in its reviewed WHERE.
	tx, _ := accessConnection(ctx, s.dbs()[scope.Source]).(*sql.Tx)
	scope.Record = b.Record
	state := p.policyState(completed)
	scope.Fields = slices.Sorted(maps.Keys(state))
	scope.From, scope.To = "", ""
	data, err := s.permissionDataTx(ctx, permission{Scope: scope}, tx)
	if err != nil {
		return errPermissionEnded
	}
	for field, want := range state {
		if data[field] != want {
			return errPermissionEnded
		}
	}
	return nil
}

type policyUsage struct {
	Name        string `json:"name"`
	Daily       int    `json:"daily"`
	Today       int    `json:"today"`
	Limit       int    `json:"limit"`
	Used        int    `json:"used"`
	Expires     int64  `json:"expires"`
	Automatic   bool   `json:"automatic"`
	Pending     int    `json:"pending"`
	Verified    int    `json:"verified"`
	Interrupted int    `json:"interrupted,omitempty"`
	Unconfirmed int    `json:"unconfirmed,omitempty"`
	Other       int    `json:"other"`
}

// Read existing approval outcomes, independently of whether the business
// count has recovered. Never return row keys or previous values here.
func (s *graphjinService) policyUsage(ctx context.Context, m standingMonitor, p permission) (*policyUsage, error) {
	u := &policyUsage{Name: p.Name, Daily: p.ActionPolicy.Daily, Today: p.dailyUses(time.Now()), Limit: p.Limit, Used: p.Used, Expires: p.Expires, Automatic: p.ActionPolicy.Automatic}
	var ids []string
	current := make(map[string]bool)
	start := documentHash(m.Started)
	for ref, r := range m.Requests {
		ids = append(ids, r.ID)
		// Stopping and restarting preserves the case but permanently
		// invalidates requests made during the old activation.
		current[r.ID] = r.Evidence == start && p.Claims[ref] == r.ID
	}
	for len(ids) > 0 {
		n := min(50, len(ids))
		rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", "id status expires_at").Where(
			workOwnerScope(ctx, p.issuer()), gql.In("id", ids[:n])))
		if err != nil {
			return nil, err
		}
		ids = ids[n:]
		u.Other += n - len(rows)
		for _, row := range rows {
			switch approvalStatus(row, time.Now()) {
			case approvalStatusPending:
				if m.Case != "" && !m.Unknown && m.CountBreach && current[stringMapValue(row, "id")] {
					u.Pending++
				} else {
					u.Other++
				}
			case approvalStatusExecuted:
				u.Verified++
			case approvalStatusApproved:
				u.Unconfirmed++
			case approvalStatusFailed:
				if strings.HasPrefix(stringMapValue(row, "id"), goalApprovalPrefix) {
					u.Interrupted++
				} else {
					u.Other++
				}
			default:
				u.Other++
			}
		}
	}
	return u, nil
}

func (s *graphjinService) describeCountAction(ctx context.Context, m standingMonitor, v *standingView) {
	if !m.PolicyAction {
		v.ActionStatus = s.countActionStatus(ctx, m)
		return
	}
	v.ActionStatus = "unavailable"
	p, err := s.countActionGrant(ctx, m.Mapping.Count.Grant, true)
	if err != nil || p.Kind != recordPolicyGrant {
		return
	}
	u, err := s.policyUsage(ctx, m, p)
	if err != nil {
		return
	}
	v.Policy = u
	switch {
	case p.Used >= p.Limit:
		v.ActionStatus = "exhausted"
	case p.remainingToday(time.Now()) == 0:
		v.ActionStatus = "daily_limit"
	default:
		v.ActionStatus = "policy"
	}
}
