package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/featurecap"
	jwt "github.com/golang-jwt/jwt/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// configApprovalService is an agentic server, started the way the server
// starts, that holds approvals: the artifact store keeps proposals. Nothing
// switches configuration changes on; an admin may always propose one.
func configApprovalService(t *testing.T, opts ...func(*Config)) (*graphjinService, *serviceAgentRuntime) {
	t.Helper()
	dbPath := createSQLiteDBFile(t, "config-approval.sqlite3", true)
	conf := &Config{
		Core: core.Config{
			Sources: []core.SourceConfig{
				{Name: "main", Kind: "database", Type: "sqlite", Path: dbPath, Default: true},
			},
			Artifacts: core.ArtifactsConfig{Enabled: true, Source: "main"},
		},
		Serv: Serv{
			DataDir: filepath.Join(t.TempDir(), "config"),
			MCP:     MCPConfig{AllowRawQueries: true, AllowMutations: true, IncludeToolsWithAgent: true},
		},
	}
	allowAgenticGraphJinConfigWrite(conf)

	conf.Agent.WriteApproval = gjagent.WriteApprovalRequired
	for _, opt := range opts {
		opt(conf)
	}
	svc, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatalf("start service: %v", err)
	}
	t.Cleanup(func() { closeTestService(svc) })
	rt, err := newServiceAgentRuntime(svc, agentConfigFromService(svc.conf()))
	if err != nil {
		t.Fatal(err)
	}
	return svc, rt.(*serviceAgentRuntime)
}

// configAdminCtx is an admin, signed in, deciding for themselves.
func configAdminCtx() context.Context {
	return contextWithUserRole(artifactUserCtx("admin_1"), "admin")
}

const proposeBlocklistChange = `mutation { gj_config(id: "current", update: { blocklist: ["users.name"] }) { valid } }`

func blocklisted(svc *graphjinService, item string) bool {
	for _, have := range svc.conf().Core.Blocklist {
		if have == item {
			return true
		}
	}
	return false
}

