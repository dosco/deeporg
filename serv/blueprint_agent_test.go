package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestBlueprintAgentDraft(t *testing.T) {
	s := blueprintInstallation(t, `CREATE TABLE internal_tickets(id INTEGER PRIMARY KEY, state TEXT);
		INSERT INTO internal_tickets VALUES(1,'waiting'),(2,'resolved');`)
	enabled := true
	s.conf().Agent.Budgets.Enabled = &enabled
	owner := metricMember("owner", "org", "Finance")
	orgTeamDefault(t, s, "Finance", "count internal_tickets where state = waiting")
	m := blueprintBot(t, s, owner)
	pub, err := s.blueprintPublications(owner, "")
	if err != nil || len(pub) != 1 {
		t.Fatal(pub, err)
	}
	m.Name, m.Publication = "ticket-backlog", blueprintPublicationID(pub[0])
	preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil || preview.Value != "1" {
		t.Fatal(preview, err)
	}
	report, err := s.runBlueprint(owner, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
	if err != nil || report.Task == "" {
		t.Fatal(report, err)
	}
	h := &HttpService{}
	h.Store(s)
	checks := func(user, account string) []blueprintChoice {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", routeAgentProfiles+"/blueprints?view=agent", nil)
		h.apiV1AgentProfiles("").ServeHTTP(w, r.WithContext(metricMember(user, account, "Finance")))
		var out struct{ Checks []blueprintChoice }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return out.Checks
	}
	if found := checks("owner", "org"); len(found) != 1 || found[0].ID != report.Task {
		t.Fatal(found)
	}
	if len(checks("peer", "org")) != 0 || len(checks("owner", "other")) != 0 {
		t.Fatal("verified check leaked to another owner")
	}
	reply := func(content string) ax.Value {
		return ax.Object("results", ax.Array(ax.Object("content", content)),
			"model_usage", ax.Object("tokens", ax.Object("promptTokens", 5, "completionTokens", 3)))
	}
	model := &leadModelClient{responses: []ax.Value{
		reply("Status: ready\nName: waiting-ticket-check\nMaximum: 1"),
		reply("Status: needs_clarification\nQuestion: What maximum should this check use?"),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	cmd := blueprintCommand{Action: "draft_blueprint", Task: report.Task, Instruction: "Save this check as waiting-ticket-check with the same target."}
	if _, err := s.draftBlueprint(metricMember("peer", "org", "Finance"), "", cmd); err == nil || len(model.requests) != 0 {
		t.Fatal("unowned report reached the model", err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(cmd))).WithContext(owner)
	h.apiV1AgentProfiles("").ServeHTTP(w, r)
	var proposal blueprintAgentProposal
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &proposal) != nil || proposal.Example == nil ||
		proposal.Example.Value != "1" || proposal.Maximum == nil || *proposal.Maximum != 1 || proposal.Review == "" || !proposal.Passed {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(model.requests) != 1 {
		t.Fatal(len(model.requests))
	}
	for _, private := range []string{"internal_tickets", m.Profile, m.Skill, m.Publication, report.Task} {
		if strings.Contains(model.requests[0], private) {
			t.Fatalf("model received %q", private)
		}
	}
	if lib, err := s.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 0 {
		t.Fatal("proposal already saved", lib, err)
	}
	save := blueprintCommand{Action: "save", Task: report.Task, Name: proposal.Name, Expected: "1", Maximum: proposal.Maximum, Review: proposal.Review}
	changed := save
	changed.Name = "edited-ticket-check"
	if _, err := s.blueprintTransfer(owner, "", changed); err == nil {
		t.Fatal("an edited draft saved without a new review")
	}
	if _, err := s.blueprintTransfer(owner, "", save); err != nil {
		t.Fatal(err)
	}
	if lib, err := s.blueprintLibrary(owner, ""); err != nil || len(lib.Drafts) != 1 || lib.Drafts[0].File.Blueprint.Name != "waiting-ticket-check" {
		t.Fatal(lib, err)
	}
	if question, err := s.draftBlueprint(owner, "", blueprintCommand{Task: report.Task, Instruction: "Change the target a little."}); err != nil ||
		question.Question == "" || question.Review != "" || question.Maximum != nil {
		t.Fatal(question, err)
	}
	runs, err := s.runningBlueprints(owner, "")
	if err != nil || len(runs) != 1 || runs[0].Task != report.Task || runs[0].Checks != 1 ||
		runs[0].DraftCalls != 2 || runs[0].DraftTokens != 16 {
		t.Fatal("private drafting usage", runs, err)
	}
}

func TestBlueprintCountSources(t *testing.T) {
	s := blueprintInstallation(t, `CREATE TABLE internal_tickets(id INTEGER PRIMARY KEY, state TEXT);
		INSERT INTO internal_tickets VALUES(1,'waiting'),(2,'resolved');`)
	owner := metricMember("owner", "org", "Finance")
	fin := orgTeamDefault(t, s, "Finance", "count internal_tickets where state = waiting")
	task := workTask(t, s, owner)
	watch := workWatch(t, s, owner, "", "Private briefing for Finance.")
	routineID := workMetricID("", watch)
	selectWorkMetric(t, s, owner, routineID, fin["id"], "unbound")
	selectWorkMetric(t, s, owner, workMetricID(task, ""), fin["id"], "unbound")

	w := httptest.NewRecorder()
	s.serveBlueprints(owner, "", w, httptest.NewRequest("GET", "/profiles/blueprints?view=agent", nil))
	var choices struct{ Sources []blueprintCountSource }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &choices) != nil || len(choices.Sources) != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	ids := map[string]string{}
	for _, item := range choices.Sources {
		ids[item.Kind] = item.ID
		if item.ID == "" || item.Name == "" {
			t.Fatal(item)
		}
	}
	for _, kind := range []string{"task", "routine", "metric"} {
		source := ids[kind]
		lesson, err := s.blueprintLessonExample(owner, "", "", source)
		if err != nil || lesson.example.Value != "1" || lesson.maximum != -1 || lesson.template != "published-count" {
			t.Fatal(kind, lesson, err)
		}
		if _, err := s.blueprintLessonExample(owner, "", task, source); err == nil {
			t.Fatal("accepted two examples")
		}
		for _, other := range []context.Context{metricMember("peer", "org", "Finance"), metricMember("owner", "other", "Finance"), metricMember("owner", "org"), withAgentCaller(owner)} {
			if _, err := s.blueprintLessonExample(other, "", "", source); err == nil {
				t.Fatal("source reused outside its scope", kind)
			}
		}
	}
	peer, err := s.blueprintCountSources(metricMember("peer", "org", "Finance"), "", "")
	if err != nil || len(peer) != 1 || peer[0].Kind != "metric" || peer[0].ID == ids["metric"] {
		t.Fatal("private work leaked to a teammate", peer, err)
	}
	w = httptest.NewRecorder()
	s.serveBlueprints(owner, "", w, httptest.NewRequest("POST", "/profiles/blueprints", strings.NewReader(mustMarshalString(blueprintCommand{Action: "example", Source: ids["metric"]}))))
	var example blueprintReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &example) != nil || example.Value != "1" || example.Review == "" {
		t.Fatal(w.Code, w.Body.String())
	}

	model := &leadModelClient{responses: []ax.Value{
		ax.Object("results", ax.Array(ax.Object("content", "Status: ready\nName: queue-size\nMaximum: 0"))),
	}}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	draft, err := s.draftBlueprint(owner, "", blueprintCommand{Source: ids["routine"], Instruction: "Call it queue-size and flag anything above zero."})
	if err != nil || len(model.requests) != 1 || draft.Example == nil || draft.Example.Value != "1" || draft.Passed || draft.Review == "" {
		t.Fatal(draft, err)
	}
	save := blueprintCommand{Action: "save", Source: ids["metric"], Expected: "1", Name: draft.Name, Maximum: draft.Maximum, Review: draft.Review}
	if _, err := s.blueprintTransfer(owner, "", save); err == nil {
		t.Fatal("same count accepted review of a different source")
	}
	save.Source = ids["routine"]
	selectWorkMetric(t, s, owner, routineID, "", "active")
	if _, err := s.blueprintTransfer(owner, "", save); err == nil {
		t.Fatal("saved after routine lost its metric")
	}
	selectWorkMetric(t, s, owner, routineID, fin["id"], "unbound")
	if _, err := s.blueprintTransfer(owner, "", save); err == nil {
		t.Fatal("rebinding resurrected a stale lesson")
	}
	save.Action, save.Source, save.Review = "teach", ids["metric"], example.Review
	trial, err := s.blueprintTransfer(owner, "", save)
	if err != nil || trial.Review == "" || trial.Passed {
		t.Fatal(trial, err)
	}
	save.Action, save.Review = "save", trial.Review
	if _, err := s.blueprintTransfer(owner, "", save); err != nil {
		t.Fatal(err)
	}
	lib, err := s.blueprintLibrary(owner, "")
	if err != nil || len(lib.Drafts) != 1 {
		t.Fatal(lib, err)
	}
	file := lib.Drafts[0].File
	if _, err := inspectBlueprintFile([]byte(file.text())); err != nil || file.Template != "published-count" {
		t.Fatal(file, err)
	}
	for _, private := range []string{"internal_tickets", "revenue_check", "Private briefing", workGoal, watch, task, ids["routine"], ids["metric"], fin["id"]} {
		if strings.Contains(model.requests[0], private) || strings.Contains(file.text(), private) {
			t.Fatalf("model or file received %q", private)
		}
	}
	m := blueprintBot(t, s, owner)
	pubs, err := s.blueprintPublications(owner, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	m.Name, m.Release, m.Publication, m.Maximum = file.Blueprint.Name, file.Digest, blueprintPublicationID(pubs[0]), file.Maximum
	preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil || preview.Value != "1" || preview.Passed {
		t.Fatal(preview, err)
	}
}
