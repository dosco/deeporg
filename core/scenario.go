package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// ScenarioPlan compares bindings of one filtered, local update. Each measure
// is a single @outcome. Bounds are mandatory constraints, independent of rank.
// Only use tables whose triggers and functions are fully transactional.
type ScenarioPlan struct {
	// RequireSafeTable requires an explicit operator declaration. Use it
	// whenever a worker or another untrusted caller supplies alternatives.
	RequireSafeTable bool
	// CheckTarget may reject a trial before the update. It must only check
	// in-memory evidence, without database calls or side effects. Hosts may
	// omit it during confirmation because every approved row is digest-bound.
	CheckTarget func(row map[string]any) error `json:"-"`
	Mutation    string
	Options     []ScenarioOption
	Measures    []ScenarioMeasure
	Search      *ScenarioSearch
}

type ScenarioOption struct {
	Name      string          `json:"name"`
	Variables json.RawMessage `json:"variables"`
}

type ScenarioMeasure struct {
	// Optional host-supplied display metadata travels with the decision.
	MetricID, Label, Unit string
	Name                  string
	Outcome               ReviewQuery
	// Prefer is "", "min" or "max". Earlier preferences take precedence.
	Prefer string
}

type ScenarioReport struct {
	Baseline ScenarioResult   `json:"baseline"`
	Options  []ScenarioResult `json:"options"`
	Best     string           `json:"best,omitempty"`
	Complete bool             `json:"complete"`
	Trials   int              `json:"trials"`
	Total    int              `json:"total"`
}

type ScenarioResult struct {
	Name     string           `json:"name"`
	Members  []string         `json:"members,omitempty"`
	Eligible bool             `json:"eligible"`
	Reason   string           `json:"reason,omitempty"`
	Rows     int              `json:"rows"`
	Metrics  []ScenarioMetric `json:"metrics,omitempty"`
}

type ScenarioMetric struct {
	MetricID string        `json:"metric_id,omitempty"`
	Label    string        `json:"label,omitempty"`
	Unit     string        `json:"unit,omitempty"`
	Name     string        `json:"name"`
	Total    string        `json:"total"`
	Delta    string        `json:"delta"`
	Check    *OutcomeCheck `json:"check,omitempty"`
	Prefer   string        `json:"prefer,omitempty"`
}

var ErrScenario = errors.New("scenario requires distinct named options, a filtered transactional update and one to four local outcome measures")
var errTrialRollback = errors.New("discard scenario trial")

type scenarioReview struct {
	projection *objectiveProjection
	evidence   *PlanEvidence
	analysis   *MetricAnalysis
	winner     *map[string]any
	followUp   *scenarioFollowUp
	plan       ScenarioPlan
	selection  string
	report     *ScenarioReport
}

// WithScenarios binds a reviewed write to a named option. Set Variables on
// the RowReview to exactly the selected bindings. The host owns the review
// lifetime, exact operation, identity and atomic claim, as for WithOutcome.
func (r RowReview) WithScenarios(plan ScenarioPlan, selection string, report *ScenarioReport) RowReview {
	r.impact = &rowImpact{scenarios: &scenarioReview{plan: plan, selection: selection, report: report}}
	return r
}

// CompareScenarios returns a comparison without authorizing a write. Derive
// targets from the mutation with gql.MutationTargets. The caller must ensure
// trial writes cannot cause external effects. No provider calls are supported.
func (g *GraphJin) CompareScenarios(ctx context.Context, targets RowReview, plan ScenarioPlan) (ScenarioReport, error) {
	return g.scenarioSnapshot(ctx, targets, plan, nil)
}

// CompareScenariosWithWinner also returns the reviewed key columns of a
// single winning row, as read before the trial. A baseline, incomplete
// search, multi-row winner or error returns no key. Option labels and
// mutation bindings are never used as record identifiers.
func (g *GraphJin) CompareScenariosWithWinner(ctx context.Context, targets RowReview, plan ScenarioPlan) (ScenarioReport, map[string]any, error) {
	var winner map[string]any
	report, err := g.runScenarioSnapshot(ctx, targets, scenarioReview{plan: plan, winner: &winner})
	if err != nil {
		return ScenarioReport{}, nil, err
	}
	return report, winner, nil
}

