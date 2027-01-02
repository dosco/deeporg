package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	jwt "github.com/golang-jwt/jwt/v5"
)

func TestPulseAttentionOrder(t *testing.T) {
	now := time.Date(2027, 1, 4, 14, 15, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	input := []pulseCandidate{
		{pulseAttention: pulseAttention{ID: "shared"}, shared: true},
		{pulseAttention: pulseAttention{ID: "older"}, since: now.Add(-48 * time.Hour)},
		{pulseAttention: pulseAttention{ID: "cutoff"}},
		{pulseAttention: pulseAttention{ID: "expiry", Expires: at(5 * time.Minute)}, version: "v1"},
		{pulseAttention: pulseAttention{ID: "expired", Expires: &now}},
		{pulseAttention: pulseAttention{ID: "uncertain"}, containment: true},
	}
	input[2].Deadline = at(31 * time.Minute)
	input = append(input, input[3])
	check := func(clock time.Time, want []string, next time.Time) {
		t.Helper()
		got, boundary, conflict := rankPulse(clock, input)
		var ids []string
		for _, item := range got {
			ids = append(ids, item.ID)
			if item.ID == "expiry" && item.Urgent {
				t.Fatal("expiry became a business emergency")
			}
			if item.ID == "cutoff" && item.Urgent != !clock.Before(now.Add(time.Minute)) {
				t.Fatalf("wrong urgency at %v for cutoff %v", clock, item.Deadline)
			}
		}
		if !slices.Equal(ids, want) || !boundary.Equal(next) || conflict {
			t.Fatalf("order %v boundary %v conflict %v", ids, boundary, conflict)
		}
	}
	check(now, []string{"uncertain", "cutoff", "expiry", "older", "shared"}, *at(time.Minute))
	slices.Reverse(input)
	check(*at(time.Minute), []string{"uncertain", "cutoff", "expiry", "older", "shared"}, *at(5 * time.Minute))
	disputed := pulseCandidate{pulseAttention: pulseAttention{ID: "expiry"}, version: "v2"}
	got, _, conflict := rankPulse(now, append(input, disputed))
	if !conflict || slices.ContainsFunc(got, func(entry pulseCandidate) bool { return entry.ID == "expiry" }) {
		t.Fatal("conflicting revisions revived a decision")
	}
}

func TestPulseWeekUsesLocalCalendar(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 3, 14, 18, 0, 0, 0, time.UTC)
	start := pulseWeek(now, loc, time.Monday)
	if first := pulseActivityStart(now, loc); !first.Equal(start) || !pulseDayEnd(first.AddDate(0, 0, 5), now).Add(time.Nanosecond).Equal(first.AddDate(0, 0, 6)) {
		t.Fatal("wrong local day", first)
	}
	fall := time.Date(2027, 11, 7, 0, 0, 0, 0, loc)
	if pulseDayEnd(fall, fall.Add(26*time.Hour)).Add(time.Nanosecond).Sub(fall) != 25*time.Hour {
		t.Fatal("truncated a local day")
	}
	if start.Day() != 8 || start.Hour() != 0 || start.AddDate(0, 0, 7).Sub(start) != 167*time.Hour {
		t.Fatalf("period starts %v", start)
	}
}

