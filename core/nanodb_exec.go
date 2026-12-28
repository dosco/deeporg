package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/nanodb"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

func (s *gstate) executeNanoDB(ctx context.Context, dbCtx *dbContext) error {
	raw, err := s.executeNanoDBRaw(ctx, dbCtx, nil)
	if err != nil {
		return err
	}
	s.dhash = sha256.Sum256(raw)
	s.data, err = encryptValues(raw, s.gj.printFormat, decPrefix, s.dhash[:], s.gj.encryptionKey)
	return err
}

func (s *gstate) executeNanoDBRaw(
	ctx context.Context,
	dbCtx *dbContext,
	overlay map[string]json.RawMessage,
) ([]byte, error) {
	if dbCtx == nil || dbCtx.nano == nil {
		return nil, fmt.Errorf("nanodb database not configured")
	}
	if err := s.validateAndUpdateVars(ctx); err != nil {
		return nil, err
	}
	s.setDefaultVars()
	for name, value := range overlay {
		s.vmap[name] = json.RawMessage(cloneBytes(value))
	}
	raw, err := s.renderNanoDBQuery(ctx, dbCtx, s.cs.st.qc)
	s.audit.plan(dbCtx.name, "nanodb", s.cs.st.qc, false, err)
	return raw, err
}

func (s *gstate) renderNanoDBQuery(ctx context.Context, dbCtx *dbContext, qc *qcode.QCode) ([]byte, error) {
	if qc == nil {
		return []byte(`{}`), nil
	}
	out := make(map[string]any, len(qc.Roots))
	for _, id := range qc.Roots {
		sel := &qc.Selects[id]
		value, cursor, err := s.renderNanoSelect(ctx, dbCtx, qc, sel, nil)
		if err != nil {
			return nil, err
		}
		out[sel.FieldName] = value
		if sel.Paging.Cursor {
			out[sel.FieldName+"_cursor"] = cursor
		}
	}
	return json.Marshal(out)
}

