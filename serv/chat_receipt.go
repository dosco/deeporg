package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// The step is already reserved in the installation store. A receipt only
// proves the commit of that reservation. Its absence never authorizes a retry.
type chatMutation struct {
	j         *chatJournal
	step, sig string
	expected  string
	prepared  chatPreparedResult
	saved     bool
	receipt   *chatReceiptRef
}

// For a separate database keep the actual tool response in the installation
// store. Only an opaque key and a digest of the prepared response travel to
// the destination, in the transaction that changes the business rows.
type chatPreparedResult struct {
	Source string
	Kind   string
	Result json.RawMessage
	Marker string `json:",omitempty"`
}

func (m chatMutation) receiptID() string { return reviewKey("chat-receipt-v1", m.step) }

func (m chatMutation) proof(p chatPreparedResult) (string, string) {
	return m.receiptID(), reviewKey(m.step, m.sig, p.Source, p.Kind, hashString(string(p.Result)))
}

func chatReceiptTable(kind string) string {
	switch kind {
	case "postgres", "postgresql":
		return "_graphjin.chat_receipts"
	case "sqlite", "sqlite3":
		return "main._graphjin_chat_receipts"
	case "mysql", "mariadb":
		return "_graphjin_chat_receipts"
	}
	return ""
}

type chatReceiptAccess struct {
	exists, readable, writable, updatable bool
}

// Inspect without DDL, including on takeover. A name collision with a view,
// non-transactional table or unrelated columns is never an invitation to
// replace it. Reading an existing proof does not require INSERT permission.
func inspectChatReceiptTable(ctx context.Context, db *sql.DB, kind string) (chatReceiptAccess, error) {
	var query string
	switch kind {
	case "postgres", "postgresql":
		query = `SELECT c.relkind='r' AND c.relpersistence='p'
			AND has_schema_privilege(n.oid,'USAGE') AND has_table_privilege(c.oid,'SELECT')
			AND (SELECT count(*) FROM pg_catalog.pg_attribute a WHERE a.attrelid=c.oid
				AND a.attname IN ('id','proof','created_at') AND NOT a.attisdropped)=3,
			has_table_privilege(c.oid,'INSERT'),
			EXISTS (SELECT 1 FROM pg_catalog.pg_attribute a WHERE a.attrelid=c.oid
				AND a.attname='proof' AND NOT a.attisdropped AND has_column_privilege(c.oid,a.attnum,'UPDATE'))
			FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
			WHERE n.nspname='_graphjin' AND c.relname='chat_receipts'`
	case "sqlite", "sqlite3":
		query = `SELECT type='table' AND (SELECT count(*) FROM pragma_table_info('_graphjin_chat_receipts','main')
			WHERE name IN ('id','proof','created_at'))=3, 1, 1
			FROM pragma_table_list WHERE schema='main' AND name='_graphjin_chat_receipts'`
	case "mysql", "mariadb":
		query = `SELECT COALESCE(t.engine='InnoDB',0) AND count(CASE WHEN FIND_IN_SET('select',c.privileges)>0 THEN 1 END)=3,
			count(CASE WHEN FIND_IN_SET('insert',c.privileges)>0 THEN 1 END)=3,
			count(CASE WHEN c.column_name='proof' AND FIND_IN_SET('update',c.privileges)>0 THEN 1 END)=1
			FROM information_schema.tables t LEFT JOIN information_schema.columns c
				ON c.table_schema=t.table_schema AND c.table_name=t.table_name AND c.column_name IN ('id','proof','created_at')
			WHERE t.table_schema=DATABASE() AND t.table_name='_graphjin_chat_receipts' GROUP BY t.engine`
	default:
		return chatReceiptAccess{}, nil
	}
	var a chatReceiptAccess
	err := db.QueryRowContext(ctx, query).Scan(&a.readable, &a.writable, &a.updatable)
	if errors.Is(err, sql.ErrNoRows) {
		return chatReceiptAccess{}, nil
	}
	a.exists = err == nil
	a.writable = a.readable && a.writable
	return a, err
}

