package serv

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

var (
	errBlueprintChange   = errors.New("This change is unavailable. Refresh the catalog and compare the current release again.")
	errBlueprintContract = errors.New("This file must have the same report name, template and dependencies. Install a different report under its own name.")
	errBlueprintCapacity = errors.New("This change would exceed the private library size limit. Existing releases are unchanged.")
)

// Only the name and maximum can vary in a canonical v1 file. Reconstruct
// historical definitions through the same validator and verify their digest.
// A future template must supply its own compatibility check.
type blueprintRevision struct {
	Origin     *blueprintOrigin     `json:"origin,omitempty"`
	TeamOrigin *blueprintTeamOrigin `json:"team_origin,omitempty"`
	Template   string               `json:"template,omitempty"`
	Standing   *standingBlueprint   `json:"standing,omitempty"`
	Workflow   *workflowBlueprint   `json:"workflow,omitempty"`
	Digest     string               `json:"digest"`
	Maximum    int                  `json:"maximum"`
	Base       *int                 `json:"base,omitempty"`
	Replaced   time.Time            `json:"replaced"`
	Change     string               `json:"change"`
}

func (d blueprintDraft) catalogEntry() map[string]any {
	return map[string]any{"private_skill": d.PrivateSkill, "origin": d.Origin, "team_origin": d.TeamOrigin, "blueprint": d.File.Blueprint, "maximum": d.File.Maximum, "digest": d.File.Digest, "imported": d.Imported, "parent": d.Parent, "forked_from": d.ForkedFrom, "history": d.History, "retired": d.Retired, "epoch": d.Epoch}
}

func (d blueprintDraft) historical(v blueprintRevision) (blueprintFile, error) {
	f, err := makeBlueprintFile(d.File.Template, d.File.Blueprint.Name, v.Maximum)
	if err != nil || f.Digest != v.Digest || f.rehearse() != nil {
		return blueprintFile{}, errBlueprintFile
	}
	return f, nil
}

// Only a verified open assignment can request a historical digest. The
// catalog, preview and activation paths always resolve the current head.
func (s *graphjinService) blueprintRelease(ctx context.Context, ns, name, pinned string) (blueprint, string, int64, bool) {
	if b, ok := blueprintByName(name); ok {
		return b, "", 0, pinned == ""
	}
	lib, err := s.blueprintLibrary(ctx, ns)
	d, ok := lib.find(name)
	if err != nil || !ok || d.Retired {
		return blueprint{}, "", 0, false
	}
	f, e := inspectBlueprintFile([]byte(d.File.text()))
	if e != nil {
		return blueprint{}, "", 0, false
	}
	if pinned != "" && pinned != f.Digest {
		for _, v := range d.History {
			if v.Digest == pinned {
				old, e := d.historical(v)
				return old.Blueprint, old.Digest, d.Epoch, e == nil
			}
		}
		return blueprint{}, "", 0, false
	}
	return f.Blueprint, f.Digest, d.Epoch, true
}

type blueprintChange struct {
	Operation  string `json:"operation"`
	Fork       string `json:"fork,omitempty"`
	Revision   int    `json:"revision,omitempty"`
	Resolution string `json:"resolution,omitempty"`
}

type blueprintComparison struct {
	Assignments *blueprintAssignmentPreview `json:"assignments,omitempty"`
	Name        string                      `json:"name"`
	Current     int                         `json:"current"`
	Proposed    int                         `json:"proposed"`
	Digest      string                      `json:"digest"`
	Base        *int                        `json:"base,omitempty"`
	Incoming    *int                        `json:"incoming,omitempty"`
	Conflict    bool                        `json:"conflict,omitempty"`
	Review      string                      `json:"review,omitempty"`
	Applied     bool                        `json:"applied,omitempty"`
}

func (s *graphjinService) canManageBlueprint(ctx context.Context) bool {
	return s.canSaveBlueprint(ctx) && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate)
}

