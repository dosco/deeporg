package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The release fixes the meaning of each field. A local binding selects
// sources and tables, never a query, prompt, destination or formula.
const revenueRelease = "revenue-operations/1"
const standingRowLimit = 500

var errRevenue = errors.New("Revenue Operations could not verify the mapping, evidence or permissions. Check the source tables, roles and schedule.")
var errRevenueChanged = errors.New("The review, allowance or access has changed. Refresh Revenue Operations and review it again.")

type standingMapping struct {
	Count       standingCountRule `json:"count,omitzero"`
	Billing     protocolActor     `json:"billing"`
	Accounts    protocolActor     `json:"accounts"`
	Collections protocolActor     `json:"collections"`
	Invoices    string            `json:"invoices"`
	Customers   string            `json:"customers"`
	Rates       string            `json:"rates"`
	Payments    string            `json:"payments"`
	Currency    string            `json:"currency"`
	Zone        string            `json:"zone"`
	Percent     int               `json:"percent"`
	Days        int               `json:"days"`
	Watch       string            `json:"watch"`
	Mode        string            `json:"mode"`
	Limit       int               `json:"limit"`
	Connector   string            `json:"connector,omitempty"`
	Support     protocolActor     `json:"support,omitzero"`
	Tickets     string            `json:"tickets,omitempty"`
	Minimum     int               `json:"minimum,omitempty"`
}

type revenueInvoice struct {
	ID               json.Number
	Customer         json.Number `json:"customer_id"`
	Due              string      `json:"due_date"`
	Balance          *int64      `json:"balance_cents"`
	Currency, Status string
}

type revenueCustomer struct {
	Customer         json.Number `json:"customer_id"`
	Dispute, Support string
}

type revenuePayment struct {
	Invoice          json.Number `json:"invoice_id"`
	Currency, Status string
	Amount           *int64 `json:"amount_cents"`
}

type revenueRate struct {
	Base, Quote, Day string
	Rate             json.Number
}

type revenueData struct {
	Invoices  []revenueInvoice
	Customers []revenueCustomer
	Payments  []revenuePayment
	Rates     []revenueRate
}