// Only the first authorized mutation needs to provision a separate source.
// Keep DDL outside the business transaction (MySQL implicitly commits it).
// Racing replicas can lose CREATE even with IF NOT EXISTS on PostgreSQL, so
// the final catalog check decides whether the table can be used.
func (s *graphjinService) ensureChatReceiptTable(ctx context.Context, db *sql.DB, source, kind string) (chatReceiptAccess, error) {
	table := chatReceiptTable(kind)
	if table == "" {
		return chatReceiptAccess{}, nil
	}
	a, err := inspectChatReceiptTable(ctx, db, kind)
	if err != nil || a.writable {
		return a, err
	}
	d := s.liveService().dispatch
	if d != nil {
		// Don't issue denied DDL on every turn. A table provisioned by
		// someone else is detected immediately by the check above.
		if retry, ok := d.receiptRetry.Load(source); ok && time.Now().Before(retry.(time.Time)) {
			return chatReceiptAccess{}, nil
		}
	}
	var setupErr error
	if !a.exists {
		if kind == "postgres" || kind == "postgresql" {
			// Another replica may win CREATE SCHEMA. Try the table in
			// either case, using a fresh autocommit statement.
			setupErr = ensureStoreSchema(ctx, db, "postgres", defaultStoreSchema)
		}
		plans, err := storePlans(kind, defaultStoreSchema, "receipt")
		if err != nil {
			return chatReceiptAccess{}, err
		}
		createErr := createStoreTable(ctx, db, kind, plans[0])
		setupErr = errors.Join(setupErr, createErr)
		a, err = inspectChatReceiptTable(ctx, db, kind)
		if err != nil || a.writable {
			return a, err
		}
	}
	if d != nil {
		d.receiptRetry.Store(source, time.Now().Add(time.Minute))
	}
	if s.log != nil {
		s.log.Warnw("Chat writes cannot be verified after a crash. Check receipt table permissions and schema.",
			"source", source, "table", table, "error", setupErr)
	}
	return chatReceiptAccess{}, nil
}

// SQLite permits one writer per file. Staging through a second pool for
// the same file would wait for our own uncommitted business transaction.
func sameChatSQLiteFile(ctx context.Context, source, store *sql.DB) (bool, error) {
	const query = "SELECT file FROM pragma_database_list WHERE name='main'"
	var a, b string
	if err := source.QueryRowContext(ctx, query).Scan(&a); err != nil {
		return false, err
	}
	if err := store.QueryRowContext(ctx, query).Scan(&b); err != nil {
		return false, err
	}
	return a != "" && a == b, nil
}

func (m chatMutation) save(ctx context.Context, tx *sql.Tx, expected, state string, data []byte) error {
	if _, err := m.j.lock(ctx, tx, false); err != nil {
		return err
	}
	r, err := m.j.st.statement(privateChangeReceipt).Exec(ctx, tx, state, string(data), chatStepKind, m.step, m.j.id, expected)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errChatFenced
	}
	return nil
}

// Register a random rollback marker before the destination transaction.
// The cleanup intent is durable before writing the marker, even if the
// user cancels the chat before the transaction begins.
func (m *chatMutation) prepare(ctx context.Context, db *sql.DB, source, kind string) error {
	j := m.j
	id := m.receiptID()
	if m.prepared.Marker == "" {
		m.prepared = chatPreparedResult{Source: source, Kind: kind, Marker: taskRandomHex()}
		data, err := json.Marshal(m.prepared)
		if err != nil {
			return err
		}
		if err := j.txn(ctx, func(tx *sql.Tx) error {
			if err := m.save(ctx, tx, m.expected, m.expected, data); err != nil {
				return err
			}
			return j.recordReceipt(ctx, tx, chatReceiptRef{id, m.prepared.Marker, source, kind})
		}); err != nil {
			return err
		}
	} else if m.prepared.Source != source || m.prepared.Kind != kind {
		return errChatChanged
	}
	_, err := storeAutocommit(ctx, db, kind, storeStatement(kind, defaultStoreSchema, privateWriteReceipt), id, m.prepared.Marker, storeNow())
	if err == nil {
		return nil
	}
	// A previous attempt may already have installed this exact marker.
	var gotID, got string
	if e := storeStatement(kind, defaultStoreSchema, privateReadReceipt).Row(ctx, db, id).Scan(&gotID, &got); e != nil {
		return err
	}
	if gotID != id || got != m.prepared.Marker {
		return errChatUncertain
	}
	return nil
}

