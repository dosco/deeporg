package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

type documentCommand struct {
	Block       string                       `json:"block,omitempty"`
	Reserves    map[string]string            `json:"reserves,omitempty"`
	File        string                       `json:"file,omitempty"`
	Uploads     map[string]string            `json:"uploads,omitempty"`
	Person      string                       `json:"person,omitempty"`
	Replay      *documentReplayRequest       `json:"replay,omitempty"`
	Maintenance *gjagent.DocumentMaintenance `json:"maintenance,omitempty"`
	Label       string                       `json:"label,omitempty"`
	ApprovalID  string                       `json:"approval_id,omitempty"`

	BeforeRevision  int64                      `json:"before_revision,omitempty"`
	BeforeCapture   string                     `json:"before_capture,omitempty"`
	AfterCapture    string                     `json:"after_capture,omitempty"`
	RestoreRevision int64                      `json:"restore_revision,omitempty"`
	Rolling         string                     `json:"rolling,omitempty"`
	Compare         *gjagent.DocumentReportRef `json:"compare,omitempty"`
	traceCell       string                     // Internal selection read only.
	Session         string                     `json:"session,omitempty"`
	Cursor          *documentPosition          `json:"cursor,omitempty"`
	Sharing         *documentShareChange       `json:"sharing,omitempty"`
	Page            *documentPage              `json:"page,omitempty"`
	Submission      *documentSubmission        `json:"submission,omitempty"`
	Inputs          map[string]any             `json:"inputs,omitempty"`
	gjagent.DocumentRef
	Action      string                       `json:"action"`
	Patch       *gjagent.DocumentPatch       `json:"patch,omitempty"`
	Definitions []gjagent.DocumentDefinition `json:"definitions,omitempty"`
	Period      *gjagent.DocumentPeriod      `json:"period,omitempty"`
	Digest      string                       `json:"digest,omitempty"`
	Capture     string                       `json:"capture,omitempty"`
}

