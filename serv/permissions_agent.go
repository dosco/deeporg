package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type permissionsAgent struct {
	s              *graphjinService
	instruction    string
	botTask        string
	botProfile     string
	previousThread string
}

var errProfileScope = errors.New("this request mentions a source on the profile. For a source removal use profile_source with action exclude. If the entire profile should be retired, ask for that as a separate request")

const permissionChatPlaceholder = "This access review is available under the permissions that produced it."
const permissionFollowUpHint = `Private access reply. For a follow-up about this reply, use inspect_permissions with input '{"kind":"previous"}'. For unrelated work ignore this marker.`

func (s *graphjinService) permissionChatBinding(ctx context.Context) string {
	m, err := s.currentPermissionMember(ctx)
	if err != nil {
		return ""
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil || !s.workspaceRevisionCurrent(ctx, m.member, config) {
		return ""
	}
	return documentHash("permission-chat", m.member.account(), m.member.owner(), m.member.Role, chatScope(ctx), config)
}

func (r leadRunner) permissionTools(ctx context.Context, req gjagent.Request) *permissionsAgent {
	s := r.service
	ref, origin := runThreadFrom(ctx), runOriginFrom(ctx)
	if s == nil || s.workspaceDirectory == nil || ref.threadID == "" || ref.runID == "" ||
		ctx.Value(connectorAccessKey{}) != connectorWebChat || origin.DelegatedBy != "" ||
		origin.RunAsID != "" || origin.Origin != approvalOriginChat ||
		req.DocumentSelection != nil || len(req.Context) != 0 ||
		r.conf.ReadOnly || r.conf.HeldWritesOnly {
		return nil
	}
	thread, err := s.threadStoreRow(ctx, ref.threadID)
	if err == nil && req.TaskID != "" && s.conf().PermissionWorkflows.BotChecks && core.SourceAccessStillCurrent(ctx) {
		owner, _ := artifactUserID(ctx)
		account := workAccountID(ctx)
		if !matchesThreadOwner(thread, owner, account) || stringMapValue(thread, "channel") != "web" {
			return nil
		}
		// Use the bot bound to this turn. A one-turn mention can differ
		// from the private thread's usual speaker.
		bot := runThreadProfile(ctx)
		if bot == "" {
			if req.Profile != nil || origin.Profile != "" || stringMapValue(thread, "profile") != "" {
				return nil
			}
			bot = "default"
		} else if req.Profile == nil || origin.Profile != "" && origin.Profile != bot {
			return nil
		}
		if _, err := s.currentTaskPin(ctx, owner, account, req.TaskID, participantBotID(ctx, bot)); err != nil {
			return nil
		}
		return &permissionsAgent{s: s, instruction: req.Instruction, botTask: req.TaskID, botProfile: bot}
	}
	if req.TaskID != "" || req.Profile != nil {
		return nil
	}
	if err != nil || !privateMetricThread(ctx, thread) || !core.SourceAccessStillCurrent(ctx) {
		return nil
	}
	p := &permissionsAgent{s: s, instruction: req.Instruction}
	for _, turn := range req.History {
		if turn.Role == "assistant" && turn.Content == permissionFollowUpHint {
			p.previousThread = ref.threadID
			break
		}
	}
	return p
}

// A marker in history is only a hint. Resolve replies from the caller's own
// thread, under the same current membership and policy that produced them.
func (p *permissionsAgent) previousReplies(ctx context.Context) (any, error) {
	id := p.previousThread
	if id == "" || runThreadFrom(ctx).threadID != id {
		return nil, errAccessResourceUnavailable
	}
	thread, err := p.s.threadStoreRow(ctx, id)
	if err != nil || !privateMetricThread(ctx, thread) {
		return nil, errAccessResourceUnavailable
	}
	var inputs auditInputs
	if _, err = p.s.bindThreadBot(ctx, thread, &inputs); err != nil {
		return nil, errAccessResourceUnavailable
	}
	var replies []string
	_, err = p.s.threadHistoryBefore(ctx, &inputs, id, p.s.conf().Core.EffectiveThreadsConfig().HistoryTurns+1,
		threadHistoryOptions{permissions: true, privateReplies: &replies})
	if err != nil || len(replies) == 0 {
		return nil, errAccessResourceUnavailable
	}
	return map[string]any{"previous_access_replies": replies}, nil
}

// Only supported domain operations can become drafts. Scope fields bind a
// fixed record or report. The account and current actor never come from JSON.
type permissionIntent struct {
	ProfileMode string   `json:"profile_mode,omitempty"`
	Right       string   `json:"right,omitempty"`
	Kind        string   `json:"kind"`
	Nonce       string   `json:"nonce,omitempty"`
	After       string   `json:"after,omitempty"`
	Person      string   `json:"person,omitempty"`
	Reviewer    string   `json:"reviewer,omitempty"`
	Team        string   `json:"team,omitempty"`
	RemoveRight string   `json:"remove_right,omitempty"`
	Action      string   `json:"action,omitempty"`
	Source      string   `json:"source,omitempty"`
	Table       string   `json:"table,omitempty"`
	Record      string   `json:"record,omitempty"`
	Fields      []string `json:"fields,omitempty"`
	From        string   `json:"from,omitempty"`
	To          string   `json:"to,omitempty"`
	Title       string   `json:"title,omitempty"`
	Purpose     string   `json:"purpose,omitempty"`
	Expires     string   `json:"expires_at,omitempty"`
	Limit       int      `json:"limit,omitempty"`
	Minutes     int      `json:"duration_minutes,omitempty"`
	Trigger     string   `json:"trigger,omitempty"`
	Report      string   `json:"report,omitempty"`
	Grant       string   `json:"grant,omitempty"`
	Profile     *string  `json:"profile,omitempty"`
	Bot         string   `json:"bot,omitempty"`
	Bots        []string `json:"bots,omitempty"`
	Task        string   `json:"task,omitempty"`
}

// Reject constraints that an operation cannot honor. In particular, a
// profile change must never silently drop a recipient, expiry or use limit.
type permissionIntentSpec struct {
	permissionRoute
	fields []string
}

// A route owns the tool boundary and the only permitted continuation.
// A selector may suggest a lookup, but can never suggest a writable draft.
type permissionRoute struct {
	tool     string
	lookup   bool
	approval bool
}

var (
	inspectRoute     = permissionRoute{tool: "inspect_permissions"}
	lookupRoute      = permissionRoute{tool: "inspect_permissions", lookup: true}
	panelRoute       = permissionRoute{tool: "prepare_access"}
	panelLookupRoute = permissionRoute{tool: "prepare_access", lookup: true}
	preflightRoute   = permissionRoute{tool: "plan_permissions"}
	grantRoute       = permissionRoute{tool: "plan_permissions", approval: true}
	changeRoute      = permissionRoute{tool: "simulate_permissions", approval: true}
)

const maxPermissionMemoryBots = 8

var permissionIntentFields = map[string]permissionIntentSpec{
	"team_form":      {panelRoute, []string{"title"}},
	"profile_form":   {panelRoute, []string{"title"}},
	"invite":         {panelRoute, []string{"person", "profile", "profile_mode", "team"}},
	"open":           {panelLookupRoute, []string{"grant"}},
	"follow_up":      {panelRoute, []string{"person", "grant", "purpose"}},
	"inbox":          {panelLookupRoute, []string{}},
	"mine":           {inspectRoute, []string{"after"}},
	"previous":       {inspectRoute, nil},
	"row":            {lookupRoute, []string{"source", "table", "record", "action"}},
	"schema":         {inspectRoute, []string{"source", "table"}},
	"bot":            {lookupRoute, []string{"person"}},
	"bot_memory":     {inspectRoute, []string{"bots"}},
	"member":         {inspectRoute, []string{"person", "team", "source"}},
	"review":         {lookupRoute, []string{"person", "source", "after"}},
	"reports":        {inspectRoute, []string{"after"}},
	"operation":      {preflightRoute, []string{"source", "table", "record", "fields"}},
	"record":         {grantRoute, []string{"duration_minutes", "source", "table", "record", "fields", "from", "to", "person", "trigger", "title", "purpose", "limit", "expires_at", "nonce"}},
	"temporary":      {grantRoute, []string{"duration_minutes", "report", "person", "reviewer", "purpose", "limit", "expires_at", "nonce"}},
	"revoke":         {changeRoute, []string{"grant", "purpose", "nonce"}},
	"profile":        {changeRoute, []string{"person", "profile", "team", "remove_right", "purpose", "nonce"}},
	"team_right":     {changeRoute, []string{"person", "team", "right", "action", "purpose", "nonce"}},
	"remove_profile": {changeRoute, []string{"profile", "purpose", "nonce"}},
	"profile_source": {changeRoute, []string{"profile", "source", "action", "purpose", "nonce"}},
	"section":        {grantRoute, []string{"grant", "duration_minutes", "expires_at", "limit", "purpose", "nonce"}},
	"bot_check":      {grantRoute, []string{"bot", "task", "source", "record", "duration_minutes", "expires_at", "purpose", "nonce"}},
}

func decodePermissionIntent(raw json.RawMessage) (permissionIntent, error) {
	var in permissionIntent
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 4096 || !distinctPermissionKeys(raw) || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Kind == "" ||
		len(in.Purpose) > 500 || len(in.Title) > 120 || len(in.Person) > 256 || len(in.Reviewer) > 256 ||
		in.Nonce != "" && !documentRequestID.MatchString(in.Nonce) {
		return in, errPermissionInput
	}
	spec, ok := permissionIntentFields[in.Kind]
	var fields map[string]json.RawMessage
	if !ok || json.Unmarshal(raw, &fields) != nil {
		return in, errPermissionInput
	}
	for key, value := range fields {
		if key != "kind" && !slices.Contains(spec.fields, key) || string(value) == "null" {
			return in, errPermissionInput
		}
	}
	if in.ProfileMode != "" {
		switch in.ProfileMode {
		case "named":
			if in.Profile == nil || strings.TrimSpace(*in.Profile) == "" {
				return in, errPermissionInput
			}
		case "none", "default":
			if in.Profile != nil {
				return in, errPermissionInput
			}
		default:
			return in, errPermissionInput
		}
	}
	if in.Kind == "team_right" && (in.Person == "" || in.Team == "" || strings.TrimSpace(in.Purpose) == "" ||
		(in.Right != "review" && in.Right != "publish") || (in.Action != "grant" && in.Action != "remove")) {
		return in, errPermissionInput
	}
	if in.Kind == "review" && in.After != "" && in.Person != "" ||
		in.Kind != "review" && in.After != "" && !documentRequestID.MatchString(in.After) ||
		in.Kind == "member" && in.Person == "" ||
		in.Kind == "profile" && ((in.Team == "") != (in.RemoveRight == "") ||
			in.RemoveRight != "" && in.RemoveRight != "review" && in.RemoveRight != "publish") ||
		in.Minutes < 0 || in.Minutes > 90*24*60 || in.Minutes != 0 && in.Expires != "" ||
		in.Kind == "record" && in.Expires == "" && in.Minutes == 0 && in.Limit != 0 ||
		in.Profile != nil && *in.Profile != "" && strings.TrimSpace(*in.Profile) == "" {
		return in, errPermissionInput
	}
	if len(in.Bots) > maxPermissionMemoryBots {
		return in, errPermissionInput
	}
	for _, bot := range in.Bots {
		if strings.TrimSpace(bot) == "" || len(bot) > 256 {
			return in, errPermissionInput
		}
	}
	in.Purpose = strings.TrimSpace(in.Purpose)
	return in, nil
}

func (s *graphjinService) currentPermissionMember(ctx context.Context) (workspaceGrant, error) {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	scope := workspaceScope(ctx)
	if !ok || m.MembershipID == 0 || scope.membership != m.owner() || scope.serviceIdentity ||
		s.workspaceDirectory == nil || !core.SourceAccessStillCurrent(ctx) {
		return workspaceGrant{}, errAccessResourceUnavailable
	}
	return s.workspaceDirectory.grant(ctx, m.owner(), m.account())
}

func managedPermissionActor(g workspaceGrant) permissionActor {
	return permissionActor{workspaceAdministration{account: g.member.ID, membership: g.member.MembershipID, user: g.principal.id}, true}
}

func (s *graphjinService) permissionPerson(ctx context.Context, member workspaceMembership, input string) (workspaceGrant, error) {
	id := strings.TrimSpace(input)
	if _, ok := positiveWorkspaceID(id); !ok {
		// This existing resolver verifies that an email maps to an active
		// local membership in the selected account. Its execution context is
		// deliberately discarded.
		var err error
		id, _, err = s.documentRecipient(ctx, id, "")
		if err != nil {
			return workspaceGrant{}, errAccessResourceUnavailable
		}
	}
	return s.workspaceDirectory.grant(ctx, id, member.account())
}

func mentionsAccessSource(request, source string) bool {
	if source == "" {
		return false
	}
	// Permit punctuation around a quoted name and preserve names containing
	// spaces. A fragment of an unrelated word is not a match.
	pattern := `(?i)(?:^|[^\pL\pN_])` + regexp.QuoteMeta(source) + `(?:$|[^\pL\pN_])`
	matched, err := regexp.MatchString(pattern, request)
	return err != nil || matched
}

// A person can refer to "invoice 37" in a named source. Check the exact
// table first, then the simple plural. Never search other sources, make a
// fuzzy match or use the private schema for resolution. The plan and proof
// bind the physical name. This lookup alone never authorizes a row.
func (s *graphjinService) permissionRecordSchema(ctx context.Context, source, noun string) (*core.TableSchema, error) {
	engine := s.gj()
	if engine == nil || !roleNamePattern.MatchString(noun) || !starterTableName(noun) {
		return nil, errPermissionInput
	}
	schema, err := engine.GetTableSchemaFor(ctx, source, noun)
	if err != nil && source != "" && !strings.HasSuffix(noun, "s") {
		schema, err = engine.GetTableSchemaFor(ctx, source, noun+"s")
	}
	if err != nil || schema == nil || schema.Blocked || !starterTableName(schema.Name) || source != "" && schema.Database != source {
		return nil, errAccessResourceUnavailable
	}
	return schema, nil
}

func (p *permissionsAgent) PermissionTool(ctx context.Context, tool string, raw json.RawMessage) (any, *gjagent.PermissionReview, error) {
	in, err := decodePermissionIntent(raw)
	if err != nil {
		return nil, nil, err
	}
	return p.runPermissionIntent(ctx, tool, &in)
}

// Both surfaces decode and validate the model input once. Return the resolved
// physical table in request so the panel can identify exactly what it checked.
func (p *permissionsAgent) runPermissionIntent(ctx context.Context, tool string, request *permissionIntent) (any, *gjagent.PermissionReview, error) {
	if tool == "" || permissionIntentFields[request.Kind].tool != tool {
		return nil, nil, errPermissionInput
	}
	if p.botTask != "" {
		if tool != "plan_permissions" || request.Kind != "bot_check" ||
			request.Task != "" && request.Task != p.botTask || request.Bot != "" && request.Bot != p.botProfile ||
			request.Record == "" || !mentionsAccessSource(p.instruction, request.Record) ||
			request.Source == "" || !mentionsAccessSource(p.instruction, request.Source) {
			return nil, nil, errPermissionInput
		}
		request.Task, request.Bot = p.botTask, p.botProfile
	}
	caller, err := p.s.currentPermissionMember(ctx)
	if err != nil {
		return nil, nil, errAccessResourceUnavailable
	}
	config, err := p.s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return nil, nil, errWorkspacePolicyConflict
	}
	if (request.Kind == "record" || request.Kind == "row") && request.Source != "" {
		schema, e := p.s.permissionRecordSchema(ctx, request.Source, request.Table)
		if e != nil {
			return nil, nil, errAccessInspection
		}
		request.Table = schema.Name
	}
	in := *request
	if in.Kind == "temporary" || in.Kind == "profile" || in.Kind == "team_right" || in.Kind == "member" || in.Kind == "review" {
		in.Person, err = p.s.permissionContact(ctx, caller, in.Person)
		if err != nil {
			return nil, nil, err
		}
	}
	var value any
	var review *gjagent.PermissionReview
	switch tool {
	case "inspect_permissions":
		if in.Kind == "previous" {
			value, err = p.previousReplies(ctx)
		} else {
			value, err = p.s.inspectPermissions(ctx, caller, in, config)
		}
		// Parallel comparisons can finish in either order. Echo only the
		// supplied reference, never a resolved email from the directory.
		if err == nil && (in.Kind == "member" || in.Kind == "review") && request.Person != "" {
			if facts, ok := value.(map[string]any); ok {
				facts["person"] = request.Person
			}
		}
	case "plan_permissions", "simulate_permissions":
		if in.Kind == "remove_profile" && in.Profile != nil && caller.member.Role == "admin" {
			// Interpret mention of a source conservatively. Never turn a
			// narrower removal into retirement of the whole profile.
			policy, e := p.s.workspaceDirectory.currentPolicy(ctx, caller.member.ID)
			if e != nil {
				return nil, nil, errWorkspacePolicyConflict
			}
			for _, label := range policy.Labels {
				if label.ID == *in.Profile || strings.EqualFold(label.Name, *in.Profile) {
					for source := range label.Sources {
						if mentionsAccessSource(p.instruction, source) {
							return nil, nil, errProfileScope
						}
					}
				}
			}
		}
		if in.Kind == "temporary" {
			if err := p.s.resolveReportDraft(ctx, caller, &in, config); err != nil {
				return nil, nil, err
			}
		}
		if in.Minutes != 0 {
			in.Expires = time.Now().UTC().Add(time.Duration(in.Minutes) * time.Minute).Format(time.RFC3339)
			in.Minutes = 0
		}
		in.Nonce = taskRandomHex()
		var plan permissionPlan
		plan, err = p.s.planPermissions(ctx, caller, in, config)
		if err == nil {
			value = map[string]any{"title": plan.review.Title, "effects": plan.review.Effects, "can_request": plan.review.Review != ""}
			review = &plan.review
		}
	default:
		return nil, nil, errPermissionInput
	}
	if err != nil {
		switch {
		case err == errPermissionInput, err == errPermissionEnded, err == errReportScope, err == errWorkspacePolicyConflict, err == errPermissionSelf:
			return nil, nil, err
		default:
			return nil, nil, errAccessInspection
		}
	}
	current, err := p.s.workspaceAccessConfigRevision(ctx)
	if err != nil || current != config || !core.SourceAccessStillCurrent(ctx) {
		return nil, nil, errWorkspacePolicyConflict
	}
	return value, review, nil
}

