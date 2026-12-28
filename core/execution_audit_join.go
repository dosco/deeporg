package core

import (
	"sync"
	"sync/atomic"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// Cross-source joins execute once per parent key. Describe each selector
// once, then count outcomes without locking the run or retaining parent IDs.
type auditJoin struct {
	once                   sync.Once
	fragment               AuditFragment
	partial                bool
	direct, cached, failed atomic.Int64
}

type auditJoins []auditJoin

func (a *ExecutionAudit) joins(qc *qcode.QCode) auditJoins {
	if a == nil {
		return nil
	}
	return make(auditJoins, len(qc.Selects))
}

func (joins auditJoins) slot(sel *qcode.Select) *auditJoin {
	if joins == nil {
		return nil
	}
	return &joins[sel.ID]
}

func (j *auditJoin) count(cached bool, err error) {
	if cached {
		j.cached.Add(1)
		return
	}
	j.direct.Add(1)
	if err != nil {
		j.failed.Add(1)
	}
}

func (j *auditJoin) database(parent, child *qcode.QCode, sel *qcode.Select, db *dbContext, cached bool, err error) {
	if j == nil {
		return
	}
	j.once.Do(func() {
		kind := "database"
		if db.nano != nil {
			kind = "nanodb"
		}
		j.fragment, j.partial = describePlan(db.name, kind, child, auditPath(parent, sel, nil))
	})
	j.count(cached, err)
}

func (j *auditJoin) remote(s *gstate, sel *qcode.Select, key string, cached bool, err error) {
	if j == nil {
		return
	}
	j.once.Do(func() {
		source, write := s.gj.remoteRequestSource(key)
		if source == "" {
			j.partial = true
			return
		}
		mode := "read"
		if write {
			mode = "write"
		}
		j.fragment, j.partial = remoteAuditFragment(s.qcode(), sel, source, mode)
		j.fragment.Mount = s.getTargetDBCtx().name
	})
	j.count(cached, err)
}

func remoteAuditFragment(qc *qcode.QCode, sel *qcode.Select, source, mode string) (AuditFragment, bool) {
	p := auditPlan{AuditFragment: AuditFragment{Source: source, Kind: "remote"}}
	p.Uses = []AuditTable{{Table: sel.Ti.Name, Schema: sel.Ti.Schema, Path: auditPath(qc, sel, nil), Mode: mode}}
	for i := range sel.Fields {
		f := &sel.Fields[i]
		if f.SkipRender == qcode.SkipTypeNone {
			// The synthetic table can be mounted on an unrelated database.
			p.columnName(0, f.Col.Name, "", f.FieldName, "")
		}
	}
	// Remote filters and ordering are applied by the bridge. Their
	// column metadata belongs to the mount, so take just the names.
	_ = walkSourceExpression(sel.Where.Exp, func(*sdata.DBRel) error { return nil }, func(e *qcode.Exp) {
		if name := e.Left.Col.Name; name != "" {
			p.columnName(0, name, "filter", "", "")
		}
		if name := e.Right.Col.Name; name != "" {
			p.columnName(0, name, "filter", "", "")
		}
	})
	for i := range sel.OrderBy {
		p.columnName(0, sel.OrderBy[i].Col.Name, "order", "", "")
	}
	return p.AuditFragment, p.partial
}

// Called after all the workers have joined, in selector order.
func (joins auditJoins) merge(a *ExecutionAudit) {
	for i := range joins {
		j := &joins[i]
		if j.partial {
			a.Partial = true
		}
		if j.fragment.Source == "" {
			continue
		}
		f := j.fragment
		f.Direct = int(j.direct.Load())
		f.Cached = int(j.cached.Load())
		f.Failed = int(j.failed.Load())
		a.Fragments = append(a.Fragments, f)
	}
}
