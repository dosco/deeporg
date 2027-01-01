package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	jwt "github.com/golang-jwt/jwt/v5"
)

func failoverBotText(i int) string {
	return []string{"Check all dispatch holds.", "Inspect every returned carton."}[i-2]
}

// Run each member's primary bot through the normal journal. The test only
// controls when the process stops, never the draft or commit result.
func startInterruptedBotEdits(t *testing.T, s *graphjinService, in collaborationCrashInput, verify func() int) {
	t.Helper()
	paused := make(chan int, 2)
	failed := make(chan error, 2)
	ids := map[int]string{}
	for _, i := range []int{2, 3} {
		login := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": fmt.Sprintf("editor%d", i)})
		actor := (&shareFixture{svc: s}).scoped(t, context.WithValue(login, workspaceRequestedKey{}, in.Account))
		v, err := s.loadDocument(actor, "", in.Ref)
		if err != nil || !v.Access.Limited || len(v.Document.Blocks) != 1 {
			t.Fatal("bot section", i, err)
		}
		thread, err := s.createThread(actor, threadSpec{Title: "Shift handoff"})
		if err != nil {
			t.Fatal(err)
		}
		p := &documentChatRequest{Grant: v.Access.Grant, DocumentSelection: gjagent.DocumentSelection{DocumentRef: in.Ref, Block: v.Document.Blocks[0].ID, Start: 0, End: len("Pending"), Edit: true}}
		req := gjagent.Request{Instruction: fmt.Sprintf("Replace the highlighted text with %q exactly and save the edit.", failoverBotText(i)), Capabilities: s.agentCapabilityProfile(actor)}
		run, err := s.prepareThreadRunWith(actor, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true, Document: p, Chat: &chatInput{}})
		if err != nil {
			t.Fatal("prepare", err)
		}
		ids[i] = run.runID
		lead, err := s.agentRunnerBeforeBudget(agentConfigFromService(s.conf()))
		if err != nil {
			t.Fatal(err)
		}
		boundary := "document_draft"
		if i == 3 {
			boundary = documentCheckpoint
		}
		runner := runnerFunc(func(ctx context.Context, q gjagent.Request) (gjagent.Response, error) {
			lane := ctx.Value(chatLaneKey{}).(*chatLane)
			ctx = gjagent.WithStepJournal(ctx, func(c context.Context, name string, input any, effect bool, call func(context.Context) (json.RawMessage, error)) (json.RawMessage, error) {
				b, err := lane.step(c, name, input, effect, call)
				if name == boundary && err == nil {
					if name == "document_draft" {
						var d documentDraft
						if json.Unmarshal(b, &d) != nil || !d.Checked || d.Failure != "" || len(d.Document.Blocks) != 1 || d.Document.Blocks[0].Text != failoverBotText(i) {
							return nil, fmt.Errorf("missing or invalid scoped Luna draft")
						}
					}
					paused <- i
					<-c.Done()
					return nil, c.Err()
				}
				return b, err
			})
			return lead.Run(ctx, q)
		})
		go func() {
			resp, e := s.chatExecutor(actor, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
			failed <- fmt.Errorf("editor %d finished before %s: %s %v", i, boundary, resp.Status, e)
		}()
	}
	fmt.Println("editing")
	for range 2 {
		select {
		case <-paused:
		case err := <-failed:
			t.Fatal(err)
		case <-time.After(2 * time.Minute):
			t.Fatal("no bot checkpoint")
		}
	}
	if verify() < 2 {
		t.Fatal("expected live Luna clients for both edits")
	}
	for _, i := range []int{2, 3} {
		fmt.Println("held bot", i, ids[i])
	}
}

func verifyRecoveredBots(t *testing.T, ctx context.Context, s *graphjinService, tabs []collaborationTab, runs, leases map[int]string) {
	t.Helper()
	for i, id := range runs {
		for {
			row, err := s.runStoreRow(ctx, id)
			if err != nil || row == nil {
				t.Fatal("read run", i, err)
			}
			switch status := stringMapValue(row, "status"); status {
			case runStatusDone:
				if token := stringMapValue(row, "replica"); token == "" || token == leases[i] {
					t.Fatal("missing takeover", i)
				}
				member := tabs[i].member
				if row["owner_id"] != member || row["account_id"] != workAccountID(ctx) {
					t.Fatal("run owner changed", i)
				}
				replies, err := s.internalStoreRows(ctx, s.storeQuery("messages", "speaker_id run_id").
					Where(workOwnerScope(ctx, member), gql.Eq("thread_id", stringMapValue(row, "thread_id")), gql.Eq("role", "assistant")))
				if err != nil || len(replies) != 1 || replies[0]["speaker_id"] != primaryBotID(workAccountID(ctx), member) || replies[0]["run_id"] != id {
					t.Fatal("expected one reply from the original primary bot", i, len(replies), err)
				}
			case runStatusRunning:
				select {
				case <-time.After(250 * time.Millisecond):
					continue
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			default:
				t.Fatal("recovery", i, status, stringMapValue(row, "error"))
			}
			break
		}
	}
}
