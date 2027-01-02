package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Changing the instructions of an existing skill requires that skill's
// owner. The bot is a selection constraint, never authority to edit a skill.
func (s *graphjinService) blueprintRevisionTarget(ctx context.Context, profile, id string) (sharedSkillBot, error) {
	var b sharedSkillBot
	d := s.workspaceDirectory
	member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || d == nil || !s.notificationsEnabled() || !s.canAskReview(ctx) {
		return b, errBlueprintStale
	}
	b.instructions, b.revision, b.skillRevision = s.blueprintActor(ctx, profile, id)
	if b.instructions == nil || b.skillRevision < 1 {
		return b, errBlueprintStale
	}
	row, err := s.rawArtifactRow(ctx, id)
	if err != nil || row == nil || stringMapValue(row, "kind") != artifactKindSkill || !s.workspaceRowAllowed(ctx, row) || int64MapValue(row, "revision") != b.skillRevision || boolMapValue(row, "read_only") || stringMapValue(row, "target_ref") != "" {
		return b, errBlueprintStale
	}
	// Reject a change between the authorized skill lookup and the raw
	// revision read before using any text from the latter.
	if !slices.ContainsFunc(b.instructions.Skills, func(doc gjagent.SkillDoc) bool {
		return doc.ID == id && doc.Name == stringMapValue(row, "name") && doc.Description == skillDescription(row) && doc.Content == stringMapValue(row, "content")
	}) {
		return b, errBlueprintStale
	}
	b.row, b.owner = row, stringMapValue(row, "owner_id")
	if _, err = s.blueprintSkillOwner(ctx, b); err != nil {
		return b, errBlueprintStale
	}
	if stringMapValue(row, "tier") == annotationTierApproved {
		if err = s.blueprintSkillAudience(ctx, &b, member, id, b.skillRevision); err != nil {
			return b, err
		}
		if b.audience == botLabelAudience {
			b.audience = "People with the skill’s existing access labels"
		}
	} else {
		if member.owner() != b.owner || stringMapValue(row, "visibility") != "user" || stringMapValue(row, "status") != "approved" {
			return b, errBlueprintStale
		}
		b.private, b.audience = true, "Only you"
	}
	b.pin = documentHash("revise-skill", profile, id, b.owner, b.revision, b.instructions, b.skillRevision, b.private, b.targets, workspaceScope(ctx).version, s.conf().storeVersion)
	return b, nil
}

func (s *graphjinService) blueprintSkillSubject(ctx context.Context, p *blueprintSkillProposal) (sharedSkillBot, error) {
	if p.Previous != nil {
		return s.blueprintRevisionTarget(ctx, p.Shared.Profile, p.ID)
	}
	return s.blueprintSkillBot(ctx, p.Shared.Profile)
}

// The original and candidate take the very same tests. Neither trial is
// given the policy, the other trial's answers, or any live readings.
func (s *graphjinService) improveBlueprintSkill(ctx context.Context, cmd blueprintCommand, selected blueprintBinding, binding string, out, policy blueprintAgentProposal, monitor, plan []byte) (blueprintAgentProposal, error) {
	var empty blueprintAgentProposal
	b, err := s.blueprintRevisionTarget(ctx, cmd.Mapping.Profile, cmd.Mapping.Skill)
	if err != nil {
		return empty, err
	}
	current := func() bool {
		if !core.SourceAccessStillCurrent(ctx) || s.blueprintDraftBinding(ctx, "", cmd.DraftKind) != binding {
			return false
		}
		sel, e := s.blueprintMonitorSelection(ctx, cmd)
		if e != nil || sel != selected {
			return false
		}
		now, e := s.blueprintRevisionTarget(ctx, cmd.Mapping.Profile, cmd.Mapping.Skill)
		return e == nil && now.pin == b.pin
	}
	result, err := s.testBlueprintRevision(ctx, b, out.Recurring.Count, policy.skillContract(), monitor, plan, current)
	if err != nil {
		return empty, err
	}
	out.Match = &blueprintMatch{Profile: cmd.Mapping.Profile, Skill: cmd.Mapping.Skill, Source: cmd.Source}
	if result.Question != "" {
		result.Match = out.Match
		return result, nil
	}
	if result.SkillCheck != nil {
		out.SkillCheck = result.SkillCheck
		out.Policy, out.Review, out.Hours = policy.Policy, policy.Review, policy.Hours
		return out, nil
	}
	out.Skill = result.Skill
	return s.reviewBlueprintSkill(ctx, cmd, selected, binding, out, policy, monitor, plan, b)
}

