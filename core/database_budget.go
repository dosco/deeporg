package core

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
)

// ErrDatabaseCallBudgetExceeded means the next database call was refused.
var ErrDatabaseCallBudgetExceeded = errors.New("database call budget exceeded")

type databaseBudgetKey struct{}

type databaseBudget struct {
	mu           *sync.Mutex
	parent       *databaseBudget
	remaining    int
	denied       bool
	physicalOnly bool
}

// WithDatabaseCallBudget limits GraphJin's database dispatches under ctx.
// Child operations can set tighter limits and also consume the parent budget.
func WithDatabaseCallBudget(ctx context.Context, maxCalls int) (context.Context, error) {
	return withDatabaseCallBudget(ctx, maxCalls, false)
}

// WithPhysicalDatabaseCallBudget caps Core's database dispatches while
// allowing managed handlers to keep their own limits. Any Core database calls
// beneath those handlers also consume this budget. A stricter parent or an
// explicit @budget still requires support for budgeting the whole operation.
func WithPhysicalDatabaseCallBudget(ctx context.Context, maxCalls int) (context.Context, error) {
	return withDatabaseCallBudget(ctx, maxCalls, true)
}

type databaseCounterKey struct{}

// WithDatabaseCallCounter counts Core dispatches without activating budget
// restrictions or changing cache, transaction or retry behavior. A refused
// reservation does not count. Read the result after the operation completes.
func WithDatabaseCallCounter(ctx context.Context) (context.Context, func() int64) {
	count := new(atomic.Int64)
	return context.WithValue(ctx, databaseCounterKey{}, count), count.Load
}

func withDatabaseCallBudget(ctx context.Context, maxCalls int, physicalOnly bool) (context.Context, error) {
	if maxCalls <= 0 {
		return ctx, errors.New("database call budget must be positive")
	}
	b := &databaseBudget{mu: &sync.Mutex{}, parent: databaseBudgetFrom(ctx), remaining: maxCalls, physicalOnly: physicalOnly}
	if b.parent != nil {
		b.mu = b.parent.mu
	}
	return context.WithValue(ctx, databaseBudgetKey{}, b), nil
}

func databaseBudgetFrom(ctx context.Context) *databaseBudget {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(databaseBudgetKey{}).(*databaseBudget)
	return b
}

func requiresManagedDatabaseBudget(ctx context.Context) bool {
	for budget := databaseBudgetFrom(ctx); budget != nil; budget = budget.parent {
		if !budget.physicalOnly {
			return true
		}
	}
	return false
}

func spendDatabaseCall(ctx context.Context) error {
	if err := reserveDatabaseCall(ctx); err != nil {
		return err
	}
	if ctx != nil {
		if count, ok := ctx.Value(databaseCounterKey{}).(*atomic.Int64); ok {
			count.Add(1)
		}
	}
	return nil
}

func reserveDatabaseCall(ctx context.Context) error {
	b := databaseBudgetFrom(ctx)
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for entry := b; entry != nil; entry = entry.parent {
		if entry.remaining == 0 {
			b.denied, entry.denied = true, true
			return ErrDatabaseCallBudgetExceeded
		}
	}
	for entry := b; entry != nil; entry = entry.parent {
		entry.remaining--
	}
	return nil
}

func databaseCallDenied(ctx context.Context) bool {
	b := databaseBudgetFrom(ctx)
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.denied
}

type rowScanner interface{ Scan(...any) error }

func databaseQueryRow(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, statement string, args ...any) rowScanner {
	if err := spendDatabaseCall(ctx); err != nil {
		return storeScannerError{err}
	}
	return db.QueryRowContext(ctx, statement, args...)
}

func databaseQuery(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, statement string, args ...any) (*sql.Rows, error) {
	if err := spendDatabaseCall(ctx); err != nil {
		return nil, err
	}
	return db.QueryContext(ctx, statement, args...)
}

func databaseExec(ctx context.Context, db storeExecer, statement string, args ...any) (sql.Result, error) {
	if err := spendDatabaseCall(ctx); err != nil {
		return nil, err
	}
	return db.ExecContext(ctx, statement, args...)
}

func databaseBegin(ctx context.Context, db interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}, options *sql.TxOptions) (*sql.Tx, error) {
	if err := spendDatabaseCall(ctx); err != nil {
		return nil, err
	}
	return db.BeginTx(ctx, options)
}

func databaseCommit(ctx context.Context, tx *sql.Tx) error {
	if err := spendDatabaseCall(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func databaseRaw(ctx context.Context, conn *sql.Conn, run func(any) error) error {
	if err := spendDatabaseCall(ctx); err != nil {
		return err
	}
	return conn.Raw(run)
}
