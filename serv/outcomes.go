package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Outcomes close the loop on what the agent does. A change it proposes may
// carry an expectation: a read query that measures the effect, the number to
// read from it, and what that number should do within a window. GraphJin
// measures the number before the change (the baseline), and once the change
// has run and the window has passed, measures it again and records whether
// the change did what it said: hit or miss. A miss starts a turn in the
// change's thread so the agent can look into it; every check lands on the
// owner's ledger (/api/v1/agent/reliability), which is how a routine or an
// agent earns, or loses, trust.

const (
	outcomePending  = "pending"
	outcomeChecking = "checking"
	outcomeHit      = "hit"
	outcomeMiss     = "miss"
	outcomeError    = "error"

	outcomeMaxWithinHours = 30 * 24
	outcomeSweepInterval  = time.Minute
	// A check claimed this long ago by a replica that went away is taken over.
	outcomeClaimStale = 10 * time.Minute

	notificationOutcomeHit  = "outcome_hit"
	notificationOutcomeMiss = "outcome_miss"
)

func outcomeTurnID(id string) string { return "run_o_" + id }

var outcomeOps = map[string]string{
	"gte": "at least", "lte": "at most", "eq": "exactly",
	"increase": "up by at least", "decrease": "down by at least",
}

// approvalExpectation is what a change should achieve.
type approvalExpectation struct {
	Metric      *approvalMetric `json:"metric,omitempty"`
	Query       string          `json:"query"`
	Path        string          `json:"path"`
	Op          string          `json:"op"`
	Value       float64         `json:"value"`
	WithinHours float64         `json:"within_hours"`
	Baseline    *float64        `json:"baseline,omitempty"`
}

// parseApprovalExpectation reads execute_graphql's expect argument; nil when
// there is none.
func parseApprovalExpectation(raw any) (*approvalExpectation, error) {
	if raw == nil {
		return nil, nil
	}
	if text, ok := raw.(string); ok {
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		raw = parseJSONValue(text)
	}
	m := mapFromAny(raw)
	if m == nil {
		return nil, fmt.Errorf("expect must be an object {query, path, op, value, within_hours}")
	}
	exp := &approvalExpectation{
		Query: strings.TrimSpace(stringFromAny(m["query"])),
		Path:  strings.TrimSpace(stringFromAny(m["path"])),
		Op:    strings.ToLower(strings.TrimSpace(stringFromAny(m["op"]))),
	}
	value, ok := watchMetricNumber(m["value"])
	if !ok {
		return nil, fmt.Errorf("expect.value must be a number")
	}
	exp.Value = value
	within, ok := watchMetricNumber(m["within_hours"])
	if !ok || within <= 0 || within > outcomeMaxWithinHours {
		return nil, fmt.Errorf("expect.within_hours must be a number from 0 to %d", outcomeMaxWithinHours)
	}
	exp.WithinHours = within
	switch {
	case exp.Query == "":
		return nil, fmt.Errorf("expect.query must be a read query that measures the change's effect")
	case gjagent.ContainsMutationOperation(exp.Query) || strings.HasPrefix(strings.ToLower(exp.Query), "subscription"):
		return nil, fmt.Errorf("expect.query must be a read query, not a mutation or subscription")
	case exp.Path == "":
		return nil, fmt.Errorf("expect.path must name one number in the query's result, such as invoices.0.count_id")
	case outcomeOps[exp.Op] == "":
		return nil, fmt.Errorf("expect.op must be gte, lte, eq, increase or decrease")
	}
	return exp, nil
}

// measure runs the expectation's query as ctx's identity and reads its number.
func (s *graphjinService) measureExpectation(ctx context.Context, exp *approvalExpectation) (float64, error) {
	data, err := s.runWatchMetricQuery(ctx, exp.Query, "", time.Now().UTC(), time.UTC, false)
	if err != nil {
		return 0, err
	}
	raw, err := watchMetricLookup(data, exp.Path)
	if err != nil {
		return 0, err
	}
	n, ok := watchMetricNumber(raw)
	if !ok {
		return 0, fmt.Errorf("expect.path %q is %s, not a number", exp.Path, watchMetricDescribe(raw))
	}
	return n, nil
}

