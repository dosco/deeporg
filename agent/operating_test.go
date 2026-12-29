package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestOperatingCalendar(t *testing.T) {
	c := DefaultOperatingContext(time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC))
	c.Reporting.Zone = "America/New_York"
	c.Reporting.FiscalStart = time.April
	c.Reporting.Holidays = []string{"2026-03-06"}
	c.Personal = map[string]string{"zone": "America/Los_Angeles", "locale": "en-CA"}
	for _, x := range []struct{ period, calendar, start, end string }{
		{"yesterday", "reporting", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"},
		{"today", "personal", "2026-03-08T08:00:00Z", "2026-03-09T07:00:00Z"},
		{"last week", "reporting", "2026-03-02T05:00:00Z", "2026-03-09T04:00:00Z"},
		{"previous business day", "reporting", "2026-03-05T05:00:00Z", "2026-03-06T05:00:00Z"},
		{"this fiscal year", "reporting", "2025-04-01T04:00:00Z", "2026-04-01T04:00:00Z"},
		{"last fiscal quarter", "reporting", "2025-10-01T04:00:00Z", "2026-01-01T05:00:00Z"},
	} {
		v, e := c.Period(x.period, x.calendar)
		if e != nil || v["start"] != x.start || v["end_exclusive"] != x.end {
			t.Errorf("%+v got %v %v", x, v, e)
		}
	}
	c.AsOf = time.Date(2026, 11, 1, 14, 0, 0, 0, time.UTC)
	v, e := c.Period("today", "reporting")
	if e != nil || v["start"] != "2026-11-01T04:00:00Z" || v["end_exclusive"] != "2026-11-02T05:00:00Z" {
		t.Fatal(v, e)
	}
	if _, e = c.Worker().Period("today", "personal"); e == nil {
		t.Fatal("personal zone reached delegated worker")
	}
	if _, e = c.Period("today", "Local"); e == nil {
		t.Fatal("server zone accepted")
	}
	if _, e = c.Period("yesterday", "invalid"); e == nil {
		t.Fatal("invalid zone accepted")
	}
	if v, e := convertUnits("2.5", "kg", "g"); e != nil || v["value"] != "2500" {
		t.Fatal(v, e)
	}
	if _, e := convertUnits("10", "kg", "ml"); e == nil {
		t.Fatal("cross-dimension conversion")
	}
	if _, e := convertUnits("10", "EUR", "USD"); e == nil {
		t.Fatal("arbitrary exchange")
	}
}

