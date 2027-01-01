package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

// ErrAtomicChangeSetUnavailable means GraphJin could not guarantee one transaction.
var ErrAtomicChangeSetUnavailable = errors.New("atomic change set requires transactional mutations on one source")

// atomicChangeSetSource checks the driver and deployment. Each root is
// validated separately before execution.
func atomicChangeSetSource(db *dbContext) bool {
	if db == nil || db.db == nil || db.nano != nil {
		return false
	}
	switch db.dbtype {
	case "sqlite", "postgres", "mysql", "mariadb", "mssql", "oracle", "bigquery", "snowflake":
		return true
	case "redshift":
		return db.dbinfo.Version != 1
	case "mongodb":
		return !db.singleDocumentRevisions
	default:
		return false
	}
}

type changeSetStep struct {
	name string
	s    *gstate
}

func (s *gstate) planChangeSetRoots(ctx context.Context, atomic bool) ([]*changeSetStep, *dbContext, error) {
	var steps []*changeSetStep
	var db *dbContext
	seen := make(map[string]bool)
	for i, field := range s.r.document.Fields {
		if field.ParentID != -1 {
			continue
		}
		name := field.Alias
		if name == "" {
			name = field.Name
		}
		if seen[name] || field.Type == graph.FieldKeyword {
			return nil, nil, fmt.Errorf("invalid or duplicate change set root %q", name)
		}
		seen[name] = true
		part, err := s.databaseOperation([]int32{int32(i)})
		if err != nil {
			return nil, nil, err
		}
		req := s.r
		req.document = part
		state, err := newGState(ctx, s.gj, req)
		if err != nil {
			return nil, nil, err
		}
		if err := state.routeOperation(); err != nil {
			return nil, nil, err
		}
		target := state.getTargetDBCtx()
		explicit, err := qcode.DatabaseDirective(field.Directives)
		if err != nil {
			return nil, nil, err
		}
		if target == nil || explicit != "" && explicit != target.name {
			return nil, nil, errUnavailableSourceTable
		}
		// An embedding can authorize its private store independently of the
		// caller's business sources. Each root still compiles against that
		// reserved role's table rules. Recovery always checks source grants.
		private := atomic && s.trustedReservedRole && state.trustedReservedRole
		if !private && !SourceAccessAllowed(ctx, target.name, true) {
			return nil, nil, errUnavailableSourceTable
		}
		if atomic && db != nil && db != target {
			return nil, nil, errCrossDatabaseTx
		}
		db = target
		steps = append(steps, &changeSetStep{name: name, s: &state})
	}
	if len(steps) == 0 || atomic && !atomicChangeSetSource(db) {
		return nil, nil, ErrAtomicChangeSetUnavailable
	}
	return steps, db, nil
}

