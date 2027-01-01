package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A model can finish without a successful lookup. Do not present a guess as
// an access answer. A clarification can still ask for missing information.
type permissionPanelTools struct {
	permissionsAgent
	verified atomic.Bool
	mu       sync.Mutex
	checks   []gjagent.PermissionCheck
	usage    []string
}

func (p *permissionPanelTools) PermissionTool(ctx context.Context, tool string, raw json.RawMessage) (any, *gjagent.PermissionReview, error) {
	in, err := decodePermissionIntent(raw)
	if err != nil {
		return nil, nil, err
	}
	if tool == "prepare_access" {
		if permissionIntentFields[in.Kind].tool != tool {
			return nil, nil, errPermissionInput
		}
		value, review, e := p.prepare(ctx, in)
		if e == nil {
			p.verified.Store(true)
		}
		return value, review, e
	}
	// A bounded report request already describes a concrete job. If the
	// model omitted its summary, use that job without forwarding the raw
	// private prompt (which could include unrelated sensitive details).
	if tool == "plan_permissions" && in.Kind == "temporary" && in.Purpose == "" && in.Report != "" && in.Limit > 0 {
		in.Purpose = "View the requested report."
		if !documentRequestID.MatchString(in.Report) && len(in.Report) < 200 {
			in.Purpose = "View “" + strings.TrimSpace(in.Report) + "”."
		}
	}
	if tool == "simulate_permissions" && in.Kind == "revoke" && !documentRequestID.MatchString(in.Grant) {
		caller, e := p.s.currentPermissionMember(ctx)
		if e != nil || strings.TrimSpace(in.Grant) == "" {
			return nil, nil, errPanelGrant
		}
		config, e := p.s.workspaceAccessConfigRevision(ctx)
		if e != nil {
			return nil, nil, errWorkspacePolicyConflict
		}
		g, e := p.s.panelGrant(ctx, permissionMemberActor(caller.member), in.Grant, "record", 0, config)
		if e != nil {
			return nil, nil, e
		}
		in.Grant = g.ID
		if in.Purpose == "" {
			in.Purpose = "Stop future uses of “" + g.Name + "”."
		}
	}
	value, review, err := p.permissionsAgent.runPermissionIntent(ctx, tool, &in)
	// A later delegation replaces a record card. Preserve the independently
	// verified read scope, without the record values or any authority to use it.
	if err == nil && in.Kind == "record" && in.To == "" && review != nil {
		p.mu.Lock()
		p.checks = append(p.checks, gjagent.PermissionCheck{Kind: in.Kind, Source: in.Source, Table: in.Table, Record: in.Record, Fields: in.Fields})
		p.mu.Unlock()
	}
	if err == nil && in.Kind == "temporary" && in.Person != "" && review != nil && review.Review != "" {
		// A successful named report plan already verified the publication.
		// Do not require an additional listing of unrelated definitions.
		p.mu.Lock()
		p.checks = append(p.checks, gjagent.PermissionCheck{Kind: "report", Person: in.Person})
		p.mu.Unlock()
	}
	if err == nil && tool == "inspect_permissions" {
		switch in.Kind {
		case "bot_memory":
			checks, _ := value.([]gjagent.PermissionCheck)
			p.mu.Lock()
			p.checks = append(p.checks, checks...)
			p.mu.Unlock()
		case "bot", "row", "review", "member", "reports", "schema", "mine":
			check := gjagent.PermissionCheck{Kind: in.Kind, Person: in.Person, Source: in.Source, Table: in.Table, Record: in.Record, Action: in.Action}
			facts, _ := value.(map[string]any)
			if in.Kind == "bot" {
				check.Person, _ = facts["bot"].(string)
				check.Memory, _ = facts["memory"].(string)
			}
			p.mu.Lock()
			p.checks = append(p.checks, check)
			if in.Kind == "review" && facts != nil {
				p.usage = append(p.usage, usagePanelSummary(facts))
			}
			p.mu.Unlock()
		}
	}
	if err == nil {
		p.verified.Store(true)
	}
	return value, review, err
}

// This is a refusal guard only. Explicit administrator invitations require
// the account invitation form, even if a model substitutes a member draft.
// An administrator describing their own role can still invite members.
var adminInvitation = regexp.MustCompile(`(?i)\b(?:invit(?:e|ing|ation)\b[^\n]*\b(?:as|role)\s+(?:an?\s+)?(?:account\s+)?admin(?:istrator)?|admin(?:istrator)?\s+invit(?:e|ation))\b`)

