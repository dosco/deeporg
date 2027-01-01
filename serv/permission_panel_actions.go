package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

var errPanelGrant = errors.New("identify one active grant by its exact name or ID")
var errPanelInviteTeam = errors.New("a team is optional. Omit team for no team, or supply one exact active team name or ID")

// The model sees a description. Only the signed-in browser receives the
// parameters for the normal, independently authorized console action.
func (p *permissionPanelTools) prepare(ctx context.Context, in permissionIntent) (any, *gjagent.PermissionReview, error) {
	s := p.s
	caller, err := s.currentPermissionMember(ctx)
	if err != nil {
		return nil, nil, errAccessResourceUnavailable
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return nil, nil, errWorkspacePolicyConflict
	}
	var plan permissionPlan
	var draft any
	switch in.Kind {
	case "team_form", "profile_form":
		title := strings.TrimSpace(in.Title)
		if caller.member.Role != "admin" || title == "" {
			return nil, nil, errPermissionInput
		}
		plan.review.Title = "Continue in People & access"
		plan.add("Suggested name", title)
		plan.add("Next step", "Open the editor, check the settings and review the proposed changes.")
		draft = map[string]string{"name": title}
	case "invite":
		if caller.member.Role != "admin" || !validAccountEmail(in.Person) {
			return nil, nil, errPermissionInput
		}
		policy, err := s.workspaceDirectory.currentPolicy(ctx, caller.member.ID)
		if err != nil {
			return nil, nil, errWorkspacePolicyConflict
		}
		labelID, profile, teamID, team := "", "No data access", "", "No team"
		mode := in.ProfileMode
		if mode == "" && in.Profile != nil && *in.Profile != "" {
			mode = "named"
		}
		if mode == "" && in.Profile != nil &&
			(mentionsAccessSource(p.instruction, "no data access") || mentionsAccessSource(p.instruction, "no profile")) {
			mode = "none"
		}
		switch mode {
		case "named", "default":
			for _, l := range policy.Labels {
				if mode == "default" && l.ID == policy.DefaultLabel ||
					mode == "named" && in.Profile != nil && (strings.EqualFold(l.Name, *in.Profile) || l.ID == *in.Profile) {
					if labelID != "" {
						return nil, nil, errInviteChoices
					}
					labelID, profile = l.ID, l.Name
				}
			}
			if labelID == "" {
				return nil, nil, errInviteChoices
			}
		case "none":
		default:
			return nil, nil, errors.New("ask whether to use a named profile, the account default or no data access")
		}
		// Peer research can mention a team even when the invitation
		// explicitly excludes one. Never copy a peer's team into that draft.
		// A correction on a later line must be reviewed on its own terms.
		if mentionsAccessSource(p.instruction, "no team") {
			if _, correction, ok := strings.Cut(p.instruction, "\n"); ok && in.Team != "" &&
				!mentionsAccessSource(correction, "no team") {
				return nil, nil, errPanelInviteTeam
			}
			in.Team = ""
		}
		if in.Team != "" {
			for _, t := range policy.Teams {
				if !t.Archived && (strings.EqualFold(t.Name, in.Team) || t.ID == in.Team) {
					if teamID != "" {
						return nil, nil, errPanelInviteTeam
					}
					teamID, team = t.ID, t.Name
				}
			}
			if teamID == "" {
				return nil, nil, errPanelInviteTeam
			}
		}
		email := normalizeEmail(in.Person)
		admin := workspaceAdministration{account: caller.member.ID, user: caller.principal.id, membership: caller.member.MembershipID}
		preview, err := s.prepareWorkspaceInvite(ctx, admin, workspaceInvite{Email: email, Role: "member", Label: labelID, Team: teamID}, "", policy.Version)
		if err != nil {
			return nil, nil, err
		}
		plan.review.Title = "Invite " + email
		plan.add("Account role", "Member")
		plan.add("Access profile", profile)
		if preview.Profile != nil {
			plan.add("Data role", preview.Profile.Role)
			for _, source := range slices.Sorted(maps.Keys(preview.Profile.Sources)) {
				mode := "Read eligible"
				if preview.Profile.Sources[source] {
					mode = "Write eligible"
				}
				plan.add(source, mode)
			}
			plan.add("Data rules", "Table, row and column rules also apply.")
		}
		plan.add("Team", team)
		if preview.Replaces != "" {
			plan.add("Previous link", "Issuing this link replaces the pending invitation.")
		}
		plan.add("Next step", "Share the private link with this person. They have seven days to accept.")
		draft = map[string]string{"email": email, "role": "member", "label_id": labelID, "team_id": teamID, "version": preview.Version, "review": preview.Review}
	case "open":
		a := permissionMemberActor(caller.member)
		g, err := s.panelGrant(ctx, a, in.Grant, "temporary", a.membership, config)
		if err != nil || !g.CanUse {
			return nil, nil, errPanelGrant
		}
		plan.review.Title = "Open " + g.Name
		remaining := fmt.Sprintf("Opening uses one of %d remaining views.", g.Limit-g.Used)
		if g.Limit-g.Used == 1 {
			remaining = "Opening uses your last view."
		}
		plan.add("Private view", remaining)
		plan.add("Deadline", time.Unix(g.Expires, 0).UTC().Format(time.RFC3339))
		plan.add("Visibility", "Only you see the result here. It stays out of chat and disappears within a minute.")
		draft = map[string]any{"id": g.ID, "authority": g.Authority, "expires_at": g.Expires}
	case "follow_up":
		if caller.member.Role != "admin" || in.Person == "" || in.Grant == "" {
			return nil, nil, errPermissionInput
		}
		email, err := s.permissionContact(ctx, caller, in.Person)
		if err != nil {
			return nil, nil, errPermissionContact
		}
		recipient, err := s.permissionPerson(ctx, caller.member, email)
		if err != nil {
			return nil, nil, errPermissionContact
		}
		a := managedPermissionActor(caller)
		g, err := s.panelGrant(ctx, a, in.Grant, "temporary", recipient.member.MembershipID, config)
		if err != nil {
			return nil, nil, err
		}
		if in.Purpose == "" {
			if g.Coverage != "complete" || g.Observation != "unused" {
				return nil, nil, errors.New("ask for a reason for this follow-up")
			}
			in.Purpose = fmt.Sprintf("No uses of this grant in the past %d days.", g.Window)
		}
		c := permissionCommand{Action: "review", Request: taskRandomHex(), ID: g.ID, Revision: g.Revision, Decision: &permissionDecision{Choice: "ask", Reason: in.Purpose}}
		preview, err := s.changePermission(ctx, a, c, true)
		if err != nil || preview.Review == "" || preview.Duplicate {
			return nil, nil, errWorkspacePolicyConflict
		}
		c.Review = preview.Review
		plan.review.Title = "Ask " + email + " about " + g.Name
		if g.Coverage == "complete" && g.Observation == "unused" {
			plan.add("Activity", fmt.Sprintf("No uses of this grant in the past %d days.", g.Window))
			p.mu.Lock()
			p.checks = append(p.checks, gjagent.PermissionCheck{Kind: "grant_usage", Person: in.Person, Action: "unused"})
			p.mu.Unlock()
		} else {
			plan.add("Activity", "The available history does not establish that this grant went unused.")
		}
		plan.add("Reason", in.Purpose)
		plan.add("What changes", "The recipient will see a request to confirm they still need this report. Their access stays the same.")
		draft = c
	case "inbox":
		plan.review.Title = "Access requests in your Inbox"
	default:
		return nil, nil, errPermissionInput
	}
	plan.review.PanelAction = in.Kind
	if draft != nil {
		plan.review.Draft, err = json.Marshal(draft)
		if err != nil {
			return nil, nil, errPermissionInput
		}
	}
	return map[string]any{"title": plan.review.Title, "effects": plan.review.Effects}, &plan.review, nil
}

