package tests_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/core/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runUsersQuery(t *testing.T, gj *core.GraphJin) int {
	t.Helper()
	res, err := gj.GraphQL(context.Background(), `{ users { id } }`, nil, nil)
	require.NoError(t, err)
	var out struct {
		Users []struct {
			ID int `json:"id"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	return len(out.Users)
}

func TestRowDefaultLimit(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	assert.Equal(t, 20, runUsersQuery(t, gj), "OLTP default (unset) should cap at 20 rows")
}

func TestLegacyAnalyticsModeKeepsRowLimit(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, AnalyticsMode: true})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	assert.Equal(t, 20, runUsersQuery(t, gj), "legacy analytics_mode must preserve row limits")
}

func TestRowCustomLimit(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, DefaultLimit: 7})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	assert.Equal(t, 7, runUsersQuery(t, gj), "custom DefaultLimit should win over hardcoded 20")
}

func TestNestedRowDefaultLimit(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	res, err := gj.GraphQL(context.Background(),
		`{ users { id products { id } } }`, nil, nil)
	require.NoError(t, err)

	var out struct {
		Users []struct {
			ID       int `json:"id"`
			Products []struct {
				ID int `json:"id"`
			} `json:"products"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))
	assert.Equal(t, 20, len(out.Users), "top level should cap at 20")
	for i, u := range out.Users {
		assert.LessOrEqualf(t, len(u.Products), 20, "nested products at user[%d] should also cap at 20", i)
	}
}

func TestGroupedCountsUseAllMatchingRows(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	conf := newConfig(&core.Config{
		DBType:           dbType,
		DisableAllowList: true,
		DefaultLimit:     1,
	})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })

	res, err := gj.GraphQL(context.Background(),
		`{ users(distinct: [disabled]) { disabled count_id } }`, nil, nil)
	require.NoError(t, err)

	var out struct {
		Users []struct {
			Disabled bool `json:"disabled"`
			CountID  int  `json:"count_id"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(res.Data, &out))

	require.Len(t, out.Users, 2, "expected 2 rows (one per distinct disabled), got %d", len(out.Users))
	total := 0
	for _, r := range out.Users {
		total += r.CountID
	}
	assert.Equal(t, 100, total, "counts should sum to 100 seeded users (proves no default_limit truncation pre-group)")
}

func TestLegacyAnalyticsModeConfigAccessor(t *testing.T) {
	if dbType != "postgres" {
		t.Skip("gated to postgres")
	}
	defaultName := "default"
	falseVal := false
	conf := newConfig(&core.Config{
		DBType:           dbType,
		DisableAllowList: true,
		AnalyticsMode:    true,
		Databases: map[string]core.DatabaseConfig{
			defaultName: {
				Type:          dbType,
				AnalyticsMode: &falseVal,
			},
		},
	})
	assert.False(t, conf.EffectiveAnalyticsMode(defaultName),
		"per-DB override should beat server-level default")
	assert.True(t, conf.EffectiveAnalyticsMode("nonexistent"),
		"unknown DB should inherit server-level default")

	trueVal := true
	conf2 := newConfig(&core.Config{
		DBType:           dbType,
		DisableAllowList: true,
		Databases: map[string]core.DatabaseConfig{
			defaultName: {
				Type:          dbType,
				AnalyticsMode: &trueVal,
			},
		},
	})
	assert.True(t, conf2.EffectiveAnalyticsMode(defaultName),
		"per-DB override true should win over server-level false")
}

// The same source serves web pages, agents and reports. Deliberately use a
// tiny page and more groups than the built-in default of 20.
func TestReportLimits(t *testing.T) {
	switch dbType {
	case "postgres", "mysql", "mariadb", "sqlite", "mssql", "oracle", "clickhouse":
	default:
		t.Skip("requires the SQL products fixture with window functions")
	}
	conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, DefaultLimit: 3})
	gj, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	t.Cleanup(func() { gj.Close() })
	for _, tc := range []struct {
		name, args, fields string
		want               int
	}{
		{"page", "", "id", 3},
		{"variable page", ", limit: $n", "id", 3},
		{"groups", "", "id count_id", 30},
		{"window", "", "id running: id @running(aggregate: sum, orderBy: {id: asc})", 30},
		{"top groups", ", limit: 6", "id count_id", 6},
		{"variable groups", ", limit: $n", "id count_id", 8},
		{"variable window", ", limit: $n", "id pos: id @rank(order: asc)", 8},
		{"offset only", ", offset: 5", "id count_id", 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := "{ products(where: {id: {gte: 1, lteq: 30}}, order_by: {id: asc}" + tc.args + ") { " + tc.fields + " } }"
			res, err := gj.GraphQL(context.Background(), query, json.RawMessage(`{"n":8}`), nil)
			require.NoError(t, err)
			var out struct {
				Products []struct {
					ID      int `json:"id"`
					Running int `json:"running"`
				} `json:"products"`
			}
			require.NoError(t, json.Unmarshal(res.Data, &out))
			require.Len(t, out.Products, tc.want)
			if tc.name == "window" {
				assert.Equal(t, 465, out.Products[29].Running)
			}
			if tc.name == "offset only" {
				assert.Equal(t, 6, out.Products[0].ID)
			}
			if tc.name == "page" || tc.name == "variable page" {
				assert.Len(t, res.TruncatedRoots(), 1)
			} else {
				assert.Empty(t, res.TruncatedRoots())
			}
		})
	}

	t.Run("role caps reports", func(t *testing.T) {
		conf := newConfig(&core.Config{DBType: dbType, DisableAllowList: true, DefaultLimit: 3})
		require.NoError(t, conf.AddRoleTable("anon", "products", core.Query{Limit: 2}))
		limited, err := core.NewGraphJin(conf, db)
		require.NoError(t, err)
		defer limited.Close()
		for _, args := range []string{"", ", limit: 8", ", limit: $n"} {
			query := "{ products(order_by: {id: asc}" + args + ") { id count_id } }"
			res, err := limited.GraphQL(context.Background(), query, json.RawMessage(`{"n":8}`), nil)
			require.NoError(t, err)
			var out struct{ Products []json.RawMessage }
			require.NoError(t, json.Unmarshal(res.Data, &out))
			require.Len(t, out.Products, 2, query)
			require.Len(t, res.TruncatedRoots(), 1, query)
		}
	})
}
