package serv

import (
	"net/http"

	"github.com/dosco/graphjin/auth/v4"
)

const (
	routeGraphQL           = "/api/v1/graphql"
	routeConsoleEvents     = "/api/v1/console/events"
	routeCompletion        = "/api/v1/graphql/complete"
	routeAgent             = "/api/v1/agent"
	routeAgentStatus       = "/api/v1/agent/status"
	routeAgentRuns         = "/api/v1/agent/runs/"
	routeAgentProfiles     = "/api/v1/agent/profiles"
	routeAgentApprovals    = "/api/v1/agent/approvals"
	routeAgentFeedback     = "/api/v1/agent/feedback"
	routeAgentDocuments    = "/api/v1/agent/documents"
	routeAgentMetrics      = "/api/v1/agent/metrics"
	routeAgentExperience   = "/api/v1/agent/experience"
	routeNotifications     = "/api/v1/notifications"
	routeAgentReliability  = "/api/v1/agent/reliability"
	routeConsoleBootstrap  = "/api/v1/console/bootstrap"
	routeEvalReports       = "/api/v1/eval/reports"
	routeEvalScore         = "/api/v1/eval/score"
	routeEvalReportsPrefix = "/api/v1/eval/reports/"
	routeREST              = "/api/v1/rest/"

	routeWatches     = "/api/v1/watches"
	routeWatchEvents = "/api/v1/watch-events"
	routeOpenAPI     = "/api/v1/openapi.json"
	routeMCP         = "/api/v1/mcp"
	routeCLI         = "/api/v1/cli"

	healthRoute = "/health"
)

type Mux interface {
	Handle(string, http.Handler)
	ServeHTTP(http.ResponseWriter, *http.Request)
}

// routesHandler is the main handler for all routes
func routesHandler(s1 *HttpService, mux Mux, ns *string) (http.Handler, error) {
	return serviceRoutes(s1, mux, ns, false)
}

