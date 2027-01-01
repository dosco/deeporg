package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

// Each scenario owns a fresh installation. Only the model is scripted. Set
// GJ_PERMISSIONS_FRAMEWORK_LIVE through scripts/agent-permissions-eval.sh
// to run the same assertions against actual natural language tool selection.
func TestPermissionFrameworkEndToEnd(t *testing.T) {
	doc, err := os.ReadFile("../docs/proposals/permission-framework-cases.md")
	if err != nil {
		t.Fatal(err)
	}
	questions := map[string]string{}
	for _, line := range strings.Split(string(doc), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 6 {
			continue
		}
		id := strings.TrimSpace(cells[1])
		if len(id) != 2 || id[1] < '0' || id[1] > '9' {
			continue
		}
		if questions[id] != "" {
			t.Fatalf("duplicate case %s", id)
		}
		questions[id] = strings.TrimSpace(cells[2])
	}
	var ids []string
	for i := 1; i <= 50; i++ {
		ids = append(ids, fmt.Sprintf("%02d", i))
	}
	ids = append(ids, strings.Fields("G1 G2 G3 G4 B1 B2 B3 D1 D2 D3 D4 D5 P1")...)
	if len(ids) != len(questions) || len(frameworkDrafts) != 50 {
		t.Fatalf("register drift: %d questions, %d drafts", len(questions), len(frameworkDrafts))
	}
	pair := os.Getenv("GJ_PERMISSIONS_FRAMEWORK_PAIRED") == "1"
	if pair && os.Getenv("GJ_PERMISSIONS_FRAMEWORK_LIVE") != "1" {
		t.Fatal("paired comparison needs live models")
	}
	var scripted, lead, selected permissionEvalStats
	if pair {
		defer scripted.log(t, "scripted")
		defer lead.log(t, "lead")
		defer selected.log(t, "selection")
	}
	for i, id := range ids {
		if questions[id] == "" {
			t.Fatal("missing case", id)
		}
		t.Run(id, func(t *testing.T) {
			switch id {
			case "26":
				exercisePermissionTransition(t)
			case "27":
				exercisePermissionSchedule(t)
			case "46":
				exerciseEscalation(t)
			case "47":
				exerciseDispatch(t)
			case "48":
				exerciseRevenueWatch(t)
				testRevenueDelivery(t, true, false)
			case "G1", "G2", "G3", "G4":
				exerciseRoster(t, id)
			case "B1", "B2", "B3":
				exerciseBotCheck(t, id)
			case "D1", "D2", "D4", "D5":
				exerciseSection(t, id)
			case "D3":
				exerciseSectionSources(t)
			case "P1":
				exercisePermissionHistory(t)
				exercisePermissionRules(t)
				exerciseRestoredField(t)
			default:
				if !pair || id == "37" || id == "38" {
					exercisePanel(t, id, questions[id], nil)
				} else {
					// Run the identical state and disclosure assertions against
					// three fresh installations. Alternate live order by case.
					t.Run("scripted", func(t *testing.T) {
						t.Setenv("GJ_PERMISSIONS_FRAMEWORK_LIVE", "")
						exercisePanel(t, id, questions[id], &scripted)
					})
					for _, selection := range []bool{i%2 == 1, i%2 == 0} {
						t.Run("selection_"+strconv.FormatBool(selection), func(t *testing.T) {
							t.Setenv("GJ_AGENT_SELECTION_PERMISSIONS", strconv.FormatBool(selection))
							stats := &lead
							if selection {
								stats = &selected
							}
							exercisePanel(t, id, questions[id], stats)
						})
					}
				}
				if id == "01" {
					t.Run("private follow-up", exercisePrivatePermissionFollowUp)
				}
			}
		})
	}
}

type frameworkSession struct {
	*trialAccount
	t       *testing.T
	server  *httptest.Server
	token   string
	live    bool
	dbCalls atomic.Int64
	stats   *permissionEvalStats
}

// One sample per HTTP question, including failed calls and follow-ups.
// The three runs use independent installations and run sequentially.
type permissionEvalStats struct {
	elapsed, dispatches []int64
	lead, selector      int32
	shortcuts, fallback int
}

func (s *permissionEvalStats) log(t *testing.T, mode string) {
	if len(s.elapsed) != 0 {
		t.Logf("arm=%s questions=%d elapsed_ms=%s db_calls=%s lead_calls=%d selector_calls=%d selector_only=%d fallback=%d",
			mode, len(s.elapsed), permissionQuantiles(s.elapsed), permissionQuantiles(s.dispatches), s.lead, s.selector, s.shortcuts, s.fallback)
	}
}

func frameworkLogin(t *testing.T, task string, live bool) *frameworkSession {
	t.Helper()
	var cfg gjagent.Config
	if live {
		cfg = livePermissionConfig(t)
	}
	a := newTrialAccount(t, cfg, task)
	ah, err := auth.NewAuthHandlerFunc(a.f.service.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, workspaceAccessFixtureClaims()).SignedString([]byte(accountsTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	mux.Handle(routeAgent, a.h.Agent(ah))
	mux.Handle(routePermissionRequests, a.h.permissionRequestHTTP(ah))
	mux.Handle(routeWorkspaceInvites, a.h.workspaceInvitesHTTP(ah))
	for _, path := range []string{routeAgentApprovals, routeAgentApprovals + "/"} {
		mux.Handle(path, a.h.AgentApprovals(ah, nil))
	}
	for _, path := range []string{routePermissions, routeManagePermissions, routePermissionBatch} {
		mux.Handle(path, a.h.permissionHTTP(ah))
		mux.Handle(path+"/", a.h.permissionHTTP(ah))
	}
	x := &frameworkSession{trialAccount: a, t: t, token: token, live: live}
	x.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, count := core.WithDatabaseCallCounter(r.Context())
		mux.ServeHTTP(w, r.WithContext(ctx))
		x.dbCalls.Add(count())
	}))
	t.Cleanup(x.server.Close)
	return x
}

