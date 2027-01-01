package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestBlueprintDraftFromLeadChat(t *testing.T) {
	s := blueprintInstallation(t, `CREATE TABLE internal_tickets(id INTEGER PRIMARY KEY, state TEXT);
		INSERT INTO internal_tickets VALUES(1,'waiting'),(2,'resolved');`)
	owner := metricMember("owner", "org", "Finance")
	orgTeamDefault(t, s, "Finance", "count internal_tickets where state = waiting")
	mapping := blueprintBot(t, s, owner)
	pubs, err := s.blueprintPublications(owner, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	mapping.Name, mapping.Publication = "ticket-backlog", blueprintPublicationID(pubs[0])
	preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: mapping})
	if err != nil {
		t.Fatal(err)
	}
	check, err := s.runBlueprint(owner, "", blueprintCommand{Action: "activate", Mapping: mapping, Review: preview.Review})
	if err != nil || check.Task == "" || check.Thread == "" {
		t.Fatal(check, err)
	}
	model := &leadModelClient{responses: []ax.Value{
		leadCode(`console.log(await draft_blueprint_from_check())`),
		ax.Object("results", ax.Array(ax.Object("content", "Status: ready\nName: waiting-ticket-check\nMaximum: 0"))),
		leadCode(`final("Prepared the review")`),
		leadAnswers("Review the proposed Blueprint."),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	worker := &statelessWorker{}
	lead, err := newGraphJinLeadRunner(s, agentConfigFromService(s.conf()), worker)
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "Turn the latest verified count into a Blueprint called waiting-ticket-check and flag anything above zero."}
	run, err := s.prepareThreadRunWith(owner, check.Thread, &req, threadRunOptions{Interactive: true, Chat: &chatInput{}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.chatExecutor(owner, run, req, taskWarmStart{}, lead, "", time.Now())(nil)
	card := resp.BlueprintDraft
	if err != nil || card == nil || card.Task != check.Task || card.Name != "waiting-ticket-check" || card.Maximum != 0 ||
		card.Example.Value != "1" || card.Passed || card.Review == "" || card.Binding != "" || len(worker.requests) != 0 {
		t.Fatalf("chat returned %s, error %v, worker calls %d", jsonText(resp), err, len(worker.requests))
	}
	if lib, err := s.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 0 {
		t.Fatal("chat saved the draft before confirmation", lib, err)
	}
	rows, err := s.internalStoreRows(owner, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("run_id", run.runID), gql.Eq("role", "assistant")))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	var stored struct{ Response gjagent.Response }
	if err := json.Unmarshal([]byte(jsonText(s.documentMessageRow(owner, rows[0]))), &stored); err != nil || stored.Response.BlueprintDraft == nil || *stored.Response.BlueprintDraft != *card {
		t.Fatal("draft did not survive a reload", stored, err)
	}
	for _, other := range []context.Context{metricMember("peer", "org", "Finance"), metricMember("owner", "other", "Finance"), withAgentCaller(owner)} {
		if strings.Contains(jsonText(s.documentMessageRow(other, rows[0])), "blueprint_draft") {
			t.Fatal("private draft was disclosed to another viewer")
		}
	}
	if events, err := s.runEventsAfter(owner, run.runID, 0); err != nil || strings.Contains(jsonText(events), card.Review) {
		t.Fatal("private draft was available in generic replay", err)
	}
	for _, request := range model.requests {
		if strings.Contains(request, card.Review) || strings.Contains(request, check.Task) {
			t.Fatal("a model received the review token or task reference")
		}
	}
	maximum := card.Maximum
	save := blueprintCommand{Action: "save", Task: card.Task, Name: card.Name, Maximum: &maximum, Expected: card.Example.Value, Review: card.Review}
	h := &HttpService{}
	h.Store(s)
	postSave := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(save))).WithContext(owner)
		h.apiV1AgentProfiles("").ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	postSave(200)
	postSave(200) // A lost save response can be retried safely.
	if lib, err := s.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 1 || lib.Drafts[0].File.Blueprint.Name != card.Name {
		t.Fatal("reviewed chat draft was not saved", lib, err)
	}
	db, _, _, _ := s.artifactDB()
	if _, err := db.ExecContext(t.Context(), "UPDATE internal_tickets SET state = 'waiting' WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	postSave(409)
}
