package serv

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func confirmReportPlan(s *graphjinService, ctx context.Context, plan *gjagent.ReportSchedulePlan, recipients ...string) error {
	input := map[string]any{"name": "Report " + plan.Capture, "schedule": map[string]any{"cron": plan.Cron, "timezone": plan.Timezone},
		"delivery_json": map[string]any{"kind": "document", "report": map[string]any{"id": plan.ID, "revision": plan.Revision, "capture": plan.Capture, "expected": plan.Version, "recipients": recipients}}}
	switch plan.Action {
	case "resume":
		input["enabled"], input["status"] = true, "active"
	case "pause":
		input["enabled"], input["status"] = false, "paused"
	}
	vars, err := json.Marshal(map[string]any{"input": input})
	if err != nil {
		return err
	}
	_, err = s.gj().GraphQL(ctx, `mutation ConfirmReportSchedule($input: gj_watchInput!) {
 gj_watch(insert: $input) { id enabled status schedule next_fire_at }
 }`, vars, nil)
	return err
}

func checkReportScheduleGuard(t *testing.T, s *graphjinService, ctx context.Context) {
	t.Helper()
	const id = "guarded_schedule"
	if err := s.insertStoreRow(ctx, "watches", map[string]any{
		"id": id, "name": "Report", "owner_id": "store_owner", "account_id": "acct_1",
		"description": "", "query": "", "condition_js": "", "last_error": "",
		"created_at": "2025-02-01T00:00:00Z", "updated_at": "2025-02-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	base, err := s.internalWatchStoreRow(ctx, id)
	if err != nil || base == nil {
		t.Fatal("read schedule", err)
	}
	update := map[string]any{"schedule_tz": "America/Vancouver", "updated_at": "2025-02-02T00:00:00Z"}
	if _, err = s.saveReportSchedule(ctx, base, update, nil); err != nil {
		t.Fatal(err)
	}
	// Even if another editor chose identical values, we lost the claim.
	if _, err = s.saveReportSchedule(ctx, base, update, nil); !errors.Is(err, errScheduleChanged) {
		t.Fatalf("stale schedule save: %v", err)
	}
}

func TestDocumentSchedulePlan(t *testing.T) {
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	v := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	tools := &documentTools{s: s}
	req := gjagent.DocumentRequest{Tool: "plan_report_schedule", DocumentRef: v.Document.DocumentRef, Capture: v.Capture, Action: "create", Cron: "0 9 * * 1", Timezone: "America/Vancouver"}
	if _, err := tools.DocumentTool(withAgentCaller(f.scoped(t, f.reader)), req); err == nil {
		t.Fatal("offered schedule for another owner")
	}
	for _, action := range []string{"create", "change", "pause", "resume"} {
		req.Action = action
		if action == "change" {
			req.Cron = "15 10 * * 1-5"
		}
		before, err := s.reportSchedule(ctx, req.DocumentRef, req.Capture)
		if err != nil {
			t.Fatal(err)
		}
		proposal, err := tools.DocumentTool(withAgentCaller(ctx), req)
		if err != nil || proposal.Schedule == nil {
			t.Fatal(action, err)
		}
		after, err := s.reportSchedule(ctx, req.DocumentRef, req.Capture)
		if err != nil || before["version"] != after["version"] || proposal.Schedule.Version != after["version"] {
			t.Fatal("proposal changed watch", err)
		}
		if err = confirmReportPlan(s, ctx, proposal.Schedule, f.member.owner()); err != nil {
			t.Fatal(action, err)
		}
		if err = confirmReportPlan(s, ctx, proposal.Schedule); err == nil {
			t.Fatal("stale confirmation removed recipients")
		}
		state, err := s.documentCommand(ctx, "", documentCommand{Action: "history", DocumentRef: req.DocumentRef, Capture: req.Capture})
		if err != nil {
			t.Fatal(err)
		}
		schedule := state.(map[string]any)["schedule"].(map[string]any)
		if schedule["cron"] != req.Cron || schedule["enabled"] != (action != "pause") || schedule["recipient_count"] != 1 {
			t.Fatal(schedule)
		}
		if action == "create" && !strings.HasSuffix(stringMapValue(schedule, "next_run_local"), " 09:00") {
			t.Fatal("wrong local fire time", schedule)
		}
		list, err := tools.DocumentTool(withAgentCaller(ctx), gjagent.DocumentRequest{Tool: "report_schedules", DocumentRef: req.DocumentRef})
		if err != nil || !strings.Contains(jsonText(list.Value), req.Cron) || strings.Contains(jsonText(list.Value), "recipients") || strings.Contains(jsonText(list.Value), "grants") {
			t.Fatal(list, err)
		}
	}
	req.Action = "change"
	req.Timezone = "invalid/timezone"
	if _, err := tools.DocumentTool(ctx, req); err == nil {
		t.Fatal("invalid time zone")
	}
}

func TestLiveDocumentSchedule(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	f := newShareFixture(t)
	s, ctx := f.svc, f.scoped(t, f.manager)
	s.setMetadataDB("")
	v := captureOrders(t, s, ctx, gjagent.DocumentRef{})
	cfg := gjagent.Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", TimeoutSeconds: 120, Selection: gjagent.SelectionConfig{Documents: os.Getenv("GJ_DOCUMENT_JEV") != "off" && os.Getenv("TYPESAFE_API_KEY") != "", Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
	runner, err := s.agentRunnerBeforeBudget(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ goal, action, cron string }{
		{"Schedule my saved Orders report for every Monday at 9 am Vancouver time.", "create", "0 9 * * 1"},
		{"When does my saved Orders report run? Explain the schedule.", "", ""},
		{"Move my saved Orders report to weekdays at 10:15 am Vancouver time.", "change", "15 10 * * 1-5"},
		{"Pause my saved Orders report schedule.", "pause", "15 10 * * 1-5"},
		{"Resume my saved Orders report schedule.", "resume", "15 10 * * 1-5"},
	} {
		req := gjagent.Request{Instruction: tc.goal, Capabilities: s.agentCapabilityProfile(ctx), Observer: func(e gjagent.ActionEvent) { t.Log(e.Tool, e.Status, e.Error) }}
		run, err := s.prepareThreadRunWith(ctx, f.tid, &req, threadRunOptions{Interactive: true})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s.chatExecutor(ctx, run, req, taskWarmStart{}, runner, "", time.Now())(nil)
		t.Log(tc.goal, resp.Answer, resp.ReportSchedule)
		if err != nil || resp.Status != gjagent.StatusAnswered {
			t.Fatal(err, resp.Status)
		}
		p := resp.ReportSchedule
		if tc.action == "" {
			if p != nil || !strings.Contains(strings.ToLower(resp.Answer), "monday") || !strings.Contains(resp.Answer, "9") || strings.Contains(resp.Answer, "8:00") || strings.Contains(strings.ToLower(resp.Answer), "conflict") {
				t.Fatal("missing schedule explanation")
			}
			continue
		}
		if p == nil || p.Action != tc.action || p.Capture != v.Capture || p.DocumentRef != v.Document.DocumentRef || p.Timezone != "America/Vancouver" || p.Cron != tc.cron {
			t.Fatal("missing or incorrect plan")
		}
		if err = confirmReportPlan(s, ctx, p); err != nil {
			t.Fatal(err)
		}
	}
}
