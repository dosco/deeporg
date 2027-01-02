package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var (
	errTargetUnavailable = errors.New("cannot verify the complete change. Use a single table, a precise filter and readable primary keys")
	errTargetChanged     = errors.New("the records or access changed since preview. Review a fresh proposal before making this change")
)

func changesExistingRows(actions []string) bool {
	return slices.Contains(actions, gjagent.CapabilityActionDataUpdate) || slices.Contains(actions, gjagent.CapabilityActionDataDelete)
}

// A preview sample shows the mutation's output. Approval instead depends
// on the full set of visible records BEFORE the mutation, including records
// that no longer match the predicate after the change.
type approvalTargets struct {
	review                core.RowReview
	digest, scope, schema string
	keys                  []string
	changed               map[string]bool
}

func (s *graphjinService) approvalTargets(ctx context.Context, database, table, query, vars, ns string) (*approvalTargets, error) {
	meta, err := s.gj().GetTableSchemaFor(ctx, database, table)
	if err != nil || meta == nil || meta.Blocked || meta.Name != table {
		return nil, errTargetUnavailable
	}
	keys := meta.PrimaryKeys
	if len(keys) == 0 && meta.PrimaryKey != "" {
		keys = []string{meta.PrimaryKey}
	}
	var columns []string
	for _, c := range meta.Columns {
		columns = append(columns, c.Name)
	}
	if len(keys) == 0 || len(columns) > 32 {
		return nil, errTargetUnavailable
	}
	for _, k := range keys {
		if !slices.Contains(columns, k) {
			return nil, errTargetUnavailable
		}
	}
	var changed map[string]bool
	if slices.Contains(gjagent.MutationActions(query), gjagent.CapabilityActionDataUpdate) {
		changed = gjagent.MutationInputFields(query, table, map[string]any{"variables": parseJSONValue(vars)})
		if len(changed) == 0 {
			return nil, errTargetUnavailable
		}
		for col := range changed {
			if !slices.Contains(columns, col) {
				return nil, errTargetUnavailable
			}
		}
	}
	doc, err := core.ParseDocument(query)
	if err != nil {
		return nil, errTargetUnavailable
	}
	targets, err := gql.MutationTargets(doc)
	if err != nil || targets.TableName() != table {
		return nil, errTargetUnavailable
	}
	count, _, err := targets.Select("count_" + keys[0]).Build()
	if err != nil {
		return nil, errTargetUnavailable
	}
	rows, _, err := targets.Select(columns).Limit(500).Build()
	if err != nil {
		return nil, errTargetUnavailable
	}
	return &approvalTargets{
		review: core.RowReview{Source: database, Root: table, Namespace: ns, Keys: keys,
			Count: count, Rows: rows, Variables: json.RawMessage(vars)},
		scope: proposalScope(ctx, database, table, ns), schema: meta.Schema, keys: keys, changed: changed,
	}, nil
}

// Use the same isolation for the count, rows and mutation at preview
// and execution. Inserts have no targets and keep the default isolation.
func (t *approvalTargets) txOptions() *sql.TxOptions {
	if t == nil {
		return nil
	}
	return &sql.TxOptions{Isolation: sql.LevelSerializable}
}