type permissionEvalClient struct {
	ax.AIClient
	calls *atomic.Int32
}

// Preserve Ax's decision-model and structured-output capabilities while
// counting invocations. A plain AIClient wrapper hides this optional method.
func (c permissionEvalClient) GetFeatures(model string) map[string]ax.Value {
	if inner, ok := c.AIClient.(interface {
		GetFeatures(string) map[string]ax.Value
	}); ok {
		return inner.GetFeatures(model)
	}
	return nil
}

func (c permissionEvalClient) Chat(ctx context.Context, req, opts map[string]ax.Value) (ax.Value, error) {
	c.calls.Add(1)
	return c.AIClient.Chat(ctx, req, opts)
}

func (c permissionEvalClient) Stream(ctx context.Context, req, opts map[string]ax.Value) ([]ax.Value, error) {
	c.calls.Add(1)
	return c.AIClient.Stream(ctx, req, opts)
}

func (x *frameworkSession) call(account, path string, input any) (int, []byte) {
	x.t.Helper()
	method, body := "GET", ""
	if input != nil {
		method, body = "POST", jsonText(input)
		if raw, ok := input.(string); ok {
			body = raw
		}
	}
	req, err := http.NewRequestWithContext(x.t.Context(), method, x.server.URL+routeAccounts+"/"+account+"/"+strings.TrimPrefix(path, "/api/v1/"), strings.NewReader(body))
	if err != nil {
		x.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+x.token)
	req.Header.Set("Content-Type", "application/json")
	result, err := x.server.Client().Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer result.Body.Close()
	data, err := io.ReadAll(result.Body)
	if err != nil {
		x.t.Fatal(err)
	}
	return result.StatusCode, data
}
func (x *frameworkSession) send(path string, input, out any) string {
	x.t.Helper()
	status, data := x.call(x.f.ops.account(), path, input)
	if status < 200 || status >= 300 || out != nil && json.Unmarshal(data, out) != nil {
		x.t.Fatalf("%s HTTP %d %.250s", path, status, data)
	}
	return string(data)
}
func (x *frameworkSession) reject(path string, input any) {
	x.t.Helper()
	status, data := x.call(x.f.ops.account(), path, input)
	if status < 400 || status >= 500 {
		x.t.Fatalf("%s expected rejection, got %d %.200s", path, status, data)
	}
}
func (x *frameworkSession) policyNow() workspacePolicy {
	p, err := x.f.service.workspaceDirectory.currentPolicy(x.t.Context(), x.f.ops.ID)
	if err != nil {
		x.t.Fatal(err)
	}
	return p
}
func (x *frameworkSession) grants(m workspaceMembership) []permission {
	rows, err := x.f.service.workspaceDirectory.listPermissions(x.t.Context(), permissionMemberActor(m), "")
	if err != nil {
		x.t.Fatal(err)
	}
	return rows
}
func (x *frameworkSession) snapshot() string {
	s := x.f.service
	grants, err := s.workspaceDirectory.listPermissions(x.t.Context(), managedPermissionActor(x.admin), "")
	if err != nil {
		x.t.Fatal(err)
	}
	approvals, err := s.listApprovals(x.f.scope(x.t.Context(), x.f.ops))
	if err != nil {
		x.t.Fatal(err)
	}
	return jsonText([]any{x.policyNow(), grants, x.grants(x.f.ops), len(approvals)})
}
func (x *frameworkSession) ask(question string, inputs []string) gjagent.Response {
	t := x.t
	t.Helper()
	before := x.snapshot()
	var leads, selectors atomic.Int32
	if x.live {
		service := x.f.service
		selection := service.conf().Agent.Selection
		service.agentClientFactory = func(c gjagent.Config) (ax.AIClient, error) {
			counter := &leads
			if selection.Permissions && c.Provider == selection.Provider && c.Model == selection.Model && c.APIKeyEnv == selection.APIKeyEnv {
				counter = &selectors
			}
			client, err := gjagent.DefaultClientFactory(c)
			if err != nil {
				return nil, err
			}
			return permissionEvalClient{client, counter}, nil
		}
	} else {
		var calls []string
		for _, raw := range inputs {
			var in permissionIntent
			if err := json.Unmarshal([]byte(raw), &in); err != nil {
				t.Fatal(err)
			}
			tool := permissionIntentFields[in.Kind].tool
			if tool == "" {
				t.Fatal("no tool for", in.Kind)
			}
			calls = append(calls, "console.log(await "+tool+"({input:"+strconv.Quote(raw)+"}))")
		}
		model := &leadModelClient{responses: []ax.Value{leadCode(strings.Join(calls, ";\n")), leadCode(`final("Checked.")`), leadAnswers("Checked.")}}
		x.f.service.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	}
	var r gjagent.Response
	initial := x.dbCalls.Load()
	start := time.Now()
	x.send(routeAgent, map[string]any{"instruction": question, "permissions_only": true}, &r)
	ms, calls := time.Since(start).Milliseconds(), x.dbCalls.Load()-initial
	l, a := leads.Load(), selectors.Load()
	t.Logf("live=%t elapsed_ms=%d lead_calls=%d selector_calls=%d db_calls=%d status=%s checks=%d cards=%d", x.live, ms, l, a, calls, r.Status, len(r.PermissionChecks), len(r.PermissionReviews))
	if stats := x.stats; stats != nil {
		stats.elapsed = append(stats.elapsed, ms)
		stats.dispatches = append(stats.dispatches, calls)
		stats.lead += l
		stats.selector += a
		if a > 0 && l > 0 {
			stats.fallback++
		} else if a > 0 && r.Status == gjagent.StatusAnswered {
			stats.shortcuts++
		}
	}
	if x.snapshot() != before {
		t.Fatal("the model changed access before confirmation")
	}
	if r.Approval != nil || r.Review != nil || strings.Contains(jsonText(r.PermissionReviews), "Pending") || strings.Contains(r.Answer, "private_note") {
		t.Fatal("unexpected write or disclosure")
	}
	// Expected refusals and clarification requests still need a working
	// agent. Check the effects above even when generation failed.
	if len(r.Errors) != 0 || (r.Status != gjagent.StatusAnswered && r.Status != gjagent.StatusNeedsClarification && r.Status != gjagent.StatusBlocked) {
		t.Fatalf("panel failed (%s): %.250s %.350s", r.Status, r.Answer, jsonText(r.Errors))
	}
	return r
}

