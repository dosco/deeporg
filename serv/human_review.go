package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// ReviewRoute maps a destination label to a verified group. The optional
// requester group limits who can address it, independently of who may decide.
type ReviewRoute struct {
	RuleTeam       string         `mapstructure:"rule_team" jsonschema:"title=Team allowed to contribute completed decisions for expert review"`
	Subjects       []string       `mapstructure:"subjects" jsonschema:"title=Business subjects this team owns"`
	Workflows      []string       `mapstructure:"workflows" jsonschema:"title=Maintained workflows visible in the catalog"`
	Ranking        *ReviewRanking `mapstructure:"ranking"`
	Name           string         `mapstructure:"name" jsonschema:"title=Destination label,required"`
	Group          string         `mapstructure:"group" jsonschema:"title=Verified reviewer group,required"`
	RequesterGroup string         `mapstructure:"requester_group" jsonschema:"title=Optional verified requester group"`
}

func validateReviewRoutes(routes []ReviewRoute) error {
	seen := map[string]bool{}
	for _, r := range routes {
		k := strings.ToLower(r.Name)
		if strings.HasPrefix(r.Name, workspaceTeamPrefix) || strings.HasPrefix(r.Group, workspaceTeamPrefix) || (r.RuleTeam != "" && !validMetricGroup(r.RuleTeam)) || !validMetricGroup(r.Name) || !validMetricGroup(r.Group) || seen[k] || (r.RequesterGroup != "" && !validMetricGroup(r.RequesterGroup)) {
			return fmt.Errorf("review_routes requires unique names and valid group names")
		}
		if len(r.Subjects) > 12 || len(r.Workflows) > 12 {
			return fmt.Errorf("review_routes: too many subjects or workflows for %q", r.Name)
		}
		for i, subject := range r.Subjects {
			if !validReviewText(subject, 120) || reviewPhrase(subject) == "" || slices.ContainsFunc(r.Subjects[:i], func(v string) bool { return reviewPhrase(v) == reviewPhrase(subject) }) {
				return fmt.Errorf("review_routes: invalid or duplicate subject for %q", r.Name)
			}
		}
		for i, name := range r.Workflows {
			if !reviewName.MatchString(name) || len(name) > 120 || slices.Contains(r.Workflows[:i], name) {
				return fmt.Errorf("review_routes: invalid or duplicate workflow for %q", r.Name)
			}
		}
		if r.Ranking != nil && !r.Ranking.valid() {
			return fmt.Errorf("review_routes: invalid ranking for %q", r.Name)
		}
		seen[k] = true
	}
	return nil
}

const reviewsRootTable = "gj_review"
const reviewExpiry = 7 * 24 * time.Hour
const reviewLease = 30 * time.Minute

var (
	errReviewStale  = errors.New("This review changed or expired. Refresh before deciding")
	errReviewAccess = errors.New("Review unavailable for this account")
	errReviewInput  = errors.New("Check the review question, destination and answer choices")
)

type reviewNamespaceKey struct{}

func (s *graphjinService) reviewNamespace(ctx context.Context) string {
	if ns, ok := ctx.Value(reviewNamespaceKey{}).(string); ok {
		return ns
	}
	if s.namespace != nil {
		return *s.namespace
	}
	return ""
}

func (s *graphjinService) reviewAllowed(ctx context.Context, action string) bool {
	if _, ok := artifactUserID(ctx); !ok || isAgentCaller(ctx) {
		return false
	}
	if id, _ := identityVarString(ctx, "account_id"); strings.TrimSpace(id) == "" && sourceModeNeedsNamespace(&s.conf().Core) {
		return false
	}
	return (action == systemActionRead || !controlPlaneTableReadOnly(s.conf(), "", reviewsRootTable)) && systemRootAllowed(s.conf(), reviewsRootTable, action, runtimeRoleClass(ctx))
}

