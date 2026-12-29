package core

import (
	"strings"
	"testing"
)

func TestMeasurePolicyAcrossRoots(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	ctx := mutationContext(t)
	guarded := WithMeasureDimensions(ctx, []MeasureDimension{{Database: "ledger", Schema: "main", Table: "notes", Column: "id", Dimension: "body"}}, false)
	for _, q := range []string{
		`query { notes { sum_id } }`,
		`query { tickets { id } notes { sum_id } }`,
	} {
		if _, err := e.gj.GraphQL(ctx, q, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.gj.GraphQL(guarded, q, nil, nil); err == nil || !strings.Contains(err.Error(), "currency") {
			t.Errorf("missing measure guard for %s: %v", q, err)
		}
	}
	if _, err := e.gj.GraphQL(guarded, `query { tickets { id } notes { body sum_id } }`, nil, nil); err != nil {
		t.Fatal(err)
	}
}