func TestPulseProgressIsScopedAndComplete(t *testing.T) {
	s, _ := newSQLiteTaskService(t, 200, 20)
	ctx := approvalUserCtx("user_1")
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	insert := func(id, owner, account, verify, status string, closed time.Time) {
		t.Helper()
		if err := s.insertStoreRow(ctx, "tasks", map[string]any{
			"id": id, "owner_id": owner, "account_id": account, "goal": "private fixture task", "status": status,
			"verify_status": verify, "closed_at": closed.UTC().Format(time.RFC3339Nano),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 110 {
		insert(fmt.Sprintf("task-%03d", i), "user_1", "acct_1", "verified", "closed", now.Add(-time.Hour))
	}
	insert("unchecked", "user_1", "acct_1", "", "closed", now.Add(-time.Hour))
	insert("reopened", "user_1", "acct_1", "verified", "open", now.Add(-time.Hour))
	insert("older", "user_1", "acct_1", "verified", "closed", now.AddDate(0, 0, -7))
	insert("other-account", "user_1", "elsewhere", "verified", "closed", now)
	insert("other-owner", "user_2", "acct_1", "verified", "closed", now)
	got := s.personalPulse(ctx, "", "user_1", "", "", false, now)
	if got.Progress == nil || got.Progress.Verified != 110 || got.Progress.Unchecked != 1 {
		t.Fatalf("progress %+v, unavailable %v", got.Progress, got.ProgressUnavailable)
	}
	list := s.explorePulse(ctx, "", "user_1", "tasks", "", "", false, now)
	if list.Partial || list.Explore == nil || len(list.Explore.Records) != 111 || !list.Explore.From.Equal(got.Progress.From) {
		t.Fatalf("task list and progress disagree %+v", list.Explore)
	}
	for _, record := range list.Explore.Records {
		if record.State != "verified" && record.ID != "unchecked" {
			t.Fatalf("incorrect task state %+v", record)
		}
	}
	first := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	insert("first", "user_1", "acct_1", "verified", "closed", first)
	insert("last", "user_1", "acct_1", "", "closed", first.Add(24*time.Hour-time.Nanosecond))
	insert("future", "user_1", "acct_1", "verified", "closed", now.Add(time.Nanosecond))
	for range 2 {
		chart := s.explorePulse(ctx, "", "user_1", "activity", "", "", false, now)
		if chart.Partial || chart.Explore == nil || chart.Explore.Activity == nil || strings.Contains(jsonText(chart), "private") {
			t.Fatal(jsonText(chart))
		}
		a := chart.Explore.Activity
		if a.Days[0] != "2026-12-31" || a.Days[6] != "2027-01-06" || !slices.Equal(a.Verified, []int64{1, 0, 0, 0, 0, 0, 110}) || !slices.Equal(a.Unchecked, []int64{1, 0, 0, 0, 0, 0, 1}) {
			t.Fatal(jsonText(chart))
		}
	}
	day := s.explorePulse(ctx, "", "user_1", "tasks", "", "2026-12-31", false, now)
	if day.Partial || day.Explore == nil || len(day.Explore.Records) != 2 || !day.Explore.From.Equal(first) {
		t.Fatal(jsonText(day))
	}
	for _, date := range []string{"2026-12-30", "2027-01-07", "invalid"} {
		if s.explorePulse(ctx, "", "user_1", "tasks", "", date, false, now).Explore != nil {
			t.Fatal("unbounded date", date)
		}
	}
}

func TestPulseDispatchReviewUsesExistingDecision(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	member := permissionMember(f.ship.Value(workspaceContextKey{}).(workspaceMembership))
	p := applyPermission(t, s, f.ship, member, queuePolicy(false, 2, 4))
	f.addQueue(t, 7003)
	f.startPolicy(t, w, m, p)
	owner, _ := artifactUserID(f.ship)
	read := func(focus string) pulseSnapshot {
		return s.personalPulse(f.ship, "", owner, focus, "", false, time.Now())
	}
	brief := read("")
	if brief.Lead == nil || brief.Lead.Kind != "scheduled_approval" || brief.Partial || brief.More == nil || *brief.More != 1 {
		row := f.policyRow(t, w, p, "7001")
		t.Fatalf("brief %+v lead %+v, origin %s, lease %+v", brief, brief.Lead, row["origin"], storedApprovalWatchLease(row))
	}
	trigger := brief.Lead.Trigger
	if trigger == nil || trigger.Name == "" || trigger.Count != "3" || trigger.Direction != "above" || trigger.Threshold != 1 || brief.Lead.Requested == nil {
		t.Fatalf("expected the checked count, got %+v", trigger)
	}
	body, _ := json.Marshal(brief)
	for _, private := range []string{"origin_bot_id", "origin_blueprint", "origin_revision", "dispatches", "variables", "preview", "query", "hash"} {
		if strings.Contains(string(body), private) {
			t.Fatalf("brief leaked %q: %s", private, body)
		}
	}
	other, _ := artifactUserID(f.finance)
	if out := s.personalPulse(f.finance, "", other, brief.Lead.ID, "", false, time.Now()); out.Review != nil {
		t.Fatal("another member opened the review")
	}
	focused := read(brief.Lead.ID)
	if focused.Review == nil || focused.ReviewExpires == nil || !focused.ReviewExpires.Equal(*brief.Lead.Expires) {
		t.Fatalf("focus %+v", focused)
	}
	cmd := reviewCommand{ID: brief.Lead.ID, Version: stringMapValue(focused.Review, "version"), Action: "approve"}
	_, err := s.nativeReviewDecision(f.ship, "", cmd)
	if err != nil {
		t.Fatal(err)
	}
	next := read("").Lead
	if read(brief.Lead.ID).Review != nil || next == nil || next.ID == brief.Lead.ID {
		t.Fatal("resolved approval survived in Pulse")
	}
	if next.Trigger == nil || next.Trigger.Count != "2" {
		t.Fatal("the next decision reused an old reading")
	}
	if _, err := s.nativeReviewDecision(f.ship, "", cmd); err == nil {
		t.Fatal("an earlier preview could be applied twice")
	}
}

func TestPulseQuestionClaimAndAccountScope(t *testing.T) {
	s, requester, _, task := workFixture(t)
	thread, draft := workThread(t, s, requester, task, "Use the pinned task.")
	row, err := s.reviewDecision(requester, "", workSend(draft.ID, thread))
	if err != nil {
		t.Fatal(err)
	}
	expert := metricMember("expert", "org", "Finance leads")
	peer := metricMember("peer", "org", "Finance leads")
	current := func(ctx context.Context) pulseSnapshot {
		owner, _ := artifactUserID(ctx)
		return s.personalPulse(ctx, "", owner, "", "", false, time.Now())
	}
	if lead := current(peer).Lead; lead == nil || lead.Why != "team" || lead.Kind != "answer" {
		t.Fatalf("group lead %+v", lead)
	}
	if current(requester).Lead != nil || current(metricMember("expert", "other", "Finance leads")).Lead != nil {
		t.Fatal("an unassigned or cross-account viewer received the request")
	}
	_, err = s.reviewDecision(expert, "", reviewCommand{ID: draft.ID, Action: "claim", Version: stringMapValue(row, "version")})
	if err != nil {
		t.Fatal(err)
	}
	if lead := current(expert).Lead; lead == nil || lead.Why != "claimed" || current(peer).Lead != nil {
		t.Fatal("claim did not update both viewers")
	}
}

func TestPulseLargeQueueAndExpiry(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, original, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || original == nil {
		t.Fatalf("proposal %v %v", original, err)
	}
	template, err := s.approvalRow(ctx, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	insert := func(i int) {
		t.Helper()
		row := make(map[string]any, len(template))
		for k, v := range template {
			row[k] = v
		}
		row["id"] = fmt.Sprintf("pulse-%03d", i)
		row["expires_at"] = now.Add(time.Hour).Format(time.RFC3339Nano)
		if i == 104 {
			row["expires_at"] = now.Add(10 * time.Minute).Format(time.RFC3339Nano)
		}
		if err := s.insertStoreRow(ctx, "approvals", row); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 105 {
		insert(i)
	}
	brief := s.personalPulse(ctx, "", "user_1", "", "", false, now)
	if brief.Lead == nil || brief.Lead.ID != "approval_pulse-104" || brief.Lead.Urgent || brief.More == nil || *brief.More != 105 {
		t.Fatalf("brief %+v lead %+v", brief, brief.Lead)
	}
	page := s.personalPulse(ctx, "", "user_1", "", "", true, now)
	next := s.personalPulse(ctx, "", "user_1", "", page.Next, true, now)
	if len(page.Items) != pulsePageSize || page.Next == "" || len(next.Items) != pulsePageSize || next.CursorChanged || page.Items[0].ID == next.Items[0].ID {
		t.Fatalf("queue paging %+v %+v", page, next)
	}
	expired := now.Add(10 * time.Minute)
	stale := s.personalPulse(ctx, "", "user_1", "", page.Next, true, expired)
	if !stale.CursorChanged || slices.ContainsFunc(stale.Items, func(item pulseAttention) bool { return item.ID == brief.Lead.ID }) {
		t.Fatalf("expiry did not invalidate the page %+v", stale)
	}
	if s.personalPulse(ctx, "", "user_1", brief.Lead.ID, "", false, expired).Review != nil {
		t.Fatal("expired focus")
	}
	for i := 105; i < pulseScanLimit+1; i++ {
		insert(i)
	}
	capped := s.personalPulse(ctx, "", "user_1", "", "", false, now)
	if !capped.Partial || capped.More != nil || capped.MoreUrgent != nil {
		t.Fatalf("truncated scan claimed exact counts %+v", capped)
	}
	if result := s.personalPulse(ctx, "", "user_1", "approval_pulse-500", "", false, now); result.Review == nil {
		t.Fatal("exact review could not be opened outside the scan")
	}
}

func TestPulseHTTPIsPrivateAndReadOnly(t *testing.T) {
	_, s, _ := newApprovalService(t)
	h := &HttpService{}
	h.Store(s)
	for _, tc := range []struct {
		method, origin string
		ctx            context.Context
		want           int
	}{
		{http.MethodGet, "", approvalUserCtx("user_1"), http.StatusOK},
		{http.MethodGet, "https://different.example", approvalUserCtx("user_1"), http.StatusForbidden},
		{http.MethodGet, "", context.Background(), http.StatusForbidden},
		{http.MethodGet, "", withAgentCaller(approvalUserCtx("user_1")), http.StatusForbidden},
		{http.MethodGet, "", core.WithRequestAccess(approvalUserCtx("user_1"), core.RequestAccess{Current: func(context.Context, string) bool { return false }}), http.StatusForbidden},
		{http.MethodPost, "", approvalUserCtx("user_1"), http.StatusMethodNotAllowed},
	} {
		req := httptest.NewRequest(tc.method, routePulse, nil).WithContext(tc.ctx)
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.pulseHTTP(nil, nil).ServeHTTP(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %d %s", tc.method, w.Code, w.Body.String())
		}
	}
	home := httptest.NewRecorder()
	h.ConsoleBootstrap(nil).ServeHTTP(home, httptest.NewRequest(http.MethodGet, routeConsoleBootstrap, nil).WithContext(approvalUserCtx("user_1")))
	if !strings.Contains(home.Body.String(), `"default_path":"/user/pulse"`) {
		t.Fatalf("missing Pulse home: %s", home.Body.String())
	}
	s.conf().Core.System.Capabilities = map[string]bool{featurecap.KeyPulseRead: false}
	req := httptest.NewRequest(http.MethodGet, routePulse, nil).WithContext(approvalUserCtx("user_1"))
	w := httptest.NewRecorder()
	h.pulseHTTP(nil, nil).ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("disabled Pulse returned %d", w.Code)
	}
	boot := httptest.NewRecorder()
	h.ConsoleBootstrap(nil).ServeHTTP(boot, httptest.NewRequest(http.MethodGet, routeConsoleBootstrap, nil).WithContext(approvalUserCtx("user_1")))
	if strings.Contains(boot.Body.String(), `"pulse"`) || !strings.Contains(boot.Body.String(), `"default_path":"/user/agent"`) {
		t.Fatalf("bootstrap advertised disabled Pulse: %s", boot.Body.String())
	}
}

func TestPulseSQLiteRefreshBackpressure(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, ap, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || ap == nil {
		t.Fatal(err)
	}
	h := &HttpService{}
	h.Store(s)
	handler := h.pulseHTTP(nil, nil)
	read := func(ctx context.Context, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, routePulse+path, nil).WithContext(ctx))
		return w
	}

	// Hold the initial refreshes just before they read the store. Only
	// those requests block, so a focused review can execute normally.
	started := make(chan struct{}, pulseSQLiteRefreshLimit)
	release := make(chan struct{})
	var calls atomic.Int32
	s.agentNow = func() time.Time {
		if calls.Add(1) <= pulseSQLiteRefreshLimit {
			started <- struct{}{}
			<-release
		}
		return time.Now()
	}
	var readers sync.WaitGroup
	defer readers.Wait()
	defer close(release)
	for range pulseSQLiteRefreshLimit {
		readers.Go(func() { read(ctx, "") })
	}
	deadline := time.After(3 * time.Second)
	for range pulseSQLiteRefreshLimit {
		select {
		case <-started:
		case <-deadline:
			t.Fatal("home refreshes did not start")
		}
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for _, path := range []string{"", "?view=explore&section=activity"} {
		if w := read(stopped, path); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), ap.ID) {
			t.Fatalf("canceled refresh returned %d %s", w.Code, w.Body.String())
		}
	}
	if calls.Load() != pulseSQLiteRefreshLimit {
		t.Fatal("canceled refresh began reading")
	}
	w := read(ctx, "?review=approval_"+ap.ID)
	var got pulseSnapshot
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Review["id"] != "approval_"+ap.ID {
		t.Fatalf("queued refreshes blocked review: %d %s", w.Code, w.Body.String())
	}
}

func TestPulseProgressFractionalSeconds(t *testing.T) {
	s, _ := newSQLiteTaskService(t, 200, 20)
	ctx := approvalUserCtx("user_1")
	now := time.Date(2027, 1, 6, 12, 0, 0, 120000000, time.UTC)
	progress, _, err := s.pulseTaskProgress(ctx, "user_1", now)
	if err != nil {
		t.Fatal(err)
	}
	start := progress.From.UTC()
	for i, at := range []time.Time{
		start.Add(-time.Nanosecond), start, start.Add(time.Nanosecond),
		now.Truncate(time.Second), now.Add(-20 * time.Millisecond), now, now.Add(time.Nanosecond),
	} {
		if err := s.insertStoreRow(ctx, "tasks", map[string]any{
			"id": fmt.Sprint(i), "account_id": "acct_1", "owner_id": "user_1", "goal": "sample",
			"status": "closed", "verify_status": "verified", "closed_at": at.Format(time.RFC3339Nano),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		at    time.Time
		count int64
	}{{start, 1}, {start.Add(time.Second), 2}, {now, 5}} {
		got, _, err := s.pulseTaskProgress(ctx, "user_1", tc.at)
		if err != nil || got.Verified != tc.count {
			t.Errorf("through %v, want %d closures, got %+v (%v)", tc.at, tc.count, got, err)
		}
	}
}

func TestPulseGoalClockBoundary(t *testing.T) {
	s, rt := goalApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(withAgentCaller(ctx), map[string]any{"query": userGoal, "variables": map[string]any{"id": 1}, "propose_goal": true})
	if err != nil || a == nil {
		t.Fatalf("proposal %v %v", a, err)
	}
	row, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved, result: "{}"}); err != nil {
		t.Fatal(err)
	}
	row, err = s.approvalRow(ctx, a.ID)
	after, ok := goalResumeAfter(row)
	if err != nil || !ok {
		t.Fatalf("goal not claimed %v", err)
	}
	before := s.personalPulse(ctx, "", "user_1", "", "", false, after.Add(-time.Second))
	if before.Lead != nil || before.Partial || before.RefreshMS != 1000 {
		t.Fatalf("before lease expiry: %+v", before)
	}
	due := s.personalPulse(ctx, "", "user_1", "", "", false, after)
	if due.Lead == nil || due.Lead.Kind != "recovery" || due.Lead.Urgent {
		t.Fatalf("at lease expiry: %+v", due)
	}
}

func TestPulseReceiptBeforeTruncation(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || a == nil {
		t.Fatalf("proposal %v %v", a, err)
	}
	row, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A seen notice doesn't settle the underlying decision.
	s.markNotificationSeenByKey(ctx, "user_1", workAccountID(ctx), approvalPendingKey(a.ID))
	if got := s.personalPulse(ctx, "", "user_1", "", "", false, time.Now()); got.Lead == nil || got.Lead.ID != "approval_"+a.ID {
		t.Fatalf("seen review disappeared: %+v", got)
	}
	// Ordinary pending requests sort before the two interrupted writes by ID.
	for i := range pulseScanLimit + 2 {
		row["id"] = fmt.Sprintf("batch-%04d", i)
		if i >= pulseScanLimit {
			row["status"], row["result_json"] = approvalStatusApproved, approvalReceiptPending
		}
		if err := s.insertStoreRow(ctx, "approvals", row); err != nil {
			t.Fatal(err)
		}
	}
	got := s.personalPulse(ctx, "", "user_1", "", "", false, time.Now())
	if !got.Partial || got.MoreUrgent != nil || got.Lead == nil || got.Lead.Kind != "check_commit" || !got.Lead.Urgent {
		t.Fatalf("lost receipt behind pending requests: %+v lead %+v", got, got.Lead)
	}
	queue := s.personalPulse(ctx, "", "user_1", "", "", true, time.Now())
	if len(queue.Items) < 3 || !queue.Items[1].Urgent || queue.Items[2].Urgent {
		t.Fatal("urgent requests weren't first on the partial queue")
	}
}

func TestPulseWithdrawnWriteAccess(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || a == nil {
		t.Fatalf("proposal %v %v", a, err)
	}
	s.conf().Agent.ReadOnly = true
	for _, focus := range []string{"", "approval_" + a.ID} {
		out := s.personalPulse(ctx, "", "user_1", focus, "", false, time.Now())
		if out.Lead != nil || out.Review != nil {
			t.Fatal("Pulse offered a write after writes were disabled")
		}
	}
}

func TestPulseQuestionHandoffAndProof(t *testing.T) {
	s, owner, _, task := workFixture(t)
	thread, draft := workThread(t, s, owner, task, "Use the pinned task.")
	expert := metricMember("expert", "org", "Finance leads")
	peer := metricMember("peer", "org", "Finance leads")
	read := func(ctx context.Context, now time.Time, focus string) pulseSnapshot {
		user, _ := artifactUserID(ctx)
		return s.personalPulse(ctx, "", user, focus, "", false, now)
	}
	decide := func(ctx context.Context, action, value string) reviewCommand {
		t.Helper()
		focused := read(ctx, time.Now(), draft.ID)
		cmd := reviewCommand{ID: draft.ID, Action: action, Version: stringMapValue(focused.Review, "version"), Value: value}
		if _, err := s.reviewDecision(ctx, "", cmd); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return cmd
	}
	if _, err := s.reviewDecision(owner, "", workSend(draft.ID, thread)); err != nil {
		t.Fatal(err)
	}
	decide(expert, "claim", "")
	q, err := s.loadReview(owner, draft.ID)
	if err != nil || q == nil {
		t.Fatal("missing question", err)
	}
	if got := read(peer, q.ClaimUntil.Add(-time.Second), ""); got.Lead != nil || got.RefreshMS != 1000 {
		t.Fatalf("already claimed: %+v", got)
	}
	if got := read(peer, q.ClaimUntil, ""); got.Lead == nil || got.Lead.Why != "team" {
		t.Fatalf("expired claim: %+v", got)
	}
	decide(expert, "ask_context", "Which period?")
	if got := read(owner, time.Now(), ""); got.Lead == nil || got.Lead.Kind != "context" || *got.More != 0 {
		t.Fatalf("context: %+v", got)
	}
	decide(owner, "context", "Use the latest closed month.")
	stale := decide(peer, "answer", workSend(draft.ID, thread).Options[0])
	stale.Value = workSend(draft.ID, thread).Options[1]
	if _, err := s.reviewDecision(expert, "", stale); err == nil {
		t.Fatal("accepted a stale answer")
	}
	if got := read(owner, time.Now(), ""); got.Lead == nil || got.Lead.Kind != "continue" {
		t.Fatalf("continuation: %+v", got)
	}
	if _, err := newTaskControlPlane(s).mutateRow(owner, core.ManagedMutationRoot{Table: tasksRootTable, Operation: "update", Where: map[string]any{"id": task}, Input: map[string]any{"status": "closed", "outcome": "Done."}}); err != nil {
		t.Fatal(err)
	}
	if read(owner, time.Now(), "").Lead != nil || read(owner, time.Now(), draft.ID).Review != nil {
		t.Fatal("stale task could continue")
	}
}

func TestPulseGrantReplacement(t *testing.T) {
	f, w, m := countActionFixture(t)
	s := f.s
	member := f.ship.Value(workspaceContextKey{}).(workspaceMembership)
	p := applyPermission(t, s, f.ship, permissionMember(member), queuePolicy(false, 2, 4))
	f.startPolicy(t, w, m, p)
	h := &HttpService{}
	h.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routePulse, h.pulseHTTP(nil, nil))
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	login := verifiedSourceModeContext(t, s, jwt.MapClaims{"sub": "shipping", "account_id": member.account(), "departments": []string{"Finance"}})
	request := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, routeAccounts+"/"+member.account()+"/console/pulse"+query, nil)
		mux.ServeHTTP(w, req.WithContext(login))
		return w
	}
	brief := request("")
	var out pulseSnapshot
	if brief.Code != 200 || json.Unmarshal(brief.Body.Bytes(), &out) != nil || out.Lead == nil {
		t.Fatalf("initial grant: %d %s", brief.Code, brief.Body.String())
	}
	focus := "?review=" + out.Lead.ID
	principal, _, err := s.workspaceMemberships(login)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"", "member"} {
		if ok, err := s.workspaceDirectory.setMember(t.Context(), member.ID, principal.id, role, 0); err != nil || !ok {
			t.Fatal("grant update", err)
		}
		if role == "" {
			for _, query := range []string{focus, "?view=explore&section=activity", "?view=explore&section=tasks&day=2027-01-01"} {
				if old := request(query); old.Code != http.StatusNotFound {
					t.Fatalf("removed grant: %d %s", old.Code, old.Body.String())
				}
			}
			continue
		}
		fresh := scopedMetricMember(t, s, "shipping", "org", "Finance")
		if id, _ := artifactUserID(fresh); id == member.owner() {
			t.Fatal("grant was reused")
		}
		for _, query := range []string{"", focus, "?view=explore&section=activity"} {
			got := request(query)
			var result pulseSnapshot
			if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &result) != nil || result.Partial || result.Lead != nil || result.Review != nil || strings.Contains(got.Body.String(), out.Lead.ID) {
				t.Fatalf("replacement grant inherited work: %d %s", got.Code, got.Body.String())
			}
		}
	}
}

