package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// The active revision and its check are a single record. A check stores a
// read, never the answer observed on the day the correction was made.
type metricRevision struct {
	Shared  []string         `json:"shared,omitempty"`
	Adopted bool             `json:"adopted,omitempty"`
	ID      string           `json:"id"`
	Rule    metricDefinition `json:"rule"`
	Check   metricCheck      `json:"check"`
}

type metricCheck struct {
	Generated bool            `json:"generated,omitempty"`
	Question  string          `json:"question"`
	Query     string          `json:"query"`
	Variables json.RawMessage `json:"variables"`
	Extract   string          `json:"extract"`
	Unit      string          `json:"unit"`
}

type metricBook struct {
	key, version string
	hadShares    bool
	Dismissed    []string                  `json:"dismissed,omitempty"`
	Active       []metricRevision          `json:"active"`
	Previous     map[string]metricRevision `json:"previous,omitempty"`
}

var (
	errMetricExists   = errors.New("You already have a metric with that name. Cancel and choose Edit to change its calculation")
	errMetricConflict = errors.New("Your definitions changed. Refresh and try again")
	errMetricDisabled = errors.New("Personal metric changes are unavailable for this account")
)

func (s *graphjinService) metricsEnabled(ctx context.Context) bool {
	_, ok := artifactUserID(ctx)
	if !ok || !s.threadsEnabled() || !s.memoryEnabled() {
		return false
	}
	role := runtimeRoleClass(ctx)
	return systemRootAllowed(s.conf(), "gj_artifacts", systemActionRead, role) &&
		systemRootAllowed(s.conf(), threadsRootTable, systemActionRead, role) &&
		systemRootAllowed(s.conf(), threadMessagesRootTable, systemActionRead, role)
}

func (s *graphjinService) canChangeMetric(ctx context.Context, action string) bool {
	return s.metricsEnabled(ctx) && !s.conf().Agent.ReadOnly &&
		systemRootAllowed(s.conf(), "gj_artifacts", action, runtimeRoleClass(ctx)) &&
		s.checkArtifactKindWritable(artifactKindMemory) == nil
}

func (s *graphjinService) metricBook(ctx context.Context, ns string) (metricBook, error) {
	b, err := s.readMetricBook(ctx, ns)
	if err != nil || !b.hadShares || !s.canChangeMetric(ctx, systemActionUpdate) {
		return b, err
	}
	// There is no external directory to poll. Reconcile consent when the
	// owner next presents updated claims, never on another reader's behalf.
	if b.pruneShares(s.metricTeams(ctx)) {
		if err := s.writeMetricBook(ctx, ns, b); err != nil {
			return metricBook{}, err
		}
		return s.readMetricBook(ctx, ns)
	}
	return b, nil
}

func (b metricBook) pruneShares(teams []string) bool {
	changed := false
	for i := range b.Active {
		before := len(b.Active[i].Shared)
		b.Active[i].Shared = slices.DeleteFunc(b.Active[i].Shared, func(team string) bool { return !slices.Contains(teams, team) })
		changed = changed || len(b.Active[i].Shared) != before
	}
	return changed
}

func (s *graphjinService) readMetricBook(ctx context.Context, namespace string) (metricBook, error) {
	var b metricBook
	if !s.metricsEnabled(ctx) {
		return b, errMetricDisabled
	}
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	key, _ := json.Marshal([3]string{owner, account, namespace})
	b.key = labelStorageKey(ctx, hashString(string(key)))
	rows, err := s.internalStoreRows(ctx, s.storeQuery("personal_metrics", "version document").
		Where(gql.Eq("id", b.key)).
		Limit(1))
	if err != nil {
		return b, fmt.Errorf("read personal definitions: %w", err)
	}
	if len(rows) > 0 {
		b.version = stringMapValue(rows[0], "version")
		if err := json.Unmarshal([]byte(jsonMapString(rows[0], "document")), &b); err != nil {
			return b, fmt.Errorf("read personal definitions: %w", err)
		}
		b.hadShares = slices.ContainsFunc(b.Active, func(m metricRevision) bool { return len(m.Shared) != 0 })
	}
	return b, nil
}

