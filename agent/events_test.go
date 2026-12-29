package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCommunityCalendar(t *testing.T) {
	c := DefaultOperatingContext(time.Date(2026, 3, 8, 6, 0, 0, 0, time.UTC))
	c.Reporting.Zone = "America/New_York"
	c.Personal = map[string]string{"zone": "Asia/Tokyo"}
	c.Events = []CalendarEvent{
		{Name: "Vigil", Kind: "observance", Date: "2026-03-07", Start: "22:00", Finish: "04:00", Scope: "label"},
		{Name: "Food pantry", Kind: "volunteer shift", Date: "2026-03-01", Repeat: "weekly", Until: "2026-03-08", Scope: "account"},
		{Name: "Private check-in", Kind: "mentoring", Date: "2026-03-08", Scope: "personal"},
		{Name: "Peer review", Kind: "research", Date: "2026-03-05", Through: "2026-03-09", Scope: "account"},
		{Name: "Remote assembly", Zone: "Asia/Tokyo", Date: "2026-03-09", Start: "05:00", Finish: "06:00", Scope: "label"},
	}
	rows, err := c.EventsBetween("2026-03-08", "2026-03-08")
	if err != nil || len(rows) != 5 {
		t.Fatal(rows, err)
	}
	for _, r := range rows {
		if r.Name == "Vigil" && r.End.Sub(r.Start) != 5*time.Hour {
			t.Fatal("overnight DST", r)
		}
		if r.Name == "Food pantry" && r.End.Sub(r.Start) != 23*time.Hour {
			t.Fatal("all-day DST", r)
		}
	}
	if next, _ := c.EventsBetween("2026-03-15", "2026-03-15"); len(next) != 0 {
		t.Fatal(next)
	}
	raw, _ := json.Marshal(c.Worker().Prompt())
	if strings.Contains(string(raw), "Private") || !strings.Contains(string(raw), "Vigil") || len(c.Events) != 5 {
		t.Fatal(string(raw))
	}
	for _, e := range []CalendarEvent{{Name: "Invalid", Date: "2026-02-29"}, {Name: "Bad clock", Date: "2026-03-01", Start: "1"}, {Name: "Claim", Date: "2026-02-01", Scope: "label"}} {
		if e.Validate() == nil {
			t.Fatal(e)
		}
	}
}

func TestCalendarEventRanges(t *testing.T) {
	c := DefaultOperatingContext(time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC))
	c.Events = []CalendarEvent{
		{Name: "Last observation", Date: "2026-01-31", Repeat: "monthly", Scope: "account"},
		{Name: "Evening prayer", Date: "2026-01-01", Repeat: "daily", Scope: "label"},
		{Name: "Skipped clock", Date: "2026-03-08", Zone: "America/New_York", Start: "02:15", Finish: "04:30", Scope: "personal"},
	}
	if _, err := c.eventLookup("2026-01-01", "2026-04-04"); err == nil {
		t.Fatal("accepted over 93 dates")
	}
	page, err := c.eventLookup("2026-01-01", "2026-04-03")
	// Only January and March have a 31st. A nonexistent 02:15 is skipped.
	if err != nil || page["total"] != 95 || page["truncated"] != true || len(page["events"].([]Occurrence)) != 40 {
		t.Fatal(page, err)
	}
	if rows, err := c.EventsBetween("2026-02-28", "2026-02-28"); err != nil || len(rows) != 1 || rows[0].Scope != "label" {
		t.Fatal(rows, err)
	}
}
