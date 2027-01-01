package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

const ticketSLARelease = "ticket-sla/1"
const ticketSLAFields = "id opened_at sla_due_at status resolved_at"

type ticketSLAReading struct {
	Open     int `json:"open"`
	Breached int `json:"breached"`
}

type ticketSLARecord struct {
	ID       json.Number
	Status   string
	Opened   string  `json:"opened_at"`
	Due      string  `json:"sla_due_at"`
	Resolved *string `json:"resolved_at"`
}

func validTicketSLATarget(minimum int) bool { return minimum >= 1 && minimum <= standingRowLimit }

func ticketSLABlueprint(minimum int) standingBlueprint {
	d := standingBlueprint{Name: "ticket-sla", Workflow: ticketSLARelease, Minimum: minimum}
	d.Digest = documentHash(d)
	return d
}

func (s *graphjinService) measureTicketSLA(ctx context.Context, monitor standingMonitor, now time.Time) (standingReading, error) {
	m := monitor.Mapping
	loc, err := time.LoadLocation(m.Zone)
	if err != nil || !validZone(m.Zone) || !validTicketSLATarget(m.Minimum) {
		return standingReading{}, errRevenue
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Keep closed tickets in the read only while they can prove a tracked
	// resolution. Unknown statuses must still reach validation.
	scope := []gql.Predicate{gql.IsNull("status", true), gql.NotIn("status", []string{"closed", "resolved"})}
	if len(monitor.Debts) > 0 {
		ids := make([]int64, 0, len(monitor.Debts))
		for id := range monitor.Debts {
			key, err := strconv.ParseInt(id, 10, 64)
			if err != nil || key <= 0 {
				return standingReading{}, errRevenue
			}
			ids = append(ids, key)
		}
		slices.Sort(ids)
		scope = append(scope, gql.In("id", gql.Bind(ids)))
	}
	var tickets []ticketSLARecord
	if err := standingRows(s, ctx, m.Tickets, ticketSLAFields, &tickets, gql.Or(scope...)); err != nil {
		return standingReading{}, err
	}
	return measureTicketDeadlines(tickets, m, now, now.In(loc).Format(time.DateOnly))
}

func measureTicketDeadlines(tickets []ticketSLARecord, m standingMapping, now time.Time, day string) (standingReading, error) {
	r := standingReading{Day: day, Tickets: &ticketSLAReading{},
		pastDue: map[string]standingObligation{}, paid: map[string]standingObligation{}, unresolved: map[string]standingObligation{}}
	seen := make(map[string]bool, len(tickets))
	for _, t := range tickets {
		id := t.ID.String()
		opened, openedOK := parseWatchTime(t.Opened)
		due, dueOK := parseWatchTime(t.Due)
		if !protocolNumber(id) || seen[id] || !openedOK || !dueOK || opened.After(now) || due.Before(opened) {
			return standingReading{}, errRevenue
		}
		seen[id] = true
		obligation := standingObligation{Opened: opened.UTC().Format(time.RFC3339Nano)}
		switch t.Status {
		case "resolved", "closed":
			if t.Resolved != nil {
				resolved, ok := parseWatchTime(*t.Resolved)
				if ok && !resolved.Before(opened) && !resolved.After(now) {
					obligation.EvidenceAt = resolved.UTC()
					r.paid[id] = obligation
					continue
				}
			}
			r.Blocked++
		case "open", "pending", "in_progress", "escalated":
			r.unresolved[id] = obligation
			r.Tickets.Open++
			if !now.Before(due) {
				r.Tickets.Breached++
				r.pastDue[id] = obligation
				if t.Status != "escalated" {
					r.Drafts = append(r.Drafts, standingDraft{Ticket: id,
						Message: fmt.Sprintf("Ticket %s is unresolved after its SLA deadline at %s. Please review it with the on-call support lead.", id, due.UTC().Format(time.RFC3339))})
				}
			}
		default:
			return standingReading{}, errRevenue
		}
	}
	r.Breach = r.Tickets.Breached >= m.Minimum
	if !r.Breach {
		r.Drafts = nil
	}
	// Include the breached set because a deadline can pass without a write.
	r.Evidence = documentHash(ticketSLARelease, day, m, tickets, r.pastDue, r.paid)
	return r, nil
}