func TestPulseClaimInvalidatesOwnerOnly(t *testing.T) {
	_, s, rt := newApprovalService(t)
	ctx := approvalUserCtx("user_1")
	_, a, err := rt.ProposeWrite(ctx, map[string]any{"query": approvalTestWrite})
	if err != nil || a == nil {
		t.Fatalf("proposal %v %v", a, err)
	}
	row, err := s.approvalRow(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	owner := consoleRevision("reviews", workAccountID(ctx), "user_1")
	peer := consoleRevision("reviews", workAccountID(ctx), "user_2")
	revisions := func() map[string]int64 {
		t.Helper()
		got, err := s.pulseRevisions(ctx, []string{owner, peer})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := revisions()
	if _, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusApproved, result: approvalReceiptPending}); err != nil {
		t.Fatal(err)
	}
	claimed := revisions()
	if claimed[owner] <= before[owner] || claimed[peer] != before[peer] {
		t.Fatalf("claim revisions: %v -> %v", before, claimed)
	}
	focused := s.personalPulse(ctx, "", "user_1", "approval_"+a.ID, "", false, time.Now())
	if !slices.Equal(focused.Review["actions"].([]string), []string{"check_commit"}) || focused.ReviewExpires != nil {
		t.Fatalf("claim did not replace approval: %v", focused.Review["actions"])
	}
	if _, err := s.reviewDecision(ctx, "", reviewCommand{ID: "approval_" + a.ID, Action: "approve", Version: a.Hash}); err == nil {
		t.Fatal("second tab could approve again")
	}
	if _, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusApproved, status: approvalStatusExecuted}); err != nil {
		t.Fatal(err)
	}
	after := revisions()
	if after[owner] <= claimed[owner] || after[peer] != before[peer] {
		t.Fatalf("settlement revisions: %v -> %v", claimed, after)
	}
}

