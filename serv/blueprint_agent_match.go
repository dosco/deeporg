package serv

import (
	"context"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

// Only the service resolves model scores to local IDs. Neither these IDs nor
// the publication formula, skill text or bot instructions enter a decision.
type blueprintMatch struct {
	Source  string `json:"source,omitempty"`
	Profile string `json:"profile,omitempty"`
	Skill   string `json:"skill,omitempty"`
}

type blueprintCandidate struct {
	blueprintMatch
	name, skillName         string
	revision, skillRevision int64
}

func (c blueprintCandidate) label() string {
	if c.Source != "" {
		return "Published count: " + c.name
	}
	return "Bot: " + c.name + " · Skill: " + c.skillName
}

func (s *graphjinService) blueprintCandidates(ctx context.Context, cmd blueprintCommand) (counts, pairs []blueprintCandidate, err error) {
	sources, err := s.blueprintSources(ctx, "", cmd.Source, false)
	if err != nil {
		return nil, nil, err
	}
	for _, source := range sources {
		if source.Kind == "metric" && source.DefaultDatabase {
			counts = append(counts, blueprintCandidate{blueprintMatch: blueprintMatch{Source: source.ID}, name: source.publication.Rule.Name})
		}
	}
	if len(counts) == 0 && cmd.Source != "" {
		return nil, nil, errBlueprintStale
	}

	if cmd.DraftSkill {
		if id := cmd.Mapping.Profile; id != "" && id != "default" {
			if _, err := s.blueprintSkillBot(ctx, id); err != nil {
				return nil, nil, errBlueprintStale
			}
		}
		slices.SortFunc(counts, func(a, b blueprintCandidate) int { return strings.Compare(a.Source, b.Source) })
		return counts, nil, nil
	}

	// Use the console's scoped directory, including shared revisions and
	// capability-backed bots. Resolve the final pair again through blueprintActor.
	cp := newArtifactControlPlane(s)
	skills, err := cp.scopedArtifactRows(ctx, artifactKindSkill)
	if err != nil {
		return nil, nil, err
	}
	visible := make(map[string]map[string]any)
	for _, row := range skills {
		if stringMapValue(row, "kind") == artifactKindSkill && stringMapValue(row, "target_ref") == "" {
			visible[stringMapValue(row, "id")] = row
		}
	}
	profile := cmd.Mapping.Profile
	pinned := make(map[string]bool)
	add := func(id, name string, revision int64, skill string) {
		if cmd.Mapping.Skill != "" && cmd.Mapping.Skill != skill {
			return
		}
		row := visible[skill]
		pairs = append(pairs, blueprintCandidate{
			blueprintMatch: blueprintMatch{Profile: id, Skill: skill}, name: name, skillName: stringMapValue(row, "name"),
			revision: revision, skillRevision: int64MapValue(row, "revision"),
		})
		pinned[skill] = true
	}
	if profile != "default" {
		rows, err := cp.scopedArtifactRows(ctx, artifactKindAgentProfile)
		if err != nil {
			return nil, nil, err
		}
		rows, err = s.projectBotCapabilities(ctx, rows)
		if err != nil {
			return nil, nil, err
		}
		for _, row := range rows {
			id := stringMapValue(row, "id")
			if stringMapValue(row, "kind") != artifactKindAgentProfile || (profile != "" && profile != id) ||
				stringMapValue(row, "target_ref") != "" || profileRunsAs(row) == profileRunsAsService {
				continue
			}
			// An unavailable pin invalidates the entire bot, even if the
			// requested skill itself is still visible.
			ids := readProfileMetadata(row).SkillIDs
			if slices.ContainsFunc(ids, func(skill string) bool {
				return visible[skill] == nil || (stringMapValue(row, "tier") == annotationTierApproved && stringMapValue(visible[skill], "tier") != annotationTierApproved)
			}) {
				continue
			}
			for _, skill := range ids {
				add(id, stringMapValue(row, "name"), int64MapValue(row, "revision"), skill)
			}
		}
	}
	// Home can pin a visible skill to this assignment. Prefer the bot
	// already carrying that pin unless the owner asks for their primary bot.
	if profile == "" || profile == "default" {
		primary := strings.Contains(" "+reviewPhrase(cmd.Instruction)+" ", " primary bot ")
		for skill := range visible {
			if !pinned[skill] || primary {
				add("default", "Primary bot", 0, skill)
			}
		}
	}
	if len(pairs) == 0 && profile != "" && profile != "default" {
		if _, err := s.blueprintSkillBot(ctx, profile); err != nil {
			return nil, nil, errBlueprintStale
		}
	}
	if len(pairs) == 0 && cmd.Mapping.Skill != "" {
		return nil, nil, errBlueprintStale
	}
	for _, group := range [][]blueprintCandidate{counts, pairs} {
		slices.SortFunc(group, func(a, b blueprintCandidate) int {
			if n := strings.Compare(a.Source, b.Source); n != 0 {
				return n
			}
			if n := strings.Compare(a.Profile, b.Profile); n != 0 {
				return n
			}
			return strings.Compare(a.Skill, b.Skill)
		})
	}
	return counts, pairs, nil
}

// Omit the literal shortcut for exclusions. A role or count explicitly
// ruled out can still have the strongest word overlap with the request.
func blueprintShortlist(group []blueprintCandidate, request string, selectedSkill bool) ([]blueprintCandidate, bool) {
	phrase := " " + reviewPhrase(request) + " "
	for _, exclusion := range []string{" not ", " don t ", " except ", " avoid ", " excluding ", " instead of ", " never ", " without "} {
		if strings.Contains(phrase, exclusion) {
			return group, false
		}
	}
	named := func(name string) bool {
		n := reviewPhrase(name)
		return n != "" && strings.Contains(phrase, " "+n+" ")
	}
	byName := slices.ContainsFunc(group, func(c blueprintCandidate) bool { return named(c.name) })
	bySkill := slices.ContainsFunc(group, func(c blueprintCandidate) bool { return named(c.skillName) })
	var out []blueprintCandidate
	for _, c := range group {
		if (!byName || named(c.name)) && (!bySkill || named(c.skillName)) {
			out = append(out, c)
		}
	}
	// A bot's name alone is not evidence that its skill fits this work.
	return out, len(out) == 1 && ((out[0].skillName == "" && byName) || bySkill || selectedSkill)
}

// A shared bot with no skills has no bot/skill pair to rank. Resolve
// unambiguous names locally, including before drafting its first skill.
func (s *graphjinService) namedBlueprintSkillBot(ctx context.Context, request string) (string, error) {
	cp := newArtifactControlPlane(s)
	rows, err := cp.scopedArtifactRows(ctx, artifactKindAgentProfile)
	if err != nil {
		return "", err
	}
	rows, err = s.projectBotCapabilities(ctx, rows)
	if err != nil {
		return "", err
	}
	var candidates []blueprintCandidate
	for _, row := range rows {
		if stringMapValue(row, "kind") != artifactKindAgentProfile || stringMapValue(row, "target_ref") != "" || profileRunsAs(row) != "" || boolMapValue(row, "read_only") {
			continue
		}
		candidates = append(candidates, blueprintCandidate{blueprintMatch: blueprintMatch{Profile: stringMapValue(row, "id")}, name: stringMapValue(row, "name")})
	}
	names, exact := blueprintShortlist(candidates, request, false)
	if exact {
		return names[0].Profile, nil
	}
	return "", nil
}

func blueprintWinner(group []blueprintCandidate, scores []float64) blueprintMatch {
	if len(group) == 0 || len(group) != len(scores) {
		return blueprintMatch{}
	}
	best := slices.Index(scores, slices.Max(scores))
	slices.Sort(scores)
	slices.Reverse(scores)
	if !clearReviewWinner(scores) {
		return blueprintMatch{}
	}
	winner := group[best]
	for i, c := range group {
		if i != best && reviewPhrase(c.label()) == reviewPhrase(winner.label()) {
			return blueprintMatch{}
		}
	}
	return winner.blueprintMatch
}

func (s *graphjinService) matchBlueprintInputs(ctx context.Context, cmd blueprintCommand, binding string) (blueprintAgentProposal, error) {
	var out blueprintAgentProposal
	if !validZone(cmd.Zone) || !s.canCreateBlueprintMonitor(ctx) {
		return out, errBlueprintStale
	}
	cfg := agentConfigFromService(s.conf())
	request := strings.TrimSpace(cmd.Instruction)
	secrets := blueprintModelSecrets(cfg)
	if gjagent.SanitizeText(request, secrets...) != request {
		return blueprintAgentProposal{Question: "Remove credentials from the request before drafting a policy."}, nil
	}
	if cmd.Mapping.Profile == "" && cmd.Mapping.Skill == "" && !strings.Contains(" "+reviewPhrase(request)+" ", " primary bot ") {
		named, err := s.namedBlueprintSkillBot(ctx, request)
		if err != nil {
			return out, err
		}
		if named != "" {
			cmd.Mapping.Profile = named
		}
	}
	counts, pairs, err := s.blueprintCandidates(ctx, cmd)
	if err != nil {
		return out, err
	}
	current := func() bool {
		return core.SourceAccessStillCurrent(ctx) && s.blueprintDraftBinding(ctx, "", cmd.DraftKind) == binding
	}
	if !current() {
		return out, errBlueprintStale
	}
	match := blueprintMatch{Source: cmd.Source, Profile: cmd.Mapping.Profile, Skill: cmd.Mapping.Skill}
	var countOptions, pairOptions []blueprintCandidate
	if match.Source == "" {
		options, exact := blueprintShortlist(counts, request, false)
		if exact {
			match.Source = options[0].Source
		} else if cfg.Selection.Enabled && cfg.Selection.Mode != "skills" {
			countOptions = options
		}
	}
	if match.Profile == "" || match.Skill == "" {
		options, exact := blueprintShortlist(pairs, request, match.Skill != "")
		if exact {
			match.Profile, match.Skill = options[0].Profile, options[0].Skill
		} else if cfg.Selection.Enabled && cfg.Selection.Mode != "catalog" {
			pairOptions = options
		}
	}
	var names []string
	for _, group := range [][]blueprintCandidate{countOptions, pairOptions} {
		for _, c := range group {
			names = append(names, gjagent.SanitizeText(c.label(), secrets...))
		}
	}
	missingSkill := len(pairs) == 0
	if len(names) > 0 {
		scope := s.usageScope(ctx)
		scope.kind, scope.ref = "blueprint_draft", cmd.DraftKind
		if s.budgetsEnabled() {
			if _, blocked := s.checkBudget(ctx, scope); blocked {
				return out, errBlueprintAgentBudget
			}
		}
		opts, err := s.agentModelOptions(cfg)
		if err != nil {
			return out, err
		}
		scores, usage, err := gjagent.BlueprintScores(ctx, cfg, request, names, opts...)
		if s.budgetsEnabled() {
			s.recordUsage(ctx, scope, gjagent.Response{Usage: usage})
		}
		if !current() {
			return out, errBlueprintStale
		}
		newCounts, newPairs, e := s.blueprintCandidates(ctx, cmd)
		if e != nil || !slices.Equal(counts, newCounts) || !slices.Equal(pairs, newPairs) || !current() {
			return out, errBlueprintStale
		}
		if err == nil && len(scores) == len(names) {
			n := len(countOptions)
			if count := blueprintWinner(countOptions, scores[:n]); count.Source != "" {
				match.Source = count.Source
			}
			if pair := blueprintWinner(pairOptions, scores[n:]); pair.Skill != "" {
				match.Profile, match.Skill = pair.Profile, pair.Skill
			} else if len(pairOptions) > 0 && len(pairOptions) == len(pairs) && match.Skill == "" && slices.Max(scores[n:]) < 1 {
				// Every eligible pair was rated unrelated. Ties, insufficient
				// evidence and failed calls still require clarification.
				missingSkill = true
			}
		}
	}
	out.Match = &match
	// Missing access to an explicit pin is stale, never permission to
	// replace it. With no eligible skills, offer a new private one.
	if missingSkill {
		if match.Profile == "" {
			match.Profile = "default"
		}
		if match.Source == "" {
			out.Question = "Which published count should I monitor?"
		}
		return out, nil
	}
	switch {
	case match.Source == "" && (match.Profile == "" || match.Skill == ""):
		out.Question = "Which published count, bot and skill should I use?"
	case match.Source == "":
		out.Question = "Which published count should I monitor?"
	case match.Profile == "" && match.Skill != "":
		out.Question = "Which bot should use this skill?"
	case match.Skill == "":
		out.Question = "Which bot and skill should do this work? You can also ask for a new skill with an action policy."
	}
	return out, nil
}
