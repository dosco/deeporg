package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestRecurringBlueprintDraftFromLeadChat(t *testing.T) {
	testRecurringBlueprintDraftFromLeadChat(t, nil)
}

func testRecurringBlueprintDraftFromLeadChat(t *testing.T, live *gjagent.Config) {
	t.Helper()
	for _, mode := range []struct {
		name   string
		policy bool
	}{{"count_only", false}, {"with_policy", true}} {
		t.Run(mode.name, func(t *testing.T) {
			f, cmd, model := recurringDraftFixture(t)
			s, owner := f.s, f.ship
			if !mode.policy {
				cmd.Instruction = "Turn this verified count into a recurring Blueprint. Check every 15 minutes, open above one and recover after two checks at zero. Send case updates in Inbox."
			}
			request := blueprintAutoRequest(t, f, cmd)
			output := policyReply("Status: ready\nMonitor: " + monitorExample)
			call := `console.log(await draft_recurring_blueprint({timezone:"America/Toronto", latest_check:true}))`
			instruction := cmd.Instruction
			if mode.policy {
				output = recurringReply(monitorExample, policyExample)
				call = `console.log(await draft_recurring_blueprint({timezone:"America/Toronto", action_policy:true}))`
				instruction = request.Instruction
			}
			model.responses = []ax.Value{leadCode(call), output, leadCode(`final("Drafted")`), leadAnswers("Your monitor is ready to review.")}
			if live != nil {
				s.conf().Agent.Provider, s.conf().Agent.Model, s.conf().Agent.APIKeyEnv = live.Provider, live.Model, live.APIKeyEnv
				s.conf().Agent.TimeoutSeconds = live.TimeoutSeconds
				s.agentClientFactory = nil
				instruction = "Prepare a recurring Blueprint draft. " + instruction
			}
			worker := &statelessWorker{}
			lead, err := newGraphJinLeadRunner(s, agentConfigFromService(s.conf()), worker)
			if err != nil {
				t.Fatal(err)
			}
			var thread map[string]any
			if mode.policy {
				thread, err = s.createThread(owner, threadSpec{Title: "Recurring dispatches"})
			} else {
				thread, err = s.profileHomeThread(owner, cmd.Mapping.Profile)
			}
			if err != nil {
				t.Fatal(err)
			}
			req := gjagent.Request{Instruction: instruction + " Use America/Toronto."}
			run, err := s.prepareThreadRunWith(owner, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true, Chat: &chatInput{}})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := s.chatExecutor(owner, run, req, taskWarmStart{}, lead, "", time.Now())(nil)
			if err != nil || resp.BlueprintDraft == nil || resp.BlueprintDraft.Recurring == nil || resp.BlueprintDraft.Binding != "" || len(worker.requests) != 0 {
				t.Fatal(jsonText(resp), err, len(model.requests))
			}
			card := resp.BlueprintDraft.Recurring
			var draft blueprintAgentProposal
			if err := json.Unmarshal(card.Proposal, &draft); err != nil || draft.Recurring == nil || draft.Match == nil || draft.Example == nil ||
				card.CountName == "" || card.BotName == "" || card.SkillName == "" || card.ActionPolicy != mode.policy || (draft.Policy != nil) != mode.policy {
				t.Fatal(jsonText(card), err)
			}
			plan := draft.Recurring
			if plan.Cron != "*/15 * * * *" || plan.Zone != "America/Toronto" || plan.Count.Checks != 2 || draft.Example.Value != "2" || draft.Match.Source != cmd.Source {
				t.Fatal(jsonText(draft))
			}
			if lib, err := s.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 0 {
				t.Fatal("chat saved a recurring draft before review", lib, err)
			}
			rows, err := s.internalStoreRows(owner, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("run_id", run.runID), gql.Eq("role", "assistant")))
			if err != nil || len(rows) != 1 {
				t.Fatal(rows, err)
			}
			if ownerView := jsonText(s.documentMessageRow(owner, rows[0])); !strings.Contains(ownerView, plan.SaveReview) || strings.Contains(ownerView, `"binding"`) {
				t.Fatal("private review did not survive reload")
			}
			for _, view := range []string{jsonText(s.documentMessageRow(f.finance, rows[0])), strings.Join(model.requests, " ")} {
				if strings.Contains(view, plan.SaveReview) || draft.Review != "" && strings.Contains(view, draft.Review) {
					t.Fatal("draft proof leaked outside the owner's card")
				}
			}
			threadID, messageID := stringMapValue(thread, "id"), stringMapValue(rows[0], "id")
			h := &HttpService{}
			h.Store(s)
			endpoint := routeAgentProfiles + "/blueprints?" + url.Values{
				"view": {"chat_setup"}, "thread": {threadID}, "message": {messageID},
			}.Encode()
			handler := h.apiV1AgentProfiles("")
			callSetup := func(ctx context.Context, action blueprintChatSetupCommand, status int) blueprintChatSetupView {
				t.Helper()
				var out blueprintChatSetupView
				body := ""
				if action.Action != "" {
					body = jsonText(action)
				}
				rec := shareRequest(handler, ctx, endpoint, body)
				if rec.Code != status || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
					t.Fatal(action, rec.Code, rec.Body.String())
				}
				return out
			}
			get := blueprintChatSetupCommand{}
			initial := callSetup(owner, get, 200)
			if initial.Draft == nil || initial.Blueprint || initial.Task != "" || initial.Preview != nil || initial.Schedule {
				t.Fatal("initial state", jsonText(initial))
			}
			other := callSetup(f.finance, get, http.StatusForbidden)
			if other.Draft != nil {
				t.Fatal("setup leaked to another member")
			}

			// Save only the Blueprint, as if the connection dropped between steps.
			if _, err := s.blueprintTransfer(owner, "", blueprintCommand{Action: "save", Source: draft.Match.Source,
				Name: plan.Mapping.Name, Maximum: &plan.Mapping.Maximum, Expected: draft.Example.Value, Review: plan.SaveReview}); err != nil {
				t.Fatal(err)
			}
			if v := callSetup(owner, get, 200); !v.Blueprint || v.Task != "" || v.Policy || v.Schedule || v.Running || v.Preview != nil {
				t.Fatal("partial save", jsonText(v))
			}
			f.change(t, "dispatches", 7002, gql.Values{"status": "shipped"})
			save := blueprintChatSetupCommand{Action: "save", Expected: draft.Example.Value}
			if changed := callSetup(owner, save, 200); changed.Notice == "" || changed.Task != "" || changed.Policy || changed.Schedule {
				t.Fatal("changed count was not sent back for review", jsonText(changed))
			}
			save.Expected = "1"
			saved := callSetup(owner, save, 200)
			if saved.Task == "" || !saved.Schedule || saved.Policy != mode.policy || saved.Running || saved.Preview == nil ||
				saved.Preview.Review == "" || saved.Preview.Reading.Count != "1" || (saved.Preview.Policy != nil) != mode.policy {
				t.Fatal("saved setup", jsonText(saved))
			}
			reopened := callSetup(owner, get, 200)
			if reopened.Task != saved.Task || !reopened.Blueprint || !reopened.Schedule || reopened.Policy != mode.policy || reopened.Running || reopened.Preview != nil {
				t.Fatal("reopened setup", jsonText(reopened))
			}
			callSetup(owner, blueprintChatSetupCommand{Action: "start"}, http.StatusConflict)
			f.change(t, "dispatches", 7002, gql.Values{"status": "queued"})
			callSetup(owner, blueprintChatSetupCommand{Action: "start", Review: saved.Preview.Review}, http.StatusConflict)
			reviewed := callSetup(owner, blueprintChatSetupCommand{Action: "preview"}, 200)
			if reviewed.Preview == nil || reviewed.Preview.Reading.Count != "2" {
				t.Fatal("fresh review", jsonText(reviewed))
			}
			start := blueprintChatSetupCommand{Action: "start", Review: reviewed.Preview.Review}
			if mode.policy {
				setup, _, err := s.chatBlueprintSetup(owner, "", threadID, messageID)
				if err != nil || setup.grant.ID == "" {
					t.Fatal("saved grant", err)
				}
				member, _ := s.countActionMember(owner)
				applyPermission(t, s, owner, permissionMemberActor(member), permissionCommand{Action: "revoke", ID: setup.grant.ID, Revision: 1})
				callSetup(owner, start, http.StatusConflict)
				if v := callSetup(owner, get, 200); !v.Policy || v.Blocked == "" || v.Running || v.Preview != nil {
					t.Fatal("revoked policy", jsonText(v))
				}
			} else {
				if started := callSetup(owner, start, 200); !started.Running {
					t.Fatal("start", jsonText(started))
				}
				if resumed := callSetup(owner, get, 200); !resumed.Running || resumed.Preview != nil {
					t.Fatal("started monitor did not survive reload", jsonText(resumed))
				}
			}
		})
	}
}