func (s *graphjinService) documentCommand(ctx context.Context, ns string, c documentCommand) (any, error) {
	if c.Block == "" && (c.Action == "visibility" || c.Action == "compare_plans") ||
		c.Block != "" && c.Action != "visibility" && c.Action != "compare_plans" && c.Action != "plan_metrics" ||
		c.Reserves != nil && c.Action != "compare_plans" ||
		(c.File != "") != (c.Action == "file") || (c.Person != "") != (c.Action == "person") || c.Uploads != nil && c.Action != "edit" && c.Action != "create" {
		return nil, errDocumentAccess
	}
	if (c.Action == "plan_metrics" || c.Action == "compare_plans") && (c.Patch != nil || c.Definitions != nil || c.Digest != "") {
		return nil, errDocumentAccess
	}
	if (c.Replay != nil) != (c.Action == "replay") || (c.Maintenance != nil) != (c.Action == "maintenance") || (c.ApprovalID != "") != (c.Action == "proposal") {
		return nil, errDocumentAccess
	}
	if c.Label != "" && (c.Action != "capture" || len(c.Label) > 160 || strings.TrimSpace(c.Label) == "") {
		return nil, errDocumentAccess
	}
	if c.Action == "timeline" {
		if c.AfterCapture != "" || c.BeforeRevision < 0 || c.BeforeRevision != 0 && c.BeforeCapture != "" {
			return nil, errDocumentAccess
		}
	} else if c.BeforeRevision != 0 || (c.BeforeCapture != "" || c.AfterCapture != "") && (c.Action != "history" || c.BeforeCapture != "" && c.AfterCapture != "") {
		return nil, errDocumentAccess
	}
	if (c.Rolling != "") != (c.Action == "rolling") || (c.RestoreRevision != 0) != (c.Action == "restore") || c.Compare != nil && c.Action != "compare" {
		return nil, errDocumentAccess
	}
	if (c.Cursor != nil) != (c.Action == "cursor") || c.Session != "" && c.Action != "cursor" && c.Action != "edit" {
		return nil, errDocumentAccess
	}
	var v documentView
	var err error
	switch c.Action {
	case "archived", "archive", "unarchive":
		return s.documentArchive(ctx, ns, c)
	case "access", "preview_share", "share", "revoke":
		return s.manageDocumentShares(ctx, ns, c)
	}
	if c.Sharing != nil {
		return nil, errDocumentAccess
	}
	// Only the calendar or a previously authorized capture may supply a
	// longer reporting window. Keep the interactive 31-day ceiling.
	if c.Period != nil && !c.Period.Valid() {
		return nil, errors.New("invalid date range")
	}
	if (c.Inputs != nil || c.Period != nil) && c.Action != "live" && c.Action != "change" && c.Action != "capture" && c.Action != "page" {
		return nil, errors.New("unexpected document inputs")
	}
	if (c.Action == "page") != (c.Page != nil) || (c.Action == "submit" || c.Action == "form_access") != (c.Submission != nil) {
		return nil, errors.New("invalid submission")
	}
	if c.Action == "submit" {
		return s.submitDocument(ctx, ns, c)
	}
	if c.ID != "" {
		v, err = s.loadDocument(ctx, ns, c.DocumentRef)
		if err != nil {
			return nil, err
		}
	} else if c.Action != "create" || c.Revision != 0 {
		return nil, errDocumentAccess
	}
	if v.Access.Role == docReport && c.Action != "history" && c.Action != "status" && ((c.Action != "frozen" && c.Action != "file" && c.Action != "visibility") || c.Capture != v.Access.capture) {
		return nil, errDocumentAccess
	}
	if c.Session != "" || c.Cursor != nil {
		if isAgentCaller(ctx) || c.Session == "" || !v.Access.editable() || !s.documentAllowed(ctx, systemActionUpdate) {
			return nil, errDocumentAccess
		}
		if c.Cursor != nil && !c.Cursor.valid(v.Document) {
			return nil, errors.New("invalid cursor")
		}
		if err = s.documentRooms.update(ctx, documentRoomKey{workAccountID(ctx), ns, c.ID}, c, v); err != nil {
			return nil, err
		}
	}
	switch c.Action {
	case "visibility":
		return s.documentVisibility(ctx, ns, v, c)
	case "plan_metrics":
		return s.documentPlanMetrics(ctx, ns, v, c)
	case "compare_plans":
		return s.compareDocumentPlans(ctx, ns, v, c)
	case "form_access":
		if isAgentCaller(ctx) || v.Head != c.Revision || c.Revision <= 0 || !v.Access.editable() {
			return nil, errDocumentAccess
		}
		return s.documentFormContract(ctx, ns, v, c.Submission)
	case "file":
		return s.readDocumentFile(ctx, v, c)
	case "person":
		if !v.Access.editable() || !s.documentAllowed(ctx, systemActionUpdate) || isAgentCaller(ctx) {
			return nil, errDocumentAccess
		}
		if !validAccountEmail(normalizeEmail(c.Person)) {
			return nil, errShareRecipient
		}
		member, _, err := s.documentRecipient(ctx, c.Person, "")
		if err != nil {
			return nil, err
		}
		return map[string]string{"member": member}, nil
	case "replay":
		return s.replayDocument(ctx, ns, v, c)
	case "maintenance":
		return s.setDocumentMaintenance(ctx, ns, v, c)
	case "proposal":
		return s.documentProposalPreview(ctx, ns, v, c)
	case "cursor", "status":
		return documentStatus{Head: v.Head, Access: v.Access}, nil
	case "page":
		return s.nextDocumentPage(ctx, ns, v, c)
	case "create", "edit":
		if isAgentCaller(ctx) {
			return nil, errDocumentAccess
		}
		action := systemActionUpdate
		if c.Action == "create" {
			if c.ID != "" {
				return nil, errDocumentConflict
			}
			v.Document.ID = taskRandomHex()
			action = systemActionInsert
		} else if !v.Access.editable() || c.Revision < 1 {
			return nil, errDocumentAccess
		}
		if !s.documentAllowed(ctx, action) || c.Patch == nil {
			return nil, errDocumentAccess
		}
		d, err := v.Document.Apply(*c.Patch, c.Definitions)
		if err != nil {
			return nil, err
		}
		if c.Action == "edit" {
			v.uploads = c.Uploads
			saved, err := s.saveDocumentEdit(ctx, ns, v, d)
			return saved.forReader(), err
		}
		if err = s.checkDocumentPlanChanges(ctx, ns, gjagent.WorkDocument{}, d); err != nil {
			return nil, err
		}
		v, err = s.previewDocument(ctx, ns, d, nil)
		v.uploads = c.Uploads
		v.Access = documentAccess{Role: docOwner, From: 1}
		if err != nil {
			return nil, err
		}
		return v, s.commitDocument(ctx, ns, v)
	case "timeline":
		return s.documentTimeline(ctx, ns, v, c.BeforeRevision, c.BeforeCapture, false)
	case "history":
		if v.Access.Role != docOwner {
			return map[string]any{"head": v.Head, "captures": []any{}}, nil
		}
		reports, older, newer, err := s.documentHistoryPage(ctx, c.ID, c.BeforeCapture, c.AfterCapture)
		if err != nil {
			return nil, err
		}
		var metrics []string
		for _, block := range v.Document.Blocks {
			if block.Kind == "metric" && datedSource(v.Document, block.Source) {
				metrics = append(metrics, block.ID)
			}
		}
		current := v.Document.Revision == v.Head
		if !current && c.Capture != "" {
			if head, e := s.loadDocument(ctx, ns, gjagent.DocumentRef{ID: c.ID}); e == nil && head.checkpoint != nil && head.checkpoint.Routine != "" {
				if row, e := s.internalWatchStoreRow(ctx, reportWatchID(v.Access.owner, c.Capture)); e == nil && row != nil {
					r := watchDocumentReport(row)
					current = r != nil && r.DocumentRef == v.Document.DocumentRef && r.Capture == c.Capture && r.lineage(v) == head.checkpoint.Routine
				}
			}
		}
		canSchedule := current && s.watchesEnabled() && s.threadsEnabled() &&
			s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert) && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) && s.documentAllowed(ctx, systemActionInsert)
		result := map[string]any{
			"head": v.Head, "captures": reports, "has_older": older, "has_newer": newer,
			"can_schedule": canSchedule && v.allowsRefresh(true), "can_review_edits": s.canReviewMaintenance(ctx),
		}
		if len(metrics) > 0 {
			result["dated_metrics"] = metrics
		}
		if v.maintenance != nil {
			result["maintenance"] = v.maintenance
		}
		if canSchedule && c.Capture != "" {
			state, err := s.reportSchedule(ctx, v.Document.DocumentRef, c.Capture)
			if err != nil {
				return nil, err
			}
			result["schedule"] = state
		}
		return result, nil
	case "restore":
		return s.restoreDocument(ctx, ns, v, c)
	case "revision":
		// Read historical structure without executing any definitions.
		if v.Access.Role != docOwner || c.Revision <= 0 {
			return nil, errDocumentAccess
		}
		v.Snapshot.Mode = "revision"
		return v, nil
	case "rolling":
		return s.captureRolling(ctx, ns, v, c)
	case "compare":
		return s.compareDocument(ctx, ns, v, c)
	case "frozen":
		if v.Access.Role != docOwner && v.Access.Role != docReport {
			return nil, errDocumentAccess
		}
		saved, err := s.openCapture(ctx, v, c.Capture)
		if err == nil {
			s.observeDocument(ctx, saved, true)
		}
		return saved, err
	case "live", "change", "capture":
		if c.Action == "capture" && isAgentCaller(ctx) {
			return nil, errDocumentAccess
		}
		if c.Action != "live" && c.Revision <= 0 {
			return nil, errDocumentConflict
		}
		if c.Action == "capture" && c.Capture != "" {
			if v.Access.Role != docOwner || c.Inputs != nil || c.Period != nil {
				return nil, errDocumentAccess
			}
			saved, err := s.openCapture(ctx, v, c.Capture)
			if err != nil {
				return nil, err
			}
			c.Period, c.Inputs = saved.Snapshot.Period, saved.Snapshot.Inputs
		}
		live, err := s.executeDocument(ctx, ns, v.Document, c, v.Access.Grant)
		if err != nil {
			return nil, err
		}
		live.Access = v.Access
		live.Head = v.Head
		live.Origin = v.Origin
		if c.Action == "capture" {
			if c.Label != "" {
				live.Snapshot.Checkpoint = &documentCheckpointInfo{Kind: "decision", Source: "owner", Label: strings.TrimSpace(c.Label)}
			}
			return s.captureDocument(ctx, live, c.Digest)
		}
		return live.forReader(), nil
	default:
		return nil, errors.New("invalid document action")
	}
}