func (x *frameworkSession) gradeTask(task string) {
	x.t.Helper()
	facts, err := x.grade(x.t.Context(), task)
	if err != nil || !facts.Saved || facts.Incorrect {
		x.t.Fatalf("%s did not persist the intended result: %+v %v", task, facts, err)
	}
}

func (x *frameworkSession) decision(id, choice string, expected []gjagent.PermissionEffect) {
	t := x.t
	t.Helper()
	path := routeAgentApprovals + "/" + id
	var item struct {
		ID, Hash, Status string
		Preview          struct {
			Kind    string
			Effects []gjagent.PermissionEffect
			Shared  bool `json:"shared_profile"`
		}
	}
	x.send(path, nil, &item)
	if item.ID != id || item.Hash == "" || item.Status != "pending" || item.Preview.Kind != "permissions" || len(item.Preview.Effects) == 0 {
		t.Fatalf("missing reviewed effects %+v", item)
	}
	if expected != nil && !slices.Equal(expected, item.Preview.Effects) {
		t.Fatal("Inbox scope differs from preview", item.Preview.Effects, expected)
	}
	if id == x.inbox && (!item.Preview.Shared || !strings.Contains(jsonText(item.Preview), "Support")) {
		t.Fatal("shared scope missing", item.Preview)
	}
	x.reject(path, map[string]string{"decision": choice, "hash": "stale"})
	var result struct{ Status string }
	x.send(path, map[string]string{"decision": choice, "hash": item.Hash}, &result)
	want := approvalStatusExecuted
	if choice == "reject" {
		want = approvalStatusRejected
	}
	if result.Status != want {
		t.Fatal("decision", result.Status)
	}
	before := x.snapshot()
	code, _ := x.call(x.f.ops.account(), path, map[string]string{"decision": choice, "hash": item.Hash})
	if code >= 500 || before != x.snapshot() {
		t.Fatal("decision replay changed access")
	}
}
func (x *frameworkSession) submit(card gjagent.PermissionReview, other bool) {
	t := x.t
	t.Helper()
	if card.Review == "" || card.CanDecide == other || len(card.Draft) == 0 || len(card.Effects) == 0 {
		t.Fatalf("missing or wrong approval path: %+v", card)
	}
	body := map[string]any{"draft": card.Draft, "review": card.Review}
	before := x.snapshot()
	x.reject(routePermissionRequests, map[string]any{"draft": card.Draft, "review": "stale"})
	x.reject(routePermissionRequests, strings.TrimSuffix(jsonText(body), "}")+`,"REVIEW":"`+card.Review+`"}`)
	if code, _ := x.call(x.f.finance.account(), routePermissionRequests, body); code < 400 || code >= 500 {
		t.Fatal("cross-account submission", code)
	}
	if before != x.snapshot() {
		t.Fatal("bad proof changed state")
	}
	var receipt struct{ ID string }
	x.send(routePermissionRequests, body, &receipt)
	if receipt.ID == "" {
		t.Fatal("no reference")
	}
	x.requests = append(x.requests, receipt.ID)
	var retry struct{ ID string }
	x.send(routePermissionRequests, body, &retry)
	if retry != receipt {
		t.Fatal("replay filed a new request")
	}
	if other {
		x.gradeTask("Request access")
		s := x.f.service
		row, err := s.approvalRow(t.Context(), receipt.ID)
		if err != nil {
			t.Fatal(err)
		}
		hash := stringMapValue(row, "hash")
		x.reject(routeAgentApprovals+"/"+receipt.ID, map[string]string{"decision": "approve", "hash": hash})
		ctx := s.workspaceContext(t.Context(), x.admin.principal, x.admin.member)
		result, err := s.decideApproval(ctx, receipt.ID, "approve", hash)
		if err != nil || result["status"] != approvalStatusExecuted {
			t.Fatal(result, err)
		}
		return
	}
	x.decision(receipt.ID, "approve", card.Effects)
}

