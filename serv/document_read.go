package serv

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/queryshape"
)

var (
	errDocumentAccess   = errors.New("document unavailable")
	errDocumentPrivate  = errors.New("This revision is private because DeepORG could not verify all its sources. Restore a verified revision or start a new document to share it.")
	errDocumentConflict = errors.New("document or results changed, refresh before saving")
	errDocumentRead     = errors.New("document needs a permitted ordered table read or a single aggregate on the primary database")
	errDocumentOrder    = fmt.Errorf("%w: missing order_by", errDocumentRead)
)

type documentResult struct {
	Source  string                       `json:"source"`
	Root    string                       `json:"root"`
	Columns []core.ResultColumn          `json:"columns"`
	Rows    []map[string]json.RawMessage `json:"rows"`
	Limit   int32                        `json:"limit,omitempty"`
	AtLimit bool                         `json:"at_limit,omitempty"`
}
type documentSnapshot struct {
	Checkpoint  *documentCheckpointInfo        `json:"checkpoint,omitempty"`
	Window      *reportWindow                  `json:"window,omitempty"`
	Review      *reportReview                  `json:"review,omitempty"`
	Sheets      map[string]gjagent.SheetResult `json:"sheets,omitempty"`
	Inputs      map[string]any                 `json:"inputs,omitempty"`
	CachedAt    map[string]time.Time           `json:"cached_at,omitempty"`
	ExecutionID string                         `json:"execution_id"`
	Started     time.Time                      `json:"started_at"`
	Finished    time.Time                      `json:"finished_at"`
	Mode        string                         `json:"mode"`
	Period      *gjagent.DocumentPeriod        `json:"period,omitempty"`
	Results     map[string]documentResult      `json:"results"`
	Digest      string                         `json:"digest"`
}
type documentOrigin struct {
	Checkpoint  *documentCheckpointInfo      `json:"checkpoint,omitempty"`
	Maintenance *gjagent.DocumentMaintenance `json:"maintenance,omitempty"`
	Author      string                       `json:"author"`
	CreatedAt   string                       `json:"created_at"`
	Thread      string                       `json:"thread,omitempty"`
	Run         string                       `json:"run,omitempty"`
}

type documentView struct {
	// Only a service-isolated draft can retain a section's original grant.
	isolatedBlock string
	sections      map[string]documentSection
	uploads       map[string]string
	restored      bool
	expectedHead  int64 // Verified successor of a scheduled template.
	maintenance   *gjagent.DocumentMaintenance
	checkpoint    *documentCheckpointInfo
	Changes       []documentChange `json:"changes,omitempty"`
	Access        documentAccess   `json:"access"`
	dependencies  []core.AuditFragment
	Cursors       map[string]string    `json:"cursors,omitempty"`
	Origin        *documentOrigin      `json:"origin,omitempty"`
	Document      gjagent.WorkDocument `json:"document"`
	Head          int64                `json:"head"`
	Snapshot      documentSnapshot     `json:"snapshot"`
	Capture       string               `json:"capture,omitempty"`
	evidence      []core.AuditFragment
}

