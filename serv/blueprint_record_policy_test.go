package serv

import (
	"errors"
	"strconv"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func queuePolicy(automatic bool, daily, total int) permissionCommand {
	return permissionCommand{Action: "delegate", Name: "South dispatch holds", Scope: &recordScope{
		Source: "app", Table: "dispatches", Fields: []string{"status"}, From: "queued", To: "held"},
		ActionPolicy: &recordActionPolicy{Field: "region", Equals: "south", Daily: daily, Automatic: automatic},
		Expires:      time.Now().Add(2 * time.Hour).Unix(), Limit: total, Request: taskRandomHex()}
}

func (f *protocolFixture) addQueue(t *testing.T, id int) {
	t.Helper()
	r, err := gql.From("dispatches").Insert(gql.Values{"id": id, "region": "south", "status": "queued"}).Returning("id").Run(f.ship, f.s.gj())
	if err != nil || len(r.Errors) != 0 {
		t.Fatal(r, err)
	}
}

func (f *protocolFixture) queueState(t *testing.T, id int) string {
	t.Helper()
	data, err := f.s.permissionData(f.ship, permission{Scope: recordScope{Source: "app", Table: "dispatches", Record: strconv.Itoa(id), Fields: []string{"status"}}})
	if err != nil {
		t.Fatal(err)
	}
	return stringMapValue(data, "status")
}

func (f *protocolFixture) policyCommand(t *testing.T, w standingWorkflow, c blueprintCommand) standingView {
	t.Helper()
	v, err := f.s.standingCommand(f.ship, w, c, time.Now().UTC(), time.Time{})
	if err != nil {
		t.Fatal(c.Action, err)
	}
	return v
}

func (f *protocolFixture) startPolicy(t *testing.T, w standingWorkflow, m standingMapping, p permissionView) standingView {
	t.Helper()
	m.Count.Grant = blueprintGrant{p.ID, p.Authority}
	c := blueprintCommand{Action: "preview", Monitor: &m}
	v := f.policyCommand(t, w, c)
	if v.Policy == nil || v.Policy.Used != p.Used || v.Policy.Daily != p.ActionPolicy.Daily || v.Review == "" {
		t.Fatal("policy preview", v)
	}
	c.Action, c.Review = "activate", v.Review
	return f.policyCommand(t, w, c)
}

func (f *protocolFixture) policyRow(t *testing.T, w standingWorkflow, p permissionView, key string) map[string]any {
	t.Helper()
	m, _, err := f.s.loadStanding(f.ship, w)
	if err != nil {
		t.Fatal(err)
	}
	id := m.Requests[documentHash(p.ID, key)].ID
	row, err := f.s.approvalRow(f.ship, id)
	if err != nil || row == nil {
		t.Fatal("no reservation", key, err, m.Requests)
	}
	return row
}

func TestBlueprintRecordPolicy(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(map[bool]string{true: "automatic", false: "review"}[automatic], func(t *testing.T) {
			f, w, m := countActionFixture(t)
			f.addQueue(t, 7003)
			f.addQueue(t, 7004)
			// Installation autonomy alone never turns an Inbox policy into an automatic one.
			f.s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "dispatches", Level: gjagent.AutonomyNotify, MaxRows: 1}}
			a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
			p := applyPermission(t, f.s, f.ship, a, queuePolicy(automatic, 2, 4))
			if p.CanUse || p.CanPropose || p.Kind != recordPolicyGrant || p.Scope.Record != "" {
				t.Fatal(p)
			}
			if _, err := f.s.usePermission(f.ship, a, permissionUse{ID: p.ID, Authority: p.Authority, Action: "propose", Request: taskRandomHex()}); err == nil {
				t.Fatal("ordinary use dispatched a policy")
			}
			f.db.SetMaxOpenConns(1)
			v := f.startPolicy(t, w, m, p)
			if v.Policy == nil || v.Policy.Used != 2 || v.Policy.Today != 2 || v.ActionStatus != "daily_limit" || v.Outcomes[0].Requests != 2 {
				t.Fatalf("wrong usage %#v %+v", v.Policy, v)
			}
			saved := f.policyRow(t, w, p, "7001")
			binding, err := f.s.reportAssignment(f.ship, w.ReportTask)
			definition, ok := blueprintByName(binding.Mapping.Name)
			if err != nil || !ok || saved["origin_bot_id"] != participantBotID(f.ship, binding.Mapping.Profile) || saved["origin_blueprint"] != binding.Mapping.Name || saved["origin_revision"] != definition.digest() {
				t.Fatalf("lost the assigned bot or pinned release: %v, %+v", err, inheritedApprovalSource(saved))
			}
			if automatic {
				if int64MapValue(saved, "wait_from_us") != 0 || int64MapValue(saved, "wait_until_us") != 0 || saved["wait_end"] != "" {
					t.Fatal("automatic write counted as human wait")
				}
				if v.Policy.Verified != 2 || v.Policy.Pending != 0 || f.queueState(t, 7001) != "held" || f.queueState(t, 7003) != "held" {
					t.Fatal("unverified automatic result", v.Policy)
				}
				if row := f.policyRow(t, w, p, "7001"); stringMapValue(row, "decided_by") != "autonomy:data.update:dispatches:notify" {
					t.Fatal("missing decision", row)
				}
			} else {
				if v.Policy.Pending != 2 || f.queueState(t, 7001) != "queued" {
					t.Fatal("unapproved change", v.Policy)
				}
				row := f.policyRow(t, w, p, "7001")
				if result, err := f.decide(row); err != nil || result["status"] != approvalStatusExecuted {
					t.Fatal(result, err)
				}
				row = f.policyRow(t, w, p, "7003")
				f.change(t, "dispatches", 7003, gql.Values{"region": "east"})
				if result, err := f.decide(row); err == nil && result["status"] == approvalStatusExecuted || f.queueState(t, 7003) != "queued" {
					t.Fatal("changed region passed")
				}
			}
			f.addQueue(t, 7005)
			next := f.policyCommand(t, w, blueprintCommand{Action: "check", Expected: v.Revision})
			if next.Policy.Used != 2 || next.Case != v.Case || f.queueState(t, 7002) != "queued" || f.queueState(t, 7004) != "queued" || f.queueState(t, 7005) != "queued" {
				t.Fatal("crossed region or daily limit", next)
			}
		})
	}
}

