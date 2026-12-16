package main

import (
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
	"github.com/dosco/graphjin/serv/v3"
	"github.com/spf13/cobra"
)

func wiringFor(t *testing.T, size int, opts evalServeOptions) *evalServeWiring {
	t.Helper()
	wiring, err := newEvalServeWiring(&cobra.Command{}, size, opts)
	if err != nil {
		t.Fatal(err)
	}
	return wiring
}

func TestStepWorldRejectsUnboundModelCalls(t *testing.T) {
	env := wiringFor(t, 1, evalServeOptions{Step: true}).envFor(0)
	if _, err := env.ClientFactory(gjagent.Config{}); err == nil {
		t.Fatal("unbound call could reach a provider")
	}
}

func TestWiringMapsEachWorldToItsOwnState(t *testing.T) {
	wiring := wiringFor(t, 2, evalServeOptions{Step: true, External: true})
	pool := &evalInstancePool{instances: []gjeval.Instance{
		&gjeval.StaticInstance{URL: "http://world-0"},
		&gjeval.StaticInstance{URL: "http://world-1"},
	}}

	recorders := wiring.attachRecorders(pool)
	if len(recorders) != 2 {
		t.Fatalf("recorders=%d", len(recorders))
	}
	for index, instance := range pool.instances {
		if recorders[instance] != wiring.recorders[index] {
			t.Fatalf("world %d was mapped to the wrong recorder", index)
		}
	}
	// And the server's lookups agree with that mapping.
	server := &envServer{recorders: recorders}
	if server.recorderFor(pool.instances[0]) != wiring.recorders[0] {
		t.Fatal("the server looked up the wrong recorder")
	}
}

// Asking for neither surface must change nothing: no factory, no recorder, and
// the service keeps using its own configured model exactly as before.
func TestWiringIsInertWhenNothingWasAskedFor(t *testing.T) {
	clearSupportEnv(t)
	wiring := wiringFor(t, 2, evalServeOptions{})
	if len(wiring.recorders) != 0 {
		t.Fatalf("state was created for surfaces nobody asked for: %+v", wiring)
	}
	env := wiring.envFor(0)
	if env.ClientFactory != nil {
		t.Fatal("a plain serve must not put anything in front of the agent's own model")
	}
	if env.MCPRecorder != nil {
		t.Fatal("a plain serve must not record tool calls")
	}

}

// External mode needs a recorder in every world and nothing in front of the
// model: the agent being graded is not GraphJin's.
func TestExternalWiringRecordsWithoutInterceptingTheModel(t *testing.T) {
	clearSupportEnv(t)
	wiring := wiringFor(t, 2, evalServeOptions{External: true})
	if len(wiring.recorders) != 2 {
		t.Fatalf("expected one recorder per world, got %d", len(wiring.recorders))
	}
	env := wiring.envFor(0)
	if env.MCPRecorder == nil {
		t.Fatal("external mode with no recorder would grade an answer with no evidence")
	}
	if env.ClientFactory != nil {
		t.Fatal("external mode must not intercept a model nobody is calling")
	}
}

// A recorder only collects while an episode owns the world; calls made between
// episodes belong to nobody and must not be credited to the next one.
func TestRecorderOnlyCollectsWhileAnEpisodeIsRunning(t *testing.T) {
	recorder := newMCPToolRecorder()
	recorder.record(servToolEvent("before"))
	if events := recorder.stop(); len(events) != 0 {
		t.Fatalf("recorded outside an episode: %+v", events)
	}
	recorder.start()
	recorder.record(servToolEvent("during"))
	events := recorder.stop()
	if len(events) != 1 || events[0].Tool != "during" {
		t.Fatalf("events = %+v", events)
	}
	// Starting again drops whatever the last episode left behind.
	recorder.start()
	recorder.record(servToolEvent("next"))
	recorder.start()
	if events := recorder.stop(); len(events) != 0 {
		t.Fatalf("a new episode inherited the previous one's calls: %+v", events)
	}
	recorder.record(servToolEvent("after"))
	if events := recorder.stop(); len(events) != 0 {
		t.Fatalf("recorded after the episode ended: %+v", events)
	}
}

func servToolEvent(tool string) serv.MCPToolEvent {
	return serv.MCPToolEvent{Tool: tool, Arguments: map[string]any{"query": "query { accounts { count_id } }"}}
}