func (s *graphjinService) canAskReview(ctx context.Context) bool {
	role := runtimeRoleClass(ctx)
	return s.threadsEnabled() && s.conf().agentEnabled() && !s.conf().Agent.ReadOnly && s.reviewAllowed(ctx, systemActionRead) && s.reviewAllowed(ctx, systemActionUpdate) &&
		systemRootAllowed(s.conf(), threadsRootTable, systemActionRead, role) && systemRootAllowed(s.conf(), threadMessagesRootTable, systemActionRead, role)
}

// Named reviews resolve the recipient in the current account.
func (s *graphjinService) canAskAccountMember(ctx context.Context) bool {
	return isLocalAccountContext(ctx) && s.canAskReview(ctx)
}

func (s *graphjinService) setReviewDestinations(ctx context.Context, req *gjagent.Request) {
	req.ReviewRoutes = s.reviewRouteNames(ctx)
	req.ReviewToMember = s.canAskAccountMember(ctx)
	if !req.ReviewToMember && s.workspaceDirectory != nil && s.canAskReview(ctx) {
		// Scheduled runs have no browser session. Only an active local owner
		// with the same scoped role can get a private draft.
		owner, _ := artifactUserID(ctx)
		person, role, err := s.localWorkLogin(ctx, owner, workAccountID(ctx))
		req.ReviewToMember = err == nil && person != nil && role == runtimeRoleClass(ctx)
	}
}

func reviewGroup(ctx context.Context, group string) bool {
	if strings.HasPrefix(group, workspaceTeamPrefix) {
		rights, ok := workspaceTeamMembership(ctx, group)
		return ok && rights.Review
	}
	vars, _ := ctx.Value(core.IdentityVarsKey).(map[string]any)
	groups, _ := vars[core.UserGroupsVar].([]string)
	return group != "" && slices.Contains(groups, group)
}

func (s *graphjinService) reviewRouteNames(ctx context.Context) []string {
	if !s.canAskReview(ctx) {
		return nil
	}
	var names []string
	for _, r := range s.reviewRoutesFor(ctx) {
		if r.RequesterGroup == "" || reviewGroup(ctx, r.RequesterGroup) {
			names = append(names, r.Name)
		}
	}
	return names
}

func (s *graphjinService) reviewRoutesFor(ctx context.Context) []ReviewRoute {
	routes := slices.Clone(s.conf().ReviewRoutes)
	for _, team := range workspaceTeams(ctx) {
		if route, ok := workspaceReviewRoute(team); ok {
			routes = append(routes, route)
		}
	}
	return routes
}

func (s *graphjinService) reviewRouteFor(ctx context.Context, name string) (ReviewRoute, bool) {
	if strings.HasPrefix(name, workspaceTeamPrefix) {
		for _, team := range workspaceTeams(ctx) {
			if workspaceTeamPrefix+team.ID == name {
				return workspaceReviewRoute(team)
			}
		}
		return ReviewRoute{}, false
	}
	return s.reviewRoute(name)
}

func (s *graphjinService) reviewRoute(name string) (ReviewRoute, bool) {
	for _, r := range s.conf().ReviewRoutes {
		if name == r.Name {
			return r, true
		}
	}
	return ReviewRoute{}, false
}

func reviewKey(parts ...string) string {
	b, _ := json.Marshal(parts)
	return hashString(string(b))
}
func reviewID(ctx context.Context, ns, thread, run string) string {
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	return "question_" + reviewKey(account, ns, owner, thread, run)
}

func validReviewText(v string, limit int) bool {
	return v != "" && len(v) <= limit && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
}

func validReviewQuestion(question string, choices []string) bool {
	if !validReviewText(question, 600) || len(choices) == 1 || len(choices) > 6 {
		return false
	}
	seen := map[string]bool{}
	for _, v := range choices {
		k := strings.ToLower(v)
		if !validReviewText(v, 140) || seen[k] {
			return false
		}
		seen[k] = true
	}
	return true
}

