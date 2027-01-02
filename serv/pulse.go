package serv

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	routePulse              = "/api/v1/console/pulse"
	pulseRoot               = "gj_pulse"
	pulseScanLimit          = 500
	pulsePageSize           = 15
	pulseSQLiteRefreshLimit = 8
)

type pulseProgress struct {
	Verified  int64     `json:"verified"`
	Unchecked int64     `json:"unchecked"`
	From      time.Time `json:"from"`
	Zone      string    `json:"zone"`
}

type pulseSnapshot struct {
	AsOf                time.Time        `json:"as_of"`
	PolicyVersion       int              `json:"policy_version"`
	RefreshMS           int64            `json:"refresh_ms"`
	Progress            *pulseProgress   `json:"progress,omitempty"`
	ProgressUnavailable bool             `json:"progress_unavailable,omitempty"`
	ReviewsAvailable    bool             `json:"reviews_available"`
	Partial             bool             `json:"partial"`
	Lead                *pulseAttention  `json:"lead,omitempty"`
	MoreUrgent          *int             `json:"more_urgent,omitempty"`
	More                *int             `json:"more,omitempty"`
	Items               []pulseAttention `json:"items,omitempty"`
	Next                string           `json:"next,omitempty"`
	CursorChanged       bool             `json:"cursor_changed,omitempty"`
	Review              map[string]any   `json:"review,omitempty"`
	ReviewExpires       *time.Time       `json:"review_expires_at,omitempty"`
	Sections            []string         `json:"sections,omitempty"`
	Explore             *pulseExplore    `json:"explore,omitempty"`
	Result              *pulseResult     `json:"result,omitempty"`
}

type pulseReviews struct {
	items   []pulseCandidate
	recheck time.Time
	partial bool
	detail  map[string]any
}

func (s1 *HttpService) pulseHTTP(ah auth.HandlerFunc, ns *string) http.Handler {
	// Simultaneous automatic refreshes can make SQLite open and parse
	// the entire schema on a new connection for every reader. Bound
	// background reads without delaying a focused review or result.
	refreshes := make(chan struct{}, pulseSQLiteRefreshLimit)
	return apiV1Handler(s1, ns, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			workspaceError(w, http.StatusMethodNotAllowed, "Pulse is read-only")
			return
		}
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		owner, ok := artifactUserID(ctx)
		if !ok || isAgentCaller(ctx) || !consoleSameOrigin(r) || !s.nativeSystemRootAccess(ctx, pulseRoot, systemActionRead) ||
			!core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, http.StatusForbidden, "Pulse is unavailable")
			return
		}
		caller := ctx
		ctx, cancel := context.WithTimeout(core.WithoutDataCache(caller), 4*time.Second)
		defer cancel()
		// Keep follow-up reads bounded as well as the initial scan.
		ctx, _ = core.WithDatabaseCallBudget(ctx, 1500)
		namespace := s.pulseNamespace(ctx, ns)
		params := r.URL.Query()
		focus, cursor, result := params.Get("review"), params.Get("after"), params.Get("result")
		if len(focus) > 220 || len(result) > 220 || len(cursor) > 128 || len(params.Get("day")) > len(time.DateOnly) {
			workspaceError(w, http.StatusBadRequest, "Invalid Pulse selection")
			return
		}
		view, section := params.Get("view"), params.Get("section")
		home := view != "queue" && view != "explore" && focus == ""
		chart := view == "explore" && section == "activity" && result == ""
		if _, kind, _, ok := s.artifactDB(); ok && kind == "sqlite" && (home || chart) {
			// Queue time is part of the same four-second budget. Acquire
			// before sampling the clock so waiting never extends a decision.
			select {
			case refreshes <- struct{}{}:
				defer func() { <-refreshes }()
			case <-ctx.Done():
				workspaceError(w, http.StatusServiceUnavailable, "Pulse is busy. Try again shortly.")
				return
			}
		}
		var out pulseSnapshot
		now := s.operatingNow()
		if view == "explore" {
			out = s.explorePulse(ctx, namespace, owner, section, result, params.Get("day"), params.Get("investigate") == "1", now)
		} else {
			out = s.personalPulse(ctx, namespace, owner, focus, cursor, view == "queue", now)
		}
		if !core.SourceAccessStillCurrent(caller) || s.gj() != s1.Load().(*graphjinService).gj() {
			workspaceError(w, http.StatusConflict, "Pulse access changed")
			return
		}
		writeJSONStatus(w, http.StatusOK, out)
	}), ah)
}

