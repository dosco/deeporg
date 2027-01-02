package serv

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

// This typed tool resolves the intended recipient at the approved billing
// provider. No email address, URL or tool name comes from a source row.
const reminderName = "send_invoice_reminder"

type standingDelivery struct {
	Case, Invoice, Pin, Evidence string
	Started                      time.Time
	Workflow                     string `json:",omitempty"`
}

func standingApprovalDelivery(row map[string]any) *standingDelivery {
	var intent connectorIntent
	if json.Unmarshal([]byte(stringMapValue(row, "query")), &intent) != nil || intent.Revenue == nil ||
		intent.Account != stringMapValue(row, "account_id") || intent.Run != stringMapValue(row, "id") {
		return nil
	}
	if intent.Revenue.Workflow == "" {
		intent.Revenue.Workflow = revenueRelease
	}
	return intent.Revenue
}

func standingTool(w standingWorkflow, v extensionView, g connectorGrant) (connectorTool, bool) {
	if v.Kind == "mcp" && v.Scope != "personal" && v.WriteMode == "approval" && v.permitsTool(w.Tool) && slices.Contains(v.Tools, w.Tool) {
		for _, t := range g.Catalog {
			if t.Name != w.Tool || !t.Write {
				continue
			}
			props := mapFromAny(t.Input["properties"])
			// The connector catalog retains JSON field order as __order.
			count := len(props)
			if _, ok := props["__order"]; ok {
				count--
			}
			if t.Input["type"] == "object" && count == 2 && mapFromAny(props[w.RecordField])["type"] == "string" && mapFromAny(props["message"])["type"] == "string" {
				return t, true
			}
		}
	}
	return connectorTool{}, false
}

func (s *graphjinService) standingConnector(ctx context.Context, w standingWorkflow, m standingMapping) (connectorIntent, error) {
	var none connectorIntent
	if !s.connectorWritesEnabled(ctx) {
		return none, errRevenue
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return none, errRevenue
	}
	actor := w.deliveryActor(m)
	st.botID = actor.Profile
	bot, _, _ := s.blueprintActor(ctx, st.botID, actor.Skill)
	defs, e := st.definitions(ctx)
	if e != nil || bot == nil {
		return none, errRevenue
	}
	for _, v := range defs {
		if v.ID != m.Connector || v.exclusion(workspaceScope(ctx).label, true, bot.ExtensionIDs) != "" {
			continue
		}
		g, err := st.grant(ctx, &v)
		t, ok := standingTool(w, v, g)
		if err != nil || !ok || !st.current(ctx, v) {
			break
		}
		return st.connectorBinding(ctx, v, t), nil
	}
	return none, errRevenue
}

func (s *graphjinService) standingApprovalStatuses(ctx context.Context, m standingMonitor, r *standingReading) {
	if len(m.Requests) == 0 {
		return
	}
	ids := make([]string, 0, len(m.Requests))
	for _, req := range m.Requests {
		ids = append(ids, req.ID)
	}
	owner, _ := artifactUserID(ctx)
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", "id status expires_at").
		Where(workOwnerScope(ctx, owner), gql.In("id", ids)))
	status := make(map[string]string, len(rows))
	now := time.Now()
	for _, row := range rows {
		status[stringMapValue(row, "id")] = approvalStatus(row, now)
	}
	for i, d := range r.Drafts {
		if req, ok := m.Requests[d.recordID()]; ok {
			switch {
			case err != nil:
				r.Drafts[i].Status = "unavailable"
			case status[req.ID] != "":
				r.Drafts[i].Approval = req.ID
				r.Drafts[i].Status = status[req.ID]
			case req.Evidence == r.Evidence:
				r.Drafts[i].Status = "reserved"
			}
		}
	}
}

