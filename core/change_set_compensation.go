package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

type actionCompensationsKey struct{}

// CompensatingMutation is an application-owned guarded write. Variables adds
// fixed values to the inputs of the registered action.
type CompensatingMutation struct {
	Document  Document
	Variables json.RawMessage
}

var errRecordCompensation = errors.New("record rejected recoverable step")

func validateCompensations(spec Action, forward *graph.Operation, recoverable bool, roots int) error {
	if len(spec.Compensations) == 0 {
		return nil
	}
	if !recoverable || len(spec.Compensations) != roots {
		return fmt.Errorf("action %q needs @recover and one compensation per root", spec.Name)
	}
	for _, field := range forward.Fields {
		if field.ParentID != -1 {
			continue
		}
		name := field.Alias
		if name == "" {
			name = field.Name
		}
		undo := spec.Compensations[name]
		op := graph.Unwrap(undo.Document)
		if op == nil || op.Type != graph.OpMutate || len(op.Directives) != 0 || op.Name == "IntrospectionQuery" {
			return fmt.Errorf("compensation for %s.%s must be an ordinary mutation", spec.Name, name)
		}
		var fixed map[string]json.RawMessage
		if len(undo.Variables) != 0 {
			if err := json.Unmarshal(undo.Variables, &fixed); err != nil {
				return fmt.Errorf("compensation for %s.%s variables: %w", spec.Name, name, err)
			}
		}
		for name := range fixed {
			if slices.Contains(spec.Arguments, name) {
				return fmt.Errorf("compensation on %s overrides action argument %q", spec.Name, name)
			}
		}
	}
	return nil
}

func (s *gstate) planCompensations(ctx context.Context, forward []*changeSetStep, definitions map[string]CompensatingMutation) ([]*changeSetStep, []string, error) {
	if len(definitions) == 0 {
		return nil, nil, nil
	}
	steps := make([]*changeSetStep, len(forward))
	documents := make([]string, len(forward))
	for i, applied := range forward {
		db := applied.s.getTargetDBCtx()
		capability, ok := dialect.RevisionSQLFor(db.dbtype)
		if !ok || capability.Save == "" || warehouseMutationJournal(db.dbtype) {
			return nil, nil, fmt.Errorf("source %s lacks transactional compensation savepoints", db.name)
		}
		definition := definitions[applied.name]
		var fixed map[string]json.RawMessage
		if len(definition.Variables) != 0 {
			if err := json.Unmarshal(definition.Variables, &fixed); err != nil {
				return nil, nil, err
			}
		}
		variables := make(map[string]json.RawMessage, len(s.vmap)+len(fixed))
		maps.Copy(variables, s.vmap)
		maps.Copy(variables, fixed)
		encoded, err := json.Marshal(variables)
		if err != nil {
			return nil, nil, err
		}
		req, err := s.gj.documentRequest(definition.Document, encoded, s.r.requestconfig)
		if err != nil {
			return nil, nil, err
		}
		state, err := newGState(ctx, s.gj, req)
		if err != nil {
			return nil, nil, err
		}
		comp, _, err := state.planChangeSetRoots(ctx, true)
		if err != nil {
			return nil, nil, err
		}
		if len(comp) != 1 || comp[0].s.getTargetDBCtx() != db {
			return nil, nil, fmt.Errorf("compensation for %s needs one mutation on source %s", applied.name, db.name)
		}
		step := comp[0]
		if err := step.prepare(ctx, db, nil); err != nil {
			return nil, nil, fmt.Errorf("compensation for %s: %w", applied.name, err)
		}
		if qc := step.s.qcode(); qc.Revision == nil {
			requires := false
			for _, arg := range step.s.r.document.Fields[0].Args {
				requires = requires || arg.Name == "require"
			}
			if !requires || !qc.RequireOne {
				return nil, nil, fmt.Errorf("compensation for %s requires a revision check or require and require_one", applied.name)
			}
		}
		fingerprint, err := receiptRequestHash(definition.Document.String(), definition.Variables)
		if err != nil {
			return nil, nil, err
		}
		steps[i], documents[i] = step, fingerprint
	}
	return steps, documents, nil
}

var (
	compensationMatchRejection    = receiptHash([]byte("compensation: match precondition failed"))
	compensationRevisionRejection = receiptHash([]byte("compensation: revision precondition failed"))
)

func runCompensableForward(ctx context.Context, tx *sql.Tx, db *dbContext, commands mutationReceiptCommands, marker string, run func(context.Context, *sql.Tx) error) error {
	var rejection string
	err := withMutationSavepoint(ctx, tx, db.dbtype, func(ctx context.Context, tx *sql.Tx) error {
		err := run(ctx, tx)
		switch {
		case errors.Is(err, ErrMatchCount):
			rejection = compensationMatchRejection
		case errors.Is(err, ErrRevisionConflict):
			rejection = compensationRevisionRejection
		default:
			return err
		}
		return errRecordCompensation
	})
	if err != errRecordCompensation {
		return err
	}
	// This marker and the step receipt commit together after the step's
	// savepoint has rolled back. A competing attempt sees the same decision.
	return commands.claim(ctx, tx, marker, rejection)
}

func recoveryRejection(ctx context.Context, db *dbContext, commands mutationReceiptCommands, marker string) (rejection, err error) {
	value, err := commands.lookup(ctx, db.db, marker)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	case value == compensationMatchRejection:
		return ErrMatchCount, nil
	case value == compensationRevisionRejection:
		return ErrRevisionConflict, nil
	default:
		return nil, ErrIdempotencyConflict
	}
}
