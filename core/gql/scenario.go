package gql

import (
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

// ScenarioTargets derives the durable count and complete selection from a
// parsed or fluent mutation. Supply the readable review columns, including
// all keys and the fields the decision depends on. Bind the selected option's
// variables before calling PreviewRowsTx.
func ScenarioTargets(doc core.Document, source, namespace string, keys, columns []string) (core.RowReview, error) {
	var r core.RowReview
	target, err := MutationTargets(doc)
	if err != nil || len(keys) == 0 || source == "" || len(columns) > 32 {
		return r, core.ErrScenario
	}
	for _, key := range keys {
		if !slices.Contains(columns, key) {
			return r, core.ErrScenario
		}
	}
	count, _, err := target.Select("count_" + keys[0]).Build()
	if err != nil {
		return r, err
	}
	rows, _, err := target.Select(columns).Limit(500).Build()
	if err != nil {
		return r, err
	}
	return core.RowReview{Root: target.TableName(), Source: source, Namespace: namespace, Keys: slices.Clone(keys), Count: count, Rows: rows}, nil
}
