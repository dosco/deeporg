package tests_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/stretchr/testify/require"
)

func TestReportPartitionRange(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("requires Postgres timestamp fixture")
	}
	conf := newConfig(&core.Config{
		DBType: dbType, DisableAllowList: true, DefaultLimit: 1,
		Tables: []core.Table{{
			Name:      "products",
			Partition: &core.PartitionConfig{Column: "created_at", DefaultRangeDays: 30},
		}},
	})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	ctx := context.Background()
	_, err = gj.GraphQL(ctx, `{ products { count_id } }`, nil, nil)
	require.ErrorContains(t, err, "requires a filter on partition column \"created_at\"")
	for _, query := range []string{
		`{ products(where: { id: { lteq: 100 }, created_at: { gte: "2000-01-01" } }) { count_id } }`,
		`{ products(unrestricted: true, where: { id: { lteq: 100 } }) { count_id } }`,
	} {
		res, err := gj.GraphQL(ctx, query, nil, nil)
		require.NoError(t, err)
		require.JSONEq(t, `{"products":[{"count_id":100}]}`, string(res.Data))
	}
}

func TestReportAndListingShareSource(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("requires Postgres timestamp fixture")
	}
	for _, legacy := range []bool{false, true} {
		conf := newConfig(&core.Config{
			DBType: dbType, DisableAllowList: true, DefaultLimit: 2, AnalyticsMode: legacy,
		})
		gj, err := core.NewGraphJin(conf, db)
		require.NoError(t, err)
		t.Cleanup(func() { gj.Close() })
		res, err := gj.GraphQL(context.Background(), `{
			page: products(order_by: { id: asc }) { id }
			report: products(where: { id: { lteq: 30 } }, order_by: { owner_id: asc }) { owner_id sum_id }
		}`, nil, nil)
		require.NoError(t, err)
		var out struct{ Page, Report []json.RawMessage }
		require.NoError(t, json.Unmarshal(res.Data, &out))
		require.Len(t, out.Page, 2)
		require.Len(t, out.Report, 30)
		require.Len(t, res.TruncatedRoots(), 1)
		require.Equal(t, "page", res.TruncatedRoots()[0].Path)
	}
}
