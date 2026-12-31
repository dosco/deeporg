package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

type databaseJoinPlan struct {
	sel      *qcode.Select
	db       *dbContext
	qc       *qcode.QCode
	sql      string
	md       psql.Metadata
	values   []any
	keySlots []int
	children *databaseJoinTree
}

type databaseJoinTree struct {
	paths   map[string]*databaseJoinTree
	markers map[string]*databaseJoinPlan
}

// Plan against the owning source before running the parent, including when
// the parent is a mutation or this child itself contains cross-source joins.
func (s *gstate) planDatabaseJoins(ctx context.Context, qc *qcode.QCode) (*databaseJoinTree, error) {
	if qc == nil || countDatabaseJoins(qc) == 0 {
		return nil, nil
	}
	tree := &databaseJoinTree{}
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.DatabaseJoin == nil {
			continue
		}
		plan, err := s.planDatabaseJoin(ctx, sel)
		if err != nil {
			return nil, fmt.Errorf("cross-source relationship %q: %w", sel.FieldName, err)
		}
		path := auditPath(qc, sel, nil)
		parent := tree
		for _, name := range path[:len(path)-1] {
			if parent.paths == nil {
				parent.paths = make(map[string]*databaseJoinTree)
			}
			if parent.paths[name] == nil {
				parent.paths[name] = &databaseJoinTree{}
			}
			parent = parent.paths[name]
		}
		if parent.markers == nil {
			parent.markers = make(map[string]*databaseJoinPlan)
		}
		parent.markers[sel.DatabaseJoin.Marker] = plan
	}
	return tree, nil
}

func (s *gstate) planDatabaseJoin(ctx context.Context, sel *qcode.Select) (*databaseJoinPlan, error) {
	db, ok := s.gj.GetDatabase(sel.Database)
	if !ok || db.qcodeCompiler == nil || (db.nano == nil && db.psqlCompiler == nil) {
		return nil, fmt.Errorf("source %q has no initialized schema", sel.Database)
	}
	qc, err := db.qcodeCompiler.CompileOperation(sel.DatabaseJoin.Operation, s.vmap, s.role, s.r.namespace)
	if err != nil {
		return nil, err
	}
	if err := s.gj.checkRequestSources(ctx, db.name, qc); err != nil {
		return nil, err
	}
	for _, child := range qc.Selects {
		if child.PartitionFilterRequired != "" {
			return nil, fmt.Errorf("%s", child.PartitionFilterRequired)
		}
	}
	plan := &databaseJoinPlan{sel: sel, db: db, qc: qc}
	if db.nano == nil {
		var sqlBuf bytes.Buffer
		if plan.md, err = db.psqlCompiler.Compile(&sqlBuf, qc); err != nil {
			return nil, err
		}
		plan.sql = sqlBuf.String()
	}
	plan.children, err = s.planDatabaseJoins(ctx, qc)
	return plan, err
}