// holds reports whether an observed value meets the expectation.
func (exp *approvalExpectation) holds(observed float64) bool {
	baseline := 0.0
	if exp.Baseline != nil {
		baseline = *exp.Baseline
	}
	switch exp.Op {
	case "gte":
		return observed >= exp.Value
	case "lte":
		return observed <= exp.Value
	case "eq":
		return math.Abs(observed-exp.Value) <= 1e-9*math.Max(1, math.Abs(exp.Value))
	case "increase":
		return observed-baseline >= exp.Value
	case "decrease":
		return baseline-observed >= exp.Value
	}
	return false
}

// describe says the expectation in words: "invoices.0.count_id up by at least
// 3 within 72h".
func (exp *approvalExpectation) describe() string {
	if exp.Metric != nil {
		return exp.metricDescription()
	}
	return fmt.Sprintf("%s %s %s within %sh", exp.Path, outcomeOps[exp.Op], formatOutcomeNumber(exp.Value), formatOutcomeNumber(exp.WithinHours))
}

func formatOutcomeNumber(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%g", v)
}

func expectationFromRow(row map[string]any) *approvalExpectation {
	text := approvalExpectationText(row)
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var exp approvalExpectation
	if err := json.Unmarshal([]byte(text), &exp); err != nil || exp.Query == "" && exp.Metric == nil {
		return nil
	}
	return &exp
}

// Pin only a single explicit, relative verification request. Leave dates,
// recurring intervals and ambiguous instructions to the lead. Never parse
// watch evidence appended after the instruction as a timing directive.
var verificationDelay = regexp.MustCompile(`(?i)(?:^|[.!?]\s+)(?:please\s+)?(?:check|verify|confirm|recheck)\s+(?:in|after|within)\s+(a|an|one|[0-9]+(?:\.[0-9]+)?)\s+(minutes?|hours?|days?)\s+(?:that|whether)\b`)

func explicitVerificationHours(instruction string) float64 {
	prompt, _, _ := strings.Cut(strings.TrimSpace(instruction), "\n\n")
	matches := verificationDelay.FindAllStringSubmatch(prompt, 2)
	if len(matches) != 1 {
		return 0
	}
	n := 1.0
	if amount := matches[0][1]; amount[0] >= '0' && amount[0] <= '9' {
		// ParseFloat returns +Inf for an overflowing decimal, which the
		// same upper bound as any other excessive delay will reject.
		n, _ = strconv.ParseFloat(amount, 64)
	}
	switch strings.ToLower(matches[0][2]) {
	case "minute", "minutes":
		n /= 60
	case "day", "days":
		n *= 24
	}
	return n
}

// prepareExpectation validates a proposed change's expectation and measures
// its baseline as the caller, before anything changes. An expectation that
// cannot be measured now could never be checked later, so it is refused and
// the model fixes it or leaves it out.
func (s *graphjinService) prepareExpectation(ctx context.Context, raw any) (*approvalExpectation, string, error) {
	exp, err := parseApprovalExpectation(raw)
	if err != nil || exp == nil {
		return nil, "", err
	}
	if p := proofFrom(ctx); p != nil && p.withinHours > 0 {
		if p.withinHours > outcomeMaxWithinHours {
			return nil, "", fmt.Errorf("the requested verification delay exceeds %d hours", outcomeMaxWithinHours)
		}
		// The user-specified window takes precedence over worker defaults.
		exp.WithinHours = p.withinHours
	}
	baseline, err := s.measureExpectation(ctx, exp)
	if err != nil {
		return nil, "", fmt.Errorf("expect could not be measured: %w; fix expect.query or expect.path, or leave expect out", err)
	}
	exp.Baseline = &baseline
	raw2, _ := json.Marshal(exp)
	return exp, string(raw2), nil
}

// outcomeSchedule is the outcome columns for a change that just ran: checked
// within_hours from now.
func outcomeSchedule(row map[string]any, now time.Time) map[string]any {
	exp := expectationFromRow(row)
	if exp == nil {
		return nil
	}
	due := now.Add(time.Duration(exp.WithinHours * float64(time.Hour)))
	return map[string]any{"outcome_status": outcomePending, "outcome_due_at": notificationTime(due)}
}

