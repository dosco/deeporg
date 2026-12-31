package core

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
)

func TestGoalRepairDiff(t *testing.T) {
	for _, tc := range []struct {
		old, next      []string
		prefix         int
		removed, added []int
	}{
		{[]string{"a", "b", "c"}, []string{"x", "b", "c"}, 1, nil, []int{1}},
		{[]string{"a", "b", "c"}, []string{"b", "x", "c"}, 1, nil, []int{2}},
		{[]string{"a", "b", "c"}, []string{"c", "b"}, 1, []int{2}, []int{2}},
		{[]string{"a", "a", "b"}, []string{"a", "b"}, 0, []int{2}, nil},
		{[]string{"a", "b"}, nil, 2, nil, nil},
		{nil, []string{"a", "b"}, 0, nil, []int{1, 2}},
	} {
		removed, added := goalRouteDiff(tc.old, tc.prefix, tc.next)
		if !slices.Equal(removed, tc.removed) || !slices.Equal(added, tc.added) {
			t.Fatalf("diff %+v got %v %v", tc, removed, added)
		}
	}
}

func TestGoalReservationRetriesSQLiteBusy(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writes := 0
	var reserved string
	marker := goalMarker{
		db: &dbContext{db: db, dbtype: "sqlite"}, id: "replacement", proof: "reviewed",
		store: GoalReceipts{
			Read: func(_ context.Context, id string) (string, error) {
				if id != "replacement" || reserved == "" {
					return "", sql.ErrNoRows
				}
				return reserved, nil
			},
			Insert: func(_ context.Context, _ *sql.Tx, id, proof string) error {
				if id != "replacement" || proof != "reviewed" {
					t.Fatalf("unexpected reservation %q %q", id, proof)
				}
				writes++
				if writes == 1 {
					return errors.New("database is locked")
				}
				reserved = proof
				return nil
			},
		},
	}
	if err := marker.reserve(t.Context()); err != nil || writes != 2 || reserved != marker.proof {
		t.Fatalf("retry reserved %q after %d writes: %v", reserved, writes, err)
	}
	if err := marker.reserve(t.Context()); err != nil || writes != 2 {
		t.Fatalf("replay issued another write: %d %v", writes, err)
	}
}
