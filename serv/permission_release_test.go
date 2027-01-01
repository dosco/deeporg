package serv

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Disable issuance between preview and commit, and disable delivery with
// both a spent receipt and a live allowance in the same installation.
func TestPermissionWorkflowRollback(t *testing.T) {
	x := frameworkLogin(t, "Team coverage", false)
	s, m := x.f.service, x.person
	d, flags := s.workspaceDirectory, &s.conf().PermissionWorkflows
	flags.TeamReports = true
	now := time.Now().Unix()
	cmd := permissionBatchCommand{Request: taskRandomHex(), Report: x.report.ID, Purpose: "Cover",
		Recipients: []permissionBatchRecipient{{m.owner(), permissionWindow{now, now + 900, 2}}}}
	var preview, issued permissionBatchResult
	x.send(routePermissionBatch+"/preview", cmd, &preview)
	cmd.Review = preview.Review
	flags.TeamReports = false
	x.reject(routePermissionBatch, cmd)
	if len(x.grants(m)) != 0 {
		t.Fatal("a disabled operation committed")
	}
	flags.TeamReports = true
	x.send(routePermissionBatch, cmd, &issued)
	if len(issued.Grants) != 1 {
		t.Fatal("incomplete batch")
	}
	g := issued.Grants[0]
	ctx := s.ownerContext(t.Context(), m.owner(), accountRoleUser, m.account())
	a := permissionMember(m)
	use := permissionUse{g.ID, g.Authority, taskRandomHex(), "open"}
	if out, err := s.usePermission(ctx, a, use); err != nil || out.Data["status"] != "Pending" {
		t.Fatal("first authorized use", err)
	}
	flags.TeamReports = false
	if err := d.init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out, err := s.usePermission(ctx, a, use); err != nil || !out.Duplicate || out.Data != nil {
		t.Fatal("retry after rollback", err)
	}
	use.Request = taskRandomHex()
	if out, err := s.usePermission(ctx, a, use); !errors.Is(err, errPermissionEnded) || out.Data != nil {
		t.Fatal("disabled delivery", err)
	}
	stored, err := d.permission(ctx, d.db, m.ID, g.ID)
	if err != nil || stored.Used != 1 || stored.Kind != teamReportGrant || s.permissionDelivery(ctx, a, stored) == nil {
		t.Fatal("rollback lost or released a claim", err)
	}
	if s.viewPermission(ctx, a, stored, s.conf().storeVersion, time.Now()).CanUse {
		t.Fatal("disabled grant was actionable")
	}
	// A reader that only supports the older grant kinds must fail closed.
	legacy := PermissionWorkflowConfig{}
	for _, kind := range []string{teamReportGrant, sectionReadGrant, sectionPreviewGrant, botCheckGrant, "team_report_v999", "future"} {
		if legacy.allows(permission{Kind: kind}) {
			t.Fatal("reader accepted", kind)
		}
	}
	revoke := permissionBatchCommand{Batch: issued.Batch, Request: taskRandomHex()}
	var plan, revoked permissionBatchResult
	x.send(routePermissionBatch+"/preview", revoke, &plan)
	revoke.Review = plan.Review
	x.send(routePermissionBatch, revoke, &revoked)
	if len(revoked.Grants) != 1 || !revoked.Grants[0].Revoked {
		t.Fatal("disabled feature blocked revocation")
	}
	flags.TeamReports = true
	var retry permissionBatchResult
	x.send(routePermissionBatch, cmd, &retry)
	if !retry.Duplicate || len(retry.Grants) != 0 {
		t.Fatal("old request issued a replacement")
	}
	if out, err := s.usePermission(ctx, a, use); err == nil || out.Data != nil {
		t.Fatal("revoked grant resurfaced")
	}
	events, err := d.permissionHistoryRows(ctx, m)
	if err != nil || !strings.Contains(jsonText(events), `"action":"open"`) {
		t.Fatal("rollback lost the claim audit", err)
	}
}

func TestPermissionPendingRollback(t *testing.T) {
	t.Run("section", func(t *testing.T) { exerciseSection(t, "rollback") })
	t.Run("bot", func(t *testing.T) { exerciseBotCheck(t, "rollback") })
}

