package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

var (
	decPrefix   = []byte(`__gj-enc:`)
	ErrNotFound = errors.New("not found in prepared statements")
)

type OpType int

const (
	OpUnknown OpType = iota
	OpQuery
	OpSubscription
	OpMutation
)

func (gj *graphjinEngine) getIntroResult() (data json.RawMessage, err error) {
	var ok bool
	if data, ok = gj.cache.Get("_intro"); ok {
		return
	}
	if data, err = gj.introQuery(); err != nil {
		return
	}
	gj.cache.Set("_intro", data)
	return
}

func (gj *graphjinEngine) executeRoleQuery(c context.Context,
	conn *sql.Conn,
	vmap map[string]json.RawMessage,
	rc *RequestConfig,
) (role string, trustedReservedRole bool, err error) {
	if c.Value(UserIDKey) == nil {
		role = "anon"
		return
	}
	if requestSourceScope(c).roles != nil {
		// A label that delegates role selection uses verified identity.
		// Operation variables cannot choose the row used to assign a role.
		vmap = nil
		if rc != nil {
			rc = &RequestConfig{Tx: rc.Tx}
		}
	}

	pdb := gj.primaryDB()
	if pdb == nil || pdb.db == nil || pdb.psqlCompiler == nil {
		err = errors.New("roles_query: primary database not initialized")
		return
	}

	needsConn := conn == nil && (rc == nil || rc.Tx == nil)
	if needsConn {
		c1, span := gj.spanStart(c, "Get Connection")
		defer span.End()

		err = retryOperation(c1, func() (err1 error) {
			conn, err1 = pdb.db.Conn(c1)
			return
		})
		if err != nil {
			span.Error(err)
			return
		}
		defer conn.Close() //nolint:errcheck
	}
	if conn == nil && (rc == nil || rc.Tx == nil) {
		err = errors.New("roles_query: database connection not initialized")
		return
	}

	c1, span := gj.spanStart(c, "Execute Role Query")
	defer span.End()

	if gj.roleQueryMode == roleQueryGraphQL {
		role, err = gj.executeGraphQLRoleQuery(c1, conn, vmap, rc)
		if err != nil {
			span.Error(err)
			return
		}
		role, trustedReservedRole = gj.requestRoleOrDefault(c, role, "user")
		span.SetAttributesString(StringAttr{"role", role})
		return
	}

	ar, err := gj.argList(c,
		gj.roleStatementMetadata,
		vmap,
		rc,
		false,
		pdb.psqlCompiler)
	if err != nil {
		span.Error(err)
		return
	}

	roleQuery, roleArgs, err := prepareQueryArgsForDB(pdb.dbtype, gj.roleStatement, ar.values)
	if err != nil {
		span.Error(err)
		return
	}

	if gj.conf.roleUnionEnabled() {
		role, err = gj.scanRoleUnionRow(c1, pdb.dbtype, conn, rc, roleQuery, roleArgs)
	} else {
		err = retryOperationForDB(c1, pdb.dbtype, func() error {
			var row rowScanner
			if rc != nil && rc.Tx != nil {
				row = databaseQueryRow(c1, rc.Tx, roleQuery, roleArgs...)
			} else {
				row = databaseQueryRow(c1, conn, roleQuery, roleArgs...)
			}
			return row.Scan(&role)
		})
	}
	if err != nil {
		span.Error(err)
		return
	}

	role, trustedReservedRole = gj.requestRoleOrDefault(c, role, "user")
	span.SetAttributesString(StringAttr{"role", role})
	return
}

// scanRoleUnionRow runs the union mode role statement. Each column reports
// whether one role matched. No row means the user is unknown (anon); a row
// without any match means the default authenticated role (user).
func (gj *graphjinEngine) scanRoleUnionRow(
	c context.Context,
	dbType string,
	conn *sql.Conn,
	rc *RequestConfig,
	query string,
	args []interface{},
) (string, error) {
	cols := len(gj.roleUnionRoles)
	if cols == 0 {
		cols = 1
	}
	flags := make([]sql.NullInt64, cols)
	dest := make([]interface{}, cols)
	for i := range flags {
		dest[i] = &flags[i]
	}

	found := true
	err := retryOperationForDB(c, dbType, func() error {
		var row rowScanner
		if rc != nil && rc.Tx != nil {
			row = databaseQueryRow(c, rc.Tx, query, args...)
		} else {
			row = databaseQueryRow(c, conn, query, args...)
		}
		err := row.Scan(dest...)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if !found {
		return "anon", nil
	}

	var matched []string
	for i, name := range gj.roleUnionRoles {
		if flags[i].Valid && flags[i].Int64 == 1 {
			matched = append(matched, name)
		}
	}
	if key := gj.unionRoleKey(matched); key != "" {
		return key, nil
	}
	return "user", nil
}

// Returns the operation type for the query result
func (r *Result) Operation() OpType {
	switch r.operation {
	case qcode.QTQuery:
		return OpQuery

	case qcode.QTMutation, qcode.QTInsert, qcode.QTUpdate, qcode.QTUpsert, qcode.QTDelete:
		return OpMutation

	default:
		return -1
	}
}

// Returns the namespace for the query result
func (r *Result) Namespace() string {
	return r.namespace
}

// Returns the operation name for the query result
func (r *Result) OperationName() string {
	return r.operation.String()
}

// Returns the query name for the query result
func (r *Result) QueryName() string {
	return r.name
}

// Returns the role used to execute the query
func (r *Result) Role() string {
	return r.role
}

// SubscriptionCursors returns the server-side cursor checkpoints advanced by a
// subscription result, keyed by the GraphQL cursor variable name.
func (r *Result) SubscriptionCursors() map[string]string {
	if r == nil || len(r.subCursors) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.subCursors))
	for k, v := range r.subCursors {
		out[k] = v
	}
	return out
}

// Returns the SQL query string for the query result
func (r *Result) SQL() string {
	return r.sql
}

// Returns the cache control header value for the query result
func (r *Result) CacheControl() string {
	return r.cacheControl
}

// CacheHit returns true if the response was served from cache
func (r *Result) CacheHit() bool {
	return r.cacheHit
}

// debugLogStmt logs the query statement for debugging
func (s *gstate) debugLogStmt() {
	st := s.cs.st

	if st.qc == nil {
		return
	}

	for _, sel := range st.qc.Selects {
		if sel.SkipRender == qcode.SkipTypeUserNeeded {
			s.gj.log.Printf("Field skipped, requires $user_id or table not added to anon role: %s", sel.FieldName)
		}
		if sel.SkipRender == qcode.SkipTypeBlocked {
			s.gj.log.Printf("Field skipped, blocked: %s", sel.FieldName)
		}
	}
}

// Starts tracing with the given name
func (gj *graphjinEngine) spanStart(c context.Context, name string) (context.Context, Spaner) {
	return gj.trace.Start(c, name)
}

// Retry operation with the default policy.
func retryOperation(c context.Context, fn func() error) (err error) {
	return retryOperationWithPolicy(c, defaultRetryPolicy, fn)
}
