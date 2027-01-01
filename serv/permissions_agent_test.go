package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	jwt "github.com/golang-jwt/jwt/v5"
	"go.opentelemetry.io/otel"
)

func TestPermissionsAgentReviewLifecycle(t *testing.T) {
	db, s, ctx, actor := newPermissionOwner(t)
	p := permissionsAgent{s: s}
	draft := permissionIntent{
		Kind: "record", Source: "app", Table: "orders", Record: "1", Fields: []string{"status"},
		From: "open", To: "closed", Title: "Follow order", Purpose: "Check the open order during dispatch",
		Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Limit: 1,
	}
	preview := func(in permissionIntent) *gjagent.PermissionReview {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		_, review, err := p.PermissionTool(withAgentCaller(ctx), "plan_permissions", raw)
		if err != nil || review == nil || review.Review == "" {
			t.Fatalf("preview = %+v, %v", review, err)
		}
		return review
	}
	review := preview(draft)
	rows, err := s.workspaceDirectory.listPermissions(ctx, actor, "")
	if err != nil || len(rows) != 0 {
		t.Fatalf("preview granted access: %+v, %v", rows, err)
	}
	if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 {
		t.Fatalf("preview sent a request: %+v, %v", approvals, err)
	}
	if _, err := s.requestPermissionApproval(withAgentCaller(ctx), review.Draft, review.Review); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("agent sent a proposal: %v", err)
	}
	var edited permissionIntent
	if err := json.Unmarshal(review.Draft, &edited); err != nil {
		t.Fatal(err)
	}
	edited.Limit++
	if _, err := s.requestPermissionApproval(ctx, json.RawMessage(mustMarshalString(edited)), review.Review); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatalf("reused the fingerprint for another draft: %v", err)
	}
	id, err := s.requestPermissionApproval(ctx, review.Draft, review.Review)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := s.requestPermissionApproval(ctx, review.Draft, review.Review); retry != id || err != nil {
		t.Fatalf("repeat request = %q, %v", retry, err)
	}
	notice, err := s.listNotifications(ctx, true, 20, "")
	if err != nil || len(notice) != 1 || stringMapValue(notice[0], "ref_id") != id {
		t.Fatalf("Inbox = %+v, %v", notice, err)
	}
	row, err := s.approvalRow(ctx, id)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	hash := stringMapValue(row, "hash")
	if _, err := s.decideApproval(withAgentCaller(ctx), id, "approve", hash); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("agent decided the card: %v", err)
	}
	if settled, err := s.decideApproval(ctx, id, "approve", hash); err != nil || stringMapValue(settled, "status") != approvalStatusExecuted {
		t.Fatalf("decision = %+v, %v", settled, err)
	}
	grants, err := s.workspaceDirectory.listPermissions(ctx, actor, "")
	if err != nil || len(grants) != 1 || grants[0].Purpose != draft.Purpose {
		t.Fatalf("grant or purpose missing: %+v, %v", grants, err)
	}
	if status := orderStatus(t, db, 1); status != "open" {
		t.Fatalf("access decision executed the business update: %s", status)
	}
	if _, err := s.requestPermissionApproval(ctx, review.Draft, review.Review); !errors.Is(err, errApprovalDecided) {
		t.Fatalf("completed request appeared to be pending again: %v", err)
	}
	if _, err := s.decideApproval(ctx, id, "approve", hash); err == nil {
		t.Fatal("decided the proposal twice")
	}
}

func TestPermissionsAgentRejectsStaleProfileReview(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		t.Fatal(err)
	}
	profile := ""
	in := permissionIntent{Kind: "profile", Person: caller.member.owner(), Profile: &profile, Purpose: "Moved off dispatch"}
	p := permissionsAgent{s: s}
	_, review, err := p.PermissionTool(withAgentCaller(ctx), "simulate_permissions", json.RawMessage(mustMarshalString(in)))
	if err != nil || review == nil || review.Review == "" {
		t.Fatalf("preview = %+v, %v", review, err)
	}
	id, err := s.requestPermissionApproval(ctx, review.Draft, review.Review)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, caller.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Description = "Account updated during review"
	if _, err := d.savePolicy(ctx, caller.member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = s.workspaceContext(t.Context(), caller.principal, caller.member)
	row, err := s.approvalRow(ctx, id)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	result, err := s.decideApproval(ctx, id, "approve", stringMapValue(row, "hash"))
	if err != nil || stringMapValue(result, "status") != approvalStatusFailed {
		t.Fatalf("stale decision = %+v, %v", result, err)
	}
	policy, err = d.currentPolicy(ctx, caller.member.ID)
	if err != nil || policy.Assignments[caller.member.owner()] != "ops" {
		t.Fatalf("stale edit changed the assignment: %+v, %v", policy, err)
	}
}

