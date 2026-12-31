package qcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/internal/util"
)

var errUserIDReq = errors.New("$user_id required for this query")

type MType uint8

const (
	MTInsert MType = iota + 1
	MTUpdate
	MTUpsert
	MTDelete
	MTConnect
	MTDisconnect
	MTNone
	MTKeyword
)

// ConflictAction controls the behavior of an insert when its inferred unique
// target conflicts with an existing row.
type ConflictAction uint8

const (
	ConflictNone ConflictAction = iota
	ConflictGet
)

// const (
// 	CTConnect uint8 = 1 << iota
// 	CTDisconnect
// )

var insertTypes = map[string]MType{
	"connect": MTConnect,
	"find":    MTKeyword,
}

var updateTypes = map[string]MType{
	"where":      MTKeyword,
	"find":       MTKeyword,
	"connect":    MTConnect,
	"disconnect": MTDisconnect,
}

type Mutate struct {
	Field
	mData

	ID        int32
	ParentID  int32
	SelID     int32
	DependsOn map[int32]struct{}
	Type      MType
	// CType     uint8
	Key            string
	Path           []string
	Val            json.RawMessage
	Cols           []MColumn
	RCols          []MRColumn
	Ti             sdata.DBTable
	Rel            sdata.DBRel
	Where          Filter
	ConflictAction ConflictAction
	ConflictCols   []MColumn
	ArchiveColumn  string
	Multi          bool
	WritesTable    bool
	children       []int32
	render         bool
}

type MColumn struct {
	Col       sdata.DBColumn
	FieldName string
	Alias     string
	Value     string
	Set       bool
}

type MRColumn struct {
	Col  sdata.DBColumn
	VCol sdata.DBColumn
}

type MTable struct {
	Ti sdata.DBTable
	// CType uint8
}

type mState struct {
	st *util.StackInf
	qc *QCode
	mt MType
	id int32
}

