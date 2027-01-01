package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func historyFixture(t *testing.T, live bool) (*frameworkSession, context.Context) {
	t.Helper()
	x := frameworkLogin(t, "Give temporary access", live)
	c := permissionCommand{Action: "issue", Report: x.report.ID, Request: taskRandomHex(), Recipient: x.person.owner(),
		Purpose: "sensitive audit purpose", Limit: 1, Expires: time.Now().Add(time.Hour).Unix()}
	var result permissionResult
	x.send(routeManagePermissions+"/preview", c, &result)
	c.Review = result.Review
	x.send(routeManagePermissions, c, &result)
	x.spend(x.person, x.grants(x.person)[0])
	return x, x.f.scope(t.Context(), x.f.ops)
}

func TestPermissionHistoryAccountWindow(t *testing.T) {
	x, ctx := historyFixture(t, false)
	d, m := x.f.service.workspaceDirectory, x.f.ops
	actor := accessAuditActor{membershipID: m.MembershipID}
	if err := storeTransaction(ctx, d.db, d.dbType, func(tx *sql.Tx) error {
		if err := d.appendAccessAudit(ctx, tx, m.ID, "window", "policy_changed", actor, nil); err != nil {
			return err
		}
		for range accessHistoryWindow {
			if err := d.appendAccessAudit(ctx, tx, m.ID, "window", "permission_issue", actor, nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"admin", "member"} {
		m.Role = role
		rows, err := d.permissionHistoryRows(ctx, m)
		if err != nil || !strings.Contains(jsonText(rows), `"action":"policy_changed"`) || strings.Contains(jsonText(rows), "permission_issue") {
			t.Fatalf("%s account history window lost a change or included duplicate grants: %v", role, err)
		}
	}
}

func TestPermissionHistoryScopes(t *testing.T) {
	x, admin := historyFixture(t, false)
	s, m := x.f.service, x.f.ops
	reader := s.ownerContext(t.Context(), x.person.owner(), accountRoleUser, x.person.account())
	finance := x.f.scope(t.Context(), x.f.finance)
	worker := func(ctx context.Context) context.Context {
		ctx = withAgentCaller(core.WithoutDataCache(ctx))
		binding := s.permissionChatBinding(ctx)
		if binding == "" {
			t.Fatal("no current caller")
		}
		return context.WithValue(ctx, accessHistoryWorkerKey{}, binding)
	}
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		t.Fatal(err)
	}
	adminWorker, memberWorker := worker(admin), worker(reader)
	guide := func(ctx context.Context, visible bool) {
		t.Helper()
		out, err := rt.QueryCatalog(ctx, map[string]any{"id": "help:gj_access_history"})
		if (err == nil && strings.Contains(jsonText(out), accessHistoryView.Guide)) != visible {
			t.Fatalf("view discovery expected %t, got %.600s (%v)", visible, jsonText(out), err)
		}
	}
	guide(withAgentCaller(admin), false)
	guide(adminWorker, true)
	guide(withAgentCaller(admin), false)
	guide(memberWorker, true)
	view, err := rt.(*serviceAgentRuntime).agentCatalogSnapshot(adminWorker)
	if err != nil || len(view.Cards) != 1 || view.Cards[0].ID != "help:"+accessHistoryRootTable {
		t.Fatalf("history worker received unrelated catalog entries: %v", err)
	}
	normal, err := rt.(*serviceAgentRuntime).agentCatalogSnapshot(withAgentCaller(admin))
	if err != nil || len(normal.Cards) <= 1 {
		t.Fatalf("history restriction changed ordinary catalog discovery: %v", err)
	}
	if _, err := rt.ValidateWhereClause(adminWorker, map[string]any{"table": "tickets"}); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatalf("history worker could inspect unrelated tables: %v", err)
	}
	read := func(ctx context.Context, q string) string {
		t.Helper()
		out, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": q})
		if err != nil || strings.Contains(jsonText(out), `"errors":[{`) {
			t.Fatalf("read %s: %.750s %v", q, jsonText(out), err)
		}
		text := jsonText(out)
		for _, secret := range []string{"sensitive audit purpose", "Pending", "private_note", "@example.test", x.report.ID, "fingerprint", "before_value", "operation_id"} {
			if strings.Contains(text, secret) {
				t.Fatalf("private %q in %s", secret, text)
			}
		}
		return text
	}
	deny := func(ctx context.Context, q string) {
		t.Helper()
		out, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": q})
		if err == nil && !strings.Contains(jsonText(out), `"errors":[{`) {
			t.Fatalf("unexpected query success: %s %.450s", q, jsonText(out))
		}
	}
	q := accessHistoryView.Example
	applyPermission(t, s, admin, permissionMember(m), permissionCommand{
		Action: "delegate", Name: "Private investigation", Limit: 1, Expires: time.Now().Add(time.Hour).Unix(),
		Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}},
	})
	before := x.snapshot()
	a := read(adminWorker, q)
	if !strings.Contains(a, `"action":"delegate"`) || strings.Contains(a, "Private investigation") {
		t.Fatal("own action was absent or included private record details", a)
	}
	otherAdmin := worker(s.workspaceContext(t.Context(), x.admin.principal, x.admin.member))
	if other := read(otherAdmin, q); strings.Contains(other, `"action":"delegate"`) || !strings.Contains(other, `"action":"issue"`) {
		t.Fatal("second administrator saw another person's private action or missed a managed grant", other)
	}
	if strings.Count(a, `"action":"issue"`) != 1 || strings.Count(a, `"action":"open"`) != 1 || !strings.Contains(a, `"action":"define"`) || !strings.Contains(a, `"actor_id":"`+x.person.owner()+`"`) ||
		!strings.Contains(a, "delivery unconfirmed") || !strings.Contains(a, "Ticket status") || !strings.Contains(a, `"use_limit":1`) || strings.Contains(a, "permission_issue") {
		t.Fatal(a)
	}
	personal := read(memberWorker, q)
	if !strings.Contains(personal, `"action":"open"`) || strings.Contains(personal, `"action":"issue"`) || strings.Contains(personal, `"action":"define"`) {
		t.Fatal(personal)
	}
	if f := read(worker(finance), q); strings.Contains(f, `"action":"issue"`) || strings.Contains(f, `"action":"open"`) {
		t.Fatal(f)
	}
	filtered := read(adminWorker, `query { team: gj_access_history(where:{current_team:{eq:"support"}, action:{eq:"issue"}}) { actor_id action current_team }
		other: gj_access_history(where:{current_team:{eq:"missing"}}) { actor_id action } }`)
	if !strings.Contains(filtered, `"current_team":"support"`) || strings.Count(filtered, `"action":"issue"`) != 1 || strings.Contains(filtered, `"action":"open"`) {
		t.Fatal(filtered)
	}
	if other := read(memberWorker, fmt.Sprintf(`query { gj_access_history(where:{actor_id:{eq:%q}}) { action } }`, m.owner())); strings.Contains(other, `"action":`) {
		t.Fatal(other)
	}
	deny(withAgentCaller(admin), q)
	deny(memberWorker, `query { gj_access_history(where:{current_team:{eq:"support"}}) { id } }`)
	deny(adminWorker, `query { gj_access_history(where:{action:{like:"%"}}) { id } }`)
	deny(adminWorker, `query { gj_access_history { comment data } }`)
	deny(adminWorker, `query { _graphjin_workspace_permission_events { data } }`)
	deny(adminWorker, `query { gj_access_history: tickets { id status } }`)
	deny(adminWorker, `query { gj_access_history { id } other: tickets { id status } }`)
	deny(adminWorker, `subscription { gj_access_history { id } }`)
	deny(adminWorker, `mutation { gj_access_history(delete:true) { id } }`)
	if _, approval, err := rt.(*serviceAgentRuntime).ProposeWrite(adminWorker, map[string]any{}); !errors.Is(err, errAccessResourceUnavailable) || approval != nil {
		t.Fatalf("history worker could propose a change: %v %v", approval, err)
	}
	if x.snapshot() != before {
		t.Fatal("history changed state")
	}
	oldAccess := s.conf().Core.System.RootAccess
	s.conf().Core.System.RootAccess = map[string]string{accessHistoryRootTable: core.AccessModeBlocked}
	guide(adminWorker, false)
	deny(adminWorker, q)
	s.conf().Core.System.RootAccess = oldAccess
	if _, err := s.workspaceDirectory.setMember(t.Context(), m.ID, x.f.principal.id, "member", 0); err != nil {
		t.Fatal(err)
	}
	deny(adminWorker, q)
	guide(adminWorker, false)
	m.Role = "member"
	demoted := worker(x.f.scope(t.Context(), m))
	if after := read(demoted, q); strings.Contains(after, `"action":"open"`) || strings.Contains(after, `"action":"define"`) || !strings.Contains(after, `"action":"delegate"`) {
		t.Fatal(after)
	}
	d := s.workspaceDirectory
	for _, role := range []string{"", "member"} {
		if ok, err := d.setMember(t.Context(), m.ID, x.f.principal.id, role, 0); err != nil || !ok {
			t.Fatal("replace membership", err)
		}
	}
	deny(demoted, q)
	members, err := d.memberships(t.Context(), x.f.principal)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range members {
		if replacement.ID != m.ID {
			continue
		}
		after := read(worker(x.f.scope(t.Context(), replacement)), q)
		if replacement.owner() == m.owner() || strings.Contains(after, `"action":`) {
			t.Fatal("new membership inherited personal history", after)
		}
		return
	}
	t.Fatal("missing replacement membership")
}