func TestPulseCompetingDeadlinesAndRepeatedEvidence(t *testing.T) {
	now := time.Date(2027, 1, 4, 14, 15, 0, 0, time.UTC)
	a, b, expires := now.Add(15*time.Minute), now.Add(25*time.Minute), now.Add(5*time.Minute)
	hold := pulseCandidate{pulseAttention: pulseAttention{ID: "hold", Deadline: &a}, since: now.Add(-time.Hour)}
	second := pulseCandidate{pulseAttention: pulseAttention{ID: "release", Deadline: &b}, since: now.Add(-time.Minute)}
	ordinary := pulseCandidate{pulseAttention: pulseAttention{ID: "ordinary", Expires: &expires}, since: now}
	items := []pulseCandidate{second, hold}
	for range 10_000 {
		items = append(items, ordinary)
	}
	// Both newest-first and earliest-expiring would put the ordinary request first.
	newest := slices.MaxFunc(items, func(a, b pulseCandidate) int { return a.since.Compare(b.since) })
	earliest := slices.MinFunc(items, func(a, b pulseCandidate) int {
		if a.Expires == nil && b.Expires == nil {
			return 0
		}
		if a.Expires == nil {
			return 1
		}
		if b.Expires == nil {
			return -1
		}
		return a.Expires.Compare(*b.Expires)
	})
	if newest.ID != "ordinary" || earliest.ID != "ordinary" {
		t.Fatal("fixture failed to distinguish baseline policies")
	}
	for range 2 {
		got, next, conflict := rankPulse(now, items)
		if conflict || !next.Equal(expires) || len(got) != 3 || got[0].ID != "hold" || got[1].ID != "release" || !got[1].Urgent || got[2].Urgent {
			t.Fatalf("ranked decisions %+v", got)
		}
		slices.Reverse(items)
	}
	expired := ordinary
	expired.Expires = &now
	claimed := ordinary
	claimed.Kind, claimed.containment = "check_commit", true
	for _, disagreement := range []pulseCandidate{expired, claimed} {
		if got, _, conflict := rankPulse(now, []pulseCandidate{disagreement, ordinary, disagreement}); !conflict || len(got) != 0 {
			t.Fatal("conflicting evidence revived the previous action")
		}
	}
}

