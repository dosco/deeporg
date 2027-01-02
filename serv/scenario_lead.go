package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Set only by metricChat for the signed-in owner's private interactive turn.
type comparisonChatKey struct{}

func (r leadRunner) comparisonsEnabled(ctx context.Context, req gjagent.Request) bool {
	origin := runOriginFrom(ctx)
	if ctx.Value(comparisonChatKey{}) != true || r.service == nil || r.conf.ReadOnly || r.conf.HeldWritesOnly || r.conf.WriteApproval != gjagent.WriteApprovalRequired ||
		req.TaskID != "" || req.DocumentSelection != nil || req.PermissionHistory || req.OutcomeMiss || len(req.Context) > 0 ||
		origin.Origin != approvalOriginChat || origin.Profile != "" || runThreadProfile(ctx) != "" || origin.RunAsID != "" || origin.DelegatedBy != "" || !r.service.approvalsEnabled() || !r.service.conf().MCP.AllowMutations {
		return false
	}
	for _, tab := range r.service.conf().Core.Tables {
		if tab.ScenarioSafe && !tab.Generated {
			return true
		}
	}
	return false
}

type comparisonMetric struct {
	Ref           string         `json:"metric_id"`
	Name          string         `json:"name"`
	Formula       string         `json:"formula"`
	StoredFilters []metricFilter `json:"stored_filters,omitempty"`
	LargestRead   int            `json:"largest_read_rows"`
	Unit          string         `json:"unit"`
}

type comparisonCatalog struct {
	metrics   []comparisonMetric
	tables    [][3]string
	revisions map[string]string
}

// Limit the worker's choices to visible definitions on tables read this turn.
// No private metric book, saved question or revision ID goes into the prompt.
func (s *graphjinService) comparisonCatalog(ctx context.Context, ns string, proof *proposalProof) (comparisonCatalog, error) {
	var out comparisonCatalog
	reads := proof.snapshot()
	if len(reads) == 0 || !core.SourceAccessStillCurrent(ctx) {
		return out, gjagent.ErrProposalEvidence
	}
	book, err := s.readMetricBook(ctx, ns)
	if err != nil {
		return out, errMetricUnavailable
	}
	published, err := s.eligibleWorkMetrics(ctx, ns)
	if err != nil {
		return out, errMetricUnavailable
	}
	choices := book.Active
	for _, p := range published {
		choices = append(choices, p.metricRevision)
	}
	out.revisions = make(map[string]string)
	seen := make(map[string]string)
	for _, m := range choices {
		d := m.Rule
		scope := proposalScope(ctx, d.Database, d.Table, ns)
		// A model summary can contain only its favorite record even when
		// the addressed investigation read more. Give the worker a signal
		// to recheck the source. Never expose digests or sum overlapping reads.
		largest := 0
		for _, read := range reads {
			if read.Scope == scope && read.Schema == d.Schema {
				largest = max(largest, len(read.Rows))
			}
		}
		if largest == 0 || d.Measure.CurrencyColumn != "" || !s.visibleMetricRule(ctx, d) {
			continue
		}
		formula := workFormula(d)
		if formula == "" {
			continue
		}
		name := metricKey(d.Name)
		if prev := seen[name]; prev != "" {
			if prev != formula {
				return comparisonCatalog{}, errors.New("multiple visible calculations have the same name. Clarify which definition to use")
			}
			continue
		}
		if len(out.metrics) >= 16 {
			return comparisonCatalog{}, errors.New("too many saved measures for this comparison. Narrow the investigation")
		}
		seen[name] = formula
		ref := fmt.Sprintf("m%d", len(out.metrics)+1)
		out.metrics = append(out.metrics, comparisonMetric{Ref: ref, Name: d.Name, Formula: d.description(), Unit: d.Unit, StoredFilters: slices.Clone(d.Filters), LargestRead: largest})
		out.revisions[ref] = m.ID
		out.tables = append(out.tables, [3]string{d.Database, d.Schema, d.Table})
	}
	if len(out.metrics) == 0 {
		return out, errors.New("no eligible saved measures on the investigated records. Ask for the missing definition before comparing")
	}
	return out, nil
}

