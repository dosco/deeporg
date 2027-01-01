package serv

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

var (
	usageCol = storecols.WorkspaceAccessUsage
	usageDay = mustStoreRows(insertColumns(usageCol.Table, usageCol.AccountID, usageCol.MembershipID, usageCol.SourceName, usageCol.ScopeID, usageCol.Action, usageCol.ObservedDay).
			IgnoreConflict(usageCol.AccountID, usageCol.MembershipID, usageCol.ScopeID, usageCol.SourceName, usageCol.Action, usageCol.ObservedDay))
	usagePrune = mustStoreRows(gql.Rows(usageCol).Where(gql.Match(usageCol.AccountID, "eq", gql.Param("v1")),
		gql.Match(usageCol.ObservedDay, "lt", gql.Param("v2"))).Delete())
)

type standingUsage struct {
	User          int64           `json:"user_id,string"`
	Membership    string          `json:"membership_id"`
	Source        string          `json:"source"`
	Kind          string          `json:"kind"`
	Current       bool            `json:"current"`
	WriteEligible bool            `json:"write_eligible"`
	Read          string          `json:"read,omitempty"`
	Write         string          `json:"write,omitempty"`
	Activity      []usageActivity `json:"activity,omitempty"`
}

type usageActivity struct {
	Actor  string `json:"actor"`
	Via    string `json:"via"`
	Cached bool   `json:"cached,omitempty"`
	Read   string `json:"read,omitempty"`
	Write  string `json:"write,omitempty"`
}

type usagePathKey struct{}
type usageActorKey struct{}

func withUsagePath(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, usagePathKey{}, path)
}

// The membership always comes from the authenticated scope. A bot profile
// and a service identity are separate dimensions, never substitute user IDs.
// Hash private identifiers per account. No tool, URL, prompt or field names.
func usageActor(ctx context.Context, m workspaceMembership, bot string) string {
	if actor, _ := ctx.Value(usageActorKey{}).(string); actor != "" {
		return actor
	}
	if bot == "" {
		bot = cmp.Or(runThreadProfile(ctx), runOriginFrom(ctx).Profile)
	}
	if workspaceScope(ctx).serviceIdentity {
		user, _ := ctx.Value(core.UserIDKey).(string)
		return "Service " + documentHash(m.ID, user, bot)[:12]
	}
	if bot != "" {
		return "Bot " + documentHash(m.ID, bot)[:12]
	}
	if isAgentCaller(ctx) {
		return "Assistant"
	}
	return "Person"
}

// Keep the proposal's actor when the owner decides later. This value is
// only for attribution. It must never set an execution profile or identity.
func withApprovalUsage(ctx context.Context, row map[string]any) context.Context {
	details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
	actor := stringMapValue(details, "usage_actor")
	if actor == "" {
		if m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok {
			actor = usageActor(ctx, m, stringMapValue(row, "profile"))
		}
	}
	return context.WithValue(withUsagePath(ctx, "approval"), usageActorKey{}, actor)
}

func (s *graphjinService) observeSourceUsage(ctx context.Context, uses []core.SourceUse) {
	path, _ := ctx.Value(usagePathKey{}).(string)
	origin := runOriginFrom(ctx)
	if path == "" {
		switch {
		case origin.Origin == approvalOriginRoutine || origin.Origin == approvalOriginContinuation || origin.WatchID != "":
			path = "schedule"
		case isAgentCaller(ctx) || origin.Profile != "":
			path = "agent"
		default:
			path = "api"
		}
	}
	for _, use := range uses {
		if core.SourceAccessAllowed(ctx, use.Source, use.Write) {
			s.recordWorkspaceUsage(ctx, path, "", use)
		}
	}
}

// Channel and cache state are encoded with the action in a bounded private
// vocabulary. Scope identifies the actor across unrelated policy revisions.
// Aggregate at ingestion, so a thousand deliveries on one day need one row.
func (s *graphjinService) recordWorkspaceUsage(ctx context.Context, path, bot string, use core.SourceUse) {
	if s == nil || s.workspaceDirectory == nil || ctx.Value(auditDryRunKey{}) != nil || use.Source == "" || len(use.Source) > 191 {
		return
	}
	d := s.workspaceDirectory
	days := min(365, s.conf().AccessUsageDays)
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	scope := workspaceScope(ctx)
	if days <= 0 || !ok || m.ID <= 0 || m.MembershipID <= 0 || scope.version == "" || scope.membership != m.owner() {
		return
	}
	actor := usageActor(ctx, m, bot)
	action := "read/"
	if use.Write {
		action = "write/"
	}
	action += path
	if use.Cached {
		action += "/hit"
	}
	day := time.Now().Unix() / 86400
	// The result or effect is already final. Only retry the idempotent fact,
	// even if a client disconnected while a transaction was committing.
	logCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := storeWithBusyRetry(logCtx, d.dbType, func() (sql.Result, error) {
		return d.statement(usageDay).Exec(logCtx, d.db, m.ID, m.MembershipID, use.Source, actor, action, day)
	})
	if err != nil {
		d.usageGap.Store(m.ID, day)
		return
	}
	cutoff := day - int64(days) + 1
	if last, _ := d.usagePruned.Load(m.ID); last != cutoff {
		if _, err := d.statement(usagePrune).Exec(logCtx, d.db, m.ID, cutoff); err == nil {
			d.usagePruned.Store(m.ID, cutoff)
		}
	}
}

