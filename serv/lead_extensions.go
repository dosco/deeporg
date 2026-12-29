package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Resolve names before targets. A higher-level definition reserves its name
// even on a bot where it is absent, including against legacy skill pins.
type extensionSkills struct {
	gjagent.LeadStore
	reserved map[string]bool
	docs     []gjagent.SkillDoc
	revision string
}

func (e extensionSkills) SkillCatalogVersion() string { return e.revision }

type managedSkillCatalogKey struct{}

func (e extensionSkills) hidden(d gjagent.SkillDoc) bool {
	return e.reserved[extensionDefinition{Kind: "skill", Name: d.Name}.key()]
}
func (e extensionSkills) Skills(ctx context.Context) ([]gjagent.SkillDoc, error) {
	if len(e.docs) != 0 {
		ctx = context.WithValue(ctx, managedSkillCatalogKey{}, true)
	}
	docs, err := e.LeadStore.Skills(ctx)
	if err != nil {
		return nil, err
	}
	return append(slices.Clone(e.docs), slices.DeleteFunc(slices.Clone(docs), e.hidden)...), nil
}

// Only the web chat executor and an authorized bot test set this key.
// A web thread ID by itself does not establish the origin of a request.
type connectorAccessKey struct{}
type connectorBotKey struct{}
type connectorAccess int

const (
	connectorWebChat connectorAccess = iota + 1
	connectorBotTest
)

func botTestContext(ctx context.Context, row map[string]any) context.Context {
	ctx = context.WithValue(ctx, botMemoryKey{}, "")
	owner, ok := artifactUserID(ctx)
	if ok && (owner == stringMapValue(row, "owner_id") || stringMapValue(row, "tier") == annotationTierApproved) {
		ctx = context.WithValue(ctx, connectorBotKey{}, stringMapValue(row, "id"))
		return context.WithValue(ctx, connectorAccessKey{}, connectorBotTest)
	}
	return ctx
}

type leadCapabilities struct {
	instructions, knowledge []string
	builtins                map[string]bool
	skills                  extensionSkills
	pinned                  []gjagent.SkillDoc
	connectors              []extensionView
	versions                []string
}

func (c *leadCapabilities) skill(v extensionView, enabled bool) {
	// Labels, suspension and bot targets can change the effective catalog
	// without changing the definition version.
	c.versions = append(c.versions, v.ID, v.Version)
	if !enabled {
		return
	}
	c.versions = append(c.versions, "enabled")
	doc := gjagent.SkillDoc{ID: v.ID, Name: v.Name, Description: v.Description, Content: v.Content}
	c.skills.docs = append(c.skills.docs, doc)
	if v.Target == "selected" {
		c.pinned = append(c.pinned, doc)
	}
}

func (c *leadCapabilities) connector(v extensionView, enabled bool) {
	if enabled {
		c.connectors = append(c.connectors, v)
	}
}

