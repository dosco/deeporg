package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const routeThreadShares = "/api/v1/agent/shares"

type threadShareChange struct {
	Action      string `json:"action"`
	Version     string `json:"version"`
	Recipient   string `json:"recipient"`
	Through     int64  `json:"through"`
	Preview     string `json:"preview"`
	Analysis    string `json:"analysis"`
	Grant       string `json:"grant"`
	Mode        string `json:"mode"`
	Summary     string `json:"summary"`
	Instruction string `json:"instruction"`
	Approved    bool   `json:"approved"`
	Member      string `json:"member"`
}

func (s1 *HttpService) threadSharesHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Cache-Control", "private, no-store")
		ctx := s.applyIdentityContext(r.Context())
		q := r.URL.Query()
		id := q.Get("thread")
		unavailable := func() { workspaceError(w, http.StatusNotFound, "This shared conversation is unavailable.") }
		if !auth.IsAuth(ctx) || !consoleSameOrigin(r) || !s.sharingEnabled() || isAgentCaller(ctx) || id == "" || len(id) > 128 || workAccountID(ctx) == "" {
			unavailable()
			return
		}
		if q.Has("grant") {
			after, err := strconv.ParseInt(q.Get("after"), 10, 64)
			if r.Method != http.MethodGet || q.Get("grant") == "" || q.Has("after") && err != nil {
				unavailable()
				return
			}
			data, err := s.sharedPage(ctx, id, q.Get("grant"), q.Get("version"), after)
			if err != nil {
				unavailable()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		if !s.shareManagerAllowed(ctx) {
			unavailable()
			return
		}
		var change threadShareChange
		switch r.Method {
		case http.MethodGet:
			change.Action = "list"
		case http.MethodPost:
			mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			if mt != "application/json" || dec.Decode(&change) != nil || dec.Decode(&struct{}{}) != io.EOF {
				workspaceError(w, 400, "Invalid share request.")
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(405)
			return
		}
		if change.Action == "draft" {
			// The draft and review share the model timeout. Keep the HTTP
			// response writable even when they outlast the server default.
			extendDeadlineForAgent(w, s.conf())
		}
		result, err := s.manageThreadShares(ctx, id, change)
		switch err {
		case nil:
			writeJSONStatus(w, 200, result)
		case errThreadNotFound:
			unavailable()
		case errShareChanged:
			workspaceError(w, 409, err.Error())
		case errDisclosure, errShareConfirm, errShareDraft, errShareLiteral, errShareAccess, errShareRecipient, errShareCoverage, errSharePrivate, errShareSize:
			workspaceError(w, 422, err.Error())
		default:
			if errors.Is(err, errThreadBusy) {
				workspaceError(w, 409, "Wait for the current reply to finish.")
				return
			}
			workspaceError(w, 500, "Could not update this share.")
		}
	}), ah)
}

