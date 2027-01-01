package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"weak"

	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// PreparedQuery reuses a read's compiled statement or a validated goal
// document. It is safe for concurrent use. Each run resolves the caller,
// access and variables anew. Goals always plan against fresh data.
type PreparedQuery struct {
	engine     *GraphJin
	doc        Document
	mu         sync.RWMutex
	generation weak.Pointer[graphjinEngine]
	plans      map[string]preparedRead // at most one role per database
}

type preparedRead struct {
	namespace string
	qcc       *qcode.Compiler
	pc        *psql.Compiler
	st        stmt
}

// Prepare compiles a read or validates the visible targets of a goal.
// Preparing @goal never reads target rows or stores a route or fingerprint.
// A role change or schema reload causes a fresh compilation on the next Run.
func (g *GraphJin) Prepare(ctx context.Context, doc Document) (*PreparedQuery, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	r, err := gj.documentRequest(doc, nil, nil)
	if err != nil {
		return nil, err
	}
	if r.operation != qcode.QTQuery || r.name == "IntrospectionQuery" {
		return nil, errors.New("only data queries can be prepared")
	}
	p := &PreparedQuery{engine: g, doc: doc}
	r.prepared = p
	s, err := newGState(ctx, gj, r)
	if err != nil {
		return nil, err
	}
	d, err := s.dataDirectives()
	if err != nil {
		return nil, err
	}
	if d.outcome {
		scoped, cancel, err := d.goalContext(ctx)
		if err != nil {
			return nil, err
		}
		defer cancel()
		if _, err = s.resolveOutcome(scoped, true, d); err != nil {
			return nil, err
		}
		return p, nil
	}
	if d.goal {
		if _, err := s.prepareGoal(ctx, d); err != nil {
			return nil, err
		}
		return p, nil
	}
	if err := s.routeOperation(); err != nil {
		return nil, err
	}
	if s.multiDB {
		if err = s.authorizeParallelRoots(ctx); err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(s.dbGroups)) {
			root := s.cloneForDatabaseRoot(name)
			if _, err = root.planDatabaseRoots(ctx, name, s.dbGroups[name]); err != nil {
				break
			}
		}
	} else {
		err = s.compileAndAuthorize(ctx)
	}
	if errors.Is(err, errUnavailableSourceTable) {
		return nil, errUnavailableSourceTable
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Run executes a prepared read with the current engine and request settings.
func (p *PreparedQuery) Run(ctx context.Context, vars json.RawMessage, rc *RequestConfig) (*Result, error) {
	return p.engine.executeDocument(ctx, p.doc, vars, rc, p)
}

// Only the immutable result of compilation is shared. In particular, never
// cache a gstate, databaseRoots, request configuration, or argument map.
func (s *gstate) preparedRead(db string, qcc *qcode.Compiler, pc *psql.Compiler) (stmt, bool) {
	p := s.r.prepared
	if p == nil {
		return stmt{}, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	v, ok := p.plans[db]
	if !ok || p.generation.Value() != s.gj || v.qcc != qcc || v.pc != pc ||
		v.st.role != s.role || v.namespace != s.r.namespace {
		return stmt{}, false
	}
	return v.st, true
}

func (s *gstate) rememberRead(db string, qcc *qcode.Compiler, pc *psql.Compiler, st stmt) {
	p := s.r.prepared
	if p == nil || st.qc == nil || st.qc.Type != qcode.QTQuery {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.generation.Value() != s.gj {
		p.generation = weak.Make(s.gj)
		p.plans = make(map[string]preparedRead)
	}
	p.plans[db] = preparedRead{namespace: s.r.namespace, qcc: qcc, pc: pc, st: st}
}