// A conditional write takes the destination row lock. A snapshot read alone
// can still see the old marker while the original COMMIT is in progress.
func advanceChatReceipt(ctx context.Context, tx *sql.Tx, kind, id, from, to string) error {
	r, err := storeStatement(kind, defaultStoreSchema, privateAdvanceReceipt).Exec(ctx, tx, to, id, from)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errChatUnavailable
	}
	return nil
}

func (m chatMutation) confirm(ctx context.Context, tx *sql.Tx, ref chatReceiptRef) error {
	if m.prepared.Marker == "" {
		return m.j.recordReceipt(ctx, tx, ref)
	}
	r, err := m.j.st.statement(privateConfirmCleanup).Exec(ctx, tx, ref.proof, ref.id, m.j.id, m.prepared.Marker)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errChatFenced
	}
	return nil
}

func (m *chatMutation) execute(ctx context.Context, source, kind string, execute func(*sql.DB, *sql.Tx) (*core.Result, error)) (bool, error) {
	j := m.j
	db := j.s.dbs()[source]
	if db == nil || chatReceiptTable(kind) == "" {
		return false, nil
	}
	local := db == j.st.db
	if !local && normalizeDBType(kind) == "sqlite" && normalizeDBType(j.st.dbType) == "sqlite" {
		same, err := sameChatSQLiteFile(ctx, db, j.st.db)
		if err != nil {
			return false, err
		}
		local = same
	}
	if local && (kind == "mysql" || kind == "mariadb") {
		var engine string
		err := db.QueryRowContext(ctx, "SELECT engine FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?", j.st.schema+"_"+authStoreTable).Scan(&engine)
		if err != nil || !strings.EqualFold(engine, "InnoDB") {
			return false, err
		}
	}
	if !local {
		access, err := j.s.ensureChatReceiptTable(ctx, db, source, kind)
		if !core.SourceAccessStillCurrent(ctx) {
			return false, j.fail(errChatAccess)
		}
		if !access.writable || err != nil {
			return false, err
		}
		if access.updatable && m.expected == "plan:"+m.sig {
			if err := m.prepare(ctx, db, source, kind); err != nil {
				return true, j.fail(err)
			}
		} else if m.prepared.Marker != "" {
			return true, j.fail(errChatAccess)
		}
	} else if m.prepared.Marker != "" {
		return true, j.fail(errChatChanged)
	}
	// The destination transaction is never inside a busy-retry loop.
	// Only the fenced, installation-side staging update can be retried.
	var ready bool
	err := storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
		var claimed string
		if m.prepared.Marker != "" {
			id := m.receiptID()
			claimed = taskRandomHex()
			if err := advanceChatReceipt(ctx, tx, kind, id, m.prepared.Marker, claimed); err != nil {
				return j.fail(err)
			}
		}
		result, err := execute(db, tx)
		if err != nil {
			return err
		}
		raw, err := gjagent.MarshalMutationResult(result)
		if err != nil {
			return err
		}
		if local {
			err = m.save(ctx, tx, m.expected, "written:"+m.sig, raw)
		} else {
			p := chatPreparedResult{Source: source, Kind: kind, Result: raw, Marker: m.prepared.Marker}
			id, proof := m.proof(p)
			staged, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if claimed != "" {
				err = advanceChatReceipt(ctx, tx, kind, id, claimed, proof)
			} else {
				_, err = storeStatement(kind, defaultStoreSchema, privateWriteReceipt).Exec(ctx, tx, id, proof, storeNow())
			}
			if err != nil {
				return err
			}
			m.receipt = &chatReceiptRef{id, proof, source, kind}
			if err := j.txn(ctx, func(store *sql.Tx) error {
				return m.save(ctx, store, m.expected, "proof:"+m.sig, staged)
			}); err != nil {
				return err
			}
		}
		ready = err == nil
		return err
	})
	if err != nil && ready {
		// The connection may have failed while returning COMMIT. Let a
		// fresh attempt inspect the durable state before settling the run.
		return true, j.fail(errChatUnavailable)
	}
	m.saved = local && err == nil
	return true, err
}

