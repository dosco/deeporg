package serv

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
)

const consoleBootstrapSchemaVersion = "1"

type consoleBootstrapIdentity struct {
	DisplayName string `json:"display_name,omitempty"`
	// UserRef is the caller's owner_ref: rows of the caller's own carry it, so
	// a GUI built on the system roots can tell its rows from shared ones.
	UserRef       string `json:"user_ref,omitempty"`
	Role          string `json:"role"`
	Authenticated bool   `json:"authenticated"`
	// SignIn lists how the console can start a session on a server that
	// only trusts JWTs, offered while the caller has none.
	SignIn *consoleSignIn `json:"sign_in,omitempty"`
	// Session is true when the caller is signed in by the console session
	// cookie, so the console can offer to sign out.
	Session bool `json:"session,omitempty"`
}

type consoleBootstrapScope struct {
	AccountID      int64  `json:"account_id,string,omitempty"`
	AccessRevision string `json:"access_revision,omitempty"`
	Environment    string `json:"environment"`
	Namespace      string `json:"namespace,omitempty"`
}

type consoleBootstrapWorkspace struct {
	ID           string   `json:"id"`
	DefaultPath  string   `json:"default_path"`
	Capabilities []string `json:"capabilities"`
}

type consoleBootstrapResponse struct {
	TeamNames           map[string]string           `json:"team_names,omitempty"`
	AccountDirectory    bool                        `json:"account_directory,omitempty"`
	SchemaVersion       string                      `json:"schema_version"`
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
	// Answers is "agent" when the lead has a configured model and empty otherwise.
	Answers string `json:"answers"`
}

type consoleBootstrapSetup struct {
	NeedsAdmin     bool   `json:"needs_admin"`
	NeedsDatabase  bool   `json:"needs_database"`
	NeedsModel     bool   `json:"needs_model"`
	ConfigRevision string `json:"config_revision,omitempty"`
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
		if s.conversationAllowed(ctx) {
			workspaces[0].Capabilities = append(workspaces[0].Capabilities, "conversations")
		}
		caps := workspaces[0].Capabilities
		if identity, ok := artifactUserID(ctx); ok && identity != "" && !isAgentCaller(ctx) &&
			s.nativeSystemRootAccess(ctx, pulseRoot, systemActionRead) &&
			(s.pulseReviewsAvailable(ctx) || len(s.pulseSources(ctx, s.pulseNamespace(ctx, ns))) > 0) {
			workspaces[0].Capabilities = append(caps, "pulse")
			workspaces[0].DefaultPath = "/user/pulse"
			if s.canDiscoverDecisionHistory(ctx) {
				workspaces[0].Capabilities = append(workspaces[0].Capabilities, approvalsRootTable)
			}
		}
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
			identity.SignIn = s.consoleSignInMethods()
		}
		scope := consoleBootstrapScope{Environment: effectiveMode(s.conf())}
		if account, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok {
			scope.AccountID = account.ID
			identity.UserRef = safeArtifactIdentity(account.owner(), false)
			dataRole := ""
			if gj := s.gj(); gj != nil {
				dataRole, _ = gj.DiscoveryRole(ctx)
			}
			scope.AccessRevision = hashString(workspaceScope(ctx).version + "\x00" + s.conf().storeVersion + "\x00" + dataRole)
		}
		if ns != nil {
			scope.Namespace = *ns
		}

		var setup *consoleBootstrapSetup
		if needsAdmin, needsDatabase, needsModel := s.setupNeedsAdmin(r.Context()), s.setupNeedsDatabase(), s.setupNeedsModel(); needsAdmin || needsDatabase || needsModel {
			setup = &consoleBootstrapSetup{NeedsAdmin: needsAdmin, NeedsDatabase: needsDatabase, NeedsModel: needsModel, SampleData: s.storeBacked() && s.sampleData != nil}
			if s.storeBacked() && s.callerIsAdmin(ctx) {
				setup.ConfigRevision = s.conf().storeVersion
			}
		}

		var manage *consoleBootstrapManage
		if s.accounts != nil && s.callerIsAdmin(ctx) {
			manage = &consoleBootstrapManage{StoreBacked: s.storeBacked()}
		}
		var connect *consoleBootstrapConnect
		if s.accountOAuth != nil && identity.Authenticated {
			connect = &consoleBootstrapConnect{MCPURL: s.conf().mcpOAuthResource(r)}
			if s.conf().Agent.APIKeyConfigured() {
				connect.Answers = "agent"
			}
		}

		if !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, http.StatusConflict, "account access changed; reload the account")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(consoleBootstrapResponse{
			SchemaVersion:       consoleBootstrapSchemaVersion,
			TeamNames:           workspaceTeamNames(ctx),
			AccountDirectory:    ns == nil && s.workspaceDirectory != nil,
			Identity:            identity,
			Scope:               scope,
			Workspaces:          workspaces,
			Features:            features,
			MRRGuide:            ns == nil && s.mrrGuideEnabled(),
			FirstRoutine:        ns == nil && auth.IsAuth(ctx) && s.canSetUpFirstRoutine(ctx),
			RoutineTeamDelivery: ns == nil && auth.IsAuth(ctx) && s.canUseTeamReports(ctx),
			Setup:               setup,
			Connect:             connect,
			Manage:              manage,
		})
	})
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