func TestPermissionsAgentCallerScope(t *testing.T) {
	f := newWorkspaceAccessFixture(t)
	p := permissionsAgent{s: f.service}
	in := json.RawMessage(`{"kind":"row","action":"update","source":"ops","table":"tickets","record":"42"}`)
	b, _, err := p.PermissionTool(f.scope(t.Context(), f.ops), "inspect_permissions", in)
	if err != nil || b.(rowAccessAnswer).Status != "allowed" {
		t.Fatalf("owner row: %+v %v", b, err)
	}
	if _, _, err := p.PermissionTool(f.scope(t.Context(), f.finance), "inspect_permissions", in); err == nil {
		t.Fatal("row from another account")
	}
	if _, _, err := p.PermissionTool(f.scope(t.Context(), f.ops), "inspect_permissions",
		json.RawMessage(`{"kind":"member","person":"1"}`)); err == nil {
		t.Fatal("standing access review available to a regular member")
	}
}

func TestPermissionsAgentStoredReviewRequiresCurrentAuthority(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		t.Fatal(err)
	}
	resp := gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Private account access facts",
		PermissionContext: true, PermissionBinding: s.permissionChatBinding(ctx)}
	row := map[string]any{"role": "assistant", "owner_id": caller.member.owner(), "account_id": caller.member.account(),
		"content": documentMessageContent(resp), "response_json": s.storedResponseJSON(resp)}
	if s.documentMessageRow(ctx, row)["content"] != resp.Answer || documentEventResponse(resp).Answer == resp.Answer {
		t.Fatal("private message was not reopened or was copied to the replay stream")
	}
	d := s.workspaceDirectory
	policy, err := d.currentPolicy(ctx, caller.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Description = "Later access revision"
	if _, err := d.savePolicy(ctx, caller.member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	ctx = s.workspaceContext(ctx, caller.principal, caller.member)
	result := s.documentMessageRow(ctx, row)
	if result["content"] != permissionChatPlaceholder || result["response"] != nil {
		t.Fatalf("stored access review exposed under another revision: %+v", result)
	}
}

func permissionReportFixture(t *testing.T) (workspaceAccessFixture, workspaceGrant, permissionView) {
	t.Helper()
	return permissionReportFixtureWithLimit(t, 3, false)
}

func permissionReportFixtureWithLimit(t *testing.T, hours int, deadlines bool) (workspaceAccessFixture, workspaceGrant, permissionView) {
	t.Helper()
	f := newWorkspaceAccessFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	conf := *s.conf()
	conf.Core.Artifacts.Enabled = true
	conf.Core.Artifacts.Source = "ops"
	conf.Core.Artifacts.Schema = "_graphjin"
	conf.Core.Threads.Enabled = true
	if deadlines {
		conf.Core.Tasks.Enabled = true
		tables := conf.Core.Sources[0].Access.Grants[0].Tables
		for i := range tables {
			if tables[i].Name == "tickets" {
				tables[i].Columns = append(tables[i].Columns, "due_at")
			}
		}
	}
	conf.Core.Resolved = core.ResolvedSources{}
	if err := conf.Core.NormalizeSources(); err != nil {
		t.Fatal(err)
	}
	conf.Agent.WriteApproval = gjagent.WriteApprovalRequired
	s.setConf(&conf)
	s.setDBs(map[string]*sql.DB{"ops": d.db})
	if err := s.ensureStoreTables(); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE TABLE customers (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, region TEXT NOT NULL)",
		"CREATE TABLE tickets (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL, customer_id INTEGER REFERENCES customers(id), status TEXT NOT NULL, due_at TEXT)",
		"CREATE TABLE secrets (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL)",
	} {
		if _, err := d.db.ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	s.setMetadataDB("ops")
	s.tracer = otel.Tracer("permissions-agent-test")
	s.injectInternalStoreRole()
	engine, err := core.NewGraphJin(&conf.Core, d.db, s.buildCoreOptionsFor(s.dbs(), nil)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.Close)
	s.setGJ(engine)
	ctx := f.scope(t.Context(), f.ops)
	members, err := d.members(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	var admin workspaceGrant
	for _, person := range members {
		if person.Role == "admin" {
			admin, err = d.grant(ctx, person.ID, f.ops.account())
			break
		}
	}
	if admin.member.MembershipID == 0 || err != nil {
		t.Fatalf("admin fixture: %v", err)
	}
	adminCtx := s.workspaceContext(t.Context(), admin.principal, admin.member)
	installer := managedPermissionActor(admin)
	installer.installation = true
	r := applyPermission(t, s, adminCtx, installer, permissionCommand{Action: "define", Name: "Ticket status", Scope: &recordScope{
		Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"},
	}, Role: "user", MaxHours: hours})
	return f, admin, r
}

func TestPermissionsAgentRoutesTemporaryAccessToNamedAdmin(t *testing.T) {
	f, admin, r := permissionReportFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	ctx := f.scope(t.Context(), f.ops)
	adminCtx := s.workspaceContext(t.Context(), admin.principal, admin.member)
	in := permissionIntent{Kind: "temporary", Reviewer: admin.member.owner(), Report: r.ID,
		Purpose: "Cover the support queue", Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), Limit: 3}
	p := permissionsAgent{s: s}
	_, review, err := p.PermissionTool(withAgentCaller(ctx), "plan_permissions", json.RawMessage(mustMarshalString(in)))
	if err != nil || review == nil || review.Review == "" {
		t.Fatalf("preview = %+v %v", review, err)
	}
	if !strings.Contains(jsonText(review.Effects), "Membership "+admin.member.owner()+" decides") {
		t.Fatalf("reviewer missing from preview: %+v", review.Effects)
	}
	if strings.Contains(mustMarshalString(review.Effects), "tickets / 42") {
		t.Fatal("request exposed the fixed report definition")
	}
	hs := &HttpService{}
	hs.Store(s)
	ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(routePermissionRequests, hs.permissionRequestHTTP(ah))
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, workspaceAccessFixtureClaims()).SignedString([]byte(accountsTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	request := func(account string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, routeAccounts+"/"+account+"/access/requests",
			strings.NewReader(mustMarshalString(map[string]any{"draft": review.Draft, "review": review.Review})))
		req.Header.Set("Authorization", "Bearer "+token)
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, req)
		if recorder.Code != status {
			t.Fatalf("request = %d %s, want %d", recorder.Code, recorder.Body.String(), status)
		}
		return recorder.Body.String()
	}
	request(f.finance.account(), http.StatusNotFound)
	var receipt map[string]string
	if err := json.Unmarshal([]byte(request(f.ops.account(), http.StatusOK)), &receipt); err != nil {
		t.Fatal(err)
	}
	id := receipt["id"]
	row, err := s.approvalRow(ctx, id)
	if err != nil || row == nil || stringMapValue(row, "owner_id") != admin.member.owner() {
		t.Fatalf("wrong approver: %+v, %v", row, err)
	}
	details := stringMapValue(row, "preview_json")
	if !strings.Contains(details, "tickets / 42") || !strings.Contains(details, "Membership "+f.ops.owner()) ||
		strings.Count(details, "Access added") != 1 || strings.Contains(details, "You can open") {
		t.Fatalf("incomplete or confusing admin preview: %s", details)
	}
	hash := stringMapValue(row, "hash")
	if _, err := s.decideApproval(ctx, id, "approve", hash); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("requester could decide: %v", err)
	}
	if got, err := s.decideApproval(adminCtx, id, "approve", hash); err != nil || got["status"] != approvalStatusExecuted {
		t.Fatalf("decision: %+v, %v", got, err)
	}
	grants, err := d.listPermissions(ctx, permissionMemberActor(f.ops), "")
	if err != nil || len(grants) != 1 || grants[0].Report != r.ID || grants[0].Recipient != f.ops.MembershipID {
		t.Fatalf("wrong recipient or report: %+v, %v", grants, err)
	}
}