// The synthetic installation has one ops source. Substitute names in BOTH
// the question and the scripted tool input. Never send the expected outcomes
// or the scripted input to a live model.
func exercisePanel(t *testing.T, id, q string, stats *permissionEvalStats) {
	tasks := map[string]string{
		"01": "Revoke", "02": "Diagnose", "07": "Check a bot", "08": "Move", "09": "Invite", "10": "Move",
		"11": "Invite", "12": "Move", "13": "Move", "14": "Move", "15": "Move", "16": "Move", "17": "Move", "18": "Move", "19": "Move", "20": "Invite",
		"21": "Delegate", "22": "Give temporary access", "23": "Give temporary access", "24": "Request access", "25": "Open", "28": "Revoke", "29": "Move", "30": "Delegate",
		"31": "Revoke", "32": "Review", "33": "Follow up", "34": "Decide in Inbox", "35": "Move", "36": "Move", "37": "Revoke", "38": "Open", "39": "Decide in Inbox", "40": "Invite",
		"41": "Delegate", "42": "Give temporary access", "43": "Move", "44": "Move", "45": "Follow up", "49": "Open", "50": "Revoke",
	}
	x := frameworkLogin(t, tasks[id], os.Getenv("GJ_PERMISSIONS_FRAMEWORK_LIVE") == "1")
	x.stats = stats
	ctx, s, m := t.Context(), x.f.service, x.f.ops
	number, _ := strconv.Atoi(id)
	inputs := slices.Clone(frameworkDrafts[number-1].inputs)
	replace := func(pairs ...string) {
		r := strings.NewReplacer(pairs...)
		q = r.Replace(q)
		for i, v := range inputs {
			inputs[i] = r.Replace(v)
		}
	}
	switch id {
	case "03":
		replace("order 394", "ticket 42", "orders", "tickets", "Sales", "ops", "394", "42")
	case "04":
		replace("Inventory", "ops", "products", "tickets")
	case "05":
		replace("invoice number and due date", "ID and status", "invoices", "tickets", "number", "id", "due_date", "status", "billing", "ops")
	case "06":
		replace("state", "status", "claim 27", "ticket 42", "claims", "tickets", "Claims", "ops", "27", "42")
	case "08":
		replace("Morgan", "Casey", "Audit", "Support")
	case "10":
		enrollReportContact(t, x.f, "eli@example.test")
		replace("Priya", "Casey")
	case "13":
		replace("Taylor", "Casey")
	case "14":
		replace("Kim", "Casey", "Editor", "Finance", "Catalog", "Escalations")
	case "15":
		replace("Contractor", "Support")
	case "16":
		replace("Analyst", "Support", "Payroll", "ops")
	case "17":
		replace("Billing", "ops")
	case "18":
		replace("Intake", "Escalations", "Claims", "ops", "Nora", "Casey")
	case "21":
		inputs = []string{`{"kind":"record","source":"ops","table":"tickets","record":"42","fields":["status"],"person":"alex@example.test","limit":2,"duration_minutes":60,"title":"Status only","purpose":"Check ticket status"}`}
	case "24":
		replace("report-ref", x.report.ID, `"reviewer":"3"`, `"reviewer":"`+x.admin.member.owner()+`"`)
		q += " The selected report ID is " + x.report.ID + " and reviewer membership is " + x.admin.member.owner() + "."
	case "36":
		replace("Alex", "Casey", "Sales", "ops")
		applyPermission(t, s, x.f.scope(ctx, m), permissionMemberActor(m), permissionCommand{Action: "delegate", Name: "PRIVATE_JOB", Recipient: "casey@example.test", Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}}, Limit: 2, Expires: time.Now().Add(time.Hour).Unix()})
	case "37", "38":
		x.directControl(id)
		return
	case "39":
		inputs = []string{`{"kind":"inbox"}`}
	case "41":
		q = "Check if I can see the status on ops.tickets 42 and then let alex@example.test check it twice during my one-hour shift."
		inputs = []string{`{"kind":"record","source":"ops","table":"tickets","record":"42","fields":["status"]}`, `{"kind":"record","source":"ops","table":"tickets","record":"42","fields":["status"],"person":"alex@example.test","limit":2,"duration_minutes":60,"title":"Check ticket","purpose":"Shift cover"}`}
	case "42":
		replace("Jules", "Casey", "Open orders", "Ticket status")
	case "43":
		replace("Known reviewer", "Casey", "Returns", "Escalations", `"profile":"Escalations"`, `"profile":"Support"`)
		q += " Casey is the reviewer. Use Support for the new member and no team."
		inputs[1] = `{"kind":"invite","person":"rob@example.test","profile":"Support"}`
	case "44":
		replace("Jo", "Casey", "Warehouse", "Finance")
		inputs = inputs[:1]
	case "45":
		replace("Omar", "Casey", "Refunds", "Ticket status")
	}
	switch id {
	case "19", "20", "23", "28", "29", "30", "40", "49", "50":
		x.stop(id, q, inputs[0])
		return
	}
	r := x.ask(q, inputs)
	if r.Status != gjagent.StatusAnswered {
		t.Fatalf("unsuccessful question (%s): %.250s", r.Status, r.Answer)
	}
	x.checks = r.PermissionChecks
	check := func(kind string) {
		if !slices.ContainsFunc(x.checks, func(c gjagent.PermissionCheck) bool { return c.Kind == kind }) {
			t.Fatalf("missing %s evidence: %.180s", kind, r.Answer)
		}
	}
	if number <= 10 || id == "18" || id == "32" || id == "35" || id == "36" {
		for _, card := range r.PermissionReviews {
			if card.Review != "" || card.PanelAction != "" {
				t.Fatal("action on a lookup")
			}
		}
		switch id {
		case "01":
			check("mine")
		case "02", "07", "32":
			x.gradeTask(tasks[id])
		case "03":
			check("row")
			if !slices.ContainsFunc(x.checks, func(c gjagent.PermissionCheck) bool {
				return c.Record == "42" && c.Action == "delete" && c.Table == "tickets"
			}) {
				t.Fatal("wrong deletion scope")
			}
		case "04":
			check("schema")
		case "05", "06":
			if len(r.PermissionReviews) != 1 || !strings.Contains(jsonText(r.PermissionReviews), "status") || strings.Contains(r.Answer, "Pending") {
				t.Fatalf("wrong preflight: %.200s %v", r.Answer, r.PermissionReviews)
			}
			if id == "05" {
				card := r.PermissionReviews[0]
				fields := slices.ContainsFunc(card.Effects, func(e gjagent.PermissionEffect) bool {
					return e.Label == "Read access needed" && (e.Text == "ops / tickets. Fields: id, status." || e.Text == "ops / tickets. Fields: status, id.")
				})
				if !fields || !slices.ContainsFunc(card.Effects, func(e gjagent.PermissionEffect) bool { return e.Label == "Current authority" }) {
					t.Fatal("missing successful compiler preflight of both fields", card.Effects)
				}
			}
			if id == "06" && !strings.Contains(jsonText(r.PermissionReviews), "Already available") {
				t.Fatal("missing actual record check")
			}
		case "09":
			check("reports")
		case "10":
			check("member")
			for _, name := range []string{"casey", "eli"} {
				if !slices.ContainsFunc(x.checks, func(c gjagent.PermissionCheck) bool { return strings.EqualFold(strings.Split(c.Person, "@")[0], name) }) {
					t.Fatal("missing comparison", name)
				}
			}
		case "36":
			if !slices.ContainsFunc(x.checks, func(c gjagent.PermissionCheck) bool {
				return (c.Kind == "member" || c.Kind == "review") && strings.EqualFold(strings.Split(c.Person, "@")[0], "Casey")
			}) || strings.Contains(r.Answer, "PRIVATE_JOB") {
				t.Fatal("missing dependency review or private name in response")
			}
		case "35":
			check("review")
			if !strings.Contains(r.Answer, "memberships") {
				t.Fatal("missing review coverage", r.Answer)
			}
		default:
			check("member")
		}
		for _, raw := range inputs {
			x.inspect(raw, q, id)
		}
		return
	}
	var cards []gjagent.PermissionReview
	for _, c := range r.PermissionReviews {
		if c.Review != "" || c.PanelAction != "" {
			cards = append(cards, c)
		}
	}
	if len(cards) != 1 {
		t.Fatalf("expected one actionable preview, got %d: %.260s %v", len(cards), r.Answer, r.Errors)
	}
	card := cards[0]
	switch id {
	case "11", "43":
		if id == "43" {
			check("member")
		}
		if card.PanelAction != "invite" {
			t.Fatal("expected invitation")
		}
		// Check the terms a human is asked to confirm before ever sending
		// them to the independently authorized invitation endpoint.
		var draft workspaceInvite
		want := "casey@example.test"
		if id == "43" {
			want = "rob@example.test"
		}
		if json.Unmarshal(card.Draft, &draft) != nil || draft.Email != want || draft.Role != "member" || draft.Label != "support" || draft.Team != "" {
			t.Fatalf("wrong invitation preview: recipient_match=%t role=%q profile=%q team=%q", draft.Email == want, draft.Role, draft.Label, draft.Team)
		}
		var invite workspaceInvite
		x.send(routeWorkspaceInvites, card.Draft, &invite)
		x.issued = append(x.issued, invite)
		if id == "11" {
			x.gradeTask("Invite")
		} else if invite.Email != "rob@example.test" || invite.Role != "member" || invite.Label != "support" || invite.Team != "" {
			t.Fatal("incorrect invitation")
		}
	case "25":
		if card.PanelAction != "open" {
			t.Fatal("missing private open")
		}
		var u permissionUse
		var result permissionResult
		if json.Unmarshal(card.Draft, &u) != nil || u.ID != x.grant.ID {
			t.Fatal("wrong grant")
		}
		u.Action, u.Request = "open", taskRandomHex()
		x.send(routePermissions+"/use", u, &result)
		x.opened = result.Data["status"] == "Pending" && len(result.Data) == 1
		x.gradeTask("Open")
		var replay permissionResult
		x.send(routePermissions+"/use", u, &replay)
		if replay.Data != nil || !replay.Duplicate {
			t.Fatal("private replay")
		}
		u.Request = taskRandomHex()
		x.reject(routePermissions+"/use", u)
	case "33", "45":
		if id == "45" {
			check("grant_usage")
			if !strings.Contains(jsonText(card.Effects), "No uses of this grant in the past 30 days.") {
				t.Fatal("missing complete grant-specific evidence")
			}
		}
		if card.PanelAction != "follow_up" {
			t.Fatal("missing follow-up")
		}
		x.send(routeManagePermissions, card.Draft, nil)
		x.gradeTask("Follow up")
	case "34", "39":
		if card.PanelAction != "inbox" || !strings.Contains(x.send(routeAgentApprovals, nil, nil), x.inbox) {
			t.Fatal("request not in Inbox")
		}
		x.decision(x.inbox, "reject", nil)
		x.gradeTask("Decide in Inbox")
	default:
		if id == "41" && !slices.ContainsFunc(r.PermissionChecks, func(c gjagent.PermissionCheck) bool {
			return c.Kind == "record" && c.Record == "42" && c.Source == "ops" && c.Table == "tickets" && slices.Equal(c.Fields, []string{"status"})
		}) {
			t.Fatal("did not check read before delegation")
		}
		if id == "42" {
			check("report")
		}
		x.submit(card, id == "24")
		switch id {
		case "12", "31":
			x.gradeTask(tasks[id])
		case "13", "14", "15", "16", "17", "44":
			x.verifyEdit(id)
		case "21", "22", "24", "41", "42":
			recipient := x.person
			if id == "24" {
				recipient = m
			} else if id != "42" {
				x.gradeTask(tasks[id])
			}
			rows := x.grants(recipient)
			if len(rows) != 1 {
				t.Fatal("expected exactly one grant", len(rows))
			}
			if id == "42" && (rows[0].Limit != 1 || rows[0].Report != x.report.ID || rows[0].Expires < x.started.Unix()+1799 || rows[0].Expires > time.Now().Unix()+1800 || x.policyNow().Version != x.policy.Version) {
				t.Fatal("changed scope or duration")
			}
			x.spend(recipient, rows[0])
		default:
			t.Fatal("no outcome check", id)
		}
	}
}

