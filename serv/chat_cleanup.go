package serv

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

const chatCleanupTable = "chat_receipt_cleanup"

type chatReceiptRef struct {
	id, proof, source, kind string
}

// Persist only verified commits, with their checkpoint, including those
// verified during takeover. No user request, result or credential is needed
// for maintenance. A failed/uncertain proof is never scheduled for deletion.
func (j *chatJournal) recordReceipt(ctx context.Context, tx *sql.Tx, ref chatReceiptRef) error {
	return j.s.insertStoreRow(withStoreTx(ctx, tx), chatCleanupTable, map[string]any{
		"id": ref.id, "proof": ref.proof, "run_id": j.id,
		"namespace_key": hashString(j.s.reviewNamespace(ctx)),
		"source_name":   ref.source, "source_kind": ref.kind,
		"ready": 0, "retry_at": 0,
	})
}

const receiptBatchSize = 32

func (s *graphjinService) sweepChatReceipts(ctx context.Context) (int, error) {
	defer s.useRuntime()()
	if !s.threadsEnabled() || s.conf().artifactSourceReadOnly() {
		return 0, nil
	}
	ns := hashString(s.reviewNamespace(ctx))
	rows, err := s.internalStoreRows(ctx, s.storeQuery(chatCleanupTable, "id proof source_name source_kind").
		Where(gql.Eq("namespace_key", ns), gql.Eq("ready", 1), gql.Lte("retry_at", time.Now().UnixMilli())).
		OrderBy(gql.Asc("retry_at"), gql.Asc("id")).
		Limit(receiptBatchSize))
	if err != nil {
		return 0, err
	}
	var first error
	for _, row := range rows {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		ref := chatReceiptRef{
			id: stringMapValue(row, "id"), proof: stringMapValue(row, "proof"),
			source: stringMapValue(row, "source_name"), kind: stringMapValue(row, "source_kind"),
		}
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.deleteChatReceipt(attempt, ref)
		cancel()
		// Two replicas can race. Both deletes are conditional on the exact
		// proof, and a retry after either commit is harmless.
		match := s.storeQuery(chatCleanupTable, "id").Where(
			gql.Eq("id", ref.id), gql.Eq("proof", ref.proof), gql.Eq("namespace_key", ns), gql.Eq("ready", 1),
		)
		query := match.Delete()
		if err != nil {
			if first == nil {
				first = err
			}
			query = match.Update(gql.Values{"retry_at": time.Now().Add(time.Minute).UnixMilli()})
		}
		if _, err := s.internalStoreRows(ctx, query); err != nil {
			return 0, err
		}
	}
	return len(rows), first
}

// A destination's private table is created after discovery and is never
// exposed to source GraphQL. This is the only row a cleanup may remove.
func (s *graphjinService) deleteChatReceipt(ctx context.Context, ref chatReceiptRef) error {
	source, ok := s.conf().Core.SourceByName(ref.source)
	db := s.dbs()[ref.source]
	table := chatReceiptTable(ref.kind)
	if !ok || source.ReadOnly || db == nil || table == "" || normalizeDBType(source.Type) != normalizeDBType(ref.kind) || ref.id == "" || ref.proof == "" {
		return errors.New("chat receipt source unavailable or read-only")
	}
	access, err := inspectChatReceiptTable(ctx, db, ref.kind)
	if err != nil {
		return err
	}
	if !access.readable {
		return errors.New("chat receipt table unavailable")
	}
	// Retain the indexed lookup even when the exact comparison overrides
	// the source column's collation.
	_, err = storeAutocommit(ctx, db, ref.kind, storeStatement(ref.kind, defaultStoreSchema, privateDeleteReceipt), ref.id, ref.proof)
	return err
}