func configApprovalRows(t *testing.T, svc *graphjinService, ctx context.Context) []map[string]any {
	t.Helper()
	rows, err := svc.listApprovals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// An admin's agent turn proposes a configuration change: it is checked,
// held as an approval that shows what would change, and not applied. A
// gj_config write the agent sends any other way is refused. Approving the
// held change applies it.
func TestAgentConfigChangeIsHeldUntilTheAdminApproves(t *testing.T) {
	svc, rt := configApprovalService(t)
	admin := configAdminCtx()
	agent := withAgentCaller(admin)

	out, approval, err := rt.ProposeWrite(agent, map[string]any{"query": proposeBlocklistChange})
	if err != nil || approval == nil {
		t.Fatalf("an admin's config change was not held: approval=%+v out=%v err=%v", approval, out, err)
	}
	if blocklisted(svc, "users.name") {
		t.Fatal("the held config change was applied before approval")
	}
	if approval.Preview["kind"] != "config" || approval.Preview["change_summary"] == nil || !strings.Contains(approval.Summary, "blocklist") {
		t.Fatalf("the held change does not show what would change: summary=%q preview=%v", approval.Summary, approval.Preview)
	}

	// The agent's direct write, not a proposal, is refused at the server.
	direct, err := rt.ExecuteGraphQL(agent, map[string]any{"query": proposeBlocklistChange})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(direct)
	if !strings.Contains(string(raw), errAgentConfigChange.Error()) || blocklisted(svc, "users.name") {
		t.Fatalf("the agent's direct config write was not refused: %s", raw)
	}

	// The agent cannot approve its own proposal, even for an admin.
	if _, err := svc.decideApproval(agent, approval.ID, "approve", approval.Hash); err == nil || blocklisted(svc, "users.name") {
		t.Fatalf("an agent approved a config change: err=%v", err)
	}

	settled, err := svc.decideApproval(admin, approval.ID, "approve", approval.Hash)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if stringMapValue(settled, "status") != approvalStatusExecuted || !blocklisted(svc, "users.name") {
		t.Fatalf("the approved config change did not apply: %v blocklist=%v", settled, svc.conf().Core.Blocklist)
	}
}

// A proposal checked against a configuration that has since changed is
// refused when approved and settled as failed; the agent proposes afresh.
func TestStaleConfigApprovalIsRefused(t *testing.T) {
	svc, rt := configApprovalService(t)
	admin := configAdminCtx()
	_, approval, err := rt.ProposeWrite(withAgentCaller(admin), map[string]any{"query": proposeBlocklistChange})
	if err != nil || approval == nil {
		t.Fatalf("propose: approval=%+v err=%v", approval, err)
	}

	// The admin changes something else directly in the meantime.
	_ = applyControlPlaneConfigUpdate(t, svc, `blocklist: ["users.email"]`, "id")
	if !blocklisted(svc, "users.email") {
		t.Fatalf("the admin's direct change did not land: %v", svc.conf().Core.Blocklist)
	}

	if _, err := svc.decideApproval(admin, approval.ID, "approve", approval.Hash); err == nil || !strings.Contains(err.Error(), errStaleConfigApproval.Error()) {
		t.Fatalf("a stale config change was not refused: %v", err)
	}
	if blocklisted(svc, "users.name") {
		t.Fatal("a stale config change was applied")
	}
	row, err := svc.approvalRow(admin, approval.ID)
	if err != nil || stringMapValue(row, "status") != approvalStatusFailed {
		t.Fatalf("the stale approval was not settled as failed: %v %v", row, err)
	}
}

// A non-admin's agent is not told the configuration exists: a change it
// sends, through the agent or an MCP client, and a read, are answered as for
// a table that is not there. Nothing is held and nothing changes.
func TestNonAdminAgentConfigChangeIsRefusedAndNothingHeld(t *testing.T) {
	svc, rt := configApprovalService(t)
	user := withAgentCaller(approvalUserCtx("user_1"))
	out, approval, err := rt.ProposeWrite(user, map[string]any{"query": proposeBlocklistChange})
	if err != nil || approval != nil {
		t.Fatalf("approval=%+v err=%v", approval, err)
	}
	readOut, err := rt.ExecuteGraphQL(user, map[string]any{"query": `query { gj_config(id: "current") { id mcp } }`})
	if err != nil {
		t.Fatalf("ExecuteGraphQL: %v", err)
	}
	session := evaluationSessionAs(t, svc, approvalUserCtx("user_1"))
	mcpOut, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "execute_graphql",
		Arguments: map[string]any{"query": proposeBlocklistChange},
	})
	if err != nil {
		t.Fatalf("call execute_graphql: %v", err)
	}
	for name, answer := range map[string]any{"agent change": out, "agent read": readOut, "MCP change": mcpOut} {
		raw, _ := json.Marshal(answer)
		body := strings.ToLower(string(raw))
		if !strings.Contains(body, "table not found: main.gj_config") {
			t.Fatalf("%s: gj_config did not read as missing: %s", name, raw)
		}
		for _, leak := range []string{"blocked", "admin", "needs_approval", "configuration", "help:config", "recipe"} {
			if strings.Contains(body, leak) {
				t.Fatalf("%s: the answer says %q: %s", name, leak, raw)
			}
		}
	}
	if rows := configApprovalRows(t, svc, user); len(rows) != 0 {
		t.Fatalf("a non-admin's config change was held: %v", rows)
	}
	if blocklisted(svc, "users.name") {
		t.Fatal("a non-admin's agent changed the config")
	}
}

// A non-admin's catalog, search and capability profile carry no trace of the
// configuration; an admin's carry all of it.
func TestOnlyAdminsSeeConfigurationInTheCatalog(t *testing.T) {
	svc, rt := configApprovalService(t)
	configCards := func(ctx context.Context) []string {
		t.Helper()
		snap, err := svc.catalogSnapshotForContext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, card := range snap.Cards {
			if hiddenRootsCatalogCard([]string{"gj_config"})(card) {
				ids = append(ids, card.ID)
			}
		}
		res, err := snap.QueryResult(core.CatalogQuery{Search: "add a role, block a column, change the config", Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, card := range res.Cards {
			if hiddenRootsCatalogCard([]string{"gj_config"})(card) {
				ids = append(ids, "search:"+card.ID)
			}
		}
		out, err := rt.ExecuteGraphQL(ctx, map[string]any{"query": `query { gj_catalog(search: "add role from jwt config blocklist", limit: 50) { id kind } }`})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), `"errors"`) {
			t.Fatalf("gj_catalog search failed: %s", raw)
		}
		if strings.Contains(string(raw), "config_recipe") || strings.Contains(string(raw), "help:config") {
			ids = append(ids, "gj_catalog")
		}
		profile := svc.agentCapabilityProfile(ctx)
		for _, root := range append(append([]string{}, profile.AvailableSystemRoots...), profile.BlockedSystemRoots...) {
			if root == "gj_config" {
				ids = append(ids, "profile:gj_config")
			}
		}
		return ids
	}

	user := withAgentCaller(approvalUserCtx("user_1"))
	if leaked := configCards(user); len(leaked) != 0 {
		t.Fatalf("a non-admin sees configuration entries: %v", leaked)
	}
	admin := withAgentCaller(configAdminCtx())
	seen := strings.Join(configCards(admin), " ")
	for _, want := range []string{"help:config", "recipe.config.add_role", "search:", "gj_catalog", "profile:gj_config"} {
		if !strings.Contains(seen, want) {
			t.Fatalf("an admin does not see %q among %s", want, seen)
		}
	}
}

