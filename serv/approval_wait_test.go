package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Unlike the live queue, a historical read must include requests already
// settled today, and must exclude everything before a known waiting start.
func TestApprovalWaitAsOf(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	const bot = "research"
	rowFor := func(id string) map[string]any {
		row, err := s.approvalRow(ctx, id)
		if err != nil || row == nil {
			t.Fatal(err)
		}
		return row
	}
	turn := withRunSpeaker(ctx, "t", "r", bot)
	_, a, err := rt.ProposeWrite(turn, map[string]any{"query": approvalTestWrite})
	if err != nil || a == nil {
		t.Fatal(err)
	}
	first := rowFor(a.ID)
	from, expiry := int64MapValue(first, "wait_from_us"), int64MapValue(first, "wait_until_us")
	if from <= 0 || expiry <= from || first["origin_bot_id"] != bot || first["origin_blueprint"] != "" || first["wait_end"] != approvalStatusExpired {
		t.Fatalf("incomplete request %d %d %+v", from, expiry, inheritedApprovalSource(first))
	}
	// Include rows with missing history and a different owner in the same store.
	for _, v := range []struct{ id, owner, status string }{{"old", "user_1", "pending"}, {"automatic", "user_1", "approved"}, {"other", "user_2", "pending"}} {
		input := map[string]any{"id": v.id, "status": v.status, "owner_id": v.owner, "account_id": workAccountID(ctx), "created_at": first["created_at"], "expires_at": first["expires_at"], "hash": "h", "query": approvalTestWrite}
		if v.id == "old" {
			err = s.insertStoreRow(ctx, "approvals", input)
		} else {
			err = s.insertApproval(ctx, input)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	assertAt := func(c context.Context, owner string, at int64, n int) {
		t.Helper()
		q := s.storeQuery("approvals", "origin_bot_id count_id").Where(workOwnerScope(c, owner), gql.Eq("namespace", "")).AsOf(at)
		rows, e := s.internalStoreRows(c, q)
		if e != nil || len(rows) != n || n == 1 && (int64MapValue(rows[0], "count_id") != 1 || rows[0]["origin_bot_id"] != bot) {
			t.Fatalf("at %d want %d got %v %v", at, n, rows, e)
		}
	}
	assertAt(ctx, "user_1", from-1, 0)
	assertAt(ctx, "user_1", from, 1)
	assertAt(ctx, "user_1", expiry-1, 1)
	assertAt(ctx, "user_1", expiry, 0)
	assertAt(context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "other"}), "user_1", from, 0)
	if err := s.claimApproval(ctx, first); err != nil {
		t.Fatal(err)
	}
	claimed := rowFor(a.ID)
	until := int64MapValue(claimed, "wait_until_us")
	if claimed["wait_end"] != "approved" || until <= from || until >= expiry {
		t.Fatal("claim did not end wait", until)
	}
	// A stale pending request cannot overwrite the first decision.
	if _, err = s.transitionApproval(ctx, first, approvalChange{from: approvalStatusPending, status: approvalStatusRejected}); !errors.Is(err, errApprovalDecided) {
		t.Fatal("lost race", err)
	}
	if _, err = s.transitionApproval(ctx, claimed, approvalChange{from: approvalStatusApproved, status: approvalStatusFailed, message: "private execution failure"}); err != nil {
		t.Fatal(err)
	}
	final := rowFor(a.ID)
	if int64MapValue(final, "wait_until_us") != until || final["wait_end"] != "approved" || final["origin_bot_id"] != bot || final["decided_at"] == claimed["decided_at"] {
		t.Fatal("settlement rewrote historical decision")
	}
	assertAt(ctx, "user_1", from, 1)
	assertAt(ctx, "user_1", until, 0)
	for _, private := range strings.Fields(approvalWaitFields) {
		if strings.Contains(jsonText(approvalAPIRow(final, time.Now())), private) {
			t.Fatalf("leaked %s", private)
		}
	}
}

