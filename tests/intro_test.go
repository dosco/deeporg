//go:build !mysql && !mariadb && !sqlite

package tests_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/stretchr/testify/assert"
)

// //go:embed test-db.ddl
// var testSchema []byte

// func TestIntrospection1(t *testing.T) {
// 	ds, err := qcode.ParseSchema(testSchema)
// 	if err != nil {
// 		t.Fatal(err)
// 	}

// 	dbinfo := sdata.NewDBInfo(ds.Type,
// 		ds.Version,
// 		ds.Schema,
// 		"",
// 		ds.Columns,
// 		ds.Functions,
// 		nil)

// 	aliases := map[string][]string{
// 		"users": {"me"},
// 	}

// 	s, err := sdata.NewDBSchema(dbinfo, aliases)
// 	if err != nil {
// 		t.Fatal(err)
// 	}

// 	conf := &Config{}
// 	if _, err = introQuery(s, conf); err != nil {
// 		t.Error(err)
// 	}
// }

func TestIntrospection(t *testing.T) {
	parallelFixtureRead(t)

	conf := newConfig(&core.Config{})
	gj, err := core.NewGraphJin(conf, db)
	if err != nil {
		panic(err)
	}
	defer gj.Close()
	result, err := gj.GraphQL(context.Background(), `query IntrospectionQuery { __schema { queryType { name } } }`, nil, nil)
	assert.NoError(t, err)
	if err == nil {
		assert.NotEmpty(t, result.Data)
	}
}
