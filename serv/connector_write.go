package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

const connectorApprovalPrefix = "apr_mcp_"

// The approval hash covers this snapshot and the exact argument JSON. No
// access token, saved grant or executable provider response goes in the row.
type connectorIntent struct {
	Account, Thread, Run, Bot                  string
	Capability, Version, Policy, Access, Grant string
	Server, Tool, Spec, Owner                  string
	// An explicit @mention selects a different bot for this turn only.
	// A pointer distinguishes a saved primary bot from older approvals.
	Revenue       *standingDelivery `json:"revenue,omitempty"`
	ThreadProfile *string           `json:"thread_profile,omitempty"`
}

func (s *graphjinService) connectorWritesEnabled(ctx context.Context) bool {
	return s != nil && systemRootActionEnabled(s.conf(), approvalsRootTable, systemActionConnectorWrite) &&
		s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) && s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)
}

func connectorSpec(t connectorTool) string {
	b, _ := json.Marshal(t)
	return hashString(string(b))
}

func connectorAccessVersion(ctx context.Context) string {
	p := workspaceScope(ctx)
	return hashString(p.version + "\x00" + p.label)
}

func (st extensionStore) proposeConnector(ctx context.Context, v extensionView, g connectorGrant, t connectorTool, args map[string]any) (*gjagent.Approval, error) {
	s := st.service
	ref := runThreadFrom(ctx)
	_, ok := artifactUserID(ctx)
	origin := runOriginFrom(ctx)
	if !ok || !s.connectorWritesEnabled(ctx) || !t.Write || v.WriteMode != "approval" || v.Scope == "personal" || !v.permitsTool(t.Name) || !slices.Contains(v.Tools, t.Name) ||
		ctx.Value(connectorAccessKey{}) != connectorWebChat || ref.threadID == "" || ref.runID == "" || origin.Origin != approvalOriginChat || origin.RunAsID != "" || origin.DelegatedBy != "" || !st.current(ctx, v) {
		return nil, errConnector
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil || len(raw) > 16<<10 || g.Token != nil && ((g.Token.AccessToken != "" && strings.Contains(string(raw), g.Token.AccessToken)) || (g.Token.RefreshToken != "" && strings.Contains(string(raw), g.Token.RefreshToken))) {
		return nil, errConnector
	}
	intent := st.connectorBinding(ctx, v, t)
	intent.Thread, intent.Run, intent.ThreadProfile = ref.threadID, ref.runID, st.threadProfile
	return s.storeConnectorProposal(ctx, intent, v.Name, raw, connectorApprovalPrefix+hashString(st.owner + "/" + ref.threadID + "/" + ref.runID)[:40], approvalOriginChat)
}

func (st extensionStore) connectorBinding(ctx context.Context, v extensionView, t connectorTool) connectorIntent {
	who := v.CredentialScope
	if who == "" {
		who = "personal"
	}
	return connectorIntent{Account: workAccountID(ctx), Bot: st.botID, Capability: v.ID, Version: v.Version, Policy: v.policyVersion, Access: connectorAccessVersion(ctx), Grant: connectionKey(v.ID, v.grantOwner(ctx, st), v.Revision), Server: v.URL, Tool: t.Name, Spec: connectorSpec(t), Owner: who}
}

func (s *graphjinService) storeConnectorProposal(ctx context.Context, intent connectorIntent, name string, raw []byte, id, origin string) (*gjagent.Approval, error) {
	owner, ok := artifactUserID(ctx)
	if !ok || !s.connectorWritesEnabled(ctx) {
		return nil, errConnector
	}
	query, _ := json.Marshal(intent)
	role, ns := runtimeRoleClass(ctx), s.reviewNamespace(ctx)
	hash := approvalHash(string(query), string(raw), ns, owner, role)
	return gjagent.Checkpoint(ctx, "mcp_propose", hash, true, func() (*gjagent.Approval, error) {
		now := time.Now().UTC()
		expires := now.Add(s.approvalTTL()).Format(time.RFC3339Nano)
		summary := "Run " + intent.Tool + " on " + name
		preview := map[string]any{"kind": "mcp", "available": false, "server": intent.Server, "tool": intent.Tool, "connection": intent.Owner, "arguments": string(raw)}
		details, _ := json.Marshal(map[string]string{"text": summary})
		encoded, _ := json.Marshal(preview)
		row := map[string]any{
			"id": id, "thread_id": intent.Thread, "run_id": intent.Run, "profile": intent.Bot, "origin": origin,
			"account_id": intent.Account, "owner_id": owner, "owner_role": role, "namespace": ns, "hash": hash,
			"query": string(query), "variables_json": string(raw), "actions": `["connector.write"]`,
			"summary_json": string(details), "preview_json": string(encoded), "status": approvalStatusPending,
			"created_at": now.Format(time.RFC3339Nano), "expires_at": expires,
		}
		if _, err := s.internalStoreRows(ctx, s.storeQuery("approvals", approvalStoreFields).Insert(row)); err != nil {
			return nil, errConnector
		}
		s.notify(ctx, approvalPendingNotification(row, summary))
		return &gjagent.Approval{ID: id, Hash: hash, Summary: summary, Query: string(query), Preview: preview, ExpiresAt: expires}, nil
	})
}

func (s *graphjinService) connectorTargetCurrent(ctx context.Context, in connectorIntent, v extensionView) bool {
	if !s.connectorWritesEnabled(ctx) || in.Access != connectorAccessVersion(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return false
	}
	if in.Revenue != nil {
		return s.standingDeliveryCurrent(ctx, in)
	}
	thread, err := s.ownedThreadStoreRow(ctx, in.Thread)
	owner, _ := artifactUserID(ctx)
	saved := in.Bot
	if in.ThreadProfile != nil {
		saved = *in.ThreadProfile
	}
	if err != nil || !matchesThreadOwner(thread, owner, in.Account) || threadHasSource(thread) || stringMapValue(thread, "channel") != "web" || stringMapValue(thread, "profile") != saved {
		return false
	}
	var pins []string
	if in.Bot != "" {
		// Re-resolve the exact bot whose permissions the proposal used.
		p, err := s.resolveThreadBot(ctx, map[string]any{"profile": in.Bot})
		if err != nil || p == nil {
			return false
		}
		pins = p.ExtensionIDs
	}
	return v.exclusion(workspaceScope(ctx).label, in.Bot != "", pins) == ""
}

// No autonomous approval, continuation, dry run or retry is allowed for an
// external effect. If the process dies after claiming, the claim stays closed.
func (s *graphjinService) decideConnector(ctx context.Context, row map[string]any, decision string) (map[string]any, error) {
	if isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) || stringMapValue(row, "account_id") != workAccountID(ctx) || stringMapValue(row, "namespace") != s.reviewNamespace(ctx) {
		return nil, errApprovalNotFound
	}
	if decision == "reject" {
		return s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusRejected})
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var in connectorIntent
	var args map[string]any
	raw := stringMapValue(row, "variables_json")
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if json.Unmarshal([]byte(stringMapValue(row, "query")), &in) != nil || dec.Decode(&args) != nil || args == nil ||
		in.Account != workAccountID(ctx) || in.Thread != stringMapValue(row, "thread_id") || in.Run != stringMapValue(row, "run_id") || in.Bot != stringMapValue(row, "profile") || runtimeRoleClass(ctx) != stringMapValue(row, "owner_role") {
		return nil, errApprovalStale
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return nil, errApprovalStale
	}
	st.botID = in.Bot
	defs, err := st.definitions(ctx)
	i := slices.IndexFunc(defs, func(v extensionView) bool { return v.ID == in.Capability })
	if err != nil || i < 0 {
		return nil, errApprovalStale
	}
	v := defs[i]
	if v.Kind != "mcp" || v.Scope == "personal" || v.WriteMode != "approval" || v.Version != in.Version || v.policyVersion != in.Policy || v.URL != in.Server || !s.connectorTargetCurrent(ctx, in, v) {
		return nil, errApprovalStale
	}
	g, err := st.grant(ctx, &v)
	if err != nil || in.Grant != connectionKey(v.ID, v.grantOwner(ctx, st), v.Revision) || !slices.Contains(v.Tools, in.Tool) {
		return nil, errApprovalStale
	}
	j := slices.IndexFunc(g.Catalog, func(t connectorTool) bool { return t.Write && t.Name == in.Tool && connectorSpec(t) == in.Spec })
	if j < 0 {
		return nil, errApprovalStale
	}
	tool := g.Catalog[j]
	if err := s.claimApproval(ctx, row); err != nil {
		return nil, err
	}
	current := func() bool {
		return approvalStatus(row, time.Now().UTC()) == approvalStatusPending && st.current(ctx, v) && s.connectorTargetCurrent(ctx, in, v)
	}
	start := time.Now()
	sent := false
	runErr := func() error {
		if !current() {
			return errSkillChanged
		}
		if err := st.refresh(ctx, connectorHTTP, &v, &g); err != nil {
			return err
		}
		callCtx := context.WithValue(ctx, approvedConnectorCall{}, approvedConnectorCall{tool: tool.Name, arguments: raw})
		client, catalog, err := openConnector(callCtx, connectorHTTP, v, g)
		if err != nil {
			return err
		}
		defer client.Close()
		if !slices.ContainsFunc(catalog, func(t connectorTool) bool { return reflect.DeepEqual(t, tool) }) {
			return errToolsChanged
		}
		if !current() {
			return errSkillChanged
		}
		sent = true
		result, err := client.CallToolWithContext(ctx, tool.Name, args)
		_, content := result["content"].([]any)
		_, structured := result["structuredContent"].(map[string]any)
		if err != nil || !content && !structured || result["isError"] != nil && result["isError"] != false {
			return client.failure(callCtx)
		}
		return nil
	}()
	status, message := approvalStatusExecuted, ""
	if runErr != nil {
		status, message = approvalStatusFailed, "The connector changed or could not be checked. No write was sent."
		if sent {
			message = "The provider did not confirm the change. Check the provider before trying again."
		}
	}
	done, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	event := st.observation(done, v, "write", in.Tool, start, runErr)
	activity, err := st.activityArgs(done, event)
	if err != nil {
		return nil, err
	}
	settled, err := s.transitionApproval(done, row, approvalChange{from: approvalStatusApproved, status: status, message: message, activity: activity})
	if err != nil {
		return nil, fmt.Errorf("could not record connector outcome, check the provider before trying again: %w", err)
	}
	if runErr == nil {
		s.observeConnector(done, v, st.botID, true)
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) && !errors.Is(runErr, errSkillChanged) {
		st.notifyConnectionOwner(done, v, event)
	}
	return settled, nil
}
