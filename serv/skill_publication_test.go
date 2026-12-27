package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	jwt "github.com/golang-jwt/jwt/v5"
	"go.opentelemetry.io/otel"
	"go.uber.org/zap/zaptest"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestWorkspaceSkillPublication(t *testing.T) {
	_, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {
		c.Core.Mode = modeAgentic
		c.Core.SubsPollDuration = 100 * time.Millisecond
		c.Core.Identity.RoleClaims = []string{"role"}
		c.Core.Identity.AdminRoles = []string{"admin"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: accountsTestSecret}}
		c.Agent.Enabled, c.Agent.Lead.Enabled = true, true
		c.Core.Threads = core.ThreadsConfig{Enabled: true, MaxPerOwner: 20}
		c.Memory.Enabled = true
	})
	s.zlog = zaptest.NewLogger(t)
	s.log = s.zlog.Sugar()
	s.tracer = otel.Tracer("skill-publication-test")
	runtimeCore := cloneCoreConfig(s.conf().Core)
	s.setRuntimeCore(&runtimeCore)
	if err := s.initWorkspaceDirectory(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	s.injectInternalStoreRole()
	if err := s.initSystemNanoDBBeforeCore(); err != nil {
		t.Fatal(err)
	}
	gj, err := core.NewGraphJin(s.runtimeCore(), s.dbs()["app"], s.buildCoreOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gj.Close() })
	s.setGJ(gj)
	if err := s.refreshSystemNanoDB(); err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	ctx := context.Background()
	claims := func(subject string) jwt.MapClaims {
		c := jwt.MapClaims{"sub": subject}
		if subject == "installer" {
			c["role"] = "admin"
		}
		return c
	}
	register := func(subject string) (context.Context, workspacePrincipal) {
		c := externalWorkspaceContext(t, s, claims(subject))
		p, _, err := s.workspaceMemberships(c)
		if err != nil || p.id == 0 {
			t.Fatalf("register %s: %+v %v", subject, p, err)
		}
		return c, p
	}
	adminCtx, admin := register("account-admin")
	memberCtx, member := register("member")
	labeledCtx, labeled := register("labeled-member")
	otherCtx, other := register("other-account-member")
	installerCtx, installer := register("installer")
	account, err := d.create(ctx, admin, "Operations")
	if err != nil {
		t.Fatal(err)
	}
	otherAccount, err := d.create(ctx, other, "Finance")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []workspacePrincipal{member, labeled, installer} {
		if ok, err := d.setMember(ctx, account, p.id, "member", 0); !ok || err != nil {
			t.Fatalf("add member: %v %v", ok, err)
		}
	}
	if ok, err := d.setMember(ctx, otherAccount, labeled.id, "member", 0); !ok || err != nil {
		t.Fatalf("add Finance membership for labeled member: %v %v", ok, err)
	}
	grantIn := func(p workspacePrincipal, accountID int64) workspaceMembership {
		t.Helper()
		memberships, err := d.memberships(ctx, p)
		index := slices.IndexFunc(memberships, func(m workspaceMembership) bool { return m.ID == accountID })
		if err != nil || index < 0 {
			t.Fatalf("memberships: %+v %v", memberships, err)
		}
		return memberships[index]
	}
	grant := func(p workspacePrincipal) workspaceMembership {
		t.Helper()
		if p.id == other.id {
			return grantIn(p, otherAccount)
		}
		return grantIn(p, account)
	}
	policy, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	policy.LabelRoles = []string{"user"}
	label := workspaceAccessLabel{ID: "ops", Name: "Ops", Role: "user"}
	policy.Labels = []workspaceAccessLabel{label}
	policy.Assignments[grant(labeled).owner()] = label.ID
	policy, err = d.savePolicy(ctx, account, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	financePolicy, err := d.currentPolicy(ctx, otherAccount)
	if err != nil {
		t.Fatal(err)
	}
	financePolicy.LabelRoles = []string{"user"}
	financePolicy.Labels = []workspaceAccessLabel{label}
	financeGrant := grantIn(labeled, otherAccount)
	financePolicy.Assignments[financeGrant.owner()] = label.ID
	financePolicy, err = d.savePolicy(ctx, otherAccount, 0, financePolicy)
	if err != nil {
		t.Fatal(err)
	}
	memberScope := s.workspaceContext(memberCtx, member, grant(member))
	adminScope := s.workspaceContext(adminCtx, admin, grant(admin))
	labeledScope := s.workspaceContext(labeledCtx, labeled, grant(labeled))
	otherScope := s.workspaceContext(otherCtx, other, grant(other))

	h := &HttpService{}
	h.Store(s)
	mux := http.NewServeMux()
	if err := h.Attach(mux); err != nil {
		t.Fatal(err)
	}
	post := func(subject, accountID, endpoint, method string, payload any, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(payload)
		requestCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		req := httptest.NewRequest(method, routeAccounts+"/"+accountID+"/"+endpoint, strings.NewReader(string(body))).WithContext(requestCtx)
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims(subject)).SignedString([]byte(accountsTestSecret))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s %s: status %d, want %d: %s", method, subject, endpoint, w.Code, want, w.Body)
		}
		return w
	}
	call := func(subject, accountID, method string, change skillPublicationChange, want int) *httptest.ResponseRecorder {
		t.Helper()
		return post(subject, accountID, "agent/skills", method, change, want)
	}
	upload := call("member", grant(member).account(), http.MethodPost, skillPublicationChange{
		Action: "import", Markdown: "---\nname: triage ticket\ndescription: Operations instructions\n---\nRead the next open ticket.",
	}, 200)
	var draft skillDraft
	if err := json.Unmarshal(upload.Body.Bytes(), &draft); err != nil || draft.Name != "triage ticket" || draft.Content != "Read the next open ticket." {
		t.Fatalf("import: %s", upload.Body)
	}
	worker := &statelessWorker{}
	previousRunner := newGraphJinAgentRunner
	newGraphJinAgentRunner = func(*graphjinService, gjagent.Config, ...gjagent.Option) (graphjinAgentRunner, error) {
		return worker, nil
	}
	t.Cleanup(func() { newGraphJinAgentRunner = previousRunner })
	uses := func(subject, accountID, skillID, content string, want bool) {
		t.Helper()
		id, _ := json.Marshal(skillID)
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`console.log(JSON.stringify(await discover({skills:[` + string(id) + `]})))`),
			leadCode(`final("Checked the skills.")`),
			leadAnswers("Checked the skills."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		w := post(subject, accountID, "agent", http.MethodPost, map[string]string{"instruction": "Check the triage skill."}, 200)
		var response gjagent.Response
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Status != gjagent.StatusAnswered {
			t.Fatalf("lead response: %s", w.Body)
		}
		got := slices.ContainsFunc(response.Skills, func(used gjagent.SkillUsage) bool { return used.ID == skillID })
		if sawContent := strings.Contains(strings.Join(model.requests, "\n"), content); got != want || sawContent != want {
			t.Fatalf("%s in account %s loaded skill: %t, saw instructions: %t, want both %t", subject, accountID, got, sawContent, want)
		}
	}
	add := func(c context.Context, name string) string {
		t.Helper()
		raw, message := skillGraphQL(t, s, c, insertSkillQuery, map[string]any{
			"name": name, "description": "Operations instructions", "content": "Read the next open ticket.",
		})
		var row map[string]any
		if json.Unmarshal(raw, &row) != nil || stringMapValue(row, "id") == "" || message != "" {
			t.Fatalf("insert: %s %s", raw, message)
		}
		return stringMapValue(row, "id")
	}
	sees := func(c context.Context, id string, want bool) {
		t.Helper()
		skills, err := (graphLeadStore{s: s}).Skills(c)
		if err != nil {
			t.Fatal(err)
		}
		got := slices.ContainsFunc(skills, func(skill gjagent.SkillDoc) bool { return skill.ID == id })
		if got != want {
			t.Fatalf("lead in account %s sees %s = %t, want %t", workAccountID(c), id, got, want)
		}
	}
	subscribe := func(c context.Context, id string) *core.Member {
		t.Helper()
		variables, _ := json.Marshal(map[string]string{"id": id})
		member, err := s.gj().Subscribe(c, `subscription ($id: String!) {
			gj_artifacts(where: { id: { eq: $id } }) { id name content }
		}`, variables, nil)
		if err != nil {
			t.Fatal(err)
		}
		return member
	}
	seesUpdate := func(member *core.Member, id string, want bool) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case result, ok := <-member.Result:
			got := strings.Contains(string(result.Data), id)
			if !ok || len(result.Errors) != 0 || got != want {
				t.Fatalf("subscription returned %s (%v), want visible=%t", result.Data, result.Errors, want)
			}
		case <-timer.C:
			t.Fatal("no subscription result")
		}
	}
	subscribes := func(c context.Context, id string, want bool) {
		t.Helper()
		member := subscribe(c, id)
		defer member.Unsubscribe()
		seesUpdate(member, id, want)
	}
	edit := func(c context.Context, id, input string) string {
		t.Helper()
		_, message := skillGraphQL(t, s, c,
			`mutation ($id: String!) { gj_artifacts(where: { id: { eq: $id } }, update: `+input+`) { id revision } }`,
			map[string]any{"id": id})
		return message
	}

	id := add(memberScope, "triage ticket")
	// Only explicit recommendations enter the admin queue. The admin's own
	// lead must not receive the author's private draft or pending instructions.
	sees(memberScope, id, true)
	sees(adminScope, id, false)
	if message := edit(memberScope, id, `{ tier: "approved" }`); !strings.Contains(message, "requires approval") {
		t.Fatalf("member could self-publish by GraphQL: %q", message)
	}
	call("member", grant(member).account(), http.MethodPost, skillPublicationChange{Action: "recommend", ID: id, Revision: 1}, 204)
	sees(adminScope, id, false)
	queue := call("account-admin", grant(admin).account(), http.MethodGet, skillPublicationChange{}, 200)
	var view publicationManagementView
	if err := json.Unmarshal(queue.Body.Bytes(), &view); err != nil || !view.CanPublish || len(view.Recommendations) != 1 ||
		view.Recommendations[0].ID != id || len(view.Targets) != 1 || len(view.Targets[0].Labels) != 1 {
		t.Fatalf("review queue: %s", queue.Body)
	}
	call("account-admin", grant(other).account(), http.MethodGet, skillPublicationChange{}, 404)
	targets := []skillAudience{{AccountID: account, LabelID: label.ID, Revision: policy.Version}}
	change := skillPublicationChange{Action: "publish", ID: id, Revision: 2, Audiences: targets}
	call("member", grant(member).account(), http.MethodPost, change, 403)
	cross := change
	cross.Audiences = []skillAudience{{AccountID: otherAccount}}
	call("account-admin", grant(admin).account(), http.MethodPost, cross, 422)
	if message := edit(memberScope, id, `{ content: "Read the highest priority ticket.", revision: 2 }`); message != "" {
		t.Fatalf("edit submitted skill: %s", message)
	}
	call("account-admin", grant(admin).account(), http.MethodPost, change, 404)
	call("member", grant(member).account(), http.MethodPost, skillPublicationChange{Action: "recommend", ID: id, Revision: 3}, 204)
	call("account-admin", grant(admin).account(), http.MethodPost, change, 409)
	change.Revision = 4
	call("account-admin", grant(admin).account(), http.MethodPost, change, 204)
	sees(labeledScope, id, true)
	sees(adminScope, id, false)
	sees(otherScope, id, false)
	activeSubscription := subscribe(labeledScope, id)
	defer activeSubscription.Unsubscribe()
	seesUpdate(activeSubscription, id, true)
	subscribes(adminScope, id, false)
	uses("labeled-member", grant(labeled).account(), id, "Read the highest priority ticket.", true)
	uses("account-admin", grant(admin).account(), id, "Read the highest priority ticket.", false)
	uses("other-account-member", grant(other).account(), id, "Read the highest priority ticket.", false)
	uses("labeled-member", financeGrant.account(), id, "Read the highest priority ticket.", false)
	queue = call("account-admin", grant(admin).account(), http.MethodGet, skillPublicationChange{}, 200)
	if strings.Contains(queue.Body.String(), "Read the highest priority ticket.") || strings.Contains(queue.Body.String(), "triage ticket") {
		t.Error("publishing management returned the skill body or name to an admin outside its audience")
	}
	const botName = "Ticket dispatcher"
	botGoal := "Reduce time to first response."
	const botBrief = "Prioritize cases with an assigned dispatcher."
	raw, message := skillGraphQL(t, s, memberScope,
		`mutation ($input: json!) { gj_artifacts(insert: $input) { id revision } }`,
		map[string]any{"input": map[string]any{
			"kind": artifactKindAgentProfile, "name": botName, "goals": botGoal, "content": botBrief, "skill_ids": []string{id},
			"icon": "📬", "description": "Dispatch incoming tickets.", "knowledge": "Resolve platinum tickets first.",
			"starters": []string{"Which ticket is next?"}, "checks": []botCheck{{Question: "Check the queue.", Expected: "Secret expected result."}},
		}})
	var bot map[string]any
	if message != "" || json.Unmarshal(raw, &bot) != nil || stringMapValue(bot, "id") == "" {
		t.Fatalf("create bot: %s %s", raw, message)
	}
	botID := stringMapValue(bot, "id")
	if message := edit(memberScope, botID, `{ tier: "approved" }`); !strings.Contains(message, "requires approval") {
		t.Fatalf("member self-published a bot: %q", message)
	}
	botCall := func(subject string, cmd skillPublicationChange, status int) {
		t.Helper()
		post(subject, grant(member).account(), "agent/profiles/publication", http.MethodPost, cmd, status)
	}
	botCall("member", skillPublicationChange{Action: "recommend", ID: botID, Revision: 1}, 204)
	botChange := skillPublicationChange{Action: "publish", ID: botID, Revision: 2, Audiences: targets}
	botCall("member", botChange, 403)
	botCall("account-admin", skillPublicationChange{
		Action: "publish", ID: botID, Revision: 2, Audiences: []skillAudience{{AccountID: account}},
	}, 422)
	botQueue := post("account-admin", grant(admin).account(), "agent/profiles/publication", http.MethodGet, nil, 200)
	if !strings.Contains(botQueue.Body.String(), botGoal) || !strings.Contains(botQueue.Body.String(), id) {
		t.Fatalf("bot review is missing goals or pinned skills: %s", botQueue.Body)
	}
	botCall("account-admin", botChange, 204)
	botLookup := func(subject, accountID string, visible bool) {
		t.Helper()
		w := post(subject, accountID, "graphql", http.MethodPost, map[string]any{
			"query":     `query ($id: String!) { gj_artifacts(where: { id: { eq: $id } }) { id name kind content description icon tier author_ref created_at updated_at status revision goals skill_ids knowledge starters checks target_ref catalog_revision bot_scope visibility } }`,
			"variables": map[string]string{"id": botID},
		}, 200)
		if visible && (!strings.Contains(w.Body.String(), "Which ticket is next?") || !strings.Contains(w.Body.String(), "Secret expected result.") || !strings.Contains(w.Body.String(), `"bot_scope":"team"`)) {
			t.Fatalf("bot directory fields: %s", w.Body)
		}
		if got := strings.Contains(w.Body.String(), botName); got != visible || strings.Contains(w.Body.String(), `"errors"`) {
			t.Fatalf("bot visibility for %s in %s: %s", subject, accountID, w.Body)
		}
	}
	botLookup("labeled-member", grant(labeled).account(), true)
	botLookup("account-admin", grant(admin).account(), false)
	botLookup("labeled-member", financeGrant.account(), false)
	post("labeled-member", financeGrant.account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": botID}, 404)
	post("labeled-member", grant(labeled).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": botID}, 204)
	post("account-admin", grant(admin).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": botID}, 404)
	readDefault := func(subject, accountID, want string) {
		t.Helper()
		w := post(subject, accountID, "agent/profiles/default", http.MethodGet, nil, 200)
		var p map[string]string
		if json.Unmarshal(w.Body.Bytes(), &p) != nil || p["profile"] != want {
			t.Fatalf("default for %s in %s: %s", subject, accountID, w.Body)
		}
	}
	readDefault("labeled-member", grant(labeled).account(), botID)
	readDefault("labeled-member", financeGrant.account(), "")
	readDefault("member", grant(member).account(), "")
	createBotThread := func(subject, accountID, want string, input map[string]string) string {
		t.Helper()
		w := post(subject, accountID, "graphql", http.MethodPost, map[string]any{
			"query":     `mutation ($input: json!) { gj_thread(insert: $input) { id profile } }`,
			"variables": map[string]any{"input": input},
		}, 200)
		var out struct {
			Data struct {
				Thread struct{ ID, Profile string } `json:"gj_thread"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.Thread.Profile != want || out.Data.Thread.ID == "" {
			t.Fatalf("create thread with profile %q: %s", want, w.Body)
		}
		return out.Data.Thread.ID
	}
	ops := grant(labeled).account()
	homePath := "agent/profiles/" + botID + "/thread"
	post("labeled-member", ops, homePath, http.MethodGet, nil, 200)
	post("labeled-member", financeGrant.account(), homePath, http.MethodGet, nil, 404)
	inheritedThread := createBotThread("labeled-member", ops, botID, map[string]string{"title": "Inherited bot"})
	plainThread := createBotThread("labeled-member", ops, "", map[string]string{"profile": ""})
	createBotThread("labeled-member", financeGrant.account(), "", map[string]string{"title": "Finance chat"})
	post("labeled-member", ops, "agent/profiles/default", http.MethodPut, map[string]string{"profile": ""}, 204)
	createBotThread("labeled-member", ops, "", map[string]string{"title": "After clearing the default"})
	explicitThread := createBotThread("labeled-member", ops, botID, map[string]string{"profile": botID})
	w := post("labeled-member", ops, "graphql", http.MethodPost, map[string]any{
		"query":     `mutation ($id: String!, $profile: String!) { gj_thread(where: { id: { eq: $id } }, update: { profile: $profile }) { id profile } }`,
		"variables": map[string]string{"id": explicitThread, "profile": ""},
	}, 200)
	if !strings.Contains(w.Body.String(), `"profile":""`) {
		t.Fatalf("switch thread to no bot: %s", w.Body)
	}
	botTurn := func(threadID string, present bool) {
		t.Helper()
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`final("Handled the question.")`),
			leadAnswers("Handled the question."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		w := post("labeled-member", ops, "agent", http.MethodPost, map[string]string{
			"instruction": "What should I do next?", "thread_id": threadID,
		}, 200)
		var response gjagent.Response
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Status != gjagent.StatusAnswered {
			t.Fatalf("bot turn: %s", w.Body)
		}
		used := slices.ContainsFunc(response.Skills, func(used gjagent.SkillUsage) bool { return used.ID == id })
		prompt := strings.Join(model.requests, "\n")
		for _, part := range []string{botName, botGoal, botBrief, "Read the highest priority ticket.", "Resolve platinum tickets first."} {
			if strings.Contains(prompt, part) != present || used != present {
				t.Fatalf("turn with bot=%t: prompt part %q present=%t, pinned skill used=%t", present, part, strings.Contains(prompt, part), used)
			}
		}
	}
	botTurn(inheritedThread, true)
	botTurn(plainThread, false)
	botTurn(explicitThread, false)

	const privateNote = "Show ticket queues in orange."
	memoryPath := "agent/profiles/" + botID + "/memory"
	post("labeled-member", ops, memoryPath, http.MethodPost, map[string]string{"content": privateNote}, 204)
	post("labeled-member", financeGrant.account(), memoryPath, http.MethodGet, nil, 404)
	if w := post("member", ops, memoryPath, http.MethodGet, nil, 200); strings.Contains(w.Body.String(), privateNote) {
		t.Fatal("the bot creator saw another member's memory")
	}
	var notes struct {
		Memories []struct{ ID, Content string }
	}
	w = post("labeled-member", ops, memoryPath, http.MethodGet, nil, 200)
	if json.Unmarshal(w.Body.Bytes(), &notes) != nil || len(notes.Memories) != 1 || notes.Memories[0].Content != privateNote {
		t.Fatalf("private bot memories: %s", w.Body)
	}
	script := func(steps ...ax.Value) *leadModelClient {
		model := &leadModelClient{responses: steps}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		return model
	}
	answer := func() *leadModelClient {
		return script(leadCode(`final("Handled.")`), leadAnswers("Handled."))
	}
	mention := map[string]string{"thread_id": plainThread, "instruction": "Show ticket queues.", "bot_id": "agent_profile:unknown"}
	post("labeled-member", ops, "agent", http.MethodPost, mention, 404)
	mention["bot_id"] = botID
	model := answer()
	post("labeled-member", ops, "agent", http.MethodPost, mention, 200)
	if prompt := strings.Join(model.requests, " "); !strings.Contains(prompt, privateNote) || !strings.Contains(prompt, botGoal) {
		t.Fatal("mention missed bot instructions or private memory")
	}
	// A second bot in the same account gets its own private notes. Even if
	// supplied a valid note ID, it cannot forget the first bot's correction.
	second := addProfile(t, newArtifactControlPlane(s), labeledScope, "Returns", "Handle returns.")
	secondID := stringMapValue(second, "id")
	secondPath := "agent/profiles/" + secondID + "/memory"
	post("labeled-member", ops, secondPath, http.MethodPost, map[string]string{"forget": notes.Memories[0].ID}, 204)
	mention["bot_id"] = secondID
	model = script(leadCode(`console.log(JSON.stringify(await remember({content:"Returns go to Denver."})))`),
		leadCode(`final("Handled.")`), leadAnswers("Handled."))
	post("labeled-member", ops, "agent", http.MethodPost, mention, 200)
	if prompt := strings.Join(model.requests, " "); strings.Contains(prompt, privateNote) || !strings.Contains(prompt, "Handle returns.") {
		t.Fatal("a different bot received another bot's memory")
	}
	if w := post("labeled-member", ops, secondPath, http.MethodGet, nil, 200); !strings.Contains(w.Body.String(), "Returns go to Denver.") || strings.Contains(w.Body.String(), privateNote) {
		t.Fatalf("chat remember did not stay with the selected bot: %s", w.Body)
	}
	if w := post("labeled-member", ops, memoryPath, http.MethodGet, nil, 200); !strings.Contains(w.Body.String(), privateNote) || strings.Contains(w.Body.String(), "Returns go to Denver.") {
		t.Fatal("another bot changed these notes")
	}
	delete(mention, "bot_id")
	model = answer()
	post("labeled-member", ops, "agent", http.MethodPost, mention, 200)
	if prompt := strings.Join(model.requests, " "); strings.Contains(prompt, privateNote) || strings.Contains(prompt, "Returns go to Denver.") || strings.Contains(prompt, botGoal) {
		t.Fatal("mention changed the next turn")
	}
	testPath := "agent/profiles/" + botID + "/test"
	post("labeled-member", ops, testPath, http.MethodPost, map[string]any{"revision": 2, "question": "Check the queue."}, 409)
	model = answer()
	w = post("labeled-member", ops, testPath, http.MethodPost, map[string]any{"revision": 3, "question": "Check the queue."}, 200)
	if prompt := strings.Join(model.requests, " "); !strings.Contains(w.Body.String(), "Handled.") || !strings.Contains(prompt, botGoal) || strings.Contains(prompt, privateNote) || strings.Contains(prompt, "Secret expected result.") {
		t.Fatalf("bot test used the wrong context: %s", w.Body)
	}
	draftPath := "agent/profiles/" + inheritedThread + "/draft"
	post("member", ops, draftPath, http.MethodPost, map[string]any{}, 404)
	model = script(ax.Object("results", ax.Array(ax.Object("content", `Name: Dispatch
Description: Find urgent tickets.
Goals: Reduce wait times.
Instructions: Review new tickets.
Starter: Which is next?`, "function_calls", ax.Array())), "model_usage", ax.Object("tokens", ax.Object("promptTokens", 100, "completionTokens", 10))))
	w = post("labeled-member", ops, draftPath, http.MethodPost, map[string]any{}, 200)
	if prompt := strings.Join(model.requests, " "); strings.Contains(prompt, "Handled the question.") || !strings.Contains(prompt, "What should I do next?") || !strings.Contains(w.Body.String(), "Dispatch") || !strings.Contains(w.Body.String(), id) {
		t.Fatalf("chat draft must use member messages and visible skills: %s", w.Body)
	}
	post("labeled-member", ops, memoryPath, http.MethodPost, map[string]string{"forget": notes.Memories[0].ID}, 204)
	if w := post("labeled-member", ops, memoryPath, http.MethodGet, nil, 200); strings.Contains(w.Body.String(), privateNote) {
		t.Fatal("forgotten memory is still available")
	}

	// Another reader can propose a change. Their draft must never overwrite
	// a newer version of the bot, even with a valid approval of that draft.
	propose := func(base string) string {
		t.Helper()
		raw, message := skillGraphQL(t, s, labeledScope, `mutation ($input: json!) { gj_artifacts(insert: $input) { id target_ref revision } }`,
			map[string]any{"input": map[string]any{"kind": artifactKindAgentProfile, "name": botName, "content": botBrief, "knowledge": "Sort by queue.", "checks": []botCheck{}, "starters": []string{}, "skill_ids": []string{}, "target_ref": botID, "catalog_revision": base}})
		var suggestion map[string]any
		if message != "" || json.Unmarshal(raw, &suggestion) != nil || stringMapValue(suggestion, "target_ref") != botID {
			t.Fatalf("suggest bot change: %s %s", raw, message)
		}
		suggestionID := stringMapValue(suggestion, "id")
		botCall("labeled-member", skillPublicationChange{Action: "recommend", ID: suggestionID, Revision: 1}, 204)
		return suggestionID
	}
	suggestionID := propose("3")
	raw, message = skillGraphQL(t, s, memberScope, `mutation ($id: String!) { gj_artifacts(where:{id:{eq:$id}}, update:{goals:"Resolve more tickets.",revision:3}) {id revision target_ref} }`, map[string]any{"id": botID})
	var update map[string]any
	if message != "" || json.Unmarshal(raw, &update) != nil || stringMapValue(update, "target_ref") != botID {
		t.Fatalf("create bot update: %s %s", raw, message)
	}
	updateID := stringMapValue(update, "id")
	if updateID == botID || updateID == "" {
		t.Fatal("draft must be private")
	}
	botLookup("labeled-member", ops, true)
	botTurn(inheritedThread, true)
	post("labeled-member", ops, "agent/profiles/default", http.MethodPut, map[string]string{"profile": updateID}, 404)
	post("member", ops, "agent/profiles/"+updateID+"/thread", http.MethodGet, nil, 404)
	botCall("member", skillPublicationChange{Action: "recommend", ID: updateID, Revision: 1}, 204)
	botChange.ID = updateID
	if message := edit(memberScope, updateID, `{ goals: "Prioritize first responses.", revision: 2 }`); message != "" {
		t.Fatal(message)
	}
	botCall("account-admin", botChange, 404)
	botCall("member", skillPublicationChange{Action: "recommend", ID: updateID, Revision: 3}, 204)
	botCall("account-admin", botChange, 409)
	botChange.Revision = 4
	botCall("account-admin", botChange, 204)
	botCall("account-admin", skillPublicationChange{Action: "publish", ID: suggestionID, Revision: 2, Audiences: targets}, 409)
	botGoal = "Prioritize first responses."
	botLookup("labeled-member", ops, true)
	botTurn(inheritedThread, true)
	botCall("account-admin", botChange, 404)

	if message := edit(memberScope, id, `{ content: "Start with the oldest unassigned ticket.", revision: 5 }`); message != "" {
		t.Fatalf("edit published skill: %s", message)
	}
	// The skill owner can use their own draft independently. A published
	// bot must not load it until a reviewer approves that skill again.
	post("member", ops, homePath, http.MethodGet, nil, 404)
	post("member", ops, testPath, http.MethodPost, map[string]any{"revision": 4, "question": "Check the queue."}, 403)
	post("labeled-member", ops, "agent", http.MethodPost, map[string]string{"thread_id": inheritedThread, "instruction": "Check my queue."}, 409)
	post("labeled-member", ops, homePath, http.MethodGet, nil, 404)
	post("labeled-member", ops, memoryPath, http.MethodGet, nil, 404)
	post("labeled-member", ops, testPath, http.MethodPost, map[string]any{"revision": 4, "question": "Check the queue."}, 403)
	post("labeled-member", ops, "agent/profiles/default", http.MethodPut, map[string]string{"profile": botID}, 404)

	sees(labeledScope, id, false)
	subscribes(labeledScope, id, false)
	seesUpdate(activeSubscription, id, false)
	uses("labeled-member", grant(labeled).account(), id, "Start with the oldest unassigned ticket.", false)
	call("account-admin", grant(admin).account(), http.MethodPost, change, 404)
	call("member", grant(member).account(), http.MethodPost, skillPublicationChange{Action: "recommend", ID: id, Revision: 6}, 204)
	call("account-admin", grant(admin).account(), http.MethodPost, change, 409)
	change.Revision = 7
	call("account-admin", grant(admin).account(), http.MethodPost, change, 204)
	uses("labeled-member", grant(labeled).account(), id, "Start with the oldest unassigned ticket.", true)

	model = answer()
	post("labeled-member", ops, "agent", http.MethodPost, map[string]string{"thread_id": inheritedThread, "instruction": "Check my queue."}, 200)
	if prompt := strings.Join(model.requests, " "); !strings.Contains(prompt, "Start with the oldest unassigned ticket.") || !strings.Contains(prompt, botGoal) {
		t.Fatal("the next turn did not pick up the freshly approved skill")
	}
	// A member's proposal updates the existing ID, without transferring ownership.
	acceptedDraft := propose("4")
	botCall("account-admin", skillPublicationChange{Action: "publish", ID: acceptedDraft, Revision: 2, Audiences: targets}, 204)
	current, err := s.visibleProfileRow(labeledScope, botID)
	if err != nil || stringMapValue(current, "owner_id") != grant(member).owner() || readProfileMetadata(current).Knowledge != "Sort by queue." || int64MapValue(current, "revision") != 5 {
		t.Fatalf("member update did not preserve ownership: %v", err)
	}
	if message := edit(labeledScope, botID, `{ goals:"take ownership",revision:5 }`); message == "" {
		t.Fatal("contributor can now edit the original")
	}
	revokedDraft := propose("5")
	delete(policy.Assignments, grant(labeled).owner())
	policy, err = d.savePolicy(ctx, account, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	uses("labeled-member", grant(labeled).account(), id, "Start with the oldest unassigned ticket.", false)

	botLookup("labeled-member", ops, false)
	botCall("account-admin", skillPublicationChange{Action: "publish", ID: revokedDraft, Revision: 2,
		Audiences: []skillAudience{{AccountID: account, LabelID: label.ID, Revision: policy.Version}}}, 404)
	policy.Labels, policy.Assignments = nil, nil
	policy, err = d.savePolicy(ctx, account, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Labels = []workspaceAccessLabel{label}
	policy.Assignments = map[string]string{grant(labeled).owner(): label.ID}
	if _, err := d.savePolicy(ctx, account, 0, policy); err != nil {
		t.Fatal(err)
	}
	sees(s.workspaceContext(labeledCtx, labeled, grant(labeled)), id, false)
	change.Revision = 8
	call("account-admin", grant(admin).account(), http.MethodPost, change, 409)

	// A replica may still have the projection of a share that predates the
	// approval workflow when its owner edits it on another replica.
	legacyOwnerScope := s.workspaceContext(installerCtx, installer, grant(installer))
	legacyID := add(legacyOwnerScope, "legacy shared skill")
	if _, err := d.db.ExecContext(ctx, d.bind(`UPDATE `+d.table("artifacts")+
		` SET visibility='account',tier='approved' WHERE id=?`), legacyID); err != nil {
		t.Fatal(err)
	}
	if err := s.refreshArtifactProjection(); err != nil {
		t.Fatal(err)
	}
	readerScope := s.workspaceContext(adminCtx, admin, grant(admin))
	sees(readerScope, legacyID, true)
	projection, err := newArtifactControlPlane(s).allArtifactRowsForProjection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	staleProjection := make([]core.NanoRow, 0, len(projection))
	for _, row := range projection {
		staleProjection = append(staleProjection, normalizeArtifactNanoRow(row, 0))
	}
	if message := edit(legacyOwnerScope, legacyID, `{ content: "Unapproved revision of the legacy skill.", revision: 1 }`); message != "" {
		t.Fatal(message)
	}
	if err := core.UpdateNanoDB(s.systemNanoDB(), func(tx *core.NanoUpdate) error {
		return tx.ReplaceTable("main", artifactsRootTable, staleProjection)
	}); err != nil {
		t.Fatal(err)
	}
	sees(readerScope, legacyID, false)
	subscribes(readerScope, legacyID, false)

	adminID := add(s.workspaceContext(installerCtx, installer, grant(installer)), "read end of day")
	change = skillPublicationChange{Action: "publish", ID: adminID, Revision: 1, Audiences: []skillAudience{
		{AccountID: account}, {AccountID: otherAccount, LabelID: label.ID, Revision: financePolicy.Version},
	}}
	call("installer", grant(installer).account(), http.MethodPost, change, 204)
	sees(s.workspaceContext(memberCtx, member, grant(member)), adminID, true)
	financeScope := s.workspaceContext(labeledCtx, labeled, financeGrant)
	sees(financeScope, adminID, true)
	sees(otherScope, adminID, false)
	raw, message = skillGraphQL(t, s, s.workspaceContext(installerCtx, installer, grant(installer)),
		`mutation ($input: json!) { gj_artifacts(insert: $input) { id } }`,
		map[string]any{"input": map[string]any{
			"kind": artifactKindAgentProfile, "name": "End of day", "skill_ids": []string{adminID},
		}})
	if message != "" || json.Unmarshal(raw, &bot) != nil {
		t.Fatalf("create bot for two accounts: %s %s", raw, message)
	}
	sharedBot := stringMapValue(bot, "id")
	botCall("installer", skillPublicationChange{
		Action: "publish", ID: sharedBot, Revision: 1, Audiences: change.Audiences,
	}, 204)
	post("member", grant(member).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": sharedBot}, 204)
	post("labeled-member", financeGrant.account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": sharedBot}, 204)
	post("other-account-member", grant(other).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": sharedBot}, 404)
	readDefault("labeled-member", financeGrant.account(), sharedBot)
	sharedNotes := "agent/profiles/" + sharedBot + "/memory"
	post("labeled-member", ops, sharedNotes, http.MethodPost, map[string]string{"content": "Operations only."}, 204)
	post("labeled-member", financeGrant.account(), sharedNotes, http.MethodPost, map[string]string{"content": "Finance only."}, 204)
	for _, tc := range []struct{ account, want, reject string }{
		{ops, "Operations only.", "Finance only."}, {financeGrant.account(), "Finance only.", "Operations only."},
	} {
		w := post("labeled-member", tc.account, sharedNotes, http.MethodGet, nil, 200)
		if !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), tc.reject) {
			t.Fatalf("shared bot crossed account memories: %s", w.Body)
		}
	}
	// After the test below edits this skill, the bot can no longer use it.
	// Keep a separate account-wide default to test membership replacement.
	raw, message = skillGraphQL(t, s, s.workspaceContext(installerCtx, installer, grant(installer)),
		`mutation { gj_artifacts(insert: {kind: "agent_profile", name: "Team handoff"}) { id } }`, nil)
	if message != "" || json.Unmarshal(raw, &bot) != nil {
		t.Fatalf("create account default: %s %s", raw, message)
	}
	accountBot := stringMapValue(bot, "id")
	botCall("installer", skillPublicationChange{
		Action: "publish", ID: accountBot, Revision: 1, Audiences: []skillAudience{{AccountID: account}},
	}, 204)
	post("member", grant(member).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": accountBot}, 204)
	readDefault("member", grant(member).account(), accountBot)
	notesPath := "agent/profiles/" + accountBot + "/memory"
	post("member", ops, notesPath, http.MethodPost, map[string]string{"content": privateNote}, 204)

	if message := edit(financeScope, adminID, `{ name: "out of scope" }`); message == "" {
		t.Fatal("a recipient edited an installation admin's source skill")
	}
	if message := edit(s.workspaceContext(installerCtx, installer, grant(installer)), adminID, `{ name: "revised title", revision: 2 }`); message != "" {
		t.Fatal(message)
	}
	sees(financeScope, adminID, false)
	sees(s.workspaceContext(installerCtx, installer, grant(installer)), adminID, true)
	memberScope = s.workspaceContext(memberCtx, member, grant(member))
	retiredID := add(memberScope, "retired owner's recommendation")
	call("member", grant(member).account(), http.MethodPost, skillPublicationChange{Action: "recommend", ID: retiredID, Revision: 1}, 204)
	for _, role := range []string{"", "member"} {
		if ok, err := d.setMember(ctx, account, member.id, role, 0); err != nil || !ok {
			t.Fatalf("replace membership: %v %v", ok, err)
		}
	}
	call("account-admin", grant(admin).account(), http.MethodPost, skillPublicationChange{
		Action: "publish", ID: retiredID, Revision: 2, Audiences: []skillAudience{{AccountID: account}},
	}, 404)
	readDefault("member", grant(member).account(), "")
	// A new membership can choose the shared bot again.
	post("member", grant(member).account(), "agent/profiles/default", http.MethodPut, map[string]string{"profile": accountBot}, 204)

	if w := post("member", ops, notesPath, http.MethodGet, nil, 200); strings.Contains(w.Body.String(), privateNote) {
		t.Fatal("new membership inherited the former member's private notes")
	}
	if _, message := skillGraphQL(t, s, s.workspaceContext(installerCtx, installer, grant(installer)),
		`mutation ($id: String!) { gj_artifacts(where: {id: {eq: $id}}, delete: true) { id } }`, map[string]any{"id": accountBot}); message != "" {
		t.Fatal(message)
	}
	for table, column := range map[string]string{profileDefaultsTable: "profile_id", botMemoryTable: "bot_id"} {
		var count int
		if err := d.db.QueryRowContext(ctx, d.bind("SELECT COUNT(*) FROM "+d.table(table)+" WHERE "+column+"=?"), accountBot).Scan(&count); err != nil || count != 0 {
			t.Fatalf("bot deletion left %s rows: %d, %v", table, count, err)
		}
	}
	sees(s.workspaceContext(memberCtx, member, grant(member)), retiredID, false)

}

func TestParseSkillMarkdown(t *testing.T) {
	draft, err := parseSkillMarkdown("\ufeff---\r\nname: churn-review\r\ndescription: >-\r\n  Review churn\r\n  each week\r\nallowed-tools: arbitrary\r\n---\r\n# Churn\r\nUse verified totals.\r\n")
	if err != nil || draft.Name != "churn-review" || draft.Description != "Review churn each week" || draft.Content != "# Churn\nUse verified totals." {
		t.Fatalf("imported draft: %+v, %v", draft, err)
	}
	plain, err := parseSkillMarkdown(" # Plain Markdown\n")
	if err != nil || plain.Name != "" || plain.Content != "# Plain Markdown" {
		t.Fatalf("plain draft: %+v, %v", plain, err)
	}
	for _, input := range []string{"", "---\nname: a", "---\nname: []\n---\ntext", strings.Repeat("é", maxSkillContentBytes/2+1)} {
		if _, err := parseSkillMarkdown(input); err == nil {
			t.Errorf("accepted invalid Markdown (%d bytes)", len(input))
		}
	}
}
