package core

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// Require a fixed workspace role. A background owner context cannot recreate
// identity-provider groups or a session-specific role for a different person.
func sharedAccount(ctx context.Context) string {
	if !sourceAccessFixesRole(ctx) || !HasSourceAccessRestriction(ctx) {
		return ""
	}
	vars, _ := ctx.Value(IdentityVarsKey).(map[string]any)
	account, _ := vars["account_id"].(string)
	return account
}

func (gj *graphjinEngine) sharedDatabase(source string) (*dbContext, string) {
	db := gj.databases[source]
	if db == nil || db.dbinfo == nil || db.db == nil || db.qcodeCompiler == nil || db.schema == nil || gj.conf.SetUserID {
		return nil, ""
	}
	src, ok := gj.conf.SourceByName(source)
	if !ok || src.CanonicalKind() != sourcecap.KindDatabase {
		return nil, ""
	}
	access := gj.conf.EffectiveSourceAccess(src)
	var filter string
	if access.NamespaceColumn != "" {
		filter = modeFilters(AccessModeAccount, access, false)[0]
	}
	return db, filter
}

func readScope(db *dbContext, role, account, filter string, u AuditTable) string {
	if u.Mode != "read" || strings.HasPrefix(u.Table, "gj_") || isReservedRoleName(role) {
		return ""
	}
	restricted, ok := db.qcodeCompiler.SharedReadRule(role, u.Schema, u.Table, filter, u.Functions)
	if !ok {
		return ""
	}
	if restricted {
		return "account/" + account
	}
	return "all"
}

// Capture the policy used to execute the actual plan. An empty scope carries
// no evidence, including on older records. Never infer it from today's owner.
func (gj *graphjinEngine) auditReadScopes(ctx context.Context, role string, a *ExecutionAudit) {
	account := sharedAccount(ctx)
	if account == "" {
		return
	}
	for i := range a.Fragments {
		f := &a.Fragments[i]
		if f.Kind != "database" || f.Opaque || f.Failed != 0 {
			continue
		}
		db, filter := gj.sharedDatabase(f.Source)
		if db == nil {
			continue
		}
		f.SchemaKey = strconv.Itoa(db.dbinfo.Hash())
		for j := range f.Uses {
			u := &f.Uses[j]
			scope := readScope(db, role, account, filter, *u)
			// A relationship-only use may not have had a row predicate.
			if scope != "all" && (len(u.Path) == 0 || !slices.ContainsFunc(u.Columns, func(c AuditColumn) bool { return c.Via == "filter" })) {
				continue
			}
			u.Scope = scope
		}
	}
}

// SharedReadIssue identifies the first unmet requirement. Only return these
// details to a creator who can still read the audited data. "unverified" is
// never a permission difference that can be released by the creator.
type SharedReadIssue struct {
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table,omitempty"`
	Column string `json:"column,omitempty"`
}

type sharedReadAudience []context.Context

// WithSharedReadAudience adds an audience check to the caller's own query
// authorization. Only an uncached, single-database base-table read whose
// compiled dependencies are readable by every viewer can run. Supply current
// verified contexts, never client-provided role names. Retain the execution
// audit and check again before releasing the result.
func WithSharedReadAudience(ctx context.Context, viewers ...context.Context) context.Context {
	// Reuse the report restrictions on multi-source plans and directives.
	// Nested restrictions cannot silently replace an earlier one.
	if ctx.Value(reportSourceKey{}) != nil {
		viewers = nil
	}
	return context.WithValue(ctx, reportSourceKey{}, sharedReadAudience(slices.Clone(viewers)))
}

func (s *gstate) audienceRead(ctx context.Context, viewers sharedReadAudience) bool {
	account := sharedAccount(ctx)
	if account == "" || len(viewers) == 0 || !s.baseTableRead(ctx) {
		return false
	}
	f, partial := describePlan(s.getTargetDBCtx().name, "database", s.qcode(), nil)
	if partial || f.Opaque {
		return false
	}
	a := ExecutionAudit{Operation: "query", Fragments: []AuditFragment{f}}
	s.gj.auditReadScopes(ctx, s.role, &a)
	for _, viewer := range viewers {
		if viewer == nil || viewer.Err() != nil || sharedAccount(viewer) != account ||
			!SourceAccessStillCurrent(viewer) || s.gj.sharedReadCheck(viewer, false)(a.Fragments) != nil {
			return false
		}
	}
	return true
}

// CanReadSharedAudit checks a compact dependency set under a current grant.
func (g *GraphJin) CanReadSharedAudit(ctx context.Context, fragments []AuditFragment, publish bool) bool {
	return g.SharedReadCheck(ctx, publish)(fragments) == nil
}

// SharedReadCheck resolves a single request's principal once. The caller
// must recheck both grants before delivery. Only publication probes base
// relations, and each table needs one probe even across many replies.
func (g *GraphJin) SharedReadCheck(ctx context.Context, publish bool) func([]AuditFragment) *SharedReadIssue {
	gj, err := g.getEngine()
	if err != nil {
		return func([]AuditFragment) *SharedReadIssue { return &SharedReadIssue{Kind: "unverified"} }
	}
	return gj.sharedReadCheck(ctx, publish)
}