// TestAgentProfileFollowsTheServersAdminRoles: the agent learns who is an
// admin from identity.admin_roles, not from the role's name. With
// admin_roles: [owner], an owner's agent is the admin's agent and a caller
// whose role is merely named "admin" is not.
func TestAgentProfileFollowsTheServersAdminRoles(t *testing.T) {
	svc, _ := configApprovalService(t, func(c *Config) {
		c.Core.Identity.AdminRoles = []string{"owner"}
	})
	owner := contextWithUserRole(artifactUserCtx("owner_1"), "owner")
	namedAdmin := contextWithUserRole(artifactUserCtx("admin_1"), "admin")

	profile := svc.agentCapabilityProfile(owner)
	if profile == nil || !profile.Admin || !slices.Contains(profile.AvailableSystemRoots, "gj_config") {
		t.Fatalf("an owner (admin_roles: [owner]) is not the admin to the agent: %+v", profile)
	}
	if !svc.callerSeesConfig(owner) || !svc.mayProposeConfigChange(owner) {
		t.Fatal("an owner cannot see or propose configuration changes")
	}

	profile = svc.agentCapabilityProfile(namedAdmin)
	if profile == nil || profile.Admin || slices.Contains(profile.AvailableSystemRoots, "gj_config") ||
		slices.Contains(profile.BlockedSystemRoots, "gj_config") {
		t.Fatalf("a role named admin outside admin_roles is the admin to the agent: %+v", profile)
	}
	if svc.callerSeesConfig(namedAdmin) || svc.mayProposeConfigChange(namedAdmin) {
		t.Fatal("a role named admin outside admin_roles can see or propose configuration changes")
	}
}

// configMentions are the words that tell a reader the configuration, or
// its recipes, exist.
var configMentions = []string{"config_recipe", "help:config", "config_security", "gj_config"}

// TestNonAdminCatalogNeverMentionsConfiguration: beyond the config cards
// themselves, no card a non-admin can read (help, entry points,
// capabilities, details) points at the configuration or its recipes,
// whether read from the service's catalog or from gj_catalog. The config
// guidance lives in help:config, which only an admin sees.
func TestNonAdminCatalogNeverMentionsConfiguration(t *testing.T) {
	// With the artifact store on, gj_catalog is served from the service's
	// own catalog; with it off, from the engine's in-memory table.
	for _, artifacts := range []bool{true, false} {
		t.Run(fmt.Sprintf("artifacts=%t", artifacts), func(t *testing.T) {
			svc, rt := configApprovalService(t, func(c *Config) { c.Core.Artifacts.Enabled = artifacts })
			nonAdminCatalogNeverMentionsConfiguration(t, svc, rt)
		})
	}
}

func nonAdminCatalogNeverMentionsConfiguration(t *testing.T, svc *graphjinService, rt *serviceAgentRuntime) {
	user := withAgentCaller(approvalUserCtx("user_1"))
	mentions := func(raw string) []string {
		var found []string
		for _, word := range configMentions {
			if strings.Contains(raw, word) {
				found = append(found, word)
			}
		}
		return found
	}

	snap, err := svc.catalogSnapshotForContext(user)
	if err != nil {
		t.Fatal(err)
	}
	for _, card := range snap.Cards {
		raw, _ := json.Marshal(card)
		details, _ := json.Marshal(snap.CardDetails(card.ID))
		if found := mentions(string(raw) + string(details)); len(found) != 0 {
			t.Errorf("a non-admin's card %s mentions %v", card.ID, found)
		}
	}

	out, err := rt.ExecuteGraphQL(user, map[string]any{"query": `query { gj_catalog(where: { kind: { in: ["help", "entrypoint", "capability", "system_capability"] } }, limit: 500) { id kind summary details_json examples_json evidence_json query_json graphql_query } }`})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), `"errors"`) || !strings.Contains(string(raw), "help:discovery") {
		t.Fatalf("gj_catalog help read failed: %s", raw)
	}
	if found := mentions(string(raw)); len(found) != 0 {
		t.Fatalf("a non-admin's gj_catalog help mentions %v", found)
	}

	// The guidance moved, not vanished: an admin's config help carries it.
	admin, err := svc.catalogSnapshotForContext(withAgentCaller(configAdminCtx()))
	if err != nil {
		t.Fatal(err)
	}
	help, ok := admin.Card("help:config")
	details, _ := json.Marshal(admin.CardDetails("help:config"))
	if !ok || !strings.Contains(string(details), "config_recipe") || !strings.Contains(help.ExamplesJSON, "block internal_events") {
		t.Fatalf("an admin's config help lost the recipe guidance: %+v %s", help, details)
	}
	out, err = rt.ExecuteGraphQL(withAgentCaller(configAdminCtx()), map[string]any{"query": `query { gj_catalog(where: { kind: { in: ["help", "system_capability"] } }, limit: 500) { id kind } }`})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(out)
	for _, want := range []string{"help:config", "gj_config.update"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("an admin's gj_catalog lacks %s: %s", want, raw)
		}
	}
}

