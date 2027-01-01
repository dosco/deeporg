package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	routeRoutineTeamDelivery    = "/api/v1/routines/delivery"
	routineAudienceKind         = "routine_audience"
	notificationTeamReport      = "team_routine_report"
	notificationTeamReportIssue = "team_routine_report_issue"
	maxRoutineRecipients        = 12
)

const reportConversationGuidance = "Answer questions about a scheduled reading from its recorded value and date. " +
	"For current facts, query the database as the viewer and distinguish those results from the recorded reading. " +
	"When explaining a past change, name the cause only if historical evidence supports it."

type routineRecipient struct {
	ID         string
	Email      string
	Created    int64
	InstanceID string
	Grant      string
}

type routineAudience struct {
	Recipients []routineRecipient
}

type routineAudienceRequest struct {
	Version    string   `json:"version"`
	Recipients []string `json:"recipients"`
}

func (s *graphjinService) canUseTeamReports(ctx context.Context) bool {
	return s.storeBacked() && s.watchesEnabled() && s.notificationsEnabled() && isLocalAccountContext(ctx) &&
		!isAgentCaller(ctx) &&
		s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead)
}

func (s1 *HttpService) routineTeamDelivery(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Cache-Control", "private, no-store")
		ctx := s.applyIdentityContext(r.Context())
		if !auth.IsAuth(ctx) || !consoleSameOrigin(r) || !s.canUseTeamReports(ctx) {
			writeJSONStatus(w, http.StatusNotFound, map[string]string{"error": "Routine delivery is unavailable."})
			return
		}
		id := r.URL.Query().Get("watch")
		if len(id) > 128 {
			writeJSONStatus(w, http.StatusNotFound, map[string]string{"error": "Routine delivery is unavailable."})
			return
		}
		routine, err := s.reviewedRoutine(ctx, id)
		owner, _ := localWorkOwner(ctx)
		if err != nil || routine.Owner != owner || !routine.owned(ctx) ||
			!s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
			writeJSONStatus(w, http.StatusNotFound, map[string]string{"error": "Routine delivery is unavailable."})
			return
		}
		result, status := s.routineAudienceHTTP(ctx, w, r, routine)
		writeJSONStatus(w, status, result)
	}), ah)
}

func (s *graphjinService) routineAudienceHTTP(ctx context.Context, w http.ResponseWriter, r *http.Request, routine *humanReview) (any, int) {
	fail := func(status int, message string) (any, int) {
		return map[string]string{"error": message}, status
	}
	switch r.Method {
	case http.MethodGet:
		audience, row, err := s.loadRoutineAudience(ctx, routine.ID)
		if err != nil {
			return fail(http.StatusInternalServerError, "Couldn’t load the recipient list.")
		}
		return routineAudienceView(audience, row), http.StatusOK
	case http.MethodPut:
		if !s.nativeReviewAccess(ctx, watchesRootTable, systemActionUpdate) {
			return fail(http.StatusForbidden, "You don’t have access to change routine delivery.")
		}
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024))
		dec.DisallowUnknownFields()
		var req routineAudienceRequest
		if mt != "application/json" || dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF || req.Version == "" || req.Recipients == nil {
			return fail(http.StatusBadRequest, "Expected a recipient list and its version.")
		}
		view, err := s.setRoutineAudience(ctx, routine, req)
		switch {
		case errors.Is(err, errReviewStale):
			return fail(http.StatusConflict, "The recipient list changed. Reload it before saving.")
		case err != nil:
			return fail(http.StatusUnprocessableEntity, err.Error())
		default:
			return view, http.StatusOK
		}
	default:
		w.Header().Set("Allow", "GET, PUT")
		return fail(http.StatusMethodNotAllowed, "Use GET or PUT for routine delivery.")
	}
}

