package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

type sourceAccessKey struct{}

type sourceAccessScope struct {
	sources   map[string]bool
	fixedRole bool
	current   func(context.Context) bool
}

// RequestAccess carries a verified account's current policy into the compiler.
// Role selects a configured compiler role. An empty role preserves the caller's
// existing role and identity-query behavior. A nil Sources map inherits source
// access. An empty map denies it. Each entry enables reads and a true value
// also enables writes permitted by the compiler. The current revision is checked
// before query execution and before releasing buffered results.
type RequestAccess struct {
	Role    string
	Sources map[string]bool
	Version string
	Current func(context.Context, string) bool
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
	return context.WithValue(ctx, sourceAccessKey{}, sourceAccessScope{allowed, access.Role != "", check})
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
	if ctx == nil || ctx.Value(sourceAccessKey{}) == nil || qc == nil {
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
		if !SourceAccessAllowed(ctx, source, write) {
			return fmt.Errorf("source %q is unavailable for this operation in the selected account", source)
		}
		return nil
	}
	checkRelation := func(rel sdata.DBRel) error {
		if err := check(rel.Left.Ti, false); err != nil {
			return err
		}
		return check(rel.Right.Ti, false)
	}
	var checkExpression func(*qcode.Exp) error
	checkExpression = func(exp *qcode.Exp) error {
		if exp == nil {
			return nil
		}
		for _, path := range [][]sdata.DBRel{exp.RelPath, exp.Right.RelPath} {
			for _, rel := range path {
				if err := checkRelation(rel); err != nil {
					return err
				}
			}
		}
		for _, join := range exp.Joins {
			if err := checkRelation(join.Rel); err != nil {
				return err
			}
			if err := checkExpression(join.Filter); err != nil {
				return err
			}
		}
		for _, child := range exp.Children {
			if err := checkExpression(child); err != nil {
				return err
			}
		}
		for _, arm := range exp.CaseArms {
			if err := checkExpression(arm.When); err != nil {
				return err
			}
			if err := checkExpression(arm.Then); err != nil {
				return err
			}
		}
		return checkExpression(exp.Else)
	}
	for i := range qc.Selects {
		sel := &qc.Selects[i]
		if sel.Ti.Type == "remote" {
			key := sel.Table
			if sel.ParentID >= 0 {
				key += qc.Selects[sel.ParentID].Table
			}
			source, write := gj.remoteRequestSource(key)
			if !SourceAccessAllowed(ctx, source, write) {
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
			if err := checkRelation(join.Rel); err != nil {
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
		if err := check(m.Ti, true); err != nil {
			return err
		}
		if err := checkExpression(m.Where.Exp); err != nil {
			return err
		}
	}

	return nil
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
		source, write := gj.remoteRequestSource(table.Name)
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