func (s *graphjinService) inspectPermissions(ctx context.Context, caller workspaceGrant, in permissionIntent, config string) (any, error) {
	d, m := s.workspaceDirectory, caller.member
	switch in.Kind {
	case "mine":
		view, err := s.myWorkspaceAccess(ctx, m)
		if err != nil {
			return nil, err
		}
		a := permissionMemberActor(m)
		rows, err := d.listPermissions(ctx, a, in.After)
		if err != nil {
			return nil, err
		}
		grants := make([]permissionView, 0, 12)
		for _, row := range rows[:min(12, len(rows))] {
			grants = append(grants, s.viewPermission(ctx, a, row, config, time.Now()))
		}
		next := ""
		if len(rows) > 12 {
			next = rows[11].ID
		}
		return map[string]any{"access": view, "grants": grants, "more_grants": next != "", "next_after": next,
			"grant_rule":       "Separate grants cannot be combined. A single grant must authorize the entire operation on that record and every requested field. Read access cannot authorize a write.",
			"coverage":         "Source eligibility alone cannot establish record visibility. Check individual fields with a record check.",
			"delegation":       "A bounded task can check specific fields of one record for a teammate while both people retain access. A proposed transition needs an exact field, old and new values and separate owner approval.",
			"temporary_access": "Temporary grants only allow reading a published report. Temporary edit access is unsupported. Shared profile changes have no expiry."}, nil
	case "row":
		q := rowAccessQuestion{in.Action, in.Source, in.Table, in.Record}
		if !q.valid() {
			return nil, errPermissionInput
		}
		return s.explainWorkspaceRow(ctx, q)
	case "schema":
		schema, err := s.permissionRecordSchema(ctx, in.Source, in.Table)
		if err != nil {
			return nil, err
		}
		columns := make([]string, 0, min(40, len(schema.Columns)))
		for _, col := range schema.Columns[:min(40, len(schema.Columns))] {
			columns = append(columns, col.Name)
		}
		return map[string]any{"source": schema.Database, "table": schema.Name, "key": schema.PrimaryKey,
			"fields": columns, "more_fields": len(schema.Columns) > len(columns),
			"coverage": "Caller-visible schema. Record policy and writes need a separate check."}, nil
	case "bot":
		check, items, err := s.inspectPermissionBot(ctx, in.Person)
		if err != nil {
			return nil, err
		}
		for i := range items {
			item := &items[i]
			// Target describes which bots may use a tool. It cannot
			// establish that other people have this user's capabilities.
			item.ID, item.Version, item.Audience, item.Auth, item.Target = "", "", "", "", ""
		}
		return map[string]any{"bot": check.Person, "memory": check.Memory, "items": items[:min(40, len(items))], "more": len(items) > 40,
			"coverage": "Saved interactive chat capabilities for you alone in a new chat. This says nothing about other users, providers or background execution."}, nil
	case "bot_memory":
		return s.inspectBotMemory(ctx, in.Bots)
	case "member", "review":
		if in.Kind == "review" && in.Person == "" {
			return s.inspectPermissionAccount(ctx, caller, in)
		}
		return s.inspectPermissionMember(ctx, caller, in)
	case "reports":
		if m.Role != "admin" {
			return nil, errAccessResourceUnavailable
		}
		rows, err := d.reportDefinitions(ctx, managedPermissionActor(caller), in.After)
		if err != nil {
			return nil, err
		}
		list := make([]permissionView, 0, len(rows))
		next := ""
		for i, row := range rows {
			if i == 50 || len(list) == 15 {
				next = rows[i-1].ID
				break
			}
			v := s.viewPermission(ctx, managedPermissionActor(caller), row, config, time.Now())
			if v.State == "active" {
				list = append(list, v)
			}
		}
		return map[string]any{"reports": list, "more": next != "", "next_after": next,
			"coverage": "Published fixed report definitions. Each request still checks recipient eligibility."}, nil
	default:
		return nil, errPermissionInput
	}
}

