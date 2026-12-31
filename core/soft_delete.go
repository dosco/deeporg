package core

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// SoftDeletePolicy uses a non-null Boolean column whose default is false.
// Normal reads hide archived rows. A keyed delete sets the marker and
// restore clears it using the same delete authorization.
type SoftDeletePolicy = qcode.SoftDeletePolicy

func (gj *graphjinEngine) softDeletePolicies(db *dbContext) (map[[2]string]qcode.SoftDeletePolicy, error) {
	var result map[[2]string]qcode.SoftDeletePolicy
	for _, table := range gj.conf.Tables {
		if table.Database != db.name || table.SoftDelete == nil {
			continue
		}
		_, supported := dialect.MatchSQLFor(db.dbtype)
		mongo, cassandra := db.dbtype == "mongodb", db.dbtype == "cassandra"
		if !supported && !mongo && !cassandra || db.dbtype == "redshift" && db.dbinfo.Version == 1 {
			return nil, fmt.Errorf("soft deletion is unavailable for %s", db.dbtype)
		}
		if cassandra && (table.Cassandra == nil || !table.Cassandra.AllowFiltering) {
			return nil, fmt.Errorf("Cassandra soft deletion needs allow_filtering for the active-row predicate on %s", table.Name)
		}
		ti, err := db.schema.Find(table.Schema, table.Name)
		if err != nil {
			return nil, err
		}
		if ti.Type != "" || table.Table != "" || table.Type != "" || table.Revision != nil || len(ti.PrimaryCols) == 0 {
			return nil, fmt.Errorf("soft deletion requires a keyed table with its own lifecycle policy: %s", table.Name)
		}
		p := *table.SoftDelete
		col, exists := ti.ColumnExists(p.Column)
		if !exists || col.PrimaryKey || !mongo && !cassandra && !col.NotNull || col.Array {
			return nil, fmt.Errorf("soft deletion requires a non-null Boolean marker on %s", table.Name)
		}
		switch strings.SplitN(strings.ToLower(col.Type), "(", 2)[0] {
		case "boolean", "bool", "bit", "tinyint", "number", "integer":
		default:
			return nil, fmt.Errorf("soft deletion column %s.%s must store a Boolean", table.Name, p.Column)
		}
		if result == nil {
			result = make(map[[2]string]qcode.SoftDeletePolicy)
		}
		key := [2]string{ti.Schema, ti.Name}
		if _, duplicate := result[key]; duplicate {
			return nil, fmt.Errorf("duplicate soft deletion policy for %s.%s", ti.Schema, ti.Name)
		}
		result[key] = p
	}
	return result, nil
}