func (s *gstate) renderNanoSelect(
	ctx context.Context,
	dbCtx *dbContext,
	qc *qcode.QCode,
	sel *qcode.Select,
	parent map[int32]nanodb.Row,
) (any, any, error) {
	if sel.Paging.Backward || sel.Paging.Type == qcode.PTBackward {
		return nil, nil, fmt.Errorf("nanodb cursor pagination does not support last/before")
	}
	switch sel.SkipRender {
	case qcode.SkipTypeUserNeeded, qcode.SkipTypeBlocked, qcode.SkipTypeNulled:
		if sel.Singular {
			return nil, nil, nil
		}
		return []any{}, nil, nil
	case qcode.SkipTypeDrop:
		return nil, nil, nil
	}

	snap := dbCtx.nano.Snapshot()
	if snap == nil {
		return nil, nil, fmt.Errorf("nanodb %s has no snapshot", dbCtx.name)
	}
	rows, ok := snap.Rows(sel.Ti.Schema, sel.Ti.Name)
	if !ok {
		return nil, nil, fmt.Errorf("nanodb table not found: %s.%s", sel.Ti.Schema, sel.Ti.Name)
	}

	search := nanoSearchTerm(sel, s.vmap)
	checkpoint := checkpointForSelect(sel, s.vmap)
	include := s.nanoFilters[sel.ID]
	kind := nanoAliasKind(sel)
	indices, indexed := s.nanoCandidates(ctx, snap, sel, sel.Where.Exp, parent, checkpoint)
	n := len(rows)
	if indexed {
		n = len(indices)
	}

	// Count over every matching row before paging, without storing the
	// matches. An unfiltered count can use the index's empty bucket directly.
	aggs := managedCountAggregates(sel.Fields)
	if sel.Paging.Cursor || nanoHasPlainFields(sel.Fields) {
		aggs = nil
	}
	counts := make([]int, len(aggs))
	var start, limit int
	var err error
	if len(aggs) == 0 {
		if start, err = pagingOffset(sel, s.vmap); err != nil {
			return nil, nil, err
		}
		if limit, err = pagingLimit(sel, s.vmap); err != nil {
			return nil, nil, err
		}
		if sel.Paging.NoLimit || limit <= 0 {
			limit = n
		}
	} else if len(aggs) == 1 && sel.Where.Exp == nil && include == nil && search == "" && kind == "" {
		if empty, ok := snap.Lookup(sel.Ti.Schema, sel.Ti.Name, aggs[0].column, ""); ok {
			counts[0] = n - len(empty)
			n = 0
		}
	}

	filtered := make([]nanodb.Row, 0, min(limit, n))
	for i := range n {
		if indexed {
			i = indices[i]
		}
		row := rows[i]
		if (kind != "" && nanodb.Text(row["kind"]) != kind) || (include != nil && !include(row)) {
			continue
		}
		if !s.nanoEval(ctx, sel.Where.Exp, row, parent, checkpoint) {
			continue
		}
		if search != "" && snap.SearchRank(sel.Ti.Schema, sel.Ti.Name, row, search) <= 0 {
			continue
		}
		if len(aggs) != 0 {
			for j, agg := range aggs {
				if agg.column == "" || !isNullish(row[agg.column]) {
					counts[j]++
				}
			}
			continue
		}
		if len(sel.OrderBy) == 0 && start > 0 {
			start--
			continue
		}
		filtered = append(filtered, row)
		if len(sel.OrderBy) == 0 && len(filtered) == limit {
			break
		}
	}
	if len(aggs) != 0 {
		row := make(map[string]any, len(aggs))
		for i, agg := range aggs {
			row[agg.fieldName] = counts[i]
		}
		if sel.Singular {
			return row, nil, nil
		}
		return []any{row}, nil, nil
	}

	if len(sel.OrderBy) != 0 {
		sort.SliceStable(filtered, func(i, j int) bool {
			return s.nanoLess(snap, sel, filtered[i], filtered[j], search)
		})
		filtered = filtered[min(start, len(filtered)):]
		filtered = filtered[:min(limit, len(filtered))]
	}

	items := make([]any, 0, len(filtered))
	for _, row := range filtered {
		item, err := s.nanoRenderRow(ctx, dbCtx, qc, sel, row, parent, search)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
	}
	var cursor any
	if sel.Paging.Cursor && len(filtered) != 0 {
		cursor = string(s.gj.printFormat) + encodeSystemCursor(sel.ID, systemCursorValues(sel, filtered[len(filtered)-1]))
	}
	if sel.Singular {
		if len(items) == 0 {
			return nil, cursor, nil
		}
		return items[0], cursor, nil
	}
	return items, cursor, nil
}

func (s *gstate) nanoRenderRow(
	ctx context.Context,
	dbCtx *dbContext,
	qc *qcode.QCode,
	sel *qcode.Select,
	row nanodb.Row,
	parent map[int32]nanodb.Row,
	search string,
) (map[string]any, error) {
	snap := dbCtx.nano.Snapshot()
	out := make(map[string]any, len(sel.Fields)+len(sel.Children))
	for _, f := range sel.Fields {
		switch f.Type {
		case qcode.FieldTypeCol:
			name := f.Col.Name
			if name == "" {
				name = f.FieldName
			}
			if name == "search_rank" || name == "score" {
				out[f.FieldName] = snap.SearchRank(sel.Ti.Schema, sel.Ti.Name, row, search)
			} else {
				out[f.FieldName] = row[name]
			}
		case qcode.FieldTypeFunc:
			if f.FieldName == "search_rank" || f.FieldName == "score" || f.Func.Name == "search_rank" || f.Func.Name == "score" {
				out[f.FieldName] = snap.SearchRank(sel.Ti.Schema, sel.Ti.Name, row, search)
			}
		}
	}

	nextParent := make(map[int32]nanodb.Row, len(parent)+1)
	for k, v := range parent {
		nextParent[k] = v
	}
	nextParent[sel.ID] = row

	for _, childID := range sel.Children {
		child := &qc.Selects[childID]
		if child.SkipRender == qcode.SkipTypeDatabaseJoin {
			joinCol := child.Rel.Right.Col.Name
			if joinCol == "" {
				joinCol = child.Rel.Left.Col.Name
			}
			out["__"+child.FieldName+"_db_join"] = row[joinCol]
			continue
		}
		if child.SkipRender == qcode.SkipTypeRemote {
			continue
		}
		value, cursor, err := s.renderNanoSelect(ctx, dbCtx, qc, child, nextParent)
		if err != nil {
			return nil, err
		}
		out[child.FieldName] = value
		if child.Paging.Cursor {
			out[child.FieldName+"_cursor"] = cursor
		}
	}
	return out, nil
}

