package core

import (
	"fmt"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// TemporalPolicy enables validity-range reads on a table that stores
// versions in [From, To) intervals. A NULL To means open ended.
type TemporalPolicy = qcode.TemporalPolicy

func (g *graphjinEngine) temporalPolicies(db *dbContext) (map[[2]string]qcode.TemporalPolicy, error) {
	policies := make(map[[2]string]qcode.TemporalPolicy)
	for _, table := range g.conf.Tables {
		if table.Database != db.name || table.Temporal == nil {
			continue
		}
		ti, err := db.schema.Find(table.Schema, table.Name)
		policy := *table.Temporal
		if err != nil || ti.Type != "" || policy.From == policy.To || db.nano != nil {
			return nil, fmt.Errorf("invalid temporal table %s.%s", db.name, table.Name)
		}
		from, err := ti.GetColumn(policy.From)
		if err != nil {
			return nil, err
		}
		to, err := ti.GetColumn(policy.To)
		if err != nil {
			return nil, err
		}
		if from.Type != to.Type || from.Array || to.Array || from.Blocked || to.Blocked {
			return nil, fmt.Errorf("temporal columns on %s must be usable scalars of the same type", table.Name)
		}
		key := [2]string{ti.Schema, ti.Name}
		if _, ok := policies[key]; ok {
			return nil, fmt.Errorf("duplicate temporal policy for %s", table.Name)
		}
		policies[key] = policy
	}
	return policies, nil
}
