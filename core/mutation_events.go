package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4/internal/dialect"
	"github.com/dosco/graphjin/core/v4/internal/qcode"
	"github.com/google/uuid"
)

const mutationEventsDDL = `
type _graphjin_change_head {
	stream: Varchar! @type(args: "32") @id
	seq: Bigint!
}
type _graphjin_change_events {
	position: Bigint! @id
	source: Varchar! @type(args: "128")
	body: Text!
}
`

var ErrMutationEventsUnavailable = errors.New("mutation cannot share a transaction with a durable change event")

// MutationEvent describes the write targets in a committed database operation.
// Fields and result values stay in the source. Position orders commits in this
// physical outbox, including when two configured sources share the outbox.
type MutationEvent struct {
	Position int64                 `json:"position"`
	Source   string                `json:"source"`
	Kind     string                `json:"kind"`
	Targets  []MutationEventTarget `json:"targets"`
	At       time.Time             `json:"at"`
}

type MutationEventTarget struct {
	Schema, Table string
}

// CacheRefs maps a committed event back to the same table dependencies used
// by response caching. A consumer can replay invalidation after downtime.
func (e MutationEvent) CacheRefs() []RowRef {
	refs := make([]RowRef, len(e.Targets))
	for i, t := range e.Targets {
		refs[i] = DBTableRef(e.Source, t.Table)
	}
	return refs
}

// OptionSetMutationEvents records one event per successful local SQL mutation
// for each named source. Provision its event storage before opening the engine.
func OptionSetMutationEvents(sources ...string) Option {
	sources = slices.Clone(sources)
	return func(g *graphjinEngine) error {
		if g.mutationEventSources == nil {
			g.mutationEventSources = make(map[string]bool, len(sources))
		}
		for _, source := range sources {
			if strings.TrimSpace(source) == "" || len(source) > 128 {
				return errors.New("a mutation event source needs a name of at most 128 bytes")
			}
			g.mutationEventSources[source] = true
		}
		return nil
	}
}

// MutationEventDDL returns the statements for a versioned, one-time source
// migration. Run them in order under the source's normal migration tooling.
func MutationEventDDL(kind string) ([]string, error) {
	if warehouseMutationJournal(kind) {
		return warehouseEventDDL(kind), nil
	}
	plans, err := compileMutationStoreDDL(kind, mutationEventsDDL)
	if err != nil {
		return nil, err
	}
	seed := NewStoreCompiler(kind, plans).Prepare(`mutation { _graphjin_change_head(insert: {stream: "changes", seq: 0}) { affected_rows } }`)
	if err := seed.Err(); err != nil {
		return nil, err
	}
	return []string{plans[0].Create, plans[1].Create, seed.query}, nil
}

type mutationEventStatements struct {
	advance, position, append, read StoreStatement
	mongo                           bool
	warehouse                       bool
}

func newMutationEventStatements(db *dbContext) (*mutationEventStatements, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if db.dbtype == "mongodb" {
		if err := db.checkMongoJournalStorage(ctx, mongoEventHead, mongoEventTable); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
		}
		if _, err := mongoChangePosition(ctx, db.db); err != nil {
			return nil, err
		}
		return &mutationEventStatements{mongo: true}, nil
	}
	if warehouseMutationJournal(db.dbtype) {
		return db.warehouseEventStatements(ctx)
	}
	plans, err := compileMutationStoreDDL(db.dbtype, mutationEventsDDL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
	}
	for _, p := range plans {
		table, err := db.schema.Find(db.schema.DBSchema(), p.Name)
		if err != nil || len(table.PrimaryCols) != 1 || table.PrimaryCols[0].Name != p.PrimaryKey || !db.baseRelation(ctx, table) {
			return nil, fmt.Errorf("%w: provision %s", ErrMutationEventsUnavailable, p.Name)
		}
	}
	store := NewStoreCompiler(db.dbtype, plans)
	s := &mutationEventStatements{
		advance:  store.Prepare(`mutation { _graphjin_change_head(where:{stream:{eq:"changes"}}, update_expr:{seq:{add:[seq,1]}}) { affected_rows } }`),
		position: store.Prepare(`query { _graphjin_change_head(where:{stream:{eq:"changes"}}) { seq } }`),
		append:   store.Prepare(`mutation { _graphjin_change_events(insert:{position:$v1,source:$v2,body:$v3}) { affected_rows } }`),
		read:     store.Prepare(`query { _graphjin_change_events(where:{source:{eq:$v1},position:{gt:$v2}},order_by:{position:asc},limit:100) { position source body } }`),
	}
	if err := errors.Join(s.advance.Err(), s.position.Err(), s.append.Err(), s.read.Err()); err != nil {
		return nil, err
	}
	var position int64
	if err := s.position.Row(ctx, db.db).Scan(&position); err != nil {
		return nil, fmt.Errorf("%w: read event counter: %v", ErrMutationEventsUnavailable, err)
	}
	return s, nil
}

