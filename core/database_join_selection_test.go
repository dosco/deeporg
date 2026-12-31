package core

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

func TestDatabaseJoinEditsFollowResponsePath(t *testing.T) {
	plan := &databaseJoinPlan{sel: &qcode.Select{Field: qcode.Field{FieldName: "owner"}}}
	tree := databaseJoinTree{paths: map[string]*databaseJoinTree{
		"orders": {markers: map[string]*databaseJoinPlan{"__gj_db_join_1": plan}},
	}}
	raw := []byte(`{"orders":[{"payload":{"__gj_db_join_1":7},"__gj_db_join_1":7},{"__gj_db_join_1":null}],"extra":{"__gj_db_join_1":7}}`)
	var edits []databaseJoinEdit
	if err := tree.edits(json.NewDecoder(bytes.NewReader(raw)), raw, &edits); err != nil {
		t.Fatal(err)
	}
	if len(edits) != 2 ||
		string(raw[edits[0].start:edits[0].end]) != `"__gj_db_join_1":7` ||
		string(edits[1].key) != "null" || edits[0].plan != plan ||
		edits[0].start != bytes.Index(raw, []byte(`},"__gj_db_join_1":7`))+2 {
		t.Fatalf("wrong marker positions: %+v", edits)
	}
}