// Both the editor and scheduled work test the original before proposing
// text. Each caller revalidates its own authority between model calls.
func (s *graphjinService) testBlueprintRevision(ctx context.Context, b sharedSkillBot, rule standingCountRule, policy blueprintSkillContract, monitor, plan []byte, current func() bool) (blueprintAgentProposal, error) {
	var empty blueprintAgentProposal
	text := blueprintSkillText{stringMapValue(b.row, "name"), skillDescription(b.row), stringMapValue(b.row, "content")}
	if !current() {
		return empty, errBlueprintStale
	}
	cfg := agentConfigFromService(s.conf())
	secrets := blueprintModelSecrets(cfg)
	for _, str := range []string{text.Name, text.Description, text.Content} {
		if gjagent.SanitizeText(str, secrets...) != str {
			return empty, errBlueprintSkill
		}
	}
	p := &blueprintSkillProposal{ID: stringMapValue(b.row, "id"), blueprintSkillText: text}
	if err := s.tryBlueprintSkill(ctx, p, rule, policy); err != nil {
		return empty, err
	}
	if !current() {
		return empty, errBlueprintStale
	}
	before := &blueprintSkillBaseline{blueprintSkillText: text, Revision: b.skillRevision, Tests: p.Tests, Passed: p.Passed}
	if p.Passed {
		return blueprintAgentProposal{SkillCheck: before}, nil
	}
	var failures []blueprintSkillTest
	for _, v := range p.Tests {
		if v.Expected != v.Actual {
			failures = append(failures, v)
		}
	}
	requirements := mustMarshalString(map[string]any{"monitor": json.RawMessage(monitor), "policy": json.RawMessage(plan)})
	content, err := callBlueprintSkillModel(ctx, s, func(cfg gjagent.Config, opts []gjagent.Option) (string, any, error) {
		gaps := mustMarshalString(failures)
		if policy.Scope == skillSingle {
			return gjagent.ReviseBlueprintSingleSkill(ctx, cfg, p.doc(), requirements, gaps, opts...)
		}
		if policy.Scope != "" {
			return gjagent.ReviseBlueprintActionSkill(ctx, cfg, p.doc(), requirements, gaps, policy.Scope == skillAutomaticNotify, opts...)
		}
		if policy.monitorOnly() {
			return gjagent.ReviseBlueprintMonitorSkill(ctx, cfg, p.doc(), requirements, gaps, opts...)
		}
		return gjagent.ReviseBlueprintSkill(ctx, cfg, p.doc(), requirements, gaps, opts...)
	})
	if err != nil {
		return empty, err
	}
	if !current() {
		return empty, errBlueprintStale
	}
	if content == text.Content || len(content) > 2048 || gjagent.SanitizeText(content, secrets...) != content || validateSkillText(text.Name, text.Description, content) != nil {
		return blueprintAgentProposal{Question: "I couldn’t produce a safe change to these instructions. Clarify what the skill should do and try again.", SkillCheck: before}, nil
	}
	p.Content, p.Previous = content, before
	if err := s.tryBlueprintSkill(ctx, p, rule, policy); err != nil {
		return empty, err
	}
	if !current() {
		return empty, errBlueprintStale
	}
	if !p.Passed {
		return blueprintAgentProposal{Skill: p, Question: "The revision still falls short. Review the failed checks and revise your request."}, nil
	}
	policy.summarizeRevision(p, rule)
	p.Expires = time.Now().Add(15 * time.Minute).Unix()
	return blueprintAgentProposal{Skill: p}, nil
}