// Reconcile before rebuilding Ax's control flow. Never hold a connection to
// the installation store while reading a receipt from a separate source.
func (j *chatJournal) verifyReceipts(ctx context.Context) error {
	rows, err := j.st.statement(privateWrittenReceipts).Query(ctx, j.st.db, chatStepKind, j.id)
	if err != nil {
		return err
	}
	type stagedStep struct {
		step, state string
		data        []byte
	}
	defer rows.Close()
	var steps []stagedStep
	for rows.Next() {
		var s stagedStep
		if err := rows.Scan(&s.step, &s.state, &s.data); err != nil {
			return err
		}
		steps = append(steps, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range steps {
		var p chatPreparedResult
		if json.Unmarshal(s.data, &p) != nil || len(p.Result) == 0 || chatReceiptTable(p.Kind) == "" {
			return errChatUncertain
		}
		if !j.s.conf().MCP.AllowMutations || !core.SourceAccessAllowed(ctx, p.Source, true) || !core.SourceAccessStillCurrent(ctx) {
			return errChatAccess
		}
		db := j.s.dbs()[p.Source]
		if db == nil {
			return errChatUnavailable
		}
		access, err := inspectChatReceiptTable(ctx, db, p.Kind)
		if err != nil {
			return err
		}
		if !access.readable {
			return errChatUncertain
		}
		m := chatMutation{j: j, step: s.step, sig: strings.TrimPrefix(s.state, "proof:"), prepared: p}
		id, want := m.proof(p)
		// Keep the indexed lookup and verify both values byte for byte.
		// Existing source tables can have a case-insensitive collation.
		var gotID, got string
		err = storeStatement(p.Kind, defaultStoreSchema, privateReadReceipt).Row(ctx, db, id).Scan(&gotID, &got)
		if err == nil && gotID == id && p.Marker != "" && got == p.Marker && got != want {
			// Prove rollback by obtaining the marker exclusively, then
			// leave it intact. A late commit changes it and forces a new
			// verification pass. Missing evidence never authorizes replay.
			if !access.updatable {
				return errChatAccess
			}
			probe, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			err = advanceChatReceipt(ctx, probe, p.Kind, id, p.Marker, taskRandomHex())
			if rollback := probe.Rollback(); rollback != nil {
				return rollback
			}
			if err != nil {
				return err
			}
			p.Result = nil
			data, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if err := j.txn(ctx, func(tx *sql.Tx) error { return m.save(ctx, tx, s.state, "plan:"+m.sig, data) }); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, sql.ErrNoRows) || err == nil && (gotID != id || got != want) {
			return errChatUncertain
		}
		if err != nil {
			return fmt.Errorf("read mutation receipt: %w", err)
		}
		if err := j.txn(ctx, func(tx *sql.Tx) error {
			if err := m.save(ctx, tx, s.state, "written:"+m.sig, p.Result); err != nil {
				return err
			}
			return m.confirm(ctx, tx, chatReceiptRef{id, want, p.Source, p.Kind})
		}); err != nil {
			return err
		}
	}
	return nil
}
