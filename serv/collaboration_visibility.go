package serv

import (
	"context"
	"slices"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A point-in-time explanation, never a capability. No proof, source names,
// hidden section IDs, or private recipient lists cross this boundary.
type collaborationVisibility struct {
	Scope  string               `json:"scope"`
	People []conversationMember `json:"people,omitempty"`
}

func (s *graphjinService) conversationVisibility(ctx context.Context, id, message string) (collaborationVisibility, error) {
	var empty collaborationVisibility
	if message == "" || len(message) > 128 {
		return empty, errThreadNotFound
	}
	v, err := s.conversationFor(ctx, id)
	if err != nil {
		return empty, errThreadNotFound
	}
	rows, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Eq("id", message), gql.Gt("seq", v.joined)).Limit(1))
	if err != nil || len(rows) != 1 {
		return empty, errThreadNotFound
	}
	m := conversationPost(rows[0])
	out := collaborationVisibility{Scope: "message"}
	if m.BotID != "" {
		if !s.canReadConversationBot(ctx, v, m) {
			return empty, errThreadNotFound
		}
		out.Scope = "bot"
	}
	members, err := s.conversationMembers(ctx, v)
	if err != nil {
		return empty, err
	}
	for _, member := range members {
		if member.joined >= m.Seq {
			continue
		}
		viewer := ctx
		if member.ID != v.Me {
			viewer = s.ownerContext(ctx, member.ID, accountRoleUser, v.account)
		}
		if !s.collaborationParticipant(ctx, viewer) {
			continue
		}
		as := v
		as.Me = member.ID
		if m.BotID != "" && !s.canReadConversationBot(viewer, as, m) {
			continue
		}
		if member.ID == v.Me {
			member.Name = "You"
		}
		out.People = append(out.People, member)
	}
	now, err := s.conversationFor(ctx, id)
	if err != nil || now.Version != v.Version || now.generation != v.generation || !core.SourceAccessStillCurrent(ctx) ||
		!slices.ContainsFunc(out.People, func(m conversationMember) bool { return m.ID == v.Me }) {
		return empty, errThreadNotFound
	}
	return out, nil
}

func (s *graphjinService) documentVisibility(ctx context.Context, ns string, v documentView, c documentCommand) (collaborationVisibility, error) {
	var empty collaborationVisibility
	contains := func(d gjagent.WorkDocument) bool {
		return slices.ContainsFunc(d.Blocks, func(b gjagent.DocumentBlock) bool { return b.ID == c.Block })
	}
	if isAgentCaller(ctx) || c.Revision < 1 || !contains(v.Document) {
		return empty, errDocumentAccess
	}
	out := collaborationVisibility{Scope: "section"}
	if c.Capture != "" {
		if v.Access.Role != docOwner && (v.Access.Role != docReport || c.Capture != v.Access.capture) {
			return empty, errDocumentAccess
		}
		if _, err := s.openCapture(ctx, v, c.Capture); err != nil {
			return empty, errDocumentAccess
		}
		out.Scope = "report"
	}
	// Only the owner may enumerate document grants. A collaborator can ask
	// about a section they can open without learning who else was invited.
	if v.Access.Role == docOwner {
		a, err := s.documentAudience(ctx, c.ID, v.Access.owner, v.Access.version)
		if err != nil {
			return empty, errDocumentAccess
		}
		out.People = []conversationMember{{ID: v.Access.owner, Name: "You"}}
		for _, grant := range a.Recipients {
			if grant.Capture != c.Capture || grant.Revision > c.Revision {
				continue
			}
			// This probe is authorized by the owner's audience version. Do
			// not put another member's grant in the HTTP caller's read guard.
			probe := context.WithValue(ctx, documentReadGuardKey{}, (*documentReadGuard)(nil))
			viewer := s.ownerContext(probe, grant.Member, accountRoleUser, workAccountID(ctx))
			visible, err := s.loadDocument(viewer, ns, c.DocumentRef)
			if err != nil || visible.Access.Grant != grant.Grant || !contains(visible.Document) {
				continue
			}
			member, err := s.conversationMember(ctx, grant.Member)
			if err != nil {
				return empty, errDocumentAccess
			}
			out.People = append(out.People, member)
		}
	}
	now, _, err := s.documentAccessFor(ctx, ns, c.ID)
	if err != nil || now.version != v.Access.version || now.Grant != v.Access.Grant || !core.SourceAccessStillCurrent(ctx) {
		return empty, errDocumentAccess
	}
	return out, nil
}