// Keep the proposal inside the private response until the owner sends it.
// The ID also binds manual requests to one answer and route namespace.
func (s *graphjinService) prepareReviewDraft(ctx context.Context, req gjagent.Request, resp *gjagent.Response) {
	draft := resp.Review
	resp.Review = nil
	origin := runThreadFrom(ctx)
	if !req.HasReviewDestination() || origin.runID == "" || resp.Approval != nil || resp.Refusal != nil || len(resp.Errors) > 0 ||
		(resp.Status != gjagent.StatusAnswered && resp.Status != gjagent.StatusNeedsClarification) {
		return
	}
	ev := mapFromAny(resp.Evidence)
	if ev["metric_choices"] != nil || ev["metric_suggestions"] != nil {
		return
	}
	p := &gjagent.ReviewProposal{
		ID: reviewID(ctx, req.Namespace, origin.threadID, origin.runID), ChooseTeammate: req.ReviewToMember,
	}
	if draft != nil && resp.Status == gjagent.StatusNeedsClarification && (draft.Route == "" || slices.Contains(req.ReviewRoutes, draft.Route)) && validReviewQuestion(draft.Question, draft.Options) {
		p.Question, p.Options = draft.Question, draft.Options
		// Lead output is a draft. Only scoped evidence can preselect a team.
		if len(req.ReviewRoutes) > 0 {
			s.recommendReview(ctx, req.Namespace, p, s.conf().Agent.Selection.Reviews)
		}
	}
	resp.Review = p
}