func TestPermissionsAgentInboxRequiresCurrentAdmin(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := permissionsAgent{s: s}
	_, review, err := p.PermissionTool(withAgentCaller(ctx), "simulate_permissions",
		json.RawMessage(`{"kind":"profile_source","profile":"Ops","source":"app","action":"read","purpose":"Read only during dispatch"}`))
	if err != nil || review == nil || review.Review == "" {
		t.Fatalf("preview = %+v, %v", review, err)
	}
	id, err := s.requestPermissionApproval(ctx, review.Draft, review.Review)
	if err != nil {
		t.Fatal(err)
	}
	check := func(ctx context.Context, want int) {
		t.Helper()
		rows, err := s.nativeReviews(ctx, "", "approval_"+id)
		if err != nil || len(rows) != want {
			t.Errorf("Inbox exposed %d reviews, want %d, err %v", len(rows), want, err)
		}
		rows, err = s.listApprovals(ctx)
		if err != nil || len(rows) != want {
			t.Errorf("approvals exposed %d reviews, want %d, err %v", len(rows), want, err)
		}
	}
	check(ctx, 1)
	check(withAgentCaller(ctx), 0)
	d := s.workspaceDirectory
	if _, err := d.setMember(ctx, caller.member.ID, caller.principal.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	updated, err := d.grant(ctx, caller.member.owner(), caller.member.account())
	if err != nil {
		t.Fatal(err)
	}
	ctx = s.workspaceContext(t.Context(), updated.principal, updated.member)
	check(ctx, 0)
	row, err := s.approvalRow(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.decideApproval(ctx, id, "approve", stringMapValue(row, "hash")); !errors.Is(err, errApprovalNotFound) {
		t.Fatalf("demoted reviewer decided the request: %v", err)
	}
}

func TestPermissionsAgentJobCheckShowsScopeWithoutDraft(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	p := permissionsAgent{s: s}
	for _, kind := range []string{"operation", "record"} {
		in := permissionIntent{Kind: kind, Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}}
		_, review, err := p.PermissionTool(withAgentCaller(ctx), "plan_permissions", json.RawMessage(mustMarshalString(in)))
		if err != nil || review == nil || review.Review != "" || review.Draft != nil {
			t.Fatalf("%s check = %+v, %v", kind, review, err)
		}
		effects := jsonText(review.Effects)
		if !strings.Contains(effects, "app / orders / 1. Fields: status.") || strings.Contains(effects, "open") {
			t.Errorf("%s check must name the scope and omit the value: %s", kind, effects)
		}
		if strings.Contains(effects, "Already available") != (kind == "record") {
			t.Errorf("misleading evidence level for %s: %s", kind, effects)
		}
	}
}

func TestPermissionsAgentSavedBotAccess(t *testing.T) {
	f := newShareFixture(t)
	ctx := f.scoped(t, f.manager)
	const instructions = "Private instructions about dispatch"
	profile := addProfile(t, newArtifactControlPlane(f.svc), ctx, "Dispatch", instructions)
	p := permissionsAgent{s: f.svc}
	inspect := func(ctx context.Context, name string) (any, error) {
		raw := json.RawMessage(mustMarshalString(permissionIntent{Kind: "bot", Person: name}))
		result, _, err := p.PermissionTool(withAgentCaller(ctx), "inspect_permissions", raw)
		return result, err
	}
	for _, name := range []string{"Dispatch", stringMapValue(profile, "id")} {
		result, err := inspect(ctx, name)
		if err != nil || !strings.Contains(jsonText(result), "interactive chat capabilities") || strings.Contains(jsonText(result), instructions) {
			t.Errorf("bot access for %q = %+v, %v", name, result, err)
		}
		if result, err := inspect(f.scoped(t, f.reader), name); err == nil || result != nil {
			t.Errorf("another member could inspect the private bot by %q: %+v", name, result)
		}
	}
}

func TestPermissionsAgentLeadToInboxDraft(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	thread, err := s.createThread(ctx, threadSpec{Title: "Access handover"})
	if err != nil {
		t.Fatal(err)
	}
	model := &leadModelClient{responses: []ax.Value{
		leadCode(`console.log(await simulate_permissions({input:'{"kind":"profile_source","profile":"Read","source":"app","action":"exclude","purpose":"Retire access"}'}))`),
		leadCode(`final("Prepared a review.")`),
		leadAnswers("Review the proposed change."),
	}}
	worker := &statelessWorker{}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	lead, err := newGraphJinLeadRunner(s, agentConfigFromService(s.conf()), worker)
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Instruction: "What would happen if we removed app access from everyone on Read?"}
	run, err := s.prepareThreadRunWith(ctx, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, lead, "", time.Now())(nil)
	if err != nil || !resp.PermissionContext || len(resp.PermissionReviews) != 1 || len(worker.requests) != 0 {
		t.Fatalf("private Lead response = %+v, %v, worker calls = %d", resp, err, len(worker.requests))
	}
	if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 {
		t.Fatalf("chat submitted a review: %+v, %v", approvals, err)
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", messageStoreFields).Where(gql.Eq("run_id", run.runID), gql.Eq("role", "assistant")))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	saved := rows[0]
	threadID := stringMapValue(thread, "id")
	call := permissionChatClient(t, s, threadID, stringMapValue(saved, "id"))
	if v := call(ctx, "", 200); v.Status != "draft" || v.Review == nil || !v.Review.CanDecide || v.Approval != nil {
		t.Fatal("draft", jsonText(v))
	}
	if v := call(f.scoped(t, f.reader), "", 404); v.Review != nil || v.Approval != nil {
		t.Fatal("shared reader saw private proposal", jsonText(v))
	}
	if v := call(ctx, `{"draft":{"kind":"remove_profile"}}`, 400); v.Approval != nil {
		t.Fatal("accepted a replacement draft", jsonText(v))
	}
	pending := call(ctx, `{}`, 200)
	if pending.Status != approvalStatusPending || pending.Approval == nil || pending.Review == nil {
		t.Fatal("pending", jsonText(pending))
	}
	approvalID := stringMapValue(pending.Approval, "id")
	if reloaded := call(ctx, "", 200); stringMapValue(reloaded.Approval, "id") != approvalID {
		t.Fatal("lost receipt on reload", jsonText(reloaded))
	}
	if retried := call(ctx, `{}`, 200); stringMapValue(retried.Approval, "id") != approvalID {
		t.Fatal("changed receipt on retry", jsonText(retried))
	}
	if _, err = s.decideApproval(ctx, approvalID, "approve", "stale"); !errors.Is(err, errApprovalStale) {
		t.Fatal("accepted a stale approval", err)
	}
	decision, err := s.decideApproval(ctx, approvalID, "approve", stringMapValue(pending.Approval, "hash"))
	if err != nil || decision["status"] != approvalStatusExecuted {
		t.Fatal(decision, err)
	}
	current := f.scoped(t, f.manager)
	if v := call(current, "", 200); v.Status != approvalStatusExecuted || v.Review != nil || v.Approval != nil {
		t.Fatal("receipt failed to survive the permission revision or exposed a stale draft", jsonText(v))
	}
	if result := jsonText(s.documentMessageRow(current, saved)); !strings.Contains(result, `"resume":true`) || strings.Contains(result, resp.PermissionReviews[0].Review) || strings.Contains(result, resp.Answer) {
		t.Fatal("reload did not keep just the card reference", result)
	}
	account, owner := workAccountID(current), f.owner.owner()
	notice, err := s.notificationForOwner(current, notificationID(owner, account, "access-decision:"+approvalID), owner, account)
	if err != nil || stringMapValue(notice, "link") != chatArtifactURL(threadID, int64MapValue(saved, "seq")) {
		t.Fatal("Inbox decision did not link to its original message", notice, err)
	}
}

func permissionChatClient(t *testing.T, s *graphjinService, thread, message string) func(context.Context, string, int) permissionChatView {
	t.Helper()
	h := &HttpService{}
	h.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routePermissionRequests+"/chat", h.permissionRequestHTTP(nil))
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	query := url.Values{"thread": {thread}, "message": {message}, "slot": {"0"}}.Encode()
	return func(ctx context.Context, body string, status int) permissionChatView {
		t.Helper()
		path := routeAccounts + "/" + workAccountID(ctx) + "/access/requests/chat?" + query
		response := shareRequest(mux, ctx, path, body)
		var view permissionChatView
		if response.Code != status || json.Unmarshal(response.Body.Bytes(), &view) != nil {
			t.Fatal(response.Code, response.Body.String())
		}
		return view
	}
}

