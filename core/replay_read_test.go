package core

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestJournaledSQLLostResponseDoesNotResend(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE orders(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	ctx := WithOperationJournal(t.Context(), "mutation", nil, nil)
	err = retryOperationForDB(ctx, "sqlite", func() error {
		if _, err := db.ExecContext(ctx, "INSERT INTO orders DEFAULT VALUES"); err != nil {
			return err
		}
		// The write committed, but the driver never received the response.
		return io.ErrUnexpectedEOF
	})
	var orders int
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("driver error: %v", err)
	}
	if err := db.QueryRow("SELECT count(*) FROM orders").Scan(&orders); err != nil || orders != 1 {
		t.Fatalf("committed orders: %d, %v", orders, err)
	}
}

// An ineligible plan must cross the same reservation barrier, including
// cross-database writes that split before the single-database SQL path.
func TestJournalFallbackFencesUnprotectedMutations(t *testing.T) {
	e := newCrossDatabaseEngine(t, nil)
	single := `mutation { tickets(id: 1, update:{status:"changed"}) { id } }`
	for _, tc := range []struct{ name, query, expected string }{
		{"declined transaction", single, single},
		{"different document", single, "unrelated"},
		{"multiple databases", crossDatabaseWrite, crossDatabaseWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			ctx := WithGuardedOperationJournal(mutationContext(t), tc.expected, nil, func(context.Context, string, string, func(*sql.DB, *sql.Tx) (*Result, error)) (bool, error) {
				return false, nil
			}, func() error {
				calls++
				return errors.New("lost reservation")
			})
			if _, err := e.gj.GraphQL(ctx, tc.query, nil, nil); err == nil || calls != 1 {
				t.Fatalf("reservations=%d err=%v", calls, err)
			}
			if e.ticketStatus(t, 1) != "open" || e.noteCount(t) != 1 {
				t.Fatal("effect escaped the reservation")
			}
		})
	}
}
