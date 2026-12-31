package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// ErrStoredConfigRevisionNotFound means the requested snapshot was never recorded.
var ErrStoredConfigRevisionNotFound = errors.New("stored configuration revision is unavailable")

// StoredConfigRevision describes a committed change. Its snapshot and credentials are private.
type StoredConfigRevision struct {
	Revision  string    `json:"revision"`
	Previous  string    `json:"previous_revision,omitempty"`
	Restored  string    `json:"restored_from,omitempty"`
	Operation string    `json:"operation"`
	Actor     string    `json:"actor,omitempty"`
	ChangedAt time.Time `json:"changed_at"`
}

// StoredConfigHistory contains a page of audit metadata, newest first.
type StoredConfigHistory struct {
	CurrentRevision string                 `json:"current_revision"`
	Revisions       []StoredConfigRevision `json:"revisions"`
	NextBefore      string                 `json:"next_before,omitempty"`
}

const configHistoryPageSize = 50

var (
	configRevisionCols     = storecols.InstallationConfigRevisions
	configRevisionByID     = gql.Rows(configRevisionCols).Where(gql.Match(configRevisionCols.Revision, "eq", gql.Param("v1")))
	configRevisionExists   = mustStoreRows(configRevisionByID.Select(configRevisionCols.Revision))
	configRevisionSnapshot = mustStoreRows(configRevisionByID.Select(configRevisionCols.SealedSnapshot))
	configRevisionInsert   = mustStoreRows(insertColumns(configRevisionCols.Table, configRevisionCols.Revision,
		configRevisionCols.PreviousRevision, configRevisionCols.RestoredFrom, configRevisionCols.Operation,
		configRevisionCols.Actor, configRevisionCols.ChangedAt, configRevisionCols.SealedSnapshot))
	configRevisionList = mustStoreRows(gql.Rows(configRevisionCols).
				Where(gql.Match(configRevisionCols.Revision, "lte", gql.Param("v1"))).
				Select(configRevisionCols.Revision, configRevisionCols.PreviousRevision, configRevisionCols.RestoredFrom,
			configRevisionCols.Operation, configRevisionCols.Actor, configRevisionCols.ChangedAt).
		OrderBy(gql.Desc(configRevisionCols.Revision.ColumnName())).Limit(configHistoryPageSize + 1))
)

type configSnapshot struct {
	Document         string            `json:"document"`
	Credentials      map[string]string `json:"credentials,omitempty"`
	SealedModelKey   string            `json:"sealed_model_key,omitempty"`
	ModelKeyRecorded bool              `json:"model_key_recorded,omitempty"`
}

type configBaseline struct {
	revision, changedAt int64
	sealed              string
}

// ReadStoredConfigHistory reads version and audit metadata from an installation
// store. Pass the previous page's NextBefore to continue.
func ReadStoredConfigHistory(ctx context.Context, store, before string) (StoredConfigHistory, error) {
	st, done, err := openStoreSettings(ctx, store)
	if err != nil {
		return StoredConfigHistory{}, err
	}
	defer done()
	return st.configHistory(ctx, before)
}

func (st *sqlAuthStore) configHistory(ctx context.Context, before string) (StoredConfigHistory, error) {
	var upper *int64
	if before != "" {
		value, err := parseConfigRevision(before)
		if err != nil {
			return StoredConfigHistory{}, err
		}
		upper = &value
	}
	current, err := storedConfigVersion(ctx, st)
	if err != nil {
		return StoredConfigHistory{}, err
	}
	page := StoredConfigHistory{CurrentRevision: current, Revisions: []StoredConfigRevision{}}
	if current == storedConfigNoVersion || upper != nil && *upper == 0 {
		return page, nil
	}
	maxRevision, err := parseConfigRevision(current)
	if err != nil {
		return StoredConfigHistory{}, err
	}
	if upper != nil {
		maxRevision = min(maxRevision, *upper-1)
	}
	entries, err := accessRows(ctx, st.configConnection(ctx), st.statement(configRevisionList), scanConfigRevision, maxRevision)
	if err != nil {
		return StoredConfigHistory{}, err
	}
	if len(entries) > configHistoryPageSize {
		entries = entries[:configHistoryPageSize]
		page.NextBefore = entries[len(entries)-1].Revision
	}
	page.Revisions = append(page.Revisions, entries...)
	return page, nil
}