func TestPermissionsAgentPrivateFollowUp(t *testing.T) {
	exercisePrivatePermissionFollowUp(t)
}

func exercisePrivatePermissionFollowUp(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	thread, err := s.createThread(ctx, threadSpec{Title: "Dispatch"})
	if err != nil {
		t.Fatal(err)
	}
	id := stringMapValue(thread, "id")
	const secret = "Private dispatch assignment"
	firstTurn := func() {
		t.Helper()
		req := gjagent.Request{Instruction: "Explain the access decision"}
		run, err := s.prepareThreadRunWith(ctx, id, &req, threadRunOptions{Interactive: true})
		if err != nil {
			t.Fatal(err)
		}
		runner := runnerFunc(func(c context.Context, req gjagent.Request) (gjagent.Response, error) {
			c = withAgentCaller(c)
			tools := (leadRunner{service: s}).permissionTools(c, req)
			if tools == nil {
				t.Fatal("ordinary private web conversation has no permissions tools")
			}
			if req.PermissionHistory || strings.Contains(jsonText(req.History), secret) {
				t.Fatal("ordinary conversation received the previous private answer")
			}
			if _, _, err := tools.PermissionTool(c, "inspect_permissions", json.RawMessage(`{"kind":"previous"}`)); err == nil {
				t.Fatal("first turn unexpectedly found private history")
			}
			return gjagent.Response{Status: gjagent.StatusAnswered, Answer: secret, PermissionContext: true}, nil
		})
		resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
		if err != nil || resp.Answer != secret || !resp.PermissionContext {
			t.Errorf("private turn = %+v, %v", resp, err)
		}
		events, err := s.runEventsAfter(ctx, run.runID, 0)
		if err != nil || strings.Contains(jsonText(events), secret) {
			t.Errorf("private reply appeared in replay: %v", err)
		}
	}
	firstTurn()
	// Exercise the actual lead, including a subsequent ordinary lookup in
	// this same thread. Only the explicit follow-up may receive the reply.
	turn := func(prompt string, steps []ax.Value, private bool) {
		t.Helper()
		model := &leadModelClient{responses: steps}
		worker := &statelessWorker{answers: map[string]string{"Count orders": "There are two orders."}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		lead, err := newGraphJinLeadRunner(s, agentConfigFromService(s.conf()), worker)
		if err != nil {
			t.Fatal(err)
		}
		req := gjagent.Request{Instruction: prompt}
		run, err := s.prepareThreadRunWith(ctx, id, &req, threadRunOptions{Interactive: true})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, lead, "", time.Now())(nil)
		if err != nil || resp.PermissionContext != private || resp.Status != gjagent.StatusAnswered {
			t.Fatalf("turn failed: %+v, %v", resp, err)
		}
		if len(model.requests) == 0 || strings.Contains(model.requests[0], secret) ||
			strings.Contains(strings.Join(model.requests, " "), secret) != private ||
			(private && len(worker.requests) != 0) || (!private && len(worker.requests) != 1) ||
			strings.Contains(jsonText(worker.requests), secret) {
			t.Fatalf("wrong visibility for private=%t, worker calls=%d", private, len(worker.requests))
		}
	}
	turn("What did that access decision say?", []ax.Value{
		leadCode(`console.log(await inspect_permissions({input:'{"kind":"previous"}'}))`),
		leadCode(`final("Read the earlier decision")`), leadAnswers(secret),
	}, true)
	turn("How many orders are there?", []ax.Value{leadAsks("Count orders"), leadAnswers("There are two orders.")}, false)
	req := gjagent.Request{Instruction: "Repeat the previous reply"}
	run, err := s.prepareThreadRun(ctx, id, &req) // Same web thread reached through MCP.
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(jsonText(req.History), secret) {
		t.Error("non-console turn received private permission history")
	}
	if (leadRunner{service: s}).permissionTools(withRunThread(ctx, id, run.runID), req) != nil {
		t.Error("non-console turn received the permissions tools")
	}
}