// A delivery list is bound to a completed review and exact watch instance.
// Deleting and recreating a watch does not carry the list or its grants over.
func (s *graphjinService) reviewedRoutine(ctx context.Context, id string) (*humanReview, error) {
	if s.accounts == nil || !s.storeBacked() || id == "" {
		return nil, errReviewAccess
	}
	watch, err := s.internalWatchStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	evidence := mapFromAny(parseJSONValue(jsonMapString(watch, "evidence_json")))
	reviewID := stringMapValue(evidence, firstRoutineEvidence)
	if reviewID == "" {
		return nil, errReviewAccess
	}
	q, err := s.loadReview(ctx, reviewID)
	if err != nil {
		return nil, err
	}
	if q == nil || q.RoutineSetup == nil || q.RoutineSetup.LocalOwnerCreated == 0 || q.Status != reviewDone ||
		q.Namespace != "" || q.Answer != firstRoutineApprove || q.RoutineSetup.WatchID != id ||
		!matchesFirstRoutineWatch(watch, *q) || q.RoutineSetup.Plan.Query != stringMapValue(watch, "query") {
		return nil, errReviewAccess
	}
	owner, _, err := s.localWorkLogin(ctx, q.Owner, q.Account)
	if err != nil {
		return nil, err
	}
	if !owner.matchesInstance(q.RoutineSetup.LocalOwnerCreated, q.RoutineSetup.LocalOwnerInstance) {
		return nil, errReviewAccess
	}
	return q, nil
}

func (s *graphjinService) loadRoutineAudience(ctx context.Context, reviewID string) (routineAudience, *authStoreRow, error) {
	row, err := s.accounts.store.get(ctx, routineAudienceKind, reviewID)
	var audience routineAudience
	if err == nil && row != nil {
		err = json.Unmarshal(row.data, &audience)
	}
	return audience, row, err
}

func routineAudienceVersion(row *authStoreRow) string {
	if row == nil {
		return "new"
	}
	return strconv.FormatInt(row.version, 10)
}

func routineAudienceView(audience routineAudience, row *authStoreRow) map[string]any {
	emails := make([]string, 0, len(audience.Recipients))
	for _, person := range audience.Recipients {
		emails = append(emails, person.Email)
	}
	return map[string]any{"version": routineAudienceVersion(row), "recipients": emails}
}

func (s *graphjinService) setRoutineAudience(ctx context.Context, routine *humanReview, req routineAudienceRequest) (map[string]any, error) {
	if len(req.Recipients) > maxRoutineRecipients {
		return nil, errors.New("Choose at most 12 teammates.")
	}
	previous, row, err := s.loadRoutineAudience(ctx, routine.ID)
	if err != nil {
		return nil, errors.New("Couldn’t load the recipient list.")
	}
	if req.Version != routineAudienceVersion(row) {
		return nil, errReviewStale
	}
	var next routineAudience
	seen := make(map[string]bool)
	var ownerScope string
	setup := routine.RoutineSetup
	for _, input := range req.Recipients {
		email := normalizeEmail(input)
		if !validAccountEmail(email) {
			return nil, errors.New("Enter the account email for each teammate.")
		}
		if seen[email] {
			return nil, errors.New("Choose each teammate once. Your own reports already appear in Inbox.")
		}
		seen[email] = true
		if i := slices.IndexFunc(previous.Recipients, func(p routineRecipient) bool { return p.Email == email }); i >= 0 {
			// Keep the original grant. A recreated account needs an explicit
			// removal and a new grant and cannot read old notifications.
			next.Recipients = append(next.Recipients, previous.Recipients[i])
			continue
		}
		person, id, role, err := s.localRecipient(ctx, email)
		if id != "" && id == routine.Owner {
			return nil, errors.New("Your own reports already appear in Inbox.")
		}
		if err != nil || person == nil || person.Disabled {
			return nil, errors.New("Each recipient needs an active membership in this account.")
		}
		rt := s.runtime()
		if ownerScope == "" {
			ownerCtx, err := s.firstRoutineRunContext(ctx, routine.Owner, "", routine.Account, setup.LocalOwnerCreated, setup.LocalOwnerInstance)
			if err == nil {
				ownerScope = s.currentReportScope(ownerCtx, rt, setup.Plan.Query)
			}
		}
		if !s.recipientCanReadReport(ctx, rt, id, role, routine.Account, setup.Plan.Query, ownerScope) {
			return nil, errors.New("Each new recipient needs access to the same calculation. Check their data access and try again.")
		}
		next.Recipients = append(next.Recipients, routineRecipient{
			ID: id, Email: email, Created: person.CreatedAt, InstanceID: person.InstanceID, Grant: taskRandomHex(),
		})
	}
	st := s.accounts.store
	var ok bool
	if row == nil {
		ok, err = st.insertIfAbsent(ctx, routineAudienceKind, routine.ID, next, time.Time{})
	} else {
		ok, err = st.updateIfVersion(ctx, routineAudienceKind, routine.ID, next, row.version, time.Time{})
	}
	if err != nil {
		return nil, errors.New("Couldn’t save the recipient list.")
	}
	if !ok {
		return nil, errReviewStale
	}
	view := routineAudienceView(next, nil)
	view["version"] = "0"
	if row != nil {
		view["version"] = strconv.FormatInt(row.version+1, 10)
	}
	return view, nil
}

