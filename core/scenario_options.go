package core

import (
	"bytes"
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// ScenarioSearch optionally enumerates subsets of distinct primary keys.
// Combine names the list variable in a sole where:{id:{in:$ids}} predicate.
// Each input binds that variable to one key with identical other variables.
// RequireBest also works without Combine, to enforce the explicit ranking.
type ScenarioSearch struct {
	Combine     string `json:"combine,omitempty"`
	MaxPicks    int    `json:"max_picks,omitempty"`
	MaxTrials   int    `json:"max_trials,omitempty"`
	RequireBest bool   `json:"require_best,omitempty"`
}

type scenarioCandidate struct {
	ScenarioOption
	members []string
}

func scenarioCandidates(p ScenarioPlan, doc Document, keys []string) ([]scenarioCandidate, int, error) {
	if len(p.Options) == 0 || len(p.Options) > 16 {
		return nil, 0, ErrScenario
	}
	seen := map[string]bool{"baseline": true}
	var rows []scenarioCandidate
	for _, opt := range p.Options {
		if !graph.ValidName(opt.Name) || len(opt.Name) > 48 || seen[opt.Name] {
			return nil, 0, ErrScenario
		}
		seen[opt.Name] = true
		vars, err := canonicalBindings(opt.Variables)
		if err != nil {
			return nil, 0, err
		}
		opt.Variables = vars
		rows = append(rows, scenarioCandidate{opt, []string{opt.Name}})
	}
	cfg := p.Search
	if cfg == nil || cfg.Combine == "" {
		if cfg != nil && (cfg.MaxPicks != 0 || cfg.MaxTrials != 0) {
			return nil, 0, ErrScenario
		}
		return rows, len(rows), nil
	}
	n := len(rows)
	if cfg.MaxPicks < 1 || cfg.MaxPicks > min(4, n) || cfg.MaxTrials < 1 || cfg.MaxTrials > 32 || len(keys) != 1 ||
		!graph.ValidName(cfg.Combine) || !scenarioFilter(doc, keys[0], cfg.Combine) {
		return nil, 0, ErrScenario
	}

	slices.SortFunc(rows, func(a, b scenarioCandidate) int { return strings.Compare(a.Name, b.Name) })
	ids := make([]json.RawMessage, n)
	unique := map[string]bool{}
	var common []byte
	var bindings map[string]json.RawMessage
	for i, opt := range rows {
		var vars map[string]json.RawMessage
		var list []json.RawMessage
		if json.Unmarshal(opt.Variables, &vars) != nil || json.Unmarshal(vars[cfg.Combine], &list) != nil || len(list) != 1 {
			return nil, 0, ErrScenario
		}
		id := list[0]
		key := string(id)
		if id[0] == '"' {
			if json.Unmarshal(id, &key) != nil || key == "" {
				return nil, 0, ErrScenario
			}
		} else if num, ok := new(big.Int).SetString(key, 10); !ok || num.String() != key {
			return nil, 0, ErrScenario
		}
		if unique[key] {
			return nil, 0, ErrScenario
		}
		unique[key] = true
		ids[i] = id
		delete(vars, cfg.Combine)
		rest, err := json.Marshal(vars)
		if err != nil || i > 0 && !bytes.Equal(rest, common) {
			return nil, 0, ErrScenario
		}
		common, bindings = rest, vars
	}

	// Compute the exact search size independently of the trial cap. Visit
	// smaller subsets first, then lexical order, without materializing the rest.
	total, choose := 0, 1
	var trials []scenarioCandidate
	var names []string
	var values []json.RawMessage
	var visit func(start, left int) error
	visit = func(start, left int) error {
		if left == 0 {
			bindings[cfg.Combine], _ = json.Marshal(values)
			vars, err := json.Marshal(bindings)
			if err != nil || len(vars) > 65536 {
				return ErrScenario
			}
			opt := ScenarioOption{Name: strings.Join(names, "+"), Variables: vars}
			trials = append(trials, scenarioCandidate{opt, slices.Clone(names)})
			return nil
		}
		for i := start; i <= n-left && len(trials) < cfg.MaxTrials; i++ {
			names = append(names, rows[i].Name)
			values = append(values, ids[i])
			if err := visit(i+1, left-1); err != nil {
				return err
			}
			names = names[:len(names)-1]
			values = values[:len(values)-1]
		}
		return nil
	}
	for k := 1; k <= cfg.MaxPicks; k++ {
		choose = choose * (n - k + 1) / k
		total += choose
		if err := visit(0, k); err != nil {
			return nil, 0, err
		}
	}
	return trials, total, nil
}

func scenarioFilter(doc Document, key, variable string) bool {
	op := graph.Unwrap(doc)
	if op == nil || len(op.Fields) == 0 {
		return false
	}
	found := false
	for _, a := range op.Fields[0].Args {
		if a.Name == "where" {
			if len(a.Val.Children) != 1 {
				return false
			}
			col := a.Val.Children[0]
			if col.Name != key || col.Type != graph.NodeObj || len(col.Children) != 1 {
				return false
			}
			v := col.Children[0]
			found = v.Name == "in" && v.Type == graph.NodeVar && v.Val == variable
		} else if usesScenarioKey(a.Val, variable) {
			return false
		}
	}
	return found
}

func usesScenarioKey(v *graph.Node, key string) bool {
	if v.Type == graph.NodeVar && v.Val == key {
		return true
	}
	for _, n := range v.Children {
		if usesScenarioKey(n, key) {
			return true
		}
	}
	return false
}

// Rank feasible results lexicographically. No scale conversion or floating
// point weights. Equal totals favor fewer choices, then a stable name.
func (r *ScenarioReport) rank(p ScenarioPlan) {
	var best *ScenarioResult
	better := func(a, b *ScenarioResult) bool {
		for i, m := range p.Measures {
			if m.Prefer == "" {
				continue
			}
			x, _ := new(big.Int).SetString(a.Metrics[i].Total, 10)
			y, _ := new(big.Int).SetString(b.Metrics[i].Total, 10)
			if cmp := x.Cmp(y); cmp != 0 {
				return (cmp < 0) == (m.Prefer == "min")
			}
		}
		if len(a.Members) != len(b.Members) {
			return len(a.Members) < len(b.Members)
		}
		return a.Name < b.Name
	}
	if r.Baseline.Eligible {
		best = &r.Baseline
	}
	for i := range r.Options {
		opt := &r.Options[i]
		if opt.Eligible && (best == nil || better(opt, best)) {
			best = opt
		}
	}
	if best != nil {
		r.Best = best.Name
	}
}
