package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const permissionApprovalPrefix = "apr_perm_"

type permissionProposalKey struct{}

// A named operation supplies all inputs. The task can ask once, and only
// the issuing membership can approve. No general-purpose agent runs here.
func (s *graphjinService) permissionUpdate(ctx context.Context, p permission) (map[string]any, error) {
	b := p.Scope
	t, ok := s.documentFormTarget(ctx, b.Table)
	if !ok || workspaceScope(ctx).membership != p.issuer() {
		return nil, errPermissionEnded
	}
	vars := map[string]any{"record": b.Record, "before": b.From, "change": map[string]any{b.Fields[0]: b.To}}
	filters := []gql.Predicate{gql.Eq(t.Key, gql.Param("record")), gql.Eq(b.Fields[0], gql.Param("before"))}
	if rule := p.ActionPolicy; rule != nil {
		if len(rule.Then) > 0 {
			return nil, errPolicyPlan
		}
		for i, c := range rule.conditions() {
			name := "eligible"
			if i > 0 {
				name += strconv.Itoa(i)
			}
			vars[name] = c.Equals
			filters = append(filters, gql.Eq(c.Field, gql.Param(name)))
		}
	}
	q := gql.From(b.Table).Where(filters...).
		Update(gql.Param("change")).Returning(t.Key, b.Fields[0])
	doc, _, err := q.Build(gql.Vars(vars))
	if err != nil {
		return nil, err
	}
	return map[string]any{"query": doc.String(), "variables": vars}, nil
}

func (s *graphjinService) proposePermissionChange(ctx context.Context, p permission) error {
	return s.proposePermissionUpdate(ctx, p, nil)
}

func (s *graphjinService) proposePermissionUpdate(ctx context.Context, p permission, count *countApproval) error {
	if p.Proposal == "" {
		return errPermissionEnded
	}
	var args map[string]any
	var err error
	origin := "permission"
	if count != nil && count.Goal != nil {
		origin = "blueprint"
		args, err = count.Goal.proposal()
	} else {
		args, err = s.permissionUpdate(ctx, p)
	}
	if err != nil {
		return err
	}
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		return err
	}
	lease := approvalWatchLease{Permission: p.ID, EventID: p.Proposal, Pin: documentHash(p.ID, p.Authority, p.Scope), Expires: time.Unix(p.Expires, 0).UTC(), Count: count}
	ctx = context.WithValue(withRunOrigin(withRunThread(ctx, "", ""), runOrigin{Origin: origin}), permissionProposalKey{}, lease)
	_, approval, err := rt.(*serviceAgentRuntime).proposeBoundWrite(ctx, args, p.Proposal, nil)
	if count != nil && count.Goal != nil && (err == errBlueprintRoute || err == nil && approval == nil) {
		return errBlueprintRoute
	}
	if err != nil || approval == nil || approval.ID != p.Proposal || approval.Status == approvalStatusFailed {
		return errAccessInspection
	}
	return nil
}

func (s *graphjinService) checkPermissionApproval(ctx context.Context, row map[string]any, lease *approvalWatchLease) (*approvalCount, error) {
	p, err := s.approvalGrant(ctx, row, lease)
	if err != nil {
		return nil, err
	}
	if lease.Count != nil {
		completed := 0
		if lease.Count.Goal != nil && stringMapValue(row, "status") != approvalStatusPending {
			// During recovery the source receipts identify which steps were
			// committed. Recheck the exact prefix inside each remaining step.
			completed = -1
		}
		return s.checkCountApproval(ctx, p, *lease.Count, completed)
	}
	return nil, nil
}

func (s *graphjinService) approvalGrant(ctx context.Context, row map[string]any, lease *approvalWatchLease) (permission, error) {
	d := s.workspaceDirectory
	member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if d == nil || !ok || lease == nil || lease.Permission == "" || lease.EventID != stringMapValue(row, "id") ||
		member.owner() != stringMapValue(row, "owner_id") || member.account() != stringMapValue(row, "account_id") {
		return permission{}, errPermissionEnded
	}
	p, err := d.permission(ctx, accessConnection(ctx, d.db), member.ID, lease.Permission)
	if p.Kind == recordPolicyGrant && lease.Count != nil && lease.Count.Record != "" && p.ActionPolicy != nil {
		// Reconstruct only a key reserved in the policy's own transaction.
		p.Scope.Record = lease.Count.Record
		p.Proposal = p.Claims[documentHash(p.ID, p.Scope.Record)]
	} else if p.Kind != "record" {
		return permission{}, errPermissionEnded
	}
	if err != nil || p.Proposal != lease.EventID || p.Issuer != member.MembershipID ||
		p.Expires != lease.Expires.Unix() || lease.Pin != documentHash(p.ID, p.Authority, p.Scope) {
		return permission{}, errPermissionEnded
	}
	return p, s.permissionDelivery(ctx, permissionActor{workspaceAdministration: workspaceAdministration{account: member.ID}}, p)
}

// An update can stop matching its old value and return an empty array.
// Confirm the one requested transition by key on the same serializable
// snapshot. Roll back if the changed field isn't visible or differs. The
// confirmation is part of the write, not a separate standing access read.
func (t *approvalTargets) confirmPermissionChange(ctx context.Context, engine *core.GraphJin, tx *sql.Tx) (*core.Result, error) {
	var v struct {
		Record string            `json:"record"`
		Change map[string]string `json:"change"`
	}
	if json.Unmarshal(t.review.Variables, &v) != nil || len(t.keys) != 1 || len(v.Change) != 1 || v.Record == "" {
		return nil, errTargetChanged
	}
	var field string
	for key := range v.Change {
		field = key
	}
	value := v.Change[field]
	if len(t.changed) != 1 || !t.changed[field] || value == "" {
		return nil, errTargetChanged
	}
	rc := &core.RequestConfig{Tx: tx}
	if t.review.Namespace != "" {
		rc.SetNamespace(t.review.Namespace)
	}
	q := gql.From(t.review.Root).Database(t.review.Source).ByID(gql.Bind(v.Record)).Select([]string{t.keys[0], field}).Fresh()
	res, err := q.RunWith(core.WithExecutionAudit(core.WithoutDataCache(ctx), nil), engine, nil, rc)
	if err != nil || res == nil || len(res.Errors) > 0 {
		return nil, errTargetChanged
	}
	rows := resultRows(res)
	if len(rows) != 1 || mapFromAny(rows[0])[field] != value {
		return nil, errTargetChanged
	}
	return res, nil
}
