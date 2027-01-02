package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var errAnalysisUnavailable = errors.New("cannot verify this analysis with the current saved metrics, source and access")
var errAnalysisInput = errors.New("use only the explicit record ID and new values, or two exact ordered history instants, from the original question")

type analysisKey struct{}
type analysisWorker struct {
	graphjinAgentRunner
	rt *analysisRuntime
}
type analysisRuntime struct {
	*serviceAgentRuntime
	mode, question string
	scope          analysisScope
	mu             sync.Mutex
	answer         string
}

// The journal binds the private definitions, current predicates and owner.
// Only the display names, units and permitted column names go to the worker.
type analysisScope struct {
	Owner, Account, Role, Access string
	Registries                   map[string]core.MetricRegistry
	Tables                       map[string]analysisTable
}
type analysisTable struct {
	Source  string            `json:"source"`
	Key     string            `json:"key"`
	Columns map[string]string `json:"columns"`
}

func (r leadRunner) historyEnabled(ctx context.Context, req gjagent.Request) bool {
	o := runOriginFrom(ctx)
	if r.service == nil || ctx.Value(comparisonChatKey{}) != true || req.Namespace != "" || req.TaskID != "" || len(req.Context) > 0 || req.DocumentSelection != nil || req.PermissionHistory || req.OutcomeMiss || o.Origin != approvalOriginChat || o.Profile != "" || runThreadProfile(ctx) != "" || o.RunAsID != "" || o.DelegatedBy != "" {
		return false
	}
	for _, t := range r.service.conf().Core.Tables {
		if t.Temporal != nil && !t.Generated {
			return true
		}
	}
	return false
}

func (s *graphjinService) analysisScope(ctx context.Context, mode, question string) (analysisScope, error) {
	ctx = withAgentCaller(ctx)
	owner, ok := artifactUserID(ctx)
	if !ok || !core.SourceAccessStillCurrent(ctx) || ctx.Value(comparisonChatKey{}) != true {
		return analysisScope{}, errAnalysisUnavailable
	}
	names, revs, err := s.visibleMetricRevisions(ctx)
	if err != nil {
		return analysisScope{}, errAnalysisUnavailable
	}
	scope := analysisScope{Owner: owner, Account: workAccountID(ctx), Role: s.gj().RequestRole(ctx), Access: proposalScope(ctx, "", "", ""), Registries: map[string]core.MetricRegistry{}, Tables: map[string]analysisTable{}}
	keys := slices.Sorted(maps.Keys(names))
	switch mode {
	case "impact":
		if !s.conf().MCP.AllowMutations || !s.approvalsEnabled() || s.goalPermitted(ctx) != nil {
			return analysisScope{}, errAnalysisUnavailable
		}
	case "metric_history":
		keys = mentionedObjectives(names, question)
	default:
		return analysisScope{}, errAnalysisUnavailable
	}
	for _, key := range keys {
		m := revs[names[key]]
		if m.ID == "" || m.Rule.Measure.CurrencyColumn != "" || workFormula(m.Rule) == "" {
			if mode == "metric_history" {
				return analysisScope{}, errAnalysisUnavailable
			}
			continue
		}
		q, e := m.outcomeRead("", "", nil)
		if e != nil {
			return analysisScope{}, errAnalysisUnavailable
		}
		reg := scope.Registries[m.Rule.Database]
		reg.Measures = append(reg.Measures, core.ScenarioMeasure{Name: fmt.Sprintf("m%d", len(reg.Measures)+1), Label: m.Rule.Name, MetricID: m.ID, Unit: m.Rule.Unit, Outcome: q})
		scope.Registries[m.Rule.Database] = reg
	}
	if mode == "metric_history" {
		if len(scope.Registries) != 1 || len(keys) > core.MaxAnalysisMeasures {
			return analysisScope{}, errAnalysisUnavailable
		}
		return scope, nil
	}
	ambiguous := map[string]bool{}
	for _, tab := range s.conf().Core.Tables {
		source := tab.Source
		if source == "" {
			source = tab.Database
		}
		reg, ok := scope.Registries[source]
		if !ok || !tab.ScenarioSafe || tab.Generated || len(reg.Measures) > core.MaxAnalysisMeasures {
			continue
		}
		meta, e := s.gj().GetTableSchemaFor(ctx, source, tab.Name)
		if e != nil || meta == nil || meta.Blocked || meta.Name != tab.Name || tab.Schema != "" && meta.Schema != tab.Schema || len(meta.PrimaryKeys) > 1 || len(meta.Columns) > 32 {
			continue
		}
		pk := meta.PrimaryKey
		if len(meta.PrimaryKeys) == 1 {
			pk = meta.PrimaryKeys[0]
		}
		t := analysisTable{Source: source, Key: pk, Columns: map[string]string{}}
		for _, c := range meta.Columns {
			if !c.Array {
				t.Columns[c.Name] = c.Type
			}
		}
		if pk == "" || t.Columns[pk] == "" {
			continue
		}
		if _, exists := scope.Tables[tab.Name]; exists {
			ambiguous[tab.Name] = true
		}
		scope.Tables[tab.Name] = t
	}
	for name := range ambiguous {
		delete(scope.Tables, name)
	}
	if len(scope.Tables) == 0 || len(scope.Tables) > 32 {
		return analysisScope{}, errAnalysisUnavailable
	}
	if err = s.analysisDependencies(ctx, &scope); err != nil {
		return analysisScope{}, errAnalysisUnavailable
	}
	return scope, nil
}

