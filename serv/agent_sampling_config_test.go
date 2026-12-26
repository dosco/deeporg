package serv

import (
	"testing"
)

// The sampling settings are pointers because unset and zero are different
// requests: the stack already pins temperature 0 when nothing is configured,
// so nil means "leave it alone" and a zero value means "greedy, deliberately,
// and recorded as such in run provenance".
//
// That distinction only survives if the settings loader decodes a pointer field the
// way this assumes. This is the tripwire for that assumption — if it ever
// fails, the fix is a plain float plus a separate "pinned" flag, and nothing
// downstream of the config needs to change.
func TestAgentSamplingConfigDistinguishesUnsetFromZero(t *testing.T) {
	const base = "app_name: test\nhost_port: 0.0.0.0:8080\nsources: []\n"

	absent, err := NewConfig(base, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if absent.Agent.Temperature != nil || absent.Agent.TopP != nil {
		t.Fatalf("a config that says nothing about sampling must leave it unset: %v %v",
			absent.Agent.Temperature, absent.Agent.TopP)
	}

	pinnedZero, err := NewConfig(base+"agent:\n  temperature: 0\n", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if pinnedZero.Agent.Temperature == nil {
		t.Fatal("an explicit zero must be distinguishable from unset")
	}
	if *pinnedZero.Agent.Temperature != 0 {
		t.Fatalf("temperature = %v, want 0", *pinnedZero.Agent.Temperature)
	}

	both, err := NewConfig(base+"agent:\n  temperature: 0.8\n  top_p: 0.95\n", "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if both.Agent.Temperature == nil || *both.Agent.Temperature != 0.8 {
		t.Fatalf("temperature did not survive: %v", both.Agent.Temperature)
	}
	if both.Agent.TopP == nil || *both.Agent.TopP != 0.95 {
		t.Fatalf("top_p did not survive: %v", both.Agent.TopP)
	}
}

// The environment variable is the path a training loop actually uses, and it
// needs BindEnv: the generic GJ_* mapper only carries keys that already read
// non-nil, so an unbound key set only in the environment is silently dropped.
func TestAgentSamplingReadsTheEnvironment(t *testing.T) {
	document := "app_name: test\nhost_port: 0.0.0.0:8080\nsources: []\n"
	t.Setenv("GJ_AGENT_TEMPERATURE", "0.8")
	t.Setenv("GJ_AGENT_TOP_P", "0.95")
	conf, err := NewConfig(document, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	if conf.Agent.Temperature == nil || *conf.Agent.Temperature != 0.8 {
		t.Fatalf("GJ_AGENT_TEMPERATURE did not reach the config: %v", conf.Agent.Temperature)
	}
	if conf.Agent.TopP == nil || *conf.Agent.TopP != 0.95 {
		t.Fatalf("GJ_AGENT_TOP_P did not reach the config: %v", conf.Agent.TopP)
	}
}

// Out-of-range values fail at load rather than at request time, where they
// read as a provider outage instead of a typo.
func TestAgentSamplingIsRangeChecked(t *testing.T) {
	document := "app_name: test\nhost_port: 0.0.0.0:8080\nsources: []\nagent:\n  temperature: 5\n"
	if _, err := NewConfig(document, "yaml"); err == nil {
		t.Fatal("a temperature outside the accepted range must be refused at load")
	}
}

// Sampling stays out of the runtime-writable surface, like reasoning: how a
// shared server draws is an operator decision, not a caller's.
func TestAgentSamplingIsNotRuntimeWritable(t *testing.T) {
	for _, field := range []string{"temperature", "top_p"} {
		if agentWritableFields[field] {
			t.Fatalf("%q must not be runtime-writable", field)
		}
	}
}