func documentHash(parts ...any) string {
	b, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (s *graphjinService) documentAllowed(ctx context.Context, action string) bool {
	owner, ok := artifactUserID(ctx)
	return ok && owner != "" && workAccountID(ctx) != "" && s.sharingEnabled() && s.gj() != nil &&
		workspaceScope(ctx).membership == owner && s.canReadThreadSource(ctx) &&
		s.nativeSystemRootAccess(ctx, "gj_document", systemActionRead) &&
		(action == systemActionRead || s.nativeSystemRootAccess(ctx, "gj_document", action)) &&
		core.SourceAccessStillCurrent(ctx)
}

func (s *graphjinService) documentScope(ctx context.Context, ns string) string {
	// A change to the model or decision provider must not strand a document.
	// Pin the business source and work scope. The compiler rechecks the actual
	// schema and grants of every recorded read when it is reopened.
	source := s.gj().DefaultDatabase()
	src, _ := s.conf().Core.SourceByName(source)
	return documentHash(ns, s.gj().RequestRole(ctx), workspaceScope(ctx).label, source, src.Type, src.Host, src.Port, src.DBName, src.Schema, src.Path, src.ConnString)
}

func (s *graphjinService) checkDocumentEvidence(ctx context.Context, d gjagent.WorkDocument, e []core.AuditFragment) bool {
	if len(d.Definitions) == 0 {
		return len(e) == 0
	}
	return len(e) >= len(d.Definitions) && s.gj().SharedReadCheck(ctx, false)(e) == nil
}

func (snap documentSnapshot) digest(d gjagent.WorkDocument) string {
	if snap.Window != nil {
		if len(snap.Inputs) == 0 {
			snap.Inputs = nil
		}
		return documentHash(d, snap.Period, snap.Inputs, snap.Results, snap.Sheets, snap.Window)
	}
	if len(snap.Sheets) > 0 {
		// Empty input maps are omitted when the capture is serialized.
		if len(snap.Inputs) == 0 {
			snap.Inputs = nil
		}
		return documentHash(d, snap.Period, snap.Inputs, snap.Results, snap.Sheets)
	}
	// Retain the original format for revisions without controls.
	if len(snap.Inputs) == 0 {
		return documentHash(d, snap.Period, snap.Results)
	}
	return documentHash(d, snap.Period, snap.Inputs, snap.Results)
}

func (s *graphjinService) previewDocument(ctx context.Context, ns string, d gjagent.WorkDocument, period *gjagent.DocumentPeriod) (documentView, error) {
	for _, b := range d.Blocks {
		if b.Form != nil {
			if _, err := s.checkDocumentForm(ctx, *b.Form); err != nil {
				return documentView{}, err
			}
		}
	}
	return s.executeDocument(ctx, ns, d, documentCommand{Period: period}, "")
}

// Open, preview and capture always run every definition together. On change
// only misses run in the transaction. All consumers share a result by ID.
func (s *graphjinService) executeDocument(ctx context.Context, ns string, d gjagent.WorkDocument, cmd documentCommand, grant string) (documentView, error) {
	views, err := s.executeReports(ctx, ns, d, cmd, grant, nil)
	if err != nil {
		return documentView{}, err
	}
	return views[0], nil
}

// A rolling run reads both windows in one serializable transaction. Keep
// authorization, formula evaluation and the installation store outside it,
// including when SQLite has just one connection.
func (s *graphjinService) executeReports(ctx context.Context, ns string, d gjagent.WorkDocument, cmd documentCommand, grant string, previous *gjagent.DocumentPeriod) ([]documentView, error) {
	rt := s.runtime()
	period := cmd.Period
	if !s.documentAllowed(ctx, systemActionRead) {
		return nil, errDocumentAccess
	}
	if period == nil {
		period = d.Period
	}
	if period != nil && (d.Period == nil || !period.ValidReport()) {
		return nil, errors.New("invalid date range")
	}
	inputs, err := d.Inputs(cmd.Inputs)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	newView := func(period *gjagent.DocumentPeriod) documentView {
		return documentView{Document: d, Head: d.Revision, Snapshot: documentSnapshot{
			ExecutionID: taskRandomHex(), Started: time.Now().UTC(), Mode: "live",
			Period: period, Inputs: inputs, CachedAt: map[string]time.Time{}, Results: map[string]documentResult{},
		}}
	}
	reads := []documentView{newView(period)}
	if previous != nil {
		if cmd.Action != "capture" || period == nil || !previous.ValidReport() {
			return nil, errDocumentRead
		}
		reads = []documentView{newView(previous), reads[0]}
	}
	cacheable := (cmd.Action == "live" || cmd.Action == "change") && (period != nil || len(inputs) > 0)
	var scope string
	var pending map[string]documentCachedRead
	if cacheable {
		access := workspaceScope(ctx)
		scope = documentHash(workAccountID(ctx), access.membership, access.version, grant, s.documentScope(ctx, ns), d)
		pending = make(map[string]documentCachedRead)
	}
	if len(d.Definitions) > 0 {
		gj := s.gj()
		source := gj.DefaultDatabase()
		db, kind, err := gj.DBForDatabase(source)
		if err != nil || db == nil {
			return nil, errDocumentRead
		}
		var tx *sql.Tx
		rc := &core.RequestConfig{}
		if ns != "" {
			rc.SetNamespace(ns)
		}

		// Only the date bounds differ between windows. Reuse each undated
		// definition within this transaction, including its proof and byte
		// charge. Never consult the cross-request cache for a capture.
		var shared map[string]documentCachedRead
		if previous != nil {
			shared = make(map[string]documentCachedRead)
		}
		for i := range reads {
			v := &reads[i]
			period := v.Snapshot.Period
			budget := 1 << 20
			for _, def := range d.Definitions {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if hit, ok := shared[def.ID]; ok {
					budget -= hit.RawBytes
					if budget < 0 {
						return nil, errors.New("result exceeds 1 MiB")
					}
					v.evidence = append(v.evidence, hit.Evidence...)
					v.Snapshot.Results[def.ID] = hit.Result
					continue
				}
				root, bindings, err := def.Inspect()
				if err != nil {
					return nil, err
				}
				values, err := bindings.ResolveReport(period, inputs)
				if err != nil {
					return nil, err
				}
				size := documentPageSize(d, def.ID)
				if size > 0 {
					values["cursor"] = nil
					if cmd.Page != nil {
						values["cursor"] = cmd.Page.Cursor
					}
				}
				var vars json.RawMessage
				if len(values) > 0 {
					vars, err = json.Marshal(values)
					if err != nil {
						return nil, err
					}
				}
				var key string
				if cacheable && size == 0 {
					key = documentHash(def.ID, vars)
					if cmd.Action == "change" {
						if hit, at, ok := s.documentCache.get(rt, scope, key, v.Snapshot.Started); ok {
							budget -= hit.RawBytes
							if budget < 0 {
								return nil, errors.New("result exceeds 1 MiB")
							}
							v.evidence = append(v.evidence, hit.Evidence...)
							v.Snapshot.Results[def.ID] = hit.Result
							v.Snapshot.CachedAt[def.ID] = at
							continue
						}
					}
				}
				if tx == nil {
					tx, err = db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelSerializable})
					if err != nil {
						return nil, fmt.Errorf("start report: %w", err)
					}
					defer tx.Rollback()
					rc.Tx = tx
				}
				var proof core.ExecutionAudit
				read := core.WithExecutionAudit(core.WithSourceUsage(withAccessTx(ctx, db, tx), nil), func(_ context.Context, a core.ExecutionAudit) { proof = a })
				var r *core.Result
				if size > 0 {
					r, err = gj.ExecuteReportPage(read, source, def.Query, size, vars, rc)
				} else {
					r, err = gj.ExecuteReport(read, source, def.Query, vars, rc)
				}
				if err != nil {
					return nil, fmt.Errorf("%w: %w", errDocumentRead, err)
				}
				if r == nil || proof.Failed || proof.Partial || proof.Operation != "query" || len(proof.Fragments) != 1 || len(r.RootLimits()) != 1 {
					return nil, errDocumentRead
				}
				budget -= len(r.Data)
				if budget < 0 {
					return nil, errors.New("result exceeds 1 MiB")
				}
				res, err := documentRows(d, def.ID, source, root, r)
				if err != nil {
					return nil, err
				}
				if size > 0 && len(res.Rows) > 0 && res.AtLimit && cmd.Action != "capture" {
					var body map[string]json.RawMessage
					var cursor string
					if json.Unmarshal(r.Data, &body) != nil || json.Unmarshal(body[root.Key+"_cursor"], &cursor) != nil || cursor == "" || cmd.Page != nil && cursor == cmd.Page.Cursor {
						return nil, errDocumentRead
					}
					if v.Cursors == nil {
						v.Cursors = map[string]string{}
					}
					v.Cursors[def.ID] = cursor
				}
				entry := documentCachedRead{Result: res, Evidence: proof.Fragments, RawBytes: len(r.Data)}
				if shared != nil && !bindings.Dated() {
					shared[def.ID] = entry
				}
				if cacheable && size == 0 {
					pending[key] = entry
				}
				v.evidence = append(v.evidence, proof.Fragments...)
				v.Snapshot.Results[def.ID] = res
			}
		}
		if tx != nil {
			if err := finishReportSnapshot(ctx, kind, tx); err != nil {
				return nil, err
			}
		}
	}
	for i := range reads {
		view := &reads[i]
		if !s.checkDocumentEvidence(ctx, d, view.evidence) {
			return nil, errDocumentRead
		}
		if err := view.finishSnapshot(ctx, cmd); err != nil {
			return nil, err
		}
	}
	if s.runtime() != rt || !core.SourceAccessStillCurrent(ctx) {
		return nil, errDocumentAccess
	}
	if cacheable {
		s.documentCache.put(rt, scope, reads[0].Snapshot.Started, cmd.Action == "live", pending)
	}

	// Include cache hits and snapshot transactions only after every
	// definition passed the final evidence and revision checks.
	if cmd.Action != "" && cmd.Action != "preview" {
		for _, view := range reads {
			s.observeDocument(ctx, view, false)
		}
	}
	return reads, nil
}

