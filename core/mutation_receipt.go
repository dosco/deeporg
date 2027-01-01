package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
)

const mutationReceiptTable = "_graphjin_mutation_receipts"

const mutationReceiptDDL = `
type _graphjin_mutation_receipts {
	receipt_id: Varchar! @type(args: "64") @id
	request_hash: Varchar! @type(args: "64")
}
`

var (
	ErrIdempotencyConflict    = errors.New("idempotency key already used for a different mutation")
	ErrIdempotencyUnavailable = errors.New("mutation cannot share a transaction with a durable receipt")
)

// MutationReceipt identifies a committed mutation. Replay acknowledges the
// original commit without disclosing a previously returned data selection.
type MutationReceipt struct {
	ID     string `json:"id"`
	Replay bool   `json:"replay"`
}

// MutationReceiptDDL returns the additive migration for a source that will
// accept GraphQLWithReceipt calls. Apply it to the source's default schema.
func MutationReceiptDDL(kind string) (string, error) {
	if warehouseMutationJournal(kind) {
		return warehouseReceiptDDL(kind), nil
	}
	plans, err := compileMutationStoreDDL(kind, mutationReceiptDDL)
	if err != nil {
		return "", err
	}
	return plans[0].Create, nil
}

// GraphQLWithReceipt applies one single-source mutation per caller, namespace,
// source and key. The caller must reuse the same operation and variables on
// retry. The source commits the receipt and the write in one transaction.
func (g *GraphJin) GraphQLWithReceipt(ctx context.Context, key, query string, vars json.RawMessage, rc *RequestConfig) (*Result, MutationReceipt, error) {
	return g.graphQLMutationReceipt(ctx, key, query, vars, rc, false, nil)
}

// InspectMutationReceipt checks the existing proof for this authorized
// operation without running it or reserving a key. A zero receipt means the
// destination has no committed proof for the request.
func (g *GraphJin) InspectMutationReceipt(ctx context.Context, key, query string, vars json.RawMessage, rc *RequestConfig) (MutationReceipt, error) {
	_, receipt, err := g.graphQLMutationReceipt(ctx, key, query, vars, rc, true, nil)
	return receipt, err
}

// GraphQLWithReviewedReceipt rechecks a durable row preview and commits the
// authorized mutation and its receipt in one serializable SQL transaction.
// The host must derive review from the approved mutation and bind the review
// and its digest to the approval. A committed replay skips the row recheck.
func (g *GraphJin) GraphQLWithReviewedReceipt(ctx context.Context, key, query string, vars json.RawMessage, rc *RequestConfig, review RowReview, digest string) (*Result, MutationReceipt, error) {
	guard := &receiptRowReview{source: review.Source, digest: digest, rows: &review}
	return g.graphQLMutationReceipt(ctx, key, query, vars, rc, false, guard)
}

// InspectReviewedMutationReceipt checks proof under the caller's current
// permissions. It never reads the reviewed rows or runs the mutation.
func (g *GraphJin) InspectReviewedMutationReceipt(ctx context.Context, key, query string, vars json.RawMessage, rc *RequestConfig, source, digest string) (MutationReceipt, error) {
	guard := &receiptRowReview{source: source, digest: digest}
	_, receipt, err := g.graphQLMutationReceipt(ctx, key, query, vars, rc, true, guard)
	return receipt, err
}

type receiptRowReview struct {
	source, digest string
	rows           *RowReview
	apply          func(context.Context, *sql.Tx, func(context.Context) error) error
}