func (co *Compiler) compileMutation(qc *QCode,
	vmap map[string]json.RawMessage, role string,
) (err error) {
	for _, arg := range qc.actionArgs {
		if arg.Val != nil && arg.Val.Type == graph.NodeVar {
			if qc.Actions == nil {
				qc.Actions = make(map[string]json.RawMessage, len(qc.actionArgs))
			}
			qc.Actions[arg.Val.Val] = vmap[arg.Val.Val]
		}
	}

	var whereReq bool

	switch qc.SType {
	case QTInsert:
	case QTUpdate:
		whereReq = true
	case QTUpsert:
		whereReq = true
	case QTDelete:
		whereReq = true
	default:
		return errors.New("valid mutations: insert, update, upsert, delete'")
	}

	mutates := []Mutate{}
	mmap := map[int32]int32{-1: -1}
	mids := map[string][]int32{}
	st := util.NewStackInf()
	var nextID int32

	// Process each root select as a separate root mutation
	for _, rootID := range qc.Roots {
		sel := &qc.Selects[rootID]

		m := Mutate{
			Field:    Field{Type: FieldTypeTable},
			ID:       nextID,
			ParentID: -1,
			Key:      sel.Table,
			Ti:       sel.Ti,
			SelID:    rootID,
		}
		nextID++

		switch qc.SType {
		case QTInsert:
			m.Type = MTInsert
		case QTUpdate:
			m.Type = MTUpdate
		case QTUpsert:
			m.Type = MTUpsert
		case QTDelete:
			m.Type = MTDelete
		}

		if m.Type == MTDelete {
			if sel.Where.Exp == nil {
				return errors.New("where clause required")
			}
			m.render = true
			st.Push(m)
			continue
		}

		if qc.Revision != nil && qc.Revision.Undo {
			// Compile restoration through the current role's normal column checks.
			obj := &graph.Node{Type: graph.NodeObj, CMap: map[string]*graph.Node{}}
			for _, name := range qc.Revision.Policy.HistoryColumns {
				n := &graph.Node{Name: name, Type: graph.NodeLabel, Val: "null"}
				obj.CMap[name] = n
				obj.Children = append(obj.Children, n)
			}
			m.Data = obj
		} else {
			m.mData, err = parseMutationDataFromArg(qc, sel.FieldName, vmap)
		}
		if err != nil {
			return err
		}
		// A variable in a multi-root statement, or a list of MongoDB
		// documents, is rendered as literals instead of one parameter.
		if arg := qc.actionArgs[sel.FieldName].Val; arg != nil && arg.Type == graph.NodeVar &&
			(!m.IsJSON || (m.Data.Type == graph.NodeList && co.s.DBType() == "mongodb")) {
			qc.InlineMutationVariables = true
		}

		// A bulk update matches every row of the list to its target row by
		// primary key. Where the database supports it the list itself scopes
		// the update, so no where clause is needed.
		var bulkWithoutWhere bool
		if m.Type == MTUpdate && m.Data.Type == graph.NodeList {
			if bulkWithoutWhere, err = co.checkBulkUpdateData(m); err != nil {
				return err
			}
		} else if err := co.validateMutationRows(m.Key, m.mData); err != nil {
			return err
		}

		if whereReq && sel.Where.Exp == nil && !bulkWithoutWhere {
			return errors.New("where clause required")
		}

		if m.Data.Type == graph.NodeList {
			for _, v := range co.processList(m) {
				st.Push(v)
			}
		} else {
			st.Push(m)
		}
	}

	// Convert QType to MType for mState
	var mt MType
	switch qc.SType {
	case QTInsert:
		mt = MTInsert
	case QTUpdate:
		mt = MTUpdate
	case QTUpsert:
		mt = MTUpsert
	case QTDelete:
		mt = MTDelete
	}
	msID := int32(st.Len() + 1)
	if nextID > msID {
		msID = nextID
	}
	ms := mState{st: st, qc: qc, mt: mt, id: msID}

	for {
		if st.Len() == 0 {
			break
		}

		intf := st.Pop()
		item, ok := intf.(Mutate)

		if ok && item.render {
			id := int32(len(mutates))
			mmap[item.ID] = id
			mutates = append(mutates, item)
			continue
		}

		if err := co.newMutate(&ms, item, role); err != nil {
			return err
		}
	}

	for i := range mutates {
		m1 := &mutates[i]

		// Re-id all items to make array access easy.
		m1.ID = mmap[m1.ID]
		m1.ParentID = mmap[m1.ParentID]

		if m1.Type != MTNone {
			mids[m1.Ti.Name] = append(mids[m1.Ti.Name], m1.ID)
		}

		for id := range m1.DependsOn {
			delete(m1.DependsOn, id)
			m1.DependsOn[mmap[id]] = struct{}{}
		}

		for i, id := range m1.children {
			m1.children[i] = mmap[id]
		}
	}
	qc.MUnions = mids

	// Pull up children of MTNone to the depends-on of it's parent if applicable.
	for i := range mutates {
		m1 := &mutates[i]

		if len(mids[m1.Ti.Name]) > 1 {
			m1.Multi = true
		}

		if m1.Type == MTNone && m1.ParentID != -1 {
			p := &mutates[m1.ParentID]
			delete(p.DependsOn, m1.ID)

			for _, id := range m1.children {
				m2 := &mutates[id]
				if m2.Rel.Type == sdata.RelOneToMany {
					p.DependsOn[m2.ID] = struct{}{}
				}
			}
		}
	}
	qc.Mutates = mutates
	if err := co.checkMutationPermissions(qc, role); err != nil {
		return err
	}
	if err := co.checkRevisionTargets(qc); err != nil {
		return err
	}
	if err := checkRequireOne(qc); err != nil {
		return err
	}
	if err := checkBulkUpdateMutates(qc); err != nil {
		return err
	}
	return co.configureInsertConflict(qc)
}

