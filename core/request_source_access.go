package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

var errUnavailableSourceTable = errors.New("table not found in the selected account")

type sourceAccessKey struct{}

type sourceAccessTransactionKey struct{ db *sql.DB }

func withSourceAccessTransaction(ctx context.Context, db *sql.DB, tx *sql.Tx) context.Context {
	return context.WithValue(ctx, sourceAccessTransactionKey{db}, tx)
}

// SourceAccessTransaction lets a RequestAccess.Current callback reuse the
// active transaction when its policy tables use the same connection pool.
func SourceAccessTransaction(ctx context.Context, db *sql.DB) *sql.Tx {
	tx, _ := ctx.Value(sourceAccessTransactionKey{db}).(*sql.Tx)
	return tx
}

type sourceAccessScope struct {
	sources        map[string]bool
	version        string
	fixedRole      bool
	roles          map[string]struct{}
	managementRole string
	current        func(context.Context) bool
}

// RequestAccess carries a verified account's current policy into the compiler.
// Role selects a configured compiler role. An empty role preserves the caller's
// existing role and identity-query behavior. A nil Sources map inherits source
// access. An empty map denies it. Each entry enables reads and a true value
// also enables writes permitted by the compiler. The current revision is checked
// before query execution and before releasing buffered results.
type RequestAccess struct {
	Role string
	// AllowedRoles bounds identity claims and role-query results when role
	// selection is delegated. A nil list leaves selection unchanged.
	AllowedRoles []string
	// ManagementRole is verified by the service and applies only to the
	// compiler's installation configuration and health roots.
	ManagementRole string
	Sources        map[string]bool
	Version        string
	Current        func(context.Context, string) bool
}

func WithRequestAccess(ctx context.Context, access RequestAccess) context.Context {
	if access.Role != "" {
		ctx = context.WithValue(ctx, UserRoleKey, access.Role)
		ctx = context.WithValue(ctx, IdentityRolesKey, []string{access.Role})
	}
	var check func(context.Context) bool
	if access.Current != nil {
		check = func(ctx context.Context) bool { return access.Current(ctx, access.Version) }
	}
	var allowed map[string]bool
	if access.Sources != nil {
		allowed = make(map[string]bool, len(access.Sources))
		for source, write := range access.Sources {
			allowed[strings.ToLower(source)] = write
		}
	}
	var roles map[string]struct{}
	if access.AllowedRoles != nil {
		roles = make(map[string]struct{}, len(access.AllowedRoles))
		for _, role := range access.AllowedRoles {
			roles[strings.ToLower(role)] = struct{}{}
		}
	}
	return context.WithValue(ctx, sourceAccessKey{}, sourceAccessScope{version: access.Version, sources: allowed, fixedRole: access.Role != "", roles: roles, managementRole: access.ManagementRole, current: check})
}

func installationManagementRoot(name string) bool {
	switch name {
	case "gj_config", "gj_security", "gj_runtime":
		return true
	default:
		return false
	}
}

func (s *gstate) requestManagementRole(ctx context.Context) string {
	role := requestSourceScope(ctx).managementRole
	if role == "" {
		return ""
	}
	op, err := s.parsedOperation()
	if err != nil || len(op.Fields) == 0 || op.Type == graph.OpSub {
		return ""
	}
	for _, field := range op.Fields {
		if field.ParentID == -1 && !installationManagementRoot(field.Name) {
			return ""
		}
		if field.ParentID != -1 && len(field.Children) != 0 {
			return ""
		}
	}
	return role
}

func requestDataRoleAllowed(ctx context.Context, role string) bool {
	roles := requestSourceScope(ctx).roles
	if roles == nil {
		return true
	}
	for name := range strings.SplitSeq(role, "+") {
		if _, allowed := roles[strings.ToLower(name)]; !allowed {
			return false
		}
	}
	return true
}