func (v *documentView) finishSnapshot(ctx context.Context, cmd documentCommand) error {
	d := v.Document
	// Recalculate after permission checks, including when every source
	// came from the cache. Frozen views use the stored values directly.
	sheetBudget := 1 << 20
	for _, b := range d.Blocks {
		if b.Sheet == nil || cmd.Page != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := b.Sheet.CalculateWithReferences(v.Snapshot.Results[b.Source].Rows, cmd.traceCell)
		if err != nil {
			return err
		}
		body, err := json.Marshal(result)
		sheetBudget -= len(body)
		if err != nil || sheetBudget < 0 {
			return errors.New("spreadsheet result exceeds 1 MiB")
		}
		if v.Snapshot.Sheets == nil {
			v.Snapshot.Sheets = map[string]gjagent.SheetResult{}
		}
		v.Snapshot.Sheets[b.ID] = result
	}
	v.Snapshot.Finished = time.Now().UTC()
	v.Snapshot.Digest = v.Snapshot.digest(d)
	if err := ctx.Err(); err != nil {
		return err
	}

	return nil
}

// Validate the returned schema against every block consuming this definition
// before exposing the rows or caching a copy.
func documentRows(d gjagent.WorkDocument, id, source string, root queryshape.Root, r *core.Result) (documentResult, error) {
	res := documentResult{Source: source, Root: root.Key, Columns: r.Columns()}
	var data map[string]json.RawMessage
	if json.Unmarshal(r.Data, &data) != nil || json.Unmarshal(data[root.Key], &res.Rows) != nil || res.Rows == nil || len(res.Rows) > 500 || len(res.Columns) != len(root.Fields) {
		return documentResult{}, errDocumentRead
	}
	columns := map[string]core.ResultColumn{}
	allAggregate := true
	for _, c := range res.Columns {
		columns[c.Name] = c
		allAggregate = allAggregate && c.Aggregate != ""
	}
	for _, f := range root.Fields {
		if _, ok := columns[f.Key]; !ok {
			return documentResult{}, errDocumentRead
		}
	}
	if !allAggregate && len(root.OrderBy) == 0 {
		return documentResult{}, errDocumentOrder
	}
	limit := r.RootLimits()[0]
	if !limit.NoLimit {
		res.Limit = limit.Limit
		res.AtLimit = res.Limit > 0 && len(res.Rows) >= int(res.Limit)
	}
	for _, b := range d.Blocks {
		if b.Source != id {
			continue
		}
		switch b.Kind {
		case "spreadsheet":
			for _, field := range b.Sheet.Ranges {
				for _, row := range res.Rows {
					var v any
					if json.Unmarshal(row[field], &v) != nil {
						return documentResult{}, errDocumentRead
					}
					switch value := v.(type) {
					case nil, string, bool:
					case float64:
						if value < -9007199254740991 || value > 9007199254740991 {
							return documentResult{}, errors.New("spreadsheet number exceeds safe range")
						}
					default:
						return documentResult{}, errors.New("spreadsheet ranges require scalar fields")
					}
				}
			}
		case "metric":
			if !allAggregate || columns[b.Field].Aggregate == "" || len(res.Rows) != 1 {
				return documentResult{}, errors.New("metric requires a single aggregate")
			}
		case "chart":
			if columns[b.Y].Role != "measure" {
				return documentResult{}, errors.New("chart requires a numeric measure")
			}
			for _, row := range res.Rows {
				val := row[b.Y]
				var n float64
				if len(val) == 0 || json.Unmarshal(val, &n) != nil {
					return documentResult{}, errors.New("non-numeric chart data")
				}
			}
		}
	}
	return res, nil
}

// SQLite reports only read. Rollback releases their snapshot without a COMMIT
// that can fail after database/sql has returned the connection to the pool.
// Keep the lazy BeginTx above so a cache hit never borrows a connection.
func finishReportSnapshot(ctx context.Context, kind string, tx *sql.Tx) error {
	if kind == "sqlite" || kind == "sqlite3" {
		err := tx.Rollback()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return tx.Commit()
}