func scanConfigRevision(row *sql.Rows) (StoredConfigRevision, error) {
	var entry StoredConfigRevision
	var revision, changedAt int64
	var previous, restored sql.NullInt64
	if err := row.Scan(&revision, &previous, &restored, &entry.Operation, &entry.Actor, &changedAt); err != nil {
		return entry, err
	}
	entry.Revision = strconv.FormatInt(revision, 10)
	entry.ChangedAt = time.UnixMilli(changedAt).UTC()
	if previous.Valid {
		entry.Previous = strconv.FormatInt(previous.Int64, 10)
	}
	if restored.Valid {
		entry.Restored = strconv.FormatInt(restored.Int64, 10)
	}
	return entry, nil
}

// ReadStoredConfigAtRevision returns the saved document with opaque source
// credential references, the same format as ReadStoredConfig.
func ReadStoredConfigAtRevision(ctx context.Context, store, sealKey, revision string) (string, error) {
	version, err := parseConfigRevision(revision)
	if err != nil {
		return "", err
	}
	st, done, err := openStoreSettings(ctx, store)
	if err != nil {
		return "", err
	}
	defer done()
	snapshot, err := st.readConfigSnapshot(ctx, sealKey, version)
	return snapshot.Document, err
}

// UndoStoredConfig restores an older snapshot as a new revision conditional on
// the expected current revision. validate may check the document against the
// caller's startup configuration before the write.
func UndoStoredConfig(ctx context.Context, store, sealKey, revision, expected string, validate func(string) error) (string, error) {
	st, done, err := openStoreSettings(ctx, store)
	if err != nil {
		return "", err
	}
	defer done()
	return st.undoConfig(ctx, sealKey, revision, expected, validate)
}

func (st *sqlAuthStore) undoConfig(ctx context.Context, key, revision, expected string, validate func(string) error) (string, error) {
	target, err := parseConfigRevision(revision)
	if err != nil {
		return "", err
	}
	current, err := parseConfigRevision(expected)
	if err != nil {
		return "", err
	}
	if target >= current {
		return "", errors.New("choose a configuration revision older than the expected current revision")
	}
	head, err := storedConfigVersion(ctx, st)
	if err != nil {
		return "", err
	}
	if head != strconv.FormatInt(current, 10) {
		return "", ErrStoredConfigChanged
	}
	snapshot, err := st.readConfigSnapshot(ctx, key, target)
	if err != nil {
		return "", err
	}
	if err := ValidateStoredConfig(snapshot.Document); err != nil {
		return "", err
	}
	if validate != nil {
		if err := validate(snapshot.Document); err != nil {
			return "", err
		}
	}
	record, err := prepareConfigRecord(ctx, key, snapshot.Document, nil, func() (map[string]string, error) {
		return snapshot.Credentials, nil
	})
	if err != nil {
		return "", err
	}
	if snapshot.ModelKeyRecorded {
		record.sealedModelKey = snapshot.SealedModelKey
		record.clearModelKey = snapshot.SealedModelKey == ""
	}
	return commitStoredConfig(ctx, st, key, record, expected, &target)
}