func TestPermissionsAgentRejectsDroppedConstraints(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	p := permissionsAgent{s: s}
	for _, test := range []struct{ tool, intent string }{
		{"simulate_permissions", `{"kind":"profile_source","profile":"Ops","source":"app","action":"read","purpose":"temporary","limit":1}`},
		{"simulate_permissions", `{"kind":"profile_source","profile":"Ops","source":"app","action":"read","purpose":"temporary","expires_at":"2030-01-01T00:00:00Z"}`},
		{"simulate_permissions", `{"kind":"profile_source","profile":"Ops","source":"app","action":"read","person":"123","purpose":"Just this one person"}`},
		{"simulate_permissions", `{"kind":"profile","profile":"Ops","person":"1","duration_minutes":60}`},
		{"plan_permissions", `{"kind":"temporary","limit":1,"duration_minutes":60,"expires_at":"2030-01-01T00:00:00Z"}`},
		{"plan_permissions", `{"kind":"record","duration_minutes":-1}`},
		{"plan_permissions", `{"kind":"operation","source":"app","table":"orders","fields":["status"],"action":"update"}`},
		{"plan_permissions", `{"kind":"record","source":"app","table":"orders","record":"1","fields":["status"],"action":"delete"}`},
	} {
		if _, review, err := p.PermissionTool(withAgentCaller(ctx), test.tool, json.RawMessage(test.intent)); err == nil || review != nil {
			t.Errorf("accepted unsupported constraints: %s", test.intent)
		}
	}
}

