package serv

import (
	"context"
	"errors"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestVerifiedCalculations(t *testing.T) {
	s, db, ctx := newMetricFixture(t, nil, `
 CREATE TABLE observations(id INTEGER PRIMARY KEY, site TEXT, observed DATE, samples INTEGER);
 INSERT INTO observations VALUES (1,'north','2026-03-08',18),(2,'north','2026-03-02',12),(3,'south','2026-03-01',6),(4,NULL,'2026-03-09',200);
 CREATE TABLE volunteers(id INTEGER PRIMARY KEY);
 INSERT INTO volunteers VALUES(1),(2);`)
	snap := s.metricCatalog(ctx)
	op := gjagent.DefaultOperatingContext(time.Date(2026, 3, 9, 2, 0, 0, 0, time.UTC))
	op.Reporting.Zone = "America/New_York"
	ctx = context.WithValue(ctx, operatingKey{}, op)
	var primary, related string
	for _, c := range snap.Cards {
		if c.Kind == "table" {
			switch c.TableName {
			case "observations":
				primary = c.ID
			case "volunteers":
				related = c.ID
			}
		}
	}
	if primary == "" || related == "" {
		t.Fatal("missing tables")
	}
	for _, tc := range []struct {
		formula, want string
		failure       error
	}{
		{"count distinct site on observations", "2", nil},
		{"count observations / count volunteers", "2", nil},
		{"count observations where site = north / count observations", "0.5", nil},
		{"count observations / count observations where site = none", "", errUndefinedRatio},
		{"sum samples on observations last 7 days on observed compare previous", "30 (previous 7 days: 6)", nil},
		{"count observations last 7 days on site", "", errMetricUnavailable},
		{"count observations / count accounts", "", errDefinitionAccess},
	} {
		t.Run(tc.formula, func(t *testing.T) {
			r := definitionRecord{Entry: gjagent.BusinessDefinition{CardID: primary, RelatedCard: related, Name: "Participation", Meaning: "Research group", Formula: tc.formula}}
			e := s.bindDefinition(ctx, snap, &r)
			var display string
			if e == nil {
				display, e = s.checkDefinition(ctx, r)
			}
			if !errors.Is(e, tc.failure) || display != tc.want {
				t.Fatalf("%q %v", display, e)
			}
			if e == nil {
				resp := s.answerCalculation(ctx, gjagent.Request{}, r)
				if resp.Status != gjagent.StatusAnswered || resp.Actions == nil {
					t.Fatal(resp)
				}
			}
		})
	}

	// A partial page of groups must never be reported as a distinct total.
	if _, err := db.Exec("WITH RECURSIVE seq(x) AS (VALUES(5) UNION ALL SELECT x+1 FROM seq WHERE x<1008) INSERT INTO observations(id,site) SELECT x,'site'||x FROM seq"); err != nil {
		t.Fatal(err)
	}
	r := definitionRecord{Entry: gjagent.BusinessDefinition{CardID: primary, Name: "Sites", Formula: "count distinct site on observations"}}
	if err := s.bindDefinition(ctx, snap, &r); err != nil {
		t.Fatal(err)
	}
	if value, err := s.checkDefinition(ctx, r); !errors.Is(err, errDistinctLimit) || value != "" {
		t.Fatalf("partial distinct result %s %v", value, err)
	}
}
