package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const storedConfigCASAttempts = 8

// ErrStoredConfigChanged is returned when a versioned write to the stored
// configuration fails because the stored version is not expected.
var ErrStoredConfigChanged = errors.New("stored configuration changed")

type storedConfigPhaseError struct {
	msg string
	err error
}

func (e *storedConfigPhaseError) Error() string { return e.msg }
func (e *storedConfigPhaseError) Unwrap() error { return e.err }

// WriteStoredConfigIfVersion replaces the stored configuration only when its
// current version matches expected (from StoredConfigVersion or a prior write;
// "" or "none" matches a store with no stored configuration yet). It returns
// the new version after the write, or ErrStoredConfigChanged when another write
// intervened.
func WriteStoredConfigIfVersion(ctx context.Context, store, sealKey, doc, expected string) (string, error) {
	st, done, err := openStoreSettings(ctx, store)
	if err != nil {
		return "", err
	}
	defer done()
	return writeStoredConfigIfVersion(ctx, st, sealKey, doc, expected)
}

func readStoredConfigWithVersion(ctx context.Context, st *sqlAuthStore, sealKey string) (string, string, error) {
	for range storedConfigCASAttempts {
		doc, version, err := readStoredConfigRevision(ctx, st, sealKey)
		if !errors.Is(err, ErrStoredConfigChanged) {
			return doc, version, err
		}
	}
	return "", "", ErrStoredConfigChanged
}

// Bind each projection to the requested config revision in one statement.
// A stale revision returns no rows. An empty child table at the current
// revision returns one row of NULLs from the left join.
func configRowsAtVersion(table gql.Table, fields, orderBy []storeColumn) core.Document {
	join := gql.Object(
		gql.Arg("table", gql.Enum(table.TableName())),
		gql.Arg("as", gql.Enum("entry")),
		gql.Arg("kind", gql.Enum("left")),
		gql.Arg("on", gql.Object(gql.Arg("always", true))),
	)
	q := authByKey.Where(authCols.Version.EqParam("v3")).
		Arg("as", gql.Enum("cfg")).Arg("join", gql.List(join))
	for _, col := range fields {
		q = q.Select(gql.Field(col).Arg("from", gql.Enum("entry")))
	}
	order := make([]any, len(orderBy))
	for i, col := range orderBy {
		order[i] = gql.Object(gql.Arg("col", "entry."+col.ColumnName()), gql.Arg("dir", gql.Enum("asc")))
	}
	return mustStoreDocument(q.Arg("order_by", gql.List(order...)))
}

func readStoredConfigRevision(ctx context.Context, st *sqlAuthStore, sealKey string) (string, string, error) {
	row, err := st.get(ctx, storedConfigKind, storedConfigID)
	if err != nil {
		return "", "", err
	}
	if row == nil {
		return "", storedConfigNoVersion, nil
	}
	var record storedConfigRecord
	if err := json.Unmarshal(row.data, &record); err != nil {
		return "", "", err
	}
	version := strconv.FormatInt(row.version, 10)
	if record.Format != storedConfigurationFormat {
		return "", version, errWorkspaceFormat
	}
	doc, err := openStoredConfig(sealKey, record.Sealed)
	if err != nil {
		return "", version, err
	}
	sources, err := loadStoredSources(ctx, st, sealKey, row.version, record.SourceCount)
	if err != nil {
		return "", version, err
	}
	doc, err = hydrateCompilerRoles(ctx, st, sealKey, doc, row.version, record.CompilerRuleCount, sources, record.SourcesPresent)
	return doc, version, err
}

func writeStoredConfigIfVersion(ctx context.Context, st *sqlAuthStore, sealKey, doc, expected string) (string, error) {
	if err := ValidateStoredConfig(doc); err != nil {
		return "", err
	}
	rec, err := prepareStoredConfig(ctx, st, sealKey, doc, nil)
	if err != nil {
		return "", err
	}
	return commitStoredConfig(ctx, st, rec, expected)
}
func commitStoredConfig(ctx context.Context, st *sqlAuthStore, rec *storedConfigRecord, expected string) (string, error) {
	return commitCompilerConfig(ctx, st, rec, func(writer *sqlAuthStore) (string, error) {
		return writeConfigCAS(ctx, writer, rec, expected)
	})
}