// Bootstrap and the reader must agree about namespace-limited sources.
func (s *graphjinService) pulseNamespace(ctx context.Context, ns *string) string {
	if ns != nil {
		return *ns
	}
	return s.reviewNamespace(ctx)
}

func (s *graphjinService) pulseReviewsAvailable(ctx context.Context) bool {
	return s.notificationsEnabled() && s.reviewAllowed(ctx, systemActionRead) &&
		s.nativeSystemRootAccess(ctx, reviewsRootTable, systemActionRead) &&
		s.nativeSystemRootAccess(ctx, reviewsRootTable, systemActionUpdate)
}

func (s *graphjinService) pulseProgressAvailable(ctx context.Context) bool {
	return s.tasksEnabled() && s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionRead)
}

func (s *graphjinService) personalPulse(ctx context.Context, ns, owner, focus, cursor string, queue bool, now time.Time) pulseSnapshot {
	out := pulseSnapshot{AsOf: now, PolicyVersion: 1, RefreshMS: 30_000}
	if focus == "" && !queue {
		out.Sections = pulseSections(s.pulseSources(ctx, ns))
	}
	progress := focus == "" && !queue && s.pulseProgressAvailable(ctx)
	out.ReviewsAvailable = s.pulseReviewsAvailable(ctx)
	if !out.ReviewsAvailable && !progress {
		return out
	}
	account := workAccountID(ctx)
	domains := []string{consoleRevision("tasks", account, owner)}
	if out.ReviewsAvailable {
		domains = append(domains, consoleRevision("reviews", account, ""), consoleRevision("reviews", account, owner),
			consoleRevision("notifications", account, owner), consoleRevision("watches", account, owner),
			consoleRevision("artifacts", account, owner))
	}
	var reviews pulseReviews
	var items []pulseCandidate
	var next, boundary time.Time
	var conflict bool
	for attempt := 0; attempt < 2; attempt++ {
		before, err := s.pulseRevisions(ctx, domains)
		if err != nil {
			out.ProgressUnavailable, reviews.partial = progress, out.ReviewsAvailable
			break
		}
		if progress {
			out.Progress, next, err = s.pulseTaskProgress(ctx, owner, now)
			out.ProgressUnavailable = err != nil
		}
		if out.ReviewsAvailable {
			reviews = s.readPulseReviews(ctx, ns, focus, now)
			if strings.HasPrefix(focus, "approval_") && len(reviews.items) == 0 && !reviews.partial {
				out.Result, err = s.pulseDecision(ctx, ns, owner, focus, false, now)
				reviews.partial = err != nil
			}
		}
		items, boundary, conflict = rankPulse(now, reviews.items)
		// Check just the selected metric inside the same revision window.
		// Never replay proposals or simulate the queue on a home refresh.
		if focus == "" && !queue && len(items) != 0 && items[0].measured && items[0].Trigger == nil {
			items[0].Measure = s.pulseProposalMeasure(ctx, ns, owner, items[0], now)
		}
		after, err := s.pulseRevisions(ctx, domains)
		if err == nil && maps.Equal(before, after) {
			break
		}
		out.Progress, out.ProgressUnavailable = nil, progress
		out.Result = nil
		items, boundary, conflict = nil, time.Time{}, false
		reviews = pulseReviews{partial: out.ReviewsAvailable}
	}
	if at := pulseBoundary(now, next, boundary, reviews.recheck); !at.IsZero() {
		out.RefreshMS = min(out.RefreshMS, max(1, at.Sub(now).Milliseconds()))
	}
	out.Partial = reviews.partial || conflict
	if focus != "" {
		if len(items) == 1 && !out.Partial {
			out.Review, out.ReviewExpires = reviews.detail, items[0].Expires
		}
		return out
	}
	if len(items) == 0 {
		out.CursorChanged = queue && cursor != ""
		return out
	}
	if !queue {
		out.Lead = &items[0].pulseAttention
		if !out.Partial {
			urgent, other := 0, 0
			for _, item := range items[1:] {
				if item.Urgent {
					urgent++
				} else {
					other++
				}
			}
			out.MoreUrgent, out.More = &urgent, &other
		}
		return out
	}

	keys := make([]string, 0, len(items)+4)
	keys = append(keys, strconv.Itoa(out.PolicyVersion), owner, workAccountID(ctx), ns, workspaceScope(ctx).version)
	for _, item := range items {
		keys = append(keys, item.ID, item.version, item.Kind, item.Why, strconv.FormatBool(item.Urgent))
	}
	stamp := reviewKey(keys...)
	start := 0
	if cursor != "" {
		hash, offset, _ := strings.Cut(cursor, ".")
		n, err := strconv.Atoi(offset)
		if hash != stamp || err != nil || n < 1 || n >= len(items) {
			out.CursorChanged = true
		} else {
			start = n
		}
	}
	end := min(start+pulsePageSize, len(items))
	for _, item := range items[start:end] {
		out.Items = append(out.Items, item.pulseAttention)
	}
	if end < len(items) {
		out.Next = stamp + "." + strconv.Itoa(end)
	}
	return out
}

