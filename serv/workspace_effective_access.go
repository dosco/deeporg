package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	routeMyAccess      = "/api/v1/access/me"
	routeExplainAccess = "/api/v1/access/explain"
)

var (
	errAccessResourceUnavailable = errors.New("resource is unavailable")
	errAccessInspection          = errors.New("access could not be verified")
)

type effectiveSourceAccess struct {
	Name          string `json:"name"`
	WriteEligible bool   `json:"write_eligible"`
}

type effectiveTeamAccess struct {
	Name string `json:"name"`
	workspaceTeamRights
}

type myWorkspaceAccess struct {
	Membership      string                  `json:"membership_id"`
	Role            string                  `json:"account_role"`
	Profile         string                  `json:"profile,omitempty"`
	RoleUnavailable bool                    `json:"data_role_unavailable,omitempty"`
	Sources         []effectiveSourceAccess `json:"sources"`
	Teams           []effectiveTeamAccess   `json:"teams"`
	Temporary       []temporaryWatchAccess  `json:"temporary_work,omitempty"`
	MoreWork        bool                    `json:"more_temporary_work,omitempty"`
	CanPauseWork    bool                    `json:"can_pause_work,omitempty"`
}

type temporaryWatchAccess struct {
	Clock  bool   `json:"clock,omitempty"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Until  string `json:"expires_at"`
	Active bool   `json:"active"`
	Cron   string `json:"cron,omitempty"`
	Zone   string `json:"timezone,omitempty"`
}

func (s *graphjinService) myWorkspaceAccess(ctx context.Context, member workspaceMembership) (myWorkspaceAccess, error) {
	view := myWorkspaceAccess{
		Membership: member.owner(), Role: member.Role,
		Sources: []effectiveSourceAccess{}, Teams: []effectiveTeamAccess{},
	}
	scope := workspaceScope(ctx)
	if scope.membership != member.owner() || !core.SourceAccessStillCurrent(ctx) {
		return view, errWorkspacePolicyConflict
	}
	profile, err := activeLabel(ctx)
	if err != nil {
		return view, errAccessInspection
	}
	view.Profile = profile.label.Name
	runtime := s.runtime()
	if scope.role == workspaceIdentityRole && len(scope.sources) != 0 {
		if runtime.gj == nil {
			return view, errAccessInspection
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ok, err := runtime.gj.RequestDataRoleAvailable(check)
		if err != nil {
			return view, errAccessInspection
		}
		view.RoleUnavailable = !ok
	}
	if !view.RoleUnavailable {
		for name, write := range scope.sources {
			if source, ok := runtime.conf.Core.SourceByName(name); ok {
				view.Sources = append(view.Sources, effectiveSourceAccess{name, write && !source.ReadOnly})
			}
		}
	}
	slices.SortFunc(view.Sources, func(a, b effectiveSourceAccess) int {
		return strings.Compare(a.Name, b.Name)
	})
	teams, err := s.workspaceDirectory.callerTeams(ctx, member)
	if err != nil {
		return view, errAccessInspection
	}
	for _, team := range teams {
		if rights, ok := team.Members[member.owner()]; ok {
			view.Teams = append(view.Teams, effectiveTeamAccess{team.Name, rights})
		}
	}
	if _, _, _, _, ok := s.watchDB(); ok && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionRead) {
		const limit = 20
		rows, err := s.internalStoreRows(ctx, s.storeQuery("watches", "id name lifecycle lease_expires_at enabled status approval schedule_cron schedule_tz evidence_json delivery_json").
			Where(workOwnerScope(ctx, member.owner()), gql.Eq("lifecycle", "ephemeral"), gql.Gt("lease_expires_at", formatWatchFireTime(time.Now()))).
			OrderBy(gql.Asc("lease_expires_at"), gql.Asc("id")).Limit(limit+1))
		if err != nil {
			return view, errAccessInspection
		}
		view.MoreWork = len(rows) > limit
		view.CanPauseWork = len(rows) != 0 && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionUpdate)
		for _, row := range rows[:min(limit, len(rows))] {
			view.Temporary = append(view.Temporary, temporaryWatchAccess{
				Clock: permissionClock(row), ID: stringMapValue(row, "id"), Name: stringMapValue(row, "name"),
				Until: stringMapValue(row, "lease_expires_at"), Active: watchRowRunnable(row),
				Cron: stringMapValue(row, "schedule_cron"), Zone: stringMapValue(row, "schedule_tz"),
			})
		}
	}
	if !core.SourceAccessStillCurrent(ctx) || s.runtime().gj != runtime.gj {
		return view, errWorkspacePolicyConflict
	}
	return view, nil
}

type rowAccessQuestion struct {
	Action   string `json:"action"`
	Database string `json:"database"`
	Table    string `json:"table"`
	ID       string `json:"id"`
}

func (in rowAccessQuestion) valid() bool {
	return (in.Action == "update" || in.Action == "delete") &&
		in.Database != "" && len(in.Database) <= 128 &&
		in.Table != "" && len(in.Table) <= 256 &&
		in.ID != "" && len(in.ID) <= 256
}

type rowAccessAnswer struct {
	Status           string   `json:"status"`
	Evidence         string   `json:"evidence"`
	Fields           []string `json:"fields,omitempty"`
	Reasons          []string `json:"reasons"`
	RevisionRequired bool     `json:"revision_required,omitempty"`
}

func (s *graphjinService) explainWorkspaceRow(ctx context.Context, in rowAccessQuestion) (rowAccessAnswer, error) {
	out := rowAccessAnswer{Status: "denied", Evidence: "row"}
	runtime := s.runtime()
	if runtime.gj == nil {
		return out, errAccessInspection
	}
	if !core.SourceAccessAllowed(ctx, in.Database, false) {
		return out, errAccessResourceUnavailable
	}
	source, ok := runtime.conf.Core.SourceByName(in.Database)
	if !ok || source.Kind != "database" {
		return out, errAccessResourceUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	queryCtx, err := core.WithDatabaseCallBudget(core.WithSourceUsage(ctx, nil), 32)
	if err != nil {
		return out, errAccessInspection
	}
	engine := runtime.gj
	schema, err := engine.GetTableSchemaFor(queryCtx, source.Name, in.Table)
	if err != nil {
		if !core.SourceAccessStillCurrent(ctx) {
			return out, errWorkspacePolicyConflict
		}
		return out, errAccessResourceUnavailable
	}
	if schema.Type != "" || schema.PrimaryKey == "" || len(schema.PrimaryKeys) != 0 {
		return rowAccessAnswer{Status: "unknown", Evidence: "schema", Reasons: []string{"row_check_unsupported"}}, nil
	}
	result, err := gql.From(schema.Name).Schema(schema.Schema).Database(schema.Database).
		ByID(gql.Bind(in.ID)).Select(schema.PrimaryKey).Fresh().Contract().Run(queryCtx, engine)
	if !core.SourceAccessStillCurrent(ctx) || s.runtime().gj != engine {
		return out, errWorkspacePolicyConflict
	}
	if err != nil || result == nil || len(result.Errors) != 0 || result.Extensions == nil || result.Extensions.Contract == nil {
		return out, errAccessInspection
	}
	contract := result.Extensions.Contract
	permission := contract.Permissions
	if !permission.Visible {
		return out, errAccessResourceUnavailable
	}
	if source.ReadOnly || !core.SourceAccessAllowed(ctx, source.Name, true) {
		out.Reasons = []string{"source_read_only"}
		return out, nil
	}
	if in.Action == "delete" && permission.Delete {
		out.Status, out.Reasons = "allowed", []string{"row_delete_permitted"}
		return out, nil
	}
	if in.Action == "update" && permission.Update {
		for _, col := range schema.Columns {
			if slices.Contains(permission.EditableFields, col.Name) {
				out.Fields = append(out.Fields, col.Name)
			}
		}
		if len(out.Fields) == 0 {
			return rowAccessAnswer{Status: "unknown", Evidence: "row", Reasons: []string{"no_visible_editable_fields"}}, nil
		}
		out.Status, out.Reasons = "allowed", []string{"row_update_permitted"}
		out.RevisionRequired = contract.RevisionRequired
		return out, nil
	}
	out.Reasons = []string{"row_write_restricted"}
	return out, nil
}

func (s1 *HttpService) workspaceEffectiveAccessHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := r.Context()
		requested, _ := ctx.Value(workspaceRequestedKey{}).(int64)
		member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		if !ok || requested == 0 || requested != member.ID || s.workspaceDirectory == nil {
			workspaceError(w, http.StatusNotFound, "account is unavailable")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		var view any
		var err error
		switch r.URL.Path {
		case routeMyAccess:
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				workspaceError(w, http.StatusMethodNotAllowed, "use GET to view your access")
				return
			}
			view, err = s.myWorkspaceAccess(ctx, member)
		case routeCheckRead:
			if r.Method != http.MethodPost || !consoleSameOrigin(r) {
				workspaceError(w, http.StatusMethodNotAllowed, "use POST to verify a read")
				return
			}
			var in struct {
				Source string
				Table  string
			}
			if !decodeSetupJSONLimit(w, r, &in, 4096) {
				return
			}
			if in.Source == "" || len(in.Source) > 128 || len(in.Table) > 256 {
				workspaceError(w, http.StatusBadRequest, "select a database source and optional table")
				return
			}
			view, err = s.checkWorkspaceRead(ctx, in.Source, in.Table)
		case routeExplainAccess:
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				workspaceError(w, http.StatusMethodNotAllowed, "use POST to check an operation")
				return
			}
			if !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
				return
			}
			var in rowAccessQuestion
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !in.valid() {
				workspaceError(w, http.StatusBadRequest, "provide a database, table, record ID and supported action")
				return
			}
			view, err = s.explainWorkspaceRow(ctx, in)
		}
		switch {
		case err == nil:
			writeJSONStatus(w, http.StatusOK, view)
		case errors.Is(err, errWorkspacePolicyConflict):
			workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		case errors.Is(err, errAccessResourceUnavailable):
			workspaceError(w, http.StatusNotFound, errAccessResourceUnavailable.Error())
		default:
			workspaceError(w, http.StatusServiceUnavailable, errAccessInspection.Error())
		}
	}), ah)
}