// Only equality predicates required by the whole expression can narrow
// the scan. Re-evaluate the full expression (including role rules) on hits.
func (s *gstate) nanoCandidates(ctx context.Context, snap *nanodb.Snapshot, sel *qcode.Select, ex *qcode.Exp, parent map[int32]nanodb.Row, checkpoint cursorCheckpoint) ([]int, bool) {
	if ex == nil {
		return nil, false
	}
	switch ex.Op {
	case qcode.OpAnd:
		for _, child := range ex.Children {
			if indices, ok := s.nanoCandidates(ctx, snap, sel, child, parent, checkpoint); ok {
				return indices, true
			}
		}
	case qcode.OpEquals:
		if ex.Left.Table != "__cur" && ex.Right.Table != "__cur" {
			key := nanodb.Text(s.nanoRight(ctx, ex, parent, checkpoint))
			// nil compares as "<nil>" but shares the empty index bucket.
			if key != "<nil>" {
				return snap.Lookup(sel.Ti.Schema, sel.Ti.Name, ex.Left.Col.Name, key)
			}
		}
	}
	return nil, false
}

func nanoAliasKind(sel *qcode.Select) string {
	if sel != nil && sel.Ti.Name == "gj_catalog" {
		switch sel.FieldName {
		case "columns":
			return "column"
		case "relationships":
			return "relationship"
		}
	}
	return ""
}

func nanoSearchTerm(sel *qcode.Select, vars map[string]json.RawMessage) string {
	if sel == nil {
		return ""
	}
	for _, arg := range sel.IArgs {
		if arg.Name != "search" {
			continue
		}
		if arg.Type == qcode.ArgTypeVar {
			return rawJSONScalar(vars[arg.Val])
		}
		return arg.Val
	}
	return nanoSearchTermFromExp(sel.Where.Exp, vars)
}

func nanoSearchTermFromExp(ex *qcode.Exp, vars map[string]json.RawMessage) string {
	if ex == nil {
		return ""
	}
	if ex.Op == qcode.OpTsQuery {
		if ex.Right.ValType == qcode.ValVar {
			return rawJSONScalar(vars[ex.Right.Val])
		}
		return ex.Right.Val
	}
	for _, child := range ex.Children {
		if v := nanoSearchTermFromExp(child, vars); v != "" {
			return v
		}
	}
	return ""
}

func (s *gstate) nanoLess(snap *nanodb.Snapshot, sel *qcode.Select, a, b nanodb.Row, search string) bool {
	for _, ob := range sel.OrderBy {
		col := ob.Col.Name
		var av, bv any
		if col == "search_rank" || col == "score" || ob.Alias == "search_rank" || ob.Alias == "score" {
			av = snap.SearchRank(sel.Ti.Schema, sel.Ti.Name, a, search)
			bv = snap.SearchRank(sel.Ti.Schema, sel.Ti.Name, b, search)
		} else {
			av = a[col]
			bv = b[col]
		}
		cmp := compareValues(av, bv)
		if cmp == 0 {
			continue
		}
		if ob.Order == qcode.OrderDesc {
			return cmp > 0
		}
		return cmp < 0
	}
	return false
}