func TestPermissionsAgentInboxChangeMatchesPreview(t *testing.T) {
	_, s, ctx, a := newPermissionOwner(t)
	scope := recordScope{Source: "app", Table: "orders", Record: "1", Fields: []string{"status"}}
	draft := permissionCommand{Action: "delegate", Scope: &scope, Name: "Order", Limit: 1, Expires: time.Now().Add(time.Hour).Unix()}
	read := applyPermission(t, s, ctx, a, draft)
	scope.From, scope.To = "open", "closed"
	write := applyPermission(t, s, ctx, a, draft)
	p := permissionsAgent{s: s}
	_, review, err := p.PermissionTool(withAgentCaller(ctx), "simulate_permissions",
		json.RawMessage(`{"kind":"profile_source","profile":"Ops","source":"app","action":"read","purpose":"Finish dispatch handover"}`))
	if err != nil || review == nil || review.Review == "" {
		t.Fatalf("preview = %+v, %v", review, err)
	}
	for _, want := range []string{"Standing change", "no end date", "Write eligibility removed", "Work that stops", "1 bounded task"} {
		if !strings.Contains(jsonText(review.Effects), want) {
			t.Errorf("missing %q in effects %+v", want, review.Effects)
		}
	}
	id, err := s.requestPermissionApproval(ctx, review.Draft, review.Review)
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := s.nativeReviews(ctx, "", "approval_"+id)
	if err != nil || len(inbox) != 1 {
		t.Fatal(inbox, err)
	}
	detail := inbox[0]["detail"].(map[string]any)
	if detail["variables"] != nil || !strings.Contains(jsonText(detail["preview"]), "Finish dispatch handover") {
		t.Fatal("unreviewable Inbox entry", detail)
	}
	result, err := s.reviewDecision(ctx, "", reviewCommand{ID: "approval_" + id, Action: "approve", Version: stringMapValue(inbox[0], "version")})
	if err != nil || stringMapValue(mapFromAny(result["detail"]), "status") != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	d := s.workspaceDirectory
	for _, g := range []permissionView{read, write} {
		current, err := d.permission(ctx, d.db, a.account, g.ID)
		if err != nil || current.Invalidated != (g.ID == write.ID) {
			t.Fatal("change diverged from preview", current, err)
		}
	}
	history, err := d.accessHistory(ctx, a.account, 0, 1)
	if err != nil || len(history) != 1 || history[0].Comment != "Finish dispatch handover" {
		t.Fatal("missing purpose", history, err)
	}
}

const reportPanelQuestion = "Give Casey the Ticket status report for one hour and one use. Keep the profile unchanged."

