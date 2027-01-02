package serv

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/dosco/graphjin/auth/v4"
)

// These are private change counters, not a second copy of the records. There
// is one key per audience and topic, never a row per event, run or browser.
// workspaceKey fits the revision table's 64-character domain on every store.
func consoleRevision(topic, account, owner string) string {
	return workspaceKey("console", topic, account, owner)
}

func (s *graphjinService) consoleChanged(ctx context.Context, topic, account, owner string) {
	if s == nil || s.conf() == nil || !s.conf().Core.Artifacts.Enabled || s.gj() == nil {
		return
	}
	// Never borrow a pending transaction or wake a reader before commit.
	if ctx.Value(internalStoreTxKey{}) != nil {
		return
	}
	key := consoleRevision(topic, account, owner)
	if err := s.incrementRevision(ctx, key); err != nil {
		if s.log != nil {
			s.log.Warnf("record console %s change: %v", topic, err)
		}
		return
	}
	s.liveService().revisionChanged(ctx, key)
}

type consoleAudience struct {
	keys      map[string]string
	access    map[int64]string
	principal workspacePrincipal
	notices   []inboxScope
}

func (a *consoleAudience) add(topic, account, owner string) {
	a.keys[consoleRevision(topic, account, owner)] = topic
}

func (a *consoleAudience) work(account, owner string) {
	a.add("extensions", "", "")
	a.add("extensions", account, "")
	for _, topic := range []string{"tasks", "watches", "artifacts", "runs", "extensions"} {
		a.add(topic, account, owner)
	}
}

// Like the unified Inbox, this endpoint starts with the login. Work keys
// are restricted to one selected membership. Only Inbox changes span grants.
func (s *graphjinService) consoleAudience(ctx context.Context, selected string) (consoleAudience, error) {
	a := consoleAudience{keys: map[string]string{"console-access": "check"}, access: make(map[int64]string)}
	if s.workspaceDirectory == nil {
		owner, ok := artifactUserID(ctx)
		if !ok || selected != "" || isAgentCaller(ctx) {
			return a, errors.New("missing console identity")
		}
		account := workAccountID(ctx)
		a.work(account, owner)
		a.add("notifications", account, owner)
		if s.notificationsEnabled() && s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead) {
			a.notices = append(a.notices, inboxScope{account: account, owner: owner})
		}
		if s.reviewAllowed(ctx, systemActionRead) {
			a.add("reviews", account, "")
			a.add("reviews", account, owner)
		}
		return a, nil
	}
	p, rows, err := s.workspaceMemberships(ctx)
	if err != nil || p.id == 0 {
		return a, errors.New("missing console membership")
	}
	a.principal = p
	if selected == "" && s.workspaceInstallationAdmin(ctx, p) {
		a.add("extensions", "", "")
	}
	selectedOK := selected == ""
	for _, m := range rows {
		scoped := s.workspaceContext(ctx, p, m)
		version := workspaceScope(scoped).version
		if version == "" {
			return a, errors.New("cannot verify account access")
		}
		a.access[m.ID] = workspaceKey(m.owner(), m.Role, m.Name, version)
		if s.notificationsEnabled() && s.nativeSystemRootAccess(scoped, notificationsRootTable, systemActionRead) {
			a.add("notifications", m.account(), m.owner())
			a.notices = append(a.notices, inboxScope{account: m.account(), owner: m.owner(), name: m.Name})
		}
		if s.reviewAllowed(scoped, systemActionRead) {
			a.add("reviews", m.account(), "")
			a.add("reviews", m.account(), m.owner())
		}
		if m.Role == "admin" || s.workspaceInstallationAdmin(ctx, p) {
			a.add("invites", m.account(), "")
			if selected == m.account() {
				a.keys[consoleRevision("extension-reviews", m.account(), "")] = "extensions"
			}
		}
		if selected == m.account() {
			selectedOK = true
			a.work(m.account(), m.owner())
		}
	}
	if !selectedOK {
		return a, errors.New("selected account unavailable")
	}
	return a, nil
}

// Recheck the login, immutable grants and access revisions before each hint.
// Loading source lists and compiling scopes is only needed at connection time.
func (s *graphjinService) consoleCurrent(ctx context.Context, a consoleAudience) bool {
	d := s.workspaceDirectory
	if d == nil {
		return a.principal.id == 0
	}
	p, ok, err := s.workspacePrincipal(ctx)
	if !ok || err != nil {
		return false
	}
	p.id, err = d.user(ctx, p.key)
	if err != nil || p != a.principal {
		return false
	}
	rows, err := d.memberships(ctx, p)
	if err != nil || len(rows) != len(a.access) {
		return false
	}
	for _, m := range rows {
		h, err := d.accessHeader(ctx, d.db, m.ID)
		if err != nil || a.access[m.ID] != workspaceKey(m.owner(), m.Role, m.Name, h.version) {
			return false
		}
	}
	return true
}

func (s1 *HttpService) consoleEvents(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		s := s1.Load().(*graphjinService)
		if !s.conf().Core.Artifacts.Enabled || s.gj() == nil {
			http.NotFound(w, r)
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		selected := r.URL.Query().Get("account")
		a, err := s.consoleAudience(ctx, selected)
		if err != nil {
			workspaceError(w, http.StatusUnauthorized, "console access unavailable")
			return
		}
		f, ok := w.(http.Flusher)
		if !ok {
			workspaceError(w, http.StatusInternalServerError, "streaming unavailable")
			return
		}
		s.streamConsole(ctx, w, f, a)
	}), ah)
}

func (s *graphjinService) streamConsole(ctx context.Context, w http.ResponseWriter, f http.Flusher, a consoleAudience) {
	l := s.listenRevisions(a.keys)
	defer s.revisions.remove(l)
	startSSE(w)
	f.Flush()
	started := false
	expiry := time.NewTimer(time.Until(consoleSessionExpiry(auth.UserClaims(ctx), time.Now())))
	defer expiry.Stop()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	engine := s.gj()
	for {
		var changed map[string]int64
		select {
		case <-ctx.Done():
			return
		case <-expiry.C:
			writeSSE(w, f, 0, "access", nil)
			return
		case <-ping.C:
			if !started {
				return
			}
		case _, ok := <-l.ready:
			if !ok {
				return
			}
			changed = s.revisions.drain(l)
			if len(changed) == 0 {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		if engine != s.gj() || changed["config"] != 0 || !s.consoleCurrent(ctx, a) {
			writeSSE(w, f, 0, "access", nil)
			return
		}
		// The first snapshot establishes the baseline. The client re-reads
		// active queries on ready, also covering the gap during reconnect.
		switch {
		case !started:
			started = true
			writeSSE(w, f, 0, "ready", true)
		case changed == nil:
			writeSSE(w, f, 0, "ping", true)
		default:
			delete(changed, "check")
			if len(changed) > 0 {
				writeSSE(w, f, 0, "invalidate", slices.Sorted(maps.Keys(changed)))
			}
		}
	}
}

// Called only after the membership or policy transaction commits.
func (d *workspaceDirectory) accessChanged(ctx context.Context) {
	if s := d.console; s != nil && s.gj() != nil {
		if err := s.bumpArtifactRevision(ctx, "console-access"); err != nil && s.log != nil {
			s.log.Warnf("record access change: %v", err)
		}
	}
}