func (s *graphjinService) observeConnector(ctx context.Context, v extensionView, bot string, write bool) {
	source := "Connector " + documentHash(workAccountID(ctx), v.ID)[:12]
	if v.Scope == "personal" {
		source = "Personal connector"
	}
	s.recordWorkspaceUsage(ctx, "connector", bot, core.SourceUse{Source: source, Write: write})
}

func usageKind(path string) string {
	switch path {
	case "connector", "temporary", "shared", "file", "capture":
		return path
	default:
		return "source"
	}
}

func (s *graphjinService) addStandingUsage(ctx context.Context, account int64, policy workspacePolicy, members []workspaceMember, out *workspaceStandingReview) {
	d := s.workspaceDirectory
	out.UsageDays = min(90, s.conf().AccessUsageDays)
	out.UsageCoverage = "disabled"
	if out.UsageDays <= 0 || len(members) == 0 {
		return
	}
	out.UsageCoverage = "observed"
	today := time.Now().Unix() / 86400
	cutoff := today - int64(out.UsageDays) + 1
	if gap, ok := d.usageGap.Load(account); ok && gap.(int64) >= cutoff {
		out.UsageCoverage = "partial"
	}
	args := []any{account, cutoff, today}
	var terms []gql.Argument
	byKey := map[[3]string]int{}
	users := map[string]int64{}
	row := func(member, source, kind string) *standingUsage {
		key := [3]string{member, source, kind}
		if i, ok := byKey[key]; ok {
			return &out.Usage[i]
		}
		byKey[key] = len(out.Usage)
		out.Usage = append(out.Usage, standingUsage{User: users[member], Membership: member, Source: source, Kind: kind})
		return &out.Usage[len(out.Usage)-1]
	}
	for _, m := range members {
		id, _ := positiveWorkspaceID(m.ID)
		users[m.ID] = m.UserID
		args = append(args, id)
		terms = append(terms, gql.Match(usageCol.MembershipID, "eq", gql.Param("v"+strconv.Itoa(len(args)))))
		label := policy.label(m.ID)
		if !s.validAccessRole(label.Role) {
			continue
		}
		for source, write := range policy.labelSources(label) {
			src, ok := s.conf().Core.SourceByName(source)
			if !ok {
				continue
			}
			r := row(m.ID, source, "source")
			r.Current, r.WriteEligible = true, write && !src.ReadOnly
		}
	}
	doc, err := gql.Rows(usageCol).Where(gql.Match(usageCol.AccountID, "eq", gql.Param("v1")),
		gql.Match(usageCol.ObservedDay, "gte", gql.Param("v2")), gql.Match(usageCol.ObservedDay, "lte", gql.Param("v3")), gql.AnyOf(terms...)).
		GroupBy("membership_id", "source_name", "scope_id", "action").Select(usageCol.MembershipID, usageCol.SourceName, usageCol.ScopeID, usageCol.Action,
		rowExpression("latest", gql.Object(gql.Arg("max", "observed_day")))).Build()
	if err == nil {
		_, err = accessRows(ctx, d.db, d.statement(doc), func(r *sql.Rows) (struct{}, error) {
			var member, source, actor, action string
			var day int64
			if err := r.Scan(&member, &source, &actor, &action, &day); err != nil {
				return struct{}{}, err
			}
			mode, channel, ok := strings.Cut(action, "/")
			if !ok || (mode != "write" && mode != "read") {
				return struct{}{}, nil
			}
			path, cached := strings.CutSuffix(channel, "/hit")
			kind := usageKind(path)
			if kind == "source" && sourceLimit(policy.SourceCeiling, source) == workspaceSourceExcluded {
				source = "Former source " + documentHash(account, source)[:12]
			}
			entry := row(member, source, kind)
			i := slices.IndexFunc(entry.Activity, func(a usageActivity) bool { return a.Actor == actor && a.Via == path && a.Cached == cached })
			if i < 0 {
				i = len(entry.Activity)
				entry.Activity = append(entry.Activity, usageActivity{Actor: actor, Via: path, Cached: cached})
			}
			date := time.Unix(day*86400, 0).UTC().Format(time.DateOnly)
			if mode == "write" {
				entry.Write = max(entry.Write, date)
				entry.Activity[i].Write = date
			} else {
				entry.Read = max(entry.Read, date)
				entry.Activity[i].Read = date
			}
			return struct{}{}, nil
		}, args...)
	}
	if err != nil {
		out.UsageCoverage = "unavailable"
		out.Usage = nil
		return
	}
	for _, r := range out.Usage {
		slices.SortFunc(r.Activity, func(a, b usageActivity) int {
			return cmp.Or(cmp.Compare(a.Actor, b.Actor), cmp.Compare(a.Via, b.Via), cmp.Compare(strconv.FormatBool(a.Cached), strconv.FormatBool(b.Cached)))
		})
	}
	slices.SortFunc(out.Usage, func(a, b standingUsage) int {
		return cmp.Or(cmp.Compare(a.User, b.User), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Kind, b.Kind))
	})
}

func (s *graphjinService) observeDocument(ctx context.Context, view documentView, frozen bool) {
	if s.conf().AccessUsageDays <= 0 {
		return
	}
	seen := map[core.SourceUse]bool{}
	for id, result := range view.Snapshot.Results {
		if len(result.Rows) == 0 {
			continue
		}
		_, cached := view.Snapshot.CachedAt[id]
		use := core.SourceUse{Source: result.Source, Cached: cached || frozen}
		if seen[use] {
			continue
		}
		seen[use] = true
		path := "document"
		if frozen {
			path = "capture"
		}
		s.recordWorkspaceUsage(ctx, path, "", use)
	}
}
