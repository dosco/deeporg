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
type connectorAccess int

const (
	connectorWebChat connectorAccess = iota + 1
	connectorBotTest
)

func botTestContext(ctx context.Context, row map[string]any) context.Context {
	ctx = context.WithValue(ctx, botMemoryKey{}, "")
	owner, ok := artifactUserID(ctx)
	if ok && (owner == stringMapValue(row, "owner_id") || stringMapValue(row, "tier") == annotationTierApproved) {
		return context.WithValue(ctx, connectorAccessKey{}, connectorBotTest)
	}
	return ctx
}

func (r leadRunner) attachExtensions(ctx context.Context, lead *gjagent.Lead, req *gjagent.Request) error {
	s := r.service
	if s == nil || s.conf() == nil || !s.profilesEnabled() {
		return nil
	}
	st, err := s.extensionStore(ctx)
	if err != nil {
		return nil
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return err
	}
	if len(defs) == 0 {
		return nil
	}
	var pins []string
	if req.Profile != nil {
		cp := *req.Profile
		req.Profile = &cp
		pins = cp.ExtensionIDs
	}
	skills := extensionSkills{LeadStore: lead.Store, reserved: map[string]bool{}}
	var pinned []gjagent.SkillDoc
	var connectors []extensionView
	var versions []string
	for _, v := range defs {
		if v.Kind == "skill" {
			versions = append(versions, v.ID, v.Version)
		}
		if v.Kind == "skill" && v.Scope != "personal" {
			skills.reserved[v.key()] = true
		}
		if !v.allows(workspaceScope(ctx).label) || !v.applies(req.Profile != nil, pins) {
			continue
		}
		switch v.Kind {
		case "skill":
			// Label assignments and bot targets can change the effective catalog
			// without changing any definition version.
			versions = append(versions, "enabled")
			doc := gjagent.SkillDoc{ID: v.ID, Name: v.Name, Description: v.Description, Content: v.Content}
			skills.docs = append(skills.docs, doc)
			if v.Target == "selected" {
				pinned = append(pinned, doc)
			}
		case "mcp":
			connectors = append(connectors, v)
		}
	}
	if req.Profile != nil {
		req.Profile.Skills = slices.DeleteFunc(slices.Clone(req.Profile.Skills), skills.hidden)
		req.Profile.Skills = append(req.Profile.Skills, pinned...)
	}
	if lead.Store != nil && len(versions) > 0 {
		skills.revision = hashString(strings.Join(versions, "/"))
		lead.Store = skills
	}
	origin := runOriginFrom(ctx)
	if len(connectors) == 0 || origin.Origin != approvalOriginChat || origin.RunAsID != "" || req.TaskID != "" || r.conf.HeldWritesOnly || st.key == "" {
		return nil
	}
	access, _ := ctx.Value(connectorAccessKey{}).(connectorAccess)
	if access != connectorWebChat && access != connectorBotTest {
		return nil
	}
	if access == connectorWebChat {
		ref := runThreadFrom(ctx)
		if ref.threadID == "" || ref.runID == "" {
			return nil
		}
		thread, err := s.ownedThreadStoreRow(ctx, ref.threadID)
		owner, _ := artifactUserID(ctx)
		if err != nil || !matchesThreadOwner(thread, owner, workAccountID(ctx)) || threadHasSource(thread) || stringMapValue(thread, "channel") != "web" || req.Profile == nil && stringMapValue(thread, "profile") != "" {
			return nil
		}
	}
	for _, v := range connectors {
		g, err := st.grant(ctx, &v)
		if err != nil || len(g.Tools) == 0 {
			continue
		}
		lead.Connectors = append(lead.Connectors, st.tools(connectorHTTP, v, g)...)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return errChatAccess
	}
	return nil
}

func (st extensionStore) tools(c *http.Client, v extensionView, g connectorGrant) []gjagent.ConnectorTool {
	var mu sync.Mutex
	var tools []gjagent.ConnectorTool
	for i, t := range g.Catalog {
		if !slices.Contains(g.Tools, t.Name) {
			continue
		}
		// Opaque IDs prevent remote names from colliding with built-ins or
		// becoming executable JS. Keep readable names in the tool description.
		name := fmt.Sprintf("mcp_%s_%d", hashString(v.ID)[:12], i)
		tools = append(tools, gjagent.ConnectorTool{Name: name, Description: fmt.Sprintf("%s / %s — %s", v.Name, t.Name, t.Description), Parameters: t.Input,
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
				result, err := gjagent.Checkpoint(ctx, "mcp_read", []any{v.ID, v.Version, v.Revision, t.Name, args}, false, func() (any, error) {
					if err := st.refresh(ctx, c, &v, &g); err != nil {
						return nil, errConnector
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