func (s *graphjinService) panelGrant(ctx context.Context, a permissionActor, name, kind string, recipient int64, config string) (permissionView, error) {
	rows, err := s.workspaceDirectory.listPermissions(ctx, a, "")
	if err != nil || len(rows) > 50 {
		return permissionView{}, errPanelGrant
	}
	var match permissionView
	for _, row := range rows {
		if (row.Kind != kind && !(kind == "temporary" && row.reportAccess())) || recipient != 0 && row.Recipient != recipient || name != "" && row.ID != name && !panelNameMatches(name, row.Name, kind) {
			continue
		}
		v := s.viewPermission(ctx, a, row, config, time.Now())
		if v.State != "active" || kind == "record" && !v.CanEdit {
			continue
		}
		if match.ID != "" {
			return permissionView{}, errPanelGrant
		}
		match = v
	}
	if match.ID == "" {
		return permissionView{}, errPanelGrant
	}
	return match, nil
}

// Treat a trailing category word as optional when referring to a named
// resource. Count all candidates so "Sales" and "Sales report" cannot be
// confused. Never truncate a stored name or use a partial substring match.
func panelNameMatches(input, name, kind string) bool {
	input = strings.TrimSpace(input)
	category := " report"
	if kind == "record" {
		category = " task"
	}
	return strings.EqualFold(input, name) || strings.EqualFold(input, name+category)
}