func (s *gstate) nanoEval(
	ctx context.Context,
	ex *qcode.Exp,
	row nanodb.Row,
	parent map[int32]nanodb.Row,
	checkpoint cursorCheckpoint,
) bool {
	if ex == nil {
		return true
	}
	switch ex.Op {
	case qcode.OpAnd:
		for _, child := range ex.Children {
			if !s.nanoEval(ctx, child, row, parent, checkpoint) {
				return false
			}
		}
		return true
	case qcode.OpOr:
		for _, child := range ex.Children {
			if s.nanoEval(ctx, child, row, parent, checkpoint) {
				return true
			}
		}
		return false
	case qcode.OpNot:
		if len(ex.Children) == 0 {
			return true
		}
		return !s.nanoEval(ctx, ex.Children[0], row, parent, checkpoint)
	case qcode.OpTsQuery:
		return true
	case qcode.OpFalse:
		return false
	}

	left := row[ex.Left.Col.Name]
	if ex.Left.Table == "__cur" {
		left = checkpoint.values[systemCursorExpKey(ex.Left.Col.Name, ex.Left.ColName)]
	}
	right := s.nanoRight(ctx, ex, parent, checkpoint)
	if ex.Right.Table == "__cur" && right == nil {
		return false
	}
	switch ex.Op {
	case qcode.OpEquals, qcode.OpNotDistinct:
		return equalValues(left, right)
	case qcode.OpNotEquals, qcode.OpDistinct:
		return !equalValues(left, right)
	case qcode.OpIn, qcode.OpNotIn:
		return s.nanoListContains(ctx, ex, left) == (ex.Op == qcode.OpIn)
	case qcode.OpGreaterThan:
		return compareValues(left, right) > 0
	case qcode.OpGreaterOrEquals:
		return compareValues(left, right) >= 0
	case qcode.OpLesserThan:
		return compareValues(left, right) < 0
	case qcode.OpLesserOrEquals:
		return compareValues(left, right) <= 0
	case qcode.OpLike, qcode.OpILike:
		return likeValue(left, right, ex.Op == qcode.OpILike)
	case qcode.OpNotLike, qcode.OpNotILike:
		return !likeValue(left, right, ex.Op == qcode.OpNotILike)
	case qcode.OpRegex, qcode.OpIRegex:
		return regexValue(left, right, ex.Op == qcode.OpIRegex)
	case qcode.OpNotRegex, qcode.OpNotIRegex:
		return !regexValue(left, right, ex.Op == qcode.OpNotIRegex)
	case qcode.OpIsNull:
		// qcode keeps the `is_null:` literal in Right.Val and leaves the flip
		// to the executor (psql/exp.go does the same): `is_null: false` means
		// IS NOT NULL. Ignoring the literal inverted the filter here.
		return isNullish(left) == !strings.EqualFold(ex.Right.Val, "false")
	case qcode.OpIsNotNull:
		return isNullish(left) == strings.EqualFold(ex.Right.Val, "false")
	default:
		return true
	}
}

func (s *gstate) nanoRight(
	ctx context.Context,
	ex *qcode.Exp,
	parent map[int32]nanodb.Row,
	checkpoint cursorCheckpoint,
) any {
	if ex == nil {
		return nil
	}
	if ex.Right.Table == "__cur" {
		return checkpoint.values[systemCursorExpKey(ex.Right.Col.Name, ex.Right.ColName)]
	}
	if ex.Right.ID >= 0 && ex.Right.Col.Name != "" {
		if row, ok := parent[ex.Right.ID]; ok {
			return row[ex.Right.Col.Name]
		}
	}
	return s.nanoRightValue(ctx, ex, parent)
}

func systemCursorExpKey(column, columnName string) string {
	if columnName != "" {
		return columnName
	}
	return column
}

func (s *gstate) nanoRightValue(ctx context.Context, ex *qcode.Exp, _ map[int32]nanodb.Row) string {
	if ex == nil {
		return ""
	}
	switch ex.Right.ValType {
	case qcode.ValVar:
		return s.nanoVarValue(ctx, ex.Right.Val)
	default:
		return ex.Right.Val
	}
}

func (s *gstate) nanoListContains(ctx context.Context, ex *qcode.Exp, left any) bool {
	if ex.Right.ValType == qcode.ValVar {
		if v, trusted := s.nanoTrustedVarValue(ctx, ex.Right.Val); trusted {
			return equalValues(left, v)
		}
		var out []any
		if err := json.Unmarshal(s.vmap[ex.Right.Val], &out); err == nil {
			return slices.ContainsFunc(out, func(v any) bool { return equalValues(left, v) })
		}
		if v := s.nanoVarValue(ctx, ex.Right.Val); v != "" {
			return equalValues(left, v)
		}
	}
	// Role filters often exclude a fixed list of kinds or IDs. Reuse the
	// compiled strings rather than allocating a new list for every row.
	return slices.Contains(ex.Right.ListVal, nanodb.Text(left))
}