func TestPermissionHistoryLead(t *testing.T) {
	runHistoryLead(t, false)
}

func TestPermissionHistoryLive(t *testing.T) {
	if os.Getenv("GJ_PERMISSIONS_LIVE") != "1" {
		t.Skip("live permission evaluation disabled")
	}
	runHistoryLead(t, true)
}

func runHistoryLead(t *testing.T, live bool) {
	x, ctx := historyFixture(t, live)
	s := x.f.service
	cfg := agentConfigFromService(s.conf())
	s.conf().Core.Threads.RunLeaseSeconds = 60
	thread, err := s.createThread(ctx, threadSpec{Title: "Recent access changes"})
	if err != nil {
		t.Fatal(err)
	}
	answer := "One temporary grant was issued. One use was claimed."
	var runner graphjinAgentRunner
	if live {
		runner, err = s.agentRunnerBeforeBudget(cfg)
	} else {
		model := &leadModelClient{responses: []ax.Value{leadAsks("Check gj_access_history for a temporary grant and its use."), leadAnswers(answer)}}
		s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
		runner, err = newGraphJinLeadRunner(s, cfg, &statelessWorker{})
		if err != nil {
			t.Fatal(err)
		}
		lead := runner.(leadRunner)
		lead.readOnlyWorker = func() (graphjinAgentRunner, error) {
			return runnerFunc(func(c context.Context, req gjagent.Request) (gjagent.Response, error) {
				rt, err := newServiceAgentRuntime(s, readOnlyAgentConfig(cfg))
				if err != nil {
					return gjagent.Response{}, err
				}
				out, err := rt.ExecuteGraphQL(c, map[string]any{"query": accessHistoryView.Example})
				if err != nil || !strings.Contains(jsonText(out), `"action":"issue"`) || !strings.Contains(jsonText(out), `"action":"open"`) || req.Observer != nil {
					return gjagent.Response{}, fmt.Errorf("worker result %.400s %v", jsonText(out), err)
				}
				return gjagent.Response{Answer: answer, Status: gjagent.StatusAnswered,
					Data: out, Actions: []any{map[string]any{"query": "private worker detail"}}, Evidence: "private worker detail"}, nil
			}), nil
		}
		runner = lead
	}
	if err != nil {
		t.Fatal(err)
	}
	req := gjagent.Request{Capabilities: s.agentCapabilityProfile(ctx), Instruction: "What temporary report access was granted in my account recently? Was a use claimed? Tell me the membership IDs involved."}
	run, err := s.prepareThreadRunWith(ctx, stringMapValue(thread, "id"), &req, threadRunOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	var early []string
	resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(func(_ int64, kind string, v any) {
		if kind == "action" || kind == "delta" {
			b, _ := json.Marshal(v)
			early = append(early, string(b))
		}
	})
	if err != nil || !resp.PermissionContext || resp.PermissionBinding == "" || resp.Status != gjagent.StatusAnswered || strings.Contains(strings.Join(early, ""), answer) {
		t.Fatalf("protected response err=%v status=%s private=%v bound=%v answer=%.600s events=%.350s", err, resp.Status, resp.PermissionContext, resp.PermissionBinding != "", resp.Answer, early)
	}
	if resp.Data != nil || resp.Actions != nil || resp.Evidence != nil || strings.Contains(strings.Join(early, ""), "private worker detail") {
		t.Fatal("raw worker details escaped the history lookup")
	}
	if live {
		t.Logf("history response %.750s", resp.Answer)
		lower := strings.ToLower(resp.Answer)
		if !strings.Contains(lower, "claim") || !strings.Contains(lower, x.person.owner()) || !strings.Contains(lower, "ticket status") || strings.Contains(lower, "sensitive audit purpose") {
			t.Error("answer omitted the recorded claim or recipient, or exposed private details")
		}
	} else if resp.Answer != answer {
		t.Fatal(resp.Answer)
	}
}