func (s *graphjinService) manageThreadShares(ctx context.Context, id string, c threadShareChange) (any, error) {
	if !s.shareManagerAllowed(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errThreadNotFound
	}
	parent, err := s.ownedThreadStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	a, version, err := s.loadThreadShares(ctx, id)
	if err != nil {
		return nil, err
	}
	if version == "new" {
		a.Account = workAccountID(ctx)
		a.Owner, _ = artifactUserID(ctx)
		a.Created = stringMapValue(parent, "created_at")
	}
	if !a.matches(parent) {
		return nil, errThreadNotFound
	}
	if c.Action == "list" {
		a.Recipients, err = s.activeThreadRecipients(ctx, a)
		if err != nil {
			return nil, err
		}
		recipients := s.listThreadRecipients(ctx, a)
		if !core.SourceAccessStillCurrent(ctx) {
			return nil, errShareChanged
		}
		return map[string]any{"recipients": recipients, "version": version, "history": a.History}, nil
	}
	if c.Version != version {
		return nil, errShareChanged
	}
	if c.Action == "revoke" {
		i := slices.IndexFunc(a.Recipients, func(r threadRecipient) bool { return r.Grant == c.Grant })
		if i < 0 {
			return nil, errShareChanged
		}
		a.recordChange(a.Recipients[i], "revoke", workspaceScope(ctx).version)
		a.Recipients = slices.Delete(a.Recipients, i, i+1)
		return map[string]bool{"revoked": true}, s.saveThreadShares(ctx, id, a, version)
	}
	if c.Action != "preview" && c.Action != "share" && c.Action != "analyze" && c.Action != "draft" {
		return nil, errThreadNotFound
	}
	if stringMapValue(parent, "active_run_id") != "" {
		return nil, errThreadBusy
	}
	label := strings.TrimSpace(c.Recipient)
	member := label
	if _, ok := positiveWorkspaceID(member); !ok {
		label = normalizeEmail(label)
		if !validAccountEmail(label) {
			return nil, errShareRecipient
		}
		_, member, _, err = s.localRecipient(ctx, label)
		if err != nil || member == "" {
			return nil, errShareRecipient
		}
	}
	if c.Member != "" && c.Member != member {
		return nil, errShareChanged
	}
	if member == a.Owner {
		return nil, errShareRecipient
	}
	// A new publication also drops retired grants from the stored audience.
	// Their sharing events stay in History.
	if c.Action == "share" || len(a.Recipients) >= maxRoutineRecipients {
		a.Recipients, err = s.activeThreadRecipients(ctx, a)
		if err != nil {
			return nil, err
		}
	}
	i := slices.IndexFunc(a.Recipients, func(r threadRecipient) bool { return r.Member == member })
	if i < 0 && len(a.Recipients) >= maxRoutineRecipients {
		return nil, errShareSize
	}

	viewer := s.ownerContext(ctx, member, accountRoleUser, a.Account)
	if viewer.Err() != nil || !s.canReadThreadSource(viewer) || !shareScopesCurrent(ctx, viewer) {
		return nil, errShareRecipient
	}
	policy := workspaceScope(ctx).version
	var messages []sharedMessage
	var ed sharedEdition
	var release *threadRelease
	if c.Action == "analyze" || c.Action == "draft" || c.Mode == shareFull || c.Mode == shareSummary {
		plan, err := s.analyzeThread(ctx, viewer, id, a, member, c.Through)
		if err != nil {
			return nil, err
		}
		// Never send a newly restricted part of the thread to the model
		// under an earlier request. Bind the exact range and data policy.
		if plan.CanRelease {
			plan.Analysis = reviewKey(id, a.Created, a.Owner, a.Account, version, member, policy,
				strconv.FormatInt(plan.Through, 10), strconv.FormatInt(plan.Readable, 10), jsonText(plan.edition))
		}
		if c.Action != "analyze" && c.Analysis != "" && c.Analysis != plan.Analysis {
			return nil, errShareChanged
		}
		switch c.Action {
		case "analyze":
			return plan, nil
		case "draft":
			if !plan.CanRelease {
				return nil, errDisclosure
			}
			if c.Analysis == "" {
				return nil, errShareChanged
			}
			draft, err := s.draftShareSummary(ctx, viewer, id, plan, c)
			if err != nil {
				return nil, err
			}
			if !shareScopesCurrent(ctx, viewer) {
				return nil, errShareChanged
			}
			return map[string]any{"summary": draft, "member": member, "readable_through": plan.Readable}, nil
		}
		release, messages, err = plan.release(c, policy)
		if err != nil {
			return nil, err
		}
		ed = plan.edition
	} else {
		if (c.Mode != "" && c.Mode != "prefix") || c.Summary != "" || c.Approved {
			return nil, errShareConfirm
		}
		messages, ed, err = s.sharePreview(ctx, id, a, c.Through)
		if err != nil {
			return nil, err
		}
		gj := s.gj()
		if !gj.CanReadSharedAudit(ctx, ed.Requirements, true) {
			return nil, errShareAccess
		}
		if !gj.CanReadSharedAudit(viewer, ed.Requirements, false) {
			return nil, errShareRecipient
		}
	}
	if !labelMatches(ctx, ed.LabelKey) || !labelMatches(viewer, ed.LabelKey) {
		return nil, errSharePrivate
	}
	if !shareScopesCurrent(ctx, viewer) {
		return nil, errShareChanged
	}
	proof := reviewKey(id, a.Created, a.Owner, a.Account, version, member, policy, strconv.FormatInt(c.Through, 10), jsonText(ed), jsonText(release))
	if c.Action == "preview" {
		out := map[string]any{"messages": messages, "member": member, "preview": proof, "through": c.Through}
		if release != nil {
			out["mode"], out["readable_through"] = release.Mode, release.Readable
			if release.Mode == shareSummary {
				out["summary"] = release.Summary
			}
		}
		return out, nil
	}
	if c.Preview != proof {
		return nil, errShareChanged
	}
	if release != nil && !c.Approved {
		return nil, errShareConfirm
	}
	rec := threadRecipient{Member: member, Label: label, Through: c.Through, Grant: taskRandomHex(), Release: release}
	action := "share"
	if i >= 0 {
		action = "replace"
		rec.Grant = a.Recipients[i].Grant
		rec.Label = a.Recipients[i].Label
		a.Recipients[i] = rec
	} else {
		a.Recipients = append(a.Recipients, rec)
	}
	a.Editions[c.Through] = ed
	a.recordChange(rec, action, policy)
	if err = s.saveThreadShares(ctx, id, a, version); err != nil {
		return nil, err
	}
	link := "/user/agent?shared=" + url.QueryEscape(id) + "&grant=" + url.QueryEscape(rec.Grant)
	s.notify(ctx, notification{OwnerID: member, AccountID: a.Account, Kind: "thread_shared", Title: "A teammate shared a conversation", Body: "Open the read-only conversation to see the messages.", Link: link, RefKind: "thread_share", RefID: rec.Grant, DedupeKey: reviewKey(threadShareKind, rec.Grant, proof)})
	return map[string]any{"link": link, "through": c.Through}, nil
}