type routineReportAccess struct {
	ReviewID string   `json:"review"`
	Scope    string   `json:"scope"`
	Grants   []string `json:"grants"`
}

// Compare static database plans. A plan with request parameters, a dynamic
// role lookup, or a database session user cannot prove an identical scope
// for two people. The stored config version also fences previous readings
// from source or access changes, including changes awaiting a restart.
func (s *graphjinService) reportReadPlan(ctx context.Context, rt *runtimeSnapshot, query string) (*core.QueryExplanation, string) {
	if rt.gj == nil || rt.conf == nil || rt.conf.storePath == "" || rt.conf.Core.SetUserID ||
		strings.TrimSpace(rt.conf.Core.EffectiveIdentityConfig().Query) != "" || s.accounts == nil {
		return nil, ""
	}
	version, err := storedConfigVersion(ctx, s.accounts.store)
	if err != nil || version == storedConfigNoVersion || version != rt.conf.storeVersion {
		return nil, ""
	}
	exp, err := rt.gj.ExplainQuery(query, nil, rt.gj.RequestRole(ctx))
	if err != nil || exp == nil || exp.MultiDatabase || len(exp.Errors) != 0 ||
		len(exp.Params) != 0 || len(exp.Tables) != 1 || exp.CompiledQuery == "" {
		return nil, ""
	}
	return exp, labelStorageKey(ctx, reviewKey("routine_report", version, exp.Database, mustMarshalString(exp.Tables), exp.CompiledQuery))
}

func (s *graphjinService) currentReportScope(ctx context.Context, rt *runtimeSnapshot, query string) string {
	_, scope := s.reportReadPlan(ctx, rt, query)
	return scope
}

func (s *graphjinService) recipientCanReadReport(ctx context.Context, rt *runtimeSnapshot, owner, role, account, query, scope string) bool {
	if scope == "" || role == "" {
		return false
	}
	reader := s.ownerContext(ctx, owner, role, account)
	return reader.Err() == nil && s.nativeSystemRootAccess(reader, notificationsRootTable, systemActionRead) &&
		s.currentReportScope(reader, rt, query) == scope
}

func (s *graphjinService) routineReportTickAccess(ctx context.Context, def watchRuntimeDefinition, evidence map[string]any) *routineReportAccess {
	id := stringMapValue(evidence, firstRoutineEvidence)
	if id == "" || !s.storeBacked() || int64MapValue(evidence, "routine_setup_local_owner") == 0 {
		return nil
	}
	audience, _, err := s.loadRoutineAudience(ctx, id)
	if err != nil || len(audience.Recipients) == 0 {
		return nil
	}
	access := &routineReportAccess{ReviewID: id}
	for _, p := range audience.Recipients {
		access.Grants = append(access.Grants, p.Grant)
	}
	return access
}

func reportEventAccess(row map[string]any) routineReportAccess {
	evidence := mapFromAny(parseJSONValue(jsonMapString(row, "evidence_json")))
	report := mapFromAny(evidence["team_report"])
	return routineReportAccess{
		ReviewID: stringMapValue(report, "review"),
		Scope:    stringMapValue(report, "scope"),
		Grants:   stringSliceFrom(report["grants"]),
	}
}

func teamReportNoticeKey(eventID, grant string) string {
	return "team_routine_report:" + eventID + ":" + grant
}

