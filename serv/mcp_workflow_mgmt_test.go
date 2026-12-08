package serv

import (
	"testing"
)

func TestParseWorkflowMeta(t *testing.T) {
	src := `// @graphjin-workflow {"description":"Test workflow","tags":["a","b"],"variables":[{"name":"limit","type":"number","required":true}]}
function main() { return 1; }
`
	meta, ok := parseWorkflowMeta(src)
	if !ok {
		t.Fatal("expected metadata to be found")
	}
	if meta.Description != "Test workflow" {
		t.Fatalf("wrong description: %s", meta.Description)
	}
	if len(meta.Tags) != 2 {
		t.Fatalf("wrong tags count: %d", len(meta.Tags))
	}
	if len(meta.Variables) != 1 || meta.Variables[0].Name != "limit" || !meta.Variables[0].Required {
		t.Fatalf("wrong variables: %v", meta.Variables)
	}

	// No metadata
	_, ok = parseWorkflowMeta("function main() {}")
	if ok {
		t.Fatal("expected no metadata")
	}
}