// Reading the redacted config stays open to an admin's agent.
func TestAgentTurnAsAdminStillReadsConfig(t *testing.T) {
	_, rt := configApprovalService(t)
	out, err := rt.ExecuteGraphQL(withAgentCaller(configAdminCtx()), map[string]any{"query": `query { gj_config(id: "current") { id mcp } }`})
	if err != nil {
		t.Fatalf("ExecuteGraphQL: %v", err)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), `"errors"`) || !strings.Contains(string(raw), `"current"`) {
		t.Fatalf("admin agent could not read config: %s", raw)
	}
}

// A held configuration change never shows a secret: whoever reads the
// approval sees the patch, and the mutation text, redacted.
func TestConfigApprovalHidesSecrets(t *testing.T) {
	row := map[string]any{
		"actions":        `["gj_config.update"]`,
		"query":          `mutation { gj_config(id: "current", update: { sources: [{ name: "app", password: "hunter2" }] }) { valid } }`,
		"variables_json": `{"config_patch":{"sources":[{"name":"app","password":"hunter2"}]}}`,
		"result_json":    `{"config":{"password":"hunter2"}}`,
	}
	raw, _ := json.Marshal(approvalAPIRow(row, time.Now()))
	if strings.Contains(string(raw), "hunter2") || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("a held config change shows a secret: %s", raw)
	}
}

// The data agent's runner and the lead mark everything they do as an
// agent's, whichever entry point started the turn.
func TestAgentRunnersMarkTheirRequests(t *testing.T) {
	var seen context.Context
	inner := runnerFunc(func(ctx context.Context, _ gjagent.Request) (gjagent.Response, error) {
		seen = ctx
		return gjagent.Response{}, nil
	})
	if _, err := (agentCallerRunner{inner: inner}).Run(sourceModeAdminTestContext(), gjagent.Request{}); err != nil {
		t.Fatal(err)
	}
	if !isAgentCaller(seen) {
		t.Fatal("the data agent's runner did not mark its request")
	}
	if isAgentCaller(sourceModeAdminTestContext()) {
		t.Fatal("an admin's own request is marked as an agent's")
	}
}

type runnerFunc func(context.Context, gjagent.Request) (gjagent.Response, error)

func (f runnerFunc) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	return f(ctx, req)
}

// An MCP request remains an agent request when the caller is an admin.
// A scripted lead proposes a real change using the service runtime.
func TestMCPClientAsAdminConfigChangeIsHeld(t *testing.T) {
	svc, rt := configApprovalService(t)
	admin := configAdminCtx()
	withMCPTestLead(t, runnerFunc(func(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
		if !isAgentCaller(ctx) {
			return gjagent.Response{}, errors.New("missing agent approval boundary")
		}
		_, approval, err := rt.ProposeWrite(ctx, map[string]any{"query": proposeBlocklistChange})
		return gjagent.Response{Status: gjagent.StatusNeedsApproval, Approval: approval}, err
	}))
	session := mcpSessionAs(t, svc, admin)
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      mcpToolAskGraphJinAgent,
		Arguments: map[string]any{"instruction": "Block the users.name column."},
	})
	if err != nil {
		t.Fatalf("ask lead: %v", err)
	}
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), "needs_approval") || blocklisted(svc, "users.name") {
		t.Fatalf("an admin's MCP client config change was not held: %s", raw)
	}
	rows := configApprovalRows(t, svc, admin)
	if len(rows) != 1 || stringFromAny(mapFromAny(rows[0]["summary"])["kind"]) != "config" || stringMapValue(rows[0], "status") != approvalStatusPending {
		t.Fatalf("held approvals = %v", rows)
	}
	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name == "update_current_config" {
			t.Fatal("a deployed server offers update_current_config, which applies a change without approval")
		}
	}

	if !isAgentCaller(mcpAgentRequest(httptest.NewRequest(http.MethodPost, routeMCP, nil)).Context()) {
		t.Fatal("MCP requests must always go through the agent approval boundary")
	}
}