func TestRecurringBlueprintResumesAfterInboxApproval(t *testing.T) {
	t.Run("new_skill", func(t *testing.T) {
		testRecurringBlueprintResumesAfterInboxApproval(t, false)
	})
	t.Run("skill_revision", func(t *testing.T) {
		testRecurringBlueprintResumesAfterInboxApproval(t, true)
	})
}

func testRecurringBlueprintResumesAfterInboxApproval(t *testing.T, revise bool) {
	t.Helper()
	f := newSharedSkillFixture(t)
	if revise {
		f.improve(t, repairInstructions)
	}
	s := f.s
	thread, err := s.createThread(f.ship, threadSpec{Title: "Count task setup"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := stringMapValue(thread, "id")
	binding := s.recurringBlueprintChatBinding(f.ship, "", threadID, true)
	draft, err := s.recurringBlueprintChatCard(f.ship, "", f.draft, binding, true)
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := artifactUserID(f.ship)
	row, err := s.appendMessage(f.ship, messageSpec{
		ThreadID: threadID, Role: "assistant", Status: "answered", OwnerID: owner, AccountID: workAccountID(f.ship),
		ResponseJSON: jsonText(gjagent.Response{BlueprintDraft: draft.Draft}),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &HttpService{}
	h.Store(s)
	path := routeAgentProfiles + "/blueprints?" + url.Values{
		"view": {"chat_setup"}, "thread": {threadID}, "message": {stringMapValue(row, "id")},
	}.Encode()
	call := func(body string) blueprintChatSetupView {
		t.Helper()
		var out blueprintChatSetupView
		res := shareRequest(h.apiV1AgentProfiles(""), f.ship, path, body)
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil {
			t.Fatal(res.Code, res.Body.String())
		}
		return out
	}
	if call("").Skill != "review" || call(`{"action":"request_skill"}`).Skill != "pending" || call("").Skill != "pending" {
		t.Fatal("missing pending approval")
	}
	q, err := s.loadReview(f.ship, blueprintSkillRequestID(f.ship, "", f.draft.Skill, f.draft.Review))
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	if v := jsonText(s.blueprintSkillReviewView(f.owner, *q, time.Now())); strings.Contains(v, threadID) || strings.Contains(v, "chat_seq") {
		t.Fatal("reviewer saw private origin", v)
	}
	if _, err := s.reviewDecision(f.owner, "", reviewCommand{ID: q.ID, Version: q.Version, Action: "approve_publish_skill"}); err != nil {
		t.Fatal(err)
	}
	q, err = s.loadReview(f.ship, q.ID)
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	v := s.blueprintSkillReviewView(f.ship, *q, time.Now())
	detail := mapFromAny(v["detail"])
	if stringMapValue(detail, "chat_thread") != threadID || int64MapValue(detail, "chat_seq") != int64MapValue(row, "seq") {
		t.Fatal("Inbox did not link to the original message", v)
	}
	messages, err := s.internalStoreRows(f.ship, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("id", stringMapValue(row, "id"))))
	if err != nil || len(messages) != 1 {
		t.Fatal(messages, err)
	}
	if original := jsonText(s.documentMessageRow(f.ship, messages[0])); strings.Contains(original, "previous") || !strings.Contains(original, "blueprint_draft") {
		t.Fatal("old instructions leaked or continuation disappeared", original)
	}
	resumed := call("")
	if resumed.Skill != "approved" || resumed.Draft == nil || strings.Contains(string(resumed.Draft.Proposal), "previous") || resumed.Blueprint || resumed.Preview != nil {
		t.Fatal("unexpected continuation", jsonText(resumed))
	}
	before, _, err := s.chatBlueprintSetup(f.ship, "", threadID, stringMapValue(row, "id"))
	if err != nil {
		t.Fatal(err)
	}
	saved := call(`{"action":"save","expected":"2"}`)
	if !saved.Blueprint || saved.Task == "" || !saved.Schedule || !saved.Policy || saved.Running || saved.Preview == nil {
		t.Fatal("setup could not finish", jsonText(saved))
	}
	after, _, err := s.chatBlueprintSetup(f.ship, "", threadID, stringMapValue(row, "id"))
	if err != nil || after.view.Preview != nil || !after.ready() || before.proposal.Policy.Request != after.proposal.Policy.Request || before.proposal.Policy.Expires != after.proposal.Policy.Expires {
		t.Fatal("approval did not resume with the same saved inputs", err, jsonText(after.view))
	}
	fresh := call(`{"action":"preview"}`)
	if fresh.Preview == nil || fresh.Preview.Review == "" || !call(jsonText(blueprintChatSetupCommand{Action: "start", Review: fresh.Preview.Review})).Running {
		t.Fatal("approved setup did not start after a fresh review")
	}
}
