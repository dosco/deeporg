package tests_test

import (
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
)

const productByIDWorkflow = `
function main(input) {
  return gj.tools.executeGraphql({
    query: "query($id: Int!) { products(id: $id) { id name } }",
    variables: { id: input.id }
  });
}
`

func TestWorkflowExecutesDynamicGraphQLWithVariables(t *testing.T) {
	parallelFixtureRead(t)
	gjs := newCatalogControlPlaneService(t, serv.MCPConfig{

		AllowWorkflowUpdates: true,
		AllowRawQueries:      true,
	})
	vars, err := json.Marshal(map[string]string{"name": "product_by_id", "code": productByIDWorkflow})
	if err != nil {
		t.Fatal(err)
	}
	_, err = gjs.GetGraphJin().GraphQL(sourceModeIntegrationAdminContext(),
		`mutation SaveWorkflow($name: String!, $code: String!) { gj_workflow(insert:{ name:$name description:"Look up one product by ID" code:$code }) { name } }`, vars, nil)
	if err != nil {
		t.Fatalf("save workflow: %v", err)
	}
	for _, id := range []int{2, 3} {
		vars, err := json.Marshal(map[string]int{"id": id})
		if err != nil {
			t.Fatal(err)
		}
		res, err := gjs.GetGraphJin().GraphQL(sourceModeIntegrationAdminContext(), `mutation RunWorkflow($id: Int!) {
			gj_workflow_execution(insert: {workflow_name: "product_by_id", variables: {id: $id}}) {
				status result_json error
			}
		}`, vars, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Run struct {
				Status string `json:"status"`
				Result string `json:"result_json"`
			} `json:"gj_workflow_execution"`
		}
		decodeControlPlaneJSON(t, res.Data, &out)
		if out.Run.Status != "ok" {
			t.Fatalf("workflow failed: %s", res.Data)
		}
		var result struct {
			Data struct {
				Products struct{ ID int }
			}
			Errors []any
		}
		decodeControlPlaneJSON(t, []byte(out.Run.Result), &result)
		if len(result.Errors) != 0 || result.Data.Products.ID != id {
			t.Fatalf("expected product %d, got %s", id, out.Run.Result)
		}
	}
}
