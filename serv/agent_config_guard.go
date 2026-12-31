package serv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
)

// Configuration changes through an agent only as a change an admin approves.
//
// An admin changes configuration directly from the console's admin pages, the
// deeporg CLI on the server. An agent acting for an
// admin (the lead, its data agents, a routine the admin owns, an MCP client
// signed in as the admin on a deployed server) may only propose a change: it
// is validated without being applied and held as a gj_approval showing what
// would change. It runs when an admin approves it, as long as the approver
// is still an admin and the configuration has not changed since the
// proposal. An agent acting for anyone else is refused and nothing is held.
//
// A request an agent makes is marked on its context. A gj_config write that
// is not such a proposal refuses a marked request, so the rule holds at the
// server whatever the agent's prompt, skills or capability profile say.
// Reading the redacted config stays as it was: admin-only, secrets hidden.

type agentCallerKey struct{}

// withAgentCaller marks ctx as a request an agent makes.
func withAgentCaller(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if isAgentCaller(ctx) {
		return ctx
	}
	return context.WithValue(ctx, agentCallerKey{}, true)
}

// isAgentCaller reports whether ctx belongs to a request an agent makes.
func isAgentCaller(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(agentCallerKey{}).(bool)
	return marked
}

// The refusals say "blocked", so an agent reads them as a policy decision to
// report, not an error to retry.
var (
	// errAgentConfigChange refuses an agent's config write that was not
	// proposed for approval.
	errAgentConfigChange = errors.New("configuration changes from an agent are blocked unless held for an admin's approval: " +
		"an admin approves the held change, or makes it from the console's admin pages, the deeporg CLI on the server")
)

// configWriteAction reports whether a capability action changes configuration.
func configWriteAction(action string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(action)), "gj_config.")
}

// configChangeActions reports whether actions change configuration, and
// whether they change only configuration.
func configChangeActions(actions []string) (touches, only bool) {
	only = len(actions) != 0
	for _, action := range actions {
		if configWriteAction(action) {
			touches = true
		} else {
			only = false
		}
	}
	return touches, touches && only
}

// --- proposing ----------------------------------------------------------------

type configProposalKey struct{}

// configProposal collects what an agent's gj_config mutation would change.
// mutateConfig validates the change instead of applying it while one is on
// the context.
type configProposal struct {
	patch   map[string]any
	payload map[string]any
	version string
}

func withConfigProposal(ctx context.Context, p *configProposal) context.Context {
	return context.WithValue(ctx, configProposalKey{}, p)
}

func configProposalFrom(ctx context.Context) *configProposal {
	p, _ := ctx.Value(configProposalKey{}).(*configProposal)
	return p
}

// configControlKeys steer the preview/apply handshake; they are not part of
// the change. A proposal drops them and the approval supplies its own.
var configControlKeys = map[string]bool{"id": true, "mode": true, "preview_id": true, "expected_catalog_revision": true, "expected_config_revision": true}

func configPatchFrom(input map[string]any) map[string]any {
	patch := make(map[string]any, len(input))
	for key, value := range input {
		if !configControlKeys[strings.ToLower(key)] {
			patch[key] = value
		}
	}
	return patch
}