func (s *graphjinService) permissionBotID(ctx context.Context, input string) (string, error) {
	name := strings.TrimSpace(input)
	if strings.EqualFold(name, "default") || strings.EqualFold(name, "primary bot") || name != "" && name == participantBotID(ctx, "default") {
		return "default", nil
	}
	if name == "" {
		return "", errPermissionInput
	}
	if row, err := s.visibleProfileRow(ctx, name); err == nil && row != nil {
		return name, nil
	}
	bots, err := s.permissionBotDirectory(ctx)
	if err != nil {
		return "", err
	}
	var id string
	for _, bot := range bots {
		if bot.usableBot(ctx) && strings.EqualFold(bot.Name, name) {
			if id != "" {
				return "", errPermissionInput
			}
			id = bot.ID
		}
	}
	if id == "" {
		return "", errAccessResourceUnavailable
	}
	return id, nil
}

func (s *graphjinService) permissionBotDirectory(ctx context.Context) ([]extensionView, error) {
	store, err := s.extensionStore(ctx)
	if err != nil {
		return nil, err
	}
	defs, err := store.definitions(ctx)
	if err != nil {
		return nil, err
	}
	return store.directoryWithBots(ctx, defs)
}

func (s *graphjinService) inspectPermissionBot(ctx context.Context, target string) (gjagent.PermissionCheck, []accessItem, error) {
	id, err := s.permissionBotID(ctx, target)
	if err != nil {
		return gjagent.PermissionCheck{}, nil, err
	}
	preview, status, _ := s.effectiveBotAccess(ctx, id, true)
	if status != 0 {
		return gjagent.PermissionCheck{}, nil, errAccessResourceUnavailable
	}
	name := strings.TrimSpace(target)
	if id == "default" {
		name = "Primary bot"
	}
	memory := "unavailable"
	for _, item := range preview.Items {
		if item.Kind == "builtin" && item.Name == "remember" && s.builtinEnabled("remember") {
			switch item.Reason {
			case "":
				memory = "available"
			case "memory_off":
				memory = "off"
			}
		}
	}
	return gjagent.PermissionCheck{Kind: "bot", Person: name, Memory: memory}, preview.Items, nil
}