// Resolve the same verified role for metadata that source execution uses.
// A scoped request cannot expose schema through an unauthorized identity role.
func (gj *graphjinEngine) metadataRequestRole(ctx context.Context) (string, bool) {
	role, trusted := gj.initialRequestRole(ctx)
	if trusted {
		return role, true
	}
	if !SourceAccessStillCurrent(ctx) {
		return "", false
	}
	if requestSourceScope(ctx).roles != nil && role == "user" && gj.abacEnabled && !sourceAccessFixesRole(ctx) {
		resolved, _, err := gj.executeRoleQuery(ctx, nil, nil, nil)
		if err != nil {
			return "", false
		}
		role = resolved
	}
	return role, requestDataRoleAllowed(ctx, role)
}

// RequestDataRoleAvailable checks whether the current caller can resolve a
// data role for discovery. Table and operation policies are checked separately.
func (g *GraphJin) RequestDataRoleAvailable(ctx context.Context) (bool, error) {
	gj, err := g.getEngine()
	if err != nil {
		return false, err
	}
	_, ok := gj.metadataRequestRole(ctx)
	return ok, nil
}

func sourceAccessFixesRole(ctx context.Context) bool {
	return requestSourceScope(ctx).fixedRole
}

func HasSourceAccessRestriction(ctx context.Context) bool {
	return requestSourceScope(ctx).sources != nil
}

func requestSourceScope(ctx context.Context) sourceAccessScope {
	if ctx == nil {
		return sourceAccessScope{}
	}
	scope, _ := ctx.Value(sourceAccessKey{}).(sourceAccessScope)
	return scope
}

func SourceAccessAllowed(ctx context.Context, source string, write bool) bool {
	sources := requestSourceScope(ctx).sources
	if sources == nil {
		return true
	}
	allowed, ok := sources[strings.ToLower(source)]
	return ok && (!write || allowed)
}

// SourceAccessStillCurrent reports whether a verified source scope is still
// current before sending a result to its caller.
func SourceAccessStillCurrent(ctx context.Context) bool {
	current := requestSourceScope(ctx).current
	return current == nil || current(ctx)
}

func scopedMetadataOnly(table string) bool {
	switch table {
	case "gj_databases", "gj_tables", "gj_columns", "gj_indexes", "gj_functions", "gj_relationships":
		return true
	default:
		return false
	}
}

func (gj *graphjinEngine) checkRequestSources(ctx context.Context, database string, qc *qcode.QCode) error {
	if ctx == nil || qc == nil {
		return nil
	}
	if err := gj.authorizeRequestSources(ctx, database, qc); err != nil {
		return err
	}
	// Apply the same per-request policy to single, parallel, prepared and
	// nested reads. Never bake the caller's measures into a cached plan.
	if p, ok := ctx.Value(measureDimensionsKey{}).(measurePolicy); ok {
		if database == "" {
			database = gj.defaultDB
		}
		return checkMeasureDimensions(p, database, qc)
	}
	return nil
}