// --- the check -----------------------------------------------------------------

func (s *graphjinService) startOutcomeChecker(parent context.Context) {
	if s != nil && (s.queuedBackground() || s.externalScheduler()) {
		return
	}
	if s == nil || s.gj() == nil || !s.approvalsEnabled() {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.addCloseFn(cancel)
	s.revisionConsumerWG.Add(1)
	go func() {
		defer s.revisionConsumerWG.Done()
		ticker := time.NewTicker(outcomeSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if _, err := s.sweepOutcomeChecks(ctx, time.Now()); err != nil && ctx.Err() == nil && s.log != nil {
				s.log.Warnf("outcome checks: %v", err)
			}
		}
	}()
}

// sweepOutcomeChecks checks every change whose window has passed. Each check
// is claimed first, so two replicas never check one change twice.
func (s *graphjinService) sweepOutcomeChecks(ctx context.Context, now time.Time) (int, error) {
	due, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", approvalStoreFields).
		Where(gql.Eq("outcome_status", "pending"), gql.Lte("outcome_due_at", notificationTime(now))))
	if err != nil {
		return 0, err
	}
	// A claim whose replica went away is taken over.
	stale, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", approvalStoreFields).
		Where(gql.Eq("outcome_status", "checking"), gql.Lt("outcome_checked_at", notificationTime(now.Add(-outcomeClaimStale)))))
	if err != nil {
		return 0, err
	}
	due = append(due, stale...)
	checked := 0
	for _, row := range due {
		if s.queuedBackground() {
			if err := s.liveService().dispatch.enqueue(ctx, outcomeRef(row), time.Time{}); err != nil {
				return checked, err
			}
			continue
		}
		claimed, ok := s.claimOutcomeCheck(ctx, row, now)
		if !ok {
			continue
		}
		s.checkOutcome(ctx, claimed, now)
		checked++
	}
	return checked, nil
}

func (s *graphjinService) claimOutcomeCheck(ctx context.Context, row map[string]any, now time.Time) (map[string]any, bool) {
	id := stringMapValue(row, "id")
	token := notificationTime(now) + "#" + taskRandomHex()[:8]
	prev := stringMapValue(row, "outcome_status")
	if _, err := s.internalStoreRows(ctx, s.storeQuery("approvals", "id").
		Where(gql.Eq("id", id), gql.Eq("outcome_status", prev), gql.Eq("outcome_due_at", stringMapValue(row, "outcome_due_at")), gql.Eq("outcome_checked_at", stringMapValue(row, "outcome_checked_at"))).
		Update(map[string]any{"outcome_status": outcomeChecking, "outcome_checked_at": token})); err != nil {
		return nil, false
	}
	current, err := s.approvalRow(ctx, id)
	if err != nil || current == nil || stringMapValue(current, "outcome_checked_at") != token {
		return nil, false
	}
	return current, true
}

