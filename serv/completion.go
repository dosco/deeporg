package serv

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/dosco/graphjin/core/v4"
)

func (s1 *HttpService) apiV1Completion() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			workspaceError(w, http.StatusMethodNotAllowed, "use POST for completion")
			return
		}
		var req core.CompletionRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || !req.Valid() {
			workspaceError(w, http.StatusBadRequest, "invalid completion context")
			return
		}
		s := s1.Load().(*graphjinService)
		gj := s.gj()
		if gj == nil {
			workspaceError(w, http.StatusServiceUnavailable, "schema unavailable")
			return
		}
		items, err := gj.Complete(s.applyIdentityContext(r.Context()), req)
		if err != nil || s1.Load() != s || s.gj() != gj {
			workspaceError(w, http.StatusForbidden, "completion unavailable for the current access")
			return
		}
		writeJSONStatus(w, http.StatusOK, items)
	})
}
