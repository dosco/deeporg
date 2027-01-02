package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The owner chooses the bounds. Neither a model nor a scheduled job can
// supply keys, mutation text, recipients or an automatic execution rule.
type watchObjective struct {
	When        string                `json:"when"`
	Prefer      string                `json:"prefer"`
	Actions     []string              `json:"actions,omitempty"`
	Constraints []objectiveConstraint `json:"constraints,omitempty"`
}

type objectiveConstraint struct {
	MetricID  string `json:"metric_id"`
	Op        string `json:"op"`
	Threshold string `json:"threshold"`
}

type watchObjectiveState struct {
	Status      string `json:"status"`
	Trials      int    `json:"trials"`
	Rejected    int    `json:"rejected"`
	Fingerprint string `json:"fingerprint,omitempty"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

var errWatchObjective = errors.New("use a private, durable Inbox schedule with a saved metric, objective.when on_drift or even_when_healthy, preference min or max and up to three saved constraints")
var errObjectiveUnavailable = errors.New("cannot verify this objective with the current metrics, actions and access")

func parseWatchObjective(v any) (*watchObjective, error) {
	var spec struct {
		When        string   `json:"when"`
		Prefer      string   `json:"prefer"`
		Actions     []string `json:"actions"`
		Constraints []struct {
			MetricID  string `json:"metric_id"`
			Op        string `json:"op"`
			Threshold any    `json:"threshold"`
		} `json:"constraints"`
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) > 8192 {
		return nil, errWatchObjective
	}
	// Like the primary metric, reject unsafe floating point inputs. A
	// quoted integer preserves the full declared bound even beyond 2^53.
	if fields, ok := v.(map[string]any); ok {
		for _, key := range []string{"actions", "constraints"} {
			if value, supplied := fields[key]; supplied && value == nil {
				return nil, errWatchObjective
			}
		}
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&spec) != nil || spec.When != "on_drift" && spec.When != "even_when_healthy" || spec.Prefer != "min" && spec.Prefer != "max" || len(spec.Constraints) > 3 || spec.Actions != nil && len(spec.Actions) == 0 || len(spec.Actions) > 32 {
		return nil, errWatchObjective
	}
	out := &watchObjective{When: spec.When, Prefer: spec.Prefer, Actions: spec.Actions}
	for _, a := range spec.Actions {
		if !validGoalIdentifier(a) {
			return nil, errWatchObjective
		}
	}
	for _, c := range spec.Constraints {
		n, err := metricTarget(c.Threshold)
		if err != nil || c.MetricID == "" || c.Op != "gte" && c.Op != "lte" {
			return nil, errWatchObjective
		}
		out.Constraints = append(out.Constraints, objectiveConstraint{c.MetricID, c.Op, n})
	}
	return out, nil
}

func (s *graphjinService) resolveObjective(ctx context.Context, m watchMetric) (core.Objective, error) {
	var o core.Objective
	spec := m.Objective
	target, err := metricTarget(m.Threshold)
	if err != nil || spec == nil || m.MetricID == "" || m.Fire != "crossing" {
		return o, errWatchObjective
	}
	if _, err = parseWatchObjective(spec); err != nil {
		return o, err
	}
	o.Improve, o.Actions = spec.When == "even_when_healthy", spec.Actions
	for i, c := range append([]objectiveConstraint{{m.MetricID, m.Op, target}}, spec.Constraints...) {
		rev, err := s.outcomeRevision(ctx, "", c.MetricID)
		if err != nil {
			return o, errObjectiveUnavailable
		}
		read, err := rev.outcomeRead(c.Op, c.Threshold, nil)
		if err != nil {
			return o, errObjectiveUnavailable
		}
		measure := core.ScenarioMeasure{Name: fmt.Sprintf("metric%d", i), Label: rev.Rule.Name, Unit: rev.Rule.Unit, MetricID: rev.ID, Outcome: read}
		if i == 0 {
			o.Source = rev.Rule.Database
			measure.Prefer = spec.Prefer
		}
		if rev.Rule.Database != o.Source {
			return o, errWatchObjective
		}
		o.Measures = append(o.Measures, measure)
	}
	return o, nil
}

func (s *graphjinService) scanObjective(ctx context.Context, m watchMetric) (core.ObjectiveReport, error) {
	ctx = withAgentCaller(ctx)
	if !s.approvalsEnabled() || s.goalPermitted(ctx) != nil {
		return core.ObjectiveReport{}, errObjectiveUnavailable
	}
	o, err := s.resolveObjective(ctx, m)
	if err != nil {
		return core.ObjectiveReport{}, err
	}
	src, ok := s.conf().Core.SourceByName(o.Source)
	if !ok {
		return core.ObjectiveReport{}, errObjectiveUnavailable
	}
	// Retry only the entire rollback-only comparison, before preparing an
	// approval or claiming the tick. Concurrent SQLite previews may both
	// read the same snapshot but only one can obtain the write lock.
	report, err := storeWithBusyRetry(ctx, src.Type, func() (core.ObjectiveReport, error) {
		return s.gj().DiscoverOpportunities(ctx, o)
	})
	if err != nil {
		return core.ObjectiveReport{}, errObjectiveUnavailable
	}
	return report, nil
}

func objectiveReading(r core.ObjectiveReport, at time.Time) watchMetricState {
	return watchMetricState{LastValue: r.Current.Metrics[0].Total, HasValue: true, Breached: !r.Current.Eligible, LastCheckedAt: formatWatchFireTime(at), Objective: &watchObjectiveState{Status: r.Status, Trials: r.Trials, Rejected: r.Rejected}}
}

func objectivePin(row map[string]any) string {
	return watchReviewPin(row, stringMapValue(row, "edit_revision"))
}

// Commit the reading, any change event and any pending human decision in one
// guarded change set. A late tick or a competing replica commits none of them.
func (s *graphjinService) fireObjective(ctx, owner context.Context, row map[string]any, def watchRuntimeDefinition, proposal watchActionProposal, m watchMetric, sched watchSchedule, due, now, next time.Time) (bool, time.Time, error) {
	prev := parseWatchMetricState(jsonMapString(row, "metric_state_json"))
	var reading watchMetricReading
	checkpoint := func() (bool, time.Time, error) {
		_, err := s.commitWatchCheckpoint(ctx, s.scheduleTickWrite(row, next, &reading, time.Time{}))
		return false, next, err
	}
	unavailable := func() (bool, time.Time, error) {
		// An unavailable reading never authorizes execution. Preserve only
		// the deduplication keys so a transient error cannot repeat a request.
		unknown := &watchObjectiveState{Status: "unavailable"}
		if prev.Objective != nil {
			unknown.Fingerprint = prev.Objective.Fingerprint
			unknown.ApprovalID = prev.Objective.ApprovalID
		}
		reading = watchMetricReading{State: watchMetricState{LastCheckedAt: formatWatchFireTime(due), LastError: errObjectiveUnavailable.Error(), Objective: unknown}, Err: errObjectiveUnavailable}
		return checkpoint()
	}
	delivery, _, err := parseWatchDeliveryConfig(def.DeliveryJSON)
	if err != nil || delivery.Kind != "inbox" || delivery.Digest.Enabled || def.Lifecycle != "durable" || proposal.Required || def.Query != "" || def.EnrichJSON != "" || !s.watchLeaseCurrent(ctx, &def) {
		return unavailable()
	}
	owner, cancel := context.WithTimeout(owner, watchValidationProbeTimeout)
	defer cancel()
	owner, err = s.watchOperatingContext(owner, true)
	if err != nil {
		return unavailable()
	}
	r, err := s.scanObjective(owner, m)
	if err != nil {
		return unavailable()
	}
	reading.State = objectiveReading(r, due)
	state := reading.State.Objective
	state.Fingerprint = reviewKey(objectivePin(row), r.Fingerprint)
	prior := prev.Objective
	if prior != nil && state.Fingerprint == prior.Fingerprint {
		state.ApprovalID = prior.ApprovalID
		return checkpoint()
	}
	if r.Status == "healthy" && (prior == nil || prior.Status == "healthy") {
		return checkpoint()
	}
	eventID, _ := watchScheduleEventID(def.ID, due)
	var approval map[string]any
	if r.Recommendation != nil {
		approval, err = s.objectiveProposal(withAgentCaller(owner), row, def, eventID, r)
		if err != nil {
			return unavailable()
		}
		state.ApprovalID = stringMapValue(approval, "id")
	}
	if !core.SourceAccessStillCurrent(owner) || !s.watchLeaseCurrent(ctx, &def) {
		return unavailable()
	}
	payload := map[string]any{"kind": "objective", "status": r.Status, "breached": reading.State.Breached, "trials": r.Trials, "rejected": r.Rejected, "observed": r.Current.Metrics}
	if approval != nil {
		payload["approval_id"] = state.ApprovalID
		payload["projected"] = r.Recommendation.Projected.Metrics
	}
	event, err := s.watchScheduleEventInput(&def, proposal, sched, due, now, payload, nil)
	if err != nil {
		return false, next, err
	}
	writes := []gql.Query{s.storeQuery("watch_events", "id").As("event").Insert(event)}
	if approval != nil {
		writes = append(writes, s.storeQuery("approvals", "id").As("proposal").Insert(approval))
	}
	commit := func(snapshot map[string]any) error {
		return s.writeWithWatchEventRevision(ctx, def.AccountID, def.OwnerID, s.scheduleTickWrite(snapshot, next, &reading, now), writes...)
	}
	err = commit(row)
	if errors.Is(err, core.ErrMatchCount) {
		// An unavailable reading from a competing replica must not swallow
		// a verified result for this same tick. Never replace a valid check.
		latest, e := s.internalWatchStoreRow(ctx, def.ID)
		if e != nil {
			return false, next, e
		}
		last := parseWatchMetricState(jsonMapString(latest, "metric_state_json"))
		nextDue, _ := parseWatchTime(stringMapValue(latest, "next_fire_at"))
		if latest == nil || last.Objective == nil || last.Objective.Status != "unavailable" || last.LastCheckedAt != reading.State.LastCheckedAt ||
			!nextDue.Equal(next) || objectivePin(latest) != objectivePin(row) || !matchesThreadOwner(latest, def.OwnerID, def.AccountID) ||
			!watchRowRunnable(latest) || !s.watchLeaseCurrent(ctx, &def) || !core.SourceAccessStillCurrent(owner) {
			return false, next, nil
		}
		err = commit(latest)
		if errors.Is(err, core.ErrMatchCount) {
			return false, next, nil
		}
	}
	if err != nil {
		return false, next, err
	}
	if approval != nil {
		s.notify(ctx, approvalPendingNotification(approval, approvalSummaryText(approval)))
	}
	if err = s.publishScheduledWatchEvent(ctx, &def, event, true); err != nil {
		return true, next, err
	}
	s.markWatchChanged("objective checked")
	return true, next, s.bumpWorkRevision(ctx, "watches", def.AccountID, def.OwnerID)
}

// Resolve a literal saved name once under the creator's access. Subsequent
// ticks always use that exact revision, even after a same-name replacement.
func (s *graphjinService) watchMetricInput(ctx context.Context, raw any) (watchMetric, bool, error) {
	var v map[string]any
	switch x := raw.(type) {
	case map[string]any:
		v = x
	case string, json.RawMessage:
		var text string
		if data, ok := x.(json.RawMessage); ok {
			text = string(data)
		} else {
			text = x.(string)
		}
		if json.Unmarshal([]byte(text), &v) != nil {
			return parseWatchMetricInput(raw)
		}
	}
	if _, ok := v["objective"]; !ok {
		return parseWatchMetricInput(raw)
	}
	rt, setup := ctx.Value(objectiveSetupKey{}).(*objectiveRuntime)
	if isAgentCaller(ctx) && (!setup || rt == nil || ctx.Value(comparisonChatKey{}) != true) {
		return watchMetric{}, false, errWatchObjective
	}
	// Do not rewrite the caller's GraphQL input or the audit trail.
	b, err := json.Marshal(v)
	if err != nil || len(b) > 16384 {
		return watchMetric{}, false, errWatchObjective
	}
	v = nil
	if json.Unmarshal(b, &v) != nil {
		return watchMetric{}, false, errWatchObjective
	}
	obj := mapFromAny(v["objective"])
	limits, _ := obj["constraints"].([]any)
	fields := []map[string]any{v}
	for _, arg := range limits {
		fields = append(fields, mapFromAny(arg))
	}
	var names map[string]string
	for _, field := range fields {
		name, named := field["metric_name"]
		if !named {
			continue
		}
		key, ok := name.(string)
		if _, hasID := field["metric_id"]; !ok || hasID || metricKey(key) == "" {
			return watchMetric{}, false, errWatchObjective
		}
		if names == nil {
			names, err = s.visibleObjectiveNames(ctx)
			if err != nil {
				return watchMetric{}, false, err
			}
		}
		id := names[metricKey(key)]
		if id == "" {
			return watchMetric{}, false, errors.New("use the exact name of one visible active saved metric or its revision ID")
		}
		delete(field, "metric_name")
		field["metric_id"] = id
	}
	metric, present, err := parseWatchMetricInput(v)
	if setup && err == nil {
		if !present || metric.Objective == nil || !rt.allowed[metric.MetricID] {
			return watchMetric{}, false, errWatchObjective
		}
		for _, bound := range metric.Objective.Constraints {
			if !rt.allowed[bound.MetricID] {
				return watchMetric{}, false, errWatchObjective
			}
		}
	}
	return metric, present, err
}

func (s *graphjinService) visibleObjectiveNames(ctx context.Context) (map[string]string, error) {
	names, _, err := s.visibleMetricRevisions(ctx)
	return names, err
}

func (s *graphjinService) visibleMetricRevisions(ctx context.Context) (map[string]string, map[string]metricRevision, error) {
	return s.visibleMetricRevisionsIn(ctx, "")
}

func (s *graphjinService) visibleMetricRevisionsIn(ctx context.Context, ns string) (map[string]string, map[string]metricRevision, error) {
	book, err := s.readMetricBook(ctx, ns)
	if err != nil {
		return nil, nil, errMetricUnavailable
	}
	shared, err := s.eligibleWorkMetrics(ctx, ns)
	if err != nil {
		return nil, nil, errMetricUnavailable
	}
	choices := book.Active
	for _, p := range shared {
		choices = append(choices, p.metricRevision)
	}
	names := map[string]string{}
	revs := map[string]metricRevision{}
	for _, m := range choices {
		k := metricKey(m.Rule.Name)
		if !s.visibleMetricRule(ctx, m.Rule) {
			continue
		}
		revs[m.ID] = m
		if id, seen := names[k]; seen && id != m.ID {
			names[k] = ""
		} else {
			names[k] = m.ID
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, nil, errMetricUnavailable
	}
	return names, revs, nil
}