// Prepare a new definition only. No task, skill, approval, receipt or watch
// is copied or rewritten. Rehearsing a definition never reads business data.
func (lib blueprintLibrary) prepareChange(d blueprintDraft, cmd blueprintCommand) (blueprintDraft, blueprintComparison, error) {
	c := *cmd.Change
	f, err := inspectBlueprintFile([]byte(d.File.text()))
	v := blueprintComparison{Name: cmd.Name, Current: f.Maximum, Proposed: f.Maximum}
	if err != nil || d.Retired != (c.Operation == "restore") {
		return d, v, errBlueprintChange
	}
	if c.Operation != "update" && c.Operation != "sync" && c.Operation != "shared_update" && c.Resolution != "" {
		return d, v, errBlueprintChange
	}
	switch c.Operation {
	case "retire", "restore":
		d.Retired = !d.Retired
	case "fork":
		if _, found := lib.find(c.Fork); found {
			return d, v, errBlueprintName
		}
		v.Name = c.Fork
		d = blueprintDraft{Origin: d.Origin, TeamOrigin: d.TeamOrigin, Parent: cmd.Name, ForkedFrom: f.Digest, Base: &f.Maximum}
		if cmd.Maximum != nil {
			v.Proposed = *cmd.Maximum
		}
	case "customize":
		if cmd.Maximum == nil || *cmd.Maximum == f.Maximum {
			return d, v, errBlueprintChange
		}
		if d.Imported && d.Base == nil {
			d.Base = &f.Maximum
		}
		v.Proposed = *cmd.Maximum
	case "rollback":
		if c.Revision < 1 || c.Revision > len(d.History) {
			return d, v, errBlueprintChange
		}
		old := d.History[c.Revision-1]
		if _, err := d.historical(old); err != nil {
			return d, v, err
		}
		if old.Digest == f.Digest && sameBlueprintOrigin(old.Origin, d.Origin) &&
			sameBlueprintTeamOrigin(old.TeamOrigin, d.TeamOrigin) && sameBlueprintBase(old.Base, d.Base) {
			return d, v, errors.New("That definition is already current. Choose another revision.")
		}
		v.Proposed, d.Base, d.Origin = old.Maximum, old.Base, old.Origin
		if old.TeamOrigin != nil {
			d.TeamOrigin = old.TeamOrigin
		}
	case "update", "sync", "shared_update":
		var input string
		var unchangedOrigin bool
		if c.Operation == "sync" {
			parent, ok := lib.find(d.Parent)
			if !ok || parent.Retired || d.Parent == "" {
				return d, v, errBlueprintChange
			}
			input = parent.File.text()
			unchangedOrigin = sameBlueprintOrigin(d.Origin, parent.Origin)
			d.Origin = parent.Origin
		} else {
			if !d.Imported || d.Parent != "" || (c.Operation == "shared_update") != (d.TeamOrigin != nil) {
				return d, v, errBlueprintChange
			}
			input = cmd.File
		}
		incoming, err := inspectBlueprintFile([]byte(input))
		if err != nil {
			return d, v, errBlueprintFile
		}
		want := cmd.Name
		if c.Operation == "sync" {
			want = d.Parent
		}
		if incoming.Template != f.Template || incoming.Blueprint.Name != want {
			return d, v, errBlueprintContract
		}
		v.Base = d.Base
		if v.Base == nil {
			v.Base = &f.Maximum
		}
		v.Incoming = &incoming.Maximum
		if c.Operation != "shared_update" && *v.Base == incoming.Maximum && (d.Origin == nil || unchangedOrigin) {
			return d, v, errors.New("The source release is unchanged. Your local target is still in place.")
		}
		v.Proposed = incoming.Maximum
		if *v.Base == incoming.Maximum {
			v.Proposed = f.Maximum
		}
		v.Conflict = *v.Base != incoming.Maximum && *v.Base != f.Maximum && f.Maximum != incoming.Maximum
		if v.Conflict {
			switch c.Resolution {
			case "local":
				v.Proposed = f.Maximum
			case "incoming":
			case "":
				return d, v, nil
			default:
				return d, v, errBlueprintChange
			}
		} else if c.Resolution != "" {
			return d, v, errBlueprintChange
		}
		d.Base = v.Incoming
	default:
		return d, v, errBlueprintChange
	}
	next, err := makeBlueprintFile(f.Template, v.Name, v.Proposed)
	if err != nil {
		return d, v, err
	}
	if next.rehearse() != nil {
		return d, v, errBlueprintFile
	}
	d.File = next
	v.Digest = next.Digest
	return d, v, nil
}

func sameBlueprintBase(a, b *int) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// Compare and apply share the same compiler. The library version guards
// both sides of a fork or sync. One CAS stores the new head, its history
// and the retry receipt, so an interruption cannot expose a partial change.
func (s *graphjinService) changeBlueprint(ctx context.Context, ns string, cmd blueprintCommand) (blueprintComparison, error) {
	var empty blueprintComparison
	if cmd.Change == nil || cmd.Action != "apply" && cmd.Action != "compare" || !s.canManageBlueprint(ctx) {
		return empty, errBlueprintChange
	}
	if cmd.Change.Operation != "shared_update" {
		return s.applyBlueprintChange(ctx, ns, cmd, s.blueprintStore(), workspaceMembership{})
	}
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok || cmd.File != "" || cmd.Expected == "" {
		return empty, errBlueprintTeam
	}
	if cmd.Action == "compare" {
		return s.applyBlueprintChange(ctx, ns, cmd, st, member)
	}
	_ = workspaceTeams(ctx)
	var view blueprintComparison
	err := s.withBlueprintTeamWrite(ctx, st, member, func(c context.Context, local *sqlAuthStore) error {
		var err error
		view, err = s.applyBlueprintChange(c, ns, cmd, local, member)
		return err
	})
	return view, err
}

