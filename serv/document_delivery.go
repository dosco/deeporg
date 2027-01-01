package serv

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const notificationScheduledDocument = "scheduled_document_report"

// Both one-off shares and recurring deliveries bind a membership, never an email.
func (s *graphjinService) documentRecipient(ctx context.Context, input, owner string) (string, context.Context, error) {
	member, err := s.shareRecipientMembership(ctx, input, owner)
	if err != nil {
		return "", nil, err
	}
	return member, s.ownerContext(ctx, member, accountRoleUser, workAccountID(ctx)), nil
}

func (s *graphjinService) shareRecipientMembership(ctx context.Context, input, owner string) (string, error) {
	member := strings.TrimSpace(input)
	if _, ok := positiveWorkspaceID(member); !ok {
		email := normalizeEmail(member)
		if !validAccountEmail(email) || s.accounts == nil {
			return "", errShareRecipient
		}
		_, id, _, err := s.localRecipient(ctx, email)
		if err != nil {
			return "", errShareRecipient
		}
		member = id
	}
	if member == owner || member == "" || s.workspaceDirectory == nil {
		return "", errShareRecipient
	}
	if _, err := s.workspaceDirectory.grant(ctx, member, workAccountID(ctx)); err != nil {
		return "", errShareRecipient
	}
	return member, nil
}

func watchDocumentReport(row map[string]any) *scheduledDocumentReport {
	cfg, _, err := parseWatchDeliveryConfig(jsonMapString(row, "delivery_json"))
	if err != nil {
		return nil
	}
	return cfg.Agent.Report
}

// The watch and event catalog can be visible to an agent or an admin.
// Only the owner's document sheet needs the list of recipients.
func watchDeliveryProjection(row map[string]any) any {
	raw := jsonMapString(row, "delivery_json")
	if strings.Contains(raw, `"recipient_grants"`) {
		if r, err := parseScheduledDocumentReport(raw); err == nil {
			r.Grants = nil
			r.Recipients = nil
			return mustMarshalString(map[string]any{"kind": "document", "report": r})
		}
	}
	return row["delivery_json"]
}

// Grant tokens belong to the server. Keep an uninterrupted subscription on
// reschedule. Removing and later adding a recipient must not reopen old links.
func (s *graphjinService) bindReportRecipients(ctx context.Context, report *scheduledDocumentReport, existing map[string]any) error {
	report.Grants = nil
	if len(report.Recipients) == 0 {
		return nil
	}
	if len(report.Recipients) > maxRoutineRecipients {
		return errShareSize
	}
	if !s.notificationsEnabled() || isAgentCaller(ctx) {
		return errDocumentAccess
	}
	ns := s.reviewNamespace(ctx)
	v, err := s.loadDocument(ctx, ns, report.DocumentRef)
	if err != nil || v.Access.Role != docOwner {
		return errDocumentAccess
	}
	prior := watchDocumentReport(existing)
	report.Grants = make(map[string]string, len(report.Recipients))
	for i, input := range report.Recipients {
		id, viewer, err := s.documentRecipient(ctx, input, v.Access.owner)
		if err != nil || report.Grants[id] != "" || !s.documentShareAllowed(ctx, viewer, ns, v, true) ||
			!s.nativeSystemRootAccess(viewer, notificationsRootTable, systemActionRead) {
			return errors.New("choose distinct teammates in this account who can read the entire report")
		}
		grant := ""
		if prior != nil && prior.DocumentRef == report.DocumentRef && prior.Capture == report.Capture {
			grant = prior.Grants[id]
		}
		if grant == "" {
			grant = taskRandomHex()
		}
		report.Recipients[i], report.Grants[id] = id, grant
	}
	return nil
}

func (r documentReportRunner) captureIDs() (baseline, current string) {
	seed := documentHash("scheduled", r.event.ID, r.report)[:32]
	if r.report.Rolling != "" {
		return rollingCaptureIDs(seed)
	}
	return "", seed
}

func documentNoticeKey(event, grant string) string {
	return notificationScheduledDocument + ":" + event + ":" + grant
}