func (g *GraphJin) graphQLMutationReceipt(ctx context.Context, key, query string, vars json.RawMessage, rc *RequestConfig, inspect bool, review *receiptRowReview) (*Result, MutationReceipt, error) {
	header, err := graph.FastParseBytes([]byte(query))
	if err != nil {
		return nil, MutationReceipt{}, err
	}
	if qcode.GetQTypeByName(header.Operation) != qcode.QTMutation ||
		header.Name == "IntrospectionQuery" || rc != nil && (rc.Tx != nil || len(rc.Vars) != 0) {
		return nil, MutationReceipt{}, ErrIdempotencyUnavailable
	}
	engine, err := g.getEngine()
	if err != nil {
		return nil, MutationReceipt{}, err
	}
	req := engine.newGraphqlReq(rc, qcode.QTMutation, header.Name, []byte(query), vars)
	if review != nil && review.rows != nil {
		rows := *review.rows
		if rows.impact != nil && rows.impact.scenarios != nil {
			expected, err := canonicalBindings(rows.Variables)
			actual, bindErr := canonicalBindings(vars)
			if rows.impact.scenarios.plan.Mutation != query || err != nil || bindErr != nil || !bytes.Equal(expected, actual) {
				return nil, MutationReceipt{}, ErrReviewedDataChanged
			}
		}
		namespace := rows.Namespace
		if namespace == "" {
			namespace = engine.namespace
		}
		if namespace != req.namespace {
			return nil, MutationReceipt{}, ErrReviewedDataChanged
		}
		review.apply = func(ctx context.Context, tx *sql.Tx, apply func(context.Context) error) error {
			return g.ApplyReviewedRowsTx(WithSourceUsage(ctx, nil), tx, rows, review.digest, apply)
		}
	}
	ctx, receipt, err := engine.mutationReceiptContext(ctx, req, key, inspect, review)
	if err != nil {
		return nil, MutationReceipt{}, err
	}
	ctx, span := engine.spanStart(ctx, "GraphJin Mutation With Receipt")
	defer span.End()
	result, err := engine.queryWithResult(ctx, req)
	return result, *receipt, err
}

func (engine *graphjinEngine) receiptContext(ctx context.Context, req GraphqlReq, key string) (context.Context, *MutationReceipt, error) {
	return engine.mutationReceiptContext(ctx, req, key, false, nil)
}

func (engine *graphjinEngine) mutationReceiptContext(ctx context.Context, req GraphqlReq, key string, inspect bool, review *receiptRowReview) (context.Context, *MutationReceipt, error) {
	if len(key) > 256 || strings.TrimSpace(key) == "" {
		return ctx, nil, errors.New("provide an idempotency key of at most 256 bytes")
	}
	if _, observing := ctx.Value(operationJournalKey{}).(operationJournal); observing {
		return ctx, nil, ErrIdempotencyUnavailable
	}
	query, vars := string(req.query), req.vars
	user := ctx.Value(UserIDKey)
	switch user.(type) {
	case string, int, int64:
		if fmt.Sprint(user) == "" {
			return ctx, nil, errors.New("idempotent mutation requires an authenticated identity")
		}
	default:
		return ctx, nil, errors.New("idempotent mutation requires an authenticated identity")
	}
	scope, err := revisionAccountScope(ctx)
	if err != nil {
		return ctx, nil, err
	}
	request, err := receiptRequestHash(query, vars)
	if err != nil {
		return ctx, nil, err
	}
	if review != nil {
		if review.source == "" || review.digest == "" {
			return ctx, nil, ErrReviewedDataChanged
		}
		request = receiptHash([]byte("reviewed\x00" + request + "\x00" + review.digest))
	}
	var receipt MutationReceipt
	journal := func(ctx context.Context, source, _ string, run func(*sql.DB, *sql.Tx) (*Result, error)) (bool, error) {
		db, ok := engine.GetDatabase(source)
		if !ok || db.db == nil {
			return true, ErrIdempotencyUnavailable
		}
		if review != nil {
			if review.source != source {
				return true, ErrReviewedDataChanged
			}
			switch db.dbtype {
			case "sqlite", "sqlite3", "postgres", "mysql", "mariadb":
			default:
				return true, ErrIdempotencyUnavailable
			}
		}
		commands, err := db.mutationReceiptCommands(ctx)
		if err != nil {
			return true, err
		}
		id := scopedMutationReceiptID(source, req.namespace, scope, user, key)
		if inspect {
			committed, err := commands.lookup(ctx, db.db, id)
			if errors.Is(err, sql.ErrNoRows) {
				return true, nil
			}
			if err != nil {
				return true, err
			}
			if committed != request {
				return true, ErrIdempotencyConflict
			}
			if !SourceAccessStillCurrent(ctx) {
				return true, ErrIdempotencyUnavailable
			}
			receipt = MutationReceipt{ID: id, Replay: true}
			return true, nil
		}
		var options *sql.TxOptions
		if review != nil {
			options = &sql.TxOptions{Isolation: sql.LevelSerializable}
			write := run
			run = func(pool *sql.DB, tx *sql.Tx) (*Result, error) {
				var res *Result
				check := withSourceAccessTransaction(ctx, pool, tx)
				err := review.apply(check, tx, func(context.Context) error {
					var err error
					res, err = write(pool, tx)
					return err
				})
				return res, err
			}
		}
		replayed, err := commands.execute(ctx, db, id, request, run, options)
		if err == nil {
			receipt = MutationReceipt{ID: id, Replay: replayed}
		}
		return true, err
	}
	ctx = withCoreMutationJournal(ctx, query, journal, func() error { return ErrIdempotencyUnavailable })
	return ctx, &receipt, nil
}

