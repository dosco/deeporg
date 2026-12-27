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
	var view skillManagementView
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
	if message := edit(memberScope, id, `{ content: "Start with the oldest unassigned ticket.", revision: 5 }`); message != "" {
		t.Fatalf("edit published skill: %s", message)
	}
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

	delete(policy.Assignments, grant(labeled).owner())
	policy, err = d.savePolicy(ctx, account, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	uses("labeled-member", grant(labeled).account(), id, "Start with the oldest unassigned ticket.", false)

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
