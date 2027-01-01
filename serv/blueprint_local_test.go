package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

func blueprintBot(t *testing.T, s *graphjinService, ctx context.Context) blueprintMapping {
	t.Helper()
	cp := newArtifactControlPlane(s)
	skill, err := cp.upsertSkill(ctx, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Check records " + workAccountID(ctx), "description": "How we count open work.", "content": "Count only open items. Never include the cutoff."}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	skillID := stringMapValue(skill, "id")
	bot, err := cp.upsertAgentProfile(ctx, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"name": "Clerk " + workAccountID(ctx), "instructions": "Review this report.", "skill_ids": []string{skillID}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return blueprintMapping{Profile: stringMapValue(bot, "id"), Skill: skillID, Maximum: 1}
}

func TestBlueprintLocal(t *testing.T) {
	runner := &scriptedAgentRunner{}
	withScriptedAgentRunner(t, runner)
	s, _, _ := newMetricFixture(t, func(c *Config) {
		workMetricConfig(c)
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
	}, `CREATE TABLE invoices(id INTEGER PRIMARY KEY, due DATE, status TEXT);`)
	owner := metricMember("reader", "org", "Finance")
	for i, day := range []string{"2026-03-01", "2026-03-02", "2026-03-03", "2026-02-01"} {
		status := "open"
		if i == 3 {
			status = "paid"
		}
		res, err := gql.From("invoices").Insert(gql.Values{"id": i + 1, "due": day, "status": status}).Returning("id").Run(owner, s.gj())
		if err != nil || len(res.Errors) != 0 {
			t.Fatal(res, err)
		}
	}
	published := orgTeamDefault(t, s, "Finance", "count invoices where status = open")
	m := blueprintBot(t, s, owner)
	m.Name, m.Date, m.Before = "overdue-invoices", "due", "2026-03-02"
	b, _ := blueprintByName(m.Name)
	options, err := s.blueprintOptions(owner, "", b)
	if err != nil {
		t.Fatal(err)
	}
	choices := options["metrics"].([]blueprintChoice)
	if len(choices) != 1 {
		pubs, _ := s.eligibleWorkMetrics(owner, "")
		t.Fatalf("choices: %+v pubs %v", options, pubs)
	}
	m.Publication = choices[0].ID
	preview := func(m blueprintMapping) blueprintReport {
		t.Helper()
		r, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		return r
	}
	first := preview(m)
	if first.Value != "1" || !first.Passed || first.Review == "" {
		t.Fatal(first)
	}
	next := m
	next.Before = "2026-03-03"
	if second := preview(next); second.Value != "2" || second.Passed {
		t.Fatal(second)
	}
	if _, err := s.runBlueprint(owner, "", blueprintCommand{Action: "activate", Mapping: next, Review: first.Review}); err == nil {
		t.Fatal("changed mapping accepted")
	}
	if row, _ := s.threadStoreRow(owner, profileHomeThreadID("reader", m.Profile)); row != nil {
		t.Fatal("preview wrote to chat")
	}
	cmd := blueprintCommand{Action: "activate", Mapping: m, Review: first.Review}
	thread, err := s.profileHomeThread(owner, m.Profile)
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	if err := s.claimThreadRun(owner, id, "busy"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.runBlueprint(owner, "", cmd); err != errThreadBusy {
		t.Fatal("expected busy", err)
	}
	opts, err := s.blueprintOptions(owner, "", b)
	if err != nil || len(opts["assignments"].([]blueprintChoice)) != 0 {
		t.Fatal("partial assignment", err)
	}
	if err := s.releaseThreadRun(owner, id, "busy"); err != nil {
		t.Fatal(err)
	}
	saved, err := s.runBlueprint(owner, "", cmd)
	if err != nil || saved.Task == "" || saved.Thread == "" {
		t.Fatal(saved, err)
	}
	again, err := s.runBlueprint(owner, "", cmd)
	if err != nil || saved.Task != again.Task || !again.Existing {
		t.Fatal(again, err)
	}
	msgs, err := s.internalStoreRows(owner, s.storeQuery("messages", "content response_json").Where(gql.Eq("thread_id", saved.Thread)))
	if err != nil || len(msgs) != 1 || msgs[0]["content"] != saved.Summary {
		t.Fatal(msgs, err)
	}
	var message struct {
		Check string `json:"blueprint_check"`
	}
	if err := json.Unmarshal([]byte(jsonMapString(msgs[0], "response_json")), &message); err != nil || message.Check != saved.Task {
		t.Fatal("chat report did not reference the verified assignment", message, err)
	}
	options, err = s.blueprintOptions(owner, "", b)
	if err != nil || len(options["assignments"].([]blueprintChoice)) != 1 {
		t.Fatal(options, err)
	}
	run := blueprintCommand{Action: "run", Task: saved.Task}
	for _, other := range []context.Context{metricMember("reader", "other", "Finance"), metricMember("peer", "org", "Finance"), metricMember("reader", "org"), withAgentCaller(owner)} {
		if _, err := s.runBlueprint(other, "", run); err == nil {
			t.Fatal("unauthorized replay")
		}
	}
	m.Name, m.Before, m.Date = "ticket-backlog", "", ""
	if all := preview(m); all.Value != "3" {
		t.Fatal(all)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(run))).WithContext(owner)
	h := &HttpService{}
	h.Store(s)
	h.apiV1AgentProfiles("").ServeHTTP(w, req)
	var r blueprintReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Value != "1" {
		t.Fatal(w.Code, w.Body.String())
	}
	if runner.ctx != nil {
		t.Fatal("a deterministic report called the agent")
	}
	for path, field := range map[string]string{"/extensions": "blueprints", "/blueprints?name=overdue-invoices": "assignments"} {
		w := httptest.NewRecorder()
		h.apiV1AgentProfiles("").ServeHTTP(w, httptest.NewRequest("GET", routeAgentProfiles+path, nil).WithContext(owner))
		var result map[string]json.RawMessage
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !strings.HasPrefix(string(result[field]), "[{") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	publicationStep(t, s, orgPublisher(t, s, "Finance"), "Finance", "unpublish", published["id"], published["version"])
	if _, err := s.runBlueprint(owner, "", run); err == nil {
		t.Fatal("unpublished metric ran")
	}
}

// Use the same question and owner login in both accounts. The definitions
// intentionally count different sets of tickets.
func TestBlueprintLocalAccounts(t *testing.T) {
	s, _, _ := newMetricFixture(t, workMetricConfig, `CREATE TABLE tickets(id INTEGER PRIMARY KEY, status TEXT);
    INSERT INTO tickets VALUES(1,'new'),(2,'new'),(3,'waiting');`)
	publish := func(account, status, version string) {
		t.Helper()
		for _, suffix := range []string{"1", "2"} {
			contributor := metricMember(status+suffix, account, "Finance")
			metric, _, err := s.learnMetric(contributor, "", "How many open tickets?", "count tickets where status = "+status)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.metricCommand(contributor, "", metricCommand{Action: "share", Team: "Finance", ID: metric.ID}); err != nil {
				t.Fatal(err)
			}
		}
		editor := metricMember("editor", account, "Finance", "Accountants")
		items, err := s.metricSuggestions(editor, "", metricBook{}, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if strings.Contains(item.Calculation, status) {
				publishTestMetric(t, s, editor, item, version)
				return
			}
		}
		t.Fatalf("missing suggestion for %s: %+v", account, items)
	}
	var previous blueprintReport
	for _, test := range []struct{ account, status, count string }{{"east", "new", "2"}, {"west", "waiting", "1"}} {
		publish(test.account, test.status, "")
		ctx := metricMember("reader", test.account, "Finance")
		m := blueprintBot(t, s, ctx)
		m.Name = "ticket-backlog"
		pubs, err := s.blueprintPublications(ctx, "")
		if err != nil || len(pubs) != 1 {
			t.Fatal(pubs, err)
		}
		m.Publication = blueprintPublicationID(pubs[0])
		preview, err := s.runBlueprint(ctx, "", blueprintCommand{Action: "preview", Mapping: m})
		if err != nil || preview.Value != test.count {
			t.Fatal(preview, err)
		}
		saved, err := s.runBlueprint(ctx, "", blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review})
		if err != nil || saved.Task == previous.Task || saved.Thread == previous.Thread {
			t.Fatal(saved, err)
		}
		if previous.Task != "" {
			if _, err := s.runBlueprint(ctx, "", blueprintCommand{Action: "run", Task: previous.Task}); err == nil {
				t.Fatal("cross-account access")
			}
		} else {
			skill, err := s.internalArtifactStoreRow(ctx, m.Skill)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := newArtifactControlPlane(s).upsertSkill(ctx, core.ManagedMutationRoot{Operation: "update", Input: map[string]any{"content": "Review escalations separately."}}, skill); err != nil {
				t.Fatal(err)
			}
			if _, err := s.runBlueprint(ctx, "", blueprintCommand{Action: "run", Task: saved.Task}); err == nil {
				t.Fatal("changed skill ran")
			}
		}
		previous = saved
	}
	west := metricMember("reader", "west", "Finance")
	pubs, err := s.metricPublications(west, "", s.metricTeams(west), "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	publish("west", "new", pubs[0].version)
	if _, err := s.runBlueprint(west, "", blueprintCommand{Action: "run", Task: previous.Task}); err == nil {
		t.Fatal("changed formula ran")
	}
}

func TestBlueprintMembership(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		workMetricConfig(c)
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Memory.MetricTeams = []string{"Finance", "Sales"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	})
	orgTeamDefault(t, s, "Finance", "count subscriptions where status = active")
	owner := scopedMetricMember(t, s, "reader", "org", "Finance")
	member := owner.Value(workspaceContextKey{}).(workspaceMembership)
	principal, _, err := s.workspaceMemberships(owner)
	if err != nil || principal.id == 0 {
		t.Fatal(err)
	}
	m := blueprintBot(t, s, owner)
	m.Name = "ticket-backlog"
	pubs, err := s.blueprintPublications(owner, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	m.Publication = blueprintPublicationID(pubs[0])
	preview, err := s.runBlueprint(owner, "", blueprintCommand{Action: "preview", Mapping: m})
	if err != nil {
		t.Fatal(err)
	}
	cmd := blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review}
	saved, err := s.runBlueprint(owner, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.workspaceDirectory.setMember(t.Context(), member.ID, principal.id, "", 0); !ok || err != nil {
		t.Fatal(err)
	}
	run := blueprintCommand{Action: "run", Task: saved.Task}
	if _, err := s.runBlueprint(owner, "", run); err == nil {
		t.Fatal("removed owner ran check")
	}
	returned := scopedMetricMember(t, s, "reader", "org", "Finance")
	if id, _ := artifactUserID(returned); id == member.owner() {
		t.Fatal("expected a new membership")
	}
	for _, c := range []blueprintCommand{cmd, run} {
		if _, err := s.runBlueprint(returned, "", c); err == nil {
			t.Fatal("old assignment survived reenrollment")
		}
	}
}