func (s *graphjinService) inspectBotMemory(ctx context.Context, names []string) ([]gjagent.PermissionCheck, error) {
	type subject struct{ target, name string }
	subjects := make([]subject, 0, maxPermissionMemoryBots)
	if len(names) == 0 {
		bots, err := s.permissionBotDirectory(ctx)
		if err != nil {
			return nil, err
		}
		subjects = append(subjects, subject{target: "default", name: "Primary bot"})
		for _, bot := range bots {
			if bot.usableBot(ctx) {
				if len(subjects) == maxPermissionMemoryBots {
					return nil, errPermissionInput
				}
				subjects = append(subjects, subject{target: bot.ID, name: bot.Name})
			}
		}
	} else {
		for _, name := range names {
			subjects = append(subjects, subject{target: name})
		}
	}
	checks := make([]gjagent.PermissionCheck, 0, len(subjects))
	for _, bot := range subjects {
		check, _, err := s.inspectPermissionBot(ctx, bot.target)
		if err != nil {
			return nil, err
		}
		check.Person = firstNonEmpty(bot.name, check.Person)
		if !slices.ContainsFunc(checks, func(prev gjagent.PermissionCheck) bool {
			return prev.Person == check.Person && prev.Memory == check.Memory
		}) {
			checks = append(checks, check)
		}
	}
	return checks, nil
}