// A mutation target can appear in the input without appearing in the result
// selection, so the selector's role check cannot authorize the whole plan.
func (co *Compiler) checkMutationPermissions(qc *QCode, role string) error {
	for i := range qc.Mutates {
		m := &qc.Mutates[i]
		var operation QType
		switch m.Type {
		case MTInsert:
			operation = QTInsert
		case MTUpdate:
			operation = QTUpdate
		case MTUpsert:
			operation = QTUpsert
		case MTDelete:
			operation = QTDelete
		case MTConnect, MTDisconnect:
			operation = QTQuery
			if co.linkUpdatesTarget(qc, *m) {
				operation = QTUpdate
			}
		default:
			continue
		}
		tr := co.getRole(role, m.Ti.Schema, m.Ti.Name, m.Ti.Name)
		if tr.isBlocked(operation) || (m.Ti.Blocked && !tr.allowsBlockedTable(operation)) {
			return fmt.Errorf("%s blocked: %s (role: %s)", operation, m.Ti.Name, role)
		}
		m.WritesTable = operation != QTQuery
		if err := co.checkSoftDeleteWrite(qc, m); err != nil {
			return err
		}
		if m.Type == MTConnect || m.Type == MTDisconnect {
			// Relationship operations use different statements across drivers.
			// Reject a target with restrictions they cannot all preserve.
			if filter, _ := tr.filter(operation); filter != nil && filter.Op != OpNop {
				return fmt.Errorf("relationship change blocked: %s has a row policy for %s", m.Ti.Name, operation)
			}
			if operation == QTUpdate && len(tr.update.cols) > 0 {
				return fmt.Errorf("relationship change blocked: %s has a column write policy", m.Ti.Name)
			}
			continue
		}
		writeQuery := QCode{SType: operation}
		for _, col := range m.Cols {
			if !col.Set && !tr.columnAllowed(&writeQuery, col.Col.Name) {
				return fmt.Errorf("%s column blocked: %s.%s", operation, m.Ti.Name, col.Col.Name)
			}
		}
		for _, col := range m.RCols {
			if !tr.columnAllowed(&writeQuery, col.Col.Name) || tr.getPresets(m.Type)[col.Col.Name] != "" {
				return fmt.Errorf("%s relationship column blocked: %s.%s", operation, m.Ti.Name, col.Col.Name)
			}
		}
		if m.ParentID != -1 && addFilters(qc, &m.Where, tr) && tr.role == "anon" {
			return errUserIDReq
		}
	}
	return nil
}