func (r leadRunner) compareScenarios(ctx context.Context, req gjagent.Request, d gjagent.DelegateRequest, proof *proposalProof) (gjagent.Response, error) {
	if !r.comparisonsEnabled(ctx, req) || d.ReplyTo == nil || !d.ReadOnly || d.Proposal || d.Goal || d.StatedChange {
		return gjagent.Response{}, errScenarioUnavailable
	}
	catalog, err := r.service.comparisonCatalog(ctx, req.Namespace, proof)
	if err != nil {
		return gjagent.Response{}, err
	}
	cfg := r.conf
	cfg.HeldWritesOnly = true
	base, err := newServiceAgentRuntime(r.service, cfg)
	if err != nil {
		return gjagent.Response{}, err
	}
	rt := &comparisonRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), catalog: catalog, namespace: req.Namespace}
	worker, err := newGraphJinAgentRunner(r.service, cfg, gjagent.WithRuntime(rt))
	if err != nil {
		return gjagent.Response{}, err
	}
	ctx = context.WithValue(ctx, auditDelegateKey{}, d.Index)
	ctx = context.WithValue(ctx, proofKey{}, proof)
	ctx = context.WithValue(ctx, verifiedProposalKey{}, true)
	return checkpointWorker(ctx, d, comparisonWorker{worker, rt}, gjagent.Request{
		Operating: req.Operating.Worker(), Instruction: d.Question, Namespace: req.Namespace,
		ComparisonOnly: true, PrefetchCatalogIDs: r.service.catalogTableIDs(ctx, catalog.tables),
		Capabilities: req.Capabilities, Observer: d.Observer, Context: map[string]any{"comparison_metrics": catalog.metrics, "prior_exchange": priorExchange(d)},
	})
}

// A numerical guess or an ordinary read cannot stand in for a Core report.
type comparisonWorker struct {
	graphjinAgentRunner
	runtime *comparisonRuntime
}

func (w comparisonWorker) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	resp, err := w.graphjinAgentRunner.Run(ctx, req)
	if err != nil || resp.Status != gjagent.StatusAnswered {
		return resp, err
	}
	w.runtime.mu.Lock()
	defer w.runtime.mu.Unlock()
	if w.runtime.report == nil || resp.Approval != nil || len(resp.Errors) != 0 {
		return gjagent.Response{}, errors.New("no verified scenario comparison was returned")
	}
	resp.Data = w.runtime.details
	return resp, nil
}

type comparisonRuntime struct {
	*serviceAgentRuntime
	catalog   comparisonCatalog
	namespace string
	mu        sync.Mutex
	report    *core.ScenarioReport
	details   map[string]any
	template  string
	bindings  map[string]bool
}

// No direct mutation is permitted, including through a fallback path that
// never entered the worker's proposal protocol.
func (r *comparisonRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	if gjagent.ContainsMutationOperation(stringArg(args, "query")) {
		return nil, errScenarioUnavailable
	}
	return r.serviceAgentRuntime.ExecuteGraphQL(ctx, args)
}