// Both writes and undo compare the version observed before the calculation.
// A second replica cannot clobber a concurrent edit to this user's book.
func (s *graphjinService) writeMetricBook(ctx context.Context, ns string, b metricBook) error {
	// A share covers a particular revision. Never transfer it to a new
	// calculation or to a restored revision.
	b.pruneShares(s.metricTeams(ctx))
	doc, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if len(doc) > 60*1024 {
		return errors.New("Personal metric storage is full. Remove a definition to make space")
	}
	db, dbType, _, ok := s.artifactDB()
	if !ok {
		return errMetricDisabled
	}
	version := taskRandomHex()
	_, err = storeWithBusyRetry(ctx, dbType, func() (struct{}, error) {
		return struct{}{}, s.commitMetricBook(ctx, db, dbType, ns, b, version, string(doc))
	})
	if err != nil && b.version == "" {
		// Two first writes race on the unique book key. Check for a
		// winner after rollback instead of parsing driver errors.
		if current, readErr := s.readMetricBook(ctx, ns); readErr == nil && current.version != "" && current.version != version {
			return errMetricConflict
		}
	}
	if err != nil && !errors.Is(err, errMetricConflict) {
		return fmt.Errorf("save personal definitions: %w", err)
	}
	return err
}

// A contribution must never outlive its private revision. Commit both in one
// transaction and check the affected row count before changing the index.
func (s *graphjinService) commitMetricBook(ctx context.Context, db *sql.DB, dbType, ns string, b metricBook, version, doc string) error {
	// Resolve before taking a write lock. A directory lookup can require a
	// second connection, which is unavailable in a single-connection store.
	target, err := activeLabel(ctx)
	if err != nil {
		return err
	}
	return storeTransaction(ctx, db, dbType, func(tx *sql.Tx) error {
		schema := s.conf().Core.EffectiveArtifactsConfig().Schema
		if b.version == "" {
			if err := s.insertStoreRow(withStoreTx(ctx, tx), "personal_metrics", map[string]any{
				"id": b.key, "version": version, "document": doc,
			}); err != nil {
				return fmt.Errorf("insert personal definitions: %w", err)
			}
		} else {
			err := storeStatement(dbType, schema, personalMetricUpdate).ExecRevision(ctx, tx, version, doc, b.key, b.version)
			if errors.Is(err, core.ErrRevisionConflict) {
				return errMetricConflict
			}
			if err != nil {
				return fmt.Errorf("update personal definitions: %w", err)
			}
		}
		if err := s.replaceMetricContributions(withStoreTx(ctx, tx), ns, b, target.key); err != nil {
			return fmt.Errorf("update metric contributions: %w", err)
		}
		return nil
	})
}

func (s *graphjinService) undoMetric(ctx context.Context, ns, id string) error {
	if !s.canChangeMetric(ctx, systemActionDelete) {
		return errMetricDisabled
	}
	b, err := s.metricBook(ctx, ns)
	if err != nil {
		return err
	}
	for i, m := range b.Active {
		if m.ID != id {
			continue
		}
		if previous, ok := b.Previous[id]; ok {
			b.Active[i] = previous
			delete(b.Previous, id)
		} else {
			b.Active = slices.Delete(b.Active, i, i+1)
		}
		return s.writeMetricBook(ctx, ns, b)
	}
	return errMetricConflict
}

func (s *graphjinService) learnMetric(ctx context.Context, ns, question, correction string) (metricRevision, metricExecution, error) {
	return s.saveMetric(ctx, ns, question, correction, "", false)
}