// validateProposal runs the dry run for a proposal: the full update pipeline
// in validate mode, which changes nothing.
func (h controlPlaneGraphQL) validateProposal(ctx context.Context, p *configProposal, root core.ManagedMutationRoot) (map[string]any, error) {
	if expected := configStringArg(root.Input, "expected_config_revision"); expected != "" && expected != p.version {
		return nil, fmt.Errorf("%s: %w", storedConfigConflictMessage, core.ErrRevisionConflict)
	}
	p.patch = configPatchFrom(root.Input)
	args := make(map[string]any, len(p.patch)+1)
	for key, value := range p.patch {
		args[key] = value
	}
	args["mode"] = "validate"
	if p.version != "" {
		args["expected_config_revision"] = p.version
	}
	ms := &mcpServer{service: h.service, ctx: ctx}
	res, err := ms.handleUpdateCurrentConfig(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
	p.payload = mcpResultPayload(res, err)
	row := h.configRow()
	for _, key := range []string{"valid", "change_summary_json", "findings_json", "errors_json", "scope", "reload_mode", "reload_strategy"} {
		if value, ok := p.payload[key]; ok {
			row[key] = value
		}
	}
	row["applied"] = false
	return row, nil
}

// configFingerprint names the configuration as it is now. A held change was
// checked against one configuration; if anything in it has changed since,
// the change is no longer what the admin was shown.
func (s *graphjinService) configFingerprint() string {
	row := controlPlaneGraphQL{service: s}.configRow()
	delete(row, "updated_at")
	raw, _ := json.Marshal(row)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// proposeConfigChange validates an agent's gj_config mutation and holds it
// for its owner, an admin, to approve. Nothing is applied. out carries the
// validation errors when the change would fail; then nothing is held.
func (s *graphjinService) proposeConfigChange(ctx context.Context, query string, variables any, namespace string) (any, *gjagent.Approval, error) {
	if _, only := configChangeActions(gjagent.MutationActionsWith(query, s.apiRootActions())); !only {
		return configFailure("this change did NOT run: propose a configuration change on its own, as one gj_config mutation, apart from any data change"), nil, nil
	}
	// Anyone but an admin gets the engine's own answer to the mutation, run
	// as them: gj_config reads to them as a root that does not exist, so
	// nothing here tells them it does. Nothing is held.
	if !s.mayProposeConfigChange(ctx) {
		return s.configChangeAsCaller(ctx, query, variables, namespace), nil, nil
	}
	ownerID, _ := artifactUserID(ctx)
	// Refusals to an admin are policy: the agent reports them instead of
	// retrying, and nothing is held.
	if s.conf().Agent.ReadOnly {
		return configRefusal(errors.New("configuration changes are blocked: the agent is read-only on this server")), nil, nil
	}
	if controlPlaneTableReadOnly(s.conf(), s.metadataDB(), "gj_config") {
		return configRefusal(errors.New("configuration changes are blocked on this server: gj_config is read-only, so the agent cannot propose one; an admin updates the stored settings")), nil, nil
	}
	if !s.approvalsEnabled() {
		return configRefusal(errors.New("configuration changes from an agent are blocked on this server: it cannot hold a change for an admin's approval; " +
			"an admin makes the change from the console's admin pages, the deeporg CLI on the server")), nil, nil
	}

	version := s.conf().storeVersion
	if s.hasConfigStore() && version == "" {
		return configFailure("The configuration revision is unavailable. Review the current settings before proposing a change."), nil, nil
	}
	fingerprint, revision := s.configFingerprint(), ""
	if snap, err := s.catalogSnapshot(); err == nil && snap != nil {
		revision = snap.Revision
	}
	var vars json.RawMessage
	if variables != nil {
		raw, err := json.Marshal(variables)
		if err != nil {
			return nil, nil, err
		}
		vars = raw
	}
	proposal := &configProposal{version: version}
	var rc core.RequestConfig
	if namespace != "" {
		rc.SetNamespace(namespace)
	}
	res, err := s.gj().GraphQL(withConfigProposal(ctx, proposal), query, vars, &rc)
	if err == nil && res != nil && len(res.Errors) != 0 {
		err = errors.New(res.Errors[0].Message)
	}
	if err != nil {
		return map[string]any{"errors": []any{map[string]any{"message": err.Error()}}}, nil, nil
	}
	if proposal.patch == nil {
		return nil, nil, fmt.Errorf("this change did NOT run: it names no gj_config change")
	}
	if valid, _ := proposal.payload["valid"].(bool); !valid {
		errs := make([]any, 0)
		for _, message := range anySlice(proposal.payload["errors"]) {
			errs = append(errs, map[string]any{"message": fmt.Sprint(message)})
		}
		if len(errs) == 0 {
			errs = append(errs, map[string]any{"message": firstPayloadError(proposal.payload)})
		}
		return map[string]any{"errors": errs}, nil, nil
	}

	keys := make([]string, 0, len(proposal.patch))
	for key := range proposal.patch {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	summary := "change the configuration: " + strings.Join(keys, ", ")
	preview := map[string]any{
		"available":          true,
		"kind":               "config",
		"change_summary":     redactConfigJSON(jsonFieldValue(proposal.payload["change_summary_json"])),
		"findings":           redactConfigJSON(jsonFieldValue(proposal.payload["findings_json"])),
		"scope":              proposal.payload["scope"],
		"reload_mode":        proposal.payload["reload_mode"],
		"config_fingerprint": fingerprint,
		"catalog_revision":   revision,
		"config_revision":    version,
	}
	varsRaw, err := json.Marshal(map[string]any{"config_patch": proposal.patch})
	if err != nil {
		return nil, nil, err
	}
	// A pending approval can outlive this process. Keep only a redacted
	// copy for display and seal the original patch until approval. A secret
	// can also occur literally in the submitted mutation.
	if s.hasConfigStore() && len(plaintextSecretUpdatePaths(proposal.patch)) > 0 {
		sealed, err := sealStoredConfig(DeriveStoreSecret(s.conf().storeSealKey, "config-approval"), string(varsRaw))
		if err != nil {
			return nil, nil, err
		}
		varsRaw, err = json.Marshal(map[string]any{
			"config_patch":        redactedConfigValue(proposal.patch),
			"sealed_config_patch": sealed,
		})
		if err != nil {
			return nil, nil, err
		}
		document, _, err := gql.From("gj_config").Arg("id", "current").
			Update(gql.Param("config_patch")).Returning("id").Build()
		if err != nil {
			return nil, nil, err
		}
		query = document.String()
	}
	varsJSON := string(varsRaw)
	actions := []string{"gj_config.update"}
	role := runtimeRoleClass(ctx)
	accountID := workAccountID(ctx)
	hash := approvalHash(query, varsJSON, namespace, ownerID, role)
	ref := runThreadFrom(ctx)
	now := time.Now().UTC()
	expires := now.Add(s.approvalTTL())
	actionsJSON, _ := json.Marshal(actions)
	summaryJSON, _ := json.Marshal(map[string]any{"text": summary, "actions": actions, "kind": "config"})
	previewJSON, _ := json.Marshal(preview)
	origin := runOriginFrom(ctx)
	input := map[string]any{
		"id": "apr_" + taskRandomHex(), "thread_id": ref.threadID, "run_id": ref.runID,
		"query": query, "variables_json": varsJSON, "namespace": namespace, "actions": string(actionsJSON),
		"summary_json": string(summaryJSON), "preview_json": string(previewJSON), "hash": hash,
		"status": approvalStatusPending, "result_json": "", "error": "",
		"account_id": accountID, "owner_id": ownerID, "owner_role": role,
		"created_at": now.Format(time.RFC3339Nano), "expires_at": expires.Format(time.RFC3339Nano), "decided_at": "",
		"origin": origin.Origin, "watch_id": origin.WatchID, "event_id": origin.EventID, "profile": origin.Profile,
		"decided_by": "", "delegated_by": "", "run_as_id": "", "run_as_role": "",
		"expect_json": "", "outcome_status": "", "outcome_value": "", "outcome_due_at": "", "outcome_checked_at": "",
	}
	if _, err := s.internalStoreRows(ctx, s.storeQuery("approvals", approvalStoreFields).Insert(input)); err != nil {
		return nil, nil, fmt.Errorf("this change did NOT run: storing it for approval failed: %w", err)
	}
	s.notify(ctx, approvalPendingNotification(input, summary))
	shown := configApprovalAPIView(input, map[string]any{})
	approval := &gjagent.Approval{
		ID: stringFromAny(input["id"]), Hash: hash, Summary: summary,
		Query: stringFromAny(shown["query"]), Variables: shown["variables"],
		Preview: preview, ExpiresAt: expires.Format(time.RFC3339),
	}
	return map[string]any{"data": map[string]any{}}, approval, nil
}

// mayProposeConfigChange reports whether ctx is an admin, signed in and
// acting for themselves, whose agent may propose a configuration change.
func (s *graphjinService) mayProposeConfigChange(ctx context.Context) bool {
	_, ok := artifactUserID(ctx)
	return ok && runOriginFrom(ctx).DelegatedBy == "" && s.installationAdmin(ctx)
}

// configChangeAsCaller runs a configuration mutation as a caller who is not
// an admin, and returns only its errors. The request is an agent's, so
// mutateConfig refuses it even where gj_config is visible to that caller.
func (s *graphjinService) configChangeAsCaller(ctx context.Context, query string, variables any, namespace string) any {
	var vars json.RawMessage
	if variables != nil {
		if raw, err := json.Marshal(variables); err == nil {
			vars = raw
		}
	}
	var rc core.RequestConfig
	if namespace != "" {
		rc.SetNamespace(namespace)
	}
	res, err := s.gj().GraphQL(withAgentCaller(ctx), query, vars, &rc)
	switch {
	case err != nil:
		return annotateAgentPolicyErrors(configFailure(err.Error()))
	case res != nil && len(res.Errors) != 0:
		raw, _ := json.Marshal(map[string]any{"errors": res.Errors})
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return annotateAgentPolicyErrors(out)
	default:
		return configRefusal(errors.New("this change is not available to this caller"))
	}
}

// configFailure is a failed execution the agent may fix and retry.
func configFailure(message string) any {
	return map[string]any{"errors": []any{map[string]any{"message": message}}}
}

// configRefusal is a policy-final refusal: the message says "blocked", so it
// is marked access_blocked and the agent reports it instead of retrying.
func configRefusal(err error) any {
	return annotateAgentPolicyErrors(configFailure("this change did NOT run: " + err.Error()))
}

// jsonFieldValue is a *_json payload field as a value, whether it came back
// as a JSON string or already decoded.
func jsonFieldValue(v any) any {
	if text, ok := v.(string); ok {
		return parseJSONValue(text)
	}
	return v
}

func cloneJSONValue(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return v
	}
	return out
}

// --- deciding -----------------------------------------------------------------

// isConfigApproval reports whether a stored approval changes configuration.
func isConfigApproval(row map[string]any) bool {
	var actions []string
	_ = json.Unmarshal([]byte(stringMapValue(row, "actions")), &actions)
	touches, _ := configChangeActions(actions)
	return touches
}

// checkConfigApproval is what must hold, when an admin approves, for a held
// configuration change to run. A change that no longer matches the
// configuration it was checked against is settled as failed, never applied.
func (s *graphjinService) checkConfigApproval(ctx context.Context, row map[string]any) error {
	if isAgentCaller(ctx) {
		return fmt.Errorf("an agent cannot approve a configuration change: an admin approves it in the console")
	}
	if !s.installationAdmin(ctx) {
		return fmt.Errorf("only an admin can approve a configuration change")
	}
	if s.conf().Agent.ReadOnly || controlPlaneTableReadOnly(s.conf(), s.metadataDB(), "gj_config") {
		return fmt.Errorf("configuration changes are switched off on this server, so the approval cannot run")
	}
	preview := mapFromAny(parseJSONValue(stringMapValue(row, "preview_json")))
	stale := stringFromAny(preview["config_fingerprint"]) != s.configFingerprint()
	if s.hasConfigStore() {
		version := stringFromAny(preview["config_revision"])
		if version == "" {
			stale = true
		} else if _, err := s.configEditRevision(ctx, version); err != nil {
			stale = true
		}
	}
	if revision := stringFromAny(preview["catalog_revision"]); revision != "" {
		if snap, err := s.catalogSnapshot(); err == nil && snap != nil && snap.Revision != revision {
			stale = true
		}
	}
	if stale {
		_, _ = s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusFailed, message: errStaleConfigApproval.Error()})
		return errStaleConfigApproval
	}
	return nil
}