// Measure a simultaneous reconnect burst without putting a machine-dependent
// latency gate in CI. Every response must reconcile with the same source rows.
func TestPulseConcurrentReaders(t *testing.T) {
	if os.Getenv("GJ_PULSE_SCALE") != "1" {
		t.Skip("set GJ_PULSE_SCALE=1 to run the SQLite burst test")
	}
	db, s := newSQLiteWatchServiceWithOptions(t, 20, func(c *Config) {
		c.Core.Tasks.Enabled = true
		c.Agent.WriteApproval = gjagent.WriteApprovalRequired
		c.MCP.AllowMutations, c.MCP.IncludeToolsWithAgent, c.MCP.AllowRawQueries = true, true, true
		c.Core.Sources[0].Access.Write = core.AccessModeAuthenticated
		c.Core.Sources[0].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
	})
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	startSQLiteWatchCore(t, s, db)
	ctx := approvalUserCtx("user_1")
	now := time.Date(2027, 1, 6, 12, 0, 0, 0, time.UTC)
	s.agentNow = func() time.Time { return now }
	for i := range 105 {
		id := fmt.Sprintf("sample-%03d", i)
		row := map[string]any{"id": id, "owner_id": "user_1", "account_id": workAccountID(ctx),
			"query": approvalTestWrite, "status": approvalStatusPending, "actions": mustMarshalString([]string{gjagent.CapabilityActionDataUpdate}),
			"hash": reviewKey(id), "created_at": now.Add(-time.Hour).Format(time.RFC3339), "expires_at": now.Add(time.Hour).Format(time.RFC3339)}
		if err := s.insertApproval(ctx, row); err != nil {
			t.Fatal(err)
		}
		if err := s.insertStoreRow(ctx, "tasks", map[string]any{
			"id": id, "account_id": workAccountID(ctx), "owner_id": "user_1", "goal": "sample",
			"status": "closed", "verify_status": "verified", "closed_at": now.Add(-time.Hour).Format(time.RFC3339Nano),
		}); err != nil {
			t.Fatal(err)
		}
	}
	h := &HttpService{}
	h.Store(s)
	handler := h.pulseHTTP(nil, nil)
	read := func() time.Duration {
		counted, count := core.WithDatabaseCallCounter(ctx)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, routePulse, nil).WithContext(counted)
		started := time.Now()
		handler.ServeHTTP(w, req)
		var got pulseSnapshot
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Partial || got.More == nil || *got.More != 104 || got.Progress == nil || got.Progress.Verified != 105 {
			t.Errorf("inconsistent snapshot: %d %s", w.Code, w.Body.String())
		}
		if got.Lead == nil || got.Lead.Requested == nil || !got.Lead.Requested.Equal(now.Add(-time.Hour)) || got.Lead.Effect != "update" {
			t.Errorf("missing decision context: %s", w.Body.String())
		}
		if count() > 12 || w.Body.Len() > 2048 {
			t.Errorf("unbounded read: %d Core calls, %d bytes", count(), w.Body.Len())
		}
		counted, count = core.WithDatabaseCallCounter(ctx)
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, routePulse+"?view=explore&section=activity", nil).WithContext(counted)
		handler.ServeHTTP(w, req)
		elapsed := time.Since(started)
		var chart pulseSnapshot
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &chart) != nil || chart.Partial || chart.Explore == nil || chart.Explore.Activity == nil || !slices.Equal(chart.Explore.Activity.Verified, []int64{0, 0, 0, 0, 0, 0, 105}) {
			t.Errorf("inconsistent chart: %d %s", w.Code, w.Body.String())
		}
		if count() > 12 || w.Body.Len() > 2048 {
			t.Errorf("unbounded chart read: %d Core calls, %d bytes", count(), w.Body.Len())
		}
		return elapsed
	}
	cold := read()
	if t.Failed() {
		return
	}
	const readers = 100
	start := make(chan struct{})
	results := make(chan time.Duration, readers)
	var ready sync.WaitGroup
	ready.Add(readers)
	for range readers {
		go func() {
			ready.Done()
			<-start
			results <- read()
		}()
	}
	ready.Wait()
	close(start)
	var elapsed []time.Duration
	for range readers {
		elapsed = append(elapsed, <-results)
	}
	slices.Sort(elapsed)
	t.Logf("SQLite, 105 pending approvals and 105 verified tasks, first brief and chart %v, %d simultaneous readers p50 %v, p95 %v, max %v", cold, readers, elapsed[49], elapsed[94], elapsed[99])
}

