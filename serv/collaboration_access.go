package serv

import (
	"context"

	"github.com/dosco/graphjin/core/v4"
)

// One owner and up to 47 other people can collaborate live. Delivery
// schedules and external notifications have their own, smaller budgets.
const maxCollaborators = 48

// Each surface first resolves its audience (join sequence, private reply
// owner, document grant or reviewed edition). An audience never confers
// source access. Resolve the member once per projection and check the full
// proof of each item. Callers recheck their object version before delivery.
type collaborationAccess struct {
	author, reader context.Context
	check          func([]core.AuditFragment) *core.SharedReadIssue
}

// Human messages use the thread roots and the member's join sequence.
// A compiler role for sharing query results is only needed for data proofs.
func (s *graphjinService) collaborationParticipant(author, reader context.Context) bool {
	a := collaborationAccess{author: author, reader: reader}
	return a.current() && s.canReadThreadSource(reader)
}

func (s *graphjinService) collaborationAccess(author, reader context.Context, publish bool) collaborationAccess {
	a := s.collaborationSnapshot(author, reader, publish)
	if !a.current() {
		return collaborationAccess{}
	}
	return a
}

// Buffered reads that already check freshness before and after encoding
// can reuse that boundary without an additional store read per fragment.
func (s *graphjinService) collaborationSnapshot(author, reader context.Context, publish bool) collaborationAccess {
	a := collaborationAccess{author: author, reader: reader}
	if !a.sameScope() || !s.canReadThreadSource(reader) {
		return collaborationAccess{}
	}
	a.check = s.gj().SharedReadCheck(reader, publish)
	return a
}

func (a collaborationAccess) current() bool {
	return a.sameScope() && shareScopesCurrent(a.author, a.reader)
}

func (a collaborationAccess) sameScope() bool {
	if a.reader == nil || a.author == nil || a.reader.Err() != nil || a.author.Err() != nil ||
		workAccountID(a.author) == "" || workAccountID(a.author) != workAccountID(a.reader) {
		return false
	}
	for _, ctx := range []context.Context{a.author, a.reader} {
		if id, ok := artifactUserID(ctx); !ok || id == "" || workspaceScope(ctx).membership != id {
			return false
		}
	}
	return workspaceScope(a.author).version != "" && workspaceScope(a.author).version == workspaceScope(a.reader).version
}

// Empty evidence is appropriate for human-authored content. A bot answer
// needs a positive read proof and its surface-specific bot and label checks.
func (a collaborationAccess) allows(reads []core.AuditFragment) bool {
	return a.check != nil && a.check(reads) == nil
}

func (a collaborationAccess) allowsBot(reads []core.AuditFragment) bool {
	return len(reads) > 0 && a.allows(reads)
}