func (r leadRunner) analyzeMetrics(ctx context.Context, req gjagent.Request, d gjagent.DelegateRequest) (gjagent.Response, error) {
	if !d.ReadOnly || d.Proposal || d.StatedChange || d.Goal || d.Compare || d.Objective || d.Feasibility || d.KeepOpen || d.ReplyTo != nil || req.Namespace != "" {
		return gjagent.Response{}, errAnalysisUnavailable
	}
	enabled := d.Analysis == "impact" && r.comparisonsEnabled(ctx, req) ||
		d.Analysis == "metric_history" && r.historyEnabled(ctx, req)
	if !enabled {
		return gjagent.Response{}, errAnalysisUnavailable
	}
	scope, err := r.service.analysisScope(ctx, d.Analysis, req.Instruction)
	if err != nil {
		return analysisClarification(d.Analysis), nil
	}
	cfg := readOnlyAgentConfig(r.conf)
	cfg.Selection.Enabled = false
	base, err := newServiceAgentRuntime(r.service, cfg)
	if err != nil {
		return gjagent.Response{}, err
	}
	rt := &analysisRuntime{serviceAgentRuntime: base.(*serviceAgentRuntime), mode: d.Analysis, question: req.Instruction, scope: scope}
	worker, err := newGraphJinAgentRunner(r.service, cfg, gjagent.WithRuntime(rt))
	if err != nil {
		return gjagent.Response{}, err
	}
	ctx = context.WithValue(ctx, auditDelegateKey{}, d.Index)
	ctx = context.WithValue(ctx, analysisKey{}, rt)
	// A private, multi-read result has no single shareable query proof.
	if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil {
		rec.record(context.WithValue(ctx, auditDryRunKey{}, true), core.ExecutionAudit{Operation: "query", Partial: true})
	}
	facts := map[string]any{}
	if d.Analysis == "impact" {
		tables := map[string]any{}
		for name, t := range scope.Tables {
			tables[name] = map[string]any{"key": t.Key, "columns": t.Columns}
		}
		facts["tables"] = tables
	} else {
		units := map[string]string{}
		for _, reg := range scope.Registries {
			for _, m := range reg.Measures {
				units[m.Label] = m.Unit
			}
		}
		facts["metrics_and_units"] = units
	}
	resp, err := checkpointWorker(ctx, d, analysisWorker{worker, rt}, gjagent.Request{
		Operating: req.Operating.Worker(), Capabilities: req.Capabilities, Observer: d.Observer, Analysis: d.Analysis, Context: facts,
		Instruction: req.Instruction + "\nRun the private " + d.Analysis + " check with execute_graphql({analysis: ...}) only. Use the verified answer from result.data.analysis.answer.",
	})
	if err != nil {
		return gjagent.Response{}, err
	}
	if !rt.current(ctx) {
		return gjagent.Response{}, errAnalysisUnavailable
	}
	return resp, nil
}

func analysisClarification(mode string) gjagent.Response {
	text := "I couldn't verify that projection. Please specify one record ID and an exact new value on an eligible table with saved metrics."
	if mode == "metric_history" {
		text = "I couldn't verify both historical readings. Please provide a saved metric with recorded validity intervals and two exact instants."
	}
	return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: text}
}

func (r *analysisRuntime) current(ctx context.Context) bool {
	if ctx.Value(analysisKey{}) != r || ctx.Err() != nil || !core.SourceAccessStillCurrent(ctx) {
		return false
	}
	next, err := r.service.analysisScope(ctx, r.mode, r.question)
	return err == nil && documentHash(next) == documentHash(r.scope) && core.SourceAccessStillCurrent(ctx)
}

func (w analysisWorker) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	resp, err := w.graphjinAgentRunner.Run(ctx, req)
	if err != nil {
		return gjagent.Response{}, err
	}
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	if resp.Status != gjagent.StatusAnswered || resp.Approval != nil || len(resp.Errors) > 0 || w.rt.answer == "" {
		out := analysisClarification(w.rt.mode)
		out.Usage = resp.Usage
		return out, nil
	}
	resp.Answer = w.rt.answer
	resp.Data = map[string]any{"analysis": map[string]any{"answer": resp.Answer, "mode": w.rt.mode}}
	resp.Evidence = resp.Data
	return resp, nil
}

func (r *analysisRuntime) ExecuteGraphQL(context.Context, map[string]any) (any, error) {
	return nil, errAnalysisUnavailable
}

func (r *analysisRuntime) ProposeWrite(context.Context, map[string]any) (any, *gjagent.Approval, error) {
	return nil, nil, errAnalysisUnavailable
}

