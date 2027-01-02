package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func pulseResultFor(t *testing.T, s *graphjinService, ctx context.Context, id string) *pulseResult {
	t.Helper()
	owner, _ := artifactUserID(ctx)
	snap := s.explorePulse(ctx, "", owner, "decisions", "approval_"+id, "", false, time.Now())
	if snap.Result == nil || snap.Partial {
		t.Fatalf("result unavailable %+v", snap)
	}
	return snap.Result
}

func TestPulseMetricResult(t *testing.T) {
	for _, which := range []string{"hit", "miss", "error", "reject"} {
		t.Run(which, func(t *testing.T) {
			s, db, ctx, rt, m := metricOutcomeFixture(t)
			_, ap, err := rt.ProposeWrite(ctx, metricProposal(m.ID))
			if err != nil || ap == nil {
				t.Fatal(err)
			}
			id := "approval_" + ap.ID
			h := &HttpService{}
			h.Store(s)
			get := func(c context.Context, query string) pulseSnapshot {
				t.Helper()
				rec := httptest.NewRecorder()
				h.pulseHTTP(nil, nil).ServeHTTP(rec, httptest.NewRequest("GET", routePulse+query, nil).WithContext(c))
				var snap pulseSnapshot
				if rec.Code != 200 || rec.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(rec.Body.Bytes(), &snap) != nil {
					t.Fatal(rec.Code, rec.Body.String())
				}
				for _, v := range []string{"subscriptions", "query", "variables", "preview", "scope", "hash", "outcome_value", "formula", "private_error"} {
					if strings.Contains(rec.Body.String(), v) {
						t.Fatalf("revealed %s in %s", v, rec.Body)
					}
				}
				return snap
			}
			cmd := "approve"
			if which == "reject" {
				cmd = "reject"
			}
			if _, err = s.decideApproval(ctx, ap.ID, cmd, ap.Hash); err != nil {
				t.Fatal(err)
			}
			snap := get(ctx, "?review="+id)
			r := snap.Result
			if r == nil || snap.Review != nil {
				t.Fatalf("expected resolved focus %+v", snap)
			}
			if r.Requested == nil || r.Decided == nil || r.Decided.Before(*r.Requested) || r.At == nil || r.At.Before(*r.Decided) {
				t.Fatalf("missing or disordered decision times %+v", r)
			}
			if which == "reject" {
				if r.Decision != "rejected" || r.Execution != "" || r.Outcome != "" || r.Due != nil {
					t.Fatal(r)
				}
				return
			}
			if r.Execution != "executed" || r.Outcome != "pending" || r.Due == nil || len(r.Measures) != 1 || r.Measures[0].Actual != "" || r.Measures[0].Projected != "290000" || r.Investigation != nil {
				t.Fatalf("pending %+v", r)
			}
			if which == "miss" {
				if _, err = db.Exec("UPDATE subscriptions SET mrr_cents=310000 WHERE id=2"); err != nil {
					t.Fatal(err)
				}
			}
			if which == "error" {
				if _, err = db.Exec("DROP TABLE subscriptions"); err != nil {
					t.Fatal(err)
				}
			}
			at := time.Now().Add(3 * time.Hour)
			if n, err := s.sweepOutcomeChecks(ctx, at); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			list := get(ctx, "?view=explore")
			if list.Explore == nil || list.Partial || len(list.Explore.Records) != 1 || list.Explore.Records[0].State != which {
				t.Fatalf("list %+v", list.Explore)
			}
			path := "?view=explore&section=decisions&result=" + id
			requested, decided := *r.Requested, *r.Decided
			r = get(ctx, path).Result
			if r == nil || r.Checked == nil || r.Outcome != which || r.Investigation != nil || r.Due != nil {
				t.Fatalf("settled %+v", r)
			}
			if r.Requested == nil || r.Decided == nil || !r.Requested.Equal(requested) || !r.Decided.Equal(decided) {
				t.Fatal("the later check changed the waiting interval")
			}
			if which == "error" {
				if r.Measures[0].Actual != "" || r.Thread != "" {
					t.Fatal(r)
				}
				return
			}
			if _, err = db.Exec("UPDATE subscriptions SET mrr_cents=9007199254740993 WHERE id=2"); err != nil {
				t.Fatal(err)
			}
			r = get(ctx, path+"&investigate=1").Result
			if r.Investigation == nil || r.Investigation.Total != "9007199254740993" || len(r.Investigation.Contributors) != 1 || r.Investigation.Contributors[0].Value != "9007199254740993" || r.Measures[0].Actual == r.Investigation.Total {
				t.Fatalf("current %+v vs historical %+v", r.Investigation, r.Measures)
			}
			if r.Measures[0].Actual != map[string]string{"miss": "310000", "hit": "290000"}[which] {
				t.Fatal(r)
			}
			if other := get(approvalUserCtx("bob"), path); other.Result != nil {
				t.Fatal("another owner")
			}
			if other := get(context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "elsewhere"}), path); other.Result != nil {
				t.Fatal("another account")
			}
			if other := s.explorePulse(ctx, "other", "alice", "decisions", id, "", true, time.Now()); other.Result != nil {
				t.Fatal("another namespace")
			}
			for _, other := range []context.Context{core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}), contextWithUserRole(ctx, "limited")} {
				got := s.explorePulse(other, "", "alice", "decisions", id, "", true, time.Now())
				if got.Result != nil && (got.Result.State != "unknown" || got.Result.Title != "" || got.Result.Investigation != nil || len(got.Result.Measures) > 0) {
					t.Fatal("access changed", got.Result)
				}
			}
			if _, _, err = s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
				t.Fatal(err)
			}
			if r = get(ctx, path+"&investigate=1").Result; r == nil || r.State != "unknown" || r.Title != "" || len(r.Measures) > 0 || r.CanInvestigate {
				t.Fatalf("revision changed %+v", r)
			}
		})
	}
}

