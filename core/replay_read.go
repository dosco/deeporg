package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

type operationJournalKey struct{}
type singleAttemptExecutionKey struct{}

type operationJournal struct {
	query        string
	read         func() error
	mutation     MutationJournal
	fallback     func() error
	guardedMatch bool
}

// MutationJournal can run an authorized single-source SQL mutation and record
// its result in the same transaction. Returning false without calling execute
// keeps the normal execution path for sources without receipt support.
type MutationJournal func(ctx context.Context, source, kind string, execute func(*sql.DB, *sql.Tx) (*Result, error)) (bool, error)

// WithOperationJournal identifies the foreground operation for recovery.
// A proven table read may be retried. The mutation callback can share the
// transaction of an authorized SQL plan. Nested operations inherit the
// single-attempt policy but cannot settle their parent's reservation.
func WithOperationJournal(ctx context.Context, query string, read func() error, mutation MutationJournal) context.Context {
	return WithGuardedOperationJournal(ctx, query, read, mutation, nil)
}

// WithGuardedOperationJournal lets the caller defer an irreversible reservation
// until the compiler knows that the operation cannot use a journal transaction.
// The fallback must succeed before any unjournaled effect is attempted.
func WithGuardedOperationJournal(ctx context.Context, query string, read func() error, mutation MutationJournal, fallback func() error) context.Context {
	ctx = context.WithValue(ctx, singleAttemptExecutionKey{}, new(atomic.Bool))
	return context.WithValue(ctx, operationJournalKey{}, operationJournal{query: query, read: read, mutation: mutation, fallback: fallback})
}

func withCoreMutationJournal(ctx context.Context, query string, mutation MutationJournal, fallback func() error) context.Context {
	ctx = WithGuardedOperationJournal(ctx, query, nil, mutation, fallback)
	journal := ctx.Value(operationJournalKey{}).(operationJournal)
	journal.guardedMatch = true
	return context.WithValue(ctx, operationJournalKey{}, journal)
}

func (j *operationJournal) reserve() error {
	if j.fallback == nil {
		return nil
	}
	f := j.fallback
	j.fallback = nil
	return f()
}

