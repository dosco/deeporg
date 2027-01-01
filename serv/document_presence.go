package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Cursor offsets count Unicode code points in the committed note. Positions
// never contain typed text, formula values, query results or chat identifiers.
type documentPosition struct {
	Block string `json:"block"`
	Start int    `json:"start,omitempty"`
	End   int    `json:"end,omitempty"`
	Cell  string `json:"cell,omitempty"`
}

type documentCursor struct {
	Member string `json:"member"`
	documentPosition
}
type documentPresence struct {
	Agent   string           `json:"agent,omitempty"`
	Latest  string           `json:"latest,omitempty"`
	Session string           `json:"session"`
	Head    int64            `json:"head"`
	Cursors []documentCursor `json:"cursors"`
}

var documentCell = regexp.MustCompile(`^[A-Z]([1-9][0-9]?|100)$`)

func (p documentPosition) valid(d gjagent.WorkDocument) bool {
	if p.Block == "" {
		return p == (documentPosition{})
	}
	for _, b := range d.Blocks {
		if b.ID != p.Block {
			continue
		}
		switch b.Kind {
		case "markdown":
			return p.Cell == "" && p.Start >= 0 && p.End >= p.Start && p.End <= utf8.RuneCountInString(strings.ReplaceAll(b.Text, "\r\n", "\n"))
		case "spreadsheet":
			return p.Start == 0 && p.End == 0 && documentCell.MatchString(p.Cell)
		}
	}
	return false
}

// The stream owns a short-lived session. Rooms are local to this service.
// The revision store remains authoritative across restarts and replicas.
type documentRoomKey struct{ account, namespace, id string }
type documentPeer struct {
	member, grant, policy string
	wake                  chan struct{}
	audience              string
	revision              int64
	position              documentPosition
	until                 time.Time
}
type documentHub struct {
	writers map[documentRoomKey]*documentWriter
	working map[documentRoomKey]map[string]string
	mu      sync.Mutex
	rooms   map[documentRoomKey]map[string]*documentPeer
	count   int
}

const documentCursorTTL = 9 * time.Second

func (h *documentHub) join(key documentRoomKey, p *documentPeer) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms == nil {
		h.rooms = make(map[documentRoomKey]map[string]*documentPeer)
	}
	room := h.rooms[key]
	if h.count >= 1024 || len(room) >= maxCollaborators {
		return "", errDocumentConflict
	}
	tabs := 0
	for _, other := range room {
		if other.member == p.member {
			tabs++
		}
	}
	if tabs >= 4 {
		return "", errDocumentConflict
	}
	if room == nil {
		room = map[string]*documentPeer{}
		h.rooms[key] = room
	}
	token := taskRandomHex()
	room[token] = p
	h.count++
	return token, nil
}

func notifyDocumentPeers(room map[string]*documentPeer, except string) {
	for token, other := range room {
		if token != except {
			select {
			case other.wake <- struct{}{}:
			default:
			}
		}
	}
}

// Activity is ephemeral and contains only a server-selected phase. Never
// stream drafts, model output, or private report data to a room.
func (h *documentHub) activity(key documentRoomKey, stage string) func() {
	token := taskRandomHex()
	h.mu.Lock()
	if h.working == nil {
		h.working = make(map[documentRoomKey]map[string]string)
	}
	if h.working[key] == nil {
		h.working[key] = make(map[string]string)
	}
	h.working[key][token] = stage
	notifyDocumentPeers(h.rooms[key], "")
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.working[key], token)
		if len(h.working[key]) == 0 {
			delete(h.working, key)
		}
		notifyDocumentPeers(h.rooms[key], "")
	}
}
func (h *documentHub) changed(key documentRoomKey) {
	h.mu.Lock()
	defer h.mu.Unlock()
	notifyDocumentPeers(h.rooms[key], "")
}
func (h *documentHub) leave(key documentRoomKey, token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[key]
	if p := room[token]; p != nil {
		delete(room, token)
		h.count--
		if len(room) == 0 {
			delete(h.rooms, key)
		} else if p.position.Block != "" {
			notifyDocumentPeers(room, "")
		}
	}
}

func (h *documentHub) snapshot(key documentRoomKey, token string, v documentView, now time.Time) documentPresence {
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[key]
	out := documentPresence{Session: token, Head: v.Head, Cursors: []documentCursor{}}
	if v.Access.Role == docOwner {
		for _, stage := range h.working[key] {
			out.Agent = max(out.Agent, stage)
		}
	}
	for id, other := range room {
		if id == token || other.position.Block == "" || other.revision != v.Head || other.policy != room[token].policy ||
			other.audience != v.Access.version || !now.Before(other.until) || !other.position.valid(v.Document) {
			continue
		}
		out.Cursors = append(out.Cursors, documentCursor{other.member, other.position})
	}
	slices.SortFunc(out.Cursors, func(a, b documentCursor) int { return strings.Compare(a.Member, b.Member) })
	return out
}