func TestPermissionConcurrentRosterEdit(t *testing.T) {
	x := frameworkLogin(t, "Team coverage", false)
	s, m := x.f.service, x.person
	s.conf().PermissionWorkflows.TeamReports = true
	newcomer := enrollReportContact(t, x.f, "late@example.test")
	p := x.policyNow()
	p.Teams = append(p.Teams, workspaceTeam{ID: "oncall", Name: "On call", Members: map[string]workspaceTeamRights{m.owner(): {}}})
	d := s.workspaceDirectory
	ctx := t.Context()
	p, err := d.savePolicy(ctx, m.ID, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	cmd := permissionBatchCommand{Request: taskRandomHex(), Team: "oncall", Report: x.report.ID, Purpose: "Shift",
		Recipients: []permissionBatchRecipient{{m.owner(), permissionWindow{now, now + 1800, 1}}}}
	var plan permissionBatchResult
	x.send(routePermissionBatch+"/preview", cmd, &plan)
	cmd.Review = plan.Review
	for _, team := range p.Teams {
		if team.ID == "oncall" {
			team.Members[newcomer.owner()] = workspaceTeamRights{}
		}
	}
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		<-start
		_, err := d.savePolicy(ctx, m.ID, 0, p)
		done <- err
	}()
	close(start)
	code, body := x.call(m.account(), routePermissionBatch, cmd)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code >= 500 || len(x.grants(newcomer)) != 0 {
		t.Fatal("race returned server error or expanded recipients", code)
	}
	grants := x.grants(m)
	if code == 200 && (len(grants) != 1 || grants[0].Batch != plan.Batch) || code != 200 && (code < 400 || len(grants) != 0) {
		t.Fatalf("partial roster at status %d, stored %d grants", code, len(grants))
	}
	if strings.Contains(string(body), `"committed"`) && strings.TrimSpace(string(body)) != `{"committed":true}` {
		t.Fatal("stale scope returned batch details")
	}
	if code == 200 {
		var replay permissionBatchResult
		x.send(routePermissionBatch, cmd, &replay)
		if !replay.Duplicate || replay.Batch != plan.Batch || len(replay.Grants) != 0 || len(x.grants(m)) != 1 || len(x.grants(newcomer)) != 0 {
			t.Fatal("batch retry changed the reviewed scope")
		}
	}
}

// A known grant ID, including the original authority and request ID,
// must not make an owner-only check a public MCP operation.
func checkPermissionMCP(t *testing.T, s *graphjinService, owner context.Context, u permissionUse) {
	t.Helper()
	for _, tool := range []string{"use_permission", "open_bot_check", "gj_access_history"} {
		session := mcpSessionAs(t, s, owner)
		tools, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		assertLeadDiscovery(t, session.InitializeResult().Instructions, tools.Tools)
		out, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: map[string]any{
			"id": u.ID, "request_id": u.Request, "authority": u.Authority, "action": "open",
		}})
		if err == nil || !strings.Contains(err.Error(), "unknown tool") || strings.Contains(jsonText(out), "overdue") {
			t.Fatalf("public bot result path via %s: %v", tool, err)
		}
	}
}

// Compare HTTP error shapes for two documents differing only in a hidden
// block. The viewer knows even the owner reference and the capture ID.
func checkSectionExits(t *testing.T, h *HttpService, f *shareFixture, target, control sectionPermissionTarget) {
	t.Helper()
	docs := h.AgentDocuments(nil, nil)
	safe := func(response *httptest.ResponseRecorder) {
		t.Helper()
		for _, marker := range []string{"CONTRACT_MARKER", "Hidden title", "Support report", "Repair instructions", target.Document, target.Capture, control.Document, control.Capture} {
			if strings.Contains(response.Body.String(), marker) {
				t.Fatal("private marker in response", marker)
			}
		}
		if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable document response")
		}
	}
	for _, route := range []struct {
		handler http.Handler
		path    string
	}{{docs, routeAgentDocuments}, {h.permissionHTTP(nil), routePermissions}} {
		w := shareRequest(route.handler, f.reader, route.path, "")
		if w.Code != 200 {
			t.Fatal("list unavailable", route.path, w.Code)
		}
		safe(w)
	}
	for _, action := range []string{"access", "live", "change", "capture", "frozen", "timeline", "history", "revision", "file", "status", "subscribe", "collaborate"} {
		read := func(target sectionPermissionTarget) string {
			ctx, cancel := context.WithTimeout(f.reader, 2*time.Second)
			defer cancel()
			cmd := documentCommand{Action: action, DocumentRef: gjagent.DocumentRef{ID: target.Document, Revision: target.Revision}}
			if action == "frozen" {
				cmd.Capture = target.Capture
			}
			if action == "file" {
				cmd.File = "contract"
			}
			request := httptest.NewRequest(http.MethodPost, routeAgentDocuments, strings.NewReader(jsonText(cmd))).WithContext(ctx)
			request.Header.Set("Content-Type", "application/json")
			if action == "subscribe" || action == "collaborate" {
				request.Header.Set("Accept", "text/event-stream")
			}
			w := httptest.NewRecorder()
			docs.ServeHTTP(w, request)
			safe(w)
			if w.Code < 400 || w.Code >= 500 || ctx.Err() != nil {
				t.Fatal("section granted document access or hung", action, w.Code)
			}
			return jsonText([]any{w.Code, w.Body.String(), w.Header().Get("Content-Type")})
		}
		if read(target) != read(control) {
			t.Fatal("hidden block changed denial", action)
		}
	}
}

