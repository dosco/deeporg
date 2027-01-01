package psql_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScenarioListMutationSQL(t *testing.T) {
	for _, kind := range []string{"mssql", "mysql", "mariadb"} {
		for _, op := range []string{"in", "not_in"} {
			t.Run(kind+"/"+op, func(t *testing.T) {
				sql := compileBulkUpdateSQL(t, kind, `mutation {products(where:{id:{`+op+`:$ids}},update:{name:"sold"}){id}}`, map[string]json.RawMessage{"ids": json.RawMessage("[1,2]")})
				if kind == "mssql" {
					if !strings.Contains(sql, "IN (SELECT CAST([value] AS ") || !strings.Contains(sql, "FROM OPENJSON(") || (op == "not_in") != strings.Contains(sql, "NOT IN") {
						t.Fatal(sql)
					}
				} else if !strings.Contains(sql, "JSON_CONTAINS(") || (op == "not_in") != strings.Contains(sql, "NOT JSON_CONTAINS(") || kind == "mariadb" && strings.Contains(sql, " AS JSON), '$')") {
					t.Fatal(sql)
				}
			})
		}
	}
}
