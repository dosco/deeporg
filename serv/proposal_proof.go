package serv

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/queryshape"
)

// Only server-observed rows from answered questions in this lead turn
// can justify a conditional change. Neither the model's summary nor the
// proposal worker's own lookups and dry run can supply missing evidence.
type proposalRead struct {
	Scope    string
	Fields   []string
	Rows     []string
	Schema   string              `json:",omitempty"`
	GoalRows []map[string]string `json:",omitempty"`
}
type proposalProof struct {
	withinHours float64
	mu          sync.Mutex
	reads       []proposalRead
}

// Parallel questions can finish in a different order after takeover.
// Key the evidence by the lead's stable delegation index, not completion time.
type investigationReads struct {
	mu        sync.Mutex
	questions map[int][]proposalRead
}

func (i *investigationReads) answered(index int, reads []proposalRead) {
	if len(reads) == 0 {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.questions == nil {
		i.questions = make(map[int][]proposalRead)
	}
	i.questions[index] = reads
}
func (i *investigationReads) proofFor(index int) *proposalProof {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := new(proposalProof)
	p.add(i.questions[index]...)
	return p
}

func (i *investigationReads) proof() *proposalProof {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := new(proposalProof)
	for _, index := range slices.Sorted(maps.Keys(i.questions)) {
		p.add(i.questions[index]...)
	}
	return p
}

type proofKey struct{}
type proposalReadsKey struct{}

func proofFrom(ctx context.Context) *proposalProof {
	p, _ := ctx.Value(proofKey{}).(*proposalProof)
	return p
}
func workerReads(ctx context.Context) *proposalProof {
	p, _ := ctx.Value(proposalReadsKey{}).(*proposalProof)
	return p
}
func (p *proposalProof) snapshot() []proposalRead {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.reads)
}
func (p *proposalProof) add(reads ...proposalRead) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range reads {
		if len(p.reads) >= 16 {
			return
		}
		p.reads = append(p.reads, r)
	}
}

func proposalScope(ctx context.Context, database, table, ns string) string {
	owner, _ := artifactUserID(ctx)
	scope := workspaceScope(ctx)
	return documentHash(workAccountID(ctx), owner, runtimeRoleClass(ctx), scope.label, scope.version, database, table, ns)
}

func (p *proposalProof) record(ctx context.Context, s *graphjinService, args map[string]any, out any) {
	query := stringArg(args, "query")
	if query == "" || len(query) > 8192 {
		return
	}
	shape, err := queryshape.Inspect(query)
	if err != nil || shape.Operation != "query" {
		return
	}
	var result struct {
		Data       map[string]json.RawMessage
		Errors     []any
		Truncation any
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &result) != nil || len(result.Errors) != 0 || result.Truncation != nil {
		return
	}
	database := s.gj().DefaultDatabase()
	if len(s.dbs()) > 1 {
		vars, _ := json.Marshal(args["variables"])
		plan, err := s.gj().ExplainQuery(query, vars, s.gj().RequestRole(ctx))
		if err != nil || plan == nil || plan.MultiDatabase || len(plan.Errors) > 0 {
			return
		}
		if plan.Database != "" {
			database = plan.Database
		}
	}
	goalTables := make(map[core.ActionTarget]bool)
	registered, _ := s.gj().Actions(ctx)
	for _, action := range registered {
		if len(action.Targets) == 1 {
			goalTables[action.Targets[0]] = true
		}
	}
	for _, root := range shape.Roots {
		if len(root.Fields) < 2 || len(root.Fields) > 32 {
			continue
		}
		var rows []map[string]any
		if decodeJSONUseNumber(result.Data[root.Key], &rows) != nil {
			var row map[string]any
			if decodeJSONUseNumber(result.Data[root.Key], &row) != nil {
				continue
			}
			rows = []map[string]any{row}
		}
		if len(rows) == 0 || len(rows) > 500 {
			continue
		}
		// A grouped query can return the actual key and state alongside
		// count_id. Compare only the visible source columns, never a computed
		// aggregate or its alias. Aggregate-only reads still prove no target.
		table := root.Name
		if root.Schema != "" {
			table = root.Schema + "." + table
		}
		meta, err := s.gj().GetTableSchemaFor(ctx, database, table)
		if err != nil || meta == nil || meta.Blocked || meta.Database != database || root.Schema != "" && meta.Schema != root.Schema {
			continue
		}
		columns := make(map[string]bool, len(meta.Columns))
		for _, col := range meta.Columns {
			columns[col.Name] = true
		}
		fields := slices.DeleteFunc(root.Fields, func(f queryshape.Field) bool { return !columns[f.Name] })
		if len(fields) < 2 {
			continue
		}
		read := proposalRead{Scope: proposalScope(ctx, database, meta.Name, stringArg(args, "namespace")), Schema: meta.Schema}
		for _, field := range fields {
			read.Fields = append(read.Fields, field.Name)
		}
		for _, row := range rows {
			projected := make(map[string]any, len(fields))
			for _, field := range fields {
				if v, ok := row[field.Key]; ok {
					projected[field.Name] = v
				}
			}
			if len(projected) == len(fields) {
				read.Rows = append(read.Rows, documentHash(projected))
			}
		}
		slices.Sort(read.Rows)
		if goalTables[core.ActionTarget{Source: database, Schema: meta.Schema, Table: meta.Name}] {
			read.GoalRows = goalEvidenceRows(result.Data[root.Key], fields)
		}
		if len(read.Rows) > 0 {
			p.add(read)
		}
	}
}