// Only the foreign key depends on the parent row. Resolve other arguments
// once, before a parent mutation can commit. Prepared queries bind on Run.
func (t *databaseJoinTree) bind(ctx context.Context, s *gstate) error {
	if t == nil {
		return nil
	}
	for _, sub := range t.paths {
		if err := sub.bind(ctx, s); err != nil {
			return err
		}
	}
	for _, plan := range t.markers {
		if plan.db.nano == nil {
			bindCtx := context.WithValue(ctx, mutationBindingsKey{}, map[string]any{qcode.DatabaseJoinBinding: nil})
			args, err := s.gj.argList(bindCtx, plan.md, s.vmap, s.r.requestconfig, false, plan.db.psqlCompiler)
			if err != nil {
				return fmt.Errorf("cross-source relationship %q: %w", plan.sel.FieldName, err)
			}
			plan.values = args.values
			for i, param := range plan.md.Params() {
				if param.Name == qcode.DatabaseJoinBinding {
					plan.keySlots = append(plan.keySlots, i)
				}
			}
		}
		if err := plan.children.bind(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

type databaseJoinEdit struct {
	start, end int
	plan       *databaseJoinPlan
	key        json.RawMessage
	result     int
}

// Read only GraphQL selection paths. A JSON-valued column can itself contain
// a key that happens to look like a join marker.
func (t *databaseJoinTree) edits(dec *json.Decoder, data []byte, edits *[]databaseJoinEdit) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('['):
		for dec.More() {
			if err := t.edits(dec, data, edits); err != nil {
				return err
			}
		}
	case json.Delim('{'):
		var value json.RawMessage
		for dec.More() {
			start := int(dec.InputOffset())
			field, err := dec.Token()
			if err != nil {
				return err
			}
			name := field.(string)
			if child := t.paths[name]; child != nil {
				if err := child.edits(dec, data, edits); err != nil {
					return err
				}
			} else if plan := t.markers[name]; plan != nil {
				var key json.RawMessage
				if err := dec.Decode(&key); err != nil {
					return err
				}
				start += bytes.IndexByte(data[start:], '"')
				*edits = append(*edits, databaseJoinEdit{start: start, end: int(dec.InputOffset()), plan: plan, key: key})
			} else if err := dec.Decode(&value); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = dec.Token()
	return err
}

type databaseJoinLookup struct {
	plan *databaseJoinPlan
	key  string
}

type databaseJoinValue struct {
	done chan struct{}
	data []byte
	err  error
}

func (s *gstate) execDatabaseJoins(ctx context.Context) error {
	if s.databaseJoins == nil || len(s.data) == 0 {
		return nil
	}
	var edits []databaseJoinEdit
	if err := s.databaseJoins.edits(json.NewDecoder(bytes.NewReader(s.data)), s.data, &edits); err != nil {
		return fmt.Errorf("read cross-source join keys: %w", err)
	}
	if len(edits) == 0 {
		return nil
	}
	if s.joinMemo == nil {
		s.joinMemo = &sync.Map{}
	}

	unique := make(map[databaseJoinLookup]int, len(edits))
	var lookups []databaseJoinLookup
	for i := range edits {
		edit := &edits[i]
		lookup := databaseJoinLookup{edit.plan, string(edit.key)}
		index, ok := unique[lookup]
		if !ok {
			index = len(lookups)
			unique[lookup] = index
			lookups = append(lookups, lookup)
		}
		edit.result = index
	}

	type lookupResult struct {
		data  []byte
		err   error
		audit ExecutionAudit
	}
	results := make([]lookupResult, len(lookups))
	audits := s.audit.joins(s.qcode())
	var wg sync.WaitGroup
	for i, lookup := range lookups {
		wg.Go(func() {
			var nested *ExecutionAudit
			if s.audit != nil {
				nested = &results[i].audit
			}
			results[i].data, results[i].err = s.lookupDatabaseJoin(ctx, lookup, audits.slot(lookup.plan.sel), nested)
		})
	}
	wg.Wait()
	audits.merge(s.audit)
	if s.audit != nil {
		for i := range results {
			s.audit.Fragments = append(s.audit.Fragments, results[i].audit.Fragments...)
			s.audit.Partial = s.audit.Partial || results[i].audit.Partial
		}
	}
	for i := range results {
		if results[i].err != nil {
			return results[i].err
		}
	}

	var out bytes.Buffer
	offset := 0
	for _, edit := range edits {
		out.Write(s.data[offset:edit.start])
		out.WriteString(strconv.Quote(edit.plan.sel.FieldName))
		out.WriteByte(':')
		out.Write(results[edit.result].data)
		offset = edit.end
	}
	out.Write(s.data[offset:])
	s.data = out.Bytes()
	return nil
}

func (s *gstate) lookupDatabaseJoin(ctx context.Context, lookup databaseJoinLookup, audit *auditJoin, nested *ExecutionAudit) ([]byte, error) {
	plan := lookup.plan
	if lookup.key == "null" {
		return []byte("null"), nil
	}
	entry := &databaseJoinValue{done: make(chan struct{})}
	if previous, loaded := s.joinMemo.LoadOrStore(lookup, entry); loaded {
		entry = previous.(*databaseJoinValue)
		select {
		case <-entry.done:
			return entry.data, entry.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer close(entry.done)

	ctx, span := s.gj.spanStart(ctx, "Execute Database Join")
	defer span.End()
	span.SetAttributesString(StringAttr{"join.database", plan.db.name}, StringAttr{"join.table", plan.sel.Table})
	raw, err := s.readDatabaseJoin(ctx, lookup, audit)
	if err == nil && (plan.children != nil || plan.qc.Remotes != 0) {
		child := gstate{
			gj: s.gj, r: s.r, role: s.role, database: plan.db.name, vmap: s.vmap,
			trustedReservedRole: s.trustedReservedRole, audit: nested, skipCache: s.skipCache,
			databaseJoins: plan.children, joinMemo: s.joinMemo,
		}
		raw, err = child.resolveDatabaseRootJoins(ctx, plan.qc, raw)
		s.fragmentHits.Add(child.fragmentHits.Load())
		s.fragmentMisses.Add(child.fragmentMisses.Load())
		if nested != nil {
			parentPath := auditPath(s.qcode(), plan.sel, nil)
			for i := range nested.Fragments {
				for j := range nested.Fragments[i].Uses {
					use := &nested.Fragments[i].Uses[j]
					if len(use.Path) != 0 {
						use.Path = append(append([]string(nil), parentPath...), use.Path[1:]...)
					}
				}
			}
		}
	}
	if err != nil {
		entry.err = fmt.Errorf("database join %s.%s: %w", plan.db.name, plan.sel.Table, err)
		span.Error(entry.err)
		return nil, entry.err
	}
	if len(raw) != 0 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			entry.err = fmt.Errorf("decode join response for %s.%s: %w", plan.db.name, plan.sel.Table, err)
			return nil, entry.err
		}
		entry.data = fields[plan.sel.FieldName]
	}
	if len(entry.data) == 0 {
		entry.data = []byte("null")
	}
	return entry.data, nil
}

func (s *gstate) readDatabaseJoin(ctx context.Context, lookup databaseJoinLookup, audit *auditJoin) ([]byte, error) {
	plan := lookup.plan
	db := plan.db
	key := json.RawMessage(lookup.key)
	if db.nano != nil {
		child := gstate{gj: s.gj, r: s.r, role: s.role, vmap: cloneRawMessageMap(s.vmap)}
		if child.vmap == nil {
			child.vmap = make(map[string]json.RawMessage)
		}
		child.vmap[qcode.DatabaseJoinBinding] = key
		data, err := child.renderNanoDBQuery(ctx, db, plan.qc)
		audit.database(s.qcode(), plan.qc, plan.sel, db, false, err)
		return data, err
	}

	values := slices.Clone(plan.values)
	boundKey := convertBoolIfNeeded(db.psqlCompiler, parseVarVal(key))
	for _, i := range plan.keySlots {
		values[i] = boundKey
	}
	query, queryArgs, err := prepareQueryArgsForDB(db.dbtype, plan.sql, values)
	if err != nil {
		return nil, err
	}
	produce := func(c context.Context) ([]byte, error) {
		child := gstate{gj: s.gj, database: db.name}
		conn, err := child.openSQLConnection(c)
		if err != nil {
			return nil, err
		}
		defer conn.Close() //nolint:errcheck
		data, err := scanJSONRow(c, db.dbtype, conn, nil, query, queryArgs)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return data, err
	}
	cacheKey := s.dbFragmentKey(ctx, fragmentKindDBJoin, db.name, query, queryArgs, plan.qc)
	if cached, ok := s.fragmentCacheGet(ctx, cacheKey, func() ([]byte, []RowRef, CacheEntryOptions, error) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), swrRefreshTimeout)
		defer cancel()
		data, err := produce(c)
		if err != nil || len(data) == 0 {
			return nil, nil, CacheEntryOptions{}, err
		}
		cachedData, refs, err := s.processDBFragmentForCache(db.name, plan.qc, data)
		return cachedData, refs, CacheEntryOptions{}, err
	}); ok {
		audit.database(s.qcode(), plan.qc, plan.sel, db, true, nil)
		return cached, nil
	}

	fillCtx := s.beginFragmentFill(ctx, cacheKey)
	start := time.Now()
	data, err := produce(ctx)
	audit.database(s.qcode(), plan.qc, plan.sel, db, false, err)
	if err != nil || len(data) == 0 {
		return data, err
	}
	if cachedData, refs, err := s.processDBFragmentForCache(db.name, plan.qc, data); err == nil {
		s.fragmentCacheSet(fillCtx, cacheKey, cachedData, refs, start, CacheEntryOptions{})
	}
	return data, nil
}