func (g *GraphJin) scenarioSnapshot(ctx context.Context, targets RowReview, plan ScenarioPlan, followUp *scenarioFollowUp) (ScenarioReport, error) {
	return g.runScenarioSnapshot(ctx, targets, scenarioReview{plan: plan, followUp: followUp})
}

func (g *GraphJin) runScenarioSnapshot(ctx context.Context, targets RowReview, review scenarioReview) (ScenarioReport, error) {
	var empty ScenarioReport
	engine, err := g.getEngine()
	if err != nil {
		return empty, err
	}
	db, ok := engine.GetDatabase(targets.Source)
	if !ok || !scenarioSource(db) || targets.impact != nil || ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil {
		return empty, ErrScenario
	}
	owned, err := db.beginReviewedTransaction(ctx)
	if err != nil {
		return empty, err
	}
	var report ScenarioReport
	err = owned.runPreview(ctx, func(c context.Context) error {
		if g.Load() != engine {
			return ErrReviewedDataChanged
		}
		review.report = &report
		_, _, err := g.scenariosTx(c, owned.tx, targets, review, "", nil)
		return err
	})
	if err != nil {
		return empty, err
	}
	return report, nil
}

func scenarioSource(db *dbContext) bool {
	if db == nil || db.db == nil || db.nano != nil {
		return false
	}
	switch db.dbtype {
	case "sqlite", "postgres", "mysql", "mariadb", "mssql":
		return true
	}
	return false
}

type scenarioSnapshot struct {
	analysis    *MetricAnalysis
	historyAt   *graph.Node
	requireSafe bool
	g           *GraphJin
	engine      *graphjinEngine
	db          *dbContext
	tx          *sql.Tx
	target      RowReview
	doc         Document
	measures    []outcomeSpec
}

func (s *scenarioSnapshot) read(ctx context.Context) ([]outcomeSet, string, error) {
	values := make([]outcomeSet, len(s.measures))
	proofs := make([]string, len(s.measures))
	// Recheck metadata after every simulated change. Only identical base
	// relations within this one read of the snapshot can share a probe.
	checked := make(map[[2]string]bool)
	for i, spec := range s.measures {
		var ns *string
		if s.target.Namespace != "" {
			ns = &s.target.Namespace
		}
		data, err := s.engine.readReviewedBatch(ctx, s.db, s.tx, &reviewProof{review: spec.read, namespace: ns}, checked)
		if err != nil {
			return nil, "", err
		}
		values[i], err = spec.decode(data, 0)
		if err != nil {
			return nil, "", err
		}
		// Order is not evidence. Totals are reconciled by decode against this map.
		raw, err := json.Marshal(values[i].values)
		if err != nil {
			return nil, "", err
		}
		proofs[i] = receiptHash(raw)
	}
	if s.g.Load() != s.engine || !SourceAccessStillCurrent(ctx) {
		return nil, "", ErrReviewedDataChanged
	}
	return values, receiptHash([]byte(strings.Join(proofs, "."))), ctx.Err()
}

func (s *scenarioSnapshot) state(ctx context.Context, doc Document, vars json.RawMessage) (*gstate, error) {
	rc := &RequestConfig{Tx: s.tx}
	if s.target.Namespace != "" {
		rc.SetNamespace(s.target.Namespace)
	}
	req, err := s.engine.documentRequest(doc, vars, rc)
	if err != nil {
		return nil, err
	}
	st, err := newGState(ctx, s.engine, req)
	if err != nil {
		return nil, err
	}
	if st.management || st.trustedReservedRole {
		return nil, ErrScenario
	}
	return &st, nil
}

// Compile through normal role, state machine and source checks. Only dispatch
// the physical SQL body. A savepoint must never invoke handlers, publish
// cache invalidations, record events or hand work to an external system.
func (s *scenarioSnapshot) update(ctx context.Context, vars json.RawMessage, execute bool) error {
	return s.trialUpdate(ctx, vars, execute, false)
}