func (s *graphjinService) pulseRevisions(ctx context.Context, domains []string) (map[string]int64, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("revisions", "domain revision").Where(gql.In("domain", domains)))
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[stringMapValue(row, "domain")] = int64MapValue(row, "revision")
	}
	return out, err
}

func pulseWeek(now time.Time, loc *time.Location, first time.Weekday) time.Time {
	at := now.In(loc)
	start := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, loc)
	return start.AddDate(0, 0, -((int(at.Weekday()) - int(first) + 7) % 7))
}

func (s *graphjinService) pulseWindow(ctx context.Context, now time.Time) (*pulseProgress, error) {
	layers, err := s.operatingLayers(ctx)
	if err != nil {
		return nil, err
	}
	reporting := layers.resolve(now).Reporting
	loc, err := time.LoadLocation(reporting.Zone)
	if err != nil {
		return nil, err
	}
	return &pulseProgress{From: pulseWeek(now, loc, reporting.WeekStart), Zone: reporting.Zone}, nil
}

func pulseClosures(start, now time.Time) gql.Predicate {
	return gql.And(gql.Eq("status", "closed"),
		pulseTimeWindow("closed_at", start, now))
}

func (s *graphjinService) pulseTaskProgress(ctx context.Context, owner string, now time.Time) (*pulseProgress, time.Time, error) {
	progress, err := s.pulseWindow(ctx, now)
	if err != nil {
		return nil, time.Time{}, err
	}
	query := s.pulseClosureCounts(ctx, owner, progress.From, now)
	rows, err := s.internalStoreRows(ctx, query)
	if err != nil {
		return nil, time.Time{}, err
	}
	progress.Verified, progress.Unchecked = pulseClosureTotals(rows)
	return progress, progress.From.AddDate(0, 0, 7), nil
}

func (s *graphjinService) pulseClosureCounts(ctx context.Context, owner string, start, end time.Time) gql.Query {
	return s.storeQuery("tasks", "verify_status count_id").Where(workOwnerScope(ctx, owner), pulseClosures(start, end))
}

func pulseClosureTotals(rows []map[string]any) (verified, unchecked int64) {
	for _, row := range rows {
		count := int64MapValue(row, "count_id")
		if stringMapValue(row, "verify_status") == "verified" {
			verified += count
		} else {
			unchecked += count
		}
	}
	return verified, unchecked
}

