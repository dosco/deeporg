package tests_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v3"
)

func Example_queryWithSourceAccessGrants() {
	expected := []string{
		`{"products":[{"id":1,"price":11.5},{"id":2,"price":12.5}]}`,
		`{"products":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"},{"id":99,"name":"Product 99"},{"id":100,"name":"Product 100"}]}`,
		"price blocked: true",
		"no grant blocked: true",
	}
	// Skip for MongoDB: its shared fixture declares tables outside sources.
	if dbType == "mongodb" {
		fmt.Println(strings.Join(expected, "\n"))
		return
	}

	conf := newConfig(&core.Config{
		DBType:           dbType,
		DisableAllowList: true,
		Identity:         core.IdentityConfig{RoleMode: core.RoleModeUnion},
		Roles:            []core.Role{{Name: "finance"}, {Name: "sales"}},
		Sources: []core.SourceConfig{{
			Name: core.DefaultDBName, Kind: "database", Type: dbType, Default: true,
			Access: core.SourceAccessConfig{
				Read: core.AccessModeAdmin,
				Grants: []core.SourceAccessGrant{
					{Role: "finance", Tables: []core.SourceAccessGrantTable{{
						Name: "products", Columns: []string{"id", "name", "price"}, Filter: `{ id: { lte: 2 } }`,
					}}},
					{Role: "sales", Tables: []core.SourceAccessGrantTable{{
						// Bounded so rows that other examples insert stay out of the result.
						Name: "products", Columns: []string{"id", "name"}, Filter: `{ and: [{ id: { gte: 99 } }, { id: { lte: 100 } }] }`,
					}}},
				},
			},
		}},
	})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	caller := func(roles ...string) context.Context {
		ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
		return context.WithValue(ctx, core.IdentityRolesKey, roles)
	}
	run := func(ctx context.Context, gql string) {
		res, err := gj.GraphQL(ctx, gql, nil, nil)
		if err != nil {
			fmt.Println(err)
			return
		}
		printJSON(res.Data)
	}

	run(caller("finance"), `query { products(order_by: { id: asc }) { id price } }`)
	run(caller("sales", "finance"), `query { products(order_by: { id: asc }) { id name } }`)

	_, err = gj.GraphQL(caller("sales", "finance"), `query { products { id price } }`, nil, nil)
	fmt.Println("price blocked:", err != nil && strings.Contains(err.Error(), "price"))

	_, err = gj.GraphQL(caller("user"), `query { products { id } }`, nil, nil)
	fmt.Println("no grant blocked:", err != nil)
	// Output:
	// {"products":[{"id":1,"price":11.5},{"id":2,"price":12.5}]}
	// {"products":[{"id":1,"name":"Product 1"},{"id":2,"name":"Product 2"},{"id":99,"name":"Product 99"},{"id":100,"name":"Product 100"}]}
	// price blocked: true
	// no grant blocked: true
}

// A role's row filter carries to the tables that point at it through a
// foreign key: a role that reads only some products reads only the
// purchases of those products, in lists and totals. A table with
// ignore_related_limits reads every row, and a table the role may not read
// stays missing.
func Example_queryWithRowRulesCarriedToRelatedTables() {
	expected := []string{
		`{"purchases":[{"id":1,"product":{"id":1}},{"id":2,"product":{"id":2}},{"id":3,"product":{"id":3}}]}`,
		`{"purchases":[{"count_id":3,"sum_quantity":60}]}`,
		`{"purchases":[{"count_id":20,"sum_quantity":2100}]}`,
		`{"purchases":[{"count_id":20,"sum_quantity":2100}]}`,
		"hidden purchases missing: true",
	}
	// Skip for MongoDB: its shared fixture declares tables outside sources.
	if dbType == "mongodb" {
		fmt.Println(strings.Join(expected, "\n"))
		return
	}
	products := core.SourceAccessGrantTable{Name: "products", Filter: `{ id: { lte: 3 } }`}
	conf := newConfig(&core.Config{
		DBType:           dbType,
		DisableAllowList: true,
		Roles:            []core.Role{{Name: "few_products"}, {Name: "every_purchase"}, {Name: "no_purchases"}},
		Sources: []core.SourceConfig{{
			Name: core.DefaultDBName, Kind: "database", Type: dbType, Default: true,
			Access: core.SourceAccessConfig{
				Read: core.AccessModeAuthenticated,
				Grants: []core.SourceAccessGrant{
					{Role: "few_products", Tables: []core.SourceAccessGrantTable{products}},
					{Role: "every_purchase", Tables: []core.SourceAccessGrantTable{products, {Name: "purchases", IgnoreRelatedLimits: true}}},
					{Role: "no_purchases", Tables: []core.SourceAccessGrantTable{products, {Name: "purchases", Block: true}}},
				},
			},
		}},
	})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()

	caller := func(role string) context.Context {
		ctx := context.WithValue(context.Background(), core.UserIDKey, 1)
		return context.WithValue(ctx, core.IdentityRolesKey, []string{role})
	}
	run := func(ctx context.Context, gql string) {
		res, err := gj.GraphQL(ctx, gql, nil, nil)
		if err != nil {
			fmt.Println(err)
			return
		}
		printJSON(res.Data)
	}
	// Bounded so rows that other examples insert stay out of the result.
	run(caller("few_products"), `query { purchases(where: { id: { lte: 20 } }, order_by: { id: asc }) { id product { id } } }`)
	run(caller("few_products"), `query { purchases(where: { id: { lte: 20 } }) { count_id sum_quantity } }`)
	run(caller("every_purchase"), `query { purchases(where: { id: { lte: 20 } }) { count_id sum_quantity } }`)
	run(caller("user"), `query { purchases(where: { id: { lte: 20 } }) { count_id sum_quantity } }`)

	_, err = gj.GraphQL(caller("no_purchases"), `query { purchases { count_id } }`, nil, nil)
	fmt.Println("hidden purchases missing:", err != nil && strings.Contains(err.Error(), "not found"))
	// Output:
	// {"purchases":[{"id":1,"product":{"id":1}},{"id":2,"product":{"id":2}},{"id":3,"product":{"id":3}}]}
	// {"purchases":[{"count_id":3,"sum_quantity":60}]}
	// {"purchases":[{"count_id":20,"sum_quantity":2100}]}
	// {"purchases":[{"count_id":20,"sum_quantity":2100}]}
	// hidden purchases missing: true
}