func TestPulseHomeRequiresSignedInSessionAndSource(t *testing.T) {
	h, ah := newConsoleSessionService(t)
	s := h.Load().(*graphjinService)
	home := func(cookie *http.Cookie, want string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://console.test"+routeConsoleBootstrap, nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ConsoleBootstrap(withConsoleSession(ah)).ServeHTTP(w, req)
		b := decodeConsoleBootstrap(t, w)
		workspace := b.Workspaces[0]
		if workspace.DefaultPath != want || slices.Contains(workspace.Capabilities, "pulse") != (want == "/user/pulse") {
			t.Fatal(workspace)
		}
	}
	s.conf().Core.Artifacts.Enabled = true
	s.conf().Core.Tasks.Enabled = true
	home(nil, "/user/agent")
	w := httptest.NewRecorder()
	token := consoleTestToken(t, jwt.MapClaims{"sub": "ana", "exp": time.Now().Add(time.Hour).Unix()})
	h.AuthSession(ah).ServeHTTP(w, consoleSessionRequest(http.MethodPost, jsonText(map[string]string{"token": token})))
	cookie := sessionCookie(t, w)
	if cookie == nil {
		t.Fatalf("missing sign-in cookie, status %d", w.Code)
	}
	home(cookie, "/user/pulse")
	s.conf().Core.Artifacts.Enabled = false
	home(cookie, "/user/agent")
}
