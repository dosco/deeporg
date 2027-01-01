package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// The optional Ax decision sees only the user's words and a description of
// one lookup. No account inventory, private results or grant IDs are attached.
// No grant, edit, invitation, send or approval can be represented here.
func (p *permissionPanelTools) tryLookup(ctx context.Context, cfg gjagent.Config, opts []gjagent.Option) (gjagent.Response, bool) {
	var empty gjagent.Response
	if !cfg.Selection.Permissions || strings.ContainsAny(p.instruction, "\r\n") {
		return empty, false
	}
	scope := p.s.usageScope(ctx)
	if p.s.budgetsEnabled() {
		if resp, over := p.s.checkBudget(ctx, scope); over {
			return resp, true
		}
	}
	description, checks := p.lookupCandidate(ctx)
	if len(checks) == 0 {
		return empty, false
	}
	match, usage := gjagent.MatchPermissionLookup(ctx, cfg, p.instruction, description, opts...)
	if p.s.budgetsEnabled() {
		p.s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
	}
	if !match || ctx.Err() != nil {
		return empty, false
	}
	// Keep partial results out of both the fallback and the visible evidence.
	staged := permissionPanelTools{permissionsAgent: p.permissionsAgent}
	resp := gjagent.Response{Status: gjagent.StatusAnswered, PermissionContext: true}
	for _, in := range checks {
		spec := permissionIntentFields[in.Kind]
		if !spec.lookup || spec.approval {
			return empty, false
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return empty, false
		}
		value, card, err := staged.PermissionTool(ctx, spec.tool, raw)
		if err != nil {
			return empty, false
		}
		switch in.Kind {
		case "open", "inbox":
			if card == nil || card.PanelAction != in.Kind || card.Review != "" {
				return empty, false
			}
			resp.PermissionReviews = []gjagent.PermissionReview{*card}
		case "bot":
			resp.Answer = "I checked the saved memory settings for your next chat."
			if len(checks) == 1 {
				bot := staged.checks[0]
				switch bot.Memory {
				case "off":
					resp.Answer = "Memory is turned off for you in a new chat with " + bot.Person + "."
				case "available":
					resp.Answer = bot.Person + " can save memories for you in a new chat."
				default:
					return empty, false
				}
			}
		case "row":
			row, ok := value.(rowAccessAnswer)
			if !ok || row.Status != "allowed" || len(row.Fields) == 0 {
				return empty, false
			}
			resp.Answer = "You can edit " + strings.Join(row.Fields, ", ") + " on this record."
			if row.RevisionRequired {
				resp.Answer += " An update requires the current revision."
			}
		}
	}
	// The panel constructs the activity summary and private action copy from
	// the same server evidence as the normal lead. It rechecks membership last.
	p.checks, p.usage = staged.checks, staged.usage
	p.verified.Store(true)
	return resp, true
}

// Match one whole numeric key. A prefix of a compound key or a list of
// records could otherwise turn into a convincing answer about the wrong row.
var permissionRecordMention = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*)\s+#?([0-9]+)(?:[ \t,?!]|[.]?$)`)
var permissionNumber = regexp.MustCompile(`[0-9]+`)

// Only offer a lookup if literal references bind its scope. This is a
// shortlist, not an alternative language parser. Unresolved names, several
// sources, omitted parameters and unrelated jobs stay with the full lead.
func (p *permissionPanelTools) lookupCandidate(ctx context.Context) (string, []permissionIntent) {
	q := p.instruction
	has := func(word string) bool { return mentionsAccessSource(q, word) }
	words := strings.ToLower(q)
	switch {
	case has("inbox"):
		return "Show my pending access requests in Inbox.", []permissionIntent{{Kind: "inbox"}}
	case strings.Contains(words, "memor") && (has("bot") || has("bots")):
		return p.memoryCandidate(ctx, has)
	case has("report") && (has("open") || has("view")) && has("my"):
		caller, err := p.s.currentPermissionMember(ctx)
		if err != nil {
			return "", nil
		}
		config, err := p.s.workspaceAccessConfigRevision(ctx)
		if err != nil {
			return "", nil
		}
		a := permissionMemberActor(caller.member)
		grant, err := p.s.panelGrant(ctx, a, "", "temporary", a.membership, config)
		if err == nil && grant.CanUse && has(grant.Name) {
			return "View my existing private " + grant.Name + " report.", []permissionIntent{{Kind: "open", Grant: grant.ID}}
		}
		return "", nil
	}
	source := ""
	for name := range workspaceScope(ctx).sources {
		if has(name) {
			if source != "" {
				return "", nil
			}
			source = name
		}
	}
	if source == "" {
		return "", nil
	}
	if (has("edit") || has("change")) && len(permissionNumber.FindAllString(q, 2)) == 1 {
		if m := permissionRecordMention.FindStringSubmatch(q); m != nil {
			return fmt.Sprintf("List fields I may edit on %s %s in %s.", m[1], m[2], source), []permissionIntent{{Kind: "row", Action: "update", Table: m[1], Record: m[2], Source: source}}
		}
	}
	if has("history") || has("usage") || has("days") {
		caller, err := p.s.currentPermissionMember(ctx)
		if err != nil || caller.member.Role != "admin" {
			return "", nil
		}
		contacts, err := p.s.permissionContacts(ctx, caller)
		if err != nil {
			return "", nil
		}
		var person string
		for _, word := range strings.Fields(q) {
			word = strings.Trim(word, "()'\",.?!")
			word = strings.TrimSuffix(strings.TrimSuffix(word, "’s"), "'s")
			if _, numeric := positiveWorkspaceID(word); numeric {
				continue
			}
			local, _, _ := strings.Cut(word, "@")
			email := contacts.resolve(local)
			if email == "" || !(strings.EqualFold(word, email) || strings.EqualFold(word, local)) {
				continue
			}
			if person != "" && !strings.EqualFold(person, word) {
				return "", nil
			}
			person = word
		}
		if person != "" {
			return fmt.Sprintf("Check recorded activity and coverage for %s on %s, including whether the history proves non-use.", person, source), []permissionIntent{{Kind: "review", Person: person, Source: source}}
		}
	}
	return "", nil
}

func (p *permissionPanelTools) memoryCandidate(ctx context.Context, has func(string) bool) (string, []permissionIntent) {
	bots, err := p.s.permissionBotDirectory(ctx)
	if err != nil {
		return "", nil
	}
	var checks []permissionIntent
	var names []string
	if has("primary bot") {
		checks = append(checks, permissionIntent{Kind: "bot", Person: "default"})
		names = append(names, "primary bot")
	}
	for _, bot := range bots {
		if bot.usableBot(ctx) && has(bot.Name) {
			checks = append(checks, permissionIntent{Kind: "bot", Person: bot.Name})
			names = append(names, bot.Name)
		}
	}
	if len(checks) > 4 {
		return "", nil
	}
	if len(checks) == 1 {
		return "Check if " + names[0] + " can save memories for me in a new chat.", checks
	}
	return "Compare memory settings for my new chats with " + strings.Join(names, " and ") + ".", checks
}