func (s *graphjinService) inspectPermissionAccount(ctx context.Context, caller workspaceGrant, in permissionIntent) (any, error) {
	if caller.member.Role != "admin" {
		return nil, errAccessResourceUnavailable
	}
	var after int64
	if in.After != "" {
		var ok bool
		after, ok = positiveWorkspaceID(in.After)
		if !ok {
			return nil, errPermissionInput
		}
	}
	d, account := s.workspaceDirectory, caller.member.ID
	const limit = 15
	members, err := d.membersPage(ctx, d.db, account, after, limit+1)
	if err != nil {
		return nil, err
	}
	policy, err := d.loadPolicy(ctx, d.db, account)
	if err != nil {
		return nil, err
	}
	next := ""
	if len(members) > limit {
		members = members[:limit]
		next = fmt.Sprint(members[limit-1].UserID)
	}
	out := reviewWorkspaceStandingAccess(policy, members, after == 0)
	if err := d.standingReviewHistory(ctx, account, out.TeamRights); err != nil {
		return nil, err
	}
	s.addStandingUsage(ctx, account, policy, members, &out)
	if in.Source != "" {
		out.Usage = slices.DeleteFunc(out.Usage, func(row standingUsage) bool { return row.Source != in.Source })
	}
	return map[string]any{"usage_days": out.UsageDays, "usage_coverage": out.UsageCoverage,
		"observations": out.Usage[:min(30, len(out.Usage))], "more_observations": len(out.Usage) > 30,
		"similar_profiles": out.Similar, "retained_or_current_team_rights": out.TeamRights[:min(30, len(out.TeamRights))],
		"next_after": next, "members_checked": len(members),
		"coverage": "One page of account policy and usage evidence. Review a named member for a recorded reason and known bounded dependencies. Empty evidence does not prove inactivity."}, nil
}

func permissionMemberActor(m workspaceMembership) permissionActor {
	return permissionActor{workspaceAdministration: workspaceAdministration{account: m.ID, membership: m.MembershipID}}
}

func (s *graphjinService) inspectPermissionMember(ctx context.Context, caller workspaceGrant, in permissionIntent) (any, error) {
	if caller.member.Role != "admin" {
		return nil, errAccessResourceUnavailable
	}
	subject, err := s.permissionPerson(ctx, caller.member, in.Person)
	if err != nil {
		return nil, err
	}
	d, account, id := s.workspaceDirectory, caller.member.ID, subject.member.owner()
	policy, err := d.loadPolicy(ctx, d.db, account)
	if err != nil {
		return nil, err
	}
	label := policy.label(id)
	sources := policy.labelSources(label)
	out := map[string]any{"profile": label.Name, "source_eligibility": sources,
		"profile_assigned": label.ID != "", "eligible_source_count": len(sources),
		"coverage": "Account policy and recorded observations. This does not establish another person's row access, job duties, or inactivity."}
	if in.Team != "" {
		for _, team := range policy.Teams {
			if team.Archived || !strings.EqualFold(team.Name, in.Team) {
				continue
			}
			counts := map[string]int{}
			for member := range team.Members {
				if member != id {
					counts[policy.label(member).Name]++
				}
			}
			out["peer_profiles"] = counts
			out["peer_evidence"] = "Configured profile counts among team members with recorded team rights. Confirm duties before using a profile."
			if in.Source != "" {
				var matching []map[string]any
				for _, profile := range policy.Labels {
					write, eligible := policy.labelSources(profile)[in.Source]
					if eligible && counts[profile.Name] != 0 {
						matching = append(matching, map[string]any{"profile": profile.Name, "peers": counts[profile.Name], "write_eligible": write})
					}
				}
				out["candidate_profiles_for_source"] = matching
			}
			break
		}
	}
	rights := reviewWorkspaceStandingAccess(policy, []workspaceMember{{ID: id, UserID: subject.principal.id}}, false).TeamRights
	if err := d.standingReviewHistory(ctx, account, rights); err != nil {
		return nil, err
	}
	// An empty assignment is a verified result. A null list looks like a
	// missing lookup when comparing an assigned and an unassigned member.
	if rights == nil {
		rights = []workspaceStandingRight{}
	}
	out["team_rights"] = rights
	out["teams_with_review_or_publish"] = len(rights)
	assignments := map[string]int64{id: 0}
	if err := d.latestStandingChanges(ctx, account, colWSLabelAssignmentsSection.resource, assignments); err != nil {
		return nil, err
	}
	if n := assignments[id]; n > 0 {
		events, err := d.accessHistory(ctx, account, n+1, 1)
		if err != nil {
			return nil, err
		}
		if len(events) == 1 && events[0].ID == n {
			out["assignment_evidence"] = map[string]string{"reason": truncateUTF8(events[0].Comment, 500), "recorded_at": events[0].CreatedAt, "action": events[0].Action}
		}
	}
	rows, err := d.listPermissions(ctx, permissionMemberActor(subject.member), "")
	if err != nil {
		return nil, err
	}
	var dependencies []map[string]any
	var unusedTemporary []map[string]any
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	for _, p := range rows {
		if in.Source != "" && p.Scope.Source != in.Source || s.permissionActive(ctx, d.db, account, p, config, now) != "active" {
			continue
		}
		// Account management may assess known dependencies, not inspect
		// another person's private record, task name or schedule payload.
		dependencies = append(dependencies, map[string]any{"kind": p.Kind, "source": p.Scope.Source, "expires_at": p.Expires})
		if p.reportAccess() && p.Recipient == subject.member.MembershipID && len(unusedTemporary) < 10 {
			view := s.viewPermission(ctx, managedPermissionActor(caller), p, config, now)
			if view.Coverage == "complete" && view.Observation == "unused" {
				unusedTemporary = append(unusedTemporary, map[string]any{"grant": p.ID, "name": p.Name,
					"source": p.Scope.Source, "days_without_claims": view.Window, "expires_at": p.Expires})
			}
		}
	}
	out["known_bounded_dependencies"], out["more_grants"] = dependencies[:min(15, len(dependencies))], len(rows) > 50 || len(dependencies) > 15
	out["unused_temporary_grants"] = unusedTemporary
	var usage workspaceStandingReview
	s.addStandingUsage(ctx, account, policy, []workspaceMember{{ID: id, UserID: subject.principal.id}}, &usage)
	if in.Source != "" {
		usage.Usage = slices.DeleteFunc(usage.Usage, func(row standingUsage) bool { return row.Source != in.Source })
	}
	out["usage_days"], out["usage_coverage"] = usage.UsageDays, usage.UsageCoverage
	out["observations"], out["more_observations"] = usage.Usage[:min(15, len(usage.Usage))], len(usage.Usage) > 15
	return out, nil
}

