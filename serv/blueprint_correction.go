package serv

import (
	"context"
	"slices"
)

type blueprintCorrection struct {
	ID      string `json:"id"`
	Author  string `json:"membership"`
	Maximum int    `json:"maximum"`
}

type blueprintCorrectionView struct {
	ID      string `json:"id"`
	Maximum int    `json:"maximum"`
	Mine    bool   `json:"mine,omitempty"`
}

// Corrections carry a portable target. Review and publication use the
// existing account lock, audience policy and canonical report validation.
func (s *graphjinService) blueprintTeamCorrection(ctx context.Context, ns string, cmd blueprintCommand, st *sqlAuthStore, member workspaceMembership, key string, lib blueprintTeamLibrary) (blueprintTeamResponse, error) {
	var out blueprintTeamResponse
	input := *cmd.TeamShare
	pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool { return r.ID == input.ID })
	if pos < 0 {
		return out, errBlueprintTeam
	}
	release := &lib.Releases[pos]
	if release.Withdrawn || release.Standing != nil || release.Workflow != nil {
		return out, errBlueprintTeam
	}
	publisher := release.Publisher == member.owner() && release.canManage(ctx, member) && s.canManageBlueprint(ctx)
	recipient := release.Publisher != member.owner() && release.canAdopt(ctx, member) && s.canSaveBlueprint(ctx)
	receipt := documentHash(cmd)
	if cmd.Action == "publish_correction" && publisher && release.CorrectionReceipt == receipt {
		return blueprintTeamResponse{Saved: true}, nil
	}
	if input.Version != release.Version {
		return out, errBlueprintTeam
	}
	switch cmd.Action {
	case "suggest_correction":
		if !recipient || cmd.Maximum == nil || *cmd.Maximum == release.File.Maximum {
			return out, errBlueprintTeam
		}
		if _, err := correctedBlueprintFile(*release, *cmd.Maximum); err != nil {
			return out, err
		}
		i := slices.IndexFunc(release.Corrections, func(c blueprintCorrection) bool { return c.Author == member.owner() })
		next := blueprintCorrection{ID: taskRandomHex(), Author: member.owner(), Maximum: *cmd.Maximum}
		if i < 0 {
			release.Corrections = append(release.Corrections, next)
		} else if release.Corrections[i].Maximum == next.Maximum {
			return blueprintTeamResponse{Saved: true}, nil
		} else {
			release.Corrections[i] = next
		}
	case "dismiss_correction", "review_correction", "publish_correction":
		i := slices.IndexFunc(release.Corrections, func(c blueprintCorrection) bool { return c.ID == input.Correction })
		if i < 0 {
			return out, errBlueprintTeam
		}
		correction := release.Corrections[i]
		if cmd.Action == "dismiss_correction" {
			if !publisher && !(recipient && correction.Author == member.owner()) {
				return out, errBlueprintTeam
			}
			release.Corrections = slices.Delete(release.Corrections, i, i+1)
			break
		}
		if !publisher || !s.blueprintCorrectionAuthorCurrent(ctx, member, *release, correction.Author) {
			return out, errBlueprintTeam
		}
		file, err := correctedBlueprintFile(*release, correction.Maximum)
		if err != nil {
			return out, err
		}
		out.Review = s.blueprintProof(ctx, ns, "team-correction", release.blueprintTeamOrigin, correction, file.Digest)
		if cmd.Action == "review_correction" {
			out.File = &file
			return out, nil
		}
		if out.Review != cmd.Review {
			return out, errBlueprintTeam
		}
		next := *release
		next.File, next.Corrections, next.CorrectionReceipt, next.RollbackReceipt = file, nil, receipt, ""
		*release = nextBlueprintTeamRelease(*release, next, file.Digest, "correction")
	default:
		return out, errBlueprintTeam
	}
	return blueprintTeamResponse{Saved: true}, writeBlueprintTeamLibrary(ctx, st, key, lib)
}

func correctedBlueprintFile(release blueprintTeamRelease, maximum int) (blueprintFile, error) {
	file, err := inspectBlueprintFile([]byte(release.File.text()))
	if err != nil || file.Digest != release.Digest {
		return blueprintFile{}, errBlueprintTeam
	}
	next, err := makeBlueprintFile(file.Template, file.Blueprint.Name, maximum)
	if err != nil || next.rehearse() != nil {
		return blueprintFile{}, errBlueprintTeam
	}
	return next, nil
}

func (s *graphjinService) blueprintCorrectionAuthorCurrent(ctx context.Context, member workspaceMembership, release blueprintTeamRelease, author string) bool {
	grant, err := s.workspaceDirectory.grant(ctx, author, member.account())
	if err != nil {
		return false
	}
	switch release.kind() {
	case blueprintMemberAudience:
		return release.Recipient == author
	case blueprintAccountAudience:
		return true
	default:
		teams, err := s.workspaceDirectory.callerTeams(ctx, grant.member)
		return err == nil && slices.ContainsFunc(teams, func(team workspaceTeam) bool {
			_, assigned := team.Members[author]
			return workspaceTeamPrefix+team.ID == release.Team && assigned
		})
	}
}