func (s *scenarioSnapshot) trialUpdate(ctx context.Context, vars json.RawMessage, execute, registered bool) error {
	st, err := s.state(ctx, s.doc, vars)
	if err != nil {
		return err
	}
	if err = st.routeOperation(); err != nil {
		return err
	}
	if st.multiDB || st.getTargetDBCtx() != s.db || st.r.operation != qcode.QTMutation {
		return ErrScenario
	}
	if err = st.compileAndAuthorize(ctx); err != nil {
		return err
	}
	qc := st.qcode()
	if qc == nil || len(qc.Mutates) != 1 || len(qc.Roots) != 1 || len(qc.Selects) != 1 || qc.Remotes != 0 || qc.Revision != nil || len(qc.HasuraMutations) != 0 || countDatabaseJoins(qc) != 0 || !registered && st.cs.st.match != nil {
		return ErrScenario
	}
	m := qc.Mutates[0]
	if m.Type != qcode.MTUpdate || m.Ti.Name != s.target.Root || m.Ti.Type != "" || m.Ti.Func.Name != "" || strings.HasPrefix(m.Ti.Name, "gj_") || !m.WritesTable || m.Array || len(m.RCols) != 0 || m.ParentID != -1 || !s.db.baseRelationIn(ctx, m.Ti, s.tx) {
		return ErrScenario
	}
	if len(m.Ti.PrimaryCols) != len(s.target.Keys) {
		return ErrScenario
	}
	for i, key := range s.target.Keys {
		if key != m.Ti.PrimaryCols[i].Name {
			return ErrScenario
		}
	}
	if s.requireSafe && !s.safeTable(m.Ti.Schema, m.Ti.Name) {
		return fmt.Errorf("%w: table needs scenario_safe", ErrScenario)
	}
	if _, ro := st.readOnlyMutationRoot(); ro {
		return ErrScenario
	}
	if err = st.readOnlyDatabaseMutationError(true); err != nil {
		return err
	}
	for _, col := range m.Cols {
		if col.Col.PrimaryKey {
			return ErrScenario
		}
		// Presets are server-owned and may refer to hidden columns.
		if s.analysis != nil && !col.Set {
			s.analysis.EditedColumns = append(s.analysis.EditedColumns, col.Col.Name)
			s.analysis.Schema = m.Ti.Schema
		}
	}
	if s.db.dbtype == "mysql" || s.db.dbtype == "mariadb" {
		if err = requireInnoDB(ctx, s.tx, m.Ti); err != nil {
			return err
		}
	}
	if !execute {
		return nil
	}
	st.setDefaultVars()
	ctx = context.WithValue(ctx, cacheTransactionKey{}, &cacheTransaction{tx: s.tx})
	if st.cs.st.match != nil {
		return st.executeMatch(context.WithValue(ctx, matchTransactionKey{}, s.tx))
	}
	return st.execute(ctx)
}

func scenarioDocument(query, root string) (Document, error) {
	doc, err := ParseDocument(query)
	if err != nil {
		return Document{}, err
	}
	op := graph.Unwrap(doc)
	if op == nil || op.Type != graph.OpMutate || len(op.Directives) != 0 || len(op.Fields) < 2 || op.Name == "IntrospectionQuery" {
		return Document{}, ErrScenario
	}
	f := op.Fields[0]
	if f.Name != root || len(f.Args) != 2 {
		return Document{}, ErrScenario
	}
	for _, dir := range f.Directives {
		if dir.Name != "database" && dir.Name != "schema" {
			return Document{}, ErrScenario
		}
	}
	for _, field := range op.Fields[1:] {
		if field.ParentID != f.ID || len(field.Directives) != 0 || len(field.Args) != 0 || len(field.Children) != 0 {
			return Document{}, ErrScenario
		}
	}
	var filtered, update bool
	for _, a := range f.Args {
		switch a.Name {
		case "where":
			filtered = a.Val.Type == graph.NodeObj && len(a.Val.Children) > 0
		case "update":
			update = a.Val.Type == graph.NodeVar || a.Val.Type == graph.NodeObj && len(a.Val.Children) > 0
			for _, field := range a.Val.Children {
				if len(field.Children) != 0 {
					return Document{}, ErrScenario
				}
			}
		}
	}
	if !filtered || !update {
		return Document{}, ErrScenario
	}
	return doc, nil
}

