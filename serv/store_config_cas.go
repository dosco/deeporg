package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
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
	if record.Sealed == "" {
		return "", version, nil
	}
	doc, err := openStoredConfig(sealKey, record.Sealed)
	if err != nil {
		return "", "", err
	}
	return doc, version, nil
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