func (s *gstate) journalMutation(ctx context.Context) (bool, error) {
	qc := s.qcode()
	if s.r.operation != qcode.QTMutation || qc == nil || len(qc.Mutates) == 0 ||
		s.tx() != nil || qc.Remotes != 0 || countDatabaseJoins(qc) != 0 ||
		len(qc.HasuraMutations) != 0 || len(qc.HasuraAggregates) != 0 {
		return false, nil
	}
	db := s.getTargetDBCtx()
	if db == nil || db.db == nil {
		return false, nil
	}
	if warehouseMutationJournal(db.dbtype) && s.cs.st.match == nil && s.cs.st.revision == nil {
		// Ordinary warehouse mutation scripts can create and drop scratch
		// tables. Snowflake DDL commits the open transaction implicitly.
		return false, nil
	}
	if s.journal.guardedMatch && qc.Revision != nil {
		scope := qc.Mutates[0].Ti
		if point, err := s.reviewedRowKey(ctx, qc.Revision.Key, scope); err == nil {
			ctx = context.WithValue(ctx, reviewedMutationPointKey{}, point)
		}
	}
	// MySQL can mix transactional and non-transactional tables in one plan.
	if db.dbtype == "mysql" || db.dbtype == "mariadb" {
		for _, m := range qc.Mutates {
			if !m.WritesTable {
				continue
			}
			var engine string
			err := databaseQueryRow(ctx, db.db, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=?", m.Ti.SQLSchema(), m.Ti.SQLName()).Scan(&engine)
			if err != nil || !strings.EqualFold(engine, "InnoDB") {
				return false, nil
			}
		}
	}
	called := false
	pending := &cacheTransaction{}
	if s.cs.st.match != nil {
		ctx = context.WithValue(ctx, matchTransactionRequiredKey{}, true)
	}
	handled, err := s.journal.mutation(ctx, db.name, db.dbtype, func(pool *sql.DB, tx *sql.Tx) (*Result, error) {
		if called || pool != db.db || tx == nil {
			return nil, errors.New("invalid journal transaction")
		}
		called = true
		if db.dbtype == "mysql" || db.dbtype == "mariadb" {
			for _, mutation := range qc.Mutates {
				if mutation.WritesTable {
					if err := requireInnoDB(ctx, tx, mutation.Ti); err != nil {
						return nil, err
					}
				}
			}
		}
		rc := cloneRequestConfig(s.r.requestconfig)
		if rc == nil {
			rc = &RequestConfig{}
		}
		rc.Tx = tx
		s.r.requestconfig = rc
		execCtx := withSourceAccessTransaction(ctx, pool, tx)
		if s.journal.guardedMatch {
			execCtx = context.WithValue(execCtx, matchTransactionKey{}, tx)
		}
		if _, registered := cacheTransactions.Load(tx); !registered {
			pending.tx = tx
			execCtx = context.WithValue(execCtx, cacheTransactionKey{}, pending)
		}
		if err := s.executeSQL(execCtx); err != nil {
			return nil, err
		}
		// Match the fields used by the agent's tool result, including any
		// truncation and naming guidance, before releasing the transaction.
		data := s.data
		if s.gj.conf.CacheTrackingEnabled {
			data = stripGjIdFields(data)
		}
		return &Result{Data: data, qc: qc, rootLimits: rootLimitInfoFromQCode(qc, s.vmap),
			namingGaps: namingGapsFromQCode(qc, s.gj.namingLookup)}, nil
	})
	for _, invalidate := range pending.writes {
		invalidate(context.WithoutCancel(ctx))
	}
	if err != nil {
		s.data = nil
	}
	return called || handled, err
}

// Hold the table metadata lock until commit so an ALTER TABLE cannot change
// its storage engine between validating the table and using it in a journal.
func requireInnoDB(ctx context.Context, tx *sql.Tx, table sdata.DBTable) error {
	schema, name := table.SQLSchema(), table.SQLName()
	quote := func(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
	rows, err := databaseQuery(ctx, tx, "SELECT 1 FROM "+quote(schema)+"."+quote(name)+" LIMIT 0")
	if err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var engine string
	err = databaseQueryRow(ctx, tx, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=?", schema, name).Scan(&engine)
	if err != nil {
		return err
	}
	if !strings.EqualFold(engine, "InnoDB") {
		return fmt.Errorf("%s.%s requires InnoDB", schema, name)
	}
	return nil
}

func singleAttemptExecution(ctx context.Context) bool {
	return ctx != nil && ctx.Value(singleAttemptExecutionKey{}) != nil
}

// JournaledExecutionStarted distinguishes a preflight rejection from a failure
// after an authorized plan entered execution, including a nested subplan.
func JournaledExecutionStarted(ctx context.Context) bool {
	started, _ := ctx.Value(singleAttemptExecutionKey{}).(*atomic.Bool)
	return started != nil && started.Load()
}

func markJournaledExecution(ctx context.Context) {
	if started, _ := ctx.Value(singleAttemptExecutionKey{}).(*atomic.Bool); started != nil {
		started.Store(true)
	}
}

func (s *gstate) plainTableRead(ctx context.Context) bool {
	return s.tx() == nil && s.baseTableRead(ctx)
}
func (s *gstate) baseTableRead(ctx context.Context) bool {
	return s.baseTableReadChecked(ctx, nil)
}

// checked is private to one batch of reads on the same source transaction.
// Share only positive metadata probes. Compile and authorize every measure.
func (s *gstate) baseTableReadChecked(ctx context.Context, checked map[[2]string]bool) bool {
	qc := s.qcode()
	if qc == nil || qc.Type != qcode.QTQuery || s.r.operation != qcode.QTQuery || qc.Remotes != 0 || countDatabaseJoins(qc) != 0 || s.gj.abacEnabled || s.gj.conf.SetUserID {
		return false
	}
	// Configured SQL variables can contain arbitrary expressions.
	for _, v := range s.gj.conf.Vars {
		if strings.HasPrefix(v, "sql:") {
			return false
		}
	}
	db := s.getTargetDBCtx()
	if db == nil || db.schema == nil || db.nano != nil || db.db == nil {
		return false
	}
	f, partial := describePlan(db.name, "database", qc, nil)
	if partial || f.Opaque {
		return false
	}
	for _, u := range f.Uses {
		t, err := db.schema.Find(u.Schema, u.Table)
		if err != nil || u.Mode != "read" || t.Type != "" || t.Func.Name != "" || strings.HasPrefix(t.Name, "gj_") {
			return false
		}
		key := [2]string{t.SQLSchema(), t.SQLName()}
		if !checked[key] {
			if !db.baseRelationIn(ctx, t, s.tx()) {
				return false
			}
			if checked != nil {
				checked[key] = true
			}
		}
	}
	return true
}