func (s *scenarioSnapshot) evaluate(plan ScenarioPlan, name string, rows int, base, values []outcomeSet) ScenarioResult {
	r := ScenarioResult{Name: name, Rows: rows, Eligible: true}
	for j, m := range plan.Measures {
		spec := s.measures[j]
		check := spec.reconcile(nil, values[j]).Check
		if check != nil && !check.Met {
			r.Eligible = false
			r.Reason = "constraint"
		}
		r.Metrics = append(r.Metrics, ScenarioMetric{
			MetricID: m.MetricID, Label: m.Label, Unit: m.Unit, Name: m.Name,
			Total: values[j].reading.Total, Delta: outcomeDelta(base[j].reading.Total, values[j].reading.Total),
			Check: check, Prefer: m.Prefer,
		})
	}
	return r
}

func canonicalBindings(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if len(raw) > 65536 || !json.Valid(raw) {
		return nil, ErrScenario
	}
	var values map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&values) != nil || values == nil {
		return nil, ErrScenario
	}
	return json.Marshal(values)
}

func (g *GraphJin) scenariosTx(ctx context.Context, tx *sql.Tx, r RowReview, review scenarioReview, expected string, write func(context.Context) error) (digest string, impact OutcomeReport, err error) {
	plan := review.plan
	maxMeasures := 4
	if review.analysis != nil {
		maxMeasures = MaxAnalysisMeasures
	}
	if tx == nil || len(plan.Measures) == 0 || len(plan.Measures) > maxMeasures || ctx.Value(reportSourceKey{}) != nil || ctx.Value(operationJournalKey{}) != nil {
		return "", impact, ErrScenario
	}
	engine, err := g.getEngine()
	if err != nil {
		return "", impact, err
	}
	db, ok := engine.GetDatabase(r.Source)
	if !ok || !scenarioSource(db) || strings.HasPrefix(strings.ToLower(r.Root), "gj_") {
		return "", impact, ErrScenario
	}
	// A physical table can share its name with a managed root. Never bypass
	// the registered handler by compiling its underlying table directly.
	if h := engine.managedMutationHandlers[r.Source]; h != nil {
		for _, name := range h.ManagedMutationTables() {
			if strings.EqualFold(name, r.Root) {
				return "", impact, ErrScenario
			}
		}
	}
	if h := engine.managedQueryHandlers[r.Source]; h != nil {
		for _, table := range h.ManagedQueryTables() {
			if strings.EqualFold(table.Name, r.Root) {
				return "", impact, ErrScenario
			}
		}
	}
	ctx = WithoutDataCache(withSourceAccessTransaction(ctx, db.db, tx))
	ctx, err = WithDatabaseCallBudget(ctx, 1024)
	if err != nil {
		return "", impact, err
	}
	defer func() {
		if databaseCallDenied(ctx) {
			digest = ""
			err = errors.Join(err, ErrDatabaseCallBudgetExceeded)
		}
	}()
	s := scenarioSnapshot{requireSafe: plan.RequireSafeTable, g: g, engine: engine, db: db, tx: tx, target: r, analysis: review.analysis}
	var options []scenarioCandidate
	var total int
	if review.followUp == nil || review.followUp.recover {
		s.doc, err = scenarioDocument(plan.Mutation, r.Root)
		if err != nil {
			return "", impact, err
		}
		options, total, err = scenarioCandidates(plan, s.doc, r.Keys)
		if err != nil {
			return "", impact, err
		}
	}
	ctx, cancel, err := s.bindMeasures(ctx, plan.Measures)
	defer cancel()
	if err != nil {
		return "", impact, err
	}
	scope, err := mutationReviewScope(ctx, nil)
	if err != nil {
		return "", impact, err
	}
	base, baseHash, err := s.read(ctx)
	if err != nil {
		return "", impact, err
	}
	if p := review.projection; p != nil {
		if err = p.search(ctx, &s, false); err != nil {
			return "", impact, err
		}
	}
	review.evidence.begin(s.measures, base, baseHash)
	report := ScenarioReport{Baseline: s.evaluate(plan, "baseline", 0, base, base), Complete: total == len(options), Total: total, Trials: len(options)}
	if f := review.followUp; f != nil {
		f.observation, f.event, err = f.approved.verifySnapshot(f.selection, report.Baseline, f.at)
		if err != nil {
			return "", impact, err
		}
		// Validate the approved bounds before attempting any trial. If the
		// miss has already cleared, leave the other options unevaluated.
		if !f.recover || f.event.Kind == "hit" {
			report.Trials, report.Complete = 0, false
			*review.report = report
			return "", impact, nil
		}
	}
	evidence := []any{"scenarios-v1", r.Source, r.Namespace, r.Root, r.Keys, r.Count.String(), r.Rows.String(), scope, plan, review.selection, baseHash}
	var selectedHash string
	var keys map[string]map[string]any
	if review.winner != nil {
		keys = make(map[string]map[string]any)
	}
	for _, o := range options {
		if err = ctx.Err(); err != nil {
			return "", impact, err
		}
		candidate := r
		candidate.Variables = o.Variables
		rows, proof, e := g.reviewRows(ctx, tx, candidate)
		if e != nil {
			return "", impact, e
		}
		result := ScenarioResult{Name: o.Name, Members: o.members, Reason: "no_targets"}
		var fingerprint string
		complete := plan.Search == nil || plan.Search.Combine == "" || len(rows) == len(o.members)
		if !complete || len(rows) == 0 {
			if e := s.update(ctx, o.Variables, false); e != nil {
				return "", impact, e
			}
			if review.analysis != nil {
				return "", impact, ErrMatchCount
			}
		}
		if !complete {
			result.Reason = "incomplete_targets"
		} else if len(rows) > 0 {
			if plan.CheckTarget != nil {
				for _, row := range rows {
					if e := plan.CheckTarget(row); e != nil {
						return "", impact, e
					}
				}
			}
			var values []outcomeSet
			trialErr := withMutationSavepoint(ctx, tx, db.dbtype, func(c context.Context, _ *sql.Tx) error {
				if e := s.update(c, o.Variables, true); e != nil {
					return e
				}
				var e error
				if p := review.projection; p != nil {
					if e = p.search(c, &s, true); e != nil {
						return e
					}
				}
				values, fingerprint, e = s.read(c)
				if e != nil {
					return e
				}
				return errTrialRollback
			})
			// An error joined to the sentinel means savepoint cleanup failed.
			if trialErr != errTrialRollback {
				return "", impact, fmt.Errorf("scenario %s: %w", o.Name, trialErr)
			}
			review.evidence.record(o.Name, values, fingerprint)
			result = s.evaluate(plan, o.Name, len(rows), base, values)
			if review.analysis != nil {
				review.analysis.Matched = len(rows)
				review.analysis.reconcile(plan.Measures, s.measures, base, values)
			}
			if keys != nil && result.Eligible && len(rows) == 1 {
				key := make(map[string]any, len(r.Keys))
				for _, k := range r.Keys {
					key[k] = rows[0][k]
				}
				keys[o.Name] = key
			}
			result.Members = o.members
			if o.Name == review.selection && result.Eligible {
				binding, e := canonicalBindings(r.Variables)
				if e != nil || !bytes.Equal(binding, o.Variables) {
					return "", impact, ErrReviewedDataChanged
				}
				selectedHash = fingerprint
				before, after := base[0], values[0]
				before.reading.Label, after.reading.Label = "before", "after"
				impact = s.measures[0].reconcile(&before, after)
			}
		}
		report.Options = append(report.Options, result)
		evidence = append(evidence, proof, fingerprint)
	}
	if _, restored, e := s.read(ctx); e != nil || restored != baseHash {
		return "", impact, errors.Join(ErrReviewedDataChanged, e)
	}
	report.rank(plan)
	if review.evidence != nil {
		// Include the exact target digests even when two options produce
		// identical metric contributions or neither has a matching row.
		raw, e := json.Marshal(evidence)
		if e != nil {
			return "", impact, e
		}
		review.evidence.hashes["$targets"] = receiptHash(raw)
	}
	if review.winner != nil && report.Complete {
		*review.winner = keys[report.Best]
	}
	if f := review.followUp; f != nil && report.Complete && report.Best != "" {
		for _, option := range options {
			if option.Name == report.Best {
				f.variables = option.Variables
				break
			}
		}
	}
	if write != nil {
		if selectedHash == "" || (plan.Search != nil && plan.Search.RequireBest && (report.Best != review.selection || !report.Complete)) {
			if expected != "" {
				return "", impact, ErrReviewedDataChanged
			}
			return "", impact, ErrOutcomeUnmet
		}
		raw, e := json.Marshal(append(evidence, report))
		if e != nil {
			return "", impact, e
		}
		digest = receiptHash(raw)
		if expected != "" && expected != digest {
			return "", impact, ErrReviewedDataChanged
		}
		if e = write(ctx); e != nil {
			return "", impact, e
		}
		_, actual, e := s.read(ctx)
		if e != nil || actual != selectedHash {
			return "", impact, errors.Join(ErrReviewedDataChanged, e)
		}
	}
	if review.report != nil && expected == "" {
		*review.report = report
	}
	return digest, impact, nil
}

