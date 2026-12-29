package agent

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestDocumentControlBindings(t *testing.T) {
	q := DocumentDefinition{"q", `query Report($filter_status: String!, $filter_min:Int!, $filter_open:Boolean!, $filter_ratio:Float!, $from:String!, $to:String!){
	orders(where:{status:{eq:$filter_status},id:{gte:$filter_min},active:{eq:$filter_open},ratio:{gt:$filter_ratio},date:{gte:$from,lt:$to},note:{eq:"$user_id"}}){count_id}
	} # $bogus`}
	_, bound, err := q.Inspect()
	if err != nil || !bound.Dated() || len(bound) != 6 || bound["filter_min"].Type != "Int" {
		t.Fatal(bound, err)
	}
	period := &DocumentPeriod{From: "2026-04-01", To: "2026-04-15"}
	blocks := []DocumentBlock{
		{ID: "a", Kind: "control", Title: "Status", Control: &DocumentControl{Type: "select", Variable: "filter_status", Options: []string{"new", "open"}, Default: "new"}},
		{ID: "b", Kind: "control", Title: "Minimum", Control: &DocumentControl{Type: "integer", Variable: "filter_min", Default: float64(0)}},
		{ID: "c", Kind: "control", Title: "Active", Control: &DocumentControl{Type: "checkbox", Variable: "filter_open", Default: false}},
		{ID: "d", Kind: "control", Title: "Ratio", Control: &DocumentControl{Type: "number", Variable: "filter_ratio", Default: 1.25}},
		{ID: "e", Kind: "metric", Source: "q", Field: "count_id"},
	}
	d, err := (WorkDocument{}).Apply(DocumentPatch{Title: "Orders", Period: period, Put: blocks}, []DocumentDefinition{q})
	if err != nil {
		t.Fatal(err)
	}
	values, err := d.Inputs(map[string]any{"filter_status": "open", "filter_open": true})
	if err != nil || !maps.Equal(values, map[string]any{"filter_status": "open", "filter_open": true, "filter_min": float64(0), "filter_ratio": 1.25}) {
		t.Fatal(values, err)
	}
	vars, err := bound.Resolve(period, values)
	if err != nil || vars["from"] != period.From || vars["to"] != period.To || len(vars) != 6 {
		t.Fatal(vars, err)
	}
	quarter := &DocumentPeriod{From: "2026-02-01", To: "2026-05-01"}
	if _, err := bound.Resolve(quarter, values); err == nil {
		t.Fatal("quarter passed manual date limit")
	}
	if _, err := bound.ResolveReport(quarter, values); err != nil {
		t.Fatal(err)
	}
	quarter.From = "2026-02-02"
	if _, err := bound.ResolveReport(quarter, values); err == nil {
		t.Fatal("partial quarter passed calendar validation")
	}
	if d.Blocks[0].Control.Default != "new" {
		t.Fatal("mutated revision")
	}
	for _, invalid := range []map[string]any{
		{"filter_open": 1.0}, {"filter_open": nil}, {"filter_min": 1.25}, {"filter_min": 2147483648.0}, {"filter_ratio": "2.5"}, {"filter_status": "other"}, {"filter_status": []any{"open"}}, {"user_id": "2"}, {"from": period.From},
	} {
		if _, err := d.Inputs(invalid); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
	}
	for _, b := range []DocumentBlock{
		{ID: "x", Kind: "control", Title: "Again", Control: blocks[0].Control},
		{ID: "a", Kind: "control", Title: "Status", Control: &DocumentControl{Type: "select", Variable: "filter_status", Options: []string{"new", "new"}, Default: "new"}},
		{ID: "a", Kind: "control", Title: "Status", Control: &DocumentControl{Type: "text", Variable: "filter_status", Default: strings.Repeat("s", 257)}},
		{ID: "a", Kind: "control", Title: "Status", Control: &DocumentControl{Type: "checkbox", Variable: "filter_status", Default: true}},
		{ID: "a", Kind: "control", Title: "Status", Control: blocks[0].Control, Source: "q"},
		{ID: "x", Kind: "control", Title: "Orphan", Control: &DocumentControl{Type: "text", Variable: "filter_other", Default: "abc"}},
		{ID: "e", Kind: "metric", Source: "q", Field: "count_id", Control: blocks[0].Control},
	} {
		if _, err := d.Apply(DocumentPatch{Put: []DocumentBlock{b}}, nil); err == nil {
			t.Fatalf("accepted %+v", b)
		}
	}
	if _, err := d.Apply(DocumentPatch{Remove: []string{"c"}}, nil); err == nil {
		t.Fatal("missing control")
	}
	for _, index := range []int{0, 4} {
		if got := documentDependencies(d, blocks[index:index+1]); !reflect.DeepEqual(got, blocks) {
			t.Fatal(got)
		}
	}
	if strings.Contains(stringify(documentCandidates(d.Blocks)), "new") {
		t.Fatal("selector saw a default")
	}
}

func TestDocumentVariableGuards(t *testing.T) {
	literal := DocumentDefinition{"q", `query {orders(where:{note:{eq:"$5"}}){count_id}} # $filter_id`}
	if _, bindings, err := literal.Inspect(); err != nil || len(bindings) != 0 {
		t.Fatal("dollar signs in comments and strings are literal", bindings, err)
	}
	for _, query := range []string{
		`query X($user_id:Int!){orders(where:{id:{eq:$user_id}}){count_id}}`,
		`query X($filter_id:Int!){orders(limit:$filter_id){id}}`,
		`query X($filter_id:[Int]!){orders(where:{id:{in:$filter_id}}){count_id}}`,
		`query X($filter_id:Int="five"){orders(where:{id:{eq:$filter_id}}){count_id}}`,
		`query X($filter_id:Int!,$filter_extra:Int!){orders(where:{id:{eq:$filter_id}}){count_id}}`,
		`query X($filter_id:Int!){orders{count_id}}`,
		`query X($filter_skip:Boolean!){orders{count_id @skip(if:$filter_skip)}}`,
		`query X($filter_id:Int[]){orders(where:{id:{eq:$filter_id}}){count_id}}`,
		`query X($filter_id:Int!){orders(where:{id:{eq:$filter_id}}){count_id @skip(if:$filter_id)}}`,
		`query {orders(where:{id:{eq:$filter_id}}){count_id}}`,
		`query {orders(where:{date:{gte:$from}}){count_id}}`,
	} {
		if _, _, err := (DocumentDefinition{"q", query}).Inspect(); err == nil {
			t.Error("accepted", query)
		}
	}
}