func commitCompilerConfig(ctx context.Context, st *sqlAuthStore, rec *storedConfigRecord, write func(*sqlAuthStore) (string, error)) (string, error) {
	return storeWithBusyRetry(ctx, st.dbType, func() (string, error) {
		var version string
		err := storeTransaction(ctx, st.db, st.dbType, func(tx *sql.Tx) error {
			var data string
			err := st.statement(configGet).Row(ctx, tx, storedConfigKind, storedConfigID).Scan(&data)
			if err == nil {
				var existing storedConfigRecord
				if err = json.Unmarshal([]byte(data), &existing); err != nil {
					return err
				}
				if existing.Format != storedConfigurationFormat {
					return errWorkspaceFormat
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			writer := *st
			writer.tx = tx
			version, err = write(&writer)
			if err != nil {
				return err
			}
			if err := persistCompilerRules(ctx, tx, st, rec.roles); err != nil {
				return err
			}
			if err := persistStoredSources(ctx, tx, st, rec.sources); err != nil {
				return err
			}
			if rec.accessAudit != nil {
				audit := *rec.accessAudit
				audit.Revision = version
				return writer.upsert(ctx, installationAccessAuditKind, version, audit, time.Time{})
			}
			return nil
		})
		return version, err
	})
}

func writeConfigCAS(ctx context.Context, st *sqlAuthStore, rec *storedConfigRecord, expected string) (string, error) {

	if expected == "" || expected == storedConfigNoVersion {
		won, err := st.insertIfAbsent(ctx, storedConfigKind, storedConfigID, rec, time.Time{})
		if err != nil {
			return "", err
		}
		if !won {
			return "", ErrStoredConfigChanged
		}
		return "0", nil
	}
	ver, err := strconv.ParseInt(expected, 10, 64)
	if err != nil || ver < 0 {
		return "", fmt.Errorf("%q is not a stored configuration version; use the one StoredConfigVersion returns", expected)
	}
	won, err := st.updateIfVersion(ctx, storedConfigKind, storedConfigID, rec, ver, time.Time{})
	if err != nil {
		return "", err
	}
	if !won {
		return "", ErrStoredConfigChanged
	}
	return strconv.FormatInt(ver+1, 10), nil
}

// updateStoredConfig applies transform against a snapshot of the stored
// configuration and saves the result with optimistic concurrency, re-reading
// and retrying if another writer commits first.
func updateStoredConfig(
	ctx context.Context,
	st *sqlAuthStore,
	sealKey string,
	transform func(doc string) (string, error),
) (string, error) {
	for range storedConfigCASAttempts {
		doc, version, err := readStoredConfigWithVersion(ctx, st, sealKey)
		if err != nil {
			return "", &storedConfigPhaseError{msg: "could not read the stored configuration", err: err}
		}
		updated, err := transform(doc)
		if err != nil {
			return "", &storedConfigPhaseError{msg: err.Error(), err: err}
		}
		newVersion, err := writeStoredConfigIfVersion(ctx, st, sealKey, updated, version)
		if !errors.Is(err, ErrStoredConfigChanged) {
			return newVersion, err
		}
	}
	return "", ErrStoredConfigChanged
}

func writeStoredConfigUpdateError(w http.ResponseWriter, err error, saveFailedMsg string) {
	if errors.Is(err, ErrStoredConfigChanged) {
		writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "the stored configuration changed while saving; try again"})
		return
	}
	var phaseErr *storedConfigPhaseError
	if errors.As(err, &phaseErr) {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": phaseErr.msg})
		return
	}
	writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": saveFailedMsg})
}