func (gj *graphjinEngine) authorizeRequestSources(ctx context.Context, database string, qc *qcode.QCode) error {
	if ctx.Value(sourceAccessKey{}) == nil {
		return nil
	}
	// Reserved access belongs to an embedding's verified internal store
	// operations. Scoped callers cannot select a reserved role.
	if _, trusted := gj.initialRequestRole(ctx); trusted {
		return nil
	}
	if !SourceAccessStillCurrent(ctx) {
		return fmt.Errorf("account source access changed; retry with current access")
	}
	if !HasSourceAccessRestriction(ctx) {
		return nil
	}
	// API writes already pass through AuthorizeOpenAPIOperation with their
	// owning source. Their synthetic table is mounted on the default DB.
	if qc.SType == qcode.QTOpenAPICall {
		return nil
	}
	check := func(table sdata.DBTable, write bool) error {
		if scopedMetadataOnly(table.Name) {
			return fmt.Errorf("use the account catalog to inspect available sources")
		}
		if table.Name == "" || table.Type == "managed" {
			return nil
		}
		source := table.Database
		if source == "" {
			source = database
		}
		if source == "" {
			source = gj.defaultDB
		}
		// The engine's system roots have their own permission boundary.
		if strings.HasPrefix(table.Name, "gj_") {
			if _, declared := gj.conf.SourceByName(source); !declared {
				return nil
			}
		}
		if !SourceAccessAllowed(ctx, source, false) {
			return errUnavailableSourceTable
		}
		if write && !SourceAccessAllowed(ctx, source, true) {
			return fmt.Errorf("source %q is unavailable for this operation in the selected account", source)
		}
		return nil
	}
	checkRelation := func(rel *sdata.DBRel) error {
		if err := check(rel.Left.Ti, false); err != nil {
			return err
		}
		return check(rel.Right.Ti, false)
	}
	checkExpression := func(exp *qcode.Exp) error {
		return walkSourceExpression(exp, checkRelation, nil)
	}
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.Ti.Type == "remote" {
			key := sel.Table
			if sel.ParentID >= 0 {
				key += qc.Selects[sel.ParentID].Table
			}
			source, write := gj.remoteRequestSource(key)
			if !SourceAccessAllowed(ctx, source, false) {
				return errUnavailableSourceTable
			}
			if write && !SourceAccessAllowed(ctx, source, true) {
				return fmt.Errorf("external source is unavailable in the selected account")
			}
			continue
		}
		if err := check(sel.Ti, qc.Type == qcode.QTMutation && sel.ParentID == -1); err != nil {
			return err
		}
		if err := checkExpression(sel.Where.Exp); err != nil {
			return err
		}
		for _, join := range sel.Joins {
			if err := checkRelation(&join.Rel); err != nil {
				return err
			}
			if err := checkExpression(join.Filter); err != nil {
				return err
			}
		}
		for _, field := range sel.Fields {
			if err := checkExpression(field.FieldFilter.Exp); err != nil {
				return err
			}
			for _, arg := range field.Args {
				if err := checkExpression(arg.Expr); err != nil {
					return err
				}
			}
		}
	}
	for _, m := range qc.Mutates {
		if err := check(m.Ti, m.WritesTable); err != nil {
			return err
		}
		if err := checkExpression(m.Where.Exp); err != nil {
			return err
		}
	}

	return nil
}

// walkSourceExpression keeps authorization and execution auditing in sync for
// relationships that appear only inside predicates or scalar expressions.
func walkSourceExpression(exp *qcode.Exp, checkRelation func(*sdata.DBRel) error, visit func(*qcode.Exp)) error {
	if exp == nil {
		return nil
	}
	for _, path := range [][]sdata.DBRel{exp.RelPath, exp.Right.RelPath} {
		for i := range path {
			if err := checkRelation(&path[i]); err != nil {
				return err
			}
		}
	}
	for i := range exp.Joins {
		join := &exp.Joins[i]
		if err := checkRelation(&join.Rel); err != nil {
			return err
		}
		if err := walkSourceExpression(join.Filter, checkRelation, visit); err != nil {
			return err
		}
	}
	if visit != nil {
		visit(exp)
	}
	for _, child := range exp.Children {
		if err := walkSourceExpression(child, checkRelation, visit); err != nil {
			return err
		}
	}
	for _, arm := range exp.CaseArms {
		if err := walkSourceExpression(arm.When, checkRelation, visit); err != nil {
			return err
		}
		if err := walkSourceExpression(arm.Then, checkRelation, visit); err != nil {
			return err
		}
	}
	return walkSourceExpression(exp.Else, checkRelation, visit)
}