const nanoMissingIdentityValue = "\x00graphjin:nanodb:missing-identity\x00"

func (s *gstate) nanoVarValue(ctx context.Context, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if v, trusted := s.nanoTrustedVarValue(ctx, name); trusted {
		return v
	}
	return rawJSONScalar(s.vmap[name])
}

func (s *gstate) nanoTrustedVarValue(ctx context.Context, name string) (string, bool) {
	canonical, trusted := s.nanoTrustedVarName(name)
	if !trusted {
		return "", false
	}
	if ctx == nil {
		return nanoMissingIdentityValue, true
	}
	switch name {
	case "user_id", "userID", "userId":
		if v := ctx.Value(UserIDKey); identityValuePresent(v) {
			return fmt.Sprint(v), true
		}
	case "user_role", "userRole":
		if v := ctx.Value(UserRoleKey); identityValuePresent(v) {
			return fmt.Sprint(v), true
		}
	case UserGroupsVar:
		return nanoMissingIdentityValue, true
	default:
		if v, ok := identityContextVar(ctx, canonical); ok {
			// Account-less owners have an explicit empty account reference.
			// A missing claim must still fail closed, even with client variables.
			if canonical == "account_ref" && v == "" && identityValuePresent(ctx.Value(UserIDKey)) {
				return "", true
			}
			if identityValuePresent(v) {
				return fmt.Sprint(v), true
			}
		}
	}
	return nanoMissingIdentityValue, true
}

func (s *gstate) nanoTrustedVarName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	switch name {
	case "user_id", "userID", "userId":
		return "user_id", true
	case "user_role", "userRole":
		return "user_role", true
	case "user_ref", "userRef":
		return "user_ref", true
	case "account_ref", "accountRef":
		return "account_ref", true
	case UserGroupsVar:
		// NanoDB binds scalar values only, so $user_groups matches nothing there.
		return UserGroupsVar, true
	default:
		if s != nil && s.gj != nil && s.gj.sourceModeTrustedIdentityParam(name) {
			return name, true
		}
	}
	return "", false
}

func rawJSONScalar(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var v any
	if err := json.Unmarshal(raw, &v); err == nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func equalValues(a, b any) bool {
	return nanodb.Text(a) == nanodb.Text(b)
}

func compareValues(a, b any) int {
	af, aok := numberValue(a)
	bf, bok := numberValue(b)
	if aok && bok {
		switch {
		case af < bf:
			return -1
		case af > bf:
			return 1
		default:
			return 0
		}
	}
	as, bs := fmt.Sprint(a), fmt.Sprint(b)
	return strings.Compare(as, bs)
}

func numberValue(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	default:
		f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
		return f, err == nil
	}
}

func likeValue(a, b any, insensitive bool) bool {
	s := fmt.Sprint(a)
	pattern := fmt.Sprint(b)
	if insensitive {
		s = strings.ToLower(s)
		pattern = strings.ToLower(pattern)
	}
	pattern = strings.ReplaceAll(regexp.QuoteMeta(pattern), "%", ".*")
	pattern = strings.ReplaceAll(pattern, "_", ".")
	ok, _ := regexp.MatchString("^"+pattern+"$", s)
	return ok
}

func regexValue(a, b any, insensitive bool) bool {
	pattern := fmt.Sprint(b)
	if insensitive {
		pattern = "(?i)" + pattern
	}
	ok, _ := regexp.MatchString(pattern, fmt.Sprint(a))
	return ok
}

func isNullish(v any) bool {
	return v == nil || nanodb.Text(v) == ""
}

// nanoHasPlainFields reports whether the selection carries any regular column
// field; count folding only applies to aggregate-only selections, mirroring
// the managed-handler path.
func nanoHasPlainFields(fields []qcode.Field) bool {
	for _, f := range fields {
		if f.Type == qcode.FieldTypeCol {
			return true
		}
	}
	return false
}
