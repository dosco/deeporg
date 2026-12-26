package tests_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

// nolint:errcheck
func TestConfigReuse(t *testing.T) {
	if dbType == "oracle" {
		t.Skip("skipping test for oracle")
	}

	gql := `query {
		products(id: 2) {
			id
		}
	}`

	conf := newConfig(&core.Config{})

	// Create a reference result to compare against
	gjRef, err := core.NewGraphJin(conf, db)
	require.NoError(t, err)
	refRes, err := gjRef.GraphQL(context.Background(), gql, nil, nil)
	require.NoError(t, err)

	t.Run("parallel", func(t *testing.T) {
		for i := 0; i < 10; i++ {
			t.Run(fmt.Sprintf("iter_%d", i), func(t *testing.T) {
				t.Parallel()
				gj, err := core.NewGraphJin(conf, db)
				require.NoError(t, err)
				res, err := gj.GraphQL(context.Background(), gql, nil, nil)
				require.NoError(t, err)
				assert.Equal(t, refRes.Data, res.Data, "should equal")
			})
		}
	})
}

func TestSourceRolesRejectLegacyTables(t *testing.T) {
	conf := newConfig(&core.Config{Roles: []core.Role{{Name: "tester", Tables: []core.RoleTable{{Name: "products"}}}}})
	_, err := core.NewGraphJin(conf, db)
	require.ErrorContains(t, err, "sources[].access")
}

func TestParallelRuns(t *testing.T) {
	skipCassandra(t, "uses per-role full-table queries that aren't partition-bound")
	gql := `query {
		me {
			id
			email
			products {
				id
			}
		}
	}`

	g := errgroup.Group{}

	for i := 0; i < 4; i++ {
		x := i
		g.Go(func() error {
			for n := 0; n < 2; n++ {
				conf := newConfig(&core.Config{

					Tables: []core.Table{
						{Name: "me", Table: "users"},
					},
				})

				err := addCompilerRule(conf, "user", "me", core.Query{
					Filters: []string{"{ id: { eq: $user_id } }"},
				})
				if err != nil {
					return err
				}

				gj, err := core.NewGraphJin(conf, db)
				if err != nil {
					return fmt.Errorf("%d: %w", x, err)
				}
				defer gj.Close()

				ctx := context.WithValue(context.Background(), core.UserIDKey, x)
				_, err = gj.GraphQL(ctx, gql, nil, nil)
				if err != nil {
					return fmt.Errorf("%d: %w", x, err)
				}
			}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		t.Error(err)
	}
}

var benchGQL = `query {
	products(
		# returns only 1 items
		limit: 1,

		# starts from item 10, commented out for now
		# offset: 10,

		# orders the response items by highest price
		order_by: { price: desc },

		# only items with an id >= 30 and < 30 are returned
		where: { id: { and: { greater_or_equals: 20, lt: 28 } } }) {
		id
		name
		price
		owner {
			full_name
			picture : avatar
			email
			category_counts(limit: 2) {
				count
				category {
					name
				}
			}
		}
		category(limit: 2) {
			id
			name
		}
	}
}`

var resultJSON json.RawMessage

func BenchmarkCompile(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()

	vars := json.RawMessage(`{
		"limit": 10
	}`)

	conf := newConfig(&core.Config{})
	conf.Tables = []core.Table{
		{
			Source: core.DefaultDBName, Name: "category_counts",
			Table: "users",
			Type:  "json",
			Columns: []core.Column{
				{Name: "category_id", Type: "int", ForeignKey: "categories.id"},
				{Name: "count", Type: "int"},
			},
		},
		{
			Name:    "products",
			Columns: []core.Column{{Name: "category_ids", ForeignKey: "categories.id"}},
		},
	}

	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	for n := 0; n < b.N; n++ {
		res, err := gj.GraphQL(context.Background(), benchGQL, vars, nil)
		if err != nil {
			panic(err)
		}

		resultJSON = res.Data
	}
}
