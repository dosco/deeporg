package featurecap

import "testing"

func TestRegistry(t *testing.T) {
	for _, kind := range Kinds() {
		if len(Definitions(kind)) == 0 {
			t.Fatalf("kind %q has no definitions", kind)
		}
		for _, def := range Definitions(kind) {
			if _, ok := Lookup(kind, def.Key); !ok {
				t.Fatalf("missing lookup for %s.%s", kind, def.Key)
			}
		}
	}
}

func TestModeDefaults(t *testing.T) {
	write, ok := Lookup(KindSystem, KeyConnectorWrite)
	if !ok || write.DefaultAgentic || !write.ReadOnlyBlocks || write.MCPFlag != "" {
		t.Fatalf("external writes must be independently enabled: %+v", write)
	}
	runtimeRead, _ := Lookup(KindSystem, KeyRuntimeRead)
	if !runtimeRead.DefaultAgentic {
		t.Fatalf("unexpected runtime.read defaults: %+v", runtimeRead)
	}
	execute, _ := Lookup(KindWorkflows, KeyWorkflowExecute)
	if !execute.DefaultAgentic {
		t.Fatalf("unexpected workflows.execute defaults: %+v", execute)
	}
}
