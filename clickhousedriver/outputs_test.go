package clickhousedriver

import (
	"encoding/json"
	"testing"
)

func TestProjectedJoinKeyAndAliases(t *testing.T) {
	node := &Node{FieldName: "records", Outputs: map[string]string{"id": "id", "a": "b", "b": "a", "__gj_db_join_1": "owner", "copy": "b"}}
	rows := []map[string]any{{"id": 1, "owner": 42, "a": 2, "b": 3}, {"id": 2, "owner": nil, "a": 4, "b": 5}}
	raw, err := marshalRoot(node, rows)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Records []map[string]any }
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Records) != 2 {
		t.Fatalf("%s: %v", raw, err)
	}
	x, y := got.Records[0], got.Records[1]
	if _, leak := x["owner"]; leak || x["__gj_db_join_1"] != float64(42) || y["__gj_db_join_1"] != nil || x["a"] != float64(3) || x["b"] != float64(2) || x["copy"] != x["a"] || y["copy"] != float64(5) || x["id"] != float64(1) {
		t.Fatalf("unexpected projection %s", raw)
	}
}
