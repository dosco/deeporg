package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

type inboxScope struct{ account, owner, name string }

type inboxDelta struct {
	core.ListChanges
	Reset  bool  `json:"reset"`
	Unseen int64 `json:"unseen_count"`
}

// Only this view spans memberships. The server builds the exact grant pairs
// from its verified audience, never an account list supplied by a browser.
func (s *graphjinService) syncInbox(ctx context.Context, a consoleAudience, prev *core.QuerySyncState) (inboxDelta, *core.QuerySyncState, error) {
	var out inboxDelta
	if len(a.notices) == 0 {
		return out, nil, errNotificationNotFound
	}
	var terms []gql.Predicate
	byAccount := make(map[string]inboxScope, len(a.notices))
	for _, scope := range a.notices {
		terms = append(terms, gql.And(gql.Eq("account_id", scope.account), gql.Eq("owner_id", scope.owner)))
		byAccount[scope.account] = scope
	}
	allowed := gql.Or(terms...)
	n := storecols.Notifications
	view := s.notificationQuery().As("inbox").Where(allowed).OrderBy(n.CreatedAt.Desc(), n.ID.Desc()).Limit(100)
	changes, next, err := view.SyncQuery(s.internalStoreContext(ctx), s.gj(), map[string]string{"inbox": "id"}, prev, nil, nil)
	if err != nil {
		return out, nil, err
	}
	out.Reset = changes.Reset
	out.ListChanges = changes.Roots["inbox"]
	// The checkpoint covers the raw rows. Send only the public projection.
	for i, raw := range out.Upserted {
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			return inboxDelta{}, nil, err
		}
		scope, ok := byAccount[stringMapValue(row, "account_id")]
		if !ok || !matchesThreadOwner(row, scope.owner, scope.account) {
			return inboxDelta{}, nil, errNotificationNotFound
		}
		item := notificationAPIRow(row)
		if a.principal.id != 0 {
			item["workspace_id"], item["workspace_name"] = scope.account, scope.name
		}
		out.Upserted[i], err = json.Marshal(item)
		if err != nil {
			return inboxDelta{}, nil, err
		}
	}
	count, err := s.internalStoreResult(core.WithoutDataCache(ctx), s.storeQuery("notifications", "count_id").Where(allowed, n.Seen.Eq(false)))
	if err != nil {
		return inboxDelta{}, nil, err
	}
	out.Unseen = countFromAggregate(count)
	return out, next, nil
}

// Reuse the shared revision reader. No per-tab database polling, and the
// original cursor stream remains available to notification event consumers.
func (s *graphjinService) streamInboxList(ctx context.Context, w http.ResponseWriter) {
	f, ok := w.(http.Flusher)
	a, err := s.consoleAudience(ctx, "")
	if !ok || err != nil || len(a.notices) == 0 || isAgentCaller(ctx) {
		workspaceError(w, http.StatusForbidden, "Inbox access unavailable")
		return
	}
	keys := map[string]string{"console-access": "check"}
	for key, topic := range a.keys {
		if topic == "notifications" {
			keys[key] = topic
		}
	}
	l := s.listenRevisions(keys)
	defer s.revisions.remove(l)
	engine := s.gj()
	expiry := time.NewTimer(time.Until(consoleSessionExpiry(auth.UserClaims(ctx), time.Now())))
	defer expiry.Stop()
	ping := time.NewTicker(notificationStreamPing)
	defer ping.Stop()
	startSSE(w)
	f.Flush()
	var prev *core.QuerySyncState
	current := func() bool {
		return ctx.Err() == nil && s.gj() == engine && s.consoleCurrent(ctx, a) && core.SourceAccessStillCurrent(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-expiry.C:
			writeSSE(w, f, 0, "access", nil)
			return
		case <-ping.C:
			if !current() {
				writeSSE(w, f, 0, "access", nil)
				return
			}
			if _, err := fmt.Fprint(w, "event: ping\ndata: true\n\n"); err != nil {
				return
			}
			f.Flush()
			continue
		case _, open := <-l.ready:
			if !open {
				return
			}
			changed := s.revisions.drain(l)
			if !current() {
				writeSSE(w, f, 0, "access", nil)
				return
			}
			if _, ok := changed["notifications"]; !ok && prev != nil {
				continue
			}
		}
		delta, next, err := s.syncInbox(ctx, a, prev)
		if !current() {
			writeSSE(w, f, 0, "access", nil)
			return
		}
		if err != nil {
			writeSSE(w, f, 0, "error", nil)
			return
		}
		writeSSE(w, f, 0, "inbox", delta)
		prev = next
	}
}
