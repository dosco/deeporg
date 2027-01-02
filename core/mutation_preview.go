package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"weak"

	"github.com/dosco/graphjin/core/v4/internal/graph"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

var ErrReviewedDataChanged = errors.New("reviewed data changed before mutation")
var ErrMutationPreviewUnavailable = errors.New("mutation requires one source with transactional review support")

// ReviewQuery selects the data an application shows before committing a
// mutation. Both preview and confirmation bypass the response cache.
type ReviewQuery struct {
	Query     string
	Variables json.RawMessage
}

// MutationPreview contains the reviewed selection before and after running
// the mutation in a rolled-back transaction. Confirmation applies the
// original operation only if the reviewed selection still matches.
type MutationPreview struct {
	Before, After json.RawMessage
	Mutation      json.RawMessage
	Targets       []MutationEventTarget
	proof         *reviewProof
}

type reviewProof struct {
	generation weak.Pointer[graphjinEngine]
	review     ReviewQuery
	mutation   string
	variables  json.RawMessage
	namespace  *string
	scope      string
	source     string
	digest     string
	after      string // optional exact outcome after the write
}

type reviewedMutationPointKey struct{}
type reviewedMutationPoint struct{ schema, table, key string }

func (s *gstate) reviewedRowKey(ctx context.Context, key *qcode.Exp, table sdata.DBTable) (reviewedMutationPoint, error) {
	values := make(map[string]string)
	if err := s.rowEqualityFilter(ctx, key, table.Name, values); err != nil {
		return reviewedMutationPoint{}, err
	}
	bound, err := json.Marshal(values)
	return reviewedMutationPoint{schema: table.Schema, table: table.Name, key: string(bound)}, err
}

func needsRevisionReview(kind string) bool {
	return kind == "mongodb" || warehouseMutationJournal(kind)
}

func (s *gstate) checkReviewedPoint(ctx context.Context, expected reviewedMutationPoint) error {
	qc, op := s.qcode(), s.r.document
	if expected.key == "" || qc == nil || op == nil || len(qc.Selects) != 1 || len(qc.Roots) != 1 || qc.Remotes != 0 ||
		s.gj.abacEnabled || s.gj.conf.SetUserID || len(op.Fields) == 0 || len(op.Fields[0].Args) != 1 ||
		op.Fields[0].Args[0].Name != "id" {
		return fmt.Errorf("%w: this source needs a reviewed point query for a revision-checked update", ErrMutationPreviewUnavailable)
	}
	root := qc.Selects[qc.Roots[0]]
	if !root.Singular || root.GlobalAgg || root.GroupCols || root.Ti.Type != "" {
		return ErrMutationPreviewUnavailable
	}
	s.setDefaultVars()
	key, err := s.getTargetDBCtx().qcodeCompiler.CompileRowKey(root, op.Fields[0].Args[0])
	if err != nil {
		return err
	}
	actual, err := s.reviewedRowKey(ctx, key, root.Ti)
	if err != nil || actual != expected {
		return fmt.Errorf("%w: review and write must select the same revisioned row", ErrMutationPreviewUnavailable)
	}
	return nil
}

// PreviewMutation runs a trusted embedding's local mutation and rolls back.
// The caller is responsible for selecting sources whose triggers and custom
// functions have no external effects. Sequences can advance on rollback.
func (g *GraphJin) PreviewMutation(ctx context.Context, review ReviewQuery, mutation string, vars json.RawMessage, rc *RequestConfig) (MutationPreview, error) {
	var preview MutationPreview
	scope, err := mutationReviewScope(ctx, rc)
	if err != nil {
		return preview, err
	}
	proof := &reviewProof{
		review:   ReviewQuery{Query: review.Query, Variables: cloneBytes(review.Variables)},
		mutation: mutation, variables: cloneBytes(vars), scope: scope,
	}
	if rc != nil {
		if ns, ok := rc.GetNamespace(); ok {
			proof.namespace = &ns
		}
	}
	_, err = g.runReviewedMutation(ctx, proof, func(ctx context.Context, engine *graphjinEngine, db *dbContext, owned *ownedTransaction, run func(*sql.DB, *sql.Tx) (*Result, error)) error {
		tx := owned.tx
		return owned.runPreview(ctx, func(ctx context.Context) error {
			before, err := engine.readReviewedData(ctx, db, tx, proof)
			if err != nil {
				return err
			}
			res, err := run(db.db, tx)
			if err != nil {
				return err
			}
			after, err := engine.readReviewedData(ctx, db, tx, proof)
			if err != nil {
				return err
			}
			proof.generation = weak.Make(engine)
			proof.source, proof.digest = db.name, receiptHash(before)
			preview.Before = before
			preview.After = after
			preview.Mutation = cloneBytes(res.Data)
			preview.Targets = res.mutationTargets
			if preview.Targets == nil {
				preview.Targets = mutationTargets(res.qc)
			}
			return nil
		})
	})
	if err != nil {
		return MutationPreview{}, err
	}
	preview.proof = proof
	return preview, nil
}

