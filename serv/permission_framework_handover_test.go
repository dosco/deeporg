package serv

import (
	"strconv"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Bind two different rosters, reports, captures and jobs in the same
// installation. Each action has its own reviewer, scope and receipt.
func TestPermissionFrameworkHandover(t *testing.T) {
	x := frameworkLogin(t, "Team coverage", false)
	s := x.f.service
	// Frozen document releases require a versioned installation.
	if err := s.accounts.store.insert(t.Context(), storedConfigKind, storedConfigID, "", map[string]any{"test": true}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.conf().SetStoreVersion("0")
	flags := &s.conf().PermissionWorkflows
	flags.TeamReports, flags.ReportSections, flags.BotChecks = true, true, true
	compiler, err := s.gj().StoreCompilerForSource("ops", "", "tickets")
	if err != nil {
		t.Fatal(err)
	}
	insert := mustStoreDocument(gql.From("tickets").Insert(gql.Values{
		"id": gql.Param("v1"), "account_id": gql.Param("v2"), "customer_id": gql.Param("v3"),
		"status": gql.Param("v4"), "due_at": gql.Param("v5"),
	}).Returning("affected_rows"))
	type shift struct {
		team    string
		people  []workspaceMembership
		ticket  int
		minutes int64
		notes   string
		batch   string
		read    permission
	}
	shifts := []shift{
		{team: "repair", people: []workspaceMembership{x.person, enrollReportContact(t, x.f, "rae@example.test")}, ticket: 51, minutes: 10, notes: "Use the insulated gloves."},
		{team: "packing", people: []workspaceMembership{enrollReportContact(t, x.f, "lee@example.test"), enrollReportContact(t, x.f, "jai@example.test")}, ticket: 52, minutes: 25, notes: "Check the seal."},
	}
	policy := x.policyNow()
	for _, job := range shifts {
		team := workspaceTeam{ID: job.team, Name: job.team, Members: map[string]workspaceTeamRights{}}
		for _, m := range job.people {
			team.Members[m.owner()] = workspaceTeamRights{}
		}
		policy.Teams = append(policy.Teams, team)
		if _, err := compiler.PrepareDocument(insert).Exec(t.Context(), s.workspaceDirectory.db, job.ticket, x.f.ops.ID, 1, "open", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.workspaceDirectory.savePolicy(t.Context(), x.f.ops.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	owner := x.f.scope(t.Context(), x.f.ops)
	if !s.documentAllowed(owner, systemActionInsert) {
		t.Fatal("fixture cannot publish", s.sharingEnabled(), s.canReadThreadSource(owner), runtimeRoleClass(owner))
	}
	admin := s.workspaceContext(t.Context(), x.admin.principal, x.admin.member)
	installer := managedPermissionActor(x.admin)
	installer.installation = true
	batch := func(c permissionBatchCommand) permissionBatchResult {
		t.Helper()
		var preview, committed permissionBatchResult
		x.send(routePermissionBatch+"/preview", c, &preview)
		if preview.Review == "" || len(preview.Grants) != 2 {
			t.Fatal("missing two-person review")
		}
		c.Review = preview.Review
		x.send(routePermissionBatch, c, &committed)
		if committed.Batch != preview.Batch || len(committed.Grants) != 2 {
			t.Fatal("wrong batch")
		}
		return committed
	}
	for i := range shifts {
		job := &shifts[i]
		record := strconv.Itoa(job.ticket)
		report := applyPermission(t, s, admin, installer, permissionCommand{Action: "define", Name: job.team + " summary", Role: "user", MaxHours: 4,
			Scope: &recordScope{Source: "ops", Table: "tickets", Record: record, Fields: []string{"status"}}})
		doc, err := s.documentCommand(owner, "", documentCommand{Action: "create", Patch: &gjagent.DocumentPatch{Title: job.team, Put: []gjagent.DocumentBlock{
			{ID: "instructions", Kind: "markdown", Text: job.notes}, {ID: "terms", Kind: "markdown", Text: "PRIVATE_TERMS"},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		view := doc.(documentView)
		saved, err := s.documentCommand(owner, "", documentCommand{Action: "capture", DocumentRef: view.Document.DocumentRef, Digest: view.Snapshot.Digest})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().Unix()
		command := permissionBatchCommand{Request: taskRandomHex(), Team: job.team, Report: report.ID, Purpose: "Shift handover", Recipients: []permissionBatchRecipient{
			{job.people[0].owner(), permissionWindow{now - 1200, now + job.minutes*60, 1}},
			{job.people[1].owner(), permissionWindow{now - 60, now + 3600, 1}},
		}}
		batch(command)
		command.Report, command.Request = "", taskRandomHex()
		command.Section = &sectionPermissionTarget{Document: view.Document.ID, Revision: view.Document.Revision, Capture: saved.(documentView).Capture, Block: "instructions", Label: job.team + " instructions"}
		job.batch = batch(command).Batch
		for j, m := range job.people {
			ctx := s.ownerContext(t.Context(), m.owner(), accountRoleUser, m.account())
			rows := x.grants(m)
			if len(rows) != 2 {
				t.Fatalf("wrong audience %s: %d grants", job.team, len(rows))
			}
			var preview permission
			for _, g := range rows {
				if g.Team != job.team || g.Expires != command.Recipients[j].End {
					t.Fatal("recipient or time mismatch")
				}
				result, err := s.usePermission(ctx, permissionMember(m), permissionUse{g.ID, g.Authority, taskRandomHex(), "open"})
				if err != nil || len(result.Data) != 1 || strings.Contains(jsonText(result), "PRIVATE_TERMS") {
					t.Fatal("release", err)
				}
				switch g.Kind {
				case teamReportGrant:
					if g.Report != report.ID || result.Data["status"] != "open" {
						t.Fatal("summary mismatch")
					}
				case sectionPreviewGrant:
					if result.Data["preview"] == nil || strings.Contains(jsonText(result), job.notes) {
						t.Fatal("preview leaked notes")
					}
					preview = g
				default:
					t.Fatal(g.Kind)
				}
			}
			caller, err := s.currentPermissionMember(ctx)
			if err != nil {
				t.Fatal(err)
			}
			in := permissionIntent{Kind: "section", Grant: preview.ID, Limit: 1, Nonce: taskRandomHex(), Purpose: "Read the instructions", Expires: time.Unix(preview.Expires+1, 0).UTC().Format(time.RFC3339)}
			if _, err := s.planPermissions(ctx, caller, in, s.conf().storeVersion); err == nil {
				t.Fatal("past shift end")
			}
			in.Expires = time.Unix(min(now+1800, preview.Expires), 0).UTC().Format(time.RFC3339)
			plan, err := s.planPermissions(ctx, caller, in, s.conf().storeVersion)
			if err != nil || plan.approver.member.owner() != x.f.ops.owner() {
				t.Fatal("wrong reviewer", err)
			}
			id, err := s.requestPermissionApproval(ctx, plan.review.Draft, plan.review.Review)
			if err != nil {
				t.Fatal(err)
			}
			if j == 0 {
				effects := append([]gjagent.PermissionEffect{{Label: "Requested by", Text: "Membership " + m.owner()}}, plan.review.Effects...)
				if body := jsonText(effects); !strings.Contains(body, command.Section.Label) || !strings.Contains(body, preview.ID) ||
					strings.Contains(body, "PRIVATE_TERMS") || strings.Contains(body, job.notes) || strings.Contains(body, view.Document.ID) {
					t.Fatal("section review must identify the approved preview without disclosing document content")
				}
				x.decision(id, "approve", effects)
				for _, g := range x.grants(m) {
					if g.Kind == sectionReadGrant && g.Parent == preview.ID {
						job.read = g
					}
				}
				if job.read.ID == "" || job.read.Expires != preview.Expires {
					t.Fatal("child window")
				}
			} else if len(x.grants(m)) != 2 {
				t.Fatal("pending request received text access")
			}
		}
		task, err := newTaskControlPlane(s).saveTask(owner, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"goal": "Check the " + job.team + " deadline"}}, "")
		if err != nil {
			t.Fatal(err)
		}
		bot := permissionsAgent{s: s, instruction: "Check whether ticket " + record + " in ops is overdue.", botTask: stringMapValue(task, "id"), botProfile: "default"}
		_, card, err := bot.runPermissionIntent(withAgentCaller(owner), "plan_permissions", &permissionIntent{Kind: "bot_check", Source: "ops", Record: record, Purpose: job.team, Minutes: 5})
		if err != nil || card == nil {
			t.Fatal("bot request", err)
		}
		x.submit(*card, false)
		found := false
		for _, g := range x.grants(x.f.ops) {
			if g.BotCheck == nil || g.BotCheck.Task != bot.botTask {
				continue
			}
			var result permissionResult
			x.send(routePermissions+"/use", permissionUse{g.ID, g.Authority, taskRandomHex(), "open"}, &result)
			if jsonText(result.Data) != `{"overdue":true}` {
				t.Fatal("bot result", result.Data)
			}
			found = true
		}
		if !found {
			t.Fatal("missing owner-only result")
		}
	}
	batch(permissionBatchCommand{Batch: shifts[0].batch, Request: taskRandomHex()})
	for i, job := range shifts {
		m := job.people[0]
		ctx := s.ownerContext(t.Context(), m.owner(), accountRoleUser, m.account())
		v := s.viewPermission(ctx, permissionMember(m), job.read, s.conf().storeVersion, time.Now())
		result, err := s.usePermission(ctx, permissionMember(m), permissionUse{job.read.ID, job.read.Authority, taskRandomHex(), "open"})
		if i == 0 {
			if v.CanUse || v.State != "withdrawn" || err == nil || result.Data != nil {
				t.Fatal("revoked preview left a usable child", v.State, err)
			}
		} else if !v.CanUse || err != nil || len(result.Data) != 1 || result.Data["text"] != job.notes {
			t.Fatal("unrelated release changed", v.State, err)
		}
	}
}
