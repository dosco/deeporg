package serv

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestNormalizeWorkflowName(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "plain", in: "daily_report", want: "daily_report"},
		{name: "prefixed slash", in: "/daily_report", want: "daily_report"},
		{name: "js suffix", in: "daily_report.js", want: "daily_report"},
		{name: "path traversal", in: "../secret", wantErr: true},
		{name: "slash path", in: "team/daily", wantErr: true},
		{name: "empty", in: "", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeWorkflowName(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunNamedWorkflow_LoadsFromWorkflowsDir(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/hello.js", []byte(`function main(input) { return { ok: true, value: input.value }; }`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{Serv: Serv{MCP: MCPConfig{}}}})

	out, err := s.runNamedWorkflow(context.Background(), "hello", map[string]any{"value": 7}, nil)
	if err != nil {
		t.Fatalf("runNamedWorkflow error: %v", err)
	}

	res, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", out)
	}

	if okVal, _ := res["ok"].(bool); !okVal {
		t.Fatalf("expected ok=true, got %#v", res["ok"])
	}
	if val, _ := res["value"].(int64); val != 7 {
		t.Fatalf("expected value=7, got %#v", res["value"])
	}
}

func TestWorkflowPathRejected(t *testing.T) {
	if _, err := NewConfig("workflows:\n  path: custom_flows\n", "yaml"); err == nil {
		t.Fatal("a workflow directory must not be accepted")
	}
}

func TestRunNamedWorkflow_CanCallGJTools(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/syntax.js", []byte(`
function main() {
  return gj.tools.queryCatalog({ where: { kind: { eq: "help" } }, limit: 1 });
}
`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{Serv: Serv{MCP: MCPConfig{}}}})

	out, err := s.runNamedWorkflow(context.Background(), "syntax", map[string]any{}, nil)
	if err != nil {
		t.Fatalf("runNamedWorkflow error: %v", err)
	}

	res, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", out)
	}

	cards, ok := res["cards"].([]any)
	if !ok || len(cards) == 0 {
		t.Fatalf("expected query_catalog cards output, got keys: %#v", res)
	}
}

func TestRunNamedWorkflow_CanExecuteGraphQLWhenAllowed(t *testing.T) {
	ms := newSQLiteReadyMCPServer(t, nil, nil)
	ms.service.conf().MCP.AllowRawQueries = true

	if err := ms.service.fs.Put("/workflows/query.js", []byte(`
function main(input) {
  return gj.tools.executeGraphql({
    query: "query { users(where: { id: { eq: $id } }) { id name } }",
    variables: { id: input.id }
  });
}
`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	out, err := ms.service.runNamedWorkflow(context.Background(), "query", map[string]any{"id": 1}, nil)
	if err != nil {
		t.Fatalf("runNamedWorkflow error: %v", err)
	}

	res, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", out)
	}

	data, ok := res["data"].(map[string]any)
	if !ok {
		t.Fatalf("expected executeGraphql data payload, got %#v", res)
	}
	users, ok := data["users"].([]any)
	if !ok || len(users) != 1 {
		t.Fatalf("expected one user, got %#v", data["users"])
	}
}

func TestRunNamedWorkflow_CannotBypassMutationGate(t *testing.T) {
	ms := newSQLiteReadyMCPServer(t, nil, nil)
	ms.service.conf().MCP.AllowRawQueries = true
	ms.service.conf().MCP.AllowMutations = false

	if err := ms.service.fs.Put("/workflows/mutate.js", []byte(`
function main() {
  return gj.tools.executeGraphql({
    query: "mutation { users(delete: true, where: { id: { eq: 1 } }) { id } }"
  });
}
`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	_, err := ms.service.runNamedWorkflow(context.Background(), "mutate", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "mutations are not allowed") {
		t.Fatalf("workflow mutation gate error = %v", err)
	}
}

func TestRunNamedWorkflow_UsesConfiguredTimeout(t *testing.T) {
	mem := &fixtureAssets{}
	// Workflow that spins forever — should be interrupted by the configured timeout
	if err := mem.Put("/workflows/spin.js", []byte(`function main() { while (true) {} }`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
		// 1 second
	}, runtimeSnapshot{conf: &Config{Serv: Serv{MCP: MCPConfig{WorkflowTimeout: 1}}}})

	start := time.Now()
	_, err := s.runNamedWorkflow(context.Background(), "spin", map[string]any{}, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("expected 'exceeded' in error, got: %v", err)
	}
	// Should complete around 1s, not the default 5s
	if elapsed > 3*time.Second {
		t.Fatalf("expected timeout around 1s, took %s — config was likely ignored", elapsed)
	}
}

func TestRunNamedWorkflow_DefaultTimeoutWhenNotConfigured(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/spin.js", []byte(`function main() { while (true) {} }`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
		// WorkflowTimeout not set — should default to 5s
	}, runtimeSnapshot{conf: &Config{}})

	start := time.Now()
	_, err := s.runNamedWorkflow(context.Background(), "spin", map[string]any{}, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected timeout error")
	}
	// Should be around 5s (the default), not instant
	if elapsed < 4*time.Second || elapsed > 8*time.Second {
		t.Fatalf("expected default timeout ~5s, took %s", elapsed)
	}
}

func TestRunNamedWorkflow_RespectsContextCancellation(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/spin.js", []byte(`function main() { while (true) {} }`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{}})

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()

	_, err := s.runNamedWorkflow(ctx, "spin", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected timeout/cancel error")
	}

	if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("expected deadline exceeded error, got: %v", err)
	}
}

func TestRunNamedWorkflow_BlocksExecuteWorkflowTool(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/nested.js", []byte(`
function main() {
  return gj.tools.call("execute_workflow", { name: "nested" });
}
`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{}})

	_, err := s.runNamedWorkflow(context.Background(), "nested", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected error from blocked execute_workflow tool")
	}

	if !strings.Contains(err.Error(), "cannot be called from workflow runtime") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A workflow that declares a required variable refuses to run without it.
func TestRunNamedWorkflow_RequiresDeclaredVariables(t *testing.T) {
	mem := &fixtureAssets{}
	src := `// @graphjin-workflow {"description":"Echo named input","variables":[{"name":"value","type":"number","required":true}]}
function main(input) { return { seen: input.value }; }
`
	if err := mem.Put("/workflows/echo.js", []byte(src)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}
	s := seedRuntime(&graphjinService{fs: mem}, runtimeSnapshot{conf: &Config{}})

	_, err := s.runNamedWorkflow(context.Background(), "echo", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "workflow requires variables") || !strings.Contains(err.Error(), "value") {
		t.Fatalf("expected the missing required variable to be named, got %v", err)
	}

	out, err := s.runNamedWorkflow(context.Background(), "echo", map[string]any{"value": 7}, nil)
	if err != nil {
		t.Fatalf("run with the variable: %v", err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), `"seen":7`) {
		t.Fatalf("expected seen=7 after providing the variable, got %s", raw)
	}
}

func TestRunNamedWorkflow_BlocksWorkflowMutationTools(t *testing.T) {
	mem := &fixtureAssets{}
	if err := mem.Put("/workflows/nope.js", []byte(`
function main() {
  return gj.tools.call("save_workflow", {
    name: "oops",
    description: "nope",
    code: "function main(input) { return input; }"
  });
}
`)); err != nil {
		t.Fatalf("write workflow: %v", err)
	}

	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{}})

	_, err := s.runNamedWorkflow(context.Background(), "nope", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected blocked workflow mutation tool error")
	}
	if !strings.Contains(err.Error(), "save_workflow") || !strings.Contains(err.Error(), "cannot be called from workflow runtime") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A name that resolves to no workflow is answered with the ones the caller
// can run, so a mistyped or invented name has a way forward.
func TestRunNamedWorkflow_UnknownNameListsTheRealOnes(t *testing.T) {
	mem := &fixtureAssets{}
	for _, name := range []string{"sla_breach_check", "dunning_retry_check"} {
		if err := mem.Put("/workflows/"+name+".js", []byte(`function main() { return { ok: true }; }`)); err != nil {
			t.Fatalf("write workflow: %v", err)
		}
	}
	s := seedRuntime(&graphjinService{
		fs: mem,
	}, runtimeSnapshot{conf: &Config{Serv: Serv{MCP: MCPConfig{}}}})

	_, err := s.runNamedWorkflow(context.Background(), "sla_breaches", map[string]any{}, nil)
	if err == nil {
		t.Fatal("an unknown workflow name must fail")
	}
	want := "workflow not found: sla_breaches; the workflows you can run are: dunning_retry_check, sla_breach_check"
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestWorkflowUsage(t *testing.T) {
	log, observed := observer.New(zap.InfoLevel)
	s := seedRuntime(&graphjinService{fs: &fixtureAssets{}, log: zap.New(log).Sugar()}, runtimeSnapshot{conf: &Config{}})
	for _, tc := range []struct {
		entry, script        string
		checkpoint, tool, ok bool
	}{
		{"graphql", "function main(){globalThis.local=1}", false, false, true},
		{"graphql", "function main(){throw Error('private error')}", false, false, false},
		{"watch", `function main(){if (globalThis.local) throw Error("state escaped"); return gj.tools.queryCatalog({where:{kind:{eq:"help"}},limit:1});}`, false, true, true},
		{"watch", `function main(){if (gj.tools) throw Error("unexpected tools");return 1}`, true, false, true},
		{"resume", resumeMarker + "\nfunction main(){if (gj.tools) throw Error('unexpected tools');return 2}", true, false, true},
	} {
		ctx := t.Context()
		if tc.entry == "watch" {
			ctx = context.WithValue(ctx, workflowStartKey{}, workflowStart{watch: "private watch"})
		}
		if tc.checkpoint {
			ctx = context.WithValue(ctx, workflowStepKey{}, true)
		}
		_, err := s.runWorkflowScript(ctx, "private workflow", tc.script, map[string]any{"payload": "private input"}, nil)
		if (err == nil) != tc.ok {
			t.Fatalf("script %q: %v", tc.script, err)
		}
		entries := observed.TakeAll()
		if len(entries) != 1 || entries[0].Message != "GraphJin workflow usage" {
			t.Fatalf("unexpected telemetry: %v", entries)
		}
		fields := entries[0].ContextMap()
		if len(fields) != 5 || fields["entry"] != tc.entry || fields["tool_used"] != tc.tool || fields["checkpoint"] != tc.checkpoint || fields["success"] != tc.ok || fields["duration_ms"] == nil {
			t.Fatalf("unexpected usage fields: %v", fields)
		}
	}
}

func TestWorkflowLocalToolMetadata(t *testing.T) {
	for _, raw := range []bool{false, true} {
		s := seedRuntime(&graphjinService{fs: &fixtureAssets{}}, runtimeSnapshot{conf: &Config{Serv: Serv{MCP: MCPConfig{AllowRawQueries: raw}}}})
		transport := s.newEvaluationMCPServer(t.Context())
		want := transport.buildJSRuntimeAPI().Functions
		const src = `function main(){return gj.meta.listFunctions()}`
		result, err := s.runWorkflowScript(t.Context(), "metadata", src, nil, nil)
		if err != nil || !reflect.DeepEqual(result, want) {
			t.Fatalf("raw=%t: workflow function metadata changed (%T): %v", raw, result, err)
		}
		s.conf().MCP.Disable = true
		result, err = s.runWorkflowScript(t.Context(), "disabled", src, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, fn := range result.([]JSRuntimeFunction) {
			if fn.Tool != "" {
				t.Fatalf("disabled MCP exposed tool %s", fn.Name)
			}
		}
	}
}

func BenchmarkWorkflowScript(b *testing.B) {
	s := seedRuntime(&graphjinService{fs: &fixtureAssets{}}, runtimeSnapshot{conf: &Config{}})
	for name, src := range map[string]string{
		"input": `function main(input){return input.value+1;}`,
		"tool":  `function main(){return gj.tools.queryCatalog({where:{kind:{eq:"help"}},limit:1}).cards.length;}`,
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			input := map[string]any{"value": 0}
			for b.Loop() {
				if got, err := s.runWorkflowScript(b.Context(), name, src, input, nil); err != nil || got != int64(1) {
					b.Fatalf("result: %v, %v", got, err)
				}
			}
		})
	}
}
