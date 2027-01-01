package serv

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A policy is a personal, expiring grant. Only the count worker can bind
// a specific key. The ordinary permission use endpoint accepts no such key.
const recordPolicyGrant = "record_policy"

var errPolicyAutonomy = errors.New("The installation requires approval for this change. Choose approval in Inbox.")

var errPolicyPlan = errors.New("Choose Inbox approval for a plan. Each step needs a registered goal action on this table.")
var errPolicyFields = errors.New("Use up to six different filters and six changes. Keep filter fields separate from changes. Each change needs a new value and must start where the previous change to that field ended.")

type policyCondition struct {
	Field  string `json:"field"`
	Equals string `json:"equals"`
}

type policyChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Keep the original filter and transition in their original locations.
// Omitting the lists preserves existing permission pins and approval hashes.
type recordActionPolicy struct {
	Field     string            `json:"field"`
	Equals    string            `json:"equals"`
	Daily     int               `json:"daily"`
	Automatic bool              `json:"automatic,omitempty"`
	And       []policyCondition `json:"and,omitempty"`
	Then      []policyChange    `json:"then,omitempty"`
}

func (r recordActionPolicy) conditions() []policyCondition {
	return append([]policyCondition{{r.Field, r.Equals}}, r.And...)
}

func (p permission) changes() []policyChange {
	b := p.Scope
	return append([]policyChange{{b.Fields[0], b.From, b.To}}, p.ActionPolicy.Then...)
}

func (p permission) validPolicyFields(key string) bool {
	r := p.ActionPolicy
	if len(r.And) >= 6 || len(r.Then) >= 6 {
		return false
	}
	fixed := map[string]bool{key: true}
	valid := func(value string) bool { return strings.TrimSpace(value) != "" && len(value) <= 128 }
	for _, c := range r.conditions() {
		if fixed[c.Field] || !roleNamePattern.MatchString(c.Field) || !valid(c.Equals) {
			return false
		}
		fixed[c.Field] = true
	}
	last := map[string]string{}
	seen := map[string]map[string]bool{}
	for _, c := range p.changes() {
		if fixed[c.Field] || !roleNamePattern.MatchString(c.Field) || !valid(c.From) || !valid(c.To) {
			return false
		}
		if seen[c.Field] == nil {
			seen[c.Field] = map[string]bool{c.From: true}
		} else if last[c.Field] != c.From {
			return false
		}
		if seen[c.Field][c.To] {
			return false
		}
		seen[c.Field][c.To] = true
		last[c.Field] = c.To
	}
	return true
}

// Conditions are invariant. Each step also requires the precise intermediate
// state authorized by the owner. Receipt inspection alone needs no new write.
func (p permission) policyState(completed int) map[string]string {
	state := map[string]string{}
	for _, c := range p.ActionPolicy.conditions() {
		state[c.Field] = c.Equals
	}
	if completed >= 0 {
		for i, c := range p.changes() {
			if i < completed {
				state[c.Field] = c.To
			} else if _, set := state[c.Field]; !set {
				state[c.Field] = c.From
			}
		}
	}
	return state
}

type policyRecord struct {
	key     string
	literal string
}

func (p permission) dailyUses(now time.Time) int {
	if p.LastUsed > 0 && now.UTC().Truncate(24*time.Hour).After(time.Unix(p.LastUsed, 0)) {
		return 0
	}
	return p.DayUsed
}

func (p permission) remainingToday(now time.Time) int {
	return max(0, min(p.Limit-p.Used, p.ActionPolicy.Daily-p.dailyUses(now)))
}

func (s *graphjinService) policyAutonomy(p permission) gjagent.AutonomyDecision {
	if p.Kind != recordPolicyGrant || p.ActionPolicy == nil || !p.ActionPolicy.Automatic {
		return gjagent.AutonomyDecision{Level: gjagent.AutonomyAsk}
	}
	return gjagent.ResolveAutonomy(s.conf().Agent.Autonomy, []string{gjagent.CapabilityActionDataUpdate}, p.Scope.Table, 1)
}

