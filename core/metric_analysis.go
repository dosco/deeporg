package core

import (
	"context"
	"errors"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

const MaxAnalysisMeasures = 16

var ErrMetricAnalysis = errors.New("analysis requires 1–16 distinct current local outcomes and valid dependencies")
var ErrHistoryWindow = errors.New("history requires two increasing integer instants or whole-second UTC timestamps of the same type as the temporal columns")

// MetricRegistry is a bounded, caller-authorized selection. The host must
// supply dependencies of exactly these metric revisions. Core never opens
// private monitor or decision storage. Registry order is report order.
type MetricRegistry struct {
	Measures     []ScenarioMeasure
	Dependencies []MetricDependency
}

// MetricDependency is a predicate to test at both endpoints. A watch
// predicate may indicate an alert, whereas an objective defines success.
type MetricDependency struct {
	Measure  string `json:"measure"`
	Kind     string `json:"kind"`
	Ref      string `json:"ref"`
	Operator string `json:"operator"`
	Target   string `json:"target"`
}

type DependencyChange struct {
	MetricDependency
	Before bool `json:"before"`
	After  bool `json:"after"`
}

type HistoryWindow struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type MetricAnalysis struct {
	Kind          string             `json:"kind"`
	Window        *HistoryWindow     `json:"window,omitempty"`
	Table         string             `json:"table,omitempty"`
	Schema        string             `json:"schema,omitempty"`
	Matched       int                `json:"matched,omitempty"`
	EditedColumns []string           `json:"edited_columns,omitempty"`
	Metrics       []MetricChange     `json:"metrics"`
	Dependencies  []DependencyChange `json:"dependencies,omitempty"`
}

type MetricChange struct {
	Name     string   `json:"name"`
	MetricID string   `json:"metric_id,omitempty"`
	Label    string   `json:"label,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Inputs   []string `json:"inputs"`
	// Direct lists explicitly edited columns used by this definition.
	// Triggers and policy filters can cause other measured effects.
	Direct      []string            `json:"direct,omitempty"`
	Status      string              `json:"status"`
	BeforeCheck *OutcomeCheck       `json:"before_check,omitempty"`
	Groups      []ContributionGroup `json:"groups,omitempty"`
	// Contributions includes only keys whose membership or value changed.
	Report OutcomeReport `json:"report"`
}

type ContributionGroup struct {
	Kind  string `json:"kind"`
	Rows  int    `json:"rows"`
	Delta string `json:"delta"`
}

func (r MetricRegistry) validate() error {
	if len(r.Measures) == 0 || len(r.Measures) > MaxAnalysisMeasures || len(r.Dependencies) > 128 {
		return ErrMetricAnalysis
	}
	names := map[string]bool{}
	for _, m := range r.Measures {
		if m.Prefer != "" || names[m.Name] || !graph.ValidName(m.Name) {
			return ErrMetricAnalysis
		}
		names[m.Name] = true
	}
	seen := map[MetricDependency]bool{}
	for _, d := range r.Dependencies {
		if !names[d.Measure] || seen[d] || d.Ref == "" || len(d.Ref) > 256 || len(d.Target) > 80 {
			return ErrMetricAnalysis
		}
		seen[d] = true
		switch d.Kind {
		case "watch", "objective", "decision":
		default:
			return ErrMetricAnalysis
		}
		switch d.Operator {
		case "gte", "lte", "eq", "lt", "gt":
		default:
			return ErrMetricAnalysis
		}
		if n, ok := new(big.Int).SetString(d.Target, 10); !ok || n.String() != d.Target {
			return ErrMetricAnalysis
		}
	}
	return nil
}

func (d MetricDependency) matches(total string) bool {
	diff := outcomeDelta(d.Target, total)
	switch d.Operator {
	case "eq":
		return diff == "0"
	case "lt":
		return diff[0] == '-'
	case "lte":
		return diff[0] == '-' || diff == "0"
	case "gt":
		return diff[0] != '-' && diff != "0"
	default:
		return diff[0] != '-'
	}
}

func (a *MetricAnalysis) reconcile(measures []ScenarioMeasure, specs []outcomeSpec, base, current []outcomeSet) {
	slices.Sort(a.EditedColumns)
	for i, m := range measures {
		spec := specs[i]
		before, after := base[i], current[i]
		before.reading.Label, after.reading.Label = "before", "after"
		if a.Window != nil {
			before.reading.Label, after.reading.Label = a.Window.From, a.Window.To
		}
		spec.inputs[spec.key] = true
		c := MetricChange{
			Name: m.Name, MetricID: m.MetricID, Label: m.Label, Unit: m.Unit,
			Inputs: slices.Sorted(maps.Keys(spec.inputs)), Status: "unchanged",
			BeforeCheck: spec.check(before.reading.Total), Report: spec.reconcile(&before, after),
		}
		if a.Table == spec.table && a.Schema == spec.schema {
			for _, col := range a.EditedColumns {
				if spec.inputs[col] {
					c.Direct = append(c.Direct, col)
				}
			}
		}
		c.Report.Contributions = slices.DeleteFunc(c.Report.Contributions, func(v OutcomeContribution) bool { return v.Kind == "unchanged" })
		if len(c.Report.Contributions) > 0 {
			c.Status = "changed"
			if c.Report.Delta == "0" {
				c.Status = "recomposed"
			}
		}
		for _, kind := range []string{"entered", "left", "changed"} {
			g := ContributionGroup{Kind: kind}
			var sum, n big.Int
			for _, v := range c.Report.Contributions {
				if v.Kind != kind {
					continue
				}
				g.Rows++
				n.SetString(v.Delta, 10)
				sum.Add(&sum, &n)
			}
			if g.Rows > 0 {
				g.Delta = sum.String()
				c.Groups = append(c.Groups, g)
			}
		}
		a.Metrics = append(a.Metrics, c)
	}
}

func (a MetricAnalysis) finish(ctx context.Context, g *GraphJin, engine *graphjinEngine, registry MetricRegistry, err error) (MetricAnalysis, error) {
	if err != nil {
		return MetricAnalysis{}, err
	}
	if err = ctx.Err(); err != nil {
		return MetricAnalysis{}, err
	}
	if g.Load() != engine || !SourceAccessStillCurrent(ctx) || len(a.Metrics) != len(registry.Measures) {
		return MetricAnalysis{}, ErrReviewedDataChanged
	}
	for _, d := range registry.Dependencies {
		for _, m := range a.Metrics {
			if m.Name == d.Measure {
				a.Dependencies = append(a.Dependencies, DependencyChange{d, d.matches(m.Report.Baseline.Total), d.matches(m.Report.Current.Total)})
			}
		}
	}
	return a, nil
}

// AnalyzeImpact measures one filtered update, including indirect effects
// on other registered tables on this source. Derive targets from the same
// mutation with gql.ScenarioTargets and bind its variables on targets.
func (g *GraphJin) AnalyzeImpact(ctx context.Context, targets RowReview, mutation string, registry MetricRegistry) (MetricAnalysis, error) {
	if err := registry.validate(); err != nil {
		return MetricAnalysis{}, err
	}
	engine, err := g.getEngine()
	if err != nil {
		return MetricAnalysis{}, err
	}
	a := MetricAnalysis{Kind: "projected", Table: targets.Root}
	plan := ScenarioPlan{
		RequireSafeTable: true, Mutation: mutation, Measures: registry.Measures,
		Options: []ScenarioOption{{Name: "edit", Variables: targets.Variables}},
	}
	_, err = g.runScenarioSnapshot(ctx, targets, scenarioReview{plan: plan, analysis: &a})
	return a.finish(ctx, g, engine, registry, err)
}

func (w HistoryWindow) instants() (*graph.Node, *graph.Node, error) {
	const utc = "2006-01-02T15:04:05Z"
	if a, err := time.Parse(utc, w.From); err == nil && a.Format(utc) == w.From {
		if b, err := time.Parse(utc, w.To); err == nil && b.Format(utc) == w.To && b.After(a) {
			return &graph.Node{Type: graph.NodeStr, Val: w.From}, &graph.Node{Type: graph.NodeStr, Val: w.To}, nil
		}
	}
	a, e := strconv.ParseInt(w.From, 10, 64)
	b, f := strconv.ParseInt(w.To, 10, 64)
	if e != nil || f != nil || a >= b || strconv.FormatInt(a, 10) != w.From || strconv.FormatInt(b, 10) != w.To {
		return nil, nil, ErrHistoryWindow
	}
	return &graph.Node{Type: graph.NodeNum, Val: w.From}, &graph.Node{Type: graph.NodeNum, Val: w.To}, nil
}

func historyColumn(typ string, at *graph.Node) bool {
	t, _, _ := strings.Cut(strings.ToLower(typ), "(")
	switch strings.TrimSuffix(t, " unsigned") {
	case "bigint", "int", "integer", "int2", "int4", "int8", "mediumint", "smallint", "tinyint":
		return at.Type == graph.NodeNum
	case "timestamp", "timestamptz", "timestamp with time zone", "timestamp without time zone", "datetime", "datetime2", "text", "varchar", "character varying":
		return at.Type == graph.NodeStr
	}
	return false
}

// Bind an instant on a private copy. The regular outcome resolver verifies
// temporal column visibility, duplicate as_of, filters and role policy.
func (s *scenarioSnapshot) bindHistoryInstant(st *gstate) error {
	op := *st.r.document
	if len(op.Fields) != 2 || op.Fields[0].ParentID != -1 {
		return ErrMetricAnalysis
	}
	op.Fields = slices.Clone(op.Fields)
	f := &op.Fields[0]
	f.Args = append(slices.Clone(f.Args), graph.Arg{Name: "as_of", Val: s.historyAt})
	st.r.document = &op
	return nil
}

// ExplainMetricHistory evaluates the same definitions and today's permissions
// at two validity instants in one snapshot. Keys identify physical versions.
// This explains the arithmetic, not who or what caused a transition.
func (g *GraphJin) ExplainMetricHistory(ctx context.Context, source, namespace string, registry MetricRegistry, w HistoryWindow) (MetricAnalysis, error) {
	if err := registry.validate(); err != nil {
		return MetricAnalysis{}, err
	}
	from, to, err := w.instants()
	if err != nil {
		return MetricAnalysis{}, err
	}
	engine, err := g.getEngine()
	if err != nil {
		return MetricAnalysis{}, err
	}
	db, ok := engine.GetDatabase(source)
	if !ok || !scenarioSource(db) || ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil {
		return MetricAnalysis{}, ErrMetricAnalysis
	}
	ctx, err = WithDatabaseCallBudget(WithoutDataCache(ctx), 1024)
	if err != nil {
		return MetricAnalysis{}, err
	}
	owned, err := db.beginReviewedTransaction(ctx)
	if err != nil {
		return MetricAnalysis{}, err
	}
	a := MetricAnalysis{Kind: "historical", Window: &w}
	err = owned.runPreview(ctx, func(c context.Context) error {
		c = withSourceAccessTransaction(c, db.db, owned.tx)
		first := scenarioSnapshot{g: g, engine: engine, db: db, tx: owned.tx, target: RowReview{Source: source, Namespace: namespace}, historyAt: from}
		last := first
		last.historyAt = to
		c, cancel, e := first.bindMeasures(c, registry.Measures)
		defer cancel()
		if e != nil {
			return e
		}
		c, stop, e := last.bindMeasures(c, registry.Measures)
		defer stop()
		if e != nil {
			return e
		}
		before, _, e := first.read(c)
		if e != nil {
			return e
		}
		after, _, e := last.read(c)
		if e != nil {
			return e
		}
		a.reconcile(registry.Measures, first.measures, before, after)
		return nil
	})
	if databaseCallDenied(ctx) {
		err = errors.Join(err, ErrDatabaseCallBudgetExceeded)
	}
	return a.finish(ctx, g, engine, registry, err)
}