var errStaleConfigApproval = errors.New("the configuration has changed since this change was proposed, so it was not applied; ask the agent for a fresh proposal")

// applyConfigApproval applies an approved configuration change as the admin
// who approved it, through the same preview and apply steps as an admin's
// own gj_config call.
func (s *graphjinService) applyConfigApproval(ctx context.Context, row map[string]any) (status, resultJSON, errText string) {
	vars := mapFromAny(parseJSONValue(stringMapValue(row, "variables_json")))
	if sealed, ok := vars["sealed_config_patch"]; ok {
		if !s.hasConfigStore() || strings.TrimSpace(s.conf().storeSealKey) == "" {
			return approvalStatusFailed, "", "configuration store key unavailable for this approval"
		}
		raw, err := openStoredConfig(DeriveStoreSecret(s.conf().storeSealKey, "config-approval"), stringFromAny(sealed))
		if err != nil {
			return approvalStatusFailed, "", "could not open the sealed configuration change"
		}
		vars = mapFromAny(parseJSONValue(raw))
	}
	patch := mapFromAny(vars["config_patch"])
	original := mapFromAny(parseJSONValue(stringMapValue(row, "preview_json")))
	version := stringFromAny(original["config_revision"])
	if s.hasConfigStore() && version == "" {
		return approvalStatusFailed, "", errStaleConfigApproval.Error()
	}
	ms := &mcpServer{service: s, ctx: ctx}
	run := func(mode, previewID, revision string) map[string]any {
		args := make(map[string]any, len(patch)+3)
		for key, value := range patch {
			args[key] = value
		}
		args["mode"] = mode
		if previewID != "" {
			args["preview_id"] = previewID
		}
		if revision != "" {
			args["expected_catalog_revision"] = revision
		}
		if version != "" {
			args["expected_config_revision"] = version
		}
		res, err := ms.handleUpdateCurrentConfig(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
		return mcpResultPayload(res, err)
	}
	revision := stringFromAny(original["catalog_revision"])
	previewed := run("preview", "", revision)
	if previewed["success"] == false || stringFromAny(previewed["preview_id"]) == "" {
		return approvalStatusFailed, "", firstPayloadError(previewed)
	}
	payload := run("apply", stringFromAny(previewed["preview_id"]), revision)
	raw, _ := json.Marshal(redactConfigJSON(cloneJSONValue(payload)))
	if payload["success"] == false || payload["applied"] == false {
		return approvalStatusFailed, string(raw), firstPayloadError(payload)
	}
	return approvalStatusExecuted, string(raw), ""
}

// configApprovalAPIView hides a held configuration change's secrets from
// whoever reads the approval: the patch is shown redacted, and so is the
// mutation text, which is rebuilt from the redacted patch. The stored row
// keeps the real patch, which only the apply step reads.
func configApprovalAPIView(row, out map[string]any) map[string]any {
	if !isConfigApproval(row) {
		return out
	}
	vars := mapFromAny(redactConfigJSON(parseJSONValue(stringMapValue(row, "variables_json"))))
	delete(vars, "sealed_config_patch")
	out["variables"] = vars
	patch, _ := json.Marshal(vars["config_patch"])
	out["query"] = `mutation { gj_config(id: "current", update: ` + string(patch) + `) { id } }`
	if result := out["result"]; result != nil {
		out["result"] = redactConfigJSON(result)
	}
	return out
}

// proposeConfigChange is execute_graphql's answer to a configuration change
// from an MCP client acting for someone: held for an admin to approve in the
// console, or refused, and never applied.
func (ms *mcpServer) proposeConfigChange(ctx context.Context, args map[string]any, query string, varsJSON json.RawMessage, namespace string) (*mcp.CallToolResult, error) {
	var vars any
	if len(varsJSON) != 0 {
		_ = json.Unmarshal(varsJSON, &vars)
	}
	out, approval, err := ms.service.proposeConfigChange(ctx, query, vars, namespace)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if approval == nil {
		return ms.toolResultJSON("execute_graphql", args, out)
	}
	return ms.toolResultJSON("execute_graphql", args, map[string]any{
		"status": "needs_approval",
		"held_for_approval": map[string]any{
			"id": approval.ID, "hash": approval.Hash, "summary": approval.Summary,
			"preview": approval.Preview, "expires_at": approval.ExpiresAt,
		},
		"message": "This configuration change did NOT run: it is held as " + approval.ID +
			" until an admin approves it in the console. Nothing has changed yet.",
	})
}

// serverSurfaceRoots are the GraphJin roots about the server itself rather
// than anyone's data: its configuration, its security policy and its runtime
// health. A caller who may not read one, and is not an admin, is not told it
// exists: no catalog card, capability row, help topic or error names it.
var serverSurfaceRoots = []string{"gj_config", "gj_security", "gj_runtime"}

// hiddenServerRoots lists the server surface roots the caller may not know
// exist, in serverSurfaceRoots order.
func (s *graphjinService) hiddenServerRoots(ctx context.Context) []string {
	if s == nil || s.conf() == nil || s.callerIsAdmin(ctx) {
		return nil
	}
	role := runtimeRoleClass(ctx)
	var hidden []string
	for _, root := range serverSurfaceRoots {
		if !systemRootAllowed(s.conf(), root, systemActionRead, role) {
			hidden = append(hidden, root)
		}
	}
	return hidden
}

// callerSeesConfig reports whether the caller may know the server's
// configuration exists: it may read gj_config, or it is an admin.
func (s *graphjinService) callerSeesConfig(ctx context.Context) bool {
	return !slices.Contains(s.hiddenServerRoots(ctx), "gj_config")
}

// configCatalogCards are the cards and capability rows, beyond the config
// and config_recipe kinds, that are about the server's configuration.
var configCatalogCards = []string{
	"help:config", "entrypoint.catalog.config_security",
	"capability.gj_config.update", systemCapabilityRowID("gj_config.update"),
	systemCapabilityRowID("graphjin_config_docs"),
}

// serverRootCatalogIDs are the ids of the cards and capability rows about
// root, for a filter that cannot match by kind or title.
func serverRootCatalogIDs(root string) []string {
	ids := []string{"help:" + strings.TrimPrefix(root, "gj_")}
	switch root {
	case "gj_config":
		ids = append(ids, configCatalogCards...)
	default:
		ids = append(ids, systemCapabilityRowID(root+".query"))
	}
	return ids
}

// serverRootCatalogCard reports whether a catalog card is about root: its
// help card, its capability rows and, for gj_config, the config and recipe
// kinds, the documentation and the entry point that leads to them.
func serverRootCatalogCard(root string, card core.CatalogCard) bool {
	switch card.Kind {
	case "config", "config_recipe":
		if root == "gj_config" {
			return true
		}
	case "capability", "system_capability":
		if strings.HasPrefix(card.Title, root+".") || strings.HasPrefix(card.ID, systemCapabilityRowID(root+".")) || strings.HasPrefix(card.ID, "capability."+root+".") {
			return true
		}
	}
	if root == "gj_config" && slices.Contains(configCatalogCards, card.ID) {
		return true
	}
	return card.ID == "help:"+strings.TrimPrefix(root, "gj_")
}

// hiddenRootsCatalogCard is serverRootCatalogCard for any of roots.
func hiddenRootsCatalogCard(roots []string) func(core.CatalogCard) bool {
	return func(card core.CatalogCard) bool {
		for _, root := range roots {
			if serverRootCatalogCard(root, card) {
				return true
			}
		}
		return false
	}
}

// hiddenRootsCatalogRow is hiddenRootsCatalogCard for a gj_catalog row.
func hiddenRootsCatalogRow(roots []string) func(map[string]any) bool {
	drop := hiddenRootsCatalogCard(roots)
	return func(row map[string]any) bool {
		text := func(key string) string { s, _ := row[key].(string); return s }
		return drop(core.CatalogCard{ID: text("id"), Kind: text("kind"), Title: text("title")})
	}
}

// catalogWithoutRoots returns snap without the cards about roots, built once
// per snapshot and set of roots.
func (s *graphjinService) catalogWithoutRoots(snap *core.CatalogSnapshot, roots []string) *core.CatalogSnapshot {
	if snap == nil || len(roots) == 0 {
		return snap
	}
	key := hiddenCatalogKey{snap: snap, roots: strings.Join(roots, ",")}
	s.catalogMu.Lock()
	if view, ok := s.hiddenRootCatalogs[key]; ok {
		s.catalogMu.Unlock()
		return view
	}
	s.catalogMu.Unlock()

	view := snap.Without(hiddenRootsCatalogCard(roots))

	s.catalogMu.Lock()
	if s.hiddenRootCatalogs == nil || len(s.hiddenRootCatalogs) >= 2*maxContextCatalogSnapshots*len(serverSurfaceRoots) {
		s.hiddenRootCatalogs = make(map[hiddenCatalogKey]*core.CatalogSnapshot)
	}
	s.hiddenRootCatalogs[key] = view
	s.catalogMu.Unlock()
	return view
}

// hiddenCatalogKey names one catalog view: a snapshot without the cards of
// some server roots.
type hiddenCatalogKey struct {
	snap  *core.CatalogSnapshot
	roots string
}