func TestPermissionClaimAgainstEdit(t *testing.T) {
	for _, action := range []string{"renew", "revoke", "withdraw"} {
		t.Run(action, func(t *testing.T) {
			f := newWorkspaceAccessFixture(t)
			s, a := f.service, permissionMember(f.ops)
			ctx := f.scope(t.Context(), f.ops)
			d := s.workspaceDirectory
			p := applyPermission(t, s, ctx, a, permissionCommand{
				Action: "delegate", Name: "Ticket check", Limit: 1, Expires: time.Now().Add(time.Minute).Unix(),
				Scope: &recordScope{Source: "ops", Table: "tickets", Record: "42", Fields: []string{"status"}},
			})
			c := permissionCommand{Action: action, Request: taskRandomHex(), ID: p.ID, Revision: p.Revision}
			if action == "renew" {
				c.Expires = p.Expires + 60
			}
			edit := func() error {
				_, err := s.changePermission(ctx, a, c, false)
				return err
			}
			if action == "withdraw" {
				policy, err := d.currentPolicy(t.Context(), f.ops.ID)
				if err != nil {
					t.Fatal(err)
				}
				delete(policy.Assignments, f.ops.owner())
				edit = func() error {
					_, err := d.savePolicy(t.Context(), f.ops.ID, 0, policy)
					return err
				}
			} else {
				preview, err := s.changePermission(ctx, a, c, true)
				if err != nil {
					t.Fatal(err)
				}
				c.Review = preview.Review
			}
			begin, changed := make(chan struct{}), make(chan error, 1)
			go func() { <-begin; changed <- edit() }()
			use := permissionUse{p.ID, p.Authority, taskRandomHex(), "open"}
			close(begin)
			out, readErr := s.usePermission(ctx, a, use)
			editErr := <-changed
			saved, err := d.permission(t.Context(), d.db, f.ops.ID, p.ID)
			if err != nil {
				t.Fatal(err)
			}
			if readErr != nil && out.Data != nil || readErr == nil && (out.Data["status"] != "open" || saved.Used != 1) {
				t.Fatal("unexpected disclosure", readErr, saved.Used)
			}
			if action == "withdraw" {
				// A withdrawal may follow a committed claim but precede delivery.
				if editErr != nil || saved.Used > 1 {
					t.Fatal("withdrawal failed", editErr)
				}
			} else if editErr == nil {
				if saved.Used != 0 || saved.Authority != p.Authority+1 || readErr == nil || saved.Revoked != (action == "revoke") {
					t.Fatal("old allowance survived an edit")
				}
			} else if !errors.Is(editErr, errWorkspacePolicyConflict) || saved.Used != 1 || readErr != nil {
				t.Fatal("a claim and a competing edit must have one winner", readErr, editErr)
			}
			for _, request := range []string{use.Request, taskRandomHex()} {
				use.Request = request
				retry, err := s.usePermission(f.scope(t.Context(), f.ops), a, use)
				if retry.Data != nil || err == nil && !retry.Duplicate {
					t.Fatal("prior authority released a second result")
				}
			}
		})
	}
}