func TestApprovalWaitDeadline(t *testing.T) {
	_, s, _ := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	start := time.Date(2027, 1, 2, 12, 0, 0, 123456000, time.FixedZone("offset", 3600))
	cut := start.Add(17 * time.Minute)
	lease := approvalWatchLease{Expires: cut}
	input := map[string]any{"id": "early", "account_id": workAccountID(ctx), "owner_id": "user_1", "status": approvalStatusPending, "created_at": start.Format(time.RFC3339Nano), "expires_at": start.Add(time.Hour).Format(time.RFC3339Nano), "hash": "h", "query": approvalTestWrite, "summary_json": jsonText(map[string]any{"watch_lease": lease})}
	if err := s.insertApproval(ctx, input); err != nil {
		t.Fatal(err)
	}
	r, err := s.approvalRow(ctx, "early")
	if err != nil || int64MapValue(r, "wait_from_us") != start.UnixMicro() || int64MapValue(r, "wait_until_us") != cut.UnixMicro() {
		t.Fatal("incorrect lease window", err)
	}
	for _, d := range []time.Duration{-time.Microsecond, 0, time.Hour} {
		at := cut.Add(d)
		until, reason := approvalWaitEnd(r, approvalStatusRejected, at.Format(time.RFC3339Nano))
		if d < 0 && (reason != "rejected" || until != at.UnixMicro()) || d >= 0 && (reason != "expired" || until != cut.UnixMicro()) {
			t.Fatal(until, reason)
		}
	}
	if _, err = s.transitionApproval(ctx, r, approvalChange{from: approvalStatusPending, status: approvalStatusExpired, claimed: cut.Add(time.Hour).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	r, err = s.approvalRow(ctx, "early")
	if err != nil || int64MapValue(r, "wait_until_us") != cut.UnixMicro() || r["wait_end"] != "expired" {
		t.Fatal("late cleanup moved expiry", err)
	}
}

// Read several cutoffs in one Core operation, the way the activity chart
// reads days. Unknown attribution stays separate. A new release cannot
// reclassify the earlier requests or move their stopping times.
func TestApprovalWaitByAssignment(t *testing.T) {
	_, s, _ := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	day := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, v := range []struct {
		id, bot, blueprint, revision, ns string
		start, end                       int
	}{
		{"a", "inspection", "review_panels", "v1", "", -1, 1},
		{"b", "inspection", "review_panels", "v1", "", 0, 2},
		{"c", "inspection", "review_panels", "v2", "", 1, 2},
		{"d", "ledger", "reconcile", "v1", "", 0, 1},
		{"e", "", "", "", "", 0, 2},
		{"f", "ledger", "reconcile", "v1", "elsewhere", -1, 2},
	} {
		row := map[string]any{
			"id": v.id, "status": approvalStatusPending, "query": approvalTestWrite, "hash": "h",
			"account_id": workAccountID(ctx), "owner_id": "user_1", "namespace": v.ns,
			"created_at": day.AddDate(0, 0, v.start).Format(time.RFC3339), "expires_at": day.AddDate(0, 0, v.end).Format(time.RFC3339),
		}
		approvalSource{bot: v.bot, blueprint: v.blueprint, revision: v.revision}.stamp(row)
		if err := s.insertApproval(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	at := func(name string, offset int) gql.Query {
		return s.storeQuery("approvals", "origin_bot_id origin_blueprint origin_revision count_id").
			Where(workOwnerScope(ctx, "user_1"), gql.Eq("namespace", "")).AsOf(day.AddDate(0, 0, offset).UnixMicro()).As(name)
	}
	out, err := s.internalStoreResults(ctx, gql.Roots(at("first", 0), at("second", 1), at("closed", 2)))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]map[approvalSource]int64{
		"first":  {{"inspection", "review_panels", "v1"}: 2, {"ledger", "reconcile", "v1"}: 1, {}: 1},
		"second": {{"inspection", "review_panels", "v1"}: 1, {"inspection", "review_panels", "v2"}: 1, {}: 1},
		"closed": {},
	} {
		rows, err := decodeInternalStoreRows(out[name])
		if err != nil || len(rows) != len(want) {
			t.Fatalf("%s: unexpected assignments %v %v", name, rows, err)
		}
		for _, row := range rows {
			key := inheritedApprovalSource(row)
			if got := int64MapValue(row, "count_id"); got <= 0 || got != want[key] {
				t.Fatalf("%s: %+v got %d, want %d", name, key, got, want[key])
			}
			delete(want, key)
		}
	}
}

func TestPulseDecisionExplanation(t *testing.T) {
	s, db, ctx, writer, metric := metricOutcomeFixture(t, scenarioTable)
	db.SetMaxOpenConns(1)
	account := workAccountID(ctx)
	owner, _ := artifactUserID(ctx)
	speaker := primaryBotID(account, owner)
	turn := withRunSpeaker(withRunOrigin(ctx, runOrigin{Origin: approvalOriginRoutine, Profile: "original"}), "thread", "run", speaker)
	_, ap, err := writer.ProposeWrite(turn, metricProposal(metric.ID))
	if err != nil || ap == nil {
		t.Fatal(err)
	}
	read := func(c context.Context) *pulseAttention {
		user, _ := artifactUserID(c)
		return s.personalPulse(c, "", user, "", "", false, time.Now()).Lead
	}
	row, err := s.approvalRow(ctx, ap.ID)
	if err != nil || row["origin_bot_id"] != speaker {
		t.Fatal("lost primary override", err)
	}
	lead := read(ctx)
	if lead == nil || lead.Measure == nil || lead.Requested == nil || lead.Measure.Name != "overdue balance" || lead.Measure.Before != "520000" || lead.Measure.Projected != "290000" || lead.Measure.Target != "300000" || lead.Measure.Actual != "" || lead.Urgent {
		t.Fatalf("wrong projection %+v", lead)
	}
	raw, _ := json.Marshal(lead)
	for _, v := range []string{"subscriptions", "query", "variables", "preview_json", "hash", "origin_bot_id", ap.Hash, metric.ID, speaker} {
		if strings.Contains(string(raw), v) {
			t.Fatalf("exposed %s", v)
		}
	}
	if read(approvalUserCtx("user_2")) != nil {
		t.Fatal("another user received the proposal")
	}
	// Even if the proposal is still pending, its saved preview cannot
	// be shown for a different version or after tampering.
	if got := s.pulseProposalMeasure(ctx, "", owner, pulseCandidate{pulseAttention: *lead, version: "obsolete"}, time.Now()); got != nil {
		t.Fatal("showed a preview for a stale selection")
	}
	for _, hash := range []string{"invalid", ap.Hash} {
		if _, err := s.internalStoreRows(ctx, s.storeQuery("approvals", "id").
			Where(workOwnerScope(ctx, owner), gql.Eq("id", ap.ID)).Update(map[string]any{"hash": hash})); err != nil {
			t.Fatal(err)
		}
		if got := read(ctx); got == nil || (got.Measure != nil) != (hash == ap.Hash) {
			t.Fatal("did not verify the original proposal before showing its metric")
		}
	}
	for _, other := range []context.Context{core.WithRequestAccess(ctx, core.RequestAccess{Sources: map[string]bool{}}), contextWithUserRole(ctx, "limited"), context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"account_id": "other"})} {
		if got := read(other); got != nil && got.Measure != nil {
			t.Fatalf("changed scope disclosed a projection %+v", got)
		}
	}
	// The preview describes the proposal. Reading Pulse does not apply it.
	got, err := s.explainMetric(ctx, "", metricCommand{Action: "explain", ID: metric.ID})
	if err != nil || got.Outcome.Current.Total != "520000" {
		t.Fatal(err, got.Outcome)
	}
	if _, _, err = s.learnMetric(ctx, "", "overdue balance", "sum mrr_cents on subscriptions"); err != nil {
		t.Fatal(err)
	}
	if got := read(ctx); got == nil || got.Measure != nil {
		t.Fatal("reused superseded metric or hid the decision")
	}
	if _, err = s.decideApproval(ctx, ap.ID, "reject", ap.Hash); err != nil {
		t.Fatal(err)
	}
	if read(ctx) != nil {
		t.Fatal("closed request still present")
	}
	detail := pulseResultFor(t, s, ctx, ap.ID)
	if detail.Decision != "rejected" || detail.Decided == nil || detail.Requested == nil || detail.Decided.Before(*detail.Requested) {
		t.Fatal(detail)
	}
}
