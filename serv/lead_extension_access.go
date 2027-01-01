package serv

import (
	"context"
	"net/http"
	"slices"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// A preview never contacts the provider. Only return information the caller
// can see, even when a shared bot references an extension they cannot read.
type effectiveAccess struct {
	Items []accessItem `json:"items"`
}

type accessItem struct {
	ID              string `json:"id,omitempty"`
	Version         string `json:"version,omitempty"`
	Manage          bool   `json:"manage,omitempty"`
	Name            string `json:"name,omitempty"`
	Kind            string `json:"kind,omitempty"`
	Scope           string `json:"scope,omitempty"`
	Target          string `json:"target,omitempty"`
	Audience        string `json:"audience,omitempty"`
	Auth            string `json:"auth,omitempty"`
	CredentialScope string `json:"credential_scope,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Health          string `json:"health,omitempty"`
	WriteCount      int    `json:"write_count,omitempty"`
	ToolCount       int    `json:"tool_count,omitempty"`
}

func reservedSkillNames(defs []extensionView) map[string]bool {
	reserved := map[string]bool{}
	for _, v := range defs {
		if v.Kind == "skill" && v.Scope != "personal" {
			reserved[v.key()] = true
		}
	}
	return reserved
}

// Both the chat runtime and the preview resolve inheritance before applying
// the viewer's label, the bot target and the bot's explicit selections.
func (v extensionView) exclusion(label string, custom bool, pins []string) string {
	switch {
	case v.Inactive != "":
		return "shadowed_" + v.Inactive
	case !v.allows(label):
		return "label"
	case v.Blocked != "":
		return v.Blocked
	case v.Target == "all":
		return ""
	case v.Target == "default":
		if custom {
			return "default_only"
		}
	case v.Target == "custom":
		if !custom {
			return "custom_only"
		}
	case v.Target == "selected":
		if !custom {
			return "custom_only"
		}
		if !slices.Contains(pins, v.ID) {
			return "not_selected"
		}
	default:
		return "unavailable"
	}
	return ""
}

func (s *graphjinService) serveEffectiveAccess(ctx context.Context, w http.ResponseWriter, r *http.Request, id string) {
	if isAgentCaller(ctx) || !consoleSameOrigin(r) {
		workspaceError(w, 403, "Access preview unavailable.")
		return
	}
	preview, status, message := s.effectiveBotAccess(ctx, id, r.URL.Query().Get("chat") == "1")
	if status != 0 {
		workspaceError(w, status, message)
		return
	}
	writeJSONStatus(w, 200, preview)
}

func (s *graphjinService) effectiveBotAccess(ctx context.Context, id string, chat bool) (effectiveAccess, int, string) {
	st, err := s.extensionStore(ctx)
	if err != nil {
		return effectiveAccess{}, 403, "Access preview unavailable."
	}
	custom := id != "default"
	var profile gjagent.ProfileInstructions
	if custom {
		row, err := s.visibleProfileRow(ctx, id)
		if err != nil || row == nil || stringMapValue(row, "target_ref") != "" {
			return effectiveAccess{}, 404, "Bot unavailable."
		}
		instructions := s.botInstructions(ctx, row)
		if instructions == nil {
			return effectiveAccess{}, 409, "This bot has a pinned skill you cannot use. Ask its owner to update it."
		}
		profile = *instructions
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return effectiveAccess{}, 503, "Could not load extensions."
	}
	preview := effectiveAccess{Items: []accessItem{}}
	editable := s.extensionScopes(ctx)
	label := workspaceScope(ctx).label
	builtin := map[string]bool{}
	memoryOff := false
	if chat && custom {
		choice, err := st.choice(ctx, st.db, id)
		memoryOff = err != nil || choice.Mode == "off"
	}
	seen := map[string]bool{}
	for _, v := range defs {
		if v.Kind == "bot" {
			continue
		}
		if v.Kind == "builtin" {
			builtin[v.Name] = true
		}
		if !v.allows(label) && (chat || !slices.Contains(editable, v.Scope)) {
			continue
		}
		seen[v.ID] = true
		item := accessItem{
			Name: v.Name, Kind: v.Kind, Scope: v.Scope, Target: v.Target, Audience: v.Audience,
			Auth: v.Auth, CredentialScope: v.CredentialScope,
			Reason: v.exclusion(label, custom, profile.ExtensionIDs),
		}
		if chat && v.Kind == "builtin" && v.Name == "remember" && memoryOff && item.Reason == "" {
			item.Reason = "memory_off"
		}
		if chat && v.Kind == "mcp" {
			item.ID, item.Version = v.ID, v.Version
			item.Manage = v.CredentialScope == "account" && slices.Contains(editable, "account") || v.CredentialScope == "installation" && s.installationAdmin(ctx)
		}
		if item.Reason == "" && v.Kind == "mcp" {
			item.ToolCount, item.WriteCount, item.Reason, item.Health = st.connectionAccess(ctx, v, editable, s.conf().Agent.HeldWritesOnly, chat)
			if chat && (v.CredentialScope == "account" || v.CredentialScope == "installation") && (item.Reason == "connect" || item.Reason == "choose_tools") {
				item.Reason = "waiting_admin"
			}
		}
		preview.Items = append(preview.Items, item)
	}
	if chat {
		for _, name := range []string{"remember", "follow_up"} {
			if builtin[name] || !s.builtinEnabled(name) {
				continue
			}
			item := accessItem{Kind: "builtin", Name: name, Target: "all"}
			if name == "remember" && memoryOff {
				item.Reason = "memory_off"
			}
			preview.Items = append(preview.Items, item)
		}
	}
	for _, pin := range profile.ExtensionIDs {
		if !chat && !seen[pin] {
			preview.Items = append(preview.Items, accessItem{Reason: "missing_pin"})
		}
	}
	if store := s.leadStore(); store != nil {
		docs, err := store.Skills(ctx)
		if err != nil {
			return effectiveAccess{}, 503, "Could not load the skill library."
		}
		reserved := extensionSkills{reserved: reservedSkillNames(defs)}
		for i, doc := range append(profile.Skills, docs...) {
			if seen[doc.ID] {
				continue
			}
			seen[doc.ID] = true
			item := accessItem{Name: doc.Name, Kind: "skill", Scope: "library", Target: "on_demand"}
			if i < len(profile.Skills) {
				item.Target = "pinned"
			}
			if reserved.hidden(doc) {
				item.Reason = "reserved_name"
			}
			preview.Items = append(preview.Items, item)
		}
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return effectiveAccess{}, 403, "Access changed."
	}
	return preview, 0, ""
}

func (st extensionStore) connectionAccess(ctx context.Context, v extensionView, editable []string, heldWritesOnly, chat bool) (int, int, string, string) {
	if st.key == "" || heldWritesOnly {
		return 0, 0, "unavailable", ""
	}
	g, err := st.grant(ctx, &v)
	switch {
	case err != nil:
		return 0, 0, "unavailable", ""
	case len(v.Tools) > 0:
		if chat || v.CredentialScope != "installation" {
			h, err := st.health(ctx, v, g)
			if err != nil {
				return 0, 0, "unavailable", ""
			}
			if h != nil && v.CredentialScope == "installation" {
				// Do not expose activity or check results from other accounts.
				if h.Status != "healthy" && h.Status != "unchecked" {
					return 0, 0, "waiting_admin", ""
				}
			} else if h != nil {
				return v.ToolCount, v.WriteCount, "", h.Status
			}
		}
		return v.ToolCount, v.WriteCount, "", ""
	case len(g.Tools) > 0:
		return 0, 0, "tools_blocked", ""
	case !v.canConnect(ctx, st, editable):
		return 0, 0, "waiting_admin", ""
	case v.Revision == "":
		return 0, 0, "connect", ""
	default:
		return 0, 0, "choose_tools", ""
	}
}