// ReadMutationEvents reads up to 100 events after the trusted consumer's
// last processed position for source. Persist the position after processing
// each event. This is an embedding API and carries private schema metadata.
func (g *GraphJin) ReadMutationEvents(ctx context.Context, source string, after int64) ([]MutationEvent, error) {
	engine, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	db, ok := engine.GetDatabase(source)
	if !ok || db.mutationEvents == nil {
		return nil, ErrMutationEventsUnavailable
	}
	if db.mutationEvents.mongo {
		return db.readMongoMutationEvents(ctx, after)
	}
	rows, err := db.mutationEvents.read.Query(ctx, db.db, db.name, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []MutationEvent
	for rows.Next() {
		var event MutationEvent
		var body []byte
		var pos int64
		var source string
		if err := rows.Scan(&pos, &source, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &event); err != nil {
			return nil, fmt.Errorf("invalid event at position %d: %w", pos, err)
		}
		event.Position, event.Source = pos, source
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *gstate) executeEventMutation(ctx context.Context, db *dbContext) error {
	qc := s.qcode()
	if qc == nil || len(qc.Mutates) == 0 {
		return ErrMutationEventsUnavailable
	}
	match := s.cs.st.match != nil
	if db.mutationEvents.warehouse && !match && s.cs.st.revision == nil {
		return ErrMutationEventsUnavailable
	}
	kind := mutationOperationName(qc.SType)
	if qc.SoftDelete != nil && qc.SoftDelete.Restore {
		kind = "restore"
	}
	if qc.Revision != nil && qc.Revision.Undo {
		kind = "undo"
	}
	event := MutationEvent{Source: db.name, Kind: kind, At: time.Now().UTC(), Targets: mutationTargets(qc)}
	if len(event.Targets) == 0 {
		return ErrMutationEventsUnavailable
	}
	run := func(ctx context.Context, tx *sql.Tx) error {
		rc := cloneRequestConfig(s.r.requestconfig)
		if rc == nil {
			rc = &RequestConfig{}
		}
		original := s.r.requestconfig
		rc.Tx, s.r.requestconfig = tx, rc
		defer func() { s.r.requestconfig = original }()
		if db.dbtype == "mysql" || db.dbtype == "mariadb" {
			for _, table := range append(slices.Clone(event.Targets),
				MutationEventTarget{Schema: db.schema.DBSchema(), Table: "_graphjin_change_events"},
				MutationEventTarget{Schema: db.schema.DBSchema(), Table: "_graphjin_change_head"}) {
				physical, err := db.schema.Find(table.Schema, table.Table)
				if err != nil {
					return fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
				}
				if err := requireInnoDB(ctx, tx, physical); err != nil {
					return fmt.Errorf("%w: %v", ErrMutationEventsUnavailable, err)
				}
			}
		}
		if err := db.mutationEvents.record(ctx, tx, event); err != nil {
			return err
		}
		if err := s.executeSQLBody(ctx); err != nil {
			return err
		}
		if !SourceAccessStillCurrent(ctx) {
			return errors.New("account source access changed before mutation commit")
		}
		return nil
	}
	if tx := s.tx(); tx != nil {
		owned, _ := ctx.Value(matchTransactionKey{}).(*sql.Tx)
		if match && owned != tx {
			return errors.New("require_one needs an owned transaction")
		}
		if db.mutationEvents.mongo || db.mutationEvents.warehouse {
			if owned != tx {
				return ErrMutationEventsUnavailable
			}
			return run(ctx, tx)
		}
		return withMutationSavepoint(ctx, tx, db.dbtype, run)
	}
	var options *sql.TxOptions
	if match {
		options = matchTransactionOptions(db.dbtype)
	}
	if db.mutationEvents.mongo || db.dbtype == "bigquery" {
		options = &sql.TxOptions{Isolation: sql.LevelSnapshot}
	}
	tx, err := databaseBegin(ctx, db.db, options)
	if err != nil {
		return err
	}
	return RunCacheTransaction(ctx, tx, func(ctx context.Context) error {
		return run(context.WithValue(ctx, matchTransactionKey{}, tx), tx)
	})
}

func mutationTargets(qc *qcode.QCode) []MutationEventTarget {
	var targets []MutationEventTarget
	if qc == nil {
		return nil
	}
	for _, m := range qc.Mutates {
		target := MutationEventTarget{Schema: m.Ti.Schema, Table: m.Ti.Name}
		if m.WritesTable && !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	return targets
}

func (s *mutationEventStatements) record(ctx context.Context, tx *sql.Tx, event MutationEvent) error {
	if s.mongo {
		return recordMongoChange(ctx, tx, event)
	}
	// Holding the counter row's write lock until commit prevents a reader
	// from advancing past an earlier event whose transaction is still open.
	result, err := s.advance.Exec(ctx, tx)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.Join(fmt.Errorf("%w: could not advance the event counter", ErrMutationEventsUnavailable), err)
	}
	if err := s.position.Row(ctx, tx).Scan(&event.Position); err != nil {
		return err
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.append.Exec(ctx, tx, event.Position, event.Source, string(body))
	return err
}

func withMutationSavepoint(ctx context.Context, tx *sql.Tx, kind string, run func(context.Context, *sql.Tx) error) error {
	caps, ok := dialect.RevisionSQLFor(kind)
	if !ok || caps.Save == "" {
		return ErrMutationEventsUnavailable
	}
	name := "gj_sp_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	if _, err := databaseExec(ctx, tx, caps.Save+name); err != nil {
		return err
	}
	err := run(ctx, tx)
	if err != nil {
		if _, rollbackErr := tx.ExecContext(context.WithoutCancel(ctx), caps.Rollback+name); rollbackErr != nil {
			_ = tx.Rollback()
			return errors.Join(err, rollbackErr)
		}
	}
	if caps.Release != "" {
		var releaseErr error
		if err != nil {
			_, releaseErr = tx.ExecContext(context.WithoutCancel(ctx), caps.Release+name)
		} else {
			_, releaseErr = databaseExec(ctx, tx, caps.Release+name)
		}
		if releaseErr != nil {
			_ = tx.Rollback()
			return errors.Join(err, releaseErr)
		}
	}
	return err
}