// The store uses UTC RFC3339Nano text. The trailing Z sorts after fractional
// digits, so e.g. .1Z sorts after .12Z. Include each shorter matching prefix
// of the current second explicitly. Earlier seconds compare normally.
func pulseTimeWindow(field string, start, now time.Time) gql.Predicate {
	now = now.UTC()
	const second = "2006-01-02T15:04:05"
	lower := gql.Gte(field, start.UTC().Format(second))
	// Completed calendar days end just before the next whole second.
	// A single exclusive bound covers every fractional spelling.
	if next := now.Add(time.Nanosecond); next.Nanosecond() == 0 {
		return gql.And(lower, gql.Lt(field, next.Format(second)))
	}
	prefixes := make([]string, 0, 10)
	for unit := time.Second; unit > 0; unit /= 10 {
		at := now.Truncate(unit)
		prefixes = append(prefixes, at.Format(time.RFC3339Nano))
		if at.Equal(now) {
			break
		}
	}
	return gql.And(lower,
		gql.Or(gql.Lt(field, now.Format("2006-01-02T15:04:05.000000000")), gql.In(field, prefixes)))
}

func pulseTime(value string) *time.Time {
	t, ok := parseWatchTime(value)
	if !ok || t.IsZero() {
		return nil
	}
	return &t
}

