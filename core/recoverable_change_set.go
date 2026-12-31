package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ChangeSetWrite reports the result of a recoverable mutation root. A replay
// confirms an earlier commit while returning no original row data.
type ChangeSetWrite struct {
	Root               string            `json:"root"`
	Source             string            `json:"source"`
	Status             SourceWriteStatus `json:"status"`
	Replay             bool              `json:"replay,omitempty"`
	Compensation       SourceWriteStatus `json:"compensation,omitempty"`
	CompensationReplay bool              `json:"compensationReplay,omitempty"`
}

func (s *gstate) runRecoverableChangeSet(ctx context.Context, key, coordinator string) (err error) {
	if s.r.requestconfig != nil && (s.tx() != nil || len(s.r.requestconfig.Vars) != 0) ||
		ctx.Value(operationJournalKey{}) != nil || ctx.Value(reportSourceKey{}) != nil {
		return ErrIdempotencyUnavailable
	}
	if len(key) > 256 || strings.TrimSpace(key) == "" {
		return errors.New("provide a recovery key of at most 256 bytes")
	}
	journalDB, ok := s.gj.GetDatabase(coordinator)
	if !ok || !SourceAccessAllowed(ctx, coordinator, true) {
		return errUnavailableSourceTable
	}
	if !atomicChangeSetSource(journalDB) || s.gj.conf.Resolved.Databases[coordinator].ReadOnly {
		return ErrIdempotencyUnavailable
	}
	steps, _, err := s.planChangeSetRoots(ctx, false)
	if err != nil {
		return err
	}
	ctx = WithoutDataCache(ctx)
	if record := s.startAudit(ctx); record != nil {
		defer func() {
			s.audit.Failed = err != nil
			s.audit.Partial = s.audit.Partial || len(s.audit.Fragments) == 0
			record(ctx, *s.audit)
		}()
	}
	definitions, _ := ctx.Value(actionCompensationsKey{}).(map[string]CompensatingMutation)
	undoSteps, undoDocuments, err := s.planCompensations(ctx, steps, definitions)
	if err != nil {
		return err
	}
	checked := make(map[string]mutationReceiptCommands)
	for _, step := range steps {
		db := step.s.getTargetDBCtx()
		if !atomicChangeSetSource(db) {
			return fmt.Errorf("%w: source %s", ErrIdempotencyUnavailable, db.name)
		}
		if err := step.prepare(ctx, db, nil); err != nil {
			return fmt.Errorf("change set root %s: %w", step.name, err)
		}
		if _, ok := checked[db.name]; !ok {
			commands, err := db.mutationReceiptCommands(ctx)
			if err != nil {
				return fmt.Errorf("change set source %s: %w", db.name, err)
			}
			checked[db.name] = commands
		}
	}
	writes := make([]ChangeSetWrite, len(steps))
	for i, step := range steps {
		writes[i] = ChangeSetWrite{Root: step.name, Source: step.s.getTargetDBCtx().name, Status: SourceWriteNotRun}
	}
	s.dataExtensions = &ResultExtensions{ChangeSetWrites: writes}

	// Record the immutable request and its resolved routes before writing any
	// step. Derived keys are namespaced independently from ordinary receipts.
	manifest := s.r
	routes, err := json.Marshal(writes)
	if err != nil {
		return err
	}
	manifest.query = fmt.Appendf(cloneBytes(manifest.query), "\n# %s", routes)
	if len(undoSteps) != 0 {
		encoded, err := json.Marshal(undoDocuments)
		if err != nil {
			return err
		}
		manifest.query = fmt.Appendf(manifest.query, "\n# compensations %s", encoded)
	}
	runReceipt := func(req GraphqlReq, db *dbContext, slot string, run func(context.Context, *sql.Tx) error) (MutationReceipt, error) {
		jctx, receipt, err := s.gj.receiptContext(ctx, req, recoveryStepKey(coordinator, key, slot))
		if err != nil {
			return MutationReceipt{}, err
		}
		journal := jctx.Value(operationJournalKey{}).(operationJournal)
		jctx = context.WithValue(jctx, matchTransactionRequiredKey{}, true)
		_, err = journal.mutation(jctx, db.name, db.dbtype, func(pool *sql.DB, tx *sql.Tx) (*Result, error) {
			if pool != db.db || tx == nil {
				return nil, ErrIdempotencyUnavailable
			}
			return nil, run(context.WithValue(jctx, matchTransactionKey{}, tx), tx)
		})
		return *receipt, err
	}
	if _, err := runReceipt(manifest, journalDB, "#manifest", func(context.Context, *sql.Tx) error { return nil }); err != nil {
		return err
	}
	scope, err := revisionAccountScope(ctx)
	if err != nil {
		return err
	}

	objects := make(map[string]json.RawMessage)
	for i, step := range steps {
		db := step.s.getTargetDBCtx()
		step.s.audit = s.audit
		dispatched := false
		run := func(ctx context.Context, tx *sql.Tx) error {
			if err := step.prepare(ctx, db, tx); err != nil {
				return err
			}
			if !SourceAccessStillCurrent(ctx) {
				return errUnavailableSourceTable
			}
			dispatched = true
			if err := step.s.executeSQL(ctx); err != nil {
				return err
			}
			if len(step.s.data) != 0 {
				return json.Unmarshal(step.s.data, &objects)
			}
			return nil
		}
		marker := ""
		if len(undoSteps) != 0 {
			id := scopedMutationReceiptID(db.name, manifest.namespace, scope, ctx.Value(UserIDKey), recoveryStepKey(coordinator, key, step.name))
			marker = receiptHash([]byte("compensation: rejected " + id))
		}
		receipt, err := runReceipt(manifest, db, step.name, func(ctx context.Context, tx *sql.Tx) error {
			if marker != "" {
				return runCompensableForward(ctx, tx, db, checked[db.name], marker, run)
			}
			return run(ctx, tx)
		})
		if err != nil {
			// A failed match is known to have changed nothing. An error after
			// dispatch may represent an ambiguous commit.
			if dispatched && !errors.Is(err, ErrMatchCount) && !errors.Is(err, ErrRevisionConflict) {
				writes[i].Status = SourceWriteUnknown
			}
			return fmt.Errorf("change set root %s: %w", step.name, err)
		}
		if marker != "" {
			rejection, err := recoveryRejection(ctx, db, checked[db.name], marker)
			if err != nil {
				writes[i].Status = SourceWriteUnknown
				return fmt.Errorf("read decision for change set root %s: %w", step.name, err)
			}
			if rejection != nil {
				writes[i].Replay = receipt.Replay
				for n := 0; n < i; n++ {
					writes[n].Compensation = SourceWriteNotRun
				}
				for n := i - 1; n >= 0; n-- {
					undo := undoSteps[n]
					source := undo.s.getTargetDBCtx()
					undo.s.audit = s.audit
					r, err := runReceipt(manifest, source, "#compensate:"+steps[n].name, func(ctx context.Context, tx *sql.Tx) error {
						if err := undo.prepare(ctx, source, tx); err != nil {
							return err
						}
						if !SourceAccessStillCurrent(ctx) {
							return errUnavailableSourceTable
						}
						return undo.s.executeSQL(ctx)
					})
					if err != nil {
						if !errors.Is(err, ErrMatchCount) && !errors.Is(err, ErrRevisionConflict) {
							writes[n].Compensation = SourceWriteUnknown
						}
						return fmt.Errorf("change set root %s rejected: %w; compensation for %s: %w", step.name, rejection, steps[n].name, err)
					}
					writes[n].Compensation, writes[n].CompensationReplay = SourceWriteApplied, r.Replay
				}
				return fmt.Errorf("change set root %s rejected after compensating %d earlier roots: %w", step.name, i, rejection)
			}
		}
		writes[i].Status, writes[i].Replay = SourceWriteApplied, receipt.Replay
	}
	s.data, err = json.Marshal(objects)
	if err != nil {
		return err
	}
	if s.gj.conf.CacheTrackingEnabled {
		s.data = stripGjIdFields(s.data)
	}
	s.dhash = sha256.Sum256(s.data)
	return nil
}

func recoveryStepKey(coordinator, key, slot string) string {
	encoded, _ := json.Marshal([]string{"graphjin-recovery", coordinator, key, slot})
	return receiptHash(encoded)
}
