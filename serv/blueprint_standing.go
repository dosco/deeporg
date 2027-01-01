package serv

import (
	"context"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// A standing definition carries defaults for a registered workflow. Its
// adopter supplies every local input and all runtime authority separately.
type standingBlueprint struct {
	Name     string `json:"name"`
	Workflow string `json:"workflow"`
	Days     int    `json:"days"`
	Percent  int    `json:"percent"`
	Digest   string `json:"digest"`
	Minimum  int    `json:"minimum,omitempty"`
}

type standingBlueprintBinding struct {
	Definition standingBlueprint    `json:"definition"`
	Origin     *blueprintTeamOrigin `json:"origin,omitempty"`
}

type standingBlueprintSlot struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Fields string `json:"fields,omitempty"`
}

type standingWorkflow struct {
	ReportTask                       string
	Release, Name, Title, Kind, Cron string
	Tool, RecordField                string
	Roles, Inputs                    []standingBlueprintSlot
	define                           func(standingMapping) standingBlueprint
	measure                          func(*graphjinService, context.Context, standingMonitor, time.Time) (standingReading, error)
}

var standingWorkflows = []standingWorkflow{
	{Release: revenueRelease, Name: "revenue-operations", Title: "Revenue Operations", Kind: revenueKind, Cron: "0 9 * * *",
		Tool: reminderName, RecordField: "invoice_id", Roles: revenueBlueprintRoles, Inputs: revenueBlueprintInputs,
		define: revenueBlueprint,
		measure: func(s *graphjinService, ctx context.Context, monitor standingMonitor, now time.Time) (standingReading, error) {
			return s.measureRevenue(ctx, monitor.Mapping, now)
		}},
	{Release: ticketSLARelease, Name: "ticket-sla", Title: "Ticket SLA", Kind: "blueprint_ticket_sla_v1", Cron: "*/15 * * * *",
		Tool: "escalate_ticket", RecordField: "ticket_id",
		Roles:  []standingBlueprintSlot{{ID: "support", Name: "Support"}},
		Inputs: []standingBlueprintSlot{{ID: "tickets", Name: "Tickets", Fields: ticketSLAFields}},
		define: func(m standingMapping) standingBlueprint { return ticketSLABlueprint(m.Minimum) }, measure: (*graphjinService).measureTicketSLA},
}

func standingWorkflowFor(release string) (standingWorkflow, bool) {
	i := slices.IndexFunc(standingWorkflows, func(w standingWorkflow) bool { return w.Release == release })
	if i < 0 {
		return standingWorkflow{}, false
	}
	return standingWorkflows[i], true
}

func (w standingWorkflow) actors(m standingMapping) []protocolActor {
	if w.ReportTask != "" {
		return nil // The saved report already pins its bot and skill.
	}
	if w.Release == revenueRelease {
		return []protocolActor{m.Billing, m.Accounts, m.Collections}
	}
	return []protocolActor{m.Support}
}

func (w standingWorkflow) deliveryActor(m standingMapping) protocolActor {
	if w.Release == revenueRelease {
		return m.Collections
	}
	return m.Support
}

// The same field lists are used by the reviewer and the runtime reads.
const (
	revenueInvoiceFields  = "id customer_id due_date balance_cents currency status"
	revenueCustomerFields = "customer_id dispute support"
	revenueRateFields     = "base quote day rate"
	revenuePaymentFields  = "invoice_id currency status amount_cents"
)

var revenueBlueprintRoles = []standingBlueprintSlot{
	{ID: "billing", Name: "Billing"}, {ID: "accounts", Name: "Account review"}, {ID: "collections", Name: "Collections"},
}

var revenueBlueprintInputs = []standingBlueprintSlot{
	{ID: "invoices", Name: "Invoices", Fields: revenueInvoiceFields},
	{ID: "customers", Name: "Customer checks", Fields: revenueCustomerFields},
	{ID: "rates", Name: "Daily rates", Fields: revenueRateFields},
	{ID: "payments", Name: "Payments", Fields: revenuePaymentFields},
}

func revenueBlueprint(m standingMapping) standingBlueprint {
	d := standingBlueprint{Name: "revenue-operations", Workflow: revenueRelease, Days: m.Days, Percent: m.Percent}
	d.Digest = documentHash(d)
	return d
}

func (b standingBlueprint) valid() bool {
	if b.Workflow == ticketSLARelease {
		return validTicketSLATarget(b.Minimum) && b == ticketSLABlueprint(b.Minimum)
	}
	return validRevenueTarget(b.Days, b.Percent) && b == revenueBlueprint(standingMapping{Days: b.Days, Percent: b.Percent})
}

func (s *graphjinService) sharedStandingBlueprint(ctx context.Context, st *sqlAuthStore, member workspaceMembership, wanted blueprintTeamAction) (*standingBlueprintBinding, error) {
	lib, err := readBlueprintTeamLibrary(ctx, st, blueprintTeamKey(ctx, ""))
	if err != nil {
		return nil, err
	}
	pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool {
		return r.ID == wanted.ID && r.Version == wanted.Version
	})
	if pos < 0 {
		return nil, errBlueprintTeam
	}
	release := lib.Releases[pos]
	if release.Standing == nil || !release.Standing.valid() || release.Standing.Digest != release.Digest ||
		!release.canAdopt(ctx, member) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errBlueprintTeam
	}
	return &standingBlueprintBinding{Definition: *release.Standing, Origin: &release.blueprintTeamOrigin}, nil
}

func (s *graphjinService) standingBlueprintBinding(ctx context.Context, w standingWorkflow, cmd blueprintCommand) (*standingBlueprintBinding, error) {
	if cmd.TeamShare == nil {
		return &standingBlueprintBinding{Definition: w.define(*cmd.Monitor)}, nil
	}
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok {
		return nil, errBlueprintTeam
	}
	binding, err := s.sharedStandingBlueprint(ctx, st, member, *cmd.TeamShare)
	if err != nil || binding.Definition.Workflow != w.Release {
		return nil, errBlueprintTeam
	}
	return binding, nil
}

// Resolve the live business evidence before taking the account lock. Once
// the preview matches, serialize the shared version check with the private
// monitor write. Later runs rely on the existing monitor's authority checks.
func (s *graphjinService) activateSharedStanding(ctx context.Context, w standingWorkflow, cmd blueprintCommand, m standingMonitor, rev int64) error {
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok {
		return errBlueprintTeam
	}
	_ = workspaceTeams(ctx)
	return s.withBlueprintTeamWrite(ctx, st, member, func(c context.Context, local *sqlAuthStore) error {
		current, err := s.sharedStandingBlueprint(c, local, member, *cmd.TeamShare)
		if err != nil || documentHash(current) != documentHash(m.Blueprint) {
			return errBlueprintTeam
		}
		if err := saveStandingMonitor(c, local, w, m, rev); err != nil {
			return err
		}
		return recordBlueprintAdoption(c, local, "", current.Origin)
	})
}