func (s *graphjinService) applyBlueprintChange(ctx context.Context, ns string, cmd blueprintCommand, st *sqlAuthStore, member workspaceMembership) (blueprintComparison, error) {
	var empty blueprintComparison
	lib, err := s.blueprintLibrary(ctx, ns)
	old, ok := lib.find(cmd.Name)
	if err != nil || !ok {
		return empty, errBlueprintLibrary
	}
	target := cmd.Name
	if cmd.Change.Operation == "fork" {
		target = cmd.Change.Fork
	}
	var incomingShared *blueprintTeamRelease
	if cmd.Change.Operation == "shared_update" {
		if old.TeamOrigin == nil || old.Retired || !old.Imported || old.Parent != "" {
			return empty, errBlueprintTeam
		}
		shared, err := readBlueprintTeamLibrary(ctx, st, blueprintTeamKey(ctx, ns))
		if err != nil {
			return empty, err
		}
		pos := slices.IndexFunc(shared.Releases, func(r blueprintTeamRelease) bool {
			return r.ID == old.TeamOrigin.ID && r.Version == cmd.Expected
		})
		if pos < 0 || shared.Releases[pos].Standing != nil || shared.Releases[pos].Workflow != nil ||
			!shared.Releases[pos].canAdopt(ctx, member) || !core.SourceAccessStillCurrent(ctx) {
			return empty, errBlueprintTeam
		}
		incomingShared = &shared.Releases[pos]
	}
	receipt := documentHash(cmd)
	if existing, found := lib.find(target); found && cmd.Action == "apply" && existing.Receipt == receipt && core.SourceAccessStillCurrent(ctx) {
		return blueprintComparison{Name: target, Proposed: existing.File.Maximum, Digest: existing.File.Digest, Applied: true}, nil
	}
	source := old
	if incomingShared != nil {
		if incomingShared.Version == old.TeamOrigin.Version {
			return empty, errBlueprintTeam
		}
		file, err := inspectBlueprintFile([]byte(incomingShared.File.text()))
		if err != nil || file.Digest != incomingShared.Digest || file.Template != old.File.Template {
			return empty, errBlueprintContract
		}
		// Normalize the offered report to the name of this private copy.
		// The original shared ID and version were checked above.
		local, err := makeBlueprintFile(file.Template, cmd.Name, file.Maximum)
		if err != nil {
			return empty, err
		}
		cmd.File = local.text()
		source.TeamOrigin = &incomingShared.blueprintTeamOrigin
	}
	if cmd.Change.Operation == "update" && old.Origin != nil {
		c, e := s.loadExchange(ctx)
		if e != nil || cmd.File != "" {
			return empty, errExchange
		}
		r, e := c.available(cmd.Expected)
		if e != nil || r.Key != old.Origin.Key || r.Version <= old.Origin.Version || r.Report.Blueprint.Name != cmd.Name {
			return empty, errExchange
		}
		cmd.File = r.Report.text()
		source.Origin = r.origin()
	}
	next, v, err := lib.prepareChange(source, cmd)
	if err != nil {
		return empty, err
	}
	if v.Conflict && cmd.Change.Resolution == "" {
		if cmd.Action == "compare" {
			return v, nil
		}
		return empty, errBlueprintChange
	}
	input := cmd
	input.Action, input.Review = "compare", ""
	v.Review = s.blueprintProof(ctx, ns, "release", lib.version, input, old.File.Digest, v)
	if cmd.Action == "compare" {
		switch cmd.Change.Operation {
		case "customize", "update", "shared_update", "sync", "rollback":
			v.Assignments = s.previewBlueprintAssignments(ctx, ns, cmd.Name, v.Proposed)
			if !s.canManageBlueprint(ctx) || !core.SourceAccessStillCurrent(ctx) {
				return empty, errBlueprintChange
			}
		}
		return v, nil
	}
	if v.Review != cmd.Review {
		return empty, errBlueprintChange
	}
	next.Epoch++
	next.Receipt = receipt
	if target != cmd.Name {
		lib.Drafts = append(lib.Drafts, next)
	} else {
		if next.Retired == old.Retired {
			if incomingShared != nil {
				// Earlier revisions written before shared upgrades all used the
				// copy's original shared baseline.
				for i := range next.History {
					if next.History[i].TeamOrigin == nil {
						next.History[i].TeamOrigin = old.TeamOrigin
					}
				}
			}
			next.History = append(next.History, blueprintRevision{Origin: old.Origin, TeamOrigin: old.TeamOrigin, Digest: old.File.Digest, Maximum: old.File.Maximum, Base: old.Base, Change: cmd.Change.Operation, Replaced: time.Now().UTC()})
		}
		for i, d := range lib.Drafts {
			if d.File.Blueprint.Name == target {
				lib.Drafts[i] = next
				break
			}
		}
	}
	raw, err := json.Marshal(lib)
	// Leave space to retire and restore even when history is full.
	if err != nil || len(raw) > 60*1024 && next.Retired == old.Retired {
		return empty, errBlueprintCapacity
	}
	if !core.SourceAccessStillCurrent(ctx) || !s.canManageBlueprint(ctx) {
		return empty, errBlueprintChange
	}
	updated, err := st.updateIfVersion(ctx, blueprintLibraryKind, lib.key, lib, lib.version, time.Time{})
	if err != nil || !updated {
		return empty, errBlueprintLibrary
	}
	if incomingShared != nil {
		if err := recordBlueprintAdoption(ctx, st, ns, next.TeamOrigin); err != nil {
			return empty, err
		}
	}
	v.Applied = true
	return v, nil
}