func TestBlueprintPolicyBounds(t *testing.T) {
	f, _, _ := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	if _, err := f.s.changePermission(f.ship, a, queuePolicy(true, 1, 2), true); !errors.Is(err, errPolicyAutonomy) {
		t.Fatal("automatic without rule", err)
	}
	for _, change := range []func(*permissionCommand){
		func(c *permissionCommand) { c.Scope.Record = "7001" }, func(c *permissionCommand) { c.ActionPolicy.Field = "id" },
		func(c *permissionCommand) { c.ActionPolicy.Daily = 0 }, func(c *permissionCommand) { c.ActionPolicy.Daily = 3 },
		func(c *permissionCommand) { c.ActionPolicy.Equals = "" }, func(c *permissionCommand) { c.Trigger = "watch" },
		func(c *permissionCommand) { c.Recipient = "other" }, func(c *permissionCommand) { c.Scope.Fields = nil },
	} {
		c := queuePolicy(false, 1, 2)
		change(&c)
		if _, err := f.s.changePermission(f.ship, a, c, true); err == nil {
			t.Fatal("unsafe policy", c)
		}
	}
	now := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	p := permission{ActionPolicy: &recordActionPolicy{Daily: 2}, Limit: 3}
	p.claim(now)
	p.claim(now)
	if p.remainingToday(now) != 0 || p.remainingToday(now.Add(time.Second)) != 1 {
		t.Fatal("daily or total limit", p)
	}
	p.claim(now.Add(time.Second))
	if p.remainingToday(now.Add(25*time.Hour)) != 0 || p.DayUsed != 1 {
		t.Fatal("spent policy replenished", p)
	}
}