func (s *graphjinService) readPulseReviews(ctx context.Context, ns, focus string, now time.Time) pulseReviews {
	var result pulseReviews
	if s.threadsEnabled() && (focus == "" || strings.HasPrefix(focus, "question_")) {
		query := s.storeQuery("human_reviews", "id thread_id version state document").Where(
			s.questionReviewFilter(ctx, ns, []string{reviewWaiting, reviewContext, reviewReady, reviewFailed}))
		if focus != "" {
			query = query.Where(gql.Eq("id", focus))
		}
		rows, err := s.internalStoreRows(ctx, query.OrderBy(gql.Asc("id")).Limit(pulseScanLimit+1))
		reviews, decodeErr := decodeStoredReviews(rows)
		result.partial = err != nil || decodeErr != nil || len(reviews) > pulseScanLimit
		for _, q := range reviews[:min(len(reviews), pulseScanLimit)] {
			if q.Account != workAccountID(ctx) || q.Namespace != ns || q.BotSkill != nil || q.Blueprint != nil || q.RoutineSetup != nil ||
				q.owned(ctx) && !systemRootAllowed(s.conf(), threadsRootTable, systemActionRead, runtimeRoleClass(ctx)) {
				continue
			}
			if ctx.Err() != nil {
				result.partial = true
				break
			}
			mine := q.owned(ctx)
			// Rank using the same action policy as Inbox, without building any private detail.
			if !mine && (!s.reviewer(ctx, q) || q.Status != reviewWaiting || q.expired(now)) {
				continue
			}
			if !s.reviewWorkCurrent(ctx, q) {
				continue
			}
			result.recheck = pulseBoundary(now, result.recheck, q.ClaimUntil, q.RetryAt)
			actions := s.reviewActionsForWork(ctx, q, now, true, nil)
			item := pulseCandidate{pulseAttention: pulseAttention{ID: q.ID}, version: q.Version, since: q.Created}
			if q.pending() && !q.Expires.IsZero() {
				item.Expires = &q.Expires
			}
			switch {
			case slices.Contains(actions, "answer"):
				item.Kind = "answer"
				item.shared = q.namedReviewer().ID == "" && !now.Before(q.ClaimUntil)
				item.Why = "assigned"
				if item.shared {
					item.Why = "team"
				} else if now.Before(q.ClaimUntil) {
					item.Why = "claimed"
				}
			case q.Status == reviewContext && slices.Contains(actions, "context"):
				item.Kind, item.Why = "context", "requested"
			case slices.Contains(actions, "continue") && q.Delegation == nil:
				item.Kind, item.Why = "continue", "requested"
			default:
				continue
			}
			result.items = append(result.items, item)
			if focus != "" {
				result.detail = s.reviewView(ctx, q, now)
			}
		}
	}
	if s.approvalReviewsAllowed(ctx) && (focus == "" || strings.HasPrefix(focus, "approval_")) {
		rows, partial := s.pulseApprovalRows(ctx, ns, focus, now)
		result.partial = result.partial || partial
		// Reuse the capability check only for identical actions executed by
		// this caller. Leases and service identities need per-row checks.
		permissions := make(map[string]bool)
		// Once a replacement is waiting, the original "prepare repair"
		// and its exact replacement are one decision. Keep the original
		// visible if the replacement expires or cannot be opened.
		repairs := make(map[string]string)
		for _, row := range rows {
			if repair, ok := repairableGoal(row); ok && repair.RepairID != "" {
				repairs[stringMapValue(row, "id")] = repair.RepairID
			}
		}
		replaced := make(map[string]string)
		for _, row := range rows {
			if ctx.Err() != nil {
				result.partial = true
				break
			}
			kind, actions := s.approvalReviewActions(ctx, ns, row, now)
			if kind != "write" {
				continue
			}
			if after, ok := goalResumeAfter(row); ok {
				result.recheck = pulseBoundary(now, result.recheck, after)
			}
			if len(actions) == 0 {
				continue
			}
			item := pulseCandidate{
				pulseAttention: pulseAttention{ID: "approval_" + stringMapValue(row, "id"), Why: "owner"},
				version:        stringMapValue(row, "hash"),
			}
			if created := pulseTime(stringMapValue(row, "created_at")); created != nil {
				item.since = *created
			}
			switch {
			case slices.Contains(actions, "approve"):
				item.Kind = "approval"
				item.Expires = pulseTime(stringMapValue(row, "expires_at"))
				if item.Expires == nil || !now.Before(*item.Expires) {
					continue
				}
				lease := storedApprovalWatchLease(row)
				if lease != nil && !lease.Expires.IsZero() && lease.Expires.Before(*item.Expires) {
					item.Expires = &lease.Expires
				}
				if !now.Before(*item.Expires) {
					continue
				}
				reading, permitted := s.pulseWritePermitted(ctx, row, lease, permissions)
				if !permitted {
					continue
				}
				if us := int64MapValue(row, "wait_from_us"); us > 0 && us <= now.UnixMicro() {
					requested := time.UnixMicro(us).UTC()
					item.Requested = &requested
				}
				item.Trigger = reading
				item.measured = stringMapValue(row, "expect_json") == metricExpectationRef
				item.Effect = approvalEffect(row)
				if lease != nil && (lease.Blueprint != nil || lease.Count != nil || lease.WatchID != "") {
					item.Kind = "scheduled_approval"
				}
				if len(repairs) != 0 && isGoalApproval(row) {
					if parent := goalRepairParentID(row); parent != "" && repairs[parent] == stringMapValue(row, "id") {
						replaced["approval_"+parent] = item.ID
					}
				}
			case slices.Contains(actions, "check_commit"):
				if _, permitted := s.pulseWritePermitted(ctx, row, storedApprovalWatchLease(row), permissions); !permitted {
					continue
				}
				item.Kind, item.containment = "check_commit", true
			case slices.Contains(actions, "repair"), slices.Contains(actions, "resume"):
				item.Kind = "recovery"
				steps, uncertain, _ := pulseGoalEffect(row)
				item.containment = steps > 0 || uncertain
			default:
				continue
			}
			result.items = append(result.items, item)
			if focus != "" {
				result.detail = map[string]any{
					"id": item.ID, "kind": kind, "version": item.version, "status": "pending", "direction": "incoming",
					"title": approvalSummaryText(row), "actions": actions, "detail": s.approvalReviewDetail(ctx, row, now),
				}
			}
		}
		if len(replaced) > 0 {
			urgent := make(map[string]bool)
			result.items = slices.DeleteFunc(result.items, func(item pulseCandidate) bool {
				if child := replaced[item.ID]; child != "" && item.Kind == "recovery" {
					urgent[child] = item.containment
					return true
				}
				return false
			})
			for i, item := range result.items {
				if urgent[item.ID] {
					result.items[i].containment = true
				}
			}
		}
	}
	return result
}

// Only the exact review needs the full Inbox preview. Keep the fields needed
// to check permissions, leases and interrupted goals on the summary path.
const pulseApprovalFields = "wait_from_us expect_json id account_id owner_id namespace actions hash status created_at expires_at decided_at summary_json origin watch_id event_id result_json query variables_json run_as_id run_as_role"