func (gj *graphjinEngine) remoteRequestSource(key string) (string, bool) {
	switch bridge := gj.rmap[key].Fn.(type) {
	case *openapiBridge:
		if bridge.op != nil {
			return bridge.op.SourceName, bridge.op.Method != "GET"
		}
	case *filesystemBridge:
		return bridge.name, false
	}
	return "", false
}

func (gj *graphjinEngine) requestTableSourceVisible(ctx context.Context, database string, table sdata.DBTable) bool {
	if !HasSourceAccessRestriction(ctx) {
		return true
	}
	if table.Type == "remote" {
		source, write := gj.remoteRequestSource(table.Name + table.PrimaryCol.FKeyTable)
		return SourceAccessAllowed(ctx, source, write)
	}
	if table.Database != "" {
		database = table.Database
	}
	if database == "" {
		database = gj.defaultDB
	}
	if _, declared := gj.conf.SourceByName(database); !declared && strings.HasPrefix(table.Name, "gj_") {
		return !scopedMetadataOnly(table.Name)
	}
	return SourceAccessAllowed(ctx, database, false)
}

// A single resolved compiler role is used for a complete discovery response.
type metadataVisibility struct {
	gj      *graphjinEngine
	ctx     context.Context
	role    string
	allowed bool
}

func (gj *graphjinEngine) metadataVisibility(ctx context.Context) metadataVisibility {
	role, allowed := gj.metadataRequestRole(ctx)
	return metadataVisibility{gj, ctx, role, allowed}
}

// DiscoveryRole returns the compiler's current data role for caller-facing
// metadata, including a permitted result from the identity role query.
func (g *GraphJin) DiscoveryRole(ctx context.Context) (string, bool) {
	gj, err := g.getEngine()
	if err != nil {
		return "", false
	}
	return gj.metadataRequestRole(ctx)
}

func (v metadataVisibility) table(database string, table sdata.DBTable) bool {
	if !v.allowed || table.Blocked || !v.gj.requestTableSourceVisible(v.ctx, database, table) {
		return false
	}
	if table.Type == "remote" {
		parent := table.PrimaryCol.FKeyTable
		if parent != "" && !v.foreignKey(database, table.PrimaryCol) {
			return false
		}
		if bridge, ok := v.gj.rmap[table.Name+parent].Fn.(*openapiBridge); ok {
			return v.gj.conf.authorizeOpenAPIOperation(v.ctx, bridge.op, v.role).Allowed
		}
	}
	db := v.gj.databases[database]
	return db == nil || db.qcodeCompiler == nil || !db.qcodeCompiler.TableHidden(v.role, table)
}

func (v metadataVisibility) column(database string, table sdata.DBTable, column sdata.DBColumn) bool {
	db := v.gj.databases[database]
	return !column.Blocked && (db == nil || db.qcodeCompiler == nil || db.qcodeCompiler.ReadColumnVisible(v.role, table, column))
}

func (v metadataVisibility) foreignKey(database string, column sdata.DBColumn) bool {
	if column.FKeyDatabase != "" {
		database = column.FKeyDatabase
	}
	db := v.gj.databases[database]
	if db == nil || db.schema == nil {
		return false
	}
	schema := column.FKeySchema
	if schema == "" && column.FKeyDatabase == "" {
		schema = column.Schema
	}
	target, err := db.schema.Find(schema, column.FKeyTable)
	if err != nil || !v.table(database, target) {
		return false
	}
	col, err := target.GetColumn(column.FKeyCol)
	return err == nil && v.column(database, target, col)
}

// RequiresAccountRead checks the actual compiled table policy for the
// generated account predicate. This is a prerequisite for an isolated
// report, never a substitute for authorizing the read.
func (g *GraphJin) RequiresAccountRead(database, schema, table, role string) bool {
	gj, err := g.getEngine()
	if err != nil || role == "" || isReservedRoleName(role) {
		return false
	}
	db, filter := gj.sharedDatabase(database)
	return db != nil && db.qcodeCompiler.RequiresReadFilter(role, schema, table, filter)
}
