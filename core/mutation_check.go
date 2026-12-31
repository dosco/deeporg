package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// MutationCheck runs an ordinary authorized query inside an action transaction.
// Select one list alias. At least one row must match unless Empty is true.
// For a postcondition select violating rows and set After and Empty.
type MutationCheck struct {
	Query Document
	Root  string
	After bool
	Empty bool
}

type actionChecksKey struct{}
type strictActionIsolationKey struct{}

func checkMutationQuery(ctx context.Context, s *gstate, db *dbContext, tx *sql.Tx, check MutationCheck) error {
	data, err := s.gj.readReviewedData(ctx, db, tx, &reviewProof{
		review:    ReviewQuery{Query: check.Query.String(), Variables: s.r.vars},
		namespace: &s.r.namespace,
	})
	if err != nil {
		return err
	}
	var result map[string]json.RawMessage
	var rows []json.RawMessage
	if err := json.Unmarshal(data, &result); err != nil ||
		len(result) != 1 || len(result[check.Root]) == 0 || result[check.Root][0] != '[' ||
		json.Unmarshal(result[check.Root], &rows) != nil {
		return fmt.Errorf("action check requires one list root named %q", check.Root)
	}
	if (len(rows) == 0) != check.Empty {
		return fmt.Errorf("action check %q: %w", check.Root, ErrMatchCount)
	}
	return nil
}

func validateActionChecks(spec Action, atomic bool) error {
	for _, check := range spec.Checks {
		if !atomic || !check.Query.IsQuery() || check.Root == "" {
			return errors.New("action checks require an atomic mutation and a query with a list root")
		}
	}
	return nil
}

func transactionalActionChecks(db *dbContext) bool {
	switch db.dbtype {
	case "sqlite", "postgres", "mysql", "mariadb", "mssql", "oracle":
		return true
	default:
		return false
	}
}