func TestPulseMonitorDecision(t *testing.T) {
	f := newMonitor(t, 3, true)
	f.start()
	at := time.Now().Add(3 * time.Hour)
	f.sweep(at, 1)
	r := pulseResultFor(t, f.s, f.ctx, f.id)
	if r.Outcome != "pending" || r.Required != 3 || r.Checks != 1 || len(r.Measures) != 2 || r.Due == nil {
		t.Fatalf("first observation %+v", r)
	}
	f.exec("UPDATE subscriptions SET mrr_cents=1360000 WHERE id=1")
	f.sweep(at.Add(3*time.Hour), 1)
	for range 3 {
		r = pulseResultFor(t, f.s, f.ctx, f.id)
		if r.Outcome != "miss" || r.Checks != 2 || len(r.Measures) != 2 || r.Measures[1].Gap != "50000" || r.ReviewID != "approval_"+f.history(f.id).RecoveryApproval {
			t.Fatalf("miss %+v", r)
		}
	}
	f.count(2)
	child := f.row(strings.TrimPrefix(r.ReviewID, "approval_"))
	if _, err := f.s.decideApproval(f.ctx, stringMapValue(child, "id"), "approve", stringMapValue(child, "hash")); err != nil {
		t.Fatal(err)
	}
	r = pulseResultFor(t, f.s, f.ctx, f.id)
	if r.Outcome != "miss" || r.ReviewID != "" || r.Recovery == nil || r.Recovery.State != "pending" {
		t.Fatalf("recovery %+v", r)
	}
	f.count(2)
}

func TestPulseCaseFollowsDecision(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	cmd := blueprintCommand{Action: "preview", Monitor: &m}
	v, err := s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Action, cmd.Review = "activate", v.Review
	if _, err = s.standingCommand(f.ship, w, cmd, time.Now(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	mon, _, err := s.loadStanding(f.ship, w)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.approvalRow(f.ship, mon.CountApproval)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	if res, err := f.decide(row); err != nil || res["status"] != "executed" {
		t.Fatal(res, err)
	}
	check := func(state string, n int) {
		t.Helper()
		r := pulseResultFor(t, s, f.ship, mon.CountApproval)
		if r.Execution != "executed" || r.Case == nil || r.Case.State != state || r.Case.Checks != n || r.Outcome != "" || strings.Contains(mustMarshalString(r), mon.Case) {
			t.Fatalf("result %+v case %+v", r, r.Case)
		}
	}
	check("monitoring", 0)
	tick := f.scheduledCountTick(t, w, m)
	for _, id := range []int{7001, 7002} {
		f.change(t, "dispatches", id, gql.Values{"status": "held"})
	}
	tick()
	check("monitoring", 1)
	check("monitoring", 1)
	closed := tick()
	check("recovered", 0)
	if strings.Contains(mustMarshalString(closed.view(1, nil)), "case_key") {
		t.Fatal("private join exposed")
	}
	for _, id := range []int{7001, 7002} {
		f.change(t, "dispatches", id, gql.Values{"status": "queued"})
	}
	tick()
	check("recovered", 0)
	owner, _ := artifactUserID(f.ship)
	list := s.explorePulse(f.ship, "", owner, "cases", "", "", false, time.Now())
	if list.Partial || list.Explore == nil || len(list.Explore.Records) != 2 || list.Explore.Records[0].State != "monitoring" || list.Explore.Records[1].State != "recovered" {
		t.Fatalf("case list %+v", list.Explore)
	}
	other, _ := artifactUserID(f.finance)
	if got := s.explorePulse(f.finance, "", other, "decisions", "approval_"+mon.CountApproval, "", false, time.Now()); got.Result != nil {
		t.Fatal("another member opened case")
	}
}
