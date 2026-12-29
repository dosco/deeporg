package serv

import (
	"context"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Templates are reviewed locally. Browsing the catalog never contacts a
// provider and installing uses the same validation as a handwritten definition.
var capabilityCatalog = []extensionDefinition{
	{Kind: "bot", Name: "Incident coordinator", Target: "default", Description: "Summarize an incident for the next shift.", Content: "Build a timeline of verified events. Identify affected services, unresolved questions and the person responsible for each next step."},
	{Kind: "skill", Name: "Shift handoff", Target: "custom", Description: "Prepare the next shift for unresolved work.", Content: "Group open items by urgency. For each item include the owner, last verified update and next step. Separate confirmed deadlines from estimates. Flag missing owners and cite the supporting records."},
	{Kind: "skill", Name: "Metric investigation", Target: "all", Description: "Explain a change in a business metric.", Content: "Confirm the metric definition and comparison periods. Compare complete periods using the same filters. Break the change down by contributing segment and reconcile the totals. Distinguish evidence from possible causes."},
	{Kind: "skill", Name: "Customer briefing", Target: "selected", Description: "Summarize a customer before a meeting.", Content: "Verify which customer the user means. Summarize recent activity, open issues and upcoming commitments with dates and sources. End with unanswered questions. Do not infer sentiment."},
	{Kind: "mcp", Name: "Linear", Target: "selected", URL: "https://mcp.linear.app/mcp", Auth: "oauth", Description: "Work with issues and projects in Linear."},
	{Kind: "mcp", Name: "Notion", Target: "selected", URL: "https://mcp.notion.com/mcp", Auth: "oauth", Description: "Work with pages and databases in Notion."},
	{Kind: "instruction", Name: "Evidence first", Target: "all", Description: "Set a consistent standard for answers.", Content: "Lead with the finding. Include the reporting period, cite the evidence and call out missing data. Label estimates explicitly."},
	{Kind: "knowledge", Name: "Business glossary", Target: "custom", Description: "Define terms and reporting conventions for your team."},
	{Kind: "builtin", Name: "remember", Target: "all", Description: "Save a preference or fact for future conversations."},
	{Kind: "builtin", Name: "follow_up", Target: "all", Description: "Schedule a check-back in the current conversation."},
}

func validateGuidance(in *extensionCommand, _ extensionStore) bool {
	in.Description = strings.TrimSpace(in.Description)
	in.Content = strings.TrimSpace(in.Content)
	return in.URL+in.Auth+in.ClientID+in.Scopes == "" && in.Name != "" && len(in.Name) <= maxSkillNameBytes && len(in.Description) <= maxSkillDescriptionBytes && in.Content != "" && len(in.Content) <= 8192
}

func validateBuiltin(in *extensionCommand, _ extensionStore) bool {
	if in.URL+in.Auth+in.ClientID+in.Scopes+in.Content+in.Description != "" {
		return false
	}
	for _, entry := range capabilityCatalog {
		if entry.Kind == "builtin" && entry.Name == in.Name {
			in.Description = entry.Description
			return true
		}
	}
	return false
}

func (c *leadCapabilities) guidance(v extensionView, enabled bool) {
	if !enabled {
		return
	}
	text := v.Name + "\n" + v.Content
	if v.Kind == "knowledge" {
		c.knowledge = append(c.knowledge, text)
	} else {
		c.instructions = append(c.instructions, text)
	}
}

func (c *leadCapabilities) builtin(v extensionView, enabled bool) {
	// A hidden or disabled definition still reserves the tool across lower scopes.
	if v.Inactive == "" {
		c.builtins[v.Name] = enabled
	}
}

func (c *leadCapabilities) applyGuidance(req *gjagent.Request) {
	if len(c.instructions)+len(c.knowledge) == 0 {
		return
	}
	if req.Profile == nil {
		req.Profile = &gjagent.ProfileInstructions{}
	}
	appendText := func(dest *string, values []string) {
		if len(values) == 0 {
			return
		}
		*dest = strings.TrimSpace(strings.Join(values, "\n\n") + "\n\n" + *dest)
	}
	appendText(&req.Profile.Instructions, c.instructions)
	appendText(&req.Profile.Knowledge, c.knowledge)
}

func (s *graphjinService) builtinEnabled(name string) bool {
	if s == nil || s.conf() == nil || s.conf().Agent.ReadOnly {
		return false
	}
	switch name {
	case "remember":
		return !s.conf().Agent.HeldWritesOnly && s.memoryEnabled()
	case "follow_up":
		return s.followUpsEnabled()
	}
	return false
}

// These optional tools already exist on eligible leads. Rules restrict
// availability. They never grant access to a store or a scheduler.
func (st extensionStore) builtinAllowed(ctx context.Context, name string, custom bool, pins []string) bool {
	if !core.SourceAccessStillCurrent(ctx) || capabilityMemberKey(ctx) != st.owner {
		return false
	}
	defs, err := st.definitions(ctx)
	if err != nil {
		return false
	}
	for _, v := range defs {
		if v.Kind == "builtin" && v.Name == name && v.Inactive == "" {
			return v.exclusion(workspaceScope(ctx).label, custom, pins) == ""
		}
	}
	return true
}
