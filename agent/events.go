package agent

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// CalendarEvent describes wall time at the event's location. Dates are
// inclusive. An empty clock pair means an all-day event.
type CalendarEvent struct {
	Name    string `json:"name"`
	Kind    string `json:"kind,omitempty"`
	Date    string `json:"date"`
	Through string `json:"through,omitempty"`
	Start   string `json:"start,omitempty"`
	Finish  string `json:"finish,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Repeat  string `json:"repeat,omitempty"`
	Until   string `json:"until,omitempty"`
	Note    string `json:"note,omitempty"`
	Scope   string `json:"scope,omitempty"`
}

func (e CalendarEvent) Validate() error {
	for _, v := range []struct {
		s string
		n int
	}{{e.Name, 90}, {e.Kind, 60}, {e.Note, 240}, {e.Zone, 100}} {
		if strings.TrimSpace(v.s) != v.s || utf8.RuneCountInString(v.s) > v.n || strings.IndexFunc(v.s, unicode.IsControl) >= 0 {
			return errors.New("invalid event text")
		}
	}
	if e.Name == "" || e.Scope != "" || e.Zone == "Local" || strings.HasPrefix(e.Zone, "/") {
		return errors.New("provide an event name and a valid time zone")
	}
	if _, err := time.LoadLocation(e.Zone); err != nil {
		return errors.New("use an IANA time zone")
	}
	first, err := time.Parse(time.DateOnly, e.Date)
	if err != nil || first.Year() < 1 {
		return errors.New("provide an event date")
	}
	if e.Through != "" {
		last, err := time.Parse(time.DateOnly, e.Through)
		if err != nil || last.Before(first) || last.After(first.AddDate(1, 0, 0)) || e.Repeat != "" {
			return errors.New("choose an end date within a year for a single event")
		}
	}
	if e.Start != "" || e.Finish != "" {
		for _, v := range []string{e.Start, e.Finish} {
			if t, err := time.Parse("15:04", v); err != nil || t.Format("15:04") != v {
				return errors.New("provide both start and finish in HH:MM")
			}
		}
		if e.Start == e.Finish && e.Through <= e.Date {
			return errors.New("choose different start and finish times")
		}
	}
	if !slices.Contains([]string{"", "daily", "weekly", "monthly", "yearly"}, e.Repeat) {
		return errors.New("unknown recurrence")
	}
	if e.Until != "" {
		if _, err := time.Parse(time.DateOnly, e.Until); err != nil || e.Repeat == "" || e.Until < e.Date {
			return errors.New("choose a valid last recurrence date")
		}
	}
	return nil
}

func (e CalendarEvent) occurs(day time.Time) bool {
	date := day.Format(time.DateOnly)
	if date < e.Date || e.Until != "" && date > e.Until {
		return false
	}
	first, err := time.Parse(time.DateOnly, e.Date)
	if err != nil {
		return false
	}
	switch e.Repeat {
	case "daily":
		return true
	case "weekly":
		return first.Weekday() == day.Weekday()
	case "monthly":
		return first.Day() == day.Day()
	case "yearly":
		return e.Date[5:] == date[5:]
	}
	return date == e.Date
}

type Occurrence struct {
	Name  string    `json:"name"`
	Kind  string    `json:"kind,omitempty"`
	Scope string    `json:"scope"`
	Zone  string    `json:"zone"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end_exclusive"`
	Note  string    `json:"note,omitempty"`
}

func (e CalendarEvent) occurrence(day time.Time, loc *time.Location) (Occurrence, bool) {
	date := day.Format(time.DateOnly)
	last := date
	if e.Through != "" {
		last = e.Through
	}
	start, end := e.Start, e.Finish
	if start == "" {
		start, end = "00:00", "00:00"
	}
	if e.Start == "" || last == date && end < start {
		d, _ := time.Parse(time.DateOnly, last)
		last = d.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	wall := func(date, clock string) (time.Time, bool) {
		const layout = "2006-01-02 15:04"
		v := date + " " + clock
		t, err := time.ParseInLocation(layout, v, loc)
		return t, err == nil && t.Format(layout) == v
	}
	a, ok := wall(date, start)
	b, valid := wall(last, end)
	return Occurrence{e.Name, e.Kind, e.Scope, loc.String(), a, b, e.Note}, ok && valid && a.Before(b)
}

// EventsBetween uses reporting dates for the requested interval, including
// its last day. Look back one local day to catch overnight shifts.
func (c OperatingContext) EventsBetween(from, through string) ([]Occurrence, error) {
	loc, err := time.LoadLocation(c.Reporting.Zone)
	if err != nil {
		return nil, err
	}
	a, err := time.ParseInLocation(time.DateOnly, from, loc)
	if err != nil {
		return nil, errors.New("use YYYY-MM-DD")
	}
	b, err := time.ParseInLocation(time.DateOnly, through, loc)
	if err != nil || b.Before(a) || !b.Before(a.AddDate(0, 0, 93)) {
		return nil, errors.New("request between 1 and 93 dates")
	}
	b = b.AddDate(0, 0, 1)
	out := []Occurrence{}
	for _, e := range c.Events {
		zone := c.Reporting.Zone
		if e.Scope == "personal" {
			zone = c.Personal["zone"]
		}
		if e.Zone != "" {
			zone = e.Zone
		}
		z, err := time.LoadLocation(zone)
		if err != nil {
			continue
		}
		// Step through civil dates in UTC so a skipped local day cannot stall iteration.
		first, _ := time.Parse(time.DateOnly, a.In(z).Format(time.DateOnly))
		first = first.AddDate(0, 0, -1)
		last, _ := time.Parse(time.DateOnly, b.In(z).Format(time.DateOnly))
		if e.Repeat == "" {
			first, _ = time.Parse(time.DateOnly, e.Date)
			last = first
		}
		for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
			if !e.occurs(d) {
				continue
			}
			if v, ok := e.occurrence(d, z); ok && v.Start.Before(b) && v.End.After(a) {
				out = append(out, v)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Occurrence) int { return a.Start.Compare(b.Start) })
	return out, nil
}

func (c OperatingContext) eventSummary() map[string]any {
	local, err := c.local("reporting")
	if err != nil {
		return nil
	}
	date := local.Format(time.DateOnly)
	today, _ := c.EventsBetween(date, date)
	return map[string]any{"configured": len(c.Events), "today": today[:min(6, len(today))], "today_count": len(today)}
}
func (c OperatingContext) eventLookup(from, through string) (map[string]any, error) {
	rows, err := c.EventsBetween(from, through)
	if err != nil {
		return nil, err
	}
	return map[string]any{"events": rows[:min(len(rows), 40)], "total": len(rows), "truncated": len(rows) > 40, "reporting_zone": c.Reporting.Zone}, nil
}