func (s *graphjinService) saveMetric(ctx context.Context, ns, question, correction, expectedID string, createOnly bool) (metricRevision, metricExecution, error) {
	var zero metricRevision
	if !s.canChangeMetric(ctx, systemActionInsert) {
		return zero, metricExecution{}, errMetricDisabled
	}
	name, text := metricCorrection(correction)
	inferred := name == ""
	if inferred {
		name = metricSubject(question)
		if name == "" {
			return zero, metricExecution{}, errors.New("This question needs more than a single total. Give the metric a name, for example “Define MRR as sum mrr_cents on subscriptions where status = active”")
		}
		text = correction
	}
	d, err := parseMetric(name, text)
	if err != nil {
		return zero, metricExecution{}, err
	}
	// In a count question "we only count active subscriptions" means
	// rows. In an amount question such as MRR it qualifies the measure.
	if d.Operation == "sum" && d.Column == "" && d.matches(metricSubject(question)) &&
		strings.HasPrefix(strings.ToLower(metricWords(question)), "how many ") &&
		strings.Contains(" "+strings.ToLower(metricWords(text))+" ", " count ") {
		d.Operation = "count"
	}
	b, err := s.metricBook(ctx, ns)
	if err != nil {
		return zero, metricExecution{}, err
	}
	return s.saveMetricRule(ctx, ns, b, d, metricSave{question: question, expectedID: expectedID, inferred: inferred, createOnly: createOnly})
}

func newMetricRevision(d metricDefinition, question string, generated bool) (metricRevision, error) {
	q, vars, err := d.query()
	if err != nil {
		return metricRevision{}, errMetricUnavailable
	}
	return metricRevision{
		ID: taskRandomHex(), Rule: d,
		Check: metricCheck{
			Generated: generated, Question: question, Query: q, Variables: vars,
			Extract: d.Table + ".0." + d.Operation + "_" + d.Column, Unit: d.Unit,
		},
	}, nil
}

type metricSave struct {
	question, expectedID          string
	inferred, createOnly, adopted bool
}

func (s *graphjinService) saveMetricRule(ctx context.Context, ns string, b metricBook, d metricDefinition, opts metricSave) (metricRevision, metricExecution, error) {
	var zero metricRevision
	name, question, expectedID := d.Name, opts.question, opts.expectedID
	index := slices.IndexFunc(b.Active, func(old metricRevision) bool { return metricKey(old.Rule.Name) == metricKey(name) })
	// When a question used the initials of a longer name, correct that
	// definition instead of creating a new exact name that shadows it.
	if index < 0 && (opts.inferred || expectedID != "") && metricSubject(question) != "" {
		match, matchErr := matchMetric(b.Active, name)
		if matchErr == nil && match.ID != "" {
			index = slices.IndexFunc(b.Active, func(m metricRevision) bool { return m.ID == match.ID })
		}
	}
	if expectedID != "" {
		if index < 0 || b.Active[index].ID != expectedID {
			return zero, metricExecution{}, errMetricConflict
		}
		question = b.Active[index].Check.Question
	}
	d, err := s.bindMetric(ctx, d)
	if err != nil {
		return zero, metricExecution{}, err
	}
	if index >= 0 {
		d.Name = b.Active[index].Rule.Name
	}
	generated := !d.matches(metricSubject(question)) || len(question) > 256
	if expectedID != "" && b.Active[index].Check.Generated {
		generated = true
	}
	if generated {
		question = "What is my " + d.Name + "?"
	}
	m, err := newMetricRevision(d, question, generated)
	if err != nil {
		return zero, metricExecution{}, err
	}
	m.Adopted = opts.adopted
	q, vars := m.Check.Query, m.Check.Variables
	value, err := s.readMetric(ctx, ns, q, vars, d.Table, d.Operation+"_"+d.Column)
	if err != nil {
		return zero, metricExecution{}, err
	}
	if index >= 0 {
		if !s.canChangeMetric(ctx, systemActionUpdate) {
			return zero, metricExecution{}, errMetricDisabled
		}
		old := b.Active[index]
		if old.Rule.equivalent(d) && slices.Equal(old.Rule.Types, d.Types) {
			value.Unchanged = true
			return old, value, nil
		}
		// A retry of the same creation is harmless. A different calculation
		// under the same normalized name requires an explicit edit.
		if opts.createOnly {
			return zero, metricExecution{}, errMetricExists
		}
		if b.Previous == nil {
			b.Previous = make(map[string]metricRevision)
		}
		delete(b.Previous, old.ID)
		old.Shared = nil
		b.Previous[m.ID] = old
		b.Active[index] = m
	} else {
		b.Active = append(b.Active, m)
	}
	selected, err := matchMetric(b.Active, metricSubject(m.Check.Question))
	if err != nil || selected.ID != m.ID {
		return zero, metricExecution{}, errors.New("Please use the full metric name to distinguish your definitions")
	}
	if err = s.writeMetricBook(ctx, ns, b); err != nil {
		return zero, metricExecution{}, err
	}
	return m, value, nil
}

