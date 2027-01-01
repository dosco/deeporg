package serv

import (
	"bytes"
	"context"
	"errors"
	"time"
)

var errBlueprintRecurringDraft = errors.New("Include a schedule, an opening threshold, a recovery target and the number of consecutive recovery checks. For a below-threshold monitor, also give a maximum for the saved report.")

// The service resolves local bindings for the owner to review. Omitted targets must not turn into
// zero, and the model cannot provide a grant, a watch or a task.
type blueprintMonitorSuggestion struct {
	Name      string `json:"name"`
	Cron      string `json:"cron"`
	Direction string `json:"direction"`
	Threshold *int   `json:"threshold"`
	Recovery  *int   `json:"recovery"`
	Checks    int    `json:"checks"`
	Maximum   *int   `json:"maximum,omitempty"`
}

type blueprintRecurringProposal struct {
	Mapping    blueprintMapping  `json:"mapping"`
	SaveReview string            `json:"save_review"`
	Count      standingCountRule `json:"count"`
	Cron       string            `json:"cron"`
	Zone       string            `json:"zone"`
	Next       time.Time         `json:"next"`
}

func (s *graphjinService) canCreateBlueprintMonitor(ctx context.Context) bool {
	return s.canSaveBlueprint(ctx) && s.nativeSystemRootAccess(ctx, watchesRootTable, systemActionInsert)
}

// Bind the bot, skill and exact published formula before drafting the monitor and policy.
// Use the same resolution as a local report, including its revision pins.
func (s *graphjinService) blueprintMonitorSelection(ctx context.Context, cmd blueprintCommand) (blueprintBinding, error) {
	if !s.canCreateBlueprintMonitor(ctx) || cmd.Source == "" || !validZone(cmd.Zone) {
		return blueprintBinding{}, errBlueprintStale
	}
	sources, err := s.blueprintSources(ctx, "", cmd.Source, false)
	if err != nil || len(sources) != 1 || !sources[0].DefaultDatabase {
		return blueprintBinding{}, errBlueprintStale
	}
	m := cmd.Mapping
	m.Name, m.Publication = publishedCountTemplate.Name, blueprintPublicationID(sources[0].publication)
	if cmd.DraftSkill {
		if m.Profile == "" || m.Skill != "" {
			return blueprintBinding{}, errBlueprintStale
		}
		if m.Profile == "default" {
			return blueprintBinding{Mapping: m}, nil
		}
		bot, err := s.blueprintSkillBot(ctx, m.Profile)
		if err != nil {
			return blueprintBinding{}, err
		}
		return blueprintBinding{Mapping: m, Pin: bot.pin}, nil
	}
	a, _, err := s.resolveBlueprint(ctx, "", m, publishedCountTemplate)
	return a, err
}

// Rehearse the private release and assignment without saving either. Each
// original endpoint will recompute its own proof before committing. Only
// standingCommand can review and start monitoring with real grant/clock IDs.
func (s *graphjinService) previewRecurringBlueprint(ctx context.Context, cmd blueprintCommand, selected blueprintBinding, raw []byte, skill *blueprintSkillProposal) (blueprintAgentProposal, error) {
	var out blueprintAgentProposal
	var spec blueprintMonitorSuggestion
	if len(raw) > 2048 || !decodePermissionBody(bytes.NewReader(raw), &spec) || spec.Threshold == nil || spec.Recovery == nil {
		return out, errBlueprintRecurringDraft
	}
	count := standingCountRule{Direction: spec.Direction, Threshold: *spec.Threshold, Recovery: *spec.Recovery, Checks: spec.Checks}
	schedule, err := parseWatchSchedule(spec.Cron, cmd.Zone)
	if err != nil || !count.valid() {
		return out, errBlueprintRecurringDraft
	}
	now := time.Now().UTC()
	next := schedule.next(now)
	if !next.Before(now.Add(30 * 24 * time.Hour)) {
		return out, errBlueprintRecurringDraft
	}
	m := selected.Mapping
	m.Name, m.Maximum = spec.Name, count.Threshold
	if count.Direction == "below" {
		if spec.Maximum == nil || *spec.Maximum < 0 || *spec.Maximum > maxBlueprintMaximum {
			return out, errBlueprintRecurringDraft
		}
		m.Maximum = *spec.Maximum
	} else if spec.Maximum != nil && *spec.Maximum != count.Threshold {
		return out, errBlueprintRecurringDraft
	}
	file, err := makeBlueprintFile(publishedCountTemplate.Name, m.Name, m.Maximum)
	if err != nil {
		return out, err
	}
	m.Release = file.Digest
	lib, err := s.blueprintLibrary(ctx, "")
	if err != nil {
		return out, err
	}
	var epoch int64
	if existing, found := lib.find(m.Name); found {
		if skill != nil || !existing.sameImport(blueprintDraft{File: file}) {
			return out, errBlueprintName
		}
		epoch = existing.Epoch
	}
	var a blueprintBinding
	var report blueprintReport
	if skill != nil {
		m.Skill = skill.ID
		a, report, err = s.previewSkillAssignment(ctx, cmd.Source, m, file.Blueprint, skill)
	} else {
		a, report, err = s.previewBlueprint(ctx, "", m, "", file.Blueprint, epoch, blueprintTeamOrigin{})
	}
	if err != nil {
		return out, err
	}
	if skill == nil {
		report.Task = a.id(ctx, "")
	}
	monitor, _, err := s.loadStanding(ctx, reportMonitor(a.id(ctx, "")))
	if err != nil {
		return out, err
	}
	if monitor.Active || monitor.Case != "" {
		return blueprintAgentProposal{Question: "This task already has a monitor or an open case. Choose a new Blueprint name or review the existing monitor in Running."}, nil
	}
	trial, err := s.blueprintTransfer(ctx, "", blueprintCommand{
		Action: "teach", Source: cmd.Source, Name: m.Name, Maximum: &m.Maximum, Expected: report.Value,
	})
	if err != nil {
		return out, err
	}
	return blueprintAgentProposal{
		Example: &report, Passed: report.Passed,
		Recurring: &blueprintRecurringProposal{Mapping: m, SaveReview: trial.Review, Count: count, Cron: schedule.Cron, Zone: cmd.Zone, Next: next},
	}, nil
}