// ApplyReviewedMutation compares the reviewed selection and applies the
// original mutation on the same transaction. A concurrent transaction can
// also cause the database to abort the operation with a serialization error.
func (g *GraphJin) ApplyReviewedMutation(ctx context.Context, preview MutationPreview) (*Result, error) {
	proof := preview.proof
	if proof == nil {
		return nil, ErrReviewedDataChanged
	}
	scope, err := mutationReviewScope(ctx, nil)
	if err != nil {
		return nil, err
	}
	if proof.scope != scope {
		return nil, ErrReviewedDataChanged
	}
	return g.runReviewedMutation(ctx, proof, func(ctx context.Context, engine *graphjinEngine, db *dbContext, owned *ownedTransaction, run func(*sql.DB, *sql.Tx) (*Result, error)) error {
		_, err := owned.runWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
			if db.name != proof.source {
				return ErrReviewedDataChanged
			}
			observed, err := engine.readReviewedData(ctx, db, tx, proof)
			if err != nil {
				return err
			}
			return applyIfReviewed(ctx, receiptHash(observed), proof.digest, func(context.Context) error {
				if _, err := run(db.db, tx); err != nil {
					return err
				}
				if proof.after != "" {
					resulting, err := engine.readReviewedData(ctx, db, tx, proof)
					if err != nil {
						return err
					}
					if receiptHash(resulting) != proof.after || g.Load() != engine || !SourceAccessStillCurrent(ctx) {
						return ErrReviewedDataChanged
					}
				}
				return nil
			})
		})
		return err
	})
}

type reviewedMutationRunner func(context.Context, *graphjinEngine, *dbContext, *ownedTransaction, func(*sql.DB, *sql.Tx) (*Result, error)) error

func (g *GraphJin) runReviewedMutation(ctx context.Context, proof *reviewProof, callback reviewedMutationRunner) (*Result, error) {
	engine, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	// A reload or another GraphJin instance can point the same source name
	// at a different database, even when the reviewed rows look identical.
	if proof.digest != "" && proof.generation.Value() != engine {
		return nil, ErrReviewedDataChanged
	}
	header, err := graph.FastParseBytes([]byte(proof.mutation))
	if err != nil {
		return nil, err
	}
	if qcode.GetQTypeByName(header.Operation) != qcode.QTMutation || header.Name == "IntrospectionQuery" {
		return nil, ErrMutationPreviewUnavailable
	}
	used := false
	ctx = withCoreMutationJournal(ctx, proof.mutation, func(ctx context.Context, source, kind string, run func(*sql.DB, *sql.Tx) (*Result, error)) (bool, error) {
		db, ok := engine.GetDatabase(source)
		if !ok || db.db == nil {
			return true, ErrMutationPreviewUnavailable
		}
		switch kind {
		case "sqlite", "postgres", "mysql", "mariadb", "mssql", "oracle", "mongodb", "bigquery", "snowflake", "redshift":
		default:
			return true, fmt.Errorf("%w: %s", ErrMutationPreviewUnavailable, kind)
		}
		var owned *ownedTransaction
		var err error
		if needsRevisionReview(kind) {
			point, _ := ctx.Value(reviewedMutationPointKey{}).(reviewedMutationPoint)
			if point.key == "" || db.singleDocumentRevisions || kind == "redshift" && db.dbinfo.Version == 1 {
				return true, fmt.Errorf("%w: %s requires a transactional revision-checked update", ErrMutationPreviewUnavailable, kind)
			}
			var options *sql.TxOptions
			if kind == "mongodb" || kind == "bigquery" {
				options = &sql.TxOptions{Isolation: sql.LevelSnapshot}
			}
			owned, err = db.beginOwnedTransaction(ctx, options)
		} else if kind == "oracle" {
			// Oracle's serializable isolation is snapshot isolation. Lock the
			// reviewed tables before the read to protect against write skew.
			owned, err = db.beginOwnedTransaction(ctx, nil)
		} else {
			owned, err = db.beginReviewedTransaction(ctx)
		}
		if err != nil {
			return true, err
		}
		defer owned.rollback() //nolint:errcheck
		used = true
		return true, callback(ctx, engine, db, owned, run)
	}, func() error { return ErrMutationPreviewUnavailable })
	rc := &RequestConfig{ns: proof.namespace}
	req := engine.newGraphqlReq(rc, qcode.QTMutation, header.Name, []byte(proof.mutation), proof.variables)
	res, err := engine.queryWithResult(ctx, req)
	if !used && err == nil {
		return nil, ErrMutationPreviewUnavailable
	}
	return res, err
}