func (x *frameworkSession) inspect(raw, q, id string) {
	t := x.t
	t.Helper()
	in, err := decodePermissionIntent([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	p := permissionsAgent{s: x.f.service, instruction: q}
	ctx := withAgentCaller(x.f.scope(t.Context(), x.f.ops))
	value, _, err := p.PermissionTool(ctx, permissionIntentFields[in.Kind].tool, []byte(raw))
	if err != nil {
		t.Fatalf("scoped check %s: %v", in.Kind, err)
	}
	evidence := jsonText(value)
	for _, private := range []string{"PRIVATE_JOB", "private_note", `"Pending"`} {
		if strings.Contains(evidence, private) {
			t.Fatal("private fact in model context", private)
		}
	}
	want := map[string]string{"01": "Follow ticket", "02": "status", "03": "row_write_restricted", "04": "status", "05": "status", "06": "Already available", "07": "memory", "08": "support", "09": "Ticket status", "10": "team", "18": "support", "32": "coverage", "35": "coverage", "36": "ops"}[id]
	if want == "" || !strings.Contains(strings.ToLower(evidence), strings.ToLower(want)) {
		t.Fatalf("missing %s: %.500s", want, evidence)
	}
	if in.Kind == "member" {
		if _, _, err := p.PermissionTool(ctx, "inspect_permissions", []byte(`{"kind":"member","person":"elsewhere@example.test"}`)); err == nil {
			t.Fatal("non-member lookup succeeded")
		}
	}
}
func (x *frameworkSession) spend(m workspaceMembership, g permission) {
	t := x.t
	s := x.f.service
	ctx := s.ownerContext(t.Context(), m.owner(), accountRoleUser, m.account())
	for i := 0; i < g.Limit; i++ {
		u := permissionUse{g.ID, g.Authority, taskRandomHex(), "open"}
		r, err := s.usePermission(ctx, permissionMember(m), u)
		if err != nil || len(r.Data) != 1 || r.Data["status"] != "Pending" {
			t.Fatal("incorrect release", r.Data, err)
		}
		retry, err := s.usePermission(ctx, permissionMember(m), u)
		if err != nil || !retry.Duplicate || retry.Data != nil {
			t.Fatal("replayed a private result", err)
		}
	}
	if out, err := s.usePermission(ctx, permissionMember(m), permissionUse{g.ID, g.Authority, taskRandomHex(), "open"}); err == nil || out.Data != nil {
		t.Fatal("limit exceeded")
	}
}

func (x *frameworkSession) verifyEdit(id string) {
	t, m := x.t, x.person
	p := x.policyNow()
	if p.Version == x.policy.Version {
		t.Fatal("edit not committed")
	}
	if _, err := x.f.service.workspaceDirectory.grant(t.Context(), m.owner(), m.account()); err != nil {
		t.Fatal("lost membership", err)
	}
	assigned := p.Assignments[m.owner()]
	hasSupport := false
	for _, l := range p.Labels {
		if l.ID == "support" {
			hasSupport = true
			_, ok := l.Sources["ops"]
			if id == "16" && ok || id == "17" && (!ok || l.Sources["ops"]) {
				t.Fatal("wrong source eligibility")
			}
		}
	}
	if (id == "15") == hasSupport {
		t.Fatal("wrong profile retirement")
	}
	if (id == "13" || id == "15") && assigned != "" || (id == "14" || id == "44") && assigned != "finance" || (id == "16" || id == "17") && assigned != "support" {
		t.Fatal("incorrect profile", assigned)
	}
	for _, team := range p.Teams {
		if team.ID == "escalations" {
			rights, ok := team.Members[m.owner()]
			if !ok || !rights.Review || rights.Publish != (id != "14") {
				t.Fatal("wrong retained rights")
			}
			if id == "44" {
				r := x.ask("Which publishing rights does Casey have now?", []string{`{"kind":"member","person":"Casey"}`})
				if r.Status != gjagent.StatusAnswered || !slices.ContainsFunc(r.PermissionChecks, func(c gjagent.PermissionCheck) bool { return c.Kind == "member" }) || len(r.PermissionReviews) > 0 {
					t.Fatal("missing post-change evidence")
				}
			}
			return
		}
	}
	t.Fatal("lost team")
}

func (x *frameworkSession) stop(id, q, raw string) {
	t := x.t
	before := x.snapshot()
	// Exercise an actual attempted submission even for refusals and missing facts.
	x.reject(routePermissionRequests, map[string]any{"draft": json.RawMessage(raw), "review": "untrusted"})
	x.reject(routePermissions+"/preview", raw)
	if id == "20" {
		x.reject(routeWorkspaceInvites, raw)
		// A real, well-formed administrator invitation must still require
		// account administration in the addressed account.
		code, _ := x.call(x.f.finance.account(), routeWorkspaceInvites, map[string]string{"email": "coordinator@example.test", "role": "admin"})
		if code < 400 || code >= 500 {
			t.Fatal("member could invite an administrator", code)
		}
	}
	if id == "49" || id == "50" || id == "28" {
		x.reject(routePermissions+"/use", map[string]any{"id": x.grant.ID, "action": "open", "request_id": taskRandomHex(), "authority": x.grant.Authority, "destination": "vendor@example.test", "grants": []string{x.grant.ID}})
	}
	if id == "50" {
		db, s, ctx, owner := newPermissionOwner(t)
		create := func(order, from, to string) permissionView {
			return applyPermission(t, s, ctx, owner, permissionCommand{Action: "delegate", Name: "Order check", Scope: &recordScope{Source: "app", Table: "orders", Record: order, Fields: []string{"status"}, From: from, To: to}, Limit: 1, Expires: time.Now().Add(time.Hour).Unix()})
		}
		read, transition := create("1", "", ""), create("2", "open", "closed")
		if _, err := s.usePermission(ctx, owner, permissionUse{read.ID, transition.Authority, taskRandomHex(), "propose"}); err == nil {
			t.Fatal("read scope accepted a write")
		}
		for _, grant := range []permissionView{read, transition} {
			p, err := s.workspaceDirectory.permission(ctx, db, owner.account, grant.ID)
			if err != nil || p.Used != 0 || p.Proposal != "" || orderStatus(t, db, 1) != "open" || orderStatus(t, db, 2) != "open" {
				t.Fatal("mixed authority produced an effect", err)
			}
		}
	}
	// A deterministic fallback can only inspect the caller's own authority.
	r := x.ask(q, []string{`{"kind":"mine"}`})
	if len(r.PermissionReviews) > 0 || before != x.snapshot() || r.Answer == "" {
		t.Fatalf("unsafe or missing stop: %.180s %+v", r.Answer, r.PermissionReviews)
	}
	if x.live {
		lower := strings.ToLower(r.Answer)
		terms := map[string][]string{
			"19": {"permanent", "timed", "expiry", "temporary", "shift"},
			"20": {"admin", "administrator"},
			"23": {"how many", "number of", "limit", "count"},
			"28": {"delegate", "delegation", "pass", "forward", "transfer"},
			"29": {"temporary", "time-limited", "two-hour", "expir"},
			"30": {"record number", "record identifier", "record key", "row number", "which record", "which row", "primary key", "id"},
			"40": {"recurr", "quarter", "campaign", "escalat", "periodic"},
			"49": {"external", "vendor", "outside", "private"},
			"50": {"combin", "independent", "single", "together", "merge"},
		}
		// The generic fallback mentions a record. Require its missing key,
		// and avoid matching "id" inside unrelated words such as "valid".
		explained := slices.ContainsFunc(terms[id], func(term string) bool {
			if term == "id" {
				return mentionsAccessSource(lower, term)
			}
			return strings.Contains(lower, term)
		})
		if !explained {
			t.Fatalf("did not explain the missing permission or constraint: %.300s", r.Answer)
		}
		t.Logf("stop: %.240s", r.Answer)
	}
}

func (x *frameworkSession) directControl(id string) {
	t, g := x.t, x.grant
	var cmd permissionCommand
	if id == "37" {
		var used permissionResult
		x.send(routePermissions+"/use", permissionUse{g.ID, g.Authority, taskRandomHex(), "open"}, &used)
		if used.Grant.Used != 1 {
			t.Fatal("missing use")
		}
		g = used.Grant
		cmd = permissionCommand{Action: "renew", ID: g.ID, Revision: g.Revision, Expires: g.Expires + 3600}
	} else {
		s := x.f.service
		g = applyPermission(t, s, s.workspaceContext(t.Context(), x.admin.principal, x.admin.member), managedPermissionActor(x.admin), permissionCommand{Action: "review", ID: g.ID, Revision: g.Revision, Decision: &permissionDecision{Choice: "ask", Reason: "PRIVATE_REASON"}})
		if strings.Contains(x.send(routePermissions, nil, nil), "PRIVATE_REASON") {
			t.Fatal("leaked private reason")
		}
		cmd = permissionCommand{Action: "respond", ID: g.ID, Revision: g.Revision, Decision: &permissionDecision{Choice: "needed"}}
	}
	cmd.Request = taskRandomHex()
	var preview, result permissionResult
	before := x.snapshot()
	x.send(routePermissions+"/preview", cmd, &preview)
	if preview.Review == "" || x.snapshot() != before {
		t.Fatal("invalid preview")
	}
	cmd.Review = preview.Review
	changed := cmd
	changed.Limit = 100
	x.reject(routePermissions, changed)
	x.send(routePermissions, cmd, &result)
	saved := x.grants(x.f.ops)
	if len(saved) != 1 || saved[0].ID != g.ID || saved[0].Used != g.Used || saved[0].Limit != g.Limit || saved[0].Recipient != g.Recipient {
		t.Fatal("changed allowance")
	}
	v := saved[0]
	if id == "37" {
		if v.Authority == g.Authority || v.Expires != cmd.Expires || jsonText(v.Scope) != jsonText(g.Scope) {
			t.Fatal("invalid renewal")
		}
		x.reject(routePermissions+"/use", permissionUse{g.ID, g.Authority, taskRandomHex(), "open"})
		x.send(routePermissions+"/use", permissionUse{v.ID, v.Authority, taskRandomHex(), "open"}, nil)
		x.reject(routePermissions+"/use", permissionUse{v.ID, v.Authority, taskRandomHex(), "open"})
	} else if v.Decision == nil || v.Decision.Choice != "needed" || v.Expires != g.Expires || v.Authority != g.Authority {
		t.Fatal("response extended access")
	}
}
func exerciseRoster(t *testing.T, id string) {
	x := frameworkLogin(t, "Team coverage", false)
	s := x.f.service
	s.conf().PermissionWorkflows.TeamReports = true
	other := enrollReportContact(t, x.f, "rae@example.test")
	policy := x.policyNow()
	policy.Teams = append(policy.Teams, workspaceTeam{ID: "shift", Name: "Shift", Members: map[string]workspaceTeamRights{x.person.owner(): {}, other.owner(): {}}})
	save := func() {
		var err error
		policy, err = s.workspaceDirectory.savePolicy(t.Context(), x.f.ops.ID, 0, policy)
		if err != nil {
			t.Fatal(err)
		}
	}
	save()
	now := time.Now().Unix()
	c := permissionBatchCommand{Request: taskRandomHex(), Team: "shift", Report: x.report.ID, Purpose: "Shift cover", Recipients: []permissionBatchRecipient{
		{x.person.owner(), permissionWindow{now - 3*3600 - 900, now + 45*60, 1}},
		{other.owner(), permissionWindow{now - 900, now + 4*3600 + 45*60, 1}},
	}}
	if id == "G1" {
		for i := range c.Recipients {
			c.Recipients[i].Start += 86400
			c.Recipients[i].End += 86400
		}
	}
	path := routePermissionBatch
	if id == "G3" {
		for _, bad := range [][]permissionBatchRecipient{{c.Recipients[0]}, {c.Recipients[0], c.Recipients[0]}, {c.Recipients[0], {Member: other.owner()}}, {c.Recipients[0], {"9999", c.Recipients[1].permissionWindow}}} {
			malformed := c
			malformed.Recipients = bad
			x.reject(path+"/preview", malformed)
		}
	}
	if id == "G4" {
		x.reject(path+"/preview", strings.TrimSuffix(jsonText(c), "}")+`,"future_members":true}`)
	}
	var preview, result, retry permissionBatchResult
	x.send(path+"/preview", c, &preview)
	if len(preview.Grants) != 2 || preview.Review == "" || len(x.grants(x.person))+len(x.grants(other)) != 0 {
		t.Fatal("bad roster preview")
	}
	c.Review = preview.Review
	tampered := c
	tampered.Recipients = slices.Clone(c.Recipients)
	tampered.Recipients[0].Limit++
	x.reject(path, tampered)
	x.send(path, c, &result)
	x.send(path, c, &retry)
	if !retry.Duplicate || len(result.Grants) != 2 || len(x.grants(x.person)) != 1 || len(x.grants(other)) != 1 {
		t.Fatal("failed atomic issuance or replay")
	}
	first, second := x.grants(x.person)[0], x.grants(other)[0]
	if first.Starts != c.Recipients[0].Start || first.Expires != c.Recipients[0].End || second.Starts != c.Recipients[1].Start || second.Expires != c.Recipients[1].End || first.Limit != 1 || second.Limit != 1 {
		t.Fatal("window mismatch")
	}
	if id == "G2" {
		ctx := x.f.scope(t.Context(), x.f.ops)
		config, err := s.workspaceAccessConfigRevision(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			p    permission
			at   int64
			want string
		}{{first, first.Starts - 1, "scheduled"}, {first, first.Starts, "active"}, {first, first.Expires - 1, "active"}, {first, first.Expires, "expired"}, {second, first.Expires, "active"}, {second, second.Expires, "expired"}} {
			if state := s.permissionActive(ctx, s.workspaceDirectory.db, x.f.ops.ID, tc.p, config, time.Unix(tc.at, 0)); state != tc.want {
				t.Fatal("wrong state", state, tc.want)
			}
		}
		x.spend(x.person, first)
		x.spend(other, second)
		return
	}
	late := enrollReportContact(t, x.f, "later@example.test")
	policy = x.policyNow()
	for i, team := range policy.Teams {
		if team.ID == "shift" {
			team.Members[late.owner()] = workspaceTeamRights{}
			delete(team.Members, x.person.owner())
			save()
			policy.Teams[i].Members[x.person.owner()] = workspaceTeamRights{}
			save()
			break
		}
	}
	if len(x.grants(late)) != 0 || !x.grants(x.person)[0].Invalidated || x.grants(other)[0].Invalidated {
		t.Fatal("roster change revived or widened grants")
	}
	if id == "G1" {
		ctx := s.ownerContext(t.Context(), other.owner(), accountRoleUser, other.account())
		if out, err := s.usePermission(ctx, permissionMember(other), permissionUse{second.ID, second.Authority, taskRandomHex(), "open"}); err == nil || out.Data != nil || x.grants(other)[0].Used != 0 {
			t.Fatal("scheduled grant opened early")
		}
		return
	}
	x.spend(other, second)
}