func scopedMutationReceiptID(source, namespace, scope string, user any, key string) string {
	namedScope, _ := json.Marshal([]string{source, namespace, scope, fmt.Sprint(user), key})
	return receiptHash(namedScope)
}

func receiptRequestHash(query string, vars json.RawMessage) (string, error) {
	var values map[string]any
	if len(vars) != 0 {
		d := json.NewDecoder(bytes.NewReader(vars))
		d.UseNumber()
		if err := d.Decode(&values); err != nil || !json.Valid(vars) {
			return "", errors.New("invalid mutation variables")
		}
	}
	payload, err := json.Marshal(struct {
		Query string
		Vars  map[string]any
	}{query, values})
	if err != nil {
		return "", err
	}
	return receiptHash(payload), nil
}

func receiptHash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

type mutationReceiptCommands struct {
	advance func(context.Context, *sql.Tx, string, string, string) error
	claim   func(context.Context, *sql.Tx, string, string) error
	lookup  func(context.Context, *sql.DB, string) (string, error)
}

func (db *dbContext) mutationReceiptCommands(ctx context.Context) (mutationReceiptCommands, error) {
	var commands mutationReceiptCommands
	if warehouseMutationJournal(db.dbtype) {
		return db.warehouseReceiptCommands(ctx)
	}
	if db.dbtype == "mongodb" {
		if err := db.checkMongoJournalStorage(ctx, mutationReceiptTable); err != nil {
			return commands, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
		}
		commands.claim = func(ctx context.Context, tx *sql.Tx, id, request string) error {
			const insert = `{"operation":"insertOne","collection":"` + mutationReceiptTable + `","document":{"_id":"$1","request_hash":"$2"}}`
			_, err := databaseExec(ctx, tx, insert, id, request)
			return err
		}
		commands.lookup = func(ctx context.Context, db *sql.DB, id string) (string, error) {
			const find = `{"operation":"findOne","collection":"` + mutationReceiptTable + `","filter":{"_id":"$1"}}`
			var raw []byte
			if err := databaseQueryRow(ctx, db, find, id).Scan(&raw); err != nil {
				return "", err
			}
			var receipt *struct {
				RequestHash string `json:"request_hash"`
			}
			if err := json.Unmarshal(raw, &receipt); err != nil {
				return "", err
			}
			if receipt == nil {
				return "", sql.ErrNoRows
			}
			return receipt.RequestHash, nil
		}
		return commands, nil
	}
	plans, err := compileMutationStoreDDL(db.dbtype, mutationReceiptDDL)
	if err != nil {
		return commands, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
	}
	table, err := db.schema.Find(db.schema.DBSchema(), mutationReceiptTable)
	if err != nil || len(table.PrimaryCols) != 1 || table.PrimaryCols[0].Name != "receipt_id" {
		return commands, fmt.Errorf("%w: provision the private receipt table with receipt_id as its primary key", ErrIdempotencyUnavailable)
	}
	if !db.baseRelation(ctx, table) {
		return commands, fmt.Errorf("%w: receipt storage must be a base table", ErrIdempotencyUnavailable)
	}
	if db.dbtype == "mysql" || db.dbtype == "mariadb" {
		var engine string
		err := databaseQueryRow(ctx, db.db, "SELECT engine FROM information_schema.tables WHERE table_schema=? AND table_name=?", table.SQLSchema(), table.SQLName()).Scan(&engine)
		if err != nil || !strings.EqualFold(engine, "InnoDB") {
			return commands, fmt.Errorf("%w: receipt storage must use InnoDB", ErrIdempotencyUnavailable)
		}
	}
	store := NewStoreCompiler(db.dbtype, plans)
	insert := store.Prepare(`mutation { _graphjin_mutation_receipts(insert: {receipt_id: $v1, request_hash: $v2}) { affected_rows } }`)
	lookup := store.Prepare(`query { _graphjin_mutation_receipts(where: {receipt_id: {eq: $v1}}) { request_hash } }`)
	commands.advance = func(ctx context.Context, tx *sql.Tx, id, prior, next string) error {
		if db.dbtype == "mysql" || db.dbtype == "mariadb" {
			if err := requireInnoDB(ctx, tx, table); err != nil {
				return err
			}
		}
		step := store.Prepare(`mutation { _graphjin_mutation_receipts(where:{receipt_id:{eq:$v2},request_hash:{exact:$v3}},update:{request_hash:$v1}) { affected_rows } }`)
		if err := step.ExecRevision(ctx, tx, next, id, prior); err != nil {
			return err
		}
		var proof string
		if err := lookup.Row(ctx, tx, id).Scan(&proof); err != nil {
			return err
		}
		if proof != next {
			return ErrGoalRecovery
		}
		return nil
	}
	commands.claim = func(ctx context.Context, tx *sql.Tx, id, request string) error {
		if db.dbtype == "mysql" || db.dbtype == "mariadb" {
			if err := requireInnoDB(ctx, tx, table); err != nil {
				return fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
			}
		}
		_, err := insert.Exec(ctx, tx, id, request)
		return err
	}
	commands.lookup = func(ctx context.Context, db *sql.DB, id string) (string, error) {
		var request string
		err := lookup.Row(ctx, db, id).Scan(&request)
		return request, err
	}
	return commands, errors.Join(insert.Err(), lookup.Err())
}