type standingDraft struct {
	Invoice  string `json:"invoice,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	Message  string `json:"message"`
	Approval string `json:"approval,omitempty"`
	Status   string `json:"status,omitempty"`
	amount   *big.Rat
}

func (d standingDraft) recordID() string {
	if d.Ticket != "" {
		return d.Ticket
	}
	return d.Invoice
}

type standingReading struct {
	Calculation   string `json:"calculation,omitempty"`
	scheduled     bool
	Count         string            `json:"count,omitempty"`
	MeetsRecovery bool              `json:"meets_recovery,omitempty"`
	Day           string            `json:"day"`
	Percent       string            `json:"percent,omitempty"`
	Total         string            `json:"total,omitempty"`
	Overdue       string            `json:"overdue,omitempty"`
	Breach        bool              `json:"breach"`
	Blocked       int               `json:"blocked"`
	Tickets       *ticketSLAReading `json:"tickets,omitempty"`
	Drafts        []standingDraft   `json:"drafts,omitempty"`
	Evidence      string            `json:"-"`
	pastDue       map[string]standingObligation
	paid          map[string]standingObligation
	unresolved    map[string]standingObligation
}

func (r standingReading) known() bool { return r.Tickets != nil || r.Percent != "" || r.Count != "" }

type standingObligation struct {
	Customer, Currency string
	Cents              int64
	Opened             string    `json:",omitempty"`
	EvidenceAt         time.Time `json:",omitzero"`
}

func (d standingObligation) matches(other standingObligation) bool {
	return d.Customer == other.Customer && d.Currency == other.Currency && d.Opened == other.Opened
}

func (d standingObligation) proves(other standingObligation) bool {
	return d.matches(other) && d.Cents >= other.Cents && !d.EvidenceAt.Before(other.EvidenceAt)
}

// Read the count and rows in one statement per source table. A lower
// compiler limit, missing key, truncated response or denied read must
// never look like a complete portfolio or a clear dispute history.
func standingRows[T any](s *graphjinService, ctx context.Context, table, columns string, out *[]T, filters ...gql.Predicate) error {
	return standingRowsByKey(s, ctx, table, "id", strings.Fields(columns), out, filters...)
}

func standingRowsByKey[T any](s *graphjinService, ctx context.Context, table, key string, fields []string, out *[]T, filters ...gql.Predicate) error {
	source, name, ok := strings.Cut(table, ".")
	if !ok {
		return errRevenue
	}
	// The primary key is checked separately. It need not occupy one of
	// the twelve scalar fields allowed in a permission check.
	columns := fields
	if len(fields) > 1 && fields[len(fields)-1] == key {
		columns = fields[:len(fields)-1]
	}
	meta, err := s.permissionTable(ctx, recordScope{Source: source, Table: name, Fields: columns, Record: "1"}, false)
	if err != nil || meta.PrimaryKey != key {
		return errRevenue
	}
	q := gql.From(name).Database(source).Schema(meta.Schema)
	if len(filters) > 0 {
		q = q.Where(filters...)
	}
	doc, vars, err := gql.Roots(q.As("records").Select(fields).OrderBy(gql.Asc(key)).Limit(standingRowLimit+1),
		q.As("population").Select(gql.Field("count").As("total").Arg("column", gql.Enum(key)))).Build()
	if err != nil {
		return errRevenue
	}
	res, err := s.executeMetricQuery(ctx, "", doc.String(), vars)
	if err != nil || res == nil || len(res.Data) > 2<<20 || !core.SourceAccessStillCurrent(ctx) {
		return errRevenue
	}
	var data struct {
		Records    []T
		Population []struct{ Total *int }
	}
	if json.Unmarshal(res.Data, &data) != nil || data.Records == nil || len(data.Population) != 1 || data.Population[0].Total == nil || len(data.Records) != *data.Population[0].Total || len(data.Records) > standingRowLimit {
		return errRevenue
	}
	*out = data.Records
	return nil
}

func validRevenueTarget(days, percent int) bool {
	return days >= 1 && days <= 365 && percent >= 1 && percent <= 100
}

func (s *graphjinService) measureRevenue(ctx context.Context, m standingMapping, now time.Time) (standingReading, error) {
	var d revenueData
	loc, e := time.LoadLocation(m.Zone)
	if e != nil || !validZone(m.Zone) || !validCurrency(m.Currency) || !validRevenueTarget(m.Days, m.Percent) {
		return standingReading{}, errRevenue
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	day := now.In(loc).Format(time.DateOnly)
	if standingRows(s, ctx, m.Invoices, revenueInvoiceFields, &d.Invoices) != nil ||
		standingRows(s, ctx, m.Customers, revenueCustomerFields, &d.Customers) != nil ||
		standingRows(s, ctx, m.Rates, revenueRateFields, &d.Rates, gql.Eq("day", day), gql.Eq("quote", m.Currency)) != nil ||
		standingRows(s, ctx, m.Payments, revenuePaymentFields, &d.Payments) != nil {
		return standingReading{}, errRevenue
	}
	return d.measure(m, day)
}

// A quote is reporting units per base unit on this exact local date.
// Sum rational minor units before rounding anything for display.
func (d revenueData) measure(m standingMapping, day string) (standingReading, error) {
	r := standingReading{Day: day, pastDue: map[string]standingObligation{}, paid: map[string]standingObligation{}}
	date, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return r, errRevenue
	}
	cutoff := date.AddDate(0, 0, -m.Days).Format(time.DateOnly)
	rates := map[string]*big.Rat{m.Currency: big.NewRat(1, 1)}
	for _, v := range d.Rates {
		if v.Day != day || v.Quote != m.Currency || v.Base == m.Currency {
			continue
		}
		rate, digits := reportNumber(v.Rate.String())
		if !validCurrency(v.Base) || rates[v.Base] != nil || rate == nil || rate.Sign() <= 0 || digits > 18 || rate.Cmp(big.NewRat(1_000_000_000, 1)) > 0 {
			return r, errRevenue
		}
		rates[v.Base] = rate
	}
	customers := map[string]revenueCustomer{}
	for _, v := range d.Customers {
		k := v.Customer.String()
		if !protocolNumber(k) || customers[k].Customer != "" {
			return r, errRevenue
		}
		customers[k] = v
	}
	payments := map[string]revenuePayment{}
	for _, p := range d.Payments {
		k := p.Invoice.String()
		if !protocolNumber(k) || payments[k].Invoice != "" || p.Amount == nil || *p.Amount < 0 {
			return r, errRevenue
		}
		payments[k] = p
	}
	overdue, total := new(big.Rat), new(big.Rat)
	seen := map[string]bool{}
	for _, bill := range d.Invoices {
		id, customer := bill.ID.String(), bill.Customer.String()
		if _, err := time.Parse(time.DateOnly, bill.Due); err != nil || !protocolNumber(id) || seen[id] || !protocolNumber(customer) || bill.Balance == nil || !validCurrency(bill.Currency) {
			return r, errRevenue
		}
		seen[id] = true
		debt := standingObligation{Customer: customer, Currency: bill.Currency, Cents: *bill.Balance}
		p := payments[id]
		if bill.Status == "paid" && debt.Cents == 0 {
			if p.Status == "settled" && p.Currency == bill.Currency && *p.Amount > 0 {
				debt.Cents = *p.Amount
				r.paid[id] = debt
			}
			continue
		}
		if bill.Status != "open" || debt.Cents <= 0 || rates[bill.Currency] == nil {
			return r, errRevenue
		}
		amount := new(big.Rat).Mul(big.NewRat(debt.Cents, 100), rates[bill.Currency])
		total.Add(total, amount)
		if bill.Due >= cutoff {
			continue
		}
		r.pastDue[id] = debt
		overdue.Add(overdue, amount)
		c, found := customers[customer]
		if !found || c.Dispute != "clear" || c.Support != "clear" || p.Invoice != "" {
			r.Blocked++
			continue
		}
		r.Drafts = append(r.Drafts, standingDraft{Invoice: id, amount: amount, Message: fmt.Sprintf("Please review invoice %s, due %s. Our records show %s %s outstanding. If you have already paid, please let us know.", id, bill.Due, bill.Currency, big.NewRat(debt.Cents, 100).FloatString(2))})
	}
	r.Evidence = documentHash(revenueRelease, day, m, d)
	if total.Sign() == 0 {
		return r, nil
	}
	pct := new(big.Rat).Quo(new(big.Rat).Mul(overdue, big.NewRat(100, 1)), total)
	r.Total, r.Overdue, r.Percent = total.FloatString(2), overdue.FloatString(2), pct.FloatString(4)
	r.Breach = pct.Cmp(big.NewRat(int64(m.Percent), 1)) >= 0
	if !r.Breach {
		r.Drafts = nil
	}
	slices.SortFunc(r.Drafts, func(a, b standingDraft) int {
		if n := b.amount.Cmp(a.amount); n != 0 {
			return n
		}
		return strings.Compare(a.Invoice, b.Invoice)
	})
	return r, nil
}