// With no setting at all, an admin may propose a configuration change: the
// agent is told gj_config.update is an action it may ask for, and a
// non-admin is not.
func TestAdminMayProposeConfigWithoutASwitch(t *testing.T) {
	svc, _ := configApprovalService(t)
	admin := configAdminCtx()
	profile := svc.agentCapabilityProfile(admin)
	if profile == nil || !profile.Admin || !slices.Contains(profile.AllowedActions, "gj_config.update") {
		t.Fatalf("an admin's agent may not propose a configuration change: %+v", profile)
	}
	user := contextWithUserRole(artifactUserCtx("user_1"), "user")
	profile = svc.agentCapabilityProfile(user)
	if profile != nil && (profile.Admin || slices.ContainsFunc(profile.AllowedActions, configWriteAction)) {
		t.Fatalf("a non-admin's agent may propose a configuration change: %+v", profile)
	}
}

// An admin's own config change reloads the engine; GraphJin's store stays
// reachable afterwards, so an approval can be settled and watches and
// artifacts keep working without a restart.
func TestConfigApplyKeepsTheStoreReachable(t *testing.T) {
	svc, _ := configApprovalService(t)
	admin := configAdminCtx()
	_ = applyControlPlaneConfigUpdate(t, svc, `blocklist: ["users.email"]`, "id")
	if !blocklisted(svc, "users.email") {
		t.Fatalf("the admin's config change did not land: %v", svc.conf().Core.Blocklist)
	}
	if _, err := svc.listApprovals(admin); err != nil {
		t.Fatalf("the store is unreachable after a config reload: %v", err)
	}
}

// With agent.read_only on, the agent proposes nothing, an admin's included.
func TestReadOnlyAgentProposesNoConfigChange(t *testing.T) {
	svc, rt := configApprovalService(t)
	svc.conf().Agent.ReadOnly = true
	admin := withAgentCaller(configAdminCtx())
	out, approval, err := rt.ProposeWrite(admin, map[string]any{"query": proposeBlocklistChange})
	raw, _ := json.Marshal(out)
	if err != nil || approval != nil || !strings.Contains(string(raw), "read-only") {
		t.Fatalf("a read-only agent proposed a config change: approval=%+v out=%s err=%v", approval, raw, err)
	}
	if rows := configApprovalRows(t, svc, admin); len(rows) != 0 {
		t.Fatalf("a read-only agent held a config change: %v", rows)
	}
}

// mcpSessionAs connects an MCP client to the server's real HTTP handler,
// signed in as the caller in ctx.
func mcpSessionAs(t *testing.T, svc *graphjinService, caller context.Context) *sdk.ClientSession {
	t.Helper()
	hs := &HttpService{}
	hs.Store(svc)
	return connectTestMCP(t, hs.MCPHandler(), caller)
}

func evaluationSessionAs(t *testing.T, svc *graphjinService, caller context.Context) *sdk.ClientSession {
	t.Helper()
	return connectTestMCP(t, svc.externalEvaluationHandler(), caller)
}

