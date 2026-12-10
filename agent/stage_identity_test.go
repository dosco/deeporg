package agent

import (
	"context"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

// recordingTurnClient is a recordingClient that also takes Ax's turn records,
// as a step-driven trainer's mailbox does.
type recordingTurnClient struct {
	recordingClient
	records   []map[string]ax.Value
	contracts map[string]any
}

func (c *recordingTurnClient) RecordTurn(record map[string]ax.Value) error {
	c.records = append(c.records, record)
	return nil
}

func (c *recordingTurnClient) ReplyContracts(contracts map[string]any) { c.contracts = contracts }

// Ax names the stage of every call it makes for an agent, and the name has to
// agree with the role sentence GraphJin used to read it from. Where they agree,
// the identity can replace the prompt matching; where a call carries no
// identity, the markers are still the answer.
func TestAxStageIdentityAgreesWithThePrompt(t *testing.T) {
	rec := &recordingTurnClient{recordingClient: recordingClient{responses: []string{
		`{"javascriptCode":"await final('Inspect the catalog and answer from evidence.', {})"}`,
		`{"javascriptCode":"const audit = await query_catalog({id:'help:discovery'}); console.log(audit);"}`,
		`{"javascriptCode":"await final('Answered from the inspected catalog.', {ok:true})"}`,
	}}}
	runner := newAgent(
		Config{Provider: "openai", APIKeyEnv: "GRAPHJIN_UNUSED", TimeoutSeconds: 50, MaxSteps: 4},
		&fakeRuntime{},
		WithClientFactory(func(Config) (ax.AIClient, error) { return rec, nil }),
		WithNow(func() time.Time { return time.Date(2031, 5, 17, 9, 0, 0, 0, time.UTC) }),
	)
	_, _ = runner.Run(context.Background(), Request{
		Instruction: "list the accounts and summarise them", Capabilities: profileWithRoleAndRoots("user"),
	})
	if len(rec.calls) == 0 {
		t.Fatal("no Chat calls captured")
	}
	identified := 0
	for index, call := range rec.calls {
		identity := StageIdentity(call.options)
		marker := StageOfChatRequest(call.values)
		if identity == nil {
			t.Logf("call %d carries no identity; markers say %s", index, marker)
			continue
		}
		identified++
		if identity["stage"] != marker {
			t.Fatalf("call %d: Ax says %v, the prompt says %s", index, identity["stage"], marker)
		}
		if StageOf(call.values, call.options) != marker {
			t.Fatalf("call %d: StageOf disagrees", index)
		}
	}
	if identified == 0 {
		t.Fatal("Ax attached no stage identity to any call")
	}
	// Every identified call has a turn record, and the run reported the
	// executor's reply contract.
	// The capture client fails every call past its cap, and a failed call has
	// no record.
	want := identified
	if failed := len(rec.calls) - 6; failed > 0 {
		want -= failed
	}
	if len(rec.records) != want {
		t.Fatalf("%d answered identified calls but %d turn records", want, len(rec.records))
	}
	if contract, _ := rec.contracts[StageExecutor].(map[string]any); contract["codeFieldName"] != "javascriptCode" {
		t.Fatalf("executor reply contract = %+v", rec.contracts)
	}
}