// Each change replaces one versioned document. Answer, history and the
// durable continuation intent commit in the same conditional statement.
// Only the explicit projection in reviewView can leave this store.
type humanReview struct {
	Reviewer                                             *reviewRecipient    `json:",omitempty"`
	RoutineSetup                                         *firstRoutineReview `json:",omitempty"`
	RuleShare                                            string              `json:",omitempty"`
	CaseOnly                                             bool                `json:",omitempty"`
	Workflow                                             *workflowCheckpoint `json:",omitempty"`
	Delegation                                           *reviewGrant        `json:",omitempty"`
	ManualOnly                                           bool                `json:",omitempty"`
	Profile, ServicePin                                  string
	TaskID, WatchID, WorkPin                             string
	GoalSeq                                              int
	Ranking                                              string
	ID, Version                                          string
	Account, Namespace, Owner, Thread, Run, Goal         string
	Route, Group, Question                               string
	Options                                              []string
	Status, Claimant, Answer, Decider, Context, Followup string
	Created, Expires, ClaimUntil, RetryAt                time.Time
	Attempt                                              int
	History                                              []reviewEvent
}
type reviewEvent struct {
	Action string    `json:"action"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
	Key    string    `json:"key,omitempty"`
}

func (q *humanReview) addEvent(action, user, key string, now time.Time) {
	q.History = append(q.History, reviewEvent{Action: action, By: safeArtifactIdentity(user, false), At: now, Key: key})
}

func (q humanReview) owned(ctx context.Context) bool {
	user, ok := artifactUserID(ctx)
	account := workAccountID(ctx)
	if q.RoutineSetup != nil && q.RoutineSetup.LocalOwnerCreated != 0 {
		local, _ := localWorkOwner(ctx)
		return ok && local == user && user == q.Owner && q.Account == account && localAccountInstance(ctx) == q.RoutineSetup.LocalOwnerInstance
	}
	return ok && user == q.Owner && q.Account == account
}
func (s *graphjinService) reviewer(ctx context.Context, q humanReview) bool {
	if q.Account != workAccountID(ctx) {
		return false
	}
	if named := q.namedReviewer(); named.ID != "" {
		owner, local := localWorkOwner(ctx)
		if !local || owner != named.ID || owner == q.Owner || workAccountID(ctx) != q.Account {
			return false
		}
		return named.Instance == localAccountInstance(ctx) && s.namedReviewerCurrent(ctx, q)
	}
	r, ok := s.reviewRouteFor(ctx, q.Route)
	return ok && !q.owned(ctx) && r.Group == q.Group && reviewGroup(ctx, r.Group)
}

func humanReviewDDL(kind, schema string) []string {
	table := artifactTableName(kind, schema, "human_reviews")
	ddl := "CREATE TABLE IF NOT EXISTS " + table + ` (
 id VARCHAR(80) PRIMARY KEY, thread_id VARCHAR(128) NOT NULL,
 audience VARCHAR(64) NOT NULL, requester VARCHAR(64) NOT NULL,
 state VARCHAR(32) NOT NULL, version VARCHAR(64) NOT NULL, document TEXT NOT NULL`
	if kind == "mysql" || kind == "mariadb" {
		return []string{ddl + ", INDEX (requester), INDEX (audience,state), INDEX (thread_id), INDEX (state))"}
	}
	return []string{ddl + ")",
		"CREATE INDEX IF NOT EXISTS idx_review_owner ON " + table + " (requester)",
		"CREATE INDEX IF NOT EXISTS idx_review_team ON " + table + " (audience,state)",
		"CREATE INDEX IF NOT EXISTS idx_review_thread ON " + table + " (thread_id)",
		"CREATE INDEX IF NOT EXISTS idx_review_state ON " + table + " (state)"}
}

func (s *graphjinService) saveReview(ctx context.Context, q *humanReview) error {
	db, kind, ok := s.threadDB()
	if !ok || s.conf().artifactSourceReadOnly() {
		return errReviewAccess
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "human_reviews")
	arg := func(i int) string { return taskVerifySQLPlaceholder(kind, i) }
	prev := q.Version
	q.Version = taskRandomHex()
	doc, err := json.Marshal(q)
	if err != nil || len(doc) > 60*1024 {
		return errReviewInput
	}
	audience := q.audienceKey()
	if prev == "" {
		query := fmt.Sprintf("INSERT INTO %s (id,thread_id,audience,requester,state,version,document) VALUES (%s,%s,%s,%s,%s,%s,%s)", table, arg(1), arg(2), arg(3), arg(4), arg(5), arg(6), arg(7))
		_, err = s.internalStoreExec(ctx, db, kind, query, q.ID, q.Thread, audience, reviewKey(q.Account, q.Namespace, q.Owner), q.Status, q.Version, string(doc))
		if err != nil {
			if old, _ := s.loadReview(ctx, q.ID); old != nil {
				return errReviewStale
			}
			return fmt.Errorf("save review: %w", err)
		}
		return nil
	}
	query := fmt.Sprintf("UPDATE %s SET audience=%s,state=%s,version=%s,document=%s WHERE id=%s AND version=%s", table, arg(1), arg(2), arg(3), arg(4), arg(5), arg(6))
	result, err := s.internalStoreExec(ctx, db, kind, query, audience, q.Status, q.Version, string(doc), q.ID, prev)
	if err != nil {
		return fmt.Errorf("update review: %w", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errReviewStale
	}
	return nil
}

func (s *graphjinService) readReviews(ctx context.Context, args string, vars map[string]any) ([]humanReview, error) {
	rows, err := s.internalStoreAllRows(ctx, "human_reviews", args, "id thread_id version state document", vars)
	if err != nil {
		return nil, err
	}
	out := make([]humanReview, 0, len(rows))
	for _, row := range rows {
		var q humanReview
		if json.Unmarshal([]byte(jsonMapString(row, "document")), &q) != nil || q.ID != stringMapValue(row, "id") || q.Thread != stringMapValue(row, "thread_id") || q.Version != stringMapValue(row, "version") || q.Status != stringMapValue(row, "state") {
			return nil, errReviewAccess
		}
		out = append(out, q)
	}
	return out, nil
}

func (s *graphjinService) loadReview(ctx context.Context, id string) (*humanReview, error) {
	rows, err := s.readReviews(ctx, `where: {id: {eq: $id}}`, map[string]any{"id": id})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}
