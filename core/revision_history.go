package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/psql"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

var ErrRevisionHistoryUnavailable = errors.New("revision history is unavailable for the selected row")

// RowRevision contains the visible selected fields from an audited revision.
// After is the row at Revision. Before is available for audited edits and
// undo operations. The starting revision can have only an After snapshot.
type RowRevision struct {
	Revision string          `json:"revision"`
	Previous string          `json:"previous,omitempty"`
	Before   json.RawMessage `json:"before,omitempty"`
	After    json.RawMessage `json:"after"`
}

// ReadRowRevision reads one recorded revision for a currently visible row.
// Select the row by primary key in an ordinary, flat GraphQL query. Only
// selected fields that the revision policy records appear in the snapshots.
func (g *GraphJin) ReadRowRevision(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig, revision string) (RowRevision, error) {
	if strings.TrimSpace(revision) == "" {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	s, root, err := g.prepareRevisionSelection(ctx, query, vars, rc)
	if err != nil {
		return RowRevision{}, err
	}
	return s.readRowRevision(ctx, root, revision)
}

func (s *gstate) readRowRevision(ctx context.Context, root qcode.Select, revision string) (RowRevision, error) {
	rc := s.r.requestconfig
	db := s.getTargetDBCtx()
	if s.tx() != nil {
		return RowRevision{}, errors.New("revision history reads own their transaction")
	}
	policy, ok := db.qcodeCompiler.RevisionPolicy(root.Ti.Schema, root.Ti.Name)
	if !ok || len(policy.HistoryColumns) == 0 {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	// The caller's compiled projection has already checked each column.
	var columns []sdata.DBColumn
	var aliases []string
	for _, f := range root.Fields {
		if f.Type == qcode.FieldTypeCol && f.SkipRender == qcode.SkipTypeNone && f.FieldFilter.Exp == nil &&
			slices.Contains(policy.HistoryColumns, f.Col.Name) {
			columns = append(columns, f.Col)
			aliases = append(aliases, f.FieldName)
		}
	}
	if len(columns) == 0 {
		return RowRevision{}, errors.New("select at least one recorded history column")
	}
	scope, err := revisionAccountScope(ctx)
	if err != nil {
		return RowRevision{}, err
	}
	if wideRevisionDB(db.dbtype) {
		return s.readEmbeddedRowRevision(ctx, root, policy.Shape, scope, revision, columns, aliases)
	}
	if db.dbtype == "mongodb" {
		return s.readMongoRowRevision(ctx, root, policy.Shape, scope, revision, columns, aliases)
	}
	key, err := db.qcodeCompiler.CompileRowKey(root, s.r.document.Fields[0].Args[0])
	if err != nil {
		return RowRevision{}, err
	}
	var binding any
	unscoped := 1
	if scope != "" {
		binding, unscoped = scope, 0
	}
	ctx = context.WithValue(WithoutDataCache(ctx), mutationBindingsKey{}, map[string]any{
		"@history_revision": revision, "@history_shape": policy.Shape,
		"@history_scope": binding, "@history_unscoped": unscoped,
	})
	stmt, err := db.psqlCompiler.CompileRevisionRead(root.Ti, key, columns)
	if err != nil {
		return RowRevision{}, err
	}
	querySQL, args, err := s.bindMutationStatement(ctx, stmt)
	if err != nil {
		return RowRevision{}, err
	}
	switch db.dbtype {
	case "snowflake", "bigquery", "redshift":
		if db.dbtype == "redshift" && db.dbinfo.Version == 1 {
			return RowRevision{}, ErrRevisionHistoryUnavailable
		}
		return s.readWarehouseRevision(ctx, root, querySQL, args, revision, aliases, columns)
	case "sqlite", "postgres", "mysql", "mariadb", "mssql", "oracle":
	default:
		return RowRevision{}, fmt.Errorf("%w: %s history reads", ErrRevisionHistoryUnavailable, db.dbtype)
	}
	// The visibility check and audit lookup need a single committed
	// snapshot. InnoDB SERIALIZABLE can take shared range locks on
	// history and deadlock with writers appending unrelated revisions.
	// Keep the stronger review transaction for confirmations that write.
	var tx *sql.Tx
	if db.dbtype == "mysql" || db.dbtype == "mariadb" {
		tx, err = db.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	} else {
		tx, err = db.beginReviewedTransaction(ctx)
	}
	if err != nil {
		return RowRevision{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	config := cloneRequestConfig(rc)
	if config == nil {
		config = &RequestConfig{}
	}
	config.Tx, s.r.requestconfig = tx, config
	if err := s.execute(ctx); err != nil {
		return RowRevision{}, err
	}
	if !pointRowPresent(s.data, root.FieldName) {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	records, err := tx.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return RowRevision{}, err
	}
	record, err := scanRowRevision(records, revision, aliases, columns)
	if err != nil {
		return RowRevision{}, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return RowRevision{}, errUnavailableSourceTable
	}
	if err := tx.Commit(); err != nil {
		return RowRevision{}, err
	}
	return record, nil
}

func (s *gstate) readWarehouseRevision(ctx context.Context, root qcode.Select, history string, historyArgs []any, revision string, aliases []string, columns []sdata.DBColumn) (RowRevision, error) {
	if root.PartitionFilterRequired != "" {
		return RowRevision{}, errors.New(root.PartitionFilterRequired)
	}
	visible, args, err := s.bindMutationStatement(ctx, psql.MutationStatement{SQL: s.cs.st.sql, Metadata: s.cs.st.md})
	if err != nil {
		return RowRevision{}, err
	}
	db := s.getTargetDBCtx()
	// Positional warehouse binds follow SQL order. Both the authorized
	// point read and the history lookup use the same statement snapshot.
	query := "SELECT (" + strings.TrimSuffix(strings.TrimSpace(visible), ";") + ") AS gj_visible, gj_history.* FROM (" + history + ") gj_history"
	rows, err := db.db.QueryContext(ctx, query, append(args, historyArgs...)...)
	if err != nil {
		return RowRevision{}, err
	}
	revisionRow, err := scanRevisionRows(rows, revision, aliases, columns, root.FieldName)
	if err != nil {
		return RowRevision{}, err
	}
	if !SourceAccessStillCurrent(ctx) {
		return RowRevision{}, errUnavailableSourceTable
	}
	return revisionRow, nil
}

// Read the private history column in the same projection and from the same
// row as the authorized selection. Only the requested snapshot fields can
// leave this method; the original query cannot address the private column.
func (s *gstate) readEmbeddedRowRevision(ctx context.Context, root qcode.Select, shape, scope, revision string, columns []sdata.DBColumn, aliases []string) (RowRevision, error) {
	if root.SkipRender != qcode.SkipTypeNone {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	// The application schema intentionally omits this validated private
	// column from discovery.
	history := sdata.DBColumn{Name: rowHistoryColumn, Table: root.Ti.Name, Schema: root.Ti.Schema, Type: "text"}
	db := s.getTargetDBCtx()
	qc := *s.qcode()
	qc.Selects = slices.Clone(qc.Selects)
	sel := &qc.Selects[qc.Roots[0]]
	sel.Fields = []qcode.Field{{Type: qcode.FieldTypeCol, Col: history, FieldName: rowHistoryColumn}}
	sel.Singular, sel.Paging.Limit, sel.Paging.NoLimit = false, 2, false
	md, query, err := db.psqlCompiler.CompileEx(&qc)
	if err != nil {
		return RowRevision{}, err
	}
	s.cs.st.sql, s.cs.st.md, s.cs.st.qc = string(query), md, &qc
	if err := s.execute(WithoutDataCache(ctx)); err != nil {
		return RowRevision{}, err
	}
	var rows map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(s.data, &rows); err != nil {
		return RowRevision{}, err
	}
	if len(rows[root.FieldName]) != 1 || !SourceAccessStillCurrent(ctx) {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	var body string
	if err := json.Unmarshal(rows[root.FieldName][0][rowHistoryColumn], &body); err != nil || body == "" {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	return projectEmbeddedRevision([]byte(body), shape, scope, revision, columns, aliases)
}

func projectEmbeddedRevision(body []byte, shape, scope, revision string, columns []sdata.DBColumn, aliases []string) (RowRevision, error) {
	var entries map[string]rowRevisionEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return RowRevision{}, fmt.Errorf("invalid revision history: %w", err)
	}
	project := func(data map[string]json.RawMessage) (json.RawMessage, error) {
		visible := make(map[string]json.RawMessage, len(columns))
		for i, col := range columns {
			if value, ok := data[col.Name]; ok {
				visible[aliases[i]] = value
			}
		}
		return json.Marshal(visible)
	}
	if entry, ok := entries[revision]; ok && entry.Shape == shape && entry.Scope == scope {
		before, err := project(entry.Before)
		if err != nil {
			return RowRevision{}, err
		}
		after, err := project(entry.After)
		return RowRevision{Revision: revision, Previous: entry.Previous, Before: before, After: after}, err
	}
	var before json.RawMessage
	for _, entry := range entries {
		if entry.Previous != revision || entry.Shape != shape || entry.Scope != scope {
			continue
		}
		if before != nil {
			return RowRevision{}, ErrRevisionHistoryUnavailable
		}
		var err error
		before, err = project(entry.Before)
		if err != nil {
			return RowRevision{}, err
		}
	}
	if before == nil {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	return RowRevision{Revision: revision, After: before}, nil
}

func (s *gstate) readMongoRowRevision(ctx context.Context, root qcode.Select, shape, scope, revision string, columns []sdata.DBColumn, aliases []string) (RowRevision, error) {
	if root.SkipRender != qcode.SkipTypeNone {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	db := s.getTargetDBCtx()
	qc := *s.qcode()
	qc.Selects = slices.Clone(qc.Selects)
	sel := &qc.Selects[qc.Roots[0]]
	history := sdata.DBColumn{Name: rowHistoryColumn, Table: root.Ti.Name, Schema: root.Ti.Schema, Type: "json"}
	sel.Fields = []qcode.Field{
		{Type: qcode.FieldTypeCol, Col: root.Ti.PrimaryCol, FieldName: root.Ti.PrimaryCol.Name},
		{Type: qcode.FieldTypeCol, Col: history, FieldName: rowHistoryColumn},
	}
	sel.Singular, sel.Paging.Limit, sel.Paging.NoLimit = false, 2, false
	md, compiled, err := db.psqlCompiler.CompileEx(&qc)
	if err != nil {
		return RowRevision{}, err
	}
	ctx = WithoutDataCache(ctx)
	query, args, err := s.bindMutationStatement(ctx, psql.MutationStatement{SQL: string(compiled), Metadata: md})
	if err != nil {
		return RowRevision{}, err
	}
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return RowRevision{}, err
	}
	defer conn.Close()
	var historyJSON []byte
	err = conn.Raw(func(raw any) error {
		reader, ok := raw.(interface {
			ReadDocumentRevision(context.Context, string, []any, string, string, string) ([]byte, error)
		})
		if !ok {
			return ErrRevisionHistoryUnavailable
		}
		var err error
		historyJSON, err = reader.ReadDocumentRevision(ctx, query, args, shape, scope, revision)
		return err
	})
	if err != nil {
		return RowRevision{}, err
	}
	if len(historyJSON) == 0 || !SourceAccessStillCurrent(ctx) {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	return projectEmbeddedRevision(historyJSON, shape, scope, revision, columns, aliases)
}

func (g *GraphJin) prepareRevisionSelection(ctx context.Context, query string, vars json.RawMessage, rc *RequestConfig) (*gstate, qcode.Select, error) {
	engine, err := g.getEngine()
	if err != nil {
		return nil, qcode.Select{}, err
	}
	doc, err := ParseDocument(query)
	if err != nil || !doc.IsQuery() {
		return nil, qcode.Select{}, errors.New("revision history needs a query by primary key")
	}
	req, err := engine.documentRequest(doc, vars, rc)
	if err != nil {
		return nil, qcode.Select{}, err
	}
	return engine.revisionSelection(ctx, req)
}

func (engine *graphjinEngine) revisionSelection(ctx context.Context, req GraphqlReq) (*gstate, qcode.Select, error) {
	op := req.document
	if len(op.Fields) == 0 || op.Fields[0].ParentID != -1 || len(op.Fields[0].Args) != 1 || op.Fields[0].Args[0].Name != "id" {
		return nil, qcode.Select{}, errors.New("revision history needs a query by primary key")
	}
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return nil, qcode.Select{}, err
	}
	if err := s.compileAndAuthorize(ctx); err != nil {
		return nil, qcode.Select{}, err
	}
	qc := s.qcode()
	if qc == nil || len(qc.Selects) != 1 || len(qc.Roots) != 1 || qc.Remotes != 0 {
		return nil, qcode.Select{}, errors.New("revision history needs a single flat table root")
	}
	root := qc.Selects[qc.Roots[0]]
	if !root.Singular || root.GlobalAgg || root.GroupCols || root.Ti.Type != "" ||
		s.getTargetDBCtx().dbtype != "mongodb" && len(root.Ti.PrimaryCols) > 1 && op.Fields[0].Args[0].Val.Type != graph.NodeObj {
		return nil, qcode.Select{}, errors.New("revision history requires the complete primary key")
	}
	s.setDefaultVars()
	return &s, root, nil
}

func pointRowPresent(data []byte, name string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return false
	}
	row := bytes.TrimSpace(fields[name])
	return len(row) > 0 && row[0] == '{'
}

func scanRowRevision(rows *sql.Rows, revision string, keys []string, columns []sdata.DBColumn) (RowRevision, error) {
	return scanRevisionRows(rows, revision, keys, columns, "")
}

func scanRevisionRows(rows *sql.Rows, revision string, keys []string, columns []sdata.DBColumn, visibleRoot string) (RowRevision, error) {
	defer rows.Close()
	var nextBefore json.RawMessage
	result := RowRevision{Revision: revision}
	for rows.Next() {
		var change, phase string
		var previous sql.NullString
		values := make([]any, len(keys))
		var visible []byte
		var targets []any
		if visibleRoot != "" {
			targets = append(targets, &visible)
		}
		targets = append(targets, &change, &previous, &phase)
		for i := range values {
			targets = append(targets, &values[i])
		}
		if err := rows.Scan(targets...); err != nil {
			return RowRevision{}, err
		}
		if visibleRoot != "" && !pointRowPresent(visible, visibleRoot) {
			return RowRevision{}, ErrRevisionHistoryUnavailable
		}
		row := make(map[string]any, len(keys))
		for i, key := range keys {
			value := values[i]
			if raw, ok := value.([]byte); ok {
				value = string(raw)
			}
			if raw, ok := value.(string); ok && json.Valid([]byte(raw)) {
				typ := strings.ToLower(columns[i].Type)
				if columns[i].Array || typ == "json" || typ == "jsonb" || typ == "variant" || typ == "object" {
					value = json.RawMessage(raw)
				}
			}
			row[key] = value
		}
		data, err := json.Marshal(row)
		if err != nil {
			return RowRevision{}, err
		}
		switch {
		case change == revision && phase == "after":
			result.After, result.Previous = data, previous.String
		case change == revision && phase == "before":
			result.Before = data
		case previous.Valid && previous.String == revision && phase == "before":
			if nextBefore != nil {
				return RowRevision{}, ErrRevisionHistoryUnavailable
			}
			nextBefore = data
		}
	}
	if err := rows.Err(); err != nil {
		return RowRevision{}, err
	}
	if len(result.After) == 0 {
		result.After = nextBefore
	}
	if len(result.After) == 0 {
		return RowRevision{}, ErrRevisionHistoryUnavailable
	}
	return result, nil
}