func (s1 *HttpService) AgentDocuments(ah auth.HandlerFunc, ns *string) http.Handler {
	return apiV1Handler(s1, ns, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		fail := func(status int, msg string) { writeJSONStatus(w, status, map[string]any{"error": msg}) }
		if !s.documentAllowed(ctx, systemActionRead) {
			fail(403, errDocumentAccess.Error())
			return
		}
		namespace := ""
		if ns != nil {
			namespace = *ns
		}
		guard := new(documentReadGuard)
		ctx = context.WithValue(ctx, documentReadGuardKey{}, guard)
		var value any
		var err error
		switch r.Method {
		case http.MethodGet:
			value, err = s.listDocuments(ctx, namespace)
		case http.MethodPost:
			var cmd documentCommand
			contentType := strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])
			limit := int64(128 << 10)
			if contentType == documentUploadType && consoleSameOrigin(r) && !isAgentCaller(ctx) && s.documentAllowed(ctx, systemActionUpdate) {
				limit = 6 << 20
			} else if contentType != "application/json" {
				fail(400, "Invalid document request")
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
			dec.DisallowUnknownFields()
			if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || (contentType == documentUploadType) != (len(cmd.Uploads) > 0) {
				fail(400, "Invalid document request")
				return
			}
			if (cmd.Action == "visibility" || cmd.Action == "archive" || cmd.Action == "unarchive" || cmd.Action == "person" || cmd.Action == "replay" || cmd.Action == "cursor" || cmd.Action == "collaborate" || cmd.Action == "form_access" || cmd.Action == "submit" || cmd.Action == "rolling" || cmd.Action == "maintenance" || cmd.Action == "restore" || cmd.Action == "edit" || cmd.Sharing != nil) && !consoleSameOrigin(r) {
				fail(403, errDocumentAccess.Error())
				return
			}
			if (cmd.Action == "subscribe" || cmd.Action == "collaborate") && isSSERequest(r) {
				if cmd.Action == "collaborate" {
					err = s.collaborateDocument(ctx, namespace, w, cmd)
				} else {
					err = s.streamDocument(ctx, namespace, w, cmd)
				}
				if err == nil {
					return
				}
			} else {
				value, err = s.documentCommand(ctx, namespace, cmd)
			}
		default:
			fail(405, "Use GET or POST")
			return
		}
		switch {
		case errors.Is(err, errDocumentAccess):
			fail(404, errDocumentAccess.Error())
		case errors.Is(err, errDocumentConflict):
			fail(409, errDocumentConflict.Error())
		case errors.Is(err, errDocumentPrivate), errors.Is(err, errDocumentInUse), errors.Is(err, errDocumentFile), errors.Is(err, errReportInputs), errors.Is(err, errShareRecipient), errors.Is(err, errShareSize):
			fail(422, err.Error())
		case errors.Is(err, errDocumentRead):
			fail(422, errDocumentRead.Error())
		case errors.Is(err, errDocumentPlan):
			fail(422, errDocumentPlan.Error())
		case err != nil:
			fail(422, "Could not apply this document request")
		default:
			body, err := json.Marshal(value)
			if err != nil || !guard.current(ctx, s, namespace) || !core.SourceAccessStillCurrent(ctx) {
				fail(403, errDocumentAccess.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		}
	}), ah)
}
