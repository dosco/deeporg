package serv

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const routeConversations = "/api/v1/agent/threads"

func (s1 *HttpService) conversationsHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		tail := strings.TrimPrefix(r.URL.Path, routeConversations)
		parts := strings.Split(strings.Trim(tail, "/"), "/")
		if !auth.IsAuth(ctx) || !consoleSameOrigin(r) || !s.conversationAllowed(ctx) || len(parts[0]) > 128 {
			workspaceError(w, 404, "This conversation is unavailable.")
			return
		}
		status := http.StatusOK
		var out any
		var err error
		room := parts[0]
		decode := func(v any) bool {
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxMessageBytes+4096))
			d.DisallowUnknownFields()
			return kind == "application/json" && d.Decode(v) == nil && d.Decode(&struct{}{}) == io.EOF
		}
		q := r.URL.Query()
		switch {
		case room == "" && r.Method == http.MethodGet:
			var heads []conversationView
			heads, err = s.conversationHeads(ctx, "")
			if err == nil {
				owners := make(map[string]bool)
				visible := heads[:0]
				for _, v := range heads {
					active, checked := owners[v.OwnerID]
					if !checked {
						_, e := s.conversationMember(ctx, v.OwnerID)
						active = e == nil
						owners[v.OwnerID] = active
					}
					if active {
						visible = append(visible, v)
					}
				}
				out = map[string]any{"conversations": visible}
			}
		case room == "" && r.Method == http.MethodPost:
			var data struct {
				Title      string   `json:"title"`
				Recipients []string `json:"recipients"`
			}
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			out, err = s.createConversation(ctx, data.Title, data.Recipients)
			status = http.StatusCreated
		case len(parts) == 2 && parts[1] == "private" && r.Method == http.MethodGet:
			out, err = s.privateConversationReplies(ctx, room, q["request"], q.Get("history"))
		case len(parts) == 2 && parts[1] == "private" && r.Method == http.MethodPost:
			var data conversationPrivateAsk
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			out, err = s.askPrivateConversation(ctx, room, data)
		case len(parts) == 2 && parts[1] == "visibility" && r.Method == http.MethodGet:
			out, err = s.conversationVisibility(ctx, room, q.Get("message"))
		case len(parts) == 2 && parts[1] == "events" && r.Method == http.MethodGet:
			s.streamConversation(w, r.WithContext(ctx), room)
			return
		case len(parts) == 2 && parts[1] == "messages" && r.Method == http.MethodGet:
			after, before, rev := int64(-1), int64(0), int64(-1)
			around := q.Get("around")
			if q.Has("after") {
				after, err = strconv.ParseInt(q.Get("after"), 10, 64)
			}
			if err == nil && q.Has("before") {
				before, err = strconv.ParseInt(q.Get("before"), 10, 64)
			}
			if err == nil && q.Has("revision") {
				rev, err = strconv.ParseInt(q.Get("revision"), 10, 64)
			}
			if err != nil || q.Has("before") && before < 1 || q.Has("after") && after < 0 || q.Has("revision") && rev < 0 ||
				len(around) > 128 || q.Has("after") && (q.Has("before") || around != "") {
				err = errConversationInvalid
				break
			}
			verify := q["verify"]
			if len(verify) > 80 {
				err = errConversationInvalid
				break
			}
			for _, id := range verify {
				if len(id) > 128 {
					err = errConversationInvalid
					break
				}
			}
			if err != nil {
				break
			}
			out, err = s.readConversation(ctx, room, after, before, around, rev, verify...)
		case len(parts) == 2 && parts[1] == "messages" && r.Method == http.MethodPost:
			var data conversationSend
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			var receipt conversationReceipt
			receipt, err = s.sendConversation(ctx, room, data)
			out = receipt
			if !receipt.Duplicate {
				status = http.StatusCreated
			}
		case len(parts) == 2 && parts[1] == "seen" && r.Method == http.MethodPost:
			var data struct {
				Through int64 `json:"through,string"`
			}
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			err = s.setConversationSeen(ctx, room, data.Through)
			out = map[string]any{"seen": strconv.FormatInt(data.Through, 10)}
		case len(parts) == 2 && parts[1] == "bots" && r.Method == http.MethodPost:
			var data conversationBotChange
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			err = s.changeConversationBot(ctx, room, data)
			out = map[string]bool{"updated": true}
		case len(parts) == 2 && parts[1] == "members" && r.Method == http.MethodPost:
			var data struct {
				Version   string `json:"version"`
				Recipient string `json:"recipient"`
				Remove    bool   `json:"remove"`
			}
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			err = s.editConversation(ctx, room, data.Version, data.Recipient, data.Remove)
			out = map[string]bool{"updated": true}
		case len(parts) == 4 && parts[1] == "requests" && parts[3] == "stop" && r.Method == http.MethodPost:
			var data struct {
				Version int64 `json:"version,string"`
			}
			if !decode(&data) {
				err = errConversationInvalid
				break
			}
			err = s.stopConversationRequest(ctx, room, parts[2], data.Version)
			out = map[string]bool{"stopped": true}
		default:
			workspaceError(w, 404, "This conversation is unavailable.")
			return
		}
		switch {
		case !core.SourceAccessStillCurrent(ctx) || errors.Is(err, errThreadNotFound):
			workspaceError(w, 404, "This conversation is unavailable.")
		case errors.Is(err, errPrivateConflict), errors.Is(err, errConversationChanged) || errors.Is(err, errConversationConflict) || errors.Is(err, errConversationRequestDone):
			workspaceError(w, 409, err.Error())
		case errors.Is(err, errConversationBusy) || errors.Is(err, errConversationCapacity):
			w.Header().Set("Retry-After", "1")
			workspaceError(w, 429, err.Error())
		case errors.Is(err, errPrivateAnswer), errors.Is(err, errConversationInvalid) || errors.Is(err, errConversationBot):
			workspaceError(w, 422, err.Error())
		case err != nil:
			if s.log != nil {
				s.log.Warnf("conversation operation: %v", err)
			}
			workspaceError(w, 500, "Could not update or read the conversation.")
		default:
			if room != "" && r.Method == http.MethodPost && len(parts) > 1 && parts[1] != "private" {
				s.signalConversationRoom(s.conversationScope(ctx), room)
			}
			writeJSONStatus(w, status, out)
		}
	}), ah)
}

func (s *graphjinService) streamConversation(w http.ResponseWriter, r *http.Request, room string) {
	ctx := r.Context()
	v, err := s.conversationFor(ctx, room)
	f, ok := w.(http.Flusher)
	if err != nil || !ok {
		workspaceError(w, 404, "This conversation is unavailable.")
		return
	}
	hub := &s.liveService().revisions
	l := s.listenRevisions(map[string]string{conversationRevisionKey(v.scope, room): "change", "console-access": "access"})
	defer hub.remove(l)
	startSSE(w)
	f.Flush()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	expiry := time.NewTimer(time.Until(consoleSessionExpiry(auth.UserClaims(ctx), time.Now())))
	defer expiry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-expiry.C:
			writeSSE(w, f, 0, "access", true)
			return
		case <-t.C:
		case _, ok := <-l.ready:
			if !ok {
				return
			}
			hub.drain(l)
		}
		current, err := s.conversationFor(ctx, room)
		if err != nil || current.Version != v.Version || current.generation != v.generation {
			writeSSE(w, f, 0, "access", true)
			return
		}
		writeSSE(w, f, 0, "change", strconv.FormatInt(current.Revision, 10))
	}
}