// This is a one-shot console question. Do not accept a client-supplied history,
// forward to a worker, or write the question and its private answer to events.
func (s *graphjinService) permissionPanel(w http.ResponseWriter, r *http.Request, instruction string) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx := r.Context()
	m, _ := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	account, _ := ctx.Value(workspaceRequestedKey{}).(int64)
	cfg := agentConfigFromService(s.conf())
	if !consoleSameOrigin(r) || isAgentCaller(ctx) || account == 0 || account != m.ID || cfg.ReadOnly || cfg.HeldWritesOnly {
		writeAgentError(w, http.StatusNotFound, "Access planning is unavailable here.")
		return
	}
	instruction = strings.TrimSpace(instruction)
	if len(instruction) == 0 || len(instruction) > 4096 {
		writeAgentError(w, http.StatusBadRequest, "Describe one access need in a short message.")
		return
	}
	binding := s.permissionChatBinding(ctx)
	if binding == "" {
		writeAgentError(w, http.StatusForbidden, "Check your current account and membership.")
		return
	}
	if adminInvitation.MatchString(instruction) {
		writeJSONStatus(w, http.StatusOK, gjagent.Response{Status: gjagent.StatusBlocked, PermissionContext: true,
			Answer: "This panel can invite members only. An authorized admin can choose the administrator role in the account invitation form."})
		return
	}
	tools := &permissionPanelTools{permissionsAgent: permissionsAgent{s: s, instruction: instruction}}
	opts, err := s.agentModelOptions(cfg)
	var resp gjagent.Response
	var handled bool
	if err == nil && cfg.Selection.Permissions {
		resp, handled = tools.tryLookup(withAgentCaller(ctx), cfg, opts)
		if ctx.Err() != nil {
			return
		}
		if !handled && binding != s.permissionChatBinding(ctx) {
			writeAgentError(w, http.StatusConflict, "Access changed. Review the request again.")
			return
		}
	}
	if err == nil && !handled {
		var lead *gjagent.Lead
		lead, err = gjagent.NewPermissionsLead(cfg, tools, opts...)
		if err == nil {
			run := s.withBudgets(lead)
			resp, err = run.Run(withAgentCaller(ctx), gjagent.Request{Instruction: instruction})
			// One repair for an ungrounded answer. No approval, delivery or
			// human action can run here. Preserve explicit clarifications.
			if err == nil && len(resp.Errors) == 0 && resp.Status == gjagent.StatusAnswered && !tools.verified.Load() && binding == s.permissionChatBinding(ctx) {
				resp, err = run.Run(withAgentCaller(ctx), gjagent.Request{Instruction: instruction + "\nThe previous attempt had no successful lookup. Call the appropriate permissions tool with exactly its documented fields. Do not add constraints or omit any requested limits. If the request is ambiguous ask for clarification."})
			}
		}
	}
	if err != nil {
		_, public := agentPublicFailure(cfg, err)
		writeAgentError(w, agentHTTPStatus(err), public.Error())
		return
	}
	if binding != s.permissionChatBinding(ctx) {
		writeAgentError(w, http.StatusConflict, "Access changed. Review the request again.")
		return
	}
	writeJSONStatus(w, http.StatusOK, sanitizeAgentResponse(cfg, tools.panelResponse(resp)))
}