func TestOperatingLeadAndTools(t *testing.T) {
	c := DefaultOperatingContext(time.Date(2026, 3, 9, 4, 30, 0, 0, time.UTC))
	c.Personal = map[string]string{"zone": "America/Los_Angeles", "locale": "fr-CA"}
	c.Reporting.Zone = "America/New_York"
	client := &scriptedLeadClient{responses: []ax.Value{
		leadCode(`const p=await resolve_period({period:"yesterday",calendar:"reporting"}); const u=await convert_units({from:"g",to:"kg",value:"3000"}); console.log(p.start,u.value);`),
		leadCode(`final("Reply using evidence", {rows: 3})`), leadReply(StatusAnswered, "Sunday.")}}
	lead := newTestLead(t, Config{ReadOnly: true}, client, func(context.Context, DelegateRequest) (Response, error) {
		t.Fatal("unnecessary delegation")
		return Response{}, nil
	})
	_, err := lead.Run(context.Background(), Request{Operating: c, Instruction: "Which day was yesterday?"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range []string{"America/New_York", "America/Los_Angeles", "fr-CA", "2026-03-08T05:00:00Z"} {
		if !strings.Contains(strings.Join(client.requests, " "), fact) {
			t.Fatalf("lead did not receive %s", fact)
		}
	}
	last := client.requests[len(client.requests)-1]
	for _, fact := range []string{"Sunday", "America/Los_Angeles", "Operating Context input is server evidence"} {
		if !strings.Contains(last, fact) {
			t.Errorf("responder missing %s: %.2600s", fact, last)
		}
	}
	var spoof Request
	if err := json.Unmarshal([]byte(`{"Operating":{},"operating_context":{},"context":{"operating_context":{"currency":"AUD"}}}`), &spoof); err != nil || spoof.Operating != nil {
		t.Fatal("caller can spoof settings")
	}
}

func TestLeadDelegatesAfterResolvingPeriod(t *testing.T) {
	c := DefaultOperatingContext(time.Date(2026, 12, 29, 1, 53, 11, 0, time.UTC))
	c.Reporting.Zone = "Asia/Kolkata"
	c.Reporting.WeekStart = time.Saturday
	const q = "Total due from 2026-12-19 until 2026-12-26 exclusive?"
	lead := &feedbackLead{answers: map[string]Response{q: {Status: StatusAnswered, Answer: "USD 13,700"}}}
	resp := lead.run(t, Config{}, Request{Instruction: "How much was due last reporting week?", Operating: c},
		leadCode(`const period = await resolve_period({period:"last_week",calendar:"reporting"}); await final("dates only", {period})`),
		leadCode(`const results = await ask_graphjin({questions:["Total due from "+period.start_date+" until "+period.end_date_exclusive+" exclusive?"]})`),
		leadCode(finish), leadReply(StatusAnswered, "USD 13,700"))
	if lead.askedAt[q] != 2 || resp.Answer != "USD 13,700" || !strings.Contains(lead.client.requests[1], "2026-12-19") {
		t.Fatalf("delegated %v, reply %q", lead.askedAt, resp.Answer)
	}
}

func TestOrganizationLeadLookup(t *testing.T) {
	c := DefaultOperatingContext(time.Now())
	c.Organization = &OrganizationProfile{
		Summary: map[string]string{"name": "Alpine"},
		Sections: map[string][]OrganizationEntry{
			"terminology": {{Name: "North desk", Description: "Orchid Operations"}},
			"teams":       {{Name: "Another team", Description: "Unrelated entry"}},
		},
	}
	c.Personal = map[string]string{"zone": "Asia/Tokyo"}
	c.Label = &OperatingLabel{ID: "internal_label_id", Name: "Planning", Description: "Annual forecasts"}
	c.LabelKey = "private_label_key"
	c.Revisions = map[string]int64{"organization": 3, "personal": 5, "label": 2, "label_profile": 4}
	worker := c.Worker()
	if worker.Revisions["label_profile"] != 4 || worker.Revisions["label"] != 2 || worker.Revisions["organization"] != 3 || worker.Personal != nil || worker.Organization == nil || worker.Revisions["personal"] != 0 {
		t.Fatalf("worker snapshot %+v", worker)
	}
	matches, _ := worker.Organization.prompt(3, "Which team is “NORTH desk”?")["matches"].(map[string][]OrganizationEntry)
	if len(matches) != 1 || len(matches["terminology"]) != 1 || matches["terminology"][0].Description != "Orchid Operations" || worker.Organization.prompt(3, "north desktop")["matches"] != nil {
		t.Fatalf("bad section matches %v", matches)
	}
	lead := &feedbackLead{}
	resp := lead.run(t, Config{}, Request{Instruction: "Which team is listed in our terminology?", Operating: c},
		leadCode(`const info=await get_organization({section:"terminology"}); await final("premature",{})`),
		leadCode(`await final("Name the team",info)`), leadReply(StatusAnswered, "Orchid Operations"))
	requests := lead.client.requests
	for _, prompt := range []string{fmt.Sprint(worker.Prompt()), strings.Join(requests, " ")} {
		if strings.Contains(prompt, c.LabelKey) || strings.Contains(prompt, c.Label.ID) || !strings.Contains(prompt, c.Label.Description) {
			t.Error("invalid access label projection")
		}
	}
	if resp.Answer != "Orchid Operations" || len(requests) < 3 || !strings.Contains(requests[0], "Alpine") || strings.Contains(requests[0], "Orchid Operations") || !strings.Contains(requests[1], "Orchid Operations") || strings.Contains(strings.Join(requests, " "), "Unrelated entry") {
		t.Fatalf("unexpected lookup %q, %d calls", resp.Answer, len(requests))
	}
}

func TestOrganizationMentionLimit(t *testing.T) {
	p := OrganizationProfile{Sections: map[string][]OrganizationEntry{
		"teams":       {{Name: "A+B"}, {Name: "East"}, {Name: "West"}},
		"terminology": {{Name: "Alpha"}, {Name: "Omega"}},
	}}
	matches := p.prompt(1, "Northeast, A+B, west, Alpha and Omega")["matches"].(map[string][]OrganizationEntry)
	if len(matches["teams"]) != 2 || matches["teams"][1].Name != "West" || len(matches["terminology"]) != 1 || matches["terminology"][0].Name != "Alpha" {
		t.Fatalf("unexpected matches %+v", matches)
	}
}

func TestBusinessDefinitionProjection(t *testing.T) {
	c := DefaultOperatingContext(time.Now())
	if _, ok := c.PromptFor("Backlog")["business_definitions"]; ok {
		t.Fatal("unresolved lookup claimed as evidence")
	}
	c.Definitions = []BusinessDefinition{}
	if raw, _ := json.Marshal(c.PromptFor("Backlog")["business_definitions"]); string(raw) != "[]" {
		t.Fatal("worker cannot distinguish an empty result")
	}
	c.Definitions = append(c.Definitions, BusinessDefinition{Name: "Backlog", Meaning: "Open orders"})
	if !c.Definitions[0].Mentioned("Show the BACKLOG.") || c.Definitions[0].Mentioned("Backlogs by region") {
		t.Fatal("whole term matching failed")
	}
	if _, ok := c.Worker().PromptFor("Another question")["business_definitions"]; ok {
		t.Fatal("delegated question inherited the lead's matches")
	}
}