// Notices contain no report values, names, or authorization-bearing links.
// The event's grant must still be current both here and on every open.
func (r documentReportRunner) deliverCopies(ctx context.Context, v documentView) error {
	if len(r.report.Recipients) == 0 {
		return nil
	}
	s := r.s
	ns := s.reviewNamespace(ctx)
	skipped := false
	for _, id := range r.report.Recipients {
		grant := r.report.Grants[id]
		if _, ok := r.current(ctx); !ok {
			return errDocumentAccess
		}
		member, viewer, err := s.documentRecipient(ctx, id, r.event.OwnerID)
		if err != nil || grant == "" || member != id || !s.notificationsEnabled() || !s.documentShareAllowed(ctx, viewer, ns, v, true) ||
			!s.nativeSystemRootAccess(viewer, notificationsRootTable, systemActionRead) {
			skipped = true
			continue
		}
		key := documentNoticeKey(r.event.ID, grant)
		if err := s.storeNotification(ctx, notification{
			OwnerID: id, AccountID: r.event.AccountID, Kind: notificationScheduledDocument, RefKind: "watch_event", RefID: r.event.ID, DedupeKey: key,
			Title: "A scheduled report is ready", Link: "/user/inbox?report=" + notificationID(id, r.event.AccountID, key),
		}, time.Now()); err != nil {
			return err
		}
	}
	if skipped {
		s.notifyTeamReportIssue(ctx, r.event.OwnerID, r.event.AccountID, r.def.ID, r.event.ID, "Some teammates no longer have access. Check the recipients on the saved report.")
	}
	return nil
}

// A schedule grants access to a specific frozen result only. Never replace a
// teammate's separate document grant or expose the owner's investigation.
func (s *graphjinService) openScheduledDocument(ctx context.Context, notice map[string]any) (documentView, error) {
	var empty documentView
	member, ok := artifactUserID(ctx)
	account := workAccountID(ctx)
	if !ok || isAgentCaller(ctx) || !s.watchesEnabled() || !s.notificationsEnabled() || !s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead) ||
		!matchesThreadOwner(notice, member, account) || stringMapValue(notice, "kind") != notificationScheduledDocument {
		return empty, errDocumentAccess
	}
	row, err := s.internalWatchEventStoreRow(ctx, stringMapValue(notice, "ref_id"))
	if err != nil || row == nil || stringMapValue(row, "account_id") != account {
		return empty, errDocumentAccess
	}
	event := watchDeliveryEventFromRow(row)
	sent := watchDocumentReport(row)
	watch, err := s.internalWatchStoreRow(ctx, event.WatchID)
	if err != nil || !matchesThreadOwner(watch, event.OwnerID, account) || sent == nil {
		return empty, errDocumentAccess
	}
	current := watchDocumentReport(watch)
	grant := sent.Grants[member]
	if grant == "" || current == nil || current.Grants[member] != grant || current.DocumentRef != sent.DocumentRef || current.Capture != sent.Capture ||
		stringMapValue(notice, "dedupe_key") != documentNoticeKey(event.ID, grant) {
		return empty, errDocumentAccess
	}
	owner := s.ownerContext(ctx, event.OwnerID, accountRoleUser, account)
	ns := s.reviewNamespace(owner)
	v, err := s.loadDocument(owner, ns, sent.DocumentRef)
	if err != nil || v.Access.Role != docOwner || !s.documentShareAllowed(owner, ctx, ns, v, false) {
		return empty, errDocumentAccess
	}
	r := documentReportRunner{event: event, report: *sent}
	v.Access = documentAccess{Role: docReport, From: sent.Revision}
	v.Head = sent.Revision
	v.Origin = nil
	_, currentID := r.captureIDs()
	frozen, err := s.openCapture(ctx, v, currentID)
	if err != nil || !shareScopesCurrent(owner, ctx) || !core.SourceAccessStillCurrent(ctx) {
		return empty, errDocumentAccess
	}
	latest, err := s.internalWatchStoreRow(ctx, event.WatchID)
	if err != nil || !matchesThreadOwner(latest, event.OwnerID, account) || jsonMapString(watch, "delivery_json") != jsonMapString(latest, "delivery_json") {
		return empty, errDocumentAccess
	}
	s.observeDocument(ctx, frozen, true)
	return frozen, nil
}