// Keep only digests in the worker checkpoint. Goal steps may inspect a
// subset of the original projection, so keep a digest per visible field.
func goalEvidenceRows(raw json.RawMessage, fields []queryshape.Field) []map[string]string {
	var exact []map[string]json.RawMessage
	if json.Unmarshal(raw, &exact) != nil {
		var singleton map[string]json.RawMessage
		if json.Unmarshal(raw, &singleton) == nil {
			exact = []map[string]json.RawMessage{singleton}
		}
	}
	rows := make([]map[string]string, 0, len(exact))
	for _, row := range exact {
		values := make(map[string]string, len(fields))
		for _, field := range fields {
			if val := row[field.Key]; len(val) != 0 {
				values[field.Name] = documentHash(val)
			}
		}
		rows = append(rows, values)
	}
	return rows
}

// A measured plan must have the same fresh evidence as a measured mutation.
// Compare the first observed value of each field, before earlier plan steps
// can change it. All values for a target must come from one observed row.
func (s *graphjinService) goalEvidenceCurrent(ctx context.Context, ns string, plan core.GoalPlan, proof *proposalProof) bool {
	reads := proof.snapshot()
	if len(reads) == 0 {
		return false
	}
	type targetEvidence struct {
		scope, schema string
		values        map[string]string
	}
	targets := make(map[string]*targetEvidence)
	for _, step := range plan.Steps {
		t := targets[step.Target]
		if t == nil {
			table := step.Table
			if step.Schema != "" {
				table = step.Schema + "." + table
			}
			meta, err := s.gj().GetTableSchemaFor(ctx, step.Source, table)
			if err != nil || meta == nil || meta.Schema != step.Schema || meta.PrimaryKey == "" {
				return false
			}
			t = &targetEvidence{proposalScope(ctx, step.Source, step.Table, ns), step.Schema,
				map[string]string{meta.PrimaryKey: documentHash(step.ID)}}
			targets[step.Target] = t
		}
		for col, value := range step.Before {
			if _, ok := t.values[col]; !ok {
				t.values[col] = documentHash(value)
			}
		}
	}
	for _, t := range targets {
		supported := slices.ContainsFunc(reads, func(read proposalRead) bool {
			if read.Scope != t.scope || read.Schema != t.schema {
				return false
			}
			return slices.ContainsFunc(read.GoalRows, func(row map[string]string) bool {
				for field, val := range t.values {
					if row[field] != val {
						return false
					}
				}
				return true
			})
		})
		if !supported {
			return false
		}
	}
	return true
}

func (p *proposalProof) supports(t *approvalTargets, row map[string]any) bool {
outer:
	for _, read := range p.reads {
		if read.Scope != t.scope || read.Schema != t.schema || len(read.Fields) <= len(t.keys) {
			continue
		}
		for _, key := range t.keys {
			if !slices.Contains(read.Fields, key) {
				continue outer
			}
		}
		for col := range t.changed {
			if !slices.Contains(read.Fields, col) {
				continue outer
			}
		}
		projected := make(map[string]any, len(read.Fields))
		for _, field := range read.Fields {
			v, ok := row[field]
			if !ok {
				continue outer
			}
			projected[field] = v
		}
		if _, ok := slices.BinarySearch(read.Rows, documentHash(projected)); ok {
			return true
		}
	}
	return false
}
