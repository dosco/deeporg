package serv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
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
	database, table, namespace, countQuery, rowsQuery string
	digest, scope                                     string
	keys                                              []string
	changed                                           map[string]bool
	vars                                              json.RawMessage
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
	count, rows, ok := gjagent.MutationTargetReads(query, keys[0], columns)
	if !ok {
		return nil, errTargetUnavailable
	}
	return &approvalTargets{
		database: database, table: table, namespace: ns, scope: proposalScope(ctx, database, table, ns),
		countQuery: count, rowsQuery: rows, vars: json.RawMessage(vars), keys: keys, changed: changed,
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

func (t *approvalTargets) read(ctx context.Context, s *graphjinService, tx *sql.Tx, query string) ([]map[string]any, error) {
	rc := &core.RequestConfig{Tx: tx}
	if t.namespace != "" {
		rc.SetNamespace(t.namespace)
	}
	res, err := s.gj().GraphQL(core.WithReportRead(ctx, t.database), query, t.vars, rc)
	if err != nil || res == nil || len(res.Errors) > 0 {
		return nil, errTargetUnavailable
	}
	var data map[string][]map[string]any
	dec := json.NewDecoder(bytes.NewReader(res.Data))
	dec.UseNumber()
	if dec.Decode(&data) != nil || data[t.table] == nil {
		return nil, errTargetUnavailable
	}
	return data[t.table], nil
}

func (t *approvalTargets) snapshot(ctx context.Context, s *graphjinService, tx *sql.Tx, proof *proposalProof) (string, int64, error) {
	count, err := t.read(ctx, s, tx, t.countQuery)
	if err != nil || len(count) != 1 {
		return "", 0, errTargetUnavailable
	}
	n, ok := count[0]["count_"+t.keys[0]].(json.Number)
	size, err := n.Int64()
	if !ok || err != nil || size > 500 || size < 0 {
		return "", 0, errTargetUnavailable
	}
	// A list exactly at its limit also triggers TruncatedRoots. Compare
	// against the independent count from this same snapshot so a full page
	// is accepted only when it contains the entire target set.
	rows, err := t.read(ctx, s, tx, t.rowsQuery)
	if err != nil || int64(len(rows)) != size {
		return "", 0, errTargetUnavailable
	}
	digests := make([]string, 0, len(rows))
	for _, row := range rows {
		for _, k := range t.keys {
			if row[k] == nil {
				return "", 0, errTargetUnavailable
			}
		}
		if proof != nil && !proof.supports(t, row) {
			return "", 0, gjagent.ErrProposalEvidence
		}
		digests = append(digests, documentHash(row))
	}
	if proof != nil && size == 0 {
		return "", 0, gjagent.ErrProposalEvidence
	}
	slices.Sort(digests)
	return documentHash(t.database, t.table, t.namespace, t.keys, digests), size, nil
}

// Recheck and execute on the same connection and serializable snapshot.
// A concurrent edit must either serialize after this write or abort it.
func (s *graphjinService) executeApprovalData(ctx context.Context, row map[string]any) (*core.Result, error) {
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
	dbName, table, reason, failures := s.approvalDryRunTarget(ctx, query, vars)
	if reason != "" || len(failures) > 0 || dbName != stringMapValue(details, "database") || table != stringMapValue(details, "table") {
		return nil, errTargetChanged
	}
	target, err := s.approvalTargets(ctx, dbName, table, query, vars, ns)
	if err != nil {
		return nil, errTargetChanged
	}
	db := s.dbs()[dbName]
	kind, _ := s.dryRunDatabaseKind(dbName)
	// Pin the connection through COMMIT cleanup. Never replay the data write.
	var res *core.Result
	var rejected, resultErrors bool
	err = storeTransactionWithOptions(ctx, db, kind, target.txOptions(), func(ctx context.Context, tx *sql.Tx) error {
		ctx = withAccessTx(ctx, db, tx)
		actual, _, err := target.snapshot(ctx, s, tx, nil)
		if err != nil || actual != expected || !core.SourceAccessStillCurrent(ctx) {
			return errTargetChanged
		}
		res, err = s.gj().GraphQLTx(ctx, tx, query, json.RawMessage(vars), rc)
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
		if !core.SourceAccessStillCurrent(ctx) {
			return errTargetChanged
		}
		return nil
	})
	if resultErrors {
		return res, nil
	}
	if err != nil && !rejected {
		return nil, err
	}
	return res, err
}

func approvalDigest(row map[string]any) string {
	return stringMapValue(mapFromAny(parseJSONValue(stringMapValue(row, "summary_json"))), "target_digest")
}