func (st *sqlAuthStore) readConfigSnapshot(ctx context.Context, key string, revision int64) (configSnapshot, error) {
	var snapshot configSnapshot
	var sealed string
	err := st.statement(configRevisionSnapshot).Row(ctx, st.configConnection(ctx), revision).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, ErrStoredConfigRevisionNotFound
	}
	if err != nil {
		return snapshot, err
	}
	clear, err := openStoredConfig(configSnapshotKey(key, revision), sealed)
	if err != nil {
		return snapshot, err
	}
	if err := json.Unmarshal([]byte(clear), &snapshot); err != nil {
		return configSnapshot{}, fmt.Errorf("read configuration history: %w", err)
	}
	return snapshot, nil
}

func parseConfigRevision(value string) (int64, error) {
	revision, err := strconv.ParseInt(value, 10, 64)
	if err != nil || revision < 0 {
		return 0, fmt.Errorf("%q is not a stored configuration revision", value)
	}
	return revision, nil
}

// Existing installations have no history for their current revision. Capture
// it before the first audited write and append it only after this writer wins.
func (st *sqlAuthStore) configBaseline(ctx context.Context, key string, previous *int64) (*configBaseline, error) {
	var raw string
	var revision, changedAt int64
	err := st.statement(configGetHead).Row(ctx, st.tx, storedConfigKind, storedConfigID).Scan(&raw, &revision, &changedAt)
	if errors.Is(err, sql.ErrNoRows) && previous == nil {
		return nil, nil
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && (previous == nil || revision != *previous) {
		return nil, ErrStoredConfigChanged
	}
	if err != nil {
		return nil, err
	}
	var record storedConfigRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return nil, err
	}
	if record.Format != storedConfigurationFormat {
		return nil, errWorkspaceFormat
	}
	var found int64
	err = st.statement(configRevisionExists).Row(ctx, st.tx, revision).Scan(&found)
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	sealed, err := st.sealConfigRevision(ctx, key, &record, revision)
	if err != nil {
		return nil, err
	}
	return &configBaseline{revision: revision, changedAt: changedAt, sealed: sealed}, nil
}

func configSnapshotKey(key string, revision int64) string {
	return DeriveStoreSecret(key, "installation-config-revision/"+strconv.FormatInt(revision, 10))
}

func (st *sqlAuthStore) sealConfigRevision(ctx context.Context, key string, record *storedConfigRecord, revision int64) (string, error) {
	// A derived key must never stand in for a missing installation key.
	if key == "" {
		return "", errors.New("a configuration seal key is required")
	}
	doc, err := hydrateStoredConfig(ctx, st, key, record, revision)
	if err != nil {
		return "", err
	}
	var modelKey storedConfigRecord
	var raw string
	err = st.statement(configGet).Row(ctx, st.configConnection(ctx), storedSecretKind, StoredModelKey).Scan(&raw)
	switch {
	case err == nil:
		if err := json.Unmarshal([]byte(raw), &modelKey); err != nil {
			return "", fmt.Errorf("read model key for configuration history: %w", err)
		}
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	clear, err := json.Marshal(configSnapshot{
		Document: doc, Credentials: record.Credentials,
		SealedModelKey: modelKey.Sealed, ModelKeyRecorded: true,
	})
	if err != nil {
		return "", err
	}
	return sealStoredConfig(configSnapshotKey(key, revision), string(clear))
}

func (st *sqlAuthStore) insertConfigRevision(ctx context.Context, key string, record *storedConfigRecord, revision int64, previous, restored *int64, operation, actor string, changedAt int64) error {
	sealed, err := st.sealConfigRevision(ctx, key, record, revision)
	if err != nil {
		return err
	}
	return st.appendConfigRevision(ctx, revision, previous, restored, operation, actor, changedAt, sealed)
}

func (st *sqlAuthStore) appendConfigRevision(ctx context.Context, revision int64, previous, restored *int64, operation, actor string, changedAt int64, sealed string) error {
	result, err := st.statement(configRevisionInsert).Exec(ctx, st.tx, revision, previous, restored, operation, actor, changedAt, sealed)
	if err != nil {
		return fmt.Errorf("append configuration history: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(errors.New("configuration history row was not recorded"), err)
	}
	return nil
}