func connectTestMCP(t *testing.T, handler http.Handler, caller context.Context) *sdk.ClientSession {
	t.Helper()
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		for _, key := range []any{core.UserIDKey, core.UserRoleKey, core.IdentityVarsKey, core.IdentityRolesKey} {
			ctx = context.WithValue(ctx, key, caller.Value(key))
		}
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(httpServer.Close)
	client := sdk.NewClient(&sdk.Implementation{Name: "config-guard", Version: "0.0.0"}, nil)
	session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// A not-found hint names only roots the caller may read. Reserved gj_*
// roots were exempt from hiding, so a normal user asking for gj_config was
// pointed at gj_runtime and gj_internal_revision, which it cannot read.
func TestNotFoundHintNamesOnlyReadableSystemRoots(t *testing.T) {
	svc, rt := configApprovalService(t)
	user := withAgentCaller(approvalUserCtx("user_1"))
	out, err := rt.ExecuteGraphQL(user, map[string]any{"query": `query { gj_config(id: "current") { id } }`})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if !strings.Contains(string(raw), "table not found: main.gj_config") || !strings.Contains(string(raw), "gj_catalog") {
		t.Fatalf("want a not-found hint naming the caller's readable roots: %s", raw)
	}
	for _, root := range []string{"gj_runtime", "gj_security", "gj_internal_revision"} {
		if systemRootAllowed(svc.conf(), root, systemActionRead, "user") {
			t.Fatalf("%s is readable by a user here; the test needs it unreadable", root)
		}
		if strings.Contains(string(raw), root) {
			t.Fatalf("the hint names %s, which a user cannot read: %s", root, raw)
		}
	}
}

// The catalog tools' own descriptions leave the configuration out for a
// caller who may not see it: graphql_help does not offer a "config" topic and
// query_catalog does not advertise config rows. An admin's are unchanged.
func TestCatalogToolDescriptionsFollowTheCaller(t *testing.T) {
	svc, _ := configApprovalService(t)
	describe := func(caller context.Context) string {
		t.Helper()
		res, err := evaluationSessionAs(t, svc, caller).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for _, tool := range res.Tools {
			if tool.Name == "graphql_help" || tool.Name == "query_catalog" {
				raw, _ := json.Marshal(tool)
				out.Write(raw)
			}
		}
		if !strings.Contains(out.String(), "query_catalog") || !strings.Contains(out.String(), "graphql_help") {
			t.Fatalf("catalog tools missing: %s", out.String())
		}
		return out.String()
	}
	user := describe(approvalUserCtx("user_1"))
	for _, word := range append(configMentions, `"config"`, "get_config_docs", "add role from jwt") {
		if strings.Contains(user, word) {
			t.Fatalf("a non-admin's catalog tools mention %s: %s", word, user)
		}
	}
	admin := describe(configAdminCtx())
	for _, word := range []string{"config_recipe", `"config"`, "get_config_docs", "add role from jwt"} {
		if !strings.Contains(admin, word) {
			t.Fatalf("an admin's catalog tools lack %s", word)
		}
	}
}

// The server's security policy and runtime read to a non-admin as if they
// did not exist, like its configuration: asking for one by name is "table
// not found", and no catalog card, capability row or help names either.
// An admin still reads both and is told about both.
func TestNonAdminIsNotToldSecurityOrRuntimeExist(t *testing.T) {
	for _, artifacts := range []bool{true, false} {
		t.Run(fmt.Sprintf("artifacts=%t", artifacts), func(t *testing.T) {
			svc, rt := configApprovalService(t, func(c *Config) { c.Core.Artifacts.Enabled = artifacts })
			user := withAgentCaller(approvalUserCtx("user_1"))
			hidden := []string{"gj_security", "gj_runtime", "help:security", "help:runtime"}
			mentions := func(raw string) []string {
				var found []string
				for _, word := range hidden {
					if strings.Contains(raw, word) {
						found = append(found, word)
					}
				}
				return found
			}

			for _, root := range []string{"gj_security", "gj_runtime"} {
				out, err := rt.ExecuteGraphQL(user, map[string]any{"query": `query { ` + root + ` { kind } }`})
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(out)
				if !strings.Contains(string(raw), "table not found: main."+root) || strings.Contains(string(raw), "blocked") {
					t.Fatalf("asking for %s should read as not found: %s", root, raw)
				}
				if found := mentions(strings.ReplaceAll(string(raw), "main."+root, "")); len(found) != 0 {
					t.Fatalf("the not-found error for %s names %v: %s", root, found, raw)
				}
			}

			snap, err := svc.catalogSnapshotForContext(user)
			if err != nil {
				t.Fatal(err)
			}
			for _, card := range snap.Cards {
				raw, _ := json.Marshal(card)
				details, _ := json.Marshal(snap.CardDetails(card.ID))
				if found := mentions(string(raw) + string(details)); len(found) != 0 {
					t.Errorf("a non-admin's card %s mentions %v", card.ID, found)
				}
			}
			out, err := rt.ExecuteGraphQL(user, map[string]any{"query": `query { gj_catalog(where: { kind: { in: ["help", "entrypoint", "capability", "system_capability"] } }, limit: 500) { id kind title summary details_json examples_json evidence_json query_json graphql_query } }`})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(out)
			if strings.Contains(string(raw), `"errors"`) || !strings.Contains(string(raw), "help:discovery") {
				t.Fatalf("gj_catalog help read failed: %s", raw)
			}
			if found := mentions(string(raw)); len(found) != 0 {
				t.Fatalf("a non-admin's gj_catalog mentions %v", found)
			}

			admin := withAgentCaller(configAdminCtx())
			out, err = rt.ExecuteGraphQL(admin, map[string]any{"query": `query { gj_catalog(where: { kind: { in: ["help", "system_capability"] } }, limit: 500) { id } }`})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ = json.Marshal(out)
			for _, want := range []string{"help:security", "help:runtime", "gj_security.query", "gj_runtime.query"} {
				if !strings.Contains(string(raw), want) {
					t.Fatalf("an admin's gj_catalog lacks %s: %s", want, raw)
				}
			}
			out, err = rt.ExecuteGraphQL(admin, map[string]any{"query": `query { gj_runtime { kind } }`})
			if err != nil {
				t.Fatal(err)
			}
			if raw, _ := json.Marshal(out); strings.Contains(string(raw), `"errors"`) {
				t.Fatalf("an admin could not read gj_runtime: %s", raw)
			}
		})
	}
}

// Every gj_security, gj_runtime and gj_config query the catalog teaches (help
// cards, config recipes, preflight and verify steps) runs as written for an
// admin. The agent copies these verbatim; a column that does not exist costs
// it every step it has.
func TestCatalogSystemRootQueriesRun(t *testing.T) {
	svc, _ := configApprovalService(t, func(c *Config) {
		c.Core.System.Capabilities[featurecap.KeySecurityRead] = true
		c.Core.System.Capabilities[featurecap.KeyConfigRead] = true
	})
	snap, err := svc.catalogSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	queries := catalogTaughtSystemQueries(string(raw))
	if len(queries) < 3 {
		t.Fatalf("found only %d taught system-root queries: %v", len(queries), queries)
	}
	admin := configAdminCtx()
	for _, query := range queries {
		res, err := svc.gj().GraphQL(admin, query, nil, &core.RequestConfig{})
		if err == nil && res != nil && len(res.Errors) != 0 {
			err = errors.New(res.Errors[0].Message)
		}
		if err != nil {
			t.Errorf("taught query does not run: %v\n%s", err, query)
		}
	}
}

// catalogTaughtSystemQueries pulls every read of a gj_security, gj_runtime or
// gj_config root out of the catalog: it walks every string, decodes the ones
// holding JSON, and follows braces to the end of each query.
func catalogTaughtSystemQueries(raw string) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		case string:
			if t := strings.TrimSpace(v); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
				var inner any
				if json.Unmarshal([]byte(t), &inner) == nil {
					walk(inner)
					return
				}
			}
			for _, query := range systemQueriesIn(v) {
				if !seen[query] {
					seen[query] = true
					out = append(out, query)
				}
			}
		}
	}
	var root any
	_ = json.Unmarshal([]byte(raw), &root)
	walk(root)
	return out
}

