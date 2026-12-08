package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRecoveryEvidenceCapturesNext(t *testing.T) {
	out := map[string]any{"recovery": map[string]any{
		"kind": "some_kind",
		"next": map[string]any{"recommended_tool": "execute_graphql", "reason": "Execute the corrected write once."},
	}}
	captured := recoveryEvidence(out)
	payload, _ := json.Marshal(captured)
	for _, want := range []string{"next", "execute_graphql", "Execute the corrected write once."} {
		if !strings.Contains(string(payload), want) {
			t.Fatalf("evidence must record the recommended tool and reason, missing %q: %s", want, payload)
		}
	}
}
