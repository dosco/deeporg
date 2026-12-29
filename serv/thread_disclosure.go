package serv

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

const (
	shareFull       = "full"
	shareSummary    = "summary"
	maxSummaryBytes = 6000
	maxShareEvents  = 100
)

var (
	errDisclosure   = errors.New("These replies can’t be shared outside the recipient’s normal access. Choose an earlier reply.")
	errShareDraft   = errors.New("A draft is unavailable. Write your own summary or try again.")
	errShareLiteral = errors.New("Remove contact details, identifiers or amounts copied from restricted replies before sharing this summary.")
	errShareConfirm = errors.New("Review and explicitly approve the content for this recipient.")
)

// A release is private to one grant. Editions are shared by cutoff and must
// never carry a recipient's exception or summary.
type threadRelease struct {
	Mode     string
	Readable int64
	Summary  string `json:",omitempty"`
	Policy   string
	Prefix   []core.AuditFragment
	Pages    []string
}

// Keep a bounded owner-visible history in the same CAS as the grant. Record
// fingerprints of the reviewed text, never copies of withdrawn summaries.
type threadShareEvent struct {
	At       string `json:"at"`
	Action   string `json:"action"`
	Actor    string `json:"actor"`
	Member   string `json:"member"`
	Label    string `json:"label"`
	Through  int64  `json:"through"`
	Readable int64  `json:"readable_through"`
	Mode     string `json:"mode"`
	Digest   string `json:"digest"`
	Policy   string `json:"policy"`
}

func (a *threadShares) recordChange(rec threadRecipient, action, policy string) {
	ed := a.Editions[rec.Through]
	event := threadShareEvent{At: storeNow(), Action: action, Actor: a.Owner, Member: rec.Member, Label: rec.Label, Through: rec.Through, Readable: rec.Through, Mode: "prefix", Policy: policy, Digest: ed.Digest}
	if r := rec.Release; r != nil {
		event.Readable, event.Mode = r.Readable, r.Mode
		event.Digest = reviewKey(ed.Digest, jsonText(r.Pages), r.Summary)
	}
	a.History = append(a.History, event)
	if len(a.History) > maxShareEvents {
		a.History = a.History[len(a.History)-maxShareEvents:]
	}
}

func (s *graphjinService) listThreadRecipients(ctx context.Context, a threadShares) []map[string]any {
	out := make([]map[string]any, 0, len(a.Recipients))
	for _, r := range a.Recipients {
		viewer := s.ownerContext(ctx, r.Member, accountRoleUser, a.Account)
		_, _, available := s.sharedView(ctx, viewer, r, a.Editions[r.Through])
		info := map[string]any{"grant": r.Grant, "member": r.Member, "label": r.Label, "through": r.Through, "mode": "prefix"}
		if rel := r.Release; rel != nil {
			info["mode"], info["readable_through"] = rel.Mode, rel.Readable
		}
		info["needs_review"] = !available || !shareScopesCurrent(ctx, viewer)
		out = append(out, info)
	}
	return out
}

type shareStep struct {
	Through int64                 `json:"through"`
	Sources []string              `json:"sources,omitempty"`
	Issue   *core.SharedReadIssue `json:"issue,omitempty"`
}

type shareAnalysis struct {
	Analysis   string      `json:"analysis,omitempty"`
	Member     string      `json:"member"`
	Through    int64       `json:"through"`
	Readable   int64       `json:"readable_through"`
	CanRelease bool        `json:"can_release"`
	Stop       string      `json:"stop,omitempty"`
	Steps      []shareStep `json:"steps"`
	prefix     shareRequirements
	messages   []sharedMessage
	edition    sharedEdition
}

// The installation can prohibit exceptions for an entire source, for a
// canonical table in all its schemas or for all data. The restriction also
// covers summaries, and aliases cannot change the match.
func (s *graphjinService) protectedShare(fragments []core.AuditFragment) bool {
	for _, key := range s.conf().Core.Threads.NoDisclosure {
		if key == "*" {
			return true
		}
		for _, f := range fragments {
			if strings.EqualFold(key, f.Source) {
				return true
			}
			for _, u := range f.Uses {
				if strings.EqualFold(key, f.Source+"."+u.Table) {
					return true
				}
			}
		}
	}
	return false
}