// This worker can only run the rollback branch of prepareScenarios. It has
// no path to the approval writer, autonomy rules or submission of a goal.
func (r *comparisonRuntime) ProposeWrite(ctx context.Context, args map[string]any) (any, *gjagent.Approval, error) {
	// One worker answers one decision. Even when the worker tries
	// multiple calls, only a fresh, complete comparison may reach the lead.
	r.mu.Lock()
	defer r.mu.Unlock()
	r.report, r.details = nil, nil
	if proofFrom(ctx) == nil || ctx.Value(comparisonChatKey{}) != true || stringArg(args, "namespace") != r.namespace || args["propose_goal"] != nil {
		return nil, nil, errScenarioUnavailable
	}
	query := stringArg(args, "query")
	// A literal in the filter or update can change an alternative even
	// with identical variables. Keep one template for this decision.
	if r.template != "" && query != r.template {
		return nil, nil, errors.New("use the original filtered update template with all alternatives in scenarios.options. Start a new comparison if the template needs to change")
	}
	actions := gjagent.MutationActionsWith(query, r.service.apiRootActions())
	if len(actions) != 1 || actions[0] != gjagent.CapabilityActionDataUpdate || len(gjagent.MutationRootFields(query)) != 1 {
		return nil, nil, errScenarioUnavailable
	}
	raw := args["expect"]
	if text, ok := raw.(string); ok {
		raw = json.RawMessage(text)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, nil, errScenarioUnavailable
	}
	var input map[string]any
	if decodeJSONUseNumber(b, &input) != nil {
		return nil, nil, errScenarioUnavailable
	}
	spec, err := parseScenarioRequest(input["scenarios"])
	if err != nil || spec.Request.Select != "" || spec.Request.Monitor != nil || spec.Request.Rationale != "" {
		return nil, nil, errScenarioUnavailable
	}
	// The worker sometimes supplies human-readable names. Only this
	// private preview can normalize spaces. Core still enforces valid,
	// distinct names (including collisions) and never takes IDs from them.
	for i := range spec.Request.Options {
		opt := &spec.Request.Options[i]
		opt.Name = strings.ReplaceAll(strings.TrimSpace(opt.Name), " ", "_")
	}
	key, ok := input["metric_id"].(string)
	if !ok || r.catalog.revisions[key] == "" {
		return nil, nil, errMetricUnavailable
	}
	ids := []string{key}
	for i, c := range spec.Request.Constraints {
		id := r.catalog.revisions[c.ID]
		if id == "" {
			return nil, nil, errMetricUnavailable
		}
		ids = append(ids, c.ID)
		spec.Request.Constraints[i].ID = id
	}
	input["metric_id"] = r.catalog.revisions[key]
	input["scenarios"] = spec.Request
	// A pure comparison has no follow-up or approval lifetime.
	input["within_hours"] = 1.0
	exp, _, measure, err := r.service.prepareChangeExpectation(ctx, r.namespace, input, false)
	if err != nil {
		return nil, nil, err
	}
	vars, err := json.Marshal(args["variables"])
	if err != nil {
		return nil, nil, errScenarioUnavailable
	}
	db, table, reason, problems := r.service.approvalDryRunTarget(ctx, query, string(vars), r.namespace)
	if len(problems) > 0 {
		return nil, nil, errors.New(strings.Join(problems, ", "))
	}
	if reason != "" {
		return nil, nil, errScenarioUnavailable
	}
	target, err := r.service.approvalTargets(ctx, db, table, query, string(vars), r.namespace)
	if err != nil {
		return nil, nil, err
	}
	// Compare all alternatives together. A later single-option trial
	// cannot replace a previous one or be ranked against an older snapshot.
	bindings := make(map[string]bool, len(spec.Request.Options))
	for _, option := range spec.Request.Options {
		var values map[string]any
		if len(option.Variables) > 0 && decodeJSONUseNumber(option.Variables, &values) != nil {
			return nil, nil, errScenarioUnavailable
		}
		bindings[documentHash(values)] = true
	}
	for prior := range r.bindings {
		if !bindings[prior] {
			// A correction must include both sides of a split request.
			maps.Copy(r.bindings, bindings)
			return nil, nil, errors.New("submit all alternatives together in one scenarios.options array, including the earlier options. Separate snapshots cannot determine a winner")
		}
	}
	out, err := r.prepareScenarioReview(ctx, target, query, exp, measure, true)
	if err != nil {
		return nil, nil, err
	}
	report, ok := mapFromAny(out)["scenarios"].(core.ScenarioReport)
	if !ok {
		return nil, nil, errScenarioUnavailable
	}
	for _, trial := range append([]core.ScenarioResult{report.Baseline}, report.Options...) {
		if len(trial.Metrics) != len(ids) {
			return nil, nil, errScenarioUnavailable
		}
		for i := range trial.Metrics {
			trial.Metrics[i].MetricID = ids[i]
		}
	}
	if !report.Complete {
		return nil, nil, errors.New("the comparison is incomplete. Narrow the question or increase the trial limit before recommending an option")
	}
	r.template, r.bindings = query, bindings
	r.report = &report
	details := map[string]any{"scenarios": report}
	if key := mapFromAny(out)["winning_record"]; key != nil {
		details["winning_record"] = key
	}
	// Numeric measures retain the saved calculation so that a number
	// can be interpreted in the column's units without guessing a label.
	var used []map[string]string
	for _, metric := range r.catalog.metrics {
		if slices.Contains(ids, metric.Ref) {
			aggregate, _, _ := strings.Cut(metric.Formula, " where ")
			used = append(used, map[string]string{"metric_id": metric.Ref, "aggregate": aggregate, "unit": metric.Unit})
		}
	}
	details["measures"] = used
	r.details = details
	return map[string]any{"scenarios": report, "winning_record": details["winning_record"], "measures": used, "executed": false, "approval_created": false}, nil, nil
}