func (r leadRunner) attachExtensions(ctx context.Context, lead *gjagent.Lead, req *gjagent.Request) error {
	s := r.service
	if s == nil || s.conf() == nil || !s.profilesEnabled() {
		return nil
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		lead.DisabledBuiltins = map[string]bool{"remember": true, "follow_up": true}
		return nil
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return err
	}
	var pins []string
	if req.Profile != nil {
		cp := *req.Profile
		req.Profile = &cp
		pins = cp.ExtensionIDs
	}
	custom := req.Profile != nil
	caps := leadCapabilities{builtins: map[string]bool{}, skills: extensionSkills{LeadStore: lead.Store, reserved: reservedSkillNames(defs)}}
	for _, v := range defs {
		if kind := capabilityType(v.Kind); kind != nil && kind.resolve != nil {
			allowed := v.exclusion(workspaceScope(ctx).label, custom, pins) == ""
			kind.resolve(&caps, v, allowed)
			if allowed && (v.Kind == "instruction" || v.Kind == "knowledge") {
				lead.Guidance = append(lead.Guidance, gjagent.CapabilityUse{Kind: v.Kind, Name: v.Name, Scope: v.Scope})
			}
		}
	}
	lead.DisabledBuiltins = map[string]bool{}
	for name, allowed := range caps.builtins {
		lead.DisabledBuiltins[name] = !allowed
	}
	if bot, scoped := ctx.Value(botMemoryKey{}).(string); scoped {
		choice, err := st.choice(ctx, st.db, bot)
		if bot == "" || err != nil || choice.Mode == "off" {
			lead.DisabledBuiltins["remember"] = true
		}
	}
	lead.CheckBuiltin = func(callCtx context.Context, name string) bool { return st.builtinAllowed(callCtx, name, custom, pins) }
	caps.applyGuidance(req)
	// A matching definition can supply private context even on the default lead.
	if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil && len(caps.instructions)+len(caps.knowledge) != 0 {
		rec.mu.Lock()
		rec.audit.Inputs.Supplied = true
		rec.mu.Unlock()
	}
	if req.Profile != nil {
		req.Profile.Skills = slices.DeleteFunc(slices.Clone(req.Profile.Skills), caps.skills.hidden)
		req.Profile.Skills = append(req.Profile.Skills, caps.pinned...)
	}
	if lead.Store != nil && len(caps.versions) > 0 {
		caps.skills.revision = hashString(strings.Join(caps.versions, "/"))
		lead.Store = caps.skills
	}
	origin := runOriginFrom(ctx)
	if len(caps.connectors) == 0 || origin.Origin != approvalOriginChat || origin.RunAsID != "" || req.TaskID != "" || r.conf.HeldWritesOnly || st.key == "" {
		return nil
	}
	access, _ := ctx.Value(connectorAccessKey{}).(connectorAccess)
	if access != connectorWebChat && access != connectorBotTest {
		return nil
	}
	st.botID, _ = ctx.Value(connectorBotKey{}).(string)
	if access == connectorWebChat {
		ref := runThreadFrom(ctx)
		if ref.threadID == "" || ref.runID == "" {
			return nil
		}
		thread, err := s.ownedThreadStoreRow(ctx, ref.threadID)
		owner, _ := artifactUserID(ctx)
		st.botID = stringMapValue(thread, "profile")
		if effective := runThreadProfile(ctx); custom && effective != "" && effective != st.botID {
			saved := st.botID
			st.threadProfile, st.botID = &saved, effective
		}
		if err != nil || !matchesThreadOwner(thread, owner, workAccountID(ctx)) || threadHasSource(thread) || stringMapValue(thread, "channel") != "web" || !custom && stringMapValue(thread, "profile") != "" {
			return nil
		}
	}
	for _, v := range caps.connectors {
		g, err := st.grant(ctx, &v)
		if err == nil && access == connectorWebChat && len(g.Tools) == 0 && !v.ToolsBlocked {
			lead.MissingConnections = append(lead.MissingConnections, gjagent.ConnectionOption{ConnectionRequest: st.connectionRequest(v), Name: v.Name})
		}
		if err != nil || len(v.Tools) == 0 {
			continue
		}
		if access != connectorWebChat || r.conf.ReadOnly {
			v.writesDisabled = true
		}
		lead.Connectors = append(lead.Connectors, st.tools(connectorHTTP, v, g)...)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return errChatAccess
	}
	return nil
}

func (st extensionStore) connectionRequest(v extensionView) gjagent.ConnectionRequest {
	return gjagent.ConnectionRequest{ID: v.ID, Version: v.Version, Bot: st.botID}
}

func (st extensionStore) tools(c *http.Client, v extensionView, g connectorGrant) []gjagent.ConnectorTool {
	var mu sync.Mutex
	var tools []gjagent.ConnectorTool
	for i, t := range g.Catalog {
		if !v.permitsTool(t.Name) || !slices.Contains(g.Tools, t.Name) {
			continue
		}
		// Opaque IDs prevent remote names from colliding with built-ins or
		// becoming executable JS. Keep readable names in the tool description.
		name := fmt.Sprintf("mcp_%s_%d", hashString(v.ID)[:12], i)
		usage := gjagent.CapabilityUse{Kind: "mcp", Name: v.Name, Tool: t.Name, Scope: v.Scope, CredentialScope: v.CredentialScope}
		if t.Write {
			if v.WriteMode != "approval" || v.writesDisabled {
				continue
			}
			tools = append(tools, gjagent.ConnectorTool{Name: name, Usage: usage, Description: fmt.Sprintf("PROPOSE WRITE for human approval only. %s / %s — %s", v.Name, t.Name, t.Description), Parameters: t.Input,
				Propose: func(ctx context.Context, args map[string]any) (*gjagent.Approval, error) {
					mu.Lock()
					defer mu.Unlock()
					return st.proposeConnector(ctx, v, g, t, args)
				}})
			continue
		}
		tools = append(tools, gjagent.ConnectorTool{Name: name, Usage: usage, Connection: st.connectionRequest(v), Description: fmt.Sprintf("%s / %s — %s", v.Name, t.Name, t.Description), Parameters: t.Input,
			Call: func(ctx context.Context, args map[string]any) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
				defer cancel()
				raw, err := json.Marshal(args)
				if err != nil || len(raw) > 16<<10 || !st.current(ctx, v) {
					return nil, errConnector
				}
				// Refresh inside the checkpoint so a replay never contacts a server.
				result, err := gjagent.Checkpoint(ctx, "mcp_read", []any{v.ID, v.Version, v.Revision, v.policyVersion, t.Name, args}, false, func() (value any, callErr error) {
					started := time.Now()
					defer func() {
						if err := st.observe(ctx, v, "call", t.Name, started, callErr); err != nil && callErr == nil {
							value, callErr = nil, errConnector
						}
					}()
					if err := st.refresh(ctx, c, &v, &g); err != nil {
						return nil, err
					}
					return callConnector(ctx, c, v, g, t, args, func() bool { return st.current(ctx, v) })
				})
				if err != nil || !st.current(ctx, v) {
					return nil, errConnector
				}
				return result, nil
			},
		})
	}
	return tools
}