func (h *documentHub) update(ctx context.Context, key documentRoomKey, c documentCommand, v documentView) error {
	member, _ := artifactUserID(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	room := h.rooms[key]
	p := room[c.Session]
	// A disconnected tab can race a final autosave. Keep its draft for
	// review on a lost session. Actual grant loss fails in loadDocument.
	if p == nil {
		return errDocumentConflict
	}
	if p.member != member || p.policy != workspaceScope(ctx).version || p.grant != v.Access.Grant {
		return errDocumentAccess
	}
	if c.Cursor == nil {
		return nil // A live edit is pinned to this session too.
	}
	if c.Revision != v.Head || c.Revision < p.revision {
		return errDocumentConflict
	}
	now := time.Now()
	changed := p.position != *c.Cursor || p.audience != v.Access.version || p.revision != c.Revision || !now.Before(p.until)
	p.revision, p.position, p.audience, p.until = c.Revision, *c.Cursor, v.Access.version, now.Add(documentCursorTTL)
	if changed {
		notifyDocumentPeers(room, c.Session)
	}
	return nil
}

// Send only current-revision positions and a revision invalidation. Clients
// fetch content through the normal authorized read. Coalesce bursts and
// periodically check for commits or revocations handled by another process.
func (s *graphjinService) collaborateDocument(ctx context.Context, ns string, w http.ResponseWriter, c documentCommand) error {
	flusher, ok := w.(http.Flusher)
	if !ok || c.ID == "" || c.Revision <= 0 || isAgentCaller(ctx) || c.Capture != "" || c.Cursor != nil || c.Session != "" || c.Patch != nil ||
		c.Submission != nil || c.Sharing != nil || c.Page != nil || c.Definitions != nil || c.Period != nil || c.Inputs != nil {
		return errDocumentAccess
	}
	ref := gjagent.DocumentRef{ID: c.ID}
	first, err := s.loadDocument(ctx, ns, ref)
	if err != nil || first.Access.Role == docReport || c.Revision < first.Access.From || c.Revision > first.Head {
		return errDocumentAccess
	}
	key := documentRoomKey{workAccountID(ctx), ns, c.ID}
	member, _ := artifactUserID(ctx)
	peer := &documentPeer{member: member, policy: workspaceScope(ctx).version, grant: first.Access.Grant, wake: make(chan struct{}, 1)}
	token, err := s.documentRooms.join(key, peer)
	if err != nil {
		return err
	}
	defer s.documentRooms.leave(key, token)
	rt := s.runtime()
	expiry := consoleSessionExpiry(auth.UserClaims(ctx), time.Now())
	// A cursor wake can occur many times a second. Follow the newest
	// capture once per owner stream, with reconciliation for other replicas.
	const reconcile = 2 * time.Second
	var captures <-chan core.QueryChangeBatch
	var latest string
	if first.Access.Role == docOwner {
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		captures, err = s.storeQuery("document_captures", "id").As("captures").
			Where(gql.Eq("document_id", c.ID)).OrderBy(gql.Desc("created_at"), gql.Desc("id")).Limit(1).
			Live(s.internalStoreContext(live), rt.gj, map[string]string{"captures": "id"}, nil, reconcile)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case batch, open := <-captures:
			if !open {
				return errDocumentAccess
			}
			if latest, err = latestDocumentCapture(batch); err != nil {
				return err
			}
		}
	}
	startSSE(w)
	poll := time.NewTicker(reconcile)
	defer poll.Stop()
	for {
		v, err := s.loadDocument(ctx, ns, ref)
		now := time.Now()
		if err != nil || v.Access.Grant != peer.grant || v.Access.Role == docReport || s.runtime() != rt || !now.Before(expiry) {
			writeSSE(w, flusher, 0, "access", nil)
			return nil
		}
		frame := s.documentRooms.snapshot(key, token, v, now)
		if v.Access.Role == docOwner {
			frame.Latest = latest
		}
		body, err := json.Marshal(frame)
		// Pin both the membership grant and the audience, so a cursor cannot
		// outlive removal while the response is being encoded.
		a, head, check := s.documentAccessFor(ctx, ns, c.ID)
		if err != nil || check != nil || a.Grant != peer.grant || !core.SourceAccessStillCurrent(ctx) {
			writeSSE(w, flusher, 0, "access", nil)
			return nil
		}
		if a.version == v.Access.version && head == v.Head {
			// Bound a blocked client so it cannot occupy a room indefinitely.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err = fmt.Fprintf(w, "event: presence\ndata: %s\n\n", body); err != nil {
				return nil
			}
			flusher.Flush()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-poll.C:
		case batch, open := <-captures:
			if !open || batch.Err != nil {
				writeSSE(w, flusher, 0, "access", nil)
				return nil
			}
			if latest, err = latestDocumentCapture(batch); err != nil {
				return err
			}
		case <-peer.wake:
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(35 * time.Millisecond):
			}
		}
	}
}

// Order is the complete current list of IDs, including after a reset or
// removal. Capture contents never enter the presence stream.
func latestDocumentCapture(batch core.QueryChangeBatch) (string, error) {
	if batch.Err != nil {
		return "", batch.Err
	}
	ids := batch.Changes.Roots["captures"].Order
	if len(ids) == 0 {
		return "", nil
	}
	var id string
	if len(ids) != 1 || json.Unmarshal(ids[0], &id) != nil || id == "" {
		return "", errDocumentRead
	}
	return id, nil
}