func (co *Compiler) linkUpdatesTarget(qc *QCode, m Mutate) bool {
	switch co.s.DBType() {
	case "postgres", "", "redshift":
		// One-to-many modifiers supply values to the parent write. The
		// one-to-one statement updates the related row itself.
		return m.Rel.Type == sdata.RelOneToOne
	case "mongodb":
		if qc.SType == QTInsert {
			return m.ParentID != -1 && qc.Mutates[m.ParentID].Ti.Name == m.Ti.Name
		}
		if m.ParentID == -1 || m.Rel.Type == sdata.RelNone {
			return true
		}
		if m.Rel.Type == sdata.RelOneToOne {
			return m.Rel.Left.Ti.Name == m.Ti.Name
		}
		return m.Rel.Right.Ti.Name == m.Ti.Name
	case "sqlite":
		if m.Type == MTDisconnect {
			return true
		}
		for id := range m.DependsOn {
			parent := qc.Mutates[id].Ti.Name
			if m.Rel.Left.Col.Table != m.Rel.Right.Col.Table &&
				(parent == m.Rel.Right.Col.Table && !m.Rel.Right.Col.PrimaryKey ||
					parent == m.Rel.Left.Col.Table && !m.Rel.Left.Col.PrimaryKey) {
				continue
			}
			return true
		}
		return false
	case "mysql", "mariadb", "mssql", "oracle", "snowflake":
		if m.Type == MTDisconnect {
			return true
		}
		for id := range m.DependsOn {
			if qc.Mutates[id].Ti.Name == m.Rel.Right.Col.Table {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// Only mutation targets are rows. JSON and array columns may hold arbitrary
// data, including empty lists. SQL recordsets take their shape from row one.
func (co *Compiler) validateMutationRows(table string, md mData) error {
	switch md.Data.Type {
	case graph.NodeObj:
		return nil
	case graph.NodeList:
		rows := md.Data.Children
		if len(rows) == 0 {
			return fmt.Errorf("mutation on %q: the list of rows is empty", table)
		}
		// processList compiles inline and MongoDB rows independently. SQL
		// recordsets use one projection, so a new key in a later row would
		// be silently dropped. Missing optional values can still be null.
		recordset := md.IsJSON && co.s.DBType() != "mongodb"
		for i, row := range rows {
			if row.Type != graph.NodeObj {
				return fmt.Errorf("mutation on %q: row %d must be an object", table, i+1)
			}
			if recordset && i != 0 {
				for _, field := range row.Children {
					if _, ok := rows[0].CMap[field.Name]; !ok {
						return fmt.Errorf("mutation on %q: row %d sets %q, which is missing from the first row", table, i+1, field.Name)
					}
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("mutation on %q requires an object or a list of objects", table)
	}
}

// checkBulkUpdateData rejects list update payloads that the database cannot
// apply row by row; otherwise every row matched by the where clause would
// receive the values of an arbitrary list item. It reports whether the update
// may run without a where clause.
func (co *Compiler) checkBulkUpdateData(m Mutate) (withoutWhere bool, err error) {
	switch dbType := co.s.DBType(); dbType {
	case "", "postgres", "mysql", "mariadb", "sqlite":
		// An empty type is the default Postgres dialect.
		withoutWhere = true
	case "snowflake":
		// Snowflake joins rows by primary key but keeps the where clause.
	default:
		return false, fmt.Errorf("bulk update: updating a list of rows is not supported for %s", dbType)
	}
	if !m.IsJSON {
		return false, errors.New("bulk update: pass the list of rows as a variable to a single root mutation")
	}
	if len(m.Data.Children) == 0 {
		return false, errors.New("bulk update: the list of rows is empty")
	}
	if len(m.Ti.PrimaryCols) == 0 {
		return false, fmt.Errorf("bulk update: table %q has no primary key to match rows on", m.Ti.Name)
	}
	if err := checkBulkUpdateRowFields(m.Data.Children); err != nil {
		return false, err
	}
	return withoutWhere, nil
}

// checkBulkUpdateRowFields requires every row of a bulk update to set the
// same fields as the first row. The columns to update come from the first
// row, so a later row that leaves a field out would set that column to NULL
// and a field only a later row sets would be dropped; both lose data the
// caller never meant to change.
func checkBulkUpdateRowFields(rows []*graph.Node) error {
	first := rows[0]
	for i, row := range rows {
		if row.Type != graph.NodeObj {
			return fmt.Errorf("bulk update: row %d is not an object", i+1)
		}
		if i == 0 {
			continue
		}
		for _, f := range first.Children {
			if _, ok := row.CMap[f.Name]; !ok {
				return fmt.Errorf("bulk update: row %d does not set %q, which the first row sets; every row must set the same fields", i+1, f.Name)
			}
		}
		for _, f := range row.Children {
			if _, ok := first.CMap[f.Name]; !ok {
				return fmt.Errorf("bulk update: row %d sets %q, which the first row does not; every row must set the same fields", i+1, f.Name)
			}
		}
	}
	return nil
}

// checkBulkUpdateMutates verifies that each root bulk update carries the
// primary key it is matched on and does not nest mutations of related tables.
func checkBulkUpdateMutates(qc *QCode) error {
	for _, m := range qc.Mutates {
		if m.Type != MTUpdate || m.ParentID != -1 || !m.Array {
			continue
		}
		for _, pk := range m.Ti.PrimaryCols {
			found := false
			for _, col := range m.Cols {
				if col.Col.Name == pk.Name && !col.Set {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("bulk update: every row must include the primary key %q of table %q", pk.Name, m.Ti.Name)
			}
		}
		if len(m.children) != 0 || len(m.RCols) != 0 {
			return fmt.Errorf("bulk update: nested mutations are not supported when updating a list of %q rows", m.Ti.Name)
		}
	}
	return nil
}

// compileOpenAPIMutation retains the call JSON object without treating its
// keys as database columns. Runtime validation is performed against the
// operation's OpenAPI request contract before any network slot is acquired.
func (co *Compiler) compileOpenAPIMutation(qc *QCode, vmap map[string]json.RawMessage) error {
	if len(qc.Roots) != 1 {
		return errors.New("openapi mutations support exactly one root operation")
	}
	rootID := qc.Roots[0]
	sel := &qc.Selects[rootID]
	if sel.Ti.Type != "openapi_mutation" {
		return fmt.Errorf("call is valid only on an openapi mutation root, not %q", sel.Ti.Name)
	}
	data, err := parseMutationDataFromArg(qc, sel.FieldName, vmap)
	if err != nil {
		return err
	}
	if data.Data == nil || data.Data.Type != graph.NodeObj {
		return fmt.Errorf("openapi mutation call for %s must be a JSON object", sel.FieldName)
	}
	qc.Mutates = []Mutate{{
		Field:    Field{Type: FieldTypeTable},
		mData:    data,
		ID:       0,
		ParentID: -1,
		SelID:    rootID,
		Type:     MTNone,
		Key:      sel.Table,
		Ti:       sel.Ti,
	}}
	return nil
}

func (co *Compiler) configureInsertConflict(qc *QCode) error {
	if qc.InsertConflictAction == ConflictNone {
		return nil
	}
	if qc.SType != QTInsert {
		return errors.New("on_conflict is only valid with insert")
	}
	if qc.actionArg.Val != nil && qc.actionArg.Val.Type == graph.NodeList {
		return errors.New("on_conflict: get does not support bulk or nested inserts")
	}
	if strings.HasPrefix(strings.TrimSpace(string(qc.Actions[qc.ActionVar])), "[") {
		return errors.New("on_conflict: get does not support bulk or nested inserts")
	}
	if len(qc.Roots) != 1 || len(qc.Mutates) != 1 {
		return errors.New("on_conflict: get does not support bulk or nested inserts")
	}

	m := &qc.Mutates[0]
	if m.Type != MTInsert || m.ParentID != -1 || m.Array || m.Data == nil || m.Data.Type != graph.NodeObj || len(m.children) != 0 || len(m.RCols) != 0 {
		return errors.New("on_conflict: get does not support bulk or nested inserts")
	}

	byName := make(map[string]MColumn, len(m.Cols))
	for _, col := range m.Cols {
		byName[col.Col.Name] = col
	}

	var candidates [][]MColumn
	if len(m.Ti.PrimaryCols) != 0 {
		pk := make([]MColumn, 0, len(m.Ti.PrimaryCols))
		for _, col := range m.Ti.PrimaryCols {
			mc, ok := byName[col.Name]
			if !ok {
				pk = nil
				break
			}
			pk = append(pk, mc)
		}
		if len(pk) != 0 {
			candidates = append(candidates, pk)
		}
	}

	for _, col := range m.Ti.Columns {
		if col.PrimaryKey || !col.UniqueKey {
			continue
		}
		if mc, ok := byName[col.Name]; ok {
			candidates = append(candidates, []MColumn{mc})
		}
	}

	if len(candidates) == 0 {
		return fmt.Errorf("on_conflict: get on table %q requires a supplied primary or unique key", m.Ti.Name)
	}
	if len(candidates) > 1 {
		names := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			parts := make([]string, len(candidate))
			for i := range candidate {
				parts[i] = candidate[i].Col.Name
			}
			names = append(names, strings.Join(parts, "+"))
		}
		return fmt.Errorf("on_conflict: get on table %q is ambiguous; supplied unique keys: %s", m.Ti.Name, strings.Join(names, ", "))
	}

	m.ConflictAction = ConflictGet
	m.ConflictCols = candidates[0]
	return nil
}

type mData struct {
	Data        *graph.Node
	IsJSON      bool
	Array       bool
	expandedRow int // 1-based position when a list compiles to separate mutations
}

func parseDataValue(qc *QCode, actionVal *graph.Node, isJSON bool) (mData, error) {
	var md mData
	md.Data = actionVal

	// md, err := parseMutationData(qc, actionVal)
	// if err != nil {
	// 	return md, err
	// }

	if isJSON {
		md.IsJSON = isJSON
	}
	return md, nil
}

func parseMutationData(qc *QCode) (mData, error) {
	var md mData
	var err error

	av := qc.actionArg.Val
	switch av.Type {
	case graph.NodeVar:
		val := qc.Actions[av.Val]
		if len(val) == 0 {
			return md, fmt.Errorf("variable not found: %s", av.Val)
		}
		md.Data, err = graph.ParseArgValue(string(val), true)
		if err != nil {
			return md, err
		}
		md.IsJSON = true

	default:
		md.Data = av
	}
	return md, nil
}

func parseMutationDataFromArg(qc *QCode, key string, vmap map[string]json.RawMessage) (mData, error) {
	var md mData
	var err error

	arg, ok := qc.actionArgs[key]
	if !ok {
		return parseMutationData(qc)
	}

	av := arg.Val
	if av == nil {
		return parseMutationData(qc)
	}

	multiRoot := len(qc.Roots) > 1

	switch av.Type {
	case graph.NodeVar:
		val := vmap[av.Val]
		if len(val) == 0 {
			return md, fmt.Errorf("variable not found: %s", av.Val)
		}
		md.Data, err = graph.ParseArgValue(string(val), true)
		if err != nil {
			return md, err
		}
		// For multi-root mutations, each root must use its own inline data
		// rather than the shared _sg_input CTE which only binds one ActionVar.
		if !multiRoot {
			md.IsJSON = true
		}

	default:
		md.Data = av
	}
	return md, nil
}

// TODO: Handle cases where a column name matches the child table name
// the child path needs to be exluded in the json sent to insert or update

func (co *Compiler) newMutate(ms *mState, m Mutate, role string) error {
	trv := co.getRole(role, m.Ti.Schema, m.Ti.Name, m.Key)
	data := m.Data

	items, err := co.processNestedMutations(ms, &m, data, role)
	if err != nil {
		return err
	}

	if err := co.addTablesAndColumns(&m, items, data, trv); err != nil {
		return err
	}
	if m.Type == MTUpdate {
		if len(m.Cols) == 0 {
			return fmt.Errorf("update on %q has no columns to set", m.Key)
		}
		if m.ParentID != -1 && m.Rel.Type == sdata.RelOneToOne && m.Where.Exp == nil {
			return fmt.Errorf("nested update on %q requires a where filter", m.Key)
		}
	}

	m.render = true

	// For inserts order the children according to
	// the creation order required by the parent-to-child
	// relationships. For example users need to be created
	// before the products they own.

	// For updates the order defined in the query must be
	// the order used.
	switch m.Type {
	case MTInsert:
		for _, v := range items {
			if v.Rel.Type == sdata.RelOneToOne {
				ms.st.Push(v)
			}
		}
		ms.st.Push(m)
		for _, v := range items {
			if v.Rel.Type == sdata.RelOneToMany {
				ms.st.Push(v)
			}
		}

	case MTUpdate:
		for _, v := range items {
			ms.st.Push(v)
		}
		ms.st.Push(m)

	case MTUpsert:
		ms.st.Push(m)

	case MTNone:
		for _, v := range items {
			ms.st.Push(v)
		}
		ms.st.Push(m)
	}
	return nil
}

func (co *Compiler) processNestedMutations(ms *mState, m *Mutate, data *graph.Node, role string) ([]Mutate, error) {
	var ml []Mutate
	var md mData
	var err error

	items := make([]Mutate, 0, len(data.Children))

	for i := range data.Children {
		v := data.Children[i]

		if md, err = parseDataValue(ms.qc, v, m.IsJSON); err != nil {
			return nil, err
		}

		if md.Data.Type != graph.NodeObj && md.Data.Type != graph.NodeList {
			continue
		}

		k := co.ParseName(v.Name)

		// Get child-to-parent relationship
		paths, err := co.findPath(k, m.Key, "", sdata.PathScope{ToSchema: m.Ti.Schema})
		// no relationship found must be a keyword
		if err != nil {
			var ty MType
			var ok bool

			switch ms.mt {
			case MTInsert:
				ty, ok = insertTypes[k]
			case MTUpdate:
				ty, ok = updateTypes[k]
			}

			if ok && ty != MTKeyword {
				ml = []Mutate{{
					mData:    md,
					ID:       ms.id,
					ParentID: m.ParentID,
					Type:     ty,
					Key:      k,
					//	Val:      v,
					Path:   append(m.Path, k),
					Ti:     m.Ti,
					Rel:    m.Rel,
					render: true,
				}}
				m.Type = MTNone

			} else if ok && ty == MTKeyword {
				continue
			} else if _, err := m.Ti.GetColumn(k); err != nil {
				return nil, err
			} else {
				// valid column so return
				continue
			}

			// is a related to parent so we need to mutate the related table
		} else {
			rel := sdata.PathToRel(paths[0])
			ti := rel.Left.Ti

			if rel.Type != sdata.RelRecursive && m.ParentID == -1 && ti.Name == m.Ti.Name {
				return nil, fmt.Errorf("remove the outer %q object from the %s data and pass its fields directly", k, ms.qc.SType)
			}

			ml = []Mutate{{
				mData:    md,
				ID:       ms.id,
				ParentID: m.ID,
				Type:     m.Type,
				Key:      k,
				// Val:      v,
				Path: append(m.Path, k),
				Ti:   ti,
				Rel:  rel,
			}}
		}

		if err = co.validateMutationRows(k, md); err != nil {
			return nil, err
		}
		if err = co.processDirectives(&ml[0], md.Data, role, ms.mt); err != nil {
			return nil, err
		}

		if md.Data.Type == graph.NodeList {
			ml = co.processList(ml[0])
		}

		for _, v := range ml {
			items = append(items, v)
			m.children = append(m.children, v.ID)
			ms.id++
		}
	}

	return items, nil
}

func (co *Compiler) processList(m Mutate) []Mutate {
	// For SQL databases: use Array flag to control json_to_recordset vs json_to_record
	// The SQL is generated once and processes all elements from the JSON parameter
	if m.IsJSON && co.s.DBType() != "mongodb" {
		m.Array = m.Data.Type == graph.NodeList
		m.Data = m.Data.Children[0]
		return []Mutate{m}
	}

	// MongoDB and inline data use a separate mutation for each element.
	mList := make([]Mutate, 0, len(m.Data.Children))
	for i := range m.Data.Children {
		m1 := m
		m1.Data = m.Data.Children[i]
		m1.expandedRow = i + 1
		m1.Array = m1.Data.Type == graph.NodeList
		m1.ID += int32(i)
		mList = append(mList, m1)
	}
	return mList
}

func (co *Compiler) processDirectives(m *Mutate, data *graph.Node, role string, operation MType) error {
	var filterNode *graph.Node
	var err error

	switch {
	case m.Type == MTConnect, m.Type == MTDisconnect:
		filterNode = data

	case m.Type == MTUpdate && m.Rel.Type == sdata.RelOneToOne:
		if v, ok := data.CMap["where"]; ok {
			filterNode = v
		} else {
			_, ok1 := data.CMap["connect"]
			_, ok2 := data.CMap["disconnect"]
			if !ok1 && ok2 {
				return errors.New("missing argument: where")
			}
		}
	}

	if filterNode != nil {
		st := util.NewStackInf()
		nu := false

		node := &graph.Node{
			Type:     filterNode.Type,
			Children: filterNode.Children,
			CMap:     filterNode.CMap,
		}

		if m.Where.Exp, nu, err = co.compileBaseExpNode(
			"",
			m.Ti,
			st,
			node,
			m.IsJSON); err != nil {
			return err
		}
		if nu && role == "anon" {
			return errUserIDReq
		}
	}

	if m.Rel.Type == sdata.RelRecursive {
		var find string

		if v1, ok := data.CMap["find"]; !ok {
			if operation == MTInsert {
				find = "child"
			} else {
				find = "parent"
			}
		} else {
			find = string(v1.Val)
		}

		switch find {
		case "child", "children":
			m.Rel.Type = sdata.RelOneToOne

		case "parent", "parents":
			if operation == MTInsert {
				return fmt.Errorf("a new '%s' cannot have a parent", m.Key)
			}
			m.Rel.Type = sdata.RelOneToMany
			m.Rel = flipRel(m.Rel)
		}
	}

	return nil
}

func (co *Compiler) addTablesAndColumns(m *Mutate, items []Mutate, data *graph.Node, trv trval) error {
	var err error
	cm := make(map[string]struct{})

	if m.DependsOn == nil {
		m.DependsOn = make(map[int32]struct{})
	}

	switch m.Type {
	case MTInsert:
		// Render columns and values needed to connect current table and the parent table
		// TODO: check if needed
		if m.Rel.Type == sdata.RelOneToOne {
			m.DependsOn[m.ParentID] = struct{}{}
			m.RCols = append(m.RCols, MRColumn{
				Col:  m.Rel.Left.Col,
				VCol: m.Rel.Right.Col,
			})
			cm[m.Rel.Left.Col.Name] = struct{}{}
		}

		// Render columns and values needed by the children of the current level
		// Render child foreign key columns if child-to-parent
		// relationship is one-to-many
		for _, v := range items {
			if v.Rel.Type == sdata.RelOneToMany {
				m.DependsOn[v.ID] = struct{}{}
				m.RCols = append(m.RCols, MRColumn{
					Col:  v.Rel.Right.Col,
					VCol: v.Rel.Left.Col,
				})
				cm[v.Rel.Right.Col.Name] = struct{}{}
			}
		}

	case MTUpdate:
		// For updates, the parent MUST execute before the child
		// if they are linked, so the child can use the parent's ID in its WHERE clause.
		if m.ParentID != -1 {
			m.DependsOn[m.ParentID] = struct{}{}
		}

		if m.Rel.Type == sdata.RelOneToMany {
			m.RCols = append(m.RCols, MRColumn{
				Col:  m.Rel.Left.Col,
				VCol: m.Rel.Right.Col,
			})
			cm[m.Rel.Left.Col.Name] = struct{}{}
		}

	default:
		if m.Rel.Type == sdata.RelOneToOne {
			m.DependsOn[m.ParentID] = struct{}{}
		}

		for i, v := range items {
			if v.Rel.Type == sdata.RelOneToOne {
				if v.DependsOn == nil {
					items[i].DependsOn = make(map[int32]struct{})
				}
				items[i].DependsOn[m.ParentID] = struct{}{}
			}
		}
	}

	if m.Cols, err = co.getColumnsFromData(m, data, trv, cm); err != nil {
		return err
	}

	return nil
}

func (co *Compiler) getColumnsFromData(m *Mutate, data *graph.Node, trv trval, cm map[string]struct{}) ([]MColumn, error) {
	var cols []MColumn

	for k, v := range trv.getPresets(m.Type) {
		k1 := k
		k := co.ParseName(k)

		if _, ok := cm[k]; ok {
			continue
		}

		col, err := m.Ti.GetColumn(k)
		if err != nil {
			return nil, err
		}

		cols = append(cols, MColumn{Col: col, FieldName: k1, Alias: k, Value: v, Set: true})
		cm[k] = struct{}{}
	}

	/*
		for i, col := range m.Ti.Columns {
			k := col.Name

			if _, ok := cm[k]; ok {
				continue
			}

			if _, ok := data.CMap[k]; !ok {
				continue
			}

			if col.Blocked {
				return nil, fmt.Errorf("column blocked: %s", k)
			}

			cols = append(cols, MColumn{Col: m.Ti.Columns[i], FieldName: k})
		}
	*/

	// TODO: This is faster than the above
	// but randomized maps in go make testing harder
	// put this back in once we have integration testing

	for k := range data.CMap {
		k1 := k
		k := co.ParseName(k)

		if _, ok := cm[k]; ok {
			continue
		}

		col, ok := m.Ti.ColumnExists(k)
		if !ok {
			// Object- and list-valued keys are relationship targets or nested
			// shapes: processNestedMutations resolves those and errors on the
			// truly unknown ones. Keyword keys (find/where/connect/disconnect)
			// are consumed by the mutation compiler itself. Everything else is
			// a scalar the caller believes is a column, and silently dropping
			// it loses data — a benchmark insert lost its timestamp this way
			// and only failed two steps later as a NOT NULL constraint — so it
			// now errors exactly like unknown object keys always have.
			node := data.CMap[k1]
			if node != nil && (node.Type == graph.NodeObj || node.Type == graph.NodeList) {
				continue
			}
			if _, keyword := insertTypes[k]; keyword {
				continue
			}
			if _, keyword := updateTypes[k]; keyword {
				continue
			}
			_, err := m.Ti.GetColumn(k)
			return nil, err
		}

		if col.Blocked {
			return nil, fmt.Errorf("column blocked: %s", k)
		}

		cols = append(cols, MColumn{Col: col, FieldName: k1, Alias: k})
	}

	return cols, nil
}

func flipRel(rel sdata.DBRel) sdata.DBRel {
	rc := rel.Right.Col
	rel.Right.Col = rel.Left.Col
	rel.Left.Col = rc
	return rel
}