func (db *dbContext) beginReviewedTransaction(ctx context.Context) (*ownedTransaction, error) {
	if db.dbtype != "oracle" {
		return db.beginOwnedTransaction(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	}
	owned, err := db.beginOwnedTransaction(ctx, nil)
	if err != nil {
		return nil, err
	}
	// go-ora accepts only default isolation in BeginTx. Oracle permits the
	// isolation level to be supplied in the transaction's first statement.
	if _, err := databaseExec(ctx, owned.tx, "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"); err != nil {
		_ = owned.rollback()
		return nil, err
	}
	return owned, nil
}

func (engine *graphjinEngine) readReviewedData(ctx context.Context, db *dbContext, tx *sql.Tx, proof *reviewProof) (json.RawMessage, error) {
	return engine.readReviewedBatch(ctx, db, tx, proof, nil)
}

func (engine *graphjinEngine) readReviewedBatch(ctx context.Context, db *dbContext, tx *sql.Tx, proof *reviewProof, checked map[[2]string]bool) (json.RawMessage, error) {
	read := proof.review
	header, err := graph.FastParseBytes([]byte(read.Query))
	if err != nil {
		return nil, err
	}
	if qcode.GetQTypeByName(header.Operation) != qcode.QTQuery {
		return nil, errors.New("review selection must be a query")
	}
	rc := &RequestConfig{Tx: tx, ns: proof.namespace}
	req := engine.newGraphqlReq(rc, qcode.QTQuery, header.Name, []byte(read.Query), read.Variables)
	s, err := newGState(ctx, engine, req)
	if err != nil {
		return nil, err
	}
	if err := s.routeOperation(); err != nil {
		return nil, err
	}
	if s.multiDB || s.getTargetDBCtx() != db {
		return nil, errors.New("review selection must use the mutation's source")
	}
	if err := s.compileAndAuthorize(ctx); err != nil {
		return nil, err
	}
	if needsRevisionReview(db.dbtype) {
		point, _ := ctx.Value(reviewedMutationPointKey{}).(reviewedMutationPoint)
		if err := s.checkReviewedPoint(ctx, point); err != nil {
			return nil, err
		}
	}
	if db.dbtype != "mongodb" && !s.baseTableReadChecked(ctx, checked) {
		return nil, errors.New("review selection must use local base tables")
	}
	if db.dbtype == "oracle" {
		plan, _ := describePlan(db.name, "database", s.qcode(), nil)
		quote := db.psqlCompiler.GetDialect().QuoteIdentifier
		tables := make([]string, 0, len(plan.Uses))
		for _, use := range plan.Uses {
			table, err := db.schema.Find(use.Schema, use.Table)
			if err != nil {
				return nil, err
			}
			name := quote(table.SQLName())
			if schema := table.SQLSchema(); schema != "" {
				name = quote(schema) + "." + name
			}
			tables = append(tables, name)
		}
		slices.Sort(tables)
		for _, table := range slices.Compact(tables) {
			if _, err := databaseExec(ctx, tx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return nil, err
			}
		}
	}
	s.setDefaultVars()
	if err := s.execute(WithoutDataCache(ctx)); err != nil {
		return nil, err
	}
	var normalized bytes.Buffer
	data := s.data
	if engine.conf.CacheTrackingEnabled {
		data = stripGjIdFields(data)
	}
	if err := json.Compact(&normalized, data); err != nil {
		return nil, err
	}
	return normalized.Bytes(), nil
}

// A change in membership or source scope invalidates both an outstanding
// review and a sync checkpoint, even if the visible rows are identical.
func mutationReviewScope(ctx context.Context, rc *RequestConfig) (string, error) {
	if rc != nil && (rc.Tx != nil || len(rc.Vars) != 0) {
		return "", ErrMutationPreviewUnavailable
	}
	if _, err := revisionAccountScope(ctx); err != nil {
		return "", err
	}
	access := requestSourceScope(ctx)
	b, err := json.Marshal([]any{requestIdentity(ctx), access.version, access.sources,
		access.roles, access.fixedRole, access.managementRole})
	if err != nil {
		return "", err
	}
	return receiptHash(b), nil
}