func (gj *graphjinEngine) sharedReadCheck(ctx context.Context, publish bool) func([]AuditFragment) *SharedReadIssue {
	unknown := func([]AuditFragment) *SharedReadIssue { return &SharedReadIssue{Kind: "unverified"} }
	account := sharedAccount(ctx)
	if gj.conf.SetUserID || account == "" {
		return unknown
	}
	v := gj.metadataVisibility(ctx)
	if _, known := gj.roleByName(v.role); !known || !v.allowed || isReservedRoleName(v.role) {
		return unknown
	}
	var verified map[[3]string]bool
	return func(fragments []AuditFragment) *SharedReadIssue {
		for _, f := range fragments {
			if f.Kind != "database" || f.Opaque || f.Failed != 0 || len(f.Uses) == 0 {
				return unknown(nil)
			}
			db, filter := gj.sharedDatabase(f.Source)
			if db == nil || f.SchemaKey != strconv.Itoa(db.dbinfo.Hash()) {
				return unknown(nil)
			}
			if !SourceAccessAllowed(ctx, f.Source, false) {
				return &SharedReadIssue{Kind: "source", Source: f.Source}
			}
			for _, u := range f.Uses {
				if u.Mode != "read" || (u.Scope != "all" && u.Scope != "account/"+account) {
					return unknown(nil)
				}
				t, err := db.schema.Find(u.Schema, u.Table)
				if err != nil || t.Name != u.Table || t.Schema != u.Schema || t.Type != "" || t.Database != "" && t.Database != f.Source {
					return unknown(nil)
				}
				key := [3]string{f.Source, u.Schema, u.Table}
				if publish && !verified[key] {
					if !db.baseRelation(ctx, t) {
						return unknown(nil)
					}
					if verified == nil {
						verified = make(map[[3]string]bool)
					}
					verified[key] = true
				}
				issue := SharedReadIssue{Kind: "table", Source: f.Source, Schema: u.Schema, Table: u.Table}
				if !v.table(f.Source, t) {
					return &issue
				}
				scope := readScope(db, v.role, account, filter, u)
				if scope == "" || (scope != "all" && u.Scope != scope) {
					issue.Kind = "rule"
					return &issue
				}
				for _, c := range u.Columns {
					col, e := t.GetColumn(c.Name)
					if e != nil || col.Name != c.Name {
						return unknown(nil)
					}
					if !v.column(f.Source, t, col) {
						issue.Kind, issue.Column = "column", c.Name
						return &issue
					}
				}
			}
		}
		return nil
	}
}

// DBTable.Type alone cannot distinguish discovered views from ordinary tables.
func (db *dbContext) baseRelation(ctx context.Context, t sdata.DBTable) bool {
	return db.baseRelationIn(ctx, t, nil)
}

func (db *dbContext) baseRelationIn(ctx context.Context, t sdata.DBTable, tx *sql.Tx) bool {
	var executor interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	} = db.db
	if tx != nil {
		executor = tx
	}
	query := func(ctx context.Context, statement string, args ...any) rowScanner {
		return databaseQueryRow(ctx, executor, statement, args...)
	}
	var one int
	switch db.dbtype {
	case "sqlite", "sqlite3":
		return t.SQLSchema() == "main" && query(ctx, `SELECT 1 FROM pragma_table_list WHERE schema='main' AND name=? AND type='table'`, t.SQLName()).Scan(&one) == nil
	case "postgres", "postgresql":
		return query(ctx, `SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON c.relnamespace=n.oid WHERE n.nspname=$1 AND c.relname=$2 AND c.relkind IN ('r','p') AND NOT c.relrowsecurity`, t.SQLSchema(), t.SQLName()).Scan(&one) == nil
	case "mysql", "mariadb":
		return query(ctx, `SELECT 1 FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'`, t.SQLSchema(), t.SQLName()).Scan(&one) == nil
	case "mssql":
		return query(ctx, `SELECT 1 FROM sys.tables t JOIN sys.schemas s ON s.schema_id=t.schema_id WHERE s.name=@p1 AND t.name=@p2`, t.SQLSchema(), t.SQLName()).Scan(&one) == nil
	case "oracle":
		return query(ctx, `SELECT 1 FROM all_tables WHERE owner=:1 AND table_name=:2 AND temporary='N'`, strings.ToUpper(t.SQLSchema()), strings.ToUpper(t.SQLName())).Scan(&one) == nil
	case "snowflake", "bigquery":
		return query(ctx, `SELECT 1 FROM information_schema.tables WHERE table_schema=? AND table_name=? AND table_type='BASE TABLE'`, t.SQLSchema(), t.SQLName()).Scan(&one) == nil
	case "redshift":
		return query(ctx, `SELECT 1 FROM svv_all_tables WHERE database_name=? AND schema_name=? AND table_name=? AND table_type='TABLE'`, db.dbinfo.Name, t.SQLSchema(), t.SQLName()).Scan(&one) == nil
	}
	return false
}