func (s *graphjinService) deliverTeamRoutineReport(ctx context.Context, row map[string]any) error {
	access := reportEventAccess(row)
	if access.ReviewID == "" || len(access.Grants) == 0 || !s.storeBacked() {
		return nil
	}
	event := watchDeliveryEventFromRow(row)
	routine, err := s.reviewedRoutine(ctx, event.WatchID)
	if errors.Is(err, errReviewAccess) {
		return nil
	}
	if err != nil {
		return err
	}
	if access.ReviewID != routine.ID || !matchesThreadOwner(row, routine.Owner, routine.Account) {
		return nil
	}
	audience, _, err := s.loadRoutineAudience(ctx, access.ReviewID)
	if err != nil {
		return err
	}
	rt := s.runtime()
	query := routine.RoutineSetup.Plan.Query
	_, hasValue := mapFromAny(parseJSONValue(event.DataJSON))["value"]
	if !hasValue {
		s.notifyTeamReportIssue(ctx, event.OwnerID, event.AccountID, event.WatchID, event.ID, "The scheduled reading could not be shared. Check the routine in Watches.")
		return nil
	}
	skipped := false
	for _, member := range audience.Recipients {
		if !slices.Contains(access.Grants, member.Grant) {
			continue
		}
		person, role, err := s.localWorkLogin(ctx, member.ID, routine.Account)
		if err != nil {
			return err
		}
		if !person.matchesInstance(member.Created, member.InstanceID) || !s.recipientCanReadReport(ctx, rt, member.ID, role, routine.Account, query, access.Scope) {
			skipped = true
			continue
		}
		key := teamReportNoticeKey(event.ID, member.Grant)
		if err := s.storeNotification(ctx, notification{
			OwnerID: member.ID, AccountID: routine.Account, Kind: notificationTeamReport, RefKind: "watch_event", RefID: event.ID, DedupeKey: key,
			Title: "A team routine report is ready",
			Link:  "/user/inbox?report=" + notificationID(member.ID, routine.Account, key),
		}, time.Now()); err != nil {
			return err
		}
	}
	if skipped {
		s.notifyTeamReportIssue(ctx, event.OwnerID, event.AccountID, event.WatchID, event.ID, "One or more recipients no longer have access to the report’s calculation. Check the recipient list.")
	}
	return nil
}

func (s *graphjinService) notifyTeamReportIssue(ctx context.Context, owner, account, watchID, eventID, body string) {
	s.notify(ctx, notification{
		OwnerID: owner, AccountID: account, Kind: notificationTeamReportIssue, Severity: notificationSeverityWarning,
		Title: "Routine delivery needs attention", Body: body, RefKind: "watch", RefID: watchID,
		Link: "/user/watches?watch_id=" + watchID, DedupeKey: "team_routine_issue:" + eventID,
	})
}

