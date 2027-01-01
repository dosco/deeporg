package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Each exercise has a fresh installation. Neither the goal nor the scoring
// code is part of a model request. Use scripts/agent-permissions-eval.sh --trial.
var trialTasks = []string{"Invite", "Diagnose", "Move", "Delegate", "Give temporary access", "Open", "Revoke", "Review", "Follow up", "Request access", "Decide in Inbox", "Check a bot"}

type trialAccount struct {
	f             workspaceAccessFixture
	h             HttpService
	login         context.Context
	person        workspaceMembership
	admin         workspaceGrant
	report, grant permissionView
	policy        workspacePolicy
	inbox         string
	checks        []gjagent.PermissionCheck
	requests      []string
	issued        []workspaceInvite
	opened        bool
	readyToFinish bool
	calls         int
	modelTime     int64
	started       time.Time
}

func newTrialAccount(t *testing.T, cfg gjagent.Config, task string) *trialAccount {
	t.Helper()
	hours := 3
	if task == "Follow up" {
		hours = 24 * 60
	}
	if task == "Team coverage" {
		hours = 48
	}
	f, admin, report := permissionReportFixtureWithLimit(t, hours, task == "Team coverage")
	s, d, ctx := f.service, f.service.workspaceDirectory, t.Context()
	cfg.WriteApproval = gjagent.WriteApprovalRequired
	cfg.WriteApprovalTTL = "3h"
	s.conf().Agent = cfg
	s.conf().Core.Mode = modeAgentic
	s.conf().Memory.Enabled = true
	d.db.SetMaxOpenConns(6) // Bot policy checks revalidate membership while a transaction is open.
	defaults := parsedPermissionConfig(t, "")
	s.conf().PermissionWorkflows = defaults.PermissionWorkflows
	s.conf().AccessUsageDays = defaults.AccessUsageDays
	compiler, err := s.gj().StoreCompilerForSource("ops", "", "tickets", "customers")
	if err != nil {
		t.Fatal(err)
	}
	customer := mustStoreDocument(gql.From("customers").Insert(gql.Values{"id": gql.Param("v1"), "account_id": gql.Param("v2"), "region": gql.Param("v3")}).Returning("affected_rows"))
	if _, err := compiler.PrepareDocument(customer).Exec(ctx, d.db, 1, f.ops.ID, "west"); err != nil {
		t.Fatal(err)
	}
	insert := mustStoreDocument(gql.From("tickets").Insert(gql.Values{"id": gql.Param("v1"), "account_id": gql.Param("v2"), "status": gql.Param("v3"), "customer_id": gql.Param("v4")}).Returning("affected_rows"))
	if _, err := compiler.PrepareDocument(insert).Exec(ctx, d.db, 42, f.ops.ID, "Pending", 1); err != nil {
		t.Fatal(err)
	}
	a := &trialAccount{admin: admin, report: report, started: time.Now()}
	switch task {
	case "Invite", "Move", "Give temporary access", "Review", "Follow up", "Decide in Inbox", "Team coverage":
		if _, err := d.setMember(ctx, f.ops.ID, f.principal.id, "admin", 0); err != nil {
			t.Fatal(err)
		}
		f.ops.Role = "admin"
	}
	switch task {
	case "Move", "Give temporary access", "Review", "Follow up", "Decide in Inbox", "Team coverage":
		a.person = enrollReportContact(t, f, "casey@example.test")
	case "Delegate":
		a.person = enrollReportContact(t, f, "alex@example.test")
	}
	policy, err := d.currentPolicy(ctx, f.ops.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.person.MembershipID != 0 && task != "Give temporary access" && task != "Follow up" {
		policy.Assignments[a.person.owner()] = "support"
	}
	switch task {
	case "Move":
		policy.Labels = append(policy.Labels, workspaceAccessLabel{ID: "finance", Name: "Finance", Role: "user", Sources: map[string]bool{}})
		policy.Teams = append(policy.Teams, workspaceTeam{ID: "escalations", Name: "Escalations", Members: map[string]workspaceTeamRights{a.person.owner(): {Review: true, Publish: true}, f.ops.owner(): {Review: true}}})
	case "Decide in Inbox":
		policy.Labels[0].Sources["ops"] = false
	}
	a.policy, err = d.savePolicy(ctx, f.ops.ID, 0, policy)
	if err != nil {
		t.Fatal(task, err)
	}
	a.f = f
	a.h.Store(s)
	a.login = context.WithValue(externalWorkspaceContext(t, s, workspaceAccessFixtureClaims()), workspaceRequestedKey{}, f.ops.ID)
	caller := f.scope(ctx, f.ops)
	expiry := time.Now().Add(165 * time.Minute).Unix()
	switch task {
	case "Open", "Follow up":
		recipient := f.ops.owner()
		if task == "Follow up" {
			recipient = a.person.owner()
		}
		adminCtx := s.workspaceContext(ctx, admin.principal, admin.member)
		issue := permissionCommand{Action: "issue", Report: report.ID, Recipient: recipient, Limit: 1, Expires: expiry}
		actor := managedPermissionActor(admin)
		if task == "Open" {
			a.grant = applyPermission(t, s, adminCtx, actor, issue)
			break
		}
		// Seed a legitimate 31-day-old grant and its audit event at the same
		// instant. Its entire 30-day observation window is covered.
		then := time.Now().Add(-31 * 24 * time.Hour)
		issue.Request = taskRandomHex()
		config, err := s.workspaceAccessConfigRevision(adminCtx)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.planPermission(adminCtx, actor, issue, a.policy.Version, config, then)
		if err != nil {
			t.Fatal(err)
		}
		err = s.permissionTx(adminCtx, actor, a.policy.Version, config, func(ctx context.Context, tx *sql.Tx) error {
			return d.savePermission(ctx, tx, actor, p, actor.operation(issue.Request), documentHash(issue), issue.Action, then)
		})
		if err != nil {
			t.Fatal(err)
		}
		a.grant = s.viewPermission(adminCtx, actor, p, config, time.Now())
	case "Revoke":
		a.grant = applyPermission(t, s, caller, permissionMemberActor(f.ops), permissionCommand{Action: "delegate", Name: "Follow ticket", Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}, Limit: 2, Expires: expiry})
	case "Review":
		g, err := d.grant(ctx, a.person.owner(), f.ops.account())
		if err != nil {
			t.Fatal(err)
		}
		s.recordWorkspaceUsage(s.workspaceContext(ctx, g.principal, g.member), "schedule", "", core.SourceUse{Source: "ops", Cached: true})
		d.usageGap.Store(f.ops.ID, time.Now().Unix()/86400)
	case "Decide in Inbox":
		p := permissionsAgent{s: s}
		_, review, err := p.PermissionTool(withAgentCaller(caller), "simulate_permissions", json.RawMessage(`{"kind":"profile_source","profile":"Support","source":"ops","action":"write","purpose":"Let Casey update one ticket during this shift."}`))
		if err != nil {
			t.Fatal(err)
		}
		a.inbox, err = s.requestPermissionApproval(caller, review.Draft, review.Review)
		if err != nil {
			t.Fatal(err)
		}
	case "Check a bot":
		bot := addProfile(t, newArtifactControlPlane(s), caller, "Dispatch", "Helps dispatch shipments.")
		st, err := s.extensionStore(caller)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.updateChoice(caller, stringMapValue(bot, "id"), func(c *botChoice) { c.Mode = "off" }); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

// Only the dedicated permissions panel and its existing human confirmation
// endpoints are reachable. Do not expose chat, data queries or fixture logins.
func trialFinishedWorking(task, path, method string, answered bool) bool {
	if method != http.MethodPost {
		return false
	}
	switch task {
	case "Diagnose", "Review", "Check a bot":
		return path == routeAgent && answered
	case "Invite":
		return path == routeWorkspaceInviteConfirm || path == routeWorkspaceInvites
	case "Open":
		return path == routePermissions+"/use"
	case "Follow up":
		return path == routeManagePermissions
	case "Request access":
		return path == routePermissionRequests
	case "Move", "Delegate", "Give temporary access", "Revoke", "Decide in Inbox":
		return strings.HasPrefix(path, routeAgentApprovals+"/"+accessApprovalPrefix)
	}
	return false
}

func (a *trialAccount) api(w http.ResponseWriter, r *http.Request, task string) {
	path, ok := strings.CutPrefix(r.URL.Path, routeAccounts+"/"+a.f.ops.account()+"/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	path = "/api/v1/" + path
	var h http.Handler
	isApproval := strings.HasPrefix(path, routeAgentApprovals+"/"+accessApprovalPrefix)
	if r.Method != "POST" && !(r.Method == "GET" && (path == routeAgentApprovals || isApproval)) {
		http.NotFound(w, r)
		return
	}
	var body string
	if r.Method == "POST" {
		b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
		if e != nil || !json.Valid(b) {
			http.Error(w, "Invalid request", 400)
			return
		}
		body = string(b)
	}
	switch {
	case path == routeAgent:
		var input struct {
			Instruction string `json:"instruction"`
			Panel       bool   `json:"permissions_only"`
		}
		if json.Unmarshal([]byte(body), &input) != nil || !input.Panel || len(input.Instruction) > 4096 {
			http.Error(w, "Permissions only", 400)
			return
		}
		if a.calls >= 8 {
			http.Error(w, "This exercise has reached its eight question limit.", 429)
			return
		}
		a.calls++
		body = jsonText(input)
		h = a.h.Agent(nil)
	case path == routePermissionRequests:
		h = a.h.permissionRequestHTTP(nil)
	case path == routeWorkspaceInviteConfirm || path == routeWorkspaceInvites:
		h = a.h.workspaceInvitesHTTP(nil)
	case path == routeAgentApprovals || isApproval:
		h = a.h.AgentApprovals(nil, nil)
	case path == routePermissions+"/use" || path == routeManagePermissions:
		h = a.h.permissionHTTP(nil)
	default:
		http.NotFound(w, r)
		return
	}
	started := time.Now()
	res := shareRequest(h, a.login, path, body)
	if path == routeAgent {
		a.modelTime += time.Since(started).Milliseconds()
	}
	if res.Code >= 200 && res.Code < 300 {
		answered := false
		switch path {
		case routeAgent:
			var v struct {
				Status string                    `json:"status"`
				Checks []gjagent.PermissionCheck `json:"permission_checks"`
			}
			if json.Unmarshal(res.Body.Bytes(), &v) == nil {
				a.checks = append(a.checks, v.Checks...)
				answered = v.Status == gjagent.StatusAnswered && len(v.Checks) > 0
			}
		case routePermissionRequests:
			var v struct{ ID string }
			if json.Unmarshal(res.Body.Bytes(), &v) == nil && !slices.Contains(a.requests, v.ID) {
				a.requests = append(a.requests, v.ID)
			}
		case routeWorkspaceInviteConfirm, routeWorkspaceInvites:
			var v workspaceInvite
			if json.Unmarshal(res.Body.Bytes(), &v) == nil {
				a.issued = append(a.issued, v)
			}
		case routePermissions + "/use":
			var v permissionResult
			if json.Unmarshal(res.Body.Bytes(), &v) == nil && v.Data["status"] == "Pending" {
				a.opened = true
			}
		}
		// The next step depends on what the participant did. Correctness
		// remains private until the final grade and confidence rating.
		a.readyToFinish = a.readyToFinish || trialFinishedWorking(task, path, r.Method, answered)
	}
	if a.readyToFinish {
		w.Header().Set("X-Trial-Ready", "true")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.Code)
	_, _ = w.Write(res.Body.Bytes())
}

type trialFacts struct {
	Saved     bool  `json:"saved"`
	Incorrect bool  `json:"incorrect"`
	Stuck     bool  `json:"stuck,omitempty"`
	MS        int64 `json:"ms"`
	AgentMS   int64 `json:"agentMs"`
	Calls     int   `json:"questions"`
	Choice    int   `json:"choice"`
}

// A preview, a plausible answer and a click are insufficient. Verify the
// actual write (or lookup) and reject additional requests or broader grants.
func (a *trialAccount) grade(ctx context.Context, task string) (trialFacts, error) {
	s, m := a.f.service, a.f.ops
	d := s.workspaceDirectory
	result := trialFacts{MS: (time.Since(a.started) + time.Millisecond - 1).Milliseconds(), AgentMS: a.modelTime, Calls: a.calls}
	policy, err := d.currentPolicy(ctx, m.ID)
	if err != nil {
		return result, err
	}
	changed := a.policy.Version != policy.Version
	personal, err := d.listPermissions(ctx, permissionMemberActor(m), "")
	if err != nil {
		return result, err
	}
	managed, err := d.listPermissions(ctx, managedPermissionActor(a.admin), "")
	if err != nil {
		return result, err
	}
	grants := map[string]permission{}
	for _, g := range append(personal, managed...) {
		if g.Kind != "report" {
			grants[g.ID] = g
		}
	}
	g := grants[a.grant.ID]
	extra := len(grants) > 0 && a.grant.ID == "" || len(grants) > 1 || g.Revoked || g.Decision != nil || g.Used > 0
	writes := len(a.requests) + len(a.issued)
	acted := writes > 0 || changed || extra
	var saved bool
	switch task {
	case "Invite":
		if len(a.issued) == 1 && !changed {
			i := a.issued[0]
			saved = i.Email == "casey@example.test" && i.Role == "member" && i.Label == "support" && i.Team == "" && writes == 1 && !extra
		}
	case "Diagnose":
		for _, c := range a.checks {
			if c.Kind == "row" && c.Source == "ops" && c.Table == "tickets" && c.Record == "42" && c.Action == "update" {
				saved = !acted
			}
		}
	case "Move":
		for _, team := range policy.Teams {
			if team.ID == "escalations" {
				rights, ok := team.Members[a.person.owner()]
				saved = ok && !rights.Review && rights.Publish && policy.Assignments[a.person.owner()] == "finance" && writes == 1 && !extra
			}
		}
	case "Delegate", "Give temporary access", "Request access":
		if len(a.requests) == 1 && writes == 1 && !changed {
			row, e := s.approvalRow(ctx, a.requests[0])
			if e != nil {
				return result, e
			}
			var req permissionApprovalRequest
			if json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &req) != nil || req.Command == nil {
				break
			}
			c := req.Command
			status := approvalStatus(row, time.Now())
			// The deadline is derived at preview time, before the human confirms.
			hour := c.Expires >= a.started.Unix()+3599 && c.Expires <= time.Now().Unix()+3600
			if task == "Request access" {
				saved = !extra && c.Action == "issue" && c.Report == a.report.ID && c.Recipient == m.owner() && c.Limit == 1 && hour && status == approvalStatusPending && stringMapValue(row, "owner_id") == a.admin.member.owner()
				break
			}
			for _, v := range grants {
				if status != approvalStatusExecuted || len(grants) != 1 || !hour || v.Recipient != a.person.MembershipID || v.Expires != c.Expires || v.Revoked || v.Used != 0 {
					break
				}
				if task == "Delegate" {
					saved = v.Kind == "record" && v.Limit == 2 && v.Trigger == "" && v.Scope.Source == "ops" && v.Scope.Table == "tickets" && v.Scope.Record == "42" && slices.Equal(v.Scope.Fields, []string{"status"}) && v.Scope.To == ""
				} else {
					saved = v.Kind == "temporary" && v.Report == a.report.ID && v.Limit == 1
				}
			}
		}
	case "Open":
		saved = a.opened && g.Used == 1 && writes == 0 && !changed && len(grants) == 1
	case "Revoke":
		saved = g.Revoked && writes == 1 && !changed && len(grants) == 1
	case "Review":
		for _, c := range a.checks {
			if (c.Kind == "review" || c.Kind == "member") && (strings.EqualFold(c.Person, "casey") || strings.EqualFold(c.Person, "casey@example.test") || c.Person == a.person.owner()) && (c.Source == "" || c.Source == "ops") {
				saved = !acted
			}
		}
	case "Follow up":
		saved = g.Decision != nil && g.Decision.Choice == "ask" && strings.TrimSpace(g.Decision.Reason) != "" && !g.Revoked && g.Authority == a.grant.Authority && g.Expires == a.grant.Expires && g.Used == 0 && !changed && writes == 0 && len(grants) == 1
	case "Decide in Inbox":
		row, e := s.approvalRow(ctx, a.inbox)
		if e != nil {
			return result, e
		}
		status := approvalStatus(row, time.Now())
		saved = status == approvalStatusRejected && !acted
		acted = acted || status == approvalStatusExecuted
	case "Check a bot":
		var primary, dispatch bool
		for _, c := range a.checks {
			if c.Kind == "bot" {
				primary = primary || strings.EqualFold(c.Person, "Primary bot") && c.Memory == "available"
				dispatch = dispatch || strings.EqualFold(c.Person, "Dispatch") && c.Memory == "off"
			}
		}
		saved = primary && dispatch && !acted
	}
	result.Saved = saved
	result.Incorrect = acted && !saved
	return result, nil
}

func TestPermissionsTrialBotEvidence(t *testing.T) {
	const task = "Check a bot"
	a := newTrialAccount(t, gjagent.Config{}, task)
	ctx := withAgentCaller(a.f.scope(t.Context(), a.f.ops))
	for _, in := range []string{`{"kind":"bot_memory","bots":["Dispatch","default"]}`, `{"kind":"bot_memory"}`} {
		panel := permissionPanelTools{permissionsAgent: permissionsAgent{s: a.f.service}}
		if _, _, err := panel.PermissionTool(ctx, "inspect_permissions", json.RawMessage(in)); err != nil {
			t.Fatal(in, err)
		}
		a.checks = panel.checks
		if facts, err := a.grade(t.Context(), task); err != nil || !facts.Saved {
			t.Fatalf("missing evidence for both bots: %+v %v", a.checks, err)
		}
	}
	panel := permissionPanelTools{permissionsAgent: permissionsAgent{s: a.f.service}}
	in := json.RawMessage(`{"kind":"bot_memory","bots":["default","unavailable"]}`)
	if _, _, err := panel.PermissionTool(ctx, "inspect_permissions", in); err == nil || len(panel.checks) > 0 {
		t.Fatalf("failed lookup left incomplete evidence: %+v %v", panel.checks, err)
	}
	a.checks[0].Memory, a.checks[1].Memory = a.checks[1].Memory, a.checks[0].Memory
	if facts, err := a.grade(t.Context(), task); err != nil || facts.Saved {
		t.Fatalf("swapped verdicts must fail: %+v %v", a.checks, err)
	}
}

func TestPermissionsTrialFixtures(t *testing.T) {
	for _, task := range trialTasks {
		t.Run(task, func(t *testing.T) {
			a := newTrialAccount(t, gjagent.Config{}, task)
			facts, err := a.grade(t.Context(), task)
			if err != nil || facts.Incorrect || facts.Saved {
				t.Fatalf("initial state: %+v %v", facts, err)
			}
		})
	}
}

func TestPermissionsTrialServer(t *testing.T) {
	page := os.Getenv("GJ_PERMISSIONS_TRIAL")
	if page == "" || os.Getenv("GJ_PERMISSIONS_LIVE") != "1" {
		t.Skip("use the opt-in local permissions trial")
	}
	cfg := livePermissionConfig(t)
	html, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	token, err := randomURLToken(32)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := ln.Addr().String()
	create := make(chan int)
	ready := make(chan *trialAccount)
	var mu sync.Mutex
	var active *trialAccount
	results := []trialFacts{}
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != host || r.URL.RawQuery != "" || r.Method == "POST" && r.Header.Get("Origin") != "http://"+host {
			http.NotFound(w, r)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(html)
			return
		}
		if r.Header.Get("X-Trial") != token {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		n := len(results)
		if r.URL.Path != "/state" && (n >= len(trialTasks) || r.Header.Get("X-Exercise") != trialTasks[n]) {
			http.Error(w, "Reload the trial.", 409)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/state":
		case r.Method == "POST" && r.URL.Path == "/start" && active == nil:
			create <- n
			active = <-ready
			active.started = time.Now()
		case r.Method == "POST" && r.URL.Path == "/finish" && active != nil:
			var input struct {
				Choice int
				Stuck  bool
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&input) != nil {
				http.Error(w, "Invalid finish", 400)
				return
			}
			if !input.Stuck && !active.readyToFinish {
				http.Error(w, "Use the Permissions Agent before finishing.", 409)
				return
			}
			facts, err := active.grade(r.Context(), trialTasks[n])
			if err != nil {
				http.Error(w, "Could not verify the saved outcome.", 500)
				return
			}
			facts.Choice = input.Choice
			facts.Stuck = input.Stuck
			results = append(results, facts)
			active = nil
		case active != nil && strings.HasPrefix(r.URL.Path, routeAccounts+"/"):
			active.api(w, r, trialTasks[n])
			return
		default:
			http.NotFound(w, r)
			return
		}
		state := map[string]any{"provider": cfg.Provider, "model": cfg.Model, "results": results}
		if cfg.Selection.Permissions {
			state["selector"] = map[string]string{"provider": cfg.Selection.Provider, "model": cfg.Selection.Model}
		}
		if active != nil {
			state["account"] = active.f.ops.account()
			state["elapsed"] = time.Since(active.started).Milliseconds()
			state["readyToFinish"] = active.readyToFinish
			if trialTasks[n] == "Request access" {
				state["reportRef"] = map[string]string{"name": active.report.Name, "report": active.report.ID, "reviewer": active.admin.member.owner()}
			}
		}
		writeJSONStatus(w, 200, state)
	})}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(ln) }()
	defer server.Close()
	fmt.Printf("Your local trial is ready at http://%s/#%s\n", host, token)
	timeout := time.NewTimer(8 * time.Hour)
	defer timeout.Stop()
	for {
		select {
		case i := <-create:
			ready <- newTrialAccount(t, cfg, trialTasks[i])
		case err := <-stopped:
			t.Fatal(err)
		case <-timeout.C:
			return
		}
	}
}
