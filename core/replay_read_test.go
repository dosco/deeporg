package core

import (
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