func systemQueriesIn(text string) []string {
	var out []string
	for offset := 0; ; {
		start := strings.Index(text[offset:], "query {")
		if start < 0 {
			return out
		}
		start += offset
		offset = start + 1
		depth, end := 0, -1
		for i := start + len("query "); i < len(text) && end < 0; i++ {
			switch text[i] {
			case '{':
				depth++
			case '}':
				if depth--; depth == 0 {
					end = i + 1
				}
			}
		}
		if end < 0 {
			return out
		}
		query := text[start:end]
		body := strings.TrimSpace(strings.TrimPrefix(query, "query {"))
		if (strings.HasPrefix(body, "gj_security") || strings.HasPrefix(body, "gj_runtime") || strings.HasPrefix(body, "gj_config")) &&
			!strings.Contains(query, "<") {
			out = append(out, query)
		}
	}
}

// gj_config is answered apart from gj_security and gj_runtime. A query that
// asks for both is refused, and the refusal names the roots to split, since
// from the caller's side they are all system roots.
func TestMixedSystemRootQueryNamesTheRootsToSplit(t *testing.T) {
	svc, _ := configApprovalService(t, func(c *Config) {
		c.Core.System.Capabilities[featurecap.KeySecurityRead] = true
		c.Core.System.Capabilities[featurecap.KeyConfigRead] = true
	})
	_, err := svc.gj().GraphQL(configAdminCtx(),
		`query { gj_config(id: "current") { catalog_revision } gj_security(limit: 1) { kind } }`, nil, &core.RequestConfig{})
	if err == nil || !strings.Contains(err.Error(), "gj_config") || !strings.Contains(err.Error(), "gj_security") {
		t.Fatalf("the refusal does not name the roots to split: %v", err)
	}
}