func enrollReportContact(t *testing.T, f workspaceAccessFixture, email string) workspaceMembership {
	t.Helper()
	s, ctx := f.service, t.Context()
	login, err := s.accounts.create(ctx, email, inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	p, err := d.register(ctx, s.localPrincipal(login))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.setMember(ctx, f.ops.ID, p.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	ms, err := d.memberships(ctx, p)
	if err != nil || len(ms) != 1 {
		t.Fatal(ms, err)
	}
	return ms[0]
}

func TestPermissionsAgentPanel(t *testing.T) {
	checkReportPanel(t, gjagent.Config{WriteApproval: gjagent.WriteApprovalRequired}, true)
}

func checkReportPanel(t *testing.T, cfg gjagent.Config, scripted bool) {
	t.Helper()
	f, _, report := permissionReportFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	s.conf().Core.Mode = modeAgentic
	s.conf().Agent = cfg
	casey := enrollReportContact(t, f, "casey@example.test")
	if _, err := d.setMember(t.Context(), f.ops.ID, f.principal.id, "admin", 0); err != nil {
		t.Fatal(err)
	}
	f.ops.Role = "admin"
	ctx := f.scope(t.Context(), f.ops)
	login := context.WithValue(externalWorkspaceContext(t, s, workspaceAccessFixtureClaims()), workspaceRequestedKey{}, f.ops.ID)
	h := &HttpService{}
	h.Store(s)
	if scripted {
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`console.log(await plan_permissions({input:'{"kind":"temporary","person":"Casey","report":"Ticket status","limit":1,"duration_minutes":60,"purpose":"Check ticket status once"}'}))`),
			leadCode(`final("Review one open.")`),
			leadAnswers("Review one open."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	}
	before, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	w := shareRequest(h.Agent(nil), login, routeAgent, jsonText(map[string]any{"instruction": reportPanelQuestion, "permissions_only": true}))
	var r gjagent.Response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatalf("access panel HTTP %d: %.260s", w.Code, w.Body.String())
	}
	t.Logf("elapsed=%s status=%s question=%q answer=%q cards=%d", time.Since(start).Round(time.Millisecond), r.Status, reportPanelQuestion, r.Answer, len(r.PermissionReviews))
	in := livePermissionDraft(t, r)
	expires, err := time.Parse(time.RFC3339, in.Expires)
	if err != nil || expires.Unix() < start.Unix()+3600 || expires.Unix() > time.Now().Unix()+3600 || in.Person != "casey@example.test" || in.Report != report.ID || in.Kind != "temporary" || in.Limit != 1 || in.Reviewer != "" || in.Minutes != 0 {
		t.Fatalf("wrong report, recipient or bounds: %+v", in)
	}
	if approvals, err := s.listApprovals(ctx); err != nil || len(approvals) != 0 {
		t.Fatal("unexpected approval before submission", err)
	}
	card := r.PermissionReviews[0]
	if !card.CanDecide || !strings.Contains(card.Title, "Ticket status") || !strings.Contains(jsonText(card.Effects), "casey@example.test") {
		t.Fatalf("incomplete preview: %+v", card)
	}
	submit := shareRequest(h.permissionRequestHTTP(nil), login, routePermissionRequests, jsonText(map[string]any{"draft": card.Draft, "review": card.Review}))
	var receipt struct{ ID string }
	if submit.Code != http.StatusOK || json.Unmarshal(submit.Body.Bytes(), &receipt) != nil || receipt.ID == "" {
		t.Fatalf("submission %d: %.240s", submit.Code, submit.Body.String())
	}
	current := func() []permission {
		rows, err := d.listPermissions(ctx, permissionMemberActor(casey), "")
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if len(current()) != 0 {
		t.Fatal("access before the human decision")
	}
	path := routeAgentApprovals + "/" + receipt.ID
	approvals := h.AgentApprovals(nil, nil)
	pending := shareRequest(approvals, login, path, "")
	var request struct {
		ID, Hash, Status string
		Summary          struct{ Text string }
		Preview          struct {
			Kind    string
			Effects []gjagent.PermissionEffect
		}
	}
	if pending.Code != http.StatusOK || json.Unmarshal(pending.Body.Bytes(), &request) != nil ||
		request.ID != receipt.ID || request.Hash == "" || request.Status != "pending" || request.Summary.Text != card.Title ||
		request.Preview.Kind != "permissions" || jsonText(request.Preview.Effects) != jsonText(card.Effects) {
		t.Fatalf("Inbox does not match preview %d: %.400s", pending.Code, pending.Body.String())
	}
	decide := shareRequest(approvals, login, path, jsonText(map[string]string{"decision": "approve", "hash": request.Hash}))
	var result struct{ Status string }
	if decide.Code != http.StatusOK || json.Unmarshal(decide.Body.Bytes(), &result) != nil || result.Status != approvalStatusExecuted {
		t.Fatalf("decision %d: %.240s", decide.Code, decide.Body.String())
	}
	grants := current()
	after, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil || before.Version != after.Version || len(grants) != 1 || grants[0].Limit != 1 || grants[0].Report != report.ID || grants[0].Expires != expires.Unix() {
		t.Fatal("incorrect result", grants, err)
	}
	if scripted {
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("private answer could be cached")
		}
		// Neither the original guess nor the single verification retry can
		// assert access without successful tool evidence.
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`final("You have full access.")`), leadAnswers("You have full access."),
			leadCode(`final("You still have full access.")`), leadAnswers("You still have full access."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		for _, other := range []map[string]any{{"thread_id": "thread"}, {"task_id": "task"}, {"context": map[string]string{"data": "private"}}} {
			other["instruction"], other["permissions_only"] = reportPanelQuestion, true
			if res := shareRequest(h.Agent(nil), login, routeAgent, jsonText(other)); res.Code != http.StatusBadRequest {
				t.Fatalf("accepted mixed context %v: %d", other, res.Code)
			}
		}
		res := shareRequest(h.Agent(nil), login, routeAgent, jsonText(map[string]any{"instruction": "Can I read anything?", "permissions_only": true}))
		var unverified gjagent.Response
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &unverified) != nil ||
			unverified.Status != gjagent.StatusNeedsClarification || !strings.Contains(unverified.Answer, "verify access") {
			t.Fatalf("accepted an answer without evidence %d %.250s", res.Code, res.Body.String())
		}
		enrollReportContact(t, f, "casey@second.test")
		admin, err := d.grant(ctx, f.ops.owner(), f.ops.account())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.permissionContact(ctx, admin, "Casey"); !errors.Is(err, errPermissionContact) {
			t.Fatal("ambiguous recipient accepted", err)
		}
	}
}