func (c mutationReceiptCommands) execute(ctx context.Context, db *dbContext, id, request string, run func(*sql.DB, *sql.Tx) (*Result, error), options *sql.TxOptions) (bool, error) {
	kind := db.dbtype
	if required, _ := ctx.Value(matchTransactionRequiredKey{}).(bool); required && options == nil {
		options = matchTransactionOptions(kind)
	}
	if ctx.Value(strictActionIsolationKey{}) != nil && kind != "oracle" {
		options = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	if kind == "mongodb" || kind == "bigquery" {
		options = &sql.TxOptions{Isolation: sql.LevelSnapshot}
	}
	for attempt := 0; ; attempt++ {
		replayed, claimFailed, err := c.try(ctx, db, options, id, request, run)
		var transient interface{ HasErrorLabel(string) bool }
		retry := kind == "mongodb" && errors.As(err, &transient) && transient.HasErrorLabel("TransientTransactionError") ||
			kind == "bigquery" && bigQueryWriteConflict(err)
		if attempt >= 3 || !claimFailed || !retry {
			return replayed, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(time.Duration(25*(1<<attempt)) * time.Millisecond):
		}
	}
}

func (c mutationReceiptCommands) try(ctx context.Context, db *dbContext, options *sql.TxOptions, id, request string, run func(*sql.DB, *sql.Tx) (*Result, error)) (bool, bool, error) {
	var claimFailed bool
	_, err := db.runWriteTransaction(ctx, options, func(ctx context.Context, tx *sql.Tx) error {
		ctx = withSourceAccessTransaction(ctx, db.db, tx)
		if !SourceAccessStillCurrent(ctx) {
			return errors.New("account source access changed before mutation")
		}
		if err := c.claim(ctx, tx, id, request); err != nil {
			claimFailed = true
			return err
		}
		if _, err := run(db.db, tx); err != nil {
			return err
		}
		if !SourceAccessStillCurrent(ctx) {
			return errors.New("account source access changed before mutation commit")
		}
		return nil
	})
	if !claimFailed {
		return false, false, err
	}
	if errors.Is(err, errWarehouseReceiptReplay) {
		return true, false, nil
	}
	if errors.Is(err, ErrIdempotencyConflict) {
		return false, false, err
	}
	// A failed unique insert can abort the current transaction. Re-read
	// after rollback so a competing successful claim is visible.
	committed, readErr := c.lookup(ctx, db.db, id)
	if readErr != nil {
		if errors.Is(readErr, sql.ErrNoRows) {
			return false, true, err
		}
		return false, false, errors.Join(err, readErr)
	}
	if committed != request {
		return false, false, ErrIdempotencyConflict
	}
	return true, false, nil
}