// Resolve each principal once, after releasing the transcript's database
// cursor. A later reply may quote a restricted answer without running a
// query. Only the contiguous prefix preceding the first issue is automatic.
func (s *graphjinService) analyzeThread(ctx, viewer context.Context, id string, a threadShares, member string, through int64) (shareAnalysis, error) {
	out := shareAnalysis{Member: member, Through: through}
	var runs [][]core.AuditFragment
	messages, ed, err := s.scanShare(ctx, id, a, through, &runs)
	if !labelMatches(ctx, ed.LabelKey) || !labelMatches(viewer, ed.LabelKey) {
		return out, errSharePrivate
	}
	if err != nil && err != errSharePrivate && err != errShareCoverage {
		return out, err
	}
	if through < 2 || through%2 != 0 || (err != nil && int64(len(runs))*2 >= through) {
		return out, errShareCoverage
	}
	creatorCheck := s.gj().SharedReadCheck(ctx, true)
	viewerCheck := s.gj().SharedReadCheck(viewer, false)
	if creatorCheck(nil) != nil {
		return out, errShareAccess
	}
	if viewerCheck(nil) != nil {
		return out, errShareRecipient
	}
	out.edition, out.messages = ed, messages
	for index, run := range runs {
		step := shareStep{Through: int64(index+1) * 2}
		if creatorCheck(run) != nil {
			out.Stop = "unverified"
			break
		}
		for _, f := range run {
			for _, u := range f.Uses {
				name := f.Source + "." + u.Table
				if !slices.Contains(step.Sources, name) {
					step.Sources = append(step.Sources, name)
				}
			}
		}
		step.Issue = viewerCheck(run)
		if step.Issue != nil && step.Issue.Kind == "unverified" {
			out.Stop = "unverified"
			break
		}
		out.Steps = append(out.Steps, step)
		if step.Issue == nil && out.Readable == step.Through-2 {
			out.Readable = step.Through
			for _, f := range run {
				if e := out.prefix.add(f); e != nil {
					return out, e
				}
			}
		}
	}
	if out.Readable < through && s.protectedShare(ed.Requirements) && out.Stop == "" {
		out.Stop = "protected"
	}
	if err != nil && out.Stop == "" {
		out.Stop = "unverified"
		if err == errSharePrivate {
			out.Stop = "private"
		}
	}
	if out.Stop == "unverified" || out.Stop == "private" {
		out.Steps = append(out.Steps, shareStep{Through: int64(len(out.Steps)+1) * 2, Issue: &core.SharedReadIssue{Kind: out.Stop}})
	}
	out.CanRelease = out.Stop == "" && out.Readable < through && int64(len(out.messages)) == through
	if !shareScopesCurrent(ctx, viewer) {
		return out, errShareChanged
	}
	return out, nil
}

func shareScopesCurrent(ctx, viewer context.Context) bool {
	version := workspaceScope(ctx).version
	return version != "" && version == workspaceScope(viewer).version && core.SourceAccessStillCurrent(ctx) && core.SourceAccessStillCurrent(viewer)
}

func (plan *shareAnalysis) release(c threadShareChange, policy string) (*threadRelease, []sharedMessage, error) {
	if !plan.CanRelease {
		return nil, nil, errDisclosure
	}
	shown := plan.messages
	r := &threadRelease{Mode: c.Mode, Readable: plan.Readable, Policy: policy, Prefix: plan.prefix.fragments}
	switch c.Mode {
	case shareFull:
		if c.Summary != "" {
			return nil, nil, errShareConfirm
		}
	case shareSummary:
		if strings.TrimSpace(c.Summary) == "" || len(c.Summary) > maxSummaryBytes {
			return nil, nil, errShareConfirm
		}
		if plan.copiesPrivateLiteral(c.Summary) {
			return nil, nil, errShareLiteral
		}
		r.Summary = c.Summary
		shown = shown[:r.Readable]
	default:
		return nil, nil, errShareConfirm
	}
	r.Pages = sharePageDigests(shown)
	return r, shown, nil
}

func (r *threadRelease) valid(s *graphjinService, ctx, owner context.Context, rec threadRecipient, ed sharedEdition) bool {
	// A changed account policy must never convert additional denied data into
	// an exception under an earlier confirmation.
	if s.protectedShare(ed.Requirements) || r.Policy == "" || r.Policy != workspaceScope(ctx).version || r.Policy != workspaceScope(owner).version || r.Readable < 0 || r.Readable%2 != 0 || r.Readable >= rec.Through {
		return false
	}
	switch r.Mode {
	case shareSummary:
		return strings.TrimSpace(r.Summary) != "" && len(r.Summary) <= maxSummaryBytes
	case shareFull:
		return r.Summary == ""
	}
	return false
}