func TestPermissionsAgentSourceRemovalCannotRetireProfile(t *testing.T) {
	_, s, ctx, _ := newPermissionOwner(t)
	tool := permissionsAgent{s: s, instruction: "We are retiring the ‘app’ source from Ops. Who loses access?"}
	raw := json.RawMessage(`{"kind":"remove_profile","profile":"Ops","purpose":"Retire the source"}`)
	if _, card, err := tool.PermissionTool(withAgentCaller(ctx), "simulate_permissions", raw); !errors.Is(err, errProfileScope) || card != nil {
		t.Fatalf("unsafe retirement %v %v", card, err)
	}
	tool.instruction = "Retire the entire Ops profile after handover."
	if _, card, err := tool.PermissionTool(withAgentCaller(ctx), "simulate_permissions", raw); err != nil || card == nil || card.Review == "" {
		t.Fatalf("explicit retirement missing %v %v", card, err)
	}
}

func TestPermissionsAgentTransfer(t *testing.T) {
	checkTransferPanel(t, gjagent.Config{WriteApproval: gjagent.WriteApprovalRequired}, true)
}

func checkTransferPanel(t *testing.T, cfg gjagent.Config, scripted bool) {
	t.Helper()
	f, _, _ := permissionReportFixture(t)
	s, d := f.service, f.service.workspaceDirectory
	s.conf().Core.Mode = modeAgentic
	s.conf().Agent = cfg
	casey := enrollReportContact(t, f, "casey@example.test")
	if _, err := d.setMember(t.Context(), f.ops.ID, f.principal.id, "admin", 0); err != nil {
		t.Fatal(err)
	}
	f.ops.Role = "admin"
	policy, err := d.currentPolicy(t.Context(), f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := casey.owner()
	policy.Assignments[id] = "support"
	policy.Labels = append(policy.Labels, workspaceAccessLabel{ID: "finance", Name: "Finance", Role: "user", Sources: map[string]bool{}})
	policy.Teams = append(policy.Teams, workspaceTeam{ID: "escalations", Name: "Escalations",
		Members: map[string]workspaceTeamRights{id: {Review: true, Publish: true}, f.ops.owner(): {Review: true}}})
	before, err := d.savePolicy(t.Context(), f.ops.ID, 0, policy)
	if err != nil {
		t.Fatal(err)
	}
	ctx := f.scope(t.Context(), f.ops)
	login := context.WithValue(externalWorkspaceContext(t, s, workspaceAccessFixtureClaims()), workspaceRequestedKey{}, f.ops.ID)
	h := &HttpService{}
	h.Store(s)
	if scripted {
		model := &leadModelClient{responses: []ax.Value{
			leadCode(`console.log(await simulate_permissions({input:'{"kind":"profile","person":"Casey","profile":"Finance","team":"Escalations","remove_right":"review","purpose":"Transfer to Finance"}'}))`),
			leadCode(`final("Review the transfer.")`), leadAnswers("Review the transfer."),
		}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	}
	const question = "Move Casey to Finance. Remove the Escalations review right, keep Casey on that team and save."
	start := time.Now()
	w := shareRequest(h.Agent(nil), login, routeAgent, jsonText(map[string]any{"instruction": question, "permissions_only": true}))
	var r gjagent.Response
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatalf("transfer HTTP %d: %.260s", w.Code, w.Body.String())
	}
	t.Logf("elapsed=%s status=%s question=%q answer=%q cards=%d", time.Since(start).Round(time.Millisecond), r.Status, question, r.Answer, len(r.PermissionReviews))
	in := livePermissionDraft(t, r)
	card := r.PermissionReviews[0]
	if in.Kind != "profile" || in.Person != "casey@example.test" || in.Profile == nil || !strings.EqualFold(*in.Profile, "Finance") ||
		!strings.EqualFold(in.Team, "Escalations") || in.RemoveRight != "review" || !strings.Contains(jsonText(card.Effects), "stays on Escalations") ||
		!strings.Contains(jsonText(card.Effects), "Escalations publisher") {
		t.Fatalf("wrong transfer: %+v", card)
	}
	if scripted {
		tool := permissionsAgent{s: s}
		for _, invalid := range []string{
			`{"kind":"profile","person":"Casey","profile":"Finance","team":"Escalations"}`,
			`{"kind":"profile","person":"Casey","profile":"Finance","team":"Missing","remove_right":"review"}`,
			`{"kind":"profile","person":"Casey","profile":"Finance","team":"Escalations","remove_right":"all"}`,
		} {
			if _, proposal, err := tool.PermissionTool(withAgentCaller(ctx), "simulate_permissions", json.RawMessage(invalid)); err == nil || proposal != nil {
				t.Fatalf("accepted partial transfer %v %v", proposal, err)
			}
		}
	}
	approval, err := s.requestPermissionApproval(ctx, card.Draft, card.Review)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := d.currentPolicy(ctx, f.ops.ID); err != nil || p.Version != before.Version {
		t.Fatal("transfer applied before human decision", err)
	}
	row, err := s.approvalRow(ctx, approval)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := s.decideApproval(ctx, approval, "approve", stringMapValue(row, "hash")); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	after, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil || after.Assignments[id] != "finance" {
		t.Fatal("transfer not applied", err)
	}
	for _, team := range after.Teams {
		if team.ID == "escalations" && team.Members[id] == (workspaceTeamRights{Publish: true}) && team.Members[f.ops.owner()].Review {
			return
		}
	}
	t.Fatal("team membership, publishing or other reviewers changed")
}