func (s *graphjinService) pulseApprovalRows(ctx context.Context, ns, focus string, now time.Time) ([]map[string]any, bool) {
	if focus != "" {
		rows, err := s.internalStoreRows(ctx, s.approvalReviewQuery(ctx, ns, approvalStoreFields).
			Where(gql.Eq("id", strings.TrimPrefix(focus, "approval_"))).Limit(1))
		return rows, err != nil
	}
	// Discard elapsed UTC seconds before the cap. Leave offset timestamps
	// and subsecond comparisons to the domain's exact expiry check.
	query := s.approvalReviewQuery(ctx, ns, pulseApprovalFields).Where(gql.Or(
		gql.Neq("status", approvalStatusPending), gql.Not(gql.Like("expires_at", "%Z")),
		gql.Gte("expires_at", now.UTC().Format("2006-01-02T15:04:05"))))
	rows, err := s.internalStoreRows(ctx, query.OrderBy(gql.Asc("expires_at"), gql.Asc("id")).Limit(pulseScanLimit+1))
	if err != nil || len(rows) <= pulseScanLimit {
		return rows, err != nil
	}
	// A full pending queue must never crowd out an unconfirmed commit.
	// Both reads are bounded and rankPulse reconciles any duplicate IDs.
	checks, err := s.internalStoreRows(ctx, query.Where(gql.Eq("status", approvalStatusApproved),
		gql.Eq("result_json", approvalReceiptPending)).OrderBy(gql.Asc("id")).Limit(pulseScanLimit))
	if err != nil {
		return rows[:pulseScanLimit], true
	}
	return append(checks, rows[:pulseScanLimit-len(checks)]...), true
}

func (s *graphjinService) pulseWritePermitted(ctx context.Context, row map[string]any, lease *approvalWatchLease, permissions map[string]bool) (*approvalCount, bool) {
	id := stringMapValue(row, "id")
	// These use separate decision handlers, independent of data writes.
	if strings.HasPrefix(id, accessApprovalPrefix) || strings.HasPrefix(id, maintenanceApprovalPrefix) {
		return nil, true
	}
	if strings.HasPrefix(id, connectorApprovalPrefix) {
		return nil, s.connectorWritesEnabled(ctx)
	}
	runAs := stringMapValue(row, "run_as_id")
	owner, account := stringMapValue(row, "owner_id"), workAccountID(ctx)
	exec := s.approvalActor(ctx, row)
	if exec.Err() != nil || runAs != "" && !core.SourceAccessStillCurrent(exec) {
		return nil, false
	}
	if isGoalApproval(row) {
		if task := goalTaskFromApproval(row); task.ID != "" {
			if pin, err := s.currentGoalTask(exec, owner, account, task.ID); err != nil || pin != task.Pin {
				return nil, false
			}
		}
	}
	if lease != nil && lease.Count != nil {
		exec = context.WithValue(exec, countApprovalOwner{}, ctx)
	}
	if lease != nil || runAs != "" || strings.HasPrefix(id, permissionApprovalPrefix) {
		reading, err := s.approvalPermission(exec, row, lease)
		return reading, err == nil
	}
	actions := stringMapValue(row, "actions")
	if _, ok := permissions[actions]; !ok {
		permissions[actions] = s.approvalStillPermitted(exec, row) == nil
	}
	return nil, permissions[actions]
}

// Only return a known class of effect. Titles, connector arguments, previews
// and model-authored summaries stay inside the authorized review.
func approvalEffect(row map[string]any) string {
	id := stringMapValue(row, "id")
	switch {
	case strings.HasPrefix(id, accessApprovalPrefix):
		return "access"
	case strings.HasPrefix(id, maintenanceApprovalPrefix):
		return "document"
	case strings.HasPrefix(id, connectorApprovalPrefix):
		return "external"
	case isObjectiveApproval(row):
		return "objective"
	case isGoalApproval(row):
		return "plan"
	}
	var actions []string
	if json.Unmarshal([]byte(stringMapValue(row, "actions")), &actions) == nil && len(actions) == 1 {
		switch actions[0] {
		case gjagent.CapabilityActionDataDelete:
			return "delete"
		case gjagent.CapabilityActionDataInsert:
			return "insert"
		case gjagent.CapabilityActionDataUpdate:
			return "update"
		}
	}
	return ""
}
