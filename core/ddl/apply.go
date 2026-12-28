package ddl

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type runner interface {
	Inspector
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// AfterStep receives each completed operation before verification and commit.
// Returning an error interrupts the migration. MySQL DDL can already be durable.
type AfterStep func(Change) error

func (m Migrator) Apply(ctx context.Context, observers ...AfterStep) error {
	src, err := m.prepare()
	if err != nil {
		return err
	}
	return src.apply(ctx, nil, observers)
}

// Apply rechecks the catalog under the migration lock. Already completed
// operations are skipped. Newly required operations need a new review.
func (p *Plan) Apply(ctx context.Context, observers ...AfterStep) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return p.source.apply(ctx, p, observers)
}

func (src *prepared) apply(ctx context.Context, reviewed *Plan, observers []AfterStep) error {
	return src.locked(ctx, func(db runner) error {
		p, err := src.preflight(ctx, db)
		if err != nil {
			return err
		}
		if reviewed != nil {
			approved := reviewed.Changes()
			for _, c := range p.Changes() {
				if !slices.Contains(approved, c) {
					return fmt.Errorf("%w: %s.%s", ErrPlanChanged, c.Table, c.Name)
				}
			}
		}
		if len(p.changes) == 0 && len(p.pending) == 0 {
			return nil
		}
		notify := func(c Change) error {
			for _, observe := range observers {
				if err := observe(c); err != nil {
					return err
				}
			}
			return nil
		}
		for _, c := range p.changes {
			switch c.Kind {
			case "begin_migration":
				i := slices.IndexFunc(p.pending, func(v version) bool { return v.ID == c.Name })
				err = src.record(ctx, db, p.pending[i], false)
			case "backfill":
				i := slices.IndexFunc(p.fills, func(f fill) bool { return f.table == c.Table && f.Column == c.Name })
				if err := p.fills[i].run(ctx, db, func() error { return notify(c) }); err != nil {
					return fmt.Errorf("backfill %s.%s: %w", c.Table, c.Name, err)
				}
				continue
			default:
				_, err = db.ExecContext(ctx, c.SQL)
			}
			if err != nil {
				return fmt.Errorf("%s %s.%s: %w", c.Kind, c.Table, c.Name, err)
			}
			if err := notify(c); err != nil {
				return err
			}
		}
		after, err := src.plan(ctx, db)
		if err != nil {
			return fmt.Errorf("verify migration: %w", err)
		}
		if len(after.changes) != 0 {
			return fmt.Errorf("incomplete migration: %+v", after.changes[0])
		}
		for _, v := range p.pending {
			if err := src.record(ctx, db, v, true); err != nil {
				return fmt.Errorf("finish migration %s: %w", v.ID, err)
			}
			if err := notify(Change{Kind: "finish_migration", Table: v.Table, Name: v.ID}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Use the existing installation lock names so older replicas participate.
// Always use the connection that owns the lock, including for schema reads.
// A MySQL connection whose session lock cannot be accounted for is discarded.
func (src *prepared) locked(ctx context.Context, run func(runner) error) error {
	conn, err := src.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	discard := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	switch src.kind {
	case "postgres":
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", int64(0x64656570_6f7267)); err != nil {
			return err
		}
		if err = run(tx); err != nil {
			return err
		}
		return tx.Commit()
	case "sqlite":
		for attempt := 0; ; attempt++ {
			_, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE")
			if err == nil {
				break
			}
			if attempt >= 100 || !strings.Contains(err.Error(), "locked") && !strings.Contains(err.Error(), "SQLITE_BUSY") {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		committed := false
		defer func() {
			if !committed {
				cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if _, err := conn.ExecContext(cleanup, "ROLLBACK"); err != nil {
					discard()
				}
			}
		}()
		if err = run(conn); err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, "COMMIT")
		committed = err == nil
		return err
	default:
		const name = "CONCAT('deeporg:',LEFT(SHA2(DATABASE(),256),48))"
		var got bool
		if err = conn.QueryRowContext(ctx, "SELECT GET_LOCK("+name+",30)").Scan(&got); err != nil {
			discard()
			return err
		}
		if !got {
			return errors.New("migration lock timed out")
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var released bool
			if err := conn.QueryRowContext(cleanup, "SELECT RELEASE_LOCK("+name+")").Scan(&released); err != nil || !released {
				discard()
			}
		}()
		return run(conn)
	}
}
