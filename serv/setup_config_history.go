package serv

import (
	"errors"
	"net/http"

	"github.com/dosco/graphjin/auth/v4"
)

const routeSetupHistory = "/api/v1/setup/history"

var errInvalidRestoreSettings = errors.New("these settings are incompatible with the current installation")

func (s *graphjinService) setupConfigHistory(w http.ResponseWriter, r *http.Request, ah auth.HandlerFunc) {
	ctx, ok := s.setupAdminContext(w, r, ah)
	if !ok {
		return
	}
	st := s.configStore()
	if st == nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "settings history is unavailable for this server"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		before := r.URL.Query().Get("before")
		if before != "" {
			if _, err := parseConfigRevision(before); err != nil {
				writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "invalid history cursor"})
				return
			}
		}
		history, err := st.configHistory(ctx, before)
		if err != nil {
			writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": "could not load settings history"})
			return
		}
		writeJSONStatus(w, http.StatusOK, struct {
			configHistory
			ActiveRevision string `json:"active_revision"`
		}{history, s.conf().storeVersion})
	case http.MethodPost:
		var req struct {
			Revision string `json:"revision"`
			Version  string `json:"version"`
		}
		if !decodeSetupJSON(w, r, &req) {
			return
		}
		target, targetErr := parseConfigRevision(req.Revision)
		expected, expectedErr := parseConfigRevision(req.Version)
		if targetErr != nil || expectedErr != nil || target >= expected {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "choose a revision older than the current settings"})
			return
		}

		lock := s.configLocker()
		lock.Lock()
		defer lock.Unlock()
		// Keep the local version check and commit together with respect to reloads.
		s.storeApplyMu.Lock()
		defer s.storeApplyMu.Unlock()
		version, err := s.configEditRevision(ctx, req.Version)
		if err == nil {
			version, err = st.undoConfig(ctx, s.conf().storeSealKey, req.Revision, version, validateRestoreSettings)
		}
		switch {
		case errors.Is(err, errconfigRevisionNotFound):
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "that settings revision is unavailable"})
		case errors.Is(err, errInvalidRestoreSettings):
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": errInvalidRestoreSettings.Error()})
		case err != nil:
			writeStoredConfigUpdateError(w, err, "could not restore settings")
		default:
			s.replyConfigChange(w, map[string]any{"revision": version}, s.configApplier != nil)
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func validateRestoreSettings(doc string) error {
	cfg, err := NewConfig(doc, "yaml")
	if err != nil {
		return errInvalidRestoreSettings
	}
	if err := cfg.NormalizeSources(); err != nil {
		return errInvalidRestoreSettings
	}
	return nil
}