func serviceRoutes(s1 *HttpService, mux Mux, ns *string, dataAgentEvaluation bool) (http.Handler, error) {
	s := s1.Load().(*graphjinService)

	// Healthcheck API
	mux.Handle(healthRoute, healthCheckHandler(s1))
	if ns == nil && s.dispatch != nil && len(s.dispatch.secret) > 0 {
		mux.Handle(taskDispatchPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s1.Load().(*graphjinService).taskDispatchHTTP(w, r) }))
	}

	if ns == nil && s.scheduler.config.http {
		mux.Handle(schedulerTickPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s1.Load().(*graphjinService).schedulerTickHTTP(w, r) }))
	}

	// Skip GraphQL/REST/OpenAPI/WebUI in MCP-only mode.
	if !s.conf().MCP.Only {
		ah, err := auth.NewAuthHandlerFunc(s.conf().Auth)
		if err != nil {
			return nil, err
		}
		// A session signed for a local account is checked against the account
		// store on every request, whichever route it arrives on.
		ah = s.withLocalAccounts(ah)
		if consoleSessionsEnabled(s.conf()) {
			// The console holds its JWT in a session cookie; sign-in verifies
			// a token with the plain handler before it becomes a session.
			mux.Handle(routeAuthSession, s1.AuthSession(ah))
			if s.accounts != nil {
				mux.Handle(routeSetup, s1.Setup(ah))
				mux.Handle(routeSetupAdmin, s1.Setup(ah))
				mux.Handle(routeSetupDatabase, s1.Setup(ah))
				mux.Handle(routeSetupModel, s1.Setup(ah))
				mux.Handle(routeSetupDetails, s1.Setup(ah))
				mux.Handle(routeSetupHistory, s1.Setup(ah))
				mux.Handle(routeSetupGoals, s1.Setup(ah))
				mux.Handle(routeSetupInvites, s1.Setup(ah))
				mux.Handle(routeSetupInvite, s1.Setup(ah))
				mux.Handle(routeSetupPeople, s1.Setup(ah))
				mux.Handle(routeSetupPeopleReset, s1.Setup(ah))
				mux.Handle(routeSetupAccess, s1.Setup(ah))
				mux.Handle(routeSetupRoles, s1.Setup(ah))
			}
			ah = withConsoleSession(ah)
			if s.accountOAuth != nil {
				mux.Handle(routeMCPOAuthConsent, s1.OAuthConsent(ah))
			}
		}

		if s.conf().WebUI {
			mux.Handle("/", s1.WebUI("/", routeGraphQL))
		}

		// GraphQL / REST API
		if !s.conf().mcpDisabled() {
			mux.Handle(routeCLI, apiV1Handler(s1, ns, s1.cliDataHandler(ns), ah))
		}
		mux.Handle(routeCompletion, apiV1Handler(s1, ns, s1.apiV1Completion(), ah))
		if ns == nil {
			mux.Handle(routeGraphQL, s1.GraphQL(ah))
			mux.Handle(setupExtensions, s1.setupExtensionsHTTP(ah))
			mux.Handle(routeLegacyContext, s1.legacyHTTP(ah))
			mux.Handle(routeDefinitions, s1.definitionsHTTP(ah))
			mux.Handle(routeGuide, s1.guideHTTP(ah))
			mux.Handle(routeOperating, s1.operatingHTTP(ah, false))
			mux.Handle(setupOperating, s1.operatingHTTP(ah, true))
			mux.Handle(routeConsoleBootstrap, s1.ConsoleBootstrap(ah))
			mux.Handle(routeConsoleEvents, s1.consoleEvents(ah))
			mux.Handle(routePulse, s1.pulseHTTP(ah, nil))
			if workspaceDirectoryEnabled(s.conf()) {
				mux.Handle(routeAccounts, s1.workspaceAccountsHTTP(ah))
				mux.Handle(routeAccounts+"/", workspaceRoute(mux))
				mux.Handle(routeAccountMembers, s1.workspaceMembersHTTP(ah))
				mux.Handle(routeWorkspacePolicy, s1.workspacePolicyHTTP(ah))
				mux.Handle(routeWorkspacePreview, s1.workspacePolicyHTTP(ah))
				mux.Handle(routeWorkspaceFirstGrant, s1.workspacePolicyHTTP(ah))
				access := s1.workspaceEffectiveAccessHTTP(ah)
				mux.Handle(routeMyAccess, access)
				mux.Handle(routeCheckRead, access)
				mux.Handle(routeExplainAccess, access)
				mux.Handle(routePermissionRequests, s1.permissionRequestHTTP(ah))
				mux.Handle(routePermissionRequests+"/preview", s1.permissionRequestHTTP(ah))
				mux.Handle(routePermissionRequests+"/chat", s1.permissionRequestHTTP(ah))
				permissions := s1.permissionHTTP(ah)
				for _, path := range []string{routePermissions, routeManagePermissions} {
					mux.Handle(path, permissions)
					mux.Handle(path+"/preview", permissions)
				}
				mux.Handle(routePermissions+"/use", permissions)
				mux.Handle(routePermissionBatch, permissions)
				mux.Handle(routePermissionBatch+"/preview", permissions)
				invites := s1.workspaceInvitesHTTP(ah)
				mux.Handle(routeWorkspaceInvites, invites)
				mux.Handle(routeWorkspaceInvitePreview, invites)
				mux.Handle(routeWorkspaceInviteConfirm, invites)
				mux.Handle(routeWorkspaceInvite, s1.workspaceInviteHTTP(ah))
				mux.Handle(routeUnifiedNotifications, s1.workspaceInboxHTTP(ah))
			}
			mux.Handle(routeFirstRoutine, s1.firstRoutine(ah))
			mux.Handle(routeRoutineTeamDelivery, s1.routineTeamDelivery(ah))
			if s.mrrGuideEnabled() {
				mux.Handle("/api/v1/demo/mrr", s1.demoMRRGuide(ah))
			}
			if evalReportsConfigured(s.conf()) {
				mux.Handle(routeEvalScore, s1.EvalScore(ah))
				mux.Handle(routeEvalReports, s1.EvalReports(ah))
				mux.Handle(routeEvalReportsPrefix, s1.EvalReports(ah))
			}
			mux.Handle(routeAgentStatus, apiV1Handler(s1, nil, s1.apiV1AgentStatus(nil, dataAgentEvaluation), ah))
			if s.conf().agenticSurfaceEnabled() {
				mux.Handle(routeAgent, apiV1Handler(s1, nil, s1.apiV1Agent(nil, dataAgentEvaluation), ah))
				if s.skillsEnabled() {
					mux.Handle(routeAgentSkills, s1.artifactPublicationsHTTP(ah, artifactKindSkill))
				}
				if s.threadsEnabled() {
					mux.Handle(routeAgentFeedback, s1.AgentFeedback(ah, nil))
					mux.Handle(routeAgentMetrics, s1.AgentMetrics(ah, nil))
					mux.Handle(routeAgentDocuments, s1.AgentDocuments(ah, nil))
					mux.Handle(routeAgentExperience, s1.AgentExperience(ah, nil))
					mux.Handle(routeAgentRuns, s1.AgentRuns(ah))
					mux.Handle(routeThreadShares, s1.threadSharesHTTP(ah))
					mux.Handle(routeConversations, s1.conversationsHTTP(ah))
					mux.Handle(routeConversations+"/", s1.conversationsHTTP(ah))
					mux.Handle(routeAgentProfiles+"/", s1.AgentProfiles(ah))
					mux.Handle(routeAgentProfiles+"/publication", s1.artifactPublicationsHTTP(ah, artifactKindAgentProfile))
				}
				if s.approvalsEnabled() {
					mux.Handle(routeAgentApprovals, s1.AgentApprovals(ah, nil))
					mux.Handle(routeAgentApprovals+"/", s1.AgentApprovals(ah, nil))
					mux.Handle(routeAgentReliability, s1.AgentReliability(ah, nil))
				}
			}
			if s.notificationsEnabled() {
				mux.Handle(routeNotifications, s1.Notifications(ah, nil))
				mux.Handle(routeNotifications+"/", s1.Notifications(ah, nil))
			}
			if s.watchesEnabled() {
				mux.Handle(routeWatches, s1.Watches(ah))
				mux.Handle(routeWatches+"/", s1.Watches(ah))
				mux.Handle(routeWatchEvents, s1.Watches(ah))
				mux.Handle(routeWatchEvents+"/", s1.Watches(ah))
			}
			mux.Handle(routeREST, s1.REST(ah))
			mux.Handle(routeOpenAPI, apiV1Handler(s1, nil, s1.OpenAPI(), ah))
		} else {
			mux.Handle(routeGraphQL, s1.GraphQLWithNS(ah, *ns))
			mux.Handle(routeConsoleBootstrap, s1.ConsoleBootstrapWithNS(ah, *ns))
			mux.Handle(routePulse, s1.pulseHTTP(ah, ns))
			if evalReportsConfigured(s.conf()) {
				mux.Handle(routeEvalScore, s1.EvalScoreWithNS(ah, *ns))
				mux.Handle(routeEvalReports, s1.EvalReportsWithNS(ah, *ns))
				mux.Handle(routeEvalReportsPrefix, s1.EvalReportsWithNS(ah, *ns))
			}
			mux.Handle(routeAgentStatus, s1.AgentStatusWithNS(ah, *ns))
			if s.conf().agenticSurfaceEnabled() {
				mux.Handle(routeAgent, s1.AgentWithNS(ah, *ns))
				if s.threadsEnabled() {
					mux.Handle(routeAgentFeedback, s1.AgentFeedback(ah, ns))
					mux.Handle(routeAgentMetrics, s1.AgentMetrics(ah, ns))
					mux.Handle(routeAgentDocuments, s1.AgentDocuments(ah, ns))
					mux.Handle(routeAgentExperience, s1.AgentExperience(ah, ns))
					mux.Handle(routeAgentRuns, s1.AgentRunsWithNS(ah, *ns))
					mux.Handle(routeAgentProfiles+"/", s1.AgentProfilesWithNS(ah, *ns))
				}
				if s.approvalsEnabled() {
					mux.Handle(routeAgentApprovals, s1.AgentApprovals(ah, ns))
					mux.Handle(routeAgentApprovals+"/", s1.AgentApprovals(ah, ns))
					mux.Handle(routeAgentReliability, s1.AgentReliability(ah, ns))
				}
			}
			if s.notificationsEnabled() {
				mux.Handle(routeNotifications, s1.Notifications(ah, ns))
				mux.Handle(routeNotifications+"/", s1.Notifications(ah, ns))
			}
			if s.watchesEnabled() {
				mux.Handle(routeWatches, s1.WatchesWithNS(ah, *ns))
				mux.Handle(routeWatches+"/", s1.WatchesWithNS(ah, *ns))
				mux.Handle(routeWatchEvents, s1.WatchesWithNS(ah, *ns))
				mux.Handle(routeWatchEvents+"/", s1.WatchesWithNS(ah, *ns))
			}
			mux.Handle(routeREST, s1.RESTWithNS(ah, *ns))
			mux.Handle(routeOpenAPI, apiV1Handler(s1, ns, s1.OpenAPIWithNS(*ns), ah))
		}
	}

	// MCP (Model Context Protocol) API
	// Auth: Uses same auth middleware as GraphQL/REST endpoints
	if !s.conf().mcpDisabled() {
		s.registerMCPOAuthMetadataRoutes(mux)
		mcpAuth, err := s.newMCPAuthHandler()
		if err != nil {
			s.log.Fatalf("api: error initializing MCP auth handler: %s", err)
		}
		mcpAuth = s.withAccountOAuthChallenge(s.withLocalAccountsForMCP(mcpAuth))
		mux.Handle(routeMCP, s1.MCPHandlerWithAuth(mcpAuth))
		if dataAgentEvaluation && s.mcpToolRecorder != nil {
			mux.Handle("/api/v1/eval/tools", apiV1Handler(s1, nil, s.externalEvaluationHandler(), mcpAuth))
		}
	}

	// Built-in OIDC login endpoints (only if auth_login.enabled)
	if s.authLogin != nil {
		s.authLogin.routes(mux)
	}
	if s.accountOAuth != nil {
		s.accountOAuth.routes(mux)
	}

	return withRuntimeUse(s1, setServerHeader(mux)), nil
}