// checkOutcome measures a change's effect as the identity it ran as, records
// hit or miss, tells the owner, and on a miss starts a turn in its thread.
func (s *graphjinService) checkOutcome(ctx context.Context, row map[string]any, now time.Time) {
	id := stringMapValue(row, "id")
	exp := expectationFromRow(row)
	identityID, identityRole := stringMapValue(row, "owner_id"), stringMapValue(row, "owner_role")
	runAs := stringMapValue(row, "run_as_id")
	if runAs != "" {
		identityRole = stringMapValue(row, "run_as_role")
	}
	checkCtx := s.runOwnerContext(context.WithoutCancel(ctx), identityID, identityRole, stringMapValue(row, "account_id"), runAs)
	measureCtx := checkCtx
	var leaseErr error
	if lease := storedApprovalWatchLease(row); lease != nil {
		if !now.Before(lease.Expires) {
			leaseErr = errApprovalWatchLease
		} else {
			var cancel context.CancelFunc
			measureCtx, cancel = context.WithDeadline(checkCtx, lease.Expires)
			defer cancel()
			_, leaseErr = s.checkApprovalWatchLease(measureCtx, row, lease)
		}
	}
	if exp != nil && exp.Metric != nil && exp.Metric.Scenario != nil && exp.Metric.Scenario.Request.Monitor != nil {
		s.checkScenarioMonitor(ctx, measureCtx, row, exp, now)
		return
	}
	status, observedText := outcomeError, ""
	var observed float64
	if leaseErr != nil {
		observedText = errApprovalWatchLease.Error()
	} else if exp == nil {
		observedText = "the expectation could not be read"
	} else if exp.Metric != nil {
		status, observedText = s.observeApprovedMetric(measureCtx, row, exp)
	} else if n, err := s.measureExpectation(measureCtx, exp); err != nil {
		observedText = truncateUTF8(err.Error(), 500)
	} else {
		observed, observedText = n, formatOutcomeNumber(n)
		status = outcomeMiss
		if exp.holds(n) {
			status = outcomeHit
		}
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return
	}
	res, err := s.internalStoreExec(ctx, db, kind, approvalOutcomeUpdate, status, observedText, notificationTime(now), id, outcomeChecking, stringMapValue(row, "outcome_checked_at"))
	if err != nil {
		if s.log != nil {
			s.log.Warnf("approval %s: record outcome: %v", id, err)
		}
		return
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return
	}
	s.consoleChanged(ctx, "reviews", stringMapValue(row, "account_id"), identityID)
	var value any = observed
	if exp != nil && exp.Metric != nil {
		value = observedText
	}
	s.reportOutcome(checkCtx, row, exp, status, value, observedText)
}

func (s *graphjinService) reportOutcome(ctx context.Context, row map[string]any, exp *approvalExpectation, status string, observed any, observedText string) {
	id := stringMapValue(row, "id")
	summary := approvalSummaryText(row)
	var evidence any = exp
	expected := "its expectation"
	if exp != nil {
		expected = exp.describe()
	}
	measured := "measured " + observedText
	if exp != nil && exp.Baseline != nil && (exp.Op == "increase" || exp.Op == "decrease") && status != outcomeError {
		measured = fmt.Sprintf("went from %s to %s", formatOutcomeNumber(*exp.Baseline), observedText)
	}
	n := notification{
		OwnerID: stringMapValue(row, "owner_id"), AccountID: stringMapValue(row, "account_id"), DelegatedBy: stringMapValue(row, "delegated_by"),
		RefKind: "approval", RefID: id, Link: approvalLink(stringMapValue(row, "thread_id")),
		DedupeKey: "outcome:" + id,
	}
	switch status {
	case outcomeHit:
		n.Kind, n.Severity, n.Title = notificationOutcomeHit, notificationSeverityInfo, "A change did what it was expected to"
		n.Body = fmt.Sprintf("%s: expected %s; %s.", summary, expected, measured)
	case outcomeMiss:
		n.Kind, n.Severity, n.Title = notificationOutcomeMiss, notificationSeverityWarning, "A change missed what it was expected to do"
		n.Body = fmt.Sprintf("%s: expected %s; %s.", summary, expected, measured)
	default:
		n.Kind, n.Severity, n.Title = notificationOutcomeMiss, notificationSeverityWarning, "A change's outcome could not be checked"
		n.Body = fmt.Sprintf("%s: expected %s; the check failed: %s.", summary, expected, observedText)
	}
	if exp != nil && exp.Metric != nil {
		evidence = approvalExpectAPI(row)
		if status == outcomeError {
			n.Body = "The saved metric or access changed. Open the approval to review it."
		}
		if status == outcomeHit {
			n.Title = "The saved metric met its target at the follow-up check"
		}
	}
	s.notify(ctx, n)
	if status != outcomeMiss {
		return
	}
	// A miss is the agent's to look into, in the conversation it came from.
	s.runApprovalTurn(ctx, row, approvalTurn{
		runID:   outcomeTurnID(id),
		display: "Outcome check: " + summary + " missed (" + expected + "; " + measured + ")",
		instruction: fmt.Sprintf("A change made earlier (%s) was expected to leave %s; when checked it %s, so it missed. "+
			"Check current data, explain what the evidence supports, and only propose a new, measurable correction or undo for approval if justified. Do not repeat the original change. "+
			"If nothing should be done, say so.", summary, expected, measured),
		fallback:    "Outcome check: " + summary + " missed: expected " + expected + "; " + measured + ".",
		context:     map[string]any{"_outcome": map[string]any{"expected": evidence, "observed": observed, "status": status}},
		notifyTitle: "The agent looked into a change that missed", notifyKey: "outcome-turn:" + id, notifyAlways: true,
	})
}