// A held change shows the high and critical findings the change adds, not
// the server's standing posture: a blocklist change adds none, and opening
// gj_security to everyone shows that finding. The agent stops only on what
// the change makes worse; the admin reviews exactly that.
func TestConfigProposalShowsOnlyTheFindingsTheChangeAdds(t *testing.T) {
	svc, rt := configApprovalService(t, func(c *Config) {
		c.Core.System.Capabilities[featurecap.KeySecurityRead] = true
	})
	if len((&mcpServer{service: svc}).highSecurityFindings(svc.conf().Core)) == 0 {
		t.Fatal("the test server has no standing findings, so it cannot tell new findings from old")
	}
	agent := withAgentCaller(configAdminCtx())
	findings := func(query string) []any {
		t.Helper()
		_, approval, err := rt.ProposeWrite(agent, map[string]any{"query": query})
		if err != nil || approval == nil {
			t.Fatalf("not held: %v", err)
		}
		list, _ := approval.Preview["findings"].([]any)
		return list
	}
	if got := findings(proposeBlocklistChange); len(got) != 0 {
		t.Fatalf("a blocklist change shows standing findings as its own: %v", got)
	}
	raw, _ := json.Marshal(findings(`mutation { gj_config(id: "current", update: { system: { root_access: { gj_security: "public" } } }) { valid } }`))
	if !strings.Contains(string(raw), "gj_security") {
		t.Fatalf("opening gj_security to everyone shows no new finding: %s", raw)
	}
}

// The agent status reports the profile a run gets. A signed-in admin's JWT
// carries the role in a claim, which only the identity step reads; status
// skipped it and showed an admin as role "user" with no gj_config, so the
// profile an operator checks disagreed with what the agent was given.
func TestAgentStatusShowsTheAdminProfileARunGets(t *testing.T) {
	svc, _ := configApprovalService(t, func(c *Config) {
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
		c.Core.Identity.RoleClaims = []string{"roles"}
		c.Core.Identity.AdminRoles = []string{"admin"}
	})
	ah, err := auth.NewAuthHandlerFunc(svc.conf().Auth)
	if err != nil {
		t.Fatal(err)
	}
	ctx := verifiedSourceModeContext(t, svc, jwt.MapClaims{"sub": "admin_1", "roles": []string{"admin"}})
	principal, _, err := svc.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.workspaceDirectory.create(ctx, principal, "Account"); err != nil {
		t.Fatal(err)
	}
	hs := &HttpService{}
	hs.Store(svc)
	token := signSourceModeJWT(t, jwt.MapClaims{"sub": "admin_1", "roles": []string{"admin"}})
	req := httptest.NewRequest(http.MethodGet, routeAgentStatus, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	hs.AgentStatus(ah).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent status returned %d: %s", rec.Code, rec.Body.String())
	}
	var status agentStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v: %s", err, rec.Body.String())
	}
	if status.RoleClass != "user" || !slices.Contains(status.AvailableSystemRoots, "gj_config") {
		t.Fatalf("an admin's status shows role %q, roots %v", status.RoleClass, status.AvailableSystemRoots)
	}
}

// The production-hardening recipe's change is the one an admin's agent sends
// as written: it is held, and approving it turns off the dev tools and raw
// queries and tightens the source's access. The recipe once said none of
// hardening was a gj_config change, and an admin's agent gave up on fixes it
// could have proposed.
func TestProductionHardeningRecipeChangeIsHeldAndApplies(t *testing.T) {
	svc, rt := configApprovalService(t, func(c *Config) { c.Serv.MCP.AllowDevTools = true })
	snap, err := svc.catalogSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	card, ok := snap.Card("recipe.config.production_hardening")
	if !ok || card.GraphQLMutation == "" {
		t.Fatalf("the hardening recipe has no change to send: %+v", card)
	}
	query := strings.NewReplacer("<catalog_revision>", snap.Revision, "<source>", "main").Replace(card.GraphQLMutation)

	admin := configAdminCtx()
	out, approval, err := rt.ProposeWrite(withAgentCaller(admin), map[string]any{"query": query})
	if err != nil || approval == nil {
		t.Fatalf("the recipe's change was not held: approval=%+v out=%v err=%v", approval, out, err)
	}
	if !svc.conf().Serv.MCP.AllowDevTools {
		t.Fatal("the held change was applied before approval")
	}
	settled, err := svc.decideApproval(admin, approval.ID, "approve", approval.Hash)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if stringMapValue(settled, "status") != approvalStatusExecuted {
		t.Fatalf("the approved hardening change did not apply: %v", settled)
	}
	conf := svc.conf()
	if conf.Serv.MCP.AllowDevTools || conf.Serv.MCP.AllowRawQueries {
		t.Fatalf("dev tools or raw queries are still on: dev_tools=%v raw=%v", conf.Serv.MCP.AllowDevTools, conf.Serv.MCP.AllowRawQueries)
	}
	if got := conf.Core.Sources[0].Access; got.Read != "authenticated" || got.Write != "blocked" || got.Delete != "blocked" {
		t.Fatalf("the source's access was not tightened: %+v", got)
	}
}