func (s *graphjinService) planRecordPolicy(ctx context.Context, a permissionActor, c permissionCommand, p permission, now time.Time) (permission, error) {
	member, ok := s.countActionMember(ctx)
	if !ok || isAgentCaller(ctx) || a.manage || member.MembershipID != a.membership || member.ID != a.account ||
		c.Action != "delegate" || c.Scope == nil || c.ID != "" || c.Revision != 0 || c.Role != "" || c.Recipient != "" ||
		c.Section != nil || c.BotCheck != nil || c.Parent != "" || c.Trigger != "" || c.Decision != nil || c.Report != "" || c.MaxHours != 0 ||
		p.Name == "" || len(p.Name) > 120 || !(permissionWindow{p.Starts, p.Expires, p.Limit}).valid(now, p.MaxHours) {
		return p, errPermissionInput
	}
	p.Kind, p.Scope, p.ActionPolicy, p.Recipient, p.Role = recordPolicyGrant, *c.Scope, c.ActionPolicy, a.membership, workspaceScope(ctx).role
	r, b := p.ActionPolicy, p.Scope
	if !s.countGrantEligible(ctx, member, p) || b.Record != "" || b.From == "" || b.From == b.To || len(b.From) > 128 || len(b.To) > 128 ||
		r.Daily < 1 || r.Daily > min(50, p.Limit) || r.Field == b.Fields[0] || strings.TrimSpace(r.Equals) == "" || len(r.Equals) > 128 {
		return p, errPermissionInput
	}
	if len(r.Then) > 0 && r.Automatic {
		return p, errPolicyPlan
	}
	if r.Automatic && s.policyAutonomy(p).Level == gjagent.AutonomyAsk {
		return p, errPolicyAutonomy
	}
	// Check visibility and the bounded query even for an empty selection.
	// Row-specific update rights are checked again for every discovered key.
	target, ok := s.documentFormTarget(ctx, b.Table)
	if !ok || target.Key == r.Field || target.Key == b.Fields[0] || !s.canScheduleBlueprintReport(ctx) ||
		s.approvalStillPermitted(ctx, map[string]any{"actions": `["data.update"]`}) != nil {
		return p, errAccessResourceUnavailable
	}
	if !p.validPolicyFields(target.Key) {
		return p, errPolicyFields
	}
	if len(r.Then) > 0 && !target.Goal {
		return p, errPolicyPlan
	}
	p.Pin = documentHash(target.Key, b, r)
	if _, err := s.policyRecords(ctx, p); err != nil {
		return p, err
	}
	return p, nil
}

// Select keys in database order, never from a watch, prompt or caller.
// The same typed predicates also guard the reviewed update. Require exact
// text even when a database compares strings case-insensitively.
func (s *graphjinService) policyRecords(ctx context.Context, p permission) ([]policyRecord, error) {
	b, r := p.Scope, p.ActionPolicy
	target, ok := s.documentFormTarget(ctx, b.Table)
	if !ok || r == nil || p.Pin != documentHash(target.Key, b, r) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errPermissionEnded
	}
	if !p.validPolicyFields(target.Key) {
		return nil, errPolicyFields
	}
	state := p.policyState(0)
	fields := slices.Sorted(maps.Keys(state))
	var filters []gql.Predicate
	for _, field := range fields {
		filters = append(filters, gql.Eq(field, gql.Bind(state[field])))
	}
	var rows []map[string]json.RawMessage
	if err := standingRowsByKey(s, ctx, b.Source+"."+b.Table, target.Key, append(fields, target.Key), &rows, filters...); err != nil {
		return nil, errAccessResourceUnavailable
	}
	var ids []policyRecord
	for _, row := range rows {
		for field, want := range state {
			var value string
			if json.Unmarshal(row[field], &value) != nil || value != want {
				return nil, errAccessResourceUnavailable
			}
		}
		var id string
		if json.Unmarshal(row[target.Key], &id) != nil {
			var number json.Number
			if json.Unmarshal(row[target.Key], &number) != nil {
				return nil, errAccessResourceUnavailable
			}
			id = number.String()
		}
		if id == "" || len(id) > 256 || strings.TrimSpace(id) != id {
			return nil, errAccessResourceUnavailable
		}
		ids = append(ids, policyRecord{id, string(row[target.Key])})
	}
	return ids, nil
}