// Carry the successful read through to the action trail. The response
// formatter must not reconstruct evidence from what we intended to run.
type metricExecution struct {
	ID, Query, ParametersHash, Value, Currency string
	Unchanged                                  bool // A retry of a save must not offer to undo the original edit.
}

// Set only when replaying a verified single-source metric in that source's
// reviewed mutation. Both the publication and any cutoff use this snapshot.
type metricReadTxKey struct{}

// Re-execute as the current caller. An empty result, blocked field or changed
// result shape is not evidence of zero. Preserve integer precision for money.
// A metric is one bounded aggregate. Allow the surrounding role lookup,
// session setup and retries while letting Core stop unexpected fan-out.
func (s *graphjinService) executeMetricQuery(ctx context.Context, ns, query string, vars json.RawMessage) (*core.Result, error) {
	rc := &core.RequestConfig{}
	rc.Tx, _ = ctx.Value(metricReadTxKey{}).(*sql.Tx)
	if ns != "" {
		rc.SetNamespace(ns)
	}
	guarded, err := s.measureContext(ctx, false)
	if err != nil {
		return nil, err
	}
	guarded, err = core.WithDatabaseCallBudget(guarded, 16)
	if err != nil {
		return nil, err
	}
	result, err := s.gj().GraphQL(withAgentCaller(core.WithoutDataCache(guarded)), query, vars, rc)
	if err != nil || result == nil || len(result.Errors) > 0 {
		return nil, errMetricUnavailable
	}
	return result, nil
}

func (s *graphjinService) readMetric(ctx context.Context, ns, query string, vars json.RawMessage, table, field string) (metricExecution, error) {
	result, err := s.executeMetricQuery(ctx, ns, query, vars)
	if err != nil {
		return metricExecution{}, err
	}
	var data map[string][]map[string]json.RawMessage
	if json.Unmarshal(result.Data, &data) != nil {
		return metricExecution{}, errMetricUnavailable
	}
	read, err := metricResult(result.Columns(), data[table], table, field, len(result.TruncatedRoots()) != 0)
	if err != nil {
		return metricExecution{}, err
	}
	read.ID, read.Query, read.ParametersHash = taskRandomHex(), query, hashString(string(vars))
	return read, nil
}

func metricResult(columns []core.ResultColumn, rows []map[string]json.RawMessage, root, field string, truncated bool) (metricExecution, error) {
	// A one-row result alone does not prove that the database aggregated
	// the measure. Require the compiled field to be the requested function.
	op, _, ok := strings.Cut(field, "_")
	if !ok || (op != "sum" && op != "count") || (len(columns) != 1 && len(columns) != 2) ||
		columns[0].Root != root || columns[0].Name != field || columns[0].Aggregate != op || len(rows) != 1 {
		return metricExecution{}, errMetricUnavailable
	}
	var currency string
	if len(columns) == 2 {
		if truncated || columns[1].Aggregate != "" || columns[1].Root != root {
			return metricExecution{}, errMetricUnavailable
		}
		var err error
		currency, err = metricCurrency(rows[0], columns[1].Name)
		if err != nil {
			return metricExecution{}, err
		}
	}
	n := string(rows[0][field])
	if strings.TrimSpace(n) == "" || n == "null" {
		return metricExecution{}, errMetricEmpty
	}
	var v json.Number
	if json.Unmarshal([]byte(n), &v) != nil || v.String() == "" {
		return metricExecution{}, errMetricUnavailable
	}
	return metricExecution{Value: v.String(), Currency: currency}, nil
}
