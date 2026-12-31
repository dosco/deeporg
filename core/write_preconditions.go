package core

import (
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// WritePreconditions are existing GraphJin filter expressions evaluated on
// the stored row. They apply in addition to the caller's role and filter.
type WritePreconditions = qcode.WritePreconditions

func (gj *graphjinEngine) writePreconditions(db *dbContext) (map[[2]string]qcode.WritePreconditions, error) {
	var result map[[2]string]qcode.WritePreconditions
	for _, table := range gj.conf.Tables {
		if table.Database != db.name || table.WritePreconditions == nil {
			continue
		}
		ti, err := db.schema.Find(table.Schema, table.Name)
		if err != nil {
			return nil, fmt.Errorf("write preconditions: %w", err)
		}
		if ti.Type != "" || table.Type != "" || table.Table != "" || db.nano != nil {
			return nil, fmt.Errorf("write preconditions require a database table: %s", table.Name)
		}
		p := *table.WritePreconditions
		p.Update, p.Delete = strings.TrimSpace(p.Update), strings.TrimSpace(p.Delete)
		if p.Update == "" && p.Delete == "" {
			return nil, fmt.Errorf("write preconditions for %s need an update or delete filter", table.Name)
		}
		if result == nil {
			result = make(map[[2]string]qcode.WritePreconditions)
		}
		key := [2]string{ti.Schema, ti.Name}
		if _, duplicate := result[key]; duplicate {
			return nil, fmt.Errorf("duplicate write preconditions for %s.%s", ti.Schema, ti.Name)
		}
		result[key] = p
	}
	return result, nil
}