func (s *graphjinService) openTeamRoutineReport(ctx context.Context, notice map[string]any) (map[string]any, error) {
	if !s.canUseTeamReports(ctx) {
		return nil, errReviewAccess
	}
	viewer, _ := localWorkOwner(ctx)
	if !matchesThreadOwner(notice, viewer, workAccountID(ctx)) {
		return nil, errReviewAccess
	}
	eventID := stringMapValue(notice, "ref_id")
	row, err := s.internalWatchEventStoreRow(ctx, eventID)
	if err != nil {
		return nil, err
	}
	routine, err := s.reviewedRoutine(ctx, stringMapValue(row, "watch_id"))
	if err != nil {
		return nil, err
	}
	access := reportEventAccess(row)
	if routine.Account != workAccountID(ctx) || access.ReviewID != routine.ID || !matchesThreadOwner(row, routine.Owner, routine.Account) {
		return nil, errReviewAccess
	}
	audience, _, err := s.loadRoutineAudience(ctx, access.ReviewID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(audience.Recipients, func(p routineRecipient) bool { return p.ID == viewer })
	if i < 0 {
		return nil, errReviewAccess
	}
	member := audience.Recipients[i]
	ids := notificationDedupeIDs(viewer, routine.Account, teamReportNoticeKey(eventID, member.Grant))
	if localAccountInstance(ctx) != member.InstanceID || !slices.Contains(ids, stringMapValue(notice, "id")) || !slices.Contains(access.Grants, member.Grant) {
		return nil, errReviewAccess
	}
	person, role, err := s.localWorkLogin(ctx, viewer, routine.Account)
	rt := s.runtime()
	plan := routine.RoutineSetup.Plan
	if err != nil || !person.matchesInstance(member.Created, member.InstanceID) ||
		role != runtimeRoleClass(ctx) || !s.recipientCanReadReport(ctx, rt, viewer, role, routine.Account, plan.Query, access.Scope) {
		return nil, errReviewAccess
	}
	// The live read also checks the connected database's current permissions.
	reader, err := s.firstRoutineRunContext(ctx, viewer, "", routine.Account, member.Created, member.InstanceID)
	if err != nil {
		return nil, errReviewAccess
	}
	probe, cancel := context.WithTimeout(reader, watchValidationProbeTimeout)
	defer cancel()
	probe, err = s.watchOperatingContext(probe, true)
	if err != nil {
		return nil, errReviewAccess
	}
	_, res, err := readWatchMetricQuery(probe, rt.gj, plan.Query, "", time.Now(), time.UTC, true)
	explain, scope := s.reportReadPlan(reader, rt, plan.Query)
	if err != nil || scope != access.Scope || explain == nil || res.SQL() != explain.CompiledQuery || res.Role() != explain.Role {
		return nil, errReviewAccess
	}
	payload := mapFromAny(parseJSONValue(jsonMapString(row, "data_json")))
	value, ok := payload["value"]
	if !ok {
		return nil, errReviewAccess
	}
	result := map[string]any{
		"plan": plan, "value": value, "scheduled_for": payload["scheduled_for"], "observed_at": payload["fired_at"],
	}
	if previous := s.previousTeamRoutineReport(ctx, viewer, member.Grant, routine, row, access); previous != nil {
		result["previous"] = previous
	}
	// A revoke that landed during the database read wins.
	current, _, err := s.loadRoutineAudience(ctx, access.ReviewID)
	if err != nil || !slices.Contains(current.Recipients, member) || s.runtime() != rt {
		return nil, errReviewAccess
	}
	currentPerson, currentRole, err := s.localWorkLogin(ctx, viewer, routine.Account)
	if err != nil || !currentPerson.matchesInstance(member.Created, member.InstanceID) || currentRole != role {
		return nil, errReviewAccess
	}
	if version, err := storedConfigVersion(ctx, s.accounts.store); err != nil || version != rt.conf.storeVersion {
		return nil, errReviewAccess
	}
	s.recordWorkspaceUsage(ctx, "shared", "", core.SourceUse{Source: "Team reports", Cached: true})
	return result, nil
}

func (s *graphjinService) previousTeamRoutineReport(ctx context.Context, viewer, grant string, routine *humanReview, row map[string]any, current routineReportAccess) map[string]any {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("watch_events", "id owner_id account_id data_json evidence_json").
		Where(gql.Eq("watch_id", routine.RoutineSetup.WatchID), gql.Lt("created_at", stringMapValue(row, "created_at"))).
		OrderBy(gql.Desc("created_at")).
		Limit(1))
	if err != nil || len(rows) != 1 || !matchesThreadOwner(rows[0], routine.Owner, routine.Account) {
		return nil
	}
	access := reportEventAccess(rows[0])
	if access.ReviewID != current.ReviewID || access.Scope != current.Scope || !slices.Contains(access.Grants, grant) {
		return nil
	}
	ids := notificationDedupeIDs(viewer, routine.Account, teamReportNoticeKey(stringMapValue(rows[0], "id"), grant))
	notice, err := s.notificationForOwnerByIDs(ctx, ids, viewer, routine.Account)
	if err != nil || stringMapValue(notice, "kind") != notificationTeamReport {
		return nil
	}
	payload := mapFromAny(parseJSONValue(jsonMapString(rows[0], "data_json")))
	value, ok := payload["value"]
	if !ok {
		return nil
	}
	return map[string]any{"value": value, "scheduled_for": payload["scheduled_for"]}
}