func (r *analysisRuntime) AnalyzeMetrics(ctx context.Context, input any) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.answer != "" {
		return nil, errors.New("use the verified analysis already returned")
	}
	if !r.current(ctx) {
		return nil, errAnalysisUnavailable
	}
	raw, e := json.Marshal(input)
	if e != nil || len(raw) > 4096 {
		return nil, errAnalysisInput
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, errAnalysisInput
	}
	ctx, e = r.service.measureContext(withAgentCaller(ctx), true)
	if e != nil {
		return nil, errAnalysisUnavailable
	}
	ctx, e = core.WithPhysicalDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
	if e != nil {
		return nil, e
	}
	var result core.MetricAnalysis
	var edit string
	switch r.mode {
	case "metric_history":
		var w core.HistoryWindow
		if len(fields) != 2 || fields["from"] == nil || fields["to"] == nil || json.Unmarshal(raw, &w) != nil || !analysisLiteral(r.question, w.From) || !analysisLiteral(r.question, w.To) {
			return nil, errAnalysisInput
		}
		for source, reg := range r.scope.Registries {
			result, e = r.service.gj().ExplainMetricHistory(ctx, source, "", reg, w)
		}
	case "impact":
		var v struct {
			Table, ID string
			Set       map[string]string
		}
		if len(fields) != 3 || fields["table"] == nil || fields["id"] == nil || fields["set"] == nil || json.Unmarshal(raw, &v) != nil || len(v.Set) < 1 || len(v.Set) > 8 {
			return nil, errAnalysisInput
		}
		tab, ok := r.scope.Tables[v.Table]
		if !ok {
			return nil, errAnalysisInput
		}
		target, query, err := r.edit(ctx, v.Table, tab, v.ID, v.Set)
		if err != nil {
			return nil, err
		}
		result, e = r.service.gj().AnalyzeImpact(ctx, target, query, r.scope.Registries[tab.Source])
		var changes []string
		for _, col := range slices.Sorted(maps.Keys(v.Set)) {
			changes = append(changes, fmt.Sprintf("%s set to %q", col, v.Set[col]))
		}
		edit = fmt.Sprintf("%s ID %s with %s", v.Table, v.ID, strings.Join(changes, ", "))
	default:
		return nil, errAnalysisUnavailable
	}
	if e != nil || !r.current(ctx) {
		return nil, errAnalysisUnavailable
	}
	r.answer = analysisAnswer(result, edit)
	return map[string]any{"data": map[string]any{"analysis": map[string]any{"answer": r.answer, "mode": r.mode}}}, nil
}

// Require distinct, literal values from the user's original turn. Examples,
// model-generated questions and substrings of larger amounts do not qualify.
func analysisLiteral(q, v string) bool {
	if strings.TrimSpace(v) == "" || len(v) > 128 || strings.ContainsAny(v, "\r\n") {
		return false
	}
	if _, e := metricTarget(v); e == nil {
		return statedAmounts(q)[v] > 0
	}
	return regexp.MustCompile(`(?:^|[^\pL\pN_])` + regexp.QuoteMeta(v) + `(?:$|[^\pL\pN_])`).MatchString(q)
}

func (r *analysisRuntime) edit(ctx context.Context, name string, t analysisTable, id string, set map[string]string) (core.RowReview, string, error) {
	bad := core.RowReview{}
	amounts := statedAmounts(r.question)
	bind := func(col, v string) (any, bool) {
		if !analysisLiteral(r.question, v) {
			return nil, false
		}
		typ, _, _ := strings.Cut(strings.ToLower(t.Columns[col]), "(")
		switch strings.TrimSuffix(typ, " unsigned") {
		case "bigint", "int", "int2", "int4", "int8", "integer", "mediumint", "smallint", "tinyint":
			if amounts[v] <= 0 {
				return nil, false
			}
			amounts[v]--
			return json.Number(v), true
		case "text", "varchar", "character varying", "char", "uuid":
			return v, true
		}
		return nil, false
	}
	key, ok := bind(t.Key, id)
	if !ok {
		return bad, "", errAnalysisInput
	}
	vars := gql.Vars{"analysisID": key}
	values := gql.Values{}
	for i, col := range slices.Sorted(maps.Keys(set)) {
		val, ok := bind(col, set[col])
		if !ok || col == t.Key {
			return bad, "", errAnalysisInput
		}
		k := fmt.Sprintf("value%d", i)
		values[col] = gql.Param(k)
		vars[k] = val
	}
	doc, bindings, err := gql.From(name).Database(t.Source).Where(gql.Eq(t.Key, gql.Param("analysisID"))).Update(values).Returning(t.Key).Build(vars)
	if err != nil {
		return bad, "", errAnalysisInput
	}
	query := doc.String()
	source, table, reason, problems := r.service.approvalDryRunTarget(ctx, query, string(bindings), "")
	if source != t.Source || table != name || reason != "" || len(problems) != 0 {
		return bad, "", errAnalysisUnavailable
	}
	target, err := r.service.approvalTargets(ctx, source, name, query, string(bindings), "")
	if err != nil || !slices.Equal(target.keys, []string{t.Key}) || len(target.changed) != len(set) {
		return bad, "", errAnalysisUnavailable
	}
	return target.review, query, nil
}