type permissionPlan struct {
	review   gjagent.PermissionReview
	approver workspaceGrant
	command  *permissionCommand
	patch    *workspaceAccessPatch
	managed  bool
}

func (p *permissionPlan) add(label, detail string) {
	p.review.Effects = append(p.review.Effects, gjagent.PermissionEffect{Label: label, Text: detail})
}

func (s *graphjinService) planPermissions(ctx context.Context, caller workspaceGrant, in permissionIntent, config string) (permissionPlan, error) {
	p := permissionPlan{approver: caller}
	member, d := caller.member, s.workspaceDirectory
	header, err := d.accessHeader(ctx, d.db, member.ID)
	if err != nil || header.version != workspaceScope(ctx).version {
		return p, errWorkspacePolicyConflict
	}
	draftKey := documentHash("permissions-agent", member.account(), member.owner(), in)
	switch in.Kind {
	case "operation":
		return s.planPermissionOperation(ctx, in)
	case "section", "bot_check":
		command, effects, approver, err := s.planBoundPermission(ctx, caller, in, draftKey)
		if err != nil {
			return p, err
		}
		p.approver, p.command = approver, &command
		p.review = effects
	case "profile", "remove_profile", "profile_source", "team_right":
		if member.Role != "admin" || in.Kind != "team_right" && (in.Profile == nil || in.Kind != "profile" && *in.Profile == "") {
			return p, errPermissionInput
		}
		if err := s.planPermissionProfile(ctx, &p, caller, in, header.version); err != nil {
			return p, err
		}
	case "record", "temporary", "revoke":
		c := permissionCommand{Request: draftKey, Name: in.Title, Trigger: in.Trigger,
			Report: in.Report, Limit: in.Limit, ID: in.Grant}
		if in.Kind != "revoke" {
			c.Purpose = in.Purpose
		}
		if in.Kind != "revoke" && in.Expires != "" {
			expiry, err := time.Parse(time.RFC3339, in.Expires)
			if err != nil {
				return p, errPermissionInput
			}
			c.Expires = expiry.Unix()
		}
		a := permissionMemberActor(member)
		switch in.Kind {
		case "record":
			c.Action, c.Recipient = "delegate", in.Person
			c.Scope = &recordScope{Source: in.Source, Table: in.Table, Record: in.Record, Fields: in.Fields, From: in.From, To: in.To}
			p.review.Title = "Access for this record"
			if c.Expires == 0 {
				if c.Recipient != "" || c.Trigger != "" {
					return p, errPermissionInput
				}
				if _, err := s.permissionData(ctx, permission{Kind: "record", Scope: *c.Scope, Issuer: member.MembershipID}); err != nil {
					return p, err
				}
				p.describeRead(in)
				p.add("Already available", "You can read these fields on this record. No extra read access is needed.")
				if c.Scope.To != "" {
					p.add("Approval required", fmt.Sprintf("The owner must approve the change from %q to %q. Access and the current value are checked again at execution.", c.Scope.From, c.Scope.To))
				}
				return p, nil
			}
		case "temporary":
			r, approver, err := s.bindReportGrant(ctx, caller, reportGrantRequest{
				Report: in.Report, Recipient: in.Person, Reviewer: in.Reviewer,
				Purpose: in.Purpose, Expires: c.Expires, Limit: in.Limit,
			})
			if err != nil {
				return p, err
			}
			c, p.approver, p.managed = r.command(draftKey), approver, true
			a = managedPermissionActor(p.approver)
		case "revoke":
			prev, err := d.permission(ctx, d.db, member.ID, c.ID)
			if err != nil {
				return p, errAccessResourceUnavailable
			}
			c.Action, c.Revision = "revoke", prev.Revision
			if !a.editable(prev) && member.Role == "admin" && prev.reportAccess() {
				a, p.managed = managedPermissionActor(caller), true
			}
			if !a.editable(prev) {
				return p, errAccessResourceUnavailable
			}
		}
		preview, err := s.changePermission(ctx, a, c, true)
		if err != nil {
			return p, err
		}
		if preview.Review == "" || preview.Duplicate {
			return p, errWorkspacePolicyConflict
		}
		c.Review, p.command = preview.Review, &c
		p.describeGrant(preview.Grant, in, member)
		if in.Kind == "record" && in.Trigger != "" {
			watch, err := s.internalWatchStoreRow(ctx, in.Trigger)
			if err != nil || !matchesThreadOwner(watch, member.owner(), member.account()) || !permissionClock(watch) {
				return p, errWorkspacePolicyConflict
			}
			p.add("Timing", fmt.Sprintf("%s · %s · %s.", stringMapValue(watch, "name"),
				stringMapValue(watch, "schedule_cron"), stringMapValue(watch, "schedule_tz")))
		}
	default:
		return p, errPermissionInput
	}
	if p.command == nil && p.patch == nil {
		return p, nil
	}
	if in.Purpose == "" {
		p.add("Needed for review", "Describe what work justifies this change.")
		return p, nil
	}
	p.add("Purpose", in.Purpose)
	if !s.approvalsEnabled() || !s.notificationsEnabled() ||
		!s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead) ||
		p.approver.member.owner() == member.owner() && (!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) ||
			!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)) {
		p.add("Approval unavailable", "Sending a request needs access to Inbox and an eligible human approval path.")
		return p, nil
	}
	who := "You can approve this change."
	p.review.CanDecide = p.approver.member.owner() == member.owner()
	if p.approver.member.owner() != member.owner() {
		who = permissionPersonLabel(in.Reviewer, p.approver.member.owner()) + " decides in their Inbox."
	}
	p.add("Approver", who)
	raw, err := json.Marshal(in)
	if err != nil {
		return p, err
	}
	p.review.Draft = raw
	p.review.Review = documentHash(draftKey, header.version, config, p.command, p.patch, p.approver.member.owner(), p.review.Effects)
	if in.Kind == "bot_check" {
		// Keep the receipt address from the reviewed task revision. The task
		// may change or close before its original chat card is reopened.
		p.review.ApprovalRef, err = s.permissionApprovalID(ctx, member, in, p.review.Review)
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

func permissionPersonLabel(input, owner string) string {
	if name := strings.TrimSpace(input); name != "" && name != owner {
		return fmt.Sprintf("%s (membership %s)", name, owner)
	}
	return "Membership " + owner
}

func (p *permissionPlan) describeGrant(g permissionView, in permissionIntent, caller workspaceMembership) {
	p.review.Title = "Review " + g.Name
	if in.Kind == "revoke" {
		p.add("Scope", fmt.Sprintf("%s / %s / %s. Recipient membership %s.", g.Scope.Source, g.Scope.Table, g.Scope.Record, g.recipient()))
		p.add("Access removed", "This bounded permission ends. Future uses and any pending decision under it stop.")
		p.add("Other access", "Separate profile, team, bot, and sharing rights have their own policy.")
		return
	}
	p.add("Recipient", permissionPersonLabel(in.Person, g.recipient()))
	if in.Kind == "temporary" && caller.Role != "admin" {
		p.review.Title = "Review temporary report access"
		p.add("Report ID", in.Report)
	} else {
		if in.Kind == "temporary" {
			p.add("Published report", g.Name)
		}
		p.add("Scope", fmt.Sprintf("%s / %s / %s. Fields: %s.", g.Scope.Source, g.Scope.Table, g.Scope.Record, strings.Join(g.Scope.Fields, ", ")))
	}
	expiry := time.Unix(g.Expires, 0).UTC().Format(time.RFC3339)
	uses := fmt.Sprintf("%d uses", g.Limit)
	if g.Limit == 1 {
		uses = "One use"
	}
	p.add("Limits", fmt.Sprintf("%s before %s.", uses, expiry))
	if in.Kind == "temporary" {
		p.add("Access added", "Read only. This grants access to this report alone. The recipient’s profile stays the same.")
	} else if g.Trigger != "" {
		p.add("Runs as", "The existing schedule supplies the timing. The job uses the owner's current data access.")
		if g.Scope.To == "" {
			p.add("Notification", "The owner receives a private notice when the checked values change. The notice contains no row values.")
		}
	} else {
		p.add("Existing access", "The issuer can read the selected fields now. Both people must retain access when the task runs.")
	}
	if g.Scope.To != "" {
		p.add("Separate decision", fmt.Sprintf("The owner must approve one exact change from %q to %q. The current row and policy are checked again.", g.Scope.From, g.Scope.To))
	}
}

func (p *permissionPlan) describeRead(in permissionIntent) {
	target := in.Source + " / " + in.Table
	if in.Record != "" {
		target += " / " + in.Record
	}
	p.add("Read access needed", target+". Fields: "+strings.Join(in.Fields, ", ")+".")
}

func (s *graphjinService) planPermissionOperation(ctx context.Context, in permissionIntent) (permissionPlan, error) {
	p := permissionPlan{review: gjagent.PermissionReview{Title: "Operation access check"}}
	engine := s.gj()
	if engine == nil || in.Source == "" || len(in.Fields) == 0 || len(in.Fields) > 12 ||
		!roleNamePattern.MatchString(in.Table) || !core.SourceAccessAllowed(ctx, in.Source, false) {
		return p, errPermissionInput
	}
	ctx, cancel := context.WithTimeout(core.WithSourceUsage(ctx, nil), 5*time.Second)
	defer cancel()
	schema, err := engine.GetTableSchemaFor(ctx, in.Source, in.Table)
	if err != nil {
		return p, errAccessResourceUnavailable
	}
	for _, field := range in.Fields {
		if !slices.ContainsFunc(schema.Columns, func(col core.ColumnInfo) bool { return col.Name == field }) {
			return p, errAccessResourceUnavailable
		}
	}
	q := gql.From(schema.Name).Schema(schema.Schema).Database(schema.Database).Select(in.Fields)
	if in.Record != "" {
		if schema.PrimaryKey == "" || len(schema.PrimaryKeys) > 1 {
			return p, errPermissionInput
		}
		q = q.ByID(gql.Bind(in.Record))
	}
	doc, vars, err := q.Build()
	if err != nil {
		return p, errPermissionInput
	}
	p.describeRead(in)
	plan, err := engine.ExplainDocument(ctx, doc, vars, nil)
	if err != nil {
		p.add("Could not verify", "The operation did not pass preflight under your current identity. A denied operation or an unsupported plan requires a narrower check.")
		return p, nil
	}
	p.add("Current authority", fmt.Sprintf("Core can plan this %s for you. Sources: %s.", plan.Operation, strings.Join(plan.Sources, ", ")))
	p.add("Checked at use", "Row values, dynamic filters, the actual executor and any approval or output recipients need their own checks.")
	if plan.Remote {
		p.add("External access", "Provider access and effects still need verification.")
	}
	return p, nil
}

func (s *graphjinService) planPermissionProfile(ctx context.Context, p *permissionPlan, caller workspaceGrant, in permissionIntent, version string) error {
	m := caller.member
	d := s.workspaceDirectory
	policy, err := d.loadPolicy(ctx, d.db, m.ID)
	if err != nil || policy.Version != version {
		return errWorkspacePolicyConflict
	}
	patch := workspaceAccessPatch{Version: version, Comment: in.Purpose}
	var name string
	if in.Profile != nil {
		name = strings.TrimSpace(*in.Profile)
	}
	labelID := ""
	var selected workspaceAccessLabel
	if name != "" {
		var matches []workspaceAccessLabel
		for _, label := range policy.Labels {
			if label.ID == name || strings.EqualFold(label.Name, name) {
				matches = append(matches, label)
			}
		}
		if len(matches) != 1 {
			return errPermissionInput
		}
		selected = matches[0]
		labelID, name = selected.ID, selected.Name
	}
	p.review.Title = "Review access profile"
	if in.Kind == "remove_profile" {
		patch.RemoveLabels = []string{labelID}
		p.add("Profile removed", name+" is retired and its current assignments are removed.")
	} else if in.Kind == "profile_source" {
		old, requested := sourceLimit(selected.Sources, in.Source), workspaceSourceExcluded
		switch in.Action {
		case "exclude":
		case "read":
			requested = workspaceSourceRead
		case "write":
			requested = workspaceSourceWriteEligible
		default:
			return errPermissionInput
		}
		if _, ok := s.conf().Core.SourceByName(in.Source); !ok || sourceLimit(policy.SourceCeiling, in.Source) < requested {
			return errAccessResourceUnavailable
		}
		if old == requested {
			p.add("Current access", "The profile already has the requested source setting.")
			return nil
		}
		updated := make(map[string]bool, len(selected.Sources)+1)
		for key, write := range selected.Sources {
			updated[key] = write
		}
		if requested == workspaceSourceExcluded {
			delete(updated, in.Source)
			p.add("Source access removed", fmt.Sprintf("Remove %s from %s.", in.Source, name))
		} else {
			updated[in.Source] = requested == workspaceSourceWriteEligible
			if requested < old {
				p.add("Write eligibility removed", fmt.Sprintf("%s can retain reads on %s under its data role.", name, in.Source))
			} else if requested == workspaceSourceWriteEligible {
				p.add("Write eligibility added", fmt.Sprintf("%s becomes eligible to write on %s where its data role permits.", name, in.Source))
			} else {
				p.add("Read eligibility added", fmt.Sprintf("%s becomes eligible to read %s under its data role.", name, in.Source))
			}
		}
		selected.Sources = updated
		patch.Labels = []workspaceAccessLabel{selected}
	} else {
		subject, err := s.permissionPerson(ctx, m, in.Person)
		if err != nil {
			return errAccessResourceUnavailable
		}
		id := subject.member.owner()
		if in.Team != "" {
			// Keep membership and every other right. Apply both edits in
			// the same reviewed account patch, or neither of them.
			var team *workspaceTeam
			for i := range policy.Teams {
				t := &policy.Teams[i]
				if !t.Archived && (t.ID == in.Team || strings.EqualFold(t.Name, in.Team)) {
					if team != nil {
						return errPermissionInput
					}
					team = t
				}
			}
			if team == nil {
				return errPermissionInput
			}
			rights, ok := team.Members[id]
			if in.Kind == "team_right" {
				if !ok {
					return errors.New("add this member to the team in People & access before changing their responsibilities")
				}
				before := rights
				switch in.Right {
				case "review":
					rights.Review = in.Action == "grant"
				case "publish":
					rights.Publish = in.Action == "grant"
				}
				p.review.Title = "Review team responsibility"
				if before == rights {
					p.add("Current responsibility", "The requested right is already set.")
					return nil
				}
				patch.TeamMembers = []workspaceTeamMemberEdit{{Team: team.ID, Membership: id, Rights: &rights}}
				p.add("Team responsibility", fmt.Sprintf("%s the right to %s for %s on %s.", map[string]string{"grant": "Grant", "remove": "Remove"}[in.Action], in.Right, in.Person, team.Name))
				p.add("Current team rights", fmt.Sprintf("Review: %t. Publish: %t.", before.Review, before.Publish))
				p.add("Proposed team rights", fmt.Sprintf("Review: %t. Publish: %t.", rights.Review, rights.Publish))
			} else if !ok || in.RemoveRight == "review" && !rights.Review || in.RemoveRight == "publish" && !rights.Publish {
				return errPermissionInput
			}
			if in.Kind != "team_right" {
				switch in.RemoveRight {
				case "review":
					rights.Review = false
				case "publish":
					rights.Publish = false
				default:
					return errPermissionInput
				}
				patch.TeamMembers = []workspaceTeamMemberEdit{{Team: team.ID, Membership: id, Rights: &rights}}
				p.add("Team right removed", fmt.Sprintf("%s stays on %s and loses the right to %s.", in.Person, team.Name, in.RemoveRight))
			}
		}
		if in.Kind != "team_right" {
			if labelID == policy.Assignments[id] && len(patch.TeamMembers) == 0 {
				p.add("Current access", "The requested profile assignment already applies.")
				return nil
			}
			var next *string
			if labelID != "" {
				next = &labelID
			} else {
				name = "no access profile"
			}
			patch.Assignments = map[string]*string{subject.member.owner(): next}
			p.add("Profile assignment", fmt.Sprintf("Assign %s to %s.", name, in.Person))
		}
	}
	a := accessAuditActor{userID: caller.principal.id, membershipID: m.MembershipID, comment: in.Purpose}
	preview, err := s.previewWorkspaceAccess(ctx, m.ID, a, patch)
	if err != nil {
		return err
	}
	people := fmt.Sprintf("%d current account members.", preview.AffectedMembers)
	if preview.AffectedMembers == 1 {
		people = "One current account member."
	}
	p.add("People affected", people)
	switch in.Kind {
	case "profile_source":
		p.add("Standing change", "This applies to everyone assigned this profile now and in the future. It has no end date.")
	case "profile":
		p.add("Standing change", "This assignment has no end date.")
	case "remove_profile":
		if preview.DefaultChanged {
			p.add("Default removed", "New members will no longer receive this profile by default.")
		}
	}
	if len(preview.Members) > 0 && in.Kind == "profile" {
		diff := preview.Members[0]
		for _, item := range []struct {
			label string
			names []string
		}{
			{"Source eligibility added", diff.SourcesGained}, {"Source eligibility removed", diff.SourcesLost},
			{"Write eligibility added", diff.WritesGained}, {"Write eligibility removed", diff.WritesLost},
		} {
			if len(item.names) != 0 {
				p.add(item.label, strings.Join(item.names, ", "))
			}
		}
		var teams []string
		for _, team := range diff.RetainedTeams {
			if team.Review {
				teams = append(teams, team.Name+" reviewer")
			}
			if team.Publish {
				teams = append(teams, team.Name+" publisher")
			}
		}
		if len(teams) != 0 {
			p.add("Team rights retained", strings.Join(teams, ", "))
		}
		if diff.DataRoleBefore != diff.DataRoleAfter {
			p.add("Data role", fmt.Sprintf("%s → %s. Exact rows and fields depend on the operation and the member's identity.", diff.DataRoleBefore, diff.DataRoleAfter))
		}
	}
	stops := preview.Permissions
	if stops.Tasks+stops.Temporary+stops.Reports > 0 {
		p.add("Work that stops", fmt.Sprintf("%d bounded tasks, %d temporary grants and %d report definitions.", stops.Tasks, stops.Temporary, stops.Reports))
	}
	if preview.InvitesLost+preview.InvitesRestored > 0 {
		p.add("Invitations", fmt.Sprintf("%d links lose and %d regain eligibility.", preview.InvitesLost, preview.InvitesRestored))
	}
	p.add("Coverage", "This checks account policy, invitations and bounded grants. Other schedules, bot audiences, saved queries and disclosure paths need separate checks.")
	patch.Review, p.patch, p.managed = preview.Review, &patch, true
	return nil
}