// Use the existing Skills writer's validation and the normal publisher
// transition. Updating the content and carrying the audience forward share
// one owner- and revision-guarded commit with the Inbox decision.
func (s *graphjinService) applyBlueprintSkillRevision(ctx, owner context.Context, tx *sql.Tx, b sharedSkillBot, member workspaceMembership, q *humanReview) error {
	d := s.workspaceDirectory
	p := q.BotSkill.Proposal
	before := p.Previous
	if before.Passed || before.Name != p.Name || before.Description != p.Description || p.Content == before.Content ||
		before.Content != stringMapValue(b.row, "content") || before.Name != stringMapValue(b.row, "name") || before.Description != skillDescription(b.row) {
		return errReviewStale
	}
	edit := core.ManagedMutationRoot{Table: artifactsRootTable, Operation: "update", Input: map[string]any{"content": p.Content, "revision": before.Revision}}
	row, err := newArtifactControlPlane(s).prepareSkillRow(owner, edit, b.row)
	if err != nil || row == nil || stringMapValue(row, "content") != p.Content {
		return errReviewStale
	}
	// The normal Skills editor makes an edit private. This approved edit
	// changes instructions only. Keep the original membership and audience.
	now := time.Now().UTC()
	updated := storeRevisionTime(d.dbType)
	change := map[string]any{"content": row["content"], "content_hash": row["content_hash"], "updated_at": updated, "revision": row["revision"]}
	if !b.private {
		if err := d.checkSkillAudiences(ctx, tx, b.targets, member.ID, false); err != nil {
			return err
		}
		status, tier, actor, err := skillPublicationState("publish", member.owner() == b.owner, s.blueprintSkillPublisher(ctx), stringMapValue(b.row, "status"), stringMapValue(b.row, "tier"), member.owner())
		if err != nil {
			return err
		}
		change["status"], change["tier"], change["approved_by"], change["approved_at"] = status, tier, actor, now.Format(time.RFC3339Nano)
	}
	if err := s.mutateArtifactRevisionTx(ctx, tx, b.row, change); err != nil {
		return storeRevisionError(err, errReviewStale)
	}
	if err := d.replaceAudience(ctx, tx, p.ID, b.skillRevision+1, b.targets, updated); err != nil {
		return err
	}
	q.Status = reviewReady
	q.BotSkill.PublishedRevision = b.revision
	q.BotSkill.ChangedAt = now
	return nil
}

func skillHistoryKey(account, id string) string {
	return reviewKey("published-skill-revision", account, id)
}

// Rebuild a saved count assignment's exact pin, never a new preview. Each
// committed review already contains the before and after instructions.
// Read only after resolving the current bot, all its skills and the count.
// Only the digest is used. No old text, owner decision or policy is projected.
func (s *graphjinService) priorBlueprintBinding(ctx context.Context, ns, task string, a blueprintBinding, definition blueprint, bot *gjagent.ProfileInstructions, br, sr int64, dateType string) (blueprintBinding, error) {
	account := workAccountID(ctx)
	keys := make([]string, 0, len(bot.Skills))
	versions := make(map[string]int64, len(bot.Skills))
	for _, doc := range bot.Skills {
		keys = append(keys, skillHistoryKey(account, doc.ID))
		if doc.ID == a.Mapping.Skill {
			versions[doc.ID] = sr
			continue
		}
		row, err := s.rawArtifactRow(ctx, doc.ID)
		if err != nil || row == nil {
			return a, errBlueprintStale
		}
		versions[doc.ID] = int64MapValue(row, "revision")
	}
	history, err := s.readReviews(ctx, gql.In("audience", keys))
	if err != nil {
		return a, err
	}
	// The account lock serializes publications. Walk backwards across all
	// pins on the bot, including a second skill revised between two edits.
	if slices.ContainsFunc(history, func(q humanReview) bool { return q.BotSkill == nil }) {
		return a, errBlueprintStale
	}
	slices.SortFunc(history, func(x, y humanReview) int { return y.BotSkill.ChangedAt.Compare(x.BotSkill.ChangedAt) })
	previous := *bot
	previous.Skills = slices.Clone(bot.Skills)
	for _, q := range history {
		r := q.BotSkill
		if q.Account != account || q.Namespace != ns || r == nil || r.ChangedAt.IsZero() || q.Decider != r.Owner ||
			(q.Status != reviewReady && q.Status != reviewDone && q.Status != reviewExpired) {
			return a, errBlueprintStale
		}
		p := r.Proposal
		base := p.Previous
		if base == nil || !p.Passed || versions[p.ID] != base.Revision+1 {
			continue
		}
		i := slices.IndexFunc(previous.Skills, func(doc gjagent.SkillDoc) bool { return doc.ID == p.ID })
		if i < 0 || previous.Skills[i].Content != p.Content || previous.Skills[i].Name != p.Name || previous.Skills[i].Description != p.Description {
			return a, errBlueprintStale
		}
		previous.Skills[i].Content = base.Content
		versions[p.ID] = base.Revision
		candidate := pinBlueprint(ctx, ns, a.Mapping, definition, &previous, br, versions[a.Mapping.Skill], dateType)
		candidate.Origin = a.Origin
		if candidate.id(ctx, ns) == task && core.SourceAccessStillCurrent(ctx) {
			return candidate, nil
		}
	}
	return a, errBlueprintStale
}
