package openapi

import (
	"testing"
)

const inlineWidgetsSpec = `
openapi: 3.0.0
info: { title: Widgets, version: '1.0' }
paths:
  /widgets:
    get:
      operationId: listWidgets
      responses:
        '200':
          description: ok
          content:
            application/json:
              schema: { type: array, items: { type: object } }
`

func TestLoadInlineDocumentWithoutSpecsDir(t *testing.T) {
	res, err := Load(map[string]SpecConfig{
		"widgets": {SourceName: "widgets_api", Document: inlineWidgetsSpec},
	}, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(res.Registry.Specs) != 1 {
		t.Fatalf("specs = %d, want 1 (warnings %v)", len(res.Registry.Specs), res.Warnings)
	}
	spec := res.Registry.Specs[0]
	if spec.Key != "widgets" || spec.SourceName != "widgets_api" {
		t.Fatalf("spec = key %q source %q", spec.Key, spec.SourceName)
	}
	if string(spec.SourceDocument) != inlineWidgetsSpec {
		t.Fatal("inline document bytes were not kept on the spec")
	}
	if len(spec.Operations) != 1 || spec.Operations[0].OperationID != "listWidgets" {
		t.Fatalf("operations = %+v", spec.Operations)
	}
}

func TestValidateDocument(t *testing.T) {
	if err := ValidateDocument(inlineWidgetsSpec); err != nil {
		t.Fatalf("valid document: %v", err)
	}
	if err := ValidateDocument("openapi: [unclosed"); err == nil {
		t.Fatal("a document that does not parse should fail")
	}
}