func (tools *permissionPanelTools) panelResponse(resp gjagent.Response) gjagent.Response {
	// A model can fail after a successful tool call. Keep diagnostics for
	// the client, but give it no partial answer, evidence or usable proof.
	if resp.Status == gjagent.StatusError || len(resp.Errors) != 0 {
		return gjagent.Response{Status: gjagent.StatusError, PermissionContext: true,
			Answer: "The agent couldn’t verify this request. Nothing changed.", Errors: resp.Errors}
	}
	if resp.Status == gjagent.StatusAnswered && !tools.verified.Load() {
		resp.Status = gjagent.StatusNeedsClarification
		resp.Answer = "I couldn’t verify access. Include the exact report, record or account email in your request."
	}
	if resp.Status != gjagent.StatusAnswered {
		// An incomplete request must never carry a confirmable earlier draft.
		resp.PermissionReviews = nil
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	// A model-generated sentence must never act as a receipt. The Inbox,
	// invitations and grants are confirmed exclusively by their own handlers.
	for _, card := range resp.PermissionReviews {
		if card.PanelAction != "" {
			resp.Answer = "Review the details in the private panel. Nothing has been sent or changed."
			break
		}
	}
	if resp.Status == gjagent.StatusAnswered && len(resp.PermissionReviews) == 0 && len(tools.usage) > 0 && len(tools.usage) == len(tools.checks) {
		resp.Answer = strings.Join(tools.usage, "\n")
	}
	return gjagent.Response{
		Status: resp.Status, Answer: resp.Answer, PermissionContext: resp.PermissionContext,
		PermissionReviews: resp.PermissionReviews, PermissionChecks: tools.checks, Errors: resp.Errors,
	}
}

var (
	errPermissionContact = errors.New("ask for the person's full account email or membership ID to identify one recipient")
	errPermissionReport  = errors.New("ask for the exact published report name or report ID to identify one active report")
)

// Resolve only within the admin's current account. A partial roster can never
// establish uniqueness. The returned address is checked again by the existing
// recipient resolver and the selected membership is bound into the preview.
func (s *graphjinService) permissionContact(ctx context.Context, caller workspaceGrant, input string) (string, error) {
	name := strings.TrimSpace(input)
	if caller.member.Role != "admin" || name == "" || strings.Contains(name, "@") {
		return input, nil
	}
	if _, ok := positiveWorkspaceID(name); ok {
		return input, nil
	}
	contacts, err := s.permissionContacts(ctx, caller)
	email := contacts.resolve(name)
	if err != nil || email == "" {
		return "", errPermissionContact
	}
	return email, nil
}

type permissionContacts []string

// Match the whole username using the same case folding for both matching
// and ambiguity. A partial directory can never establish uniqueness.
func (contacts permissionContacts) resolve(name string) string {
	var match string
	for _, email := range contacts {
		local, _, ok := strings.Cut(email, "@")
		if ok && local != "" && strings.EqualFold(local, name) {
			if match != "" {
				return ""
			}
			match = email
		}
	}
	return match
}

func (s *graphjinService) permissionContacts(ctx context.Context, caller workspaceGrant) (permissionContacts, error) {
	if caller.member.Role != "admin" {
		return nil, errPermissionContact
	}
	const limit = 100
	members, err := s.workspaceDirectory.membersPage(ctx, s.workspaceDirectory.db, caller.member.ID, 0, limit+1)
	if err != nil || len(members) > limit {
		return nil, errPermissionContact
	}
	s.workspaceMemberContacts(ctx, members)
	contacts := make(permissionContacts, 0, len(members))
	for _, m := range members {
		if m.localID != "" && m.Email == "" {
			return nil, errPermissionContact
		}
		contacts = append(contacts, m.Email)
	}
	return contacts, nil
}

func (s *graphjinService) resolveReportDraft(ctx context.Context, caller workspaceGrant, in *permissionIntent, config string) error {
	if caller.member.Role != "admin" {
		return nil
	}
	if documentRequestID.MatchString(in.Report) {
		if p, err := s.workspaceDirectory.permission(ctx, s.workspaceDirectory.db, caller.member.ID, in.Report); err == nil && p.Kind == "report" {
			return nil
		}
	}
	d := s.workspaceDirectory
	rows, err := d.reportDefinitions(ctx, managedPermissionActor(caller), "")
	if err != nil || len(rows) > 50 {
		return errPermissionReport
	}
	var match string
	for _, p := range rows {
		if p.Kind != "report" || !panelNameMatches(in.Report, p.Name, "report") || s.permissionActive(ctx, d.db, caller.member.ID, p, config, time.Now()) != "active" {
			continue
		}
		if match != "" {
			return errPermissionReport
		}
		match = p.ID
	}
	if match == "" {
		return errPermissionReport
	}
	in.Report = match
	return nil
}

// Build activity statements from the usage ledger itself. An absence of
// recorded writes cannot establish that a person never wrote to a source.
func usagePanelSummary(facts map[string]any) string {
	var lines []string
	switch facts["usage_coverage"] {
	case "partial":
		lines = append(lines, "Coverage is incomplete. Missing activity cannot prove that someone never read or wrote data.")
	case "observed":
		lines = append(lines, "These are recorded observations. Missing activity does not prove non-use.")
	case "disabled":
		lines = append(lines, "Recording was disabled. Activity is unknown.")
	default:
		lines = append(lines, "Activity history is unavailable.")
	}
	if days, ok := facts["usage_days"].(int); ok && days > 0 {
		lines = append(lines, fmt.Sprintf("Review window · %d days", days))
	}
	rows, _ := facts["observations"].([]standingUsage)
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("Membership %s · %s · last recorded read %s · last recorded write %s", row.Membership, row.Source, firstNonEmpty(row.Read, "unknown"), firstNonEmpty(row.Write, "unknown")))
	}
	if facts["more_observations"] == true {
		lines = append(lines, "More activity is available in the full review.")
	}
	grants, _ := facts["unused_temporary_grants"].([]map[string]any)
	for _, g := range grants {
		lines = append(lines, fmt.Sprintf("%s · no uses of this grant in %d days.", g["name"], g["days_without_claims"]))
	}
	if count, ok := facts["members_checked"].(int); ok {
		lines = append(lines, fmt.Sprintf("Checked %d memberships on this page.", count))
		if next, _ := facts["next_after"].(string); next != "" {
			lines = append(lines, "More members remain to review.")
		}
		groups, _ := facts["similar_profiles"].([][]string)
		for _, group := range groups {
			lines = append(lines, "Profiles with matching rules · "+strings.Join(group, ", "))
		}
	}
	deps, _ := facts["known_bounded_dependencies"].([]map[string]any)
	for _, dep := range deps {
		end, _ := dep["expires_at"].(int64)
		lines = append(lines, fmt.Sprintf("Potentially affected · %s · %s · ends %s", dep["kind"], dep["source"], time.Unix(end, 0).UTC().Format(time.RFC3339)))
	}
	if facts["more_grants"] == true {
		lines = append(lines, "This list of active work is incomplete.")
	}
	return strings.Join(lines, "\n")
}
