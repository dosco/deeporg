package serv

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/dosco/graphjin/auth/v3"
	"github.com/dosco/graphjin/core/v3"
	"github.com/dosco/graphjin/core/v3/featurecap"
)

const consoleBootstrapSchemaVersion = "1"

type consoleBootstrapIdentity struct {
	DisplayName string `json:"display_name,omitempty"`
	// UserRef is the caller's owner_ref: rows of the caller's own carry it, so
	// a GUI built on the system roots can tell its rows from shared ones.
	UserRef       string `json:"user_ref,omitempty"`
	Role          string `json:"role"`
	Authenticated bool   `json:"authenticated"`
	// Suggested is a development identity the console may adopt when the
	// browser has none. Advisory only: every authorization decision is still
	// made from the request's own credentials.
	Suggested *consoleSuggestedIdentity `json:"suggested,omitempty"`
	// SignIn lists how the console can start a session on a server that
	// only trusts JWTs, offered while the caller has none.
	SignIn *consoleSignIn `json:"sign_in,omitempty"`
	// Session is true when the caller is signed in by the console session
	// cookie, so the console can offer to sign out.
	Session bool `json:"session,omitempty"`
}

type consoleSuggestedIdentity struct {
	UserID    string `json:"user_id"`
	Role      string `json:"role,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type consoleBootstrapScope struct {
	AccountID   int64  `json:"account_id,string,omitempty"`
	Environment string `json:"environment"`
	Namespace   string `json:"namespace,omitempty"`
}

type consoleBootstrapWorkspace struct {
	ID           string   `json:"id"`
	DefaultPath  string   `json:"default_path"`
	Capabilities []string `json:"capabilities"`
}

type consoleBootstrapResponse struct {
	AccountDirectory bool   `json:"account_directory,omitempty"`
	SchemaVersion    string `json:"schema_version"`
	// Service is "api" on an API service, where the console is a place to
	// try queries and nothing else. It is empty on an agent server.
	Service             string                      `json:"service,omitempty"`
	Identity            consoleBootstrapIdentity    `json:"identity"`
	Scope               consoleBootstrapScope       `json:"scope"`
	Workspaces          []consoleBootstrapWorkspace `json:"workspaces"`
	Features            []string                    `json:"features"`
	MRRGuide            bool                        `json:"mrr_guide,omitempty"`
	FirstRoutine        bool                        `json:"first_routine,omitempty"`
	RoutineTeamDelivery bool                        `json:"routine_team_delivery,omitempty"`
	// Setup is present while a first-run step is still to be done, so the
	// console can open on it.
	Setup *consoleBootstrapSetup `json:"setup,omitempty"`
	// Connect is present when a signed-in person can connect their own
	// agent, such as Claude Code, by signing in with their account.
	Connect *consoleBootstrapConnect `json:"connect,omitempty"`
	// Manage is present for an admin on a server that holds accounts: they
	// can invite people and, on an install set up from the setup page,
	// connect databases and change the model.
	Manage *consoleBootstrapManage `json:"manage,omitempty"`
}

type consoleBootstrapManage struct {
	StoreBacked bool `json:"store_backed"`
}

type consoleBootstrapConnect struct {
	// MCPURL is the address to give the agent.
	MCPURL string `json:"mcp_url"`
	// Answers says how a connected agent gets answers from the data:
	// "agent" when it asks the built-in agent, "queries" when it runs
	// queries itself, and empty when it can do neither yet.
	Answers string `json:"answers"`
}

type consoleBootstrapSetup struct {
	NeedsAdmin    bool `json:"needs_admin"`
	NeedsDatabase bool `json:"needs_database"`
	NeedsModel    bool `json:"needs_model"`
	// SampleData is true when the database step can load sample data.
	SampleData bool `json:"sample_data"`
}

// ConsoleBootstrap exposes only the caller-safe information needed to choose
// the console workspace and navigation. It is advisory UI metadata; GraphJin's
// normal root and action authorization remains authoritative for every request.
func (s *HttpService) ConsoleBootstrap(ah auth.HandlerFunc) http.Handler {
	return s.consoleBootstrapHandler(nil, ah)
}

// ConsoleBootstrapWithNS is the namespaced console bootstrap endpoint.
func (s *HttpService) ConsoleBootstrapWithNS(ah auth.HandlerFunc, ns string) http.Handler {
	return s.consoleBootstrapHandler(&ns, ah)
}

func (s *HttpService) consoleBootstrapHandler(ns *string, ah auth.HandlerFunc) http.Handler {
	// Before sign-in the console needs the setup state and available login
	// methods. Still resolve any supplied identity to scope the response.
	return apiV1HandlerWithAuthOptions(s, s.apiV1ConsoleBootstrap(ns), ah, auth.Options{})
}

func (s1 *HttpService) apiV1ConsoleBootstrap(ns *string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		role := runtimeRoleClass(ctx)
		roots := consoleReadableRoots(s.conf(), role)
		features := consoleEnabledFeatures(s.conf())
		workspaces := []consoleBootstrapWorkspace{{
			ID:           "user",
			DefaultPath:  "/user/agent",
			Capabilities: consoleWorkspaceCapabilities(roots, features, "user"),
		}}
		if consoleAdminWorkspaceAvailable(roots, features) {
			workspaces = append(workspaces, consoleBootstrapWorkspace{
				ID:           "admin",
				DefaultPath:  "/admin/runtime",
				Capabilities: consoleWorkspaceCapabilities(roots, features, "admin"),
			})
		}
		if consoleAdminWorkspaceAvailable(roots, features) && evalReportsDirectoryAvailable(s.conf()) {
			workspaces = append(workspaces, consoleBootstrapWorkspace{
				ID:           "trainer",
				DefaultPath:  "/trainer/reports",
				Capabilities: []string{evalReportsCapability},
			})
		}

		service := ""
		if s.conf().Core.IsAPIService() {
			// No agent, catalog or control plane here: the console offers
			// the Workbench and the API reference.
			service = "api"
			workspaces = []consoleBootstrapWorkspace{{
				ID:           "admin",
				DefaultPath:  "/admin/workbench",
				Capabilities: []string{},
			}}
		}

		identity := consoleBootstrapIdentity{
			Role:          role,
			Authenticated: ctx.Value(core.UserIDKey) != nil,
		}
		if userID := ctx.Value(core.UserIDKey); userID != nil {
			identity.DisplayName = fmt.Sprint(userID)
			identity.UserRef = safeArtifactIdentity(fmt.Sprint(userID), false)
			if name := auth.UserName(ctx); name != "" {
				identity.DisplayName = name
			}
			identity.Session = consoleSessionsEnabled(s.conf()) && usesConsoleSession(r)
		} else {
			identity.Suggested = s.consoleSuggestedIdentity()
			identity.SignIn = s.consoleSignInMethods()
		}
		scope := consoleBootstrapScope{Environment: effectiveMode(s.conf())}
		if account, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok {
			scope.AccountID = account.ID
		}
		if ns != nil {
			scope.Namespace = *ns
		}

		var setup *consoleBootstrapSetup
		if needsAdmin, needsDatabase, needsModel := s.setupNeedsAdmin(r.Context()), s.setupNeedsDatabase(), s.setupNeedsModel(); needsAdmin || needsDatabase || needsModel {
			setup = &consoleBootstrapSetup{NeedsAdmin: needsAdmin, NeedsDatabase: needsDatabase, NeedsModel: needsModel, SampleData: s.storeBacked() && s.sampleData != nil}
		}

		var manage *consoleBootstrapManage
		if s.accounts != nil && s.callerIsAdmin(ctx) {
			manage = &consoleBootstrapManage{StoreBacked: s.storeBacked()}
		}
		var connect *consoleBootstrapConnect
		if s.accountOAuth != nil && identity.Authenticated {
			connect = &consoleBootstrapConnect{MCPURL: s.conf().mcpOAuthResource(r)}
			switch {
			case s.conf().agentEnabled() && s.conf().Agent.APIKeyConfigured():
				connect.Answers = "agent"
			case s.conf().MCP.AllowRawQueries:
				connect.Answers = "queries"
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(consoleBootstrapResponse{
			SchemaVersion:       consoleBootstrapSchemaVersion,
			AccountDirectory:    ns == nil && s.workspaceDirectory != nil,
			Service:             service,
			Identity:            identity,
			Scope:               scope,
			Workspaces:          workspaces,
			Features:            features,
			MRRGuide:            ns == nil && !managedWorkspaceScope(workAccountID(ctx)) && s.mrrGuideEnabled(),
			FirstRoutine:        ns == nil && auth.IsAuth(ctx) && s.canSetUpFirstRoutine(ctx),
			RoutineTeamDelivery: ns == nil && auth.IsAuth(ctx) && s.canUseTeamReports(ctx),
			Setup:               setup,
			Connect:             connect,
			Manage:              manage,
		})
	})
}

// consoleSuggestedIdentity offers the operator identity this service seeds work
// under, so a zero-configuration console starts inside the owner scope that
// already has content instead of an empty one.
//
// It is offered only where the console could actually use it: header-trusting
// development auth. Under JWT or in production the headers would be ignored, so
// suggesting an identity there would be advertising something that cannot work.
func (s *graphjinService) consoleSuggestedIdentity() *consoleSuggestedIdentity {
	seed := s.operatorSeed
	if seed == nil || strings.TrimSpace(seed.UserID) == "" {
		return nil
	}
	if s.conf() == nil || s.conf().Serv.Production || !s.conf().Auth.Development {
		return nil
	}
	return &consoleSuggestedIdentity{
		UserID:    seed.UserID,
		Role:      seed.consoleSeedRole(),
		AccountID: seed.AccountID,
		Reason:    "development operator this service seeds standing questions under",
	}
}

func consoleReadableRoots(conf *Config, role string) []string {
	roots := registeredSystemRoots(conf)
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if systemRootAllowed(conf, root, systemActionRead, role) {
			out = append(out, root)
		}
	}
	sort.Strings(out)
	return out
}

func consoleEnabledFeatures(conf *Config) []string {
	if conf == nil {
		return nil
	}
	features := make([]string, 0)
	for _, definition := range featurecap.SortedDefinitions() {
		if conf.effectiveFeatureCapability(definition.Kind, definition.Key) {
			features = append(features, definition.Kind+":"+definition.Key)
		}
	}
	return features
}

func consoleAdminWorkspaceAvailable(roots, features []string) bool {
	for _, root := range roots {
		switch root {
		case "gj_runtime", "gj_security", "gj_config":
			return true
		}
	}
	for _, feature := range features {
		if feature == featurecap.KindSystem+":"+featurecap.KeyDevToolsRead ||
			feature == featurecap.KindSystem+":"+featurecap.KeyRawGraphQLQuery {
			return true
		}
	}
	return false
}

func consoleWorkspaceCapabilities(roots, features []string, workspace string) []string {
	allowedRoots := map[string]bool{}
	switch strings.ToLower(workspace) {
	case "user":
		for _, root := range []string{"gj_artifacts", "gj_watch", "gj_watch_event", "gj_task", "gj_task_entry", notificationsRootTable, reviewsRootTable} {
			allowedRoots[root] = true
		}
	default:
		for _, root := range []string{"gj_catalog", "gj_runtime", "gj_security", "gj_config", "gj_workflow", "gj_workflow_execution"} {
			allowedRoots[root] = true
		}
	}
	out := make([]string, 0, len(roots)+len(features)+1)
	if workspace == "user" {
		out = append(out, "agent.status")
	}
	for _, root := range roots {
		if allowedRoots[root] {
			out = append(out, root)
		}
	}
	if workspace == "admin" {
		out = append(out, features...)
	}
	sort.Strings(out)
	return out
}