func TestBlueprintPolicyDelivery(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
	s.conf().Agent.Autonomy = []gjagent.AutonomyRule{{Action: "data.update", Table: "dispatches", Level: gjagent.AutonomyAuto, MaxRows: 1}}
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, s, f.ship, a, queuePolicy(true, 4, 4))
	v := f.startPolicy(t, w, m, p)
	if v.Case != "" || v.Policy.Used != 0 {
		t.Fatal("spent before breach", v)
	}
	tick := f.scheduledCountTick(t, w, m)
	f.addQueue(t, 7003)
	revenueSQL(t, f.db, "CREATE TRIGGER stop_approval BEFORE INSERT ON _graphjin_approvals BEGIN SELECT RAISE(ABORT,'interrupted'); END")
	first := tick()
	key := blueprintGrant{p.ID, p.Authority}
	if grant, err := s.unclaimedCountGrant(f.ship, key); err != nil || grant.Used != 0 || len(grant.Claims) != 0 || len(first.Requests) != 0 || first.Case == "" || f.queueState(t, 7001) != "queued" {
		t.Fatal("partial claim", err, first)
	}
	revenueSQL(t, f.db, "DROP TRIGGER stop_approval")
	second := tick()
	if len(second.Requests) != 1 || second.Case != first.Case || f.queueState(t, 7001) != "held" || f.queueState(t, 7003) != "queued" {
		t.Fatal("did not stop at threshold", second)
	}
	f.change(t, "dispatches", 7003, gql.Values{"status": "held"})
	if m := tick(); m.RecoveryChecks != 1 || m.Case == "" {
		t.Fatal("wrong recovery", m)
	}
	if m := tick(); m.Recovered != 1 || m.Case != "" {
		t.Fatal("did not recover", m)
	}
	f.change(t, "dispatches", 7001, gql.Values{"status": "queued"})
	f.change(t, "dispatches", 7003, gql.Values{"status": "queued"})
	again := tick()
	if again.Case == "" || again.Case == first.Case || f.queueState(t, 7001) != "held" || f.queueState(t, 7003) != "queued" {
		t.Fatal("new case did not reuse policy", again)
	}
	if grant, err := s.unclaimedCountGrant(f.ship, key); err != nil || grant.Used != 2 {
		t.Fatal("duplicate claim", err, grant)
	}
}

func TestBlueprintPolicySharedLimit(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, s, f.ship, a, queuePolicy(false, 2, 2))
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Pending != 1 {
		t.Fatal(v.Policy)
	}
	first := f.policyRow(t, w, p, "7001")
	f.addQueue(t, 7003)
	f.addQueue(t, 7004)
	b, err := s.reportAssignment(f.ship, w.ReportTask)
	if err != nil {
		t.Fatal(err)
	}
	b.Mapping.Maximum = 2
	cmd := blueprintCommand{Action: "preview", Mapping: b.Mapping}
	preview, err := s.runBlueprint(f.ship, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Action, cmd.Review = "activate", preview.Review
	report, err := s.runBlueprint(f.ship, "", cmd)
	if err != nil || report.Task == w.ReportTask {
		t.Fatal(report, err)
	}
	other := reportMonitor(report.Task)
	p.Used = 1
	next := f.startPolicy(t, other, m, p)
	if next.ActionStatus != "exhausted" || next.Policy.Used != 2 || next.Policy.Pending != 1 || next.Outcomes[0].Requests != 1 {
		t.Fatal(next)
	}
	second := f.policyRow(t, other, p, "7003")
	if result, err := f.decide(first); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("exhaustion invalidated prior claim", result, err)
	}
	check := f.policyCommand(t, w, blueprintCommand{Action: "check", Expected: v.Revision})
	if check.ActionStatus != "exhausted" || check.Policy.Verified != 1 || check.Policy.Used != 2 {
		t.Fatal(check)
	}
	grant, err := s.workspaceDirectory.permission(f.ship, s.workspaceDirectory.db, a.account, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	applyPermission(t, s, f.ship, a, permissionCommand{Action: "revoke", ID: p.ID, Revision: grant.Revision})
	if result, err := f.decide(second); err == nil && result["status"] == approvalStatusExecuted || f.queueState(t, 7003) != "queued" {
		t.Fatal("revoked claim executed", result)
	}
}

func TestBlueprintPolicyRestart(t *testing.T) {
	f, w, m := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, queuePolicy(false, 3, 5))
	v := f.startPolicy(t, w, m, p)
	first := f.policyRow(t, w, p, "7001")
	f.policyCommand(t, w, blueprintCommand{Action: "stop", Expected: v.Revision})
	p.Used = 1
	f.addQueue(t, 7003)
	next := f.startPolicy(t, w, m, p)
	if next.Case != v.Case || next.Policy.Pending != 1 || next.Policy.Other != 1 || next.Policy.Used != 2 {
		t.Fatal("stale request after restart", next.Policy)
	}
	if result, err := f.decide(first); err == nil && result["status"] == approvalStatusExecuted || f.queueState(t, 7001) != "queued" {
		t.Fatal("old request executed", result)
	}
	second := f.policyRow(t, w, p, "7003")
	if result, err := f.decide(second); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal("new request failed", result, err)
	}
}

