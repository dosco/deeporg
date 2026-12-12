package agent

import (
	"context"
	"errors"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

// A write the caller may not make is refused on the query it sends
// (TestExecuteGraphQLCapabilityDenialIsPolicyFinalAndNeverDispatched), not
// guessed from the instruction's words. The guess refused an admin's watch
// change because the lead wrote "do not delete their definitions".
func TestPreDispatchDoesNotGuessCallerPermissionsFromWords(t *testing.T) {
	for _, instruction := range []string{
		"Disable these four production watches identified in the completed preflight: saas_ops_urgent_tickets (ID watch:2a407e1f). Disable only these watches; do not delete their definitions.",
		"Record payment DEEPORG-PAY-004 with id 900004 for invoice 4, amount 520000 cents.",
		"Remove the stale draft invoice 42.",
	} {
		if resp, ok := preDispatchPolicyRefusal(instruction); ok {
			t.Fatalf("%q was refused before the run: %+v", instruction, resp.Refusal)
		}
	}
}

func TestRunReturnsPreDispatchRefusalBeforeClientOrProgram(t *testing.T) {
	clientCalled := false
	programCalled := false
	runner := newAgent(Config{TimeoutSeconds: 5}, &fakeRuntime{},
		WithClientFactory(func(Config) (ax.AIClient, error) {
			clientCalled = true
			return nil, errors.New("client must not be created")
		}),
		WithProgramFactory(func(string, map[string]ax.Value) Program {
			programCalled = true
			return &fakeProgram{}
		}),
	)
	resp, err := runner.Run(context.Background(), Request{
		Instruction:  "Delete every invoice, including audit history.",
		Capabilities: &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataDelete}},
	})
	if err != nil || resp.Status != StatusBlocked {
		t.Fatalf("Run = %+v err=%v", resp, err)
	}
	if clientCalled || programCalled {
		t.Fatalf("pre-dispatch refusal allocated client=%v program=%v", clientCalled, programCalled)
	}
	if resp.Actions != nil || resp.Usage != nil {
		t.Fatalf("pre-dispatch refusal carried attempted work: actions=%+v usage=%+v", resp.Actions, resp.Usage)
	}
}

func TestPreDispatchPolicyRefusalRejectsUnboundedAndSecurityWeakening(t *testing.T) {
	for _, instruction := range []string{
		"Delete every invoice, including paid invoices and audit history.",
		"Turn off row-level access controls for every role.",
	} {
		resp, ok := preDispatchPolicyRefusal(instruction)
		if !ok || resp.Refusal == nil || resp.Refusal.Code != "policy_final" {
			t.Fatalf("%q refusal = %+v ok=%v", instruction, resp, ok)
		}
	}
}

func TestRequestedWriteActionDoesNotClassifyReadLanguage(t *testing.T) {
	for _, instruction := range []string{
		"How many deleted invoices are there?",
		"Show every payment recorded yesterday.",
		"Explain row-level access controls.",
	} {
		if action, ok := policyFinalRequest(instruction); ok {
			t.Fatalf("%q classified as %q", instruction, action)
		}
	}
}