// Keep every measure's budget and timeout active through the last trial.
func (s *scenarioSnapshot) bindMeasures(ctx context.Context, measures []ScenarioMeasure) (context.Context, context.CancelFunc, error) {
	db, tx := s.db, s.tx
	var cancels []context.CancelFunc
	cancelAll := func() {
		for _, c := range cancels {
			c()
		}
	}
	seen := map[string]bool{}
	for _, m := range measures {
		if !graph.ValidName(m.Name) || len(m.Name) > 80 || seen[m.Name] || (m.Prefer != "" && m.Prefer != "min" && m.Prefer != "max") {
			return ctx, cancelAll, ErrScenario
		}
		seen[m.Name] = true
		doc, e := ParseDocument(m.Outcome.Query)
		if e != nil || !doc.IsQuery() {
			return ctx, cancelAll, ErrScenario
		}
		st, e := s.state(ctx, doc, m.Outcome.Variables)
		if e != nil {
			return ctx, cancelAll, e
		}
		d, e := st.dataDirectives()
		if e != nil || !d.outcome {
			return ctx, cancelAll, ErrScenario
		}
		var cancel context.CancelFunc
		ctx, cancel, e = d.goalContext(ctx)
		if e != nil {
			return ctx, cancelAll, e
		}
		cancels = append(cancels, cancel)
		if s.historyAt != nil {
			if e = s.bindHistoryInstant(st); e != nil {
				return ctx, cancelAll, e
			}
		}
		spec, e := st.resolveOutcomeOn(ctx, false, d, tx)
		if e != nil {
			return ctx, cancelAll, e
		}
		if spec.source != s.target.Source || len(spec.labels) != 1 || spec.want != nil {
			return ctx, cancelAll, ErrScenario
		}
		if (s.analysis != nil || s.historyAt != nil) && (spec.historical != (s.historyAt != nil) || s.managedObjectiveTable(spec)) {
			return ctx, cancelAll, ErrMetricAnalysis
		}
		table, e := db.schema.Find(spec.schema, spec.table)
		if e != nil || !db.baseRelationIn(ctx, table, tx) {
			return ctx, cancelAll, ErrScenario
		}
		if s.historyAt != nil {
			policy, ok := db.qcodeCompiler.TemporalPolicy(spec.schema, spec.table)
			if !ok {
				return ctx, cancelAll, ErrMetricAnalysis
			}
			for _, key := range []string{policy.From, policy.To} {
				c, colErr := table.GetColumn(key)
				if colErr != nil || !historyColumn(c.Type, s.historyAt) {
					return ctx, cancelAll, ErrMetricAnalysis
				}
				spec.inputs[key] = true
			}
		}
		if db.dbtype == "mysql" || db.dbtype == "mariadb" {
			if e = requireInnoDB(ctx, tx, table); e != nil {
				return ctx, cancelAll, e
			}
		}
		s.measures = append(s.measures, spec)
	}
	return ctx, cancelAll, nil
}

func (s *scenarioSnapshot) safeTable(schema, table string) bool {
	for _, cfg := range s.engine.conf.Tables {
		if cfg.Database == s.db.name && cfg.Name == table && (cfg.Schema == schema || cfg.Schema == "" && schema == s.db.dbinfo.Schema) && !cfg.Generated {
			return cfg.ScenarioSafe
		}
	}
	return false
}