func (step *changeSetStep) prepare(ctx context.Context, db *dbContext, tx *sql.Tx) error {
	s := step.s
	rc := cloneRequestConfig(s.r.requestconfig)
	if rc == nil {
		rc = &RequestConfig{}
	}
	rc.Tx, s.r.requestconfig = tx, rc
	if err := s.compileAndAuthorize(ctx); err != nil {
		return err
	}
	qc := s.qcode()
	if qc == nil || qc.Type != qcode.QTMutation || len(qc.Mutates) == 0 || qc.Remotes != 0 ||
		countDatabaseJoins(qc) != 0 || qc.SType == qcode.QTOpenAPICall || len(qc.HasuraMutations) != 0 {
		return ErrAtomicChangeSetUnavailable
	}
	if warehouseMutationJournal(db.dbtype) && s.cs.st.revision == nil && s.cs.st.match == nil {
		return fmt.Errorf("%w: warehouse change sets require guarded writes", ErrAtomicChangeSetUnavailable)
	}
	if handler := s.gj.managedMutationHandlers[db.name]; handler != nil {
		for _, name := range handler.ManagedMutationTables() {
			for _, id := range qc.Roots {
				if strings.EqualFold(name, qc.Selects[id].Ti.Name) {
					return ErrAtomicChangeSetUnavailable
				}
			}
		}
	}
	for _, sel := range qc.Selects {
		if sel.Ti.Type == "managed" {
			return ErrAtomicChangeSetUnavailable
		}
	}
	if err := s.readOnlyDatabaseMutationError(true); err != nil {
		return err
	}
	if table, ok := s.readOnlyMutationRoot(); ok {
		return fmt.Errorf("table %s is read-only", table)
	}
	s.setDefaultVars()
	if err := s.validateDatabaseInputs(qc); err != nil {
		return err
	}
	writes := false
	for _, m := range qc.Mutates {
		if !m.WritesTable {
			continue
		}
		writes = true
		if m.Ti.Type != "" || m.Ti.Func.Name != "" {
			return ErrAtomicChangeSetUnavailable
		}
		if tx != nil && (db.dbtype == "mysql" || db.dbtype == "mariadb") {
			if err := requireInnoDB(ctx, tx, m.Ti); err != nil {
				return err
			}
		}
	}
	if !writes {
		return ErrAtomicChangeSetUnavailable
	}
	if s.cs.st.match == nil && s.cs.st.revision == nil {
		if _, err := s.argList(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *gstate) runAtomicChangeSet(ctx context.Context) (err error) {
	var tx *sql.Tx
	if rc := s.r.requestconfig; rc != nil {
		if len(rc.Vars) != 0 {
			return ErrAtomicChangeSetUnavailable
		}
		tx = rc.Tx
		if tx != nil {
			// A private store can add work to its managed transaction. The
			// trusted caller owns source selection, isolation and rollback.
			if _, managed := cacheTransactions.Load(tx); !managed || !s.trustedReservedRole {
				return ErrAtomicChangeSetUnavailable
			}
		}
	}
	if s.gj.abacEnabled && !s.trustedReservedRole && !sourceAccessFixesRole(ctx) {
		return fmt.Errorf("%w: requires a fixed request role", ErrAtomicChangeSetUnavailable)
	}
	if ctx.Value(reportSourceKey{}) != nil {
		return errReportRead
	}
	journal, observing := ctx.Value(operationJournalKey{}).(operationJournal)
	if observing && (tx != nil || !journal.guardedMatch || journal.query != string(s.r.query) || journal.mutation == nil) {
		return ErrAtomicChangeSetUnavailable
	}
	steps, db, err := s.planChangeSetRoots(ctx, true)
	if err != nil {
		return err
	}
	checks, _ := ctx.Value(actionChecksKey{}).([]MutationCheck)
	if len(checks) != 0 && !transactionalActionChecks(db) {
		return fmt.Errorf("%w: this driver cannot check action invariants", ErrAtomicChangeSetUnavailable)
	}
	s.database = db.name
	if record := s.startAudit(ctx); record != nil {
		defer func() {
			s.audit.Failed = err != nil
			s.audit.Partial = s.audit.Partial || len(s.audit.Fragments) == 0
			record(ctx, *s.audit)
		}()
	}
	execute := func(ctx context.Context, pool *sql.DB, tx *sql.Tx) (*Result, error) {
		if pool != db.db || tx == nil {
			return nil, ErrAtomicChangeSetUnavailable
		}
		ctx = context.WithValue(WithoutDataCache(ctx), matchTransactionKey{}, tx)
		ctx = withSourceAccessTransaction(ctx, pool, tx)
		for _, step := range steps {
			step.s.audit = s.audit
			step.s.queryStarted = time.Now()
			if err := step.prepare(ctx, db, tx); err != nil {
				s.verrs = step.s.verrs
				return nil, fmt.Errorf("change set root %s: %w", step.name, err)
			}
		}
		for _, check := range checks {
			if !check.After {
				if err := checkMutationQuery(ctx, s, db, tx, check); err != nil {
					return nil, err
				}
			}
		}
		objects := make(map[string]json.RawMessage)
		var targets []MutationEventTarget
		markJournaledExecution(ctx)
		for _, step := range steps {
			if !s.trustedReservedRole && !SourceAccessStillCurrent(ctx) {
				return nil, errUnavailableSourceTable
			}
			if err := step.s.executeSQL(ctx); err != nil {
				return nil, fmt.Errorf("change set root %s: %w", step.name, err)
			}
			for _, target := range mutationTargets(step.s.qcode()) {
				if !slices.Contains(targets, target) {
					targets = append(targets, target)
				}
			}
			if len(step.s.data) != 0 {
				var part map[string]json.RawMessage
				if err := json.Unmarshal(step.s.data, &part); err != nil {
					return nil, fmt.Errorf("change set root %s: %w", step.name, err)
				}
				for key, value := range part {
					if _, exists := objects[key]; exists {
						return nil, fmt.Errorf("duplicate change set result %q", key)
					}
					objects[key] = value
				}
			}
		}
		if !s.trustedReservedRole && !SourceAccessStillCurrent(ctx) {
			return nil, errUnavailableSourceTable
		}
		for _, check := range checks {
			if check.After {
				if err := checkMutationQuery(ctx, s, db, tx, check); err != nil {
					return nil, err
				}
			}
		}
		data, err := json.Marshal(objects)
		if err != nil {
			return nil, err
		}
		if s.gj.conf.CacheTrackingEnabled {
			data = stripGjIdFields(data)
		}
		s.data, s.dhash = data, sha256.Sum256(data)
		return &Result{Data: data, Hash: s.dhash, mutationTargets: targets}, nil
	}
	if tx != nil {
		_, err := execute(ctx, db.db, tx)
		return err
	}
	if observing {
		// The receipt claims its key in the same transaction as all roots.
		// Request serializable isolation for drivers whose match plans need it.
		ctx = context.WithValue(ctx, matchTransactionRequiredKey{}, true)
		if len(checks) != 0 {
			ctx = context.WithValue(ctx, strictActionIsolationKey{}, true)
		}
		handled, err := journal.mutation(ctx, db.name, db.dbtype, func(pool *sql.DB, tx *sql.Tx) (*Result, error) {
			return execute(ctx, pool, tx)
		})
		if err == nil && !handled {
			err = ErrAtomicChangeSetUnavailable
		}
		return err
	}
	options := matchTransactionOptions(db.dbtype)
	if slices.Contains([]string{"mongodb", "bigquery"}, db.dbtype) {
		options = &sql.TxOptions{Isolation: sql.LevelSnapshot}
	}
	if len(checks) != 0 && db.dbtype != "oracle" {
		options = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	unconfirmed, err := db.runWriteTransaction(ctx, options, func(ctx context.Context, tx *sql.Tx) error {
		_, err := execute(ctx, db.db, tx)
		return err
	})
	if err == nil {
		s.writeStatus = SourceWriteApplied
	} else if unconfirmed {
		s.writeStatus = SourceWriteUnknown
	}
	return err
}