// --- the ledger ----------------------------------------------------------------

type reliabilityTally struct {
	Key     string   `json:"key"`
	Checked int      `json:"checked"`
	Hits    int      `json:"hits"`
	Misses  int      `json:"misses"`
	HitRate *float64 `json:"hit_rate"`
}

func (t *reliabilityTally) add(status string) {
	t.Checked++
	if status == outcomeHit {
		t.Hits++
	} else {
		t.Misses++
	}
	rate := float64(t.Hits) / float64(t.Checked)
	t.HitRate = &rate
}

// reliabilityLedger tallies the caller's checked changes: overall, per
// routine (watch), per saved agent, and per kind of change. A check that
// could not run counts as neither hit nor miss.
func (s *graphjinService) reliabilityLedger(ctx context.Context) (map[string]any, error) {
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, errors.New("reliability requires a signed-in user")
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", approvalStoreFields).
		Where(gql.Eq("owner_id", ownerID), gql.In("outcome_status", []string{"hit", "miss"})))
	if err != nil {
		return nil, err
	}
	overall := &reliabilityTally{Key: "all"}
	groups := map[string]map[string]*reliabilityTally{"routine": {}, "agent": {}, "change": {}}
	tally := func(group, key, status string) {
		if key == "" {
			return
		}
		t := groups[group][key]
		if t == nil {
			t = &reliabilityTally{Key: key}
			groups[group][key] = t
		}
		t.add(status)
	}
	for _, row := range rows {
		if stringMapValue(row, "owner_id") != ownerID {
			continue
		}
		status := stringMapValue(row, "outcome_status")
		overall.add(status)
		tally("routine", stringMapValue(row, "watch_id"), status)
		tally("agent", stringMapValue(row, "profile"), status)
		summary := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
		var actions []string
		for _, a := range anySliceFrom(summary["actions"]) {
			actions = append(actions, stringFromAny(a))
		}
		tally("change", strings.Join(actions, "+")+" "+stringFromAny(summary["table"]), status)
	}
	out := map[string]any{"overall": overall}
	for group, tallies := range groups {
		list := make([]*reliabilityTally, 0, len(tallies))
		for _, t := range tallies {
			list = append(list, t)
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].Checked > list[j].Checked || (list[i].Checked == list[j].Checked && list[i].Key < list[j].Key)
		})
		out["by_"+group] = list
	}
	return out, nil
}

// AgentReliability serves GET /api/v1/agent/reliability: the caller's
// checked changes, tallied.
func (s1 *HttpService) AgentReliability(ah auth.HandlerFunc, ns *string) http.Handler {
	return apiV1Handler(s1, ns, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Content-Type", "application/json")
		if !s.approvalsEnabled() {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "write approvals are disabled"})
			return
		}
		if r.Method != http.MethodGet {
			writeJSONStatus(w, http.StatusMethodNotAllowed, map[string]any{"error": "read the ledger with GET"})
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		ledger, err := s.reliabilityLedger(ctx)
		if err != nil {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": err.Error()})
			return
		}
		writeJSONStatus(w, http.StatusOK, ledger)
	}), ah)
}

// expectationExample is an expect argument shaped for a change to table, for
// the model to adapt.
func expectationExample(table string) string {
	if table == "" {
		table = "the_table"
	}
	return fmt.Sprintf(`{query: "query { %s(where: { ...the condition the change should bring about... }) { count_id } }", path: "%s.0.count_id", op: "increase", value: 1, within_hours: <requested delay in hours>}`, table, table)
}