// Recheck and execute on the same connection and serializable snapshot.
// A concurrent edit must either serialize after this write or abort it.
func (s *graphjinService) executeApprovalData(ctx context.Context, row map[string]any) (*core.Result, error) {
	lease := storedApprovalWatchLease(row)
	if lease != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, lease.Expires)
		defer cancel()
	}
	query, vars, ns := stringMapValue(row, "query"), stringMapValue(row, "variables_json"), stringMapValue(row, "namespace")
	rc := &core.RequestConfig{}
	if ns != "" {
		rc.SetNamespace(ns)
	}
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	expected := stringMapValue(details, "target_digest")
	if expected == "" {
		if changesExistingRows(gjagent.MutationActionsWith(query, s.apiRootActions())) {
			return nil, errTargetChanged
		}
		return s.gj().GraphQL(ctx, query, json.RawMessage(vars), rc)
	}
	target, err := s.reviewedApprovalTargets(ctx, row, details, query, vars, ns)
	if err != nil {
		return nil, err
	}
	dbName := target.review.Source
	db := s.dbs()[dbName]
	kind, _ := s.dryRunDatabaseKind(dbName)
	// Pin the connection through COMMIT cleanup. Never replay the data write.
	var res *core.Result
	var rejected, resultErrors bool
	err = storeTransactionWithOptions(ctx, db, kind, target.txOptions(), func(ctx context.Context, tx *sql.Tx) error {
		// The reviewed target set is authoritative even if an update stops
		// matching the original filter. Publish once after commit, excluding
		// the verification read and the approval preview.
		ctx = core.WithSourceUsage(withAccessTx(ctx, db, tx), nil)
		engine := s.gj()
		err := engine.ApplyReviewedRowsTx(ctx, tx, target.review, expected, func(ctx context.Context) error {
			leaseCtx := ctx
			if store, _, _, _ := s.artifactDB(); store == db {
				leaseCtx = withStoreTx(leaseCtx, tx)
			}
			if _, err := s.checkApprovalWatchLease(leaseCtx, row, lease); err != nil {
				rejected = true
				return err
			}
			if lease != nil && lease.Blueprint != nil {
				if err := s.verifyBlueprintHold(leaseCtx, db, tx, *lease.Blueprint); err != nil {
					rejected = true
					return err
				}
			}
			var err error
			res, err = engine.GraphQLTx(ctx, tx, query, json.RawMessage(vars), rc)
			if err != nil {
				rejected = true
				return err
			}
			if res == nil {
				return errTargetUnavailable
			}
			if len(res.Errors) != 0 {
				rejected, resultErrors = true, true
				return errTargetUnavailable
			}
			if lease != nil && lease.Permission != "" {
				confirmed, err := target.confirmPermissionChange(ctx, engine, tx)
				if err != nil {
					rejected = true
					return err
				}
				confirmed.Extensions = res.Extensions
				res = confirmed
			}
			return nil
		})
		if err != nil && !rejected {
			return errTargetChanged
		}
		return err
	})
	if resultErrors {
		return res, nil
	}
	if err != nil && !rejected {
		return nil, err
	}
	if err == nil {
		s.recordReviewedApprovalUsage(ctx, row, dbName, res)
	}
	return res, err
}

func (s *graphjinService) reviewedApprovalTargets(ctx context.Context, row, details map[string]any, query, vars, ns string) (*approvalTargets, error) {
	dbName, table, reason, failures := s.approvalDryRunTarget(ctx, query, vars, ns)
	if reason != "" || len(failures) > 0 || dbName != stringMapValue(details, "database") || table != stringMapValue(details, "table") {
		return nil, errTargetChanged
	}
	target, err := s.approvalTargets(ctx, dbName, table, query, vars, ns)
	if err != nil {
		return nil, errTargetChanged
	}
	if exp := expectationFromRow(row); exp != nil && exp.Metric != nil {
		measure, err := s.currentMetricRead(ctx, ns, exp)
		if err != nil {
			return nil, errTargetChanged
		}
		if p := exp.Metric.Scenario; p != nil {
			plan, err := s.scenarioPlan(ctx, target, query, exp, measure, false)
			if err != nil {
				return nil, errTargetChanged
			}
			target.review = target.review.WithScenarios(plan, p.Request.Select, nil)
		} else {
			target.review = target.review.WithOutcome(measure, nil)
		}
	}
	return target, nil
}

func (s *graphjinService) recordReviewedApprovalUsage(ctx context.Context, row map[string]any, source string, res *core.Result) {
	if res != nil && len(res.Errors) == 0 && len(res.Validation) == 0 &&
		intFromAny(mapFromAny(parseJSONValue(stringMapValue(row, "preview_json")))["rows"]) > 0 {
		s.recordWorkspaceUsage(ctx, "approval", "", core.SourceUse{Source: source, Write: true})
	}
}

func approvalDigest(row map[string]any) string {
	return stringMapValue(mapFromAny(parseJSONValue(stringMapValue(row, "summary_json"))), "target_digest")
}