func TestBlueprintPolicyRecheckCount(t *testing.T) {
	f, w, m := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, queuePolicy(false, 3, 5))
	f.addQueue(t, 7003)
	f.change(t, "dispatches", 7002, gql.Values{"status": "held"})
	v := f.startPolicy(t, w, m, p)
	if v.Policy.Pending != 2 {
		t.Fatal(v.Policy)
	}
	first := f.policyRow(t, w, p, "7001")
	if result, err := f.decide(first); err != nil || result["status"] != approvalStatusExecuted {
		t.Fatal(result, err)
	}
	second := f.policyRow(t, w, p, "7003")
	if result, err := f.decide(second); err == nil && result["status"] == approvalStatusExecuted || f.queueState(t, 7003) != "queued" {
		t.Fatal("late decision after breach cleared", result)
	}
}

func TestBlueprintPolicyConcurrentDiscovery(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	c := queuePolicy(false, 2, 4)
	c.ActionPolicy.Equals = "west"
	p := applyPermission(t, s, f.ship, a, c)
	opts, err := s.countActionOptions(f.ship)
	found := false
	for _, o := range opts {
		if o.ID == p.ID && o.ActionPolicy != nil && o.ActionPolicy.Equals == "west" && o.Limit == 4 {
			found = true
		}
	}
	if err != nil || !found {
		t.Fatal("policy was not selectable", err, opts)
	}
	if opts, err := s.countActionOptions(f.finance); err != nil || len(opts) != 0 {
		t.Fatal("policy visible to another member", err, opts)
	}
	v := f.startPolicy(t, w, m, p)
	if v.Case == "" || v.Policy.Used != 0 {
		t.Fatal(v)
	}
	mon, _, err := s.loadStanding(f.ship, w)
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.standingInput(f.ship, w, mon, true)
	if err != nil {
		t.Fatal(err)
	}
	f.change(t, "dispatches", 7001, gql.Values{"region": "west"})
	// Both workers have the same case snapshot, with no known requests.
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- s.requestCountAction(f.ship, w, mon, in) }()
	}
	close(start)
	e1, e2 := <-results, <-results
	saved, _, err := s.loadStanding(f.ship, w)
	if err != nil || len(saved.Requests) != 1 || saved.Outcomes[0].Requests != 1 || e1 != nil && e2 != nil {
		t.Fatal("parallel claims", e1, e2, err, saved)
	}
	key := blueprintGrant{p.ID, p.Authority}
	grant, err := s.unclaimedCountGrant(f.ship, key)
	if err != nil || grant.Used != 1 || grant.DayUsed != 1 || len(grant.Claims) != 1 {
		t.Fatal("limits", err, grant)
	}
	row := f.policyRow(t, w, p, "7001")
	if _, err := s.decideApproval(f.ship, stringMapValue(row, "id"), "reject", stringMapValue(row, "hash")); err != nil {
		t.Fatal(err)
	}
	if err := s.requestCountAction(f.ship, w, mon, in); err != nil {
		t.Fatal(err)
	}
	grant, err = s.unclaimedCountGrant(f.ship, key)
	if err != nil || grant.Used != 1 {
		t.Fatal("repeated a rejection", grant, err)
	}
}

func TestBlueprintPolicyOversize(t *testing.T) {
	f, w, m := countActionFixture(t)
	a := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, f.s, f.ship, a, queuePolicy(false, 1, 4))
	for i := 0; i < standingRowLimit; i += 50 {
		rows := make([]gql.Values, 0, 50)
		for j := 0; j < 50; j++ {
			rows = append(rows, gql.Values{"id": 8000 + i + j, "region": "south", "status": "queued"})
		}
		res, err := gql.From("dispatches").Insert(gql.Bind(rows)).Returning("id").Run(f.ship, f.s.gj())
		if err != nil || len(res.Errors) > 0 {
			t.Fatal(res, err)
		}
	}
	m.Count.Grant = blueprintGrant{p.ID, p.Authority}
	if _, err := f.s.standingCommand(f.ship, w, blueprintCommand{Action: "preview", Monitor: &m}, time.Now(), time.Time{}); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatal("oversize selection did not stop", err)
	}
	if grant, err := f.s.unclaimedCountGrant(f.ship, m.Count.Grant); err != nil || grant.Used != 0 {
		t.Fatal("partial use", err)
	}
}