// The reservation precedes the existing connector approval. If interrupted
// between stores the same invoice can finish inserting its original request.
// A claimed request is never reset, including on an ambiguous provider reply.
func (s *graphjinService) requestStandingApproval(ctx context.Context, w standingWorkflow, m standingMonitor, rev int64, r standingReading, id string) (standingView, error) {
	var empty standingView
	i := slices.IndexFunc(r.Drafts, func(d standingDraft) bool { return d.recordID() == id })
	if i < 0 || m.Case == "" {
		return empty, errRevenueChanged
	}
	intent, err := s.standingConnector(ctx, w, m.Mapping)
	if err != nil {
		return empty, err
	}
	req, existing := m.Requests[id]
	if existing {
		row, err := s.approvalRow(ctx, req.ID)
		if err != nil {
			return empty, errRevenueChanged
		}
		if row != nil {
			status := approvalStatus(row, time.Now())
			if status != approvalStatusRejected && status != approvalStatusExpired {
				return empty, errRevenueChanged
			}
			existing = false
		} else if req.Evidence != r.Evidence {
			// Never revive a stale reservation using different evidence.
			existing = false
		}
	}
	if !existing {
		if _, known := m.Requests[id]; m.Used >= m.Mapping.Limit || !known && len(m.Requests) >= standingRowLimit {
			return empty, errRevenueChanged
		}
		req = standingRequest{ID: connectorApprovalPrefix + taskRandomHex(), Evidence: r.Evidence}
		m.Requests[id] = req
		m.Used++
		m.Outcomes[len(m.Outcomes)-1].Requests++
		if err := saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev); err != nil {
			return empty, err
		}
		rev++
	}
	intent.Run = req.ID
	intent.Revenue = &standingDelivery{Case: m.Case, Invoice: id, Pin: m.Pin, Evidence: r.Evidence, Started: m.Started}
	if w.Release != revenueRelease {
		intent.Revenue.Workflow = w.Release
	}
	if req.Evidence != r.Evidence || !s.standingDeliveryCurrent(ctx, intent) {
		return empty, errRevenueChanged
	}
	raw, _ := json.Marshal(map[string]string{w.RecordField: id, "message": r.Drafts[i].Message})
	if _, err := s.storeConnectorProposal(ctx, intent, intent.Server, raw, req.ID, "blueprint"); err != nil {
		return empty, errRevenueChanged
	}
	s.standingApprovalStatuses(ctx, m, &r)
	out := m.view(rev, &r)
	out.Review = s.blueprintProof(ctx, "", "revenue", m.Pin, rev, r.Evidence)
	return out, nil
}

func (s *graphjinService) standingDeliveryCurrent(ctx context.Context, in connectorIntent) bool {
	b := in.Revenue
	release := b.Workflow
	if release == "" {
		release = revenueRelease
	}
	w, ok := standingWorkflowFor(release)
	if !ok {
		return false
	}
	m, _, err := s.loadStanding(ctx, w)
	if err != nil || !m.Active || m.Mapping.Mode != "approval" || !m.Started.Equal(b.Started) || m.Case != b.Case || m.Pin != b.Pin || m.Requests[b.Invoice] != (standingRequest{in.Run, b.Evidence}) {
		return false
	}
	current, e := s.standingConnector(ctx, w, m.Mapping)
	current.Run, current.Revenue = in.Run, b
	if e != nil || current != in {
		return false
	}
	pin, err := s.standingPin(ctx, w, m.Mapping)
	if err != nil || pin != m.Pin {
		return false
	}
	r, e := w.measure(s, ctx, m, time.Now().UTC())
	if e != nil || r.Evidence != b.Evidence || !r.Breach || !slices.ContainsFunc(r.Drafts, func(d standingDraft) bool { return d.recordID() == b.Invoice }) {
		return false
	}
	latest, _, err := s.loadStanding(ctx, w)
	return err == nil && latest.Active && latest.Started.Equal(m.Started) && latest.Pin == m.Pin && latest.Case == b.Case && latest.Requests[b.Invoice] == m.Requests[b.Invoice]
}
