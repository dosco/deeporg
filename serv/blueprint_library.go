package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const blueprintLibraryKind = "blueprint_library"

var (
	errBlueprintName    = errors.New("Choose a unique name of up to 48 lowercase letters, numbers and hyphens, starting with a letter.")
	errBlueprintLibrary = errors.New("The private Blueprint library is unavailable or has changed. Reload the catalog and try again.")
	errBlueprintExport  = errors.New("Only an installation administrator can export a draft they taught here.")
	errBlueprintLesson  = errors.New("Check the current count and confirm the target before saving the draft.")
)

type blueprintDraft struct {
	PrivateSkill string               `json:"private_skill,omitempty"`
	TeamOrigin   *blueprintTeamOrigin `json:"team_origin,omitempty"`
	Origin       *blueprintOrigin     `json:"origin,omitempty"`
	File         blueprintFile        `json:"file"`
	Imported     bool                 `json:"imported"`
	Parent       string               `json:"parent,omitempty"`
	ForkedFrom   string               `json:"forked_from,omitempty"`
	Base         *int                 `json:"base,omitempty"`
	History      []blueprintRevision  `json:"history,omitempty"`
	Retired      bool                 `json:"retired,omitempty"`
	Epoch        int64                `json:"epoch,omitempty"`
	Receipt      string               `json:"receipt,omitempty"`
}

type blueprintLibrary struct {
	Drafts  []blueprintDraft `json:"drafts"`
	key     string
	version int64
}

func (s *graphjinService) blueprintStore() *sqlAuthStore {
	if s.accounts != nil && s.accounts.store != nil {
		return s.accounts.store
	}
	return s.configStore()
}

func (s *graphjinService) blueprintLibrary(ctx context.Context, ns string) (blueprintLibrary, error) {
	lib := blueprintLibrary{key: blueprintScope(ctx, ns), version: -1}
	st := s.blueprintStore()
	if st == nil || !s.blueprintsAllowed(ctx) {
		return lib, errBlueprintLibrary
	}
	conn := st.configConnection(ctx)
	query := authGet
	if _, transactional := conn.(*sql.Tx); transactional && st.dbType != "sqlite" && st.dbType != "sqlite3" {
		query = authGetLocked
	}
	row, err := st.scanRow(st.statement(query).Row(ctx, conn, blueprintLibraryKind, lib.key))
	if err != nil {
		return lib, errBlueprintLibrary
	}
	if row != nil {
		if json.Unmarshal(row.data, &lib) != nil {
			return lib, errBlueprintLibrary
		}
		lib.version = row.version
	}
	return lib, nil
}

func (lib blueprintLibrary) find(name string) (blueprintDraft, bool) {
	for _, d := range lib.Drafts {
		if d.File.Blueprint.Name == name {
			return d, true
		}
	}
	return blueprintDraft{}, false
}

func (s *graphjinService) countBlueprintOrigin(ctx context.Context, ns string, m blueprintMapping) blueprintTeamOrigin {
	if m.Release != "" {
		lib, err := s.blueprintLibrary(ctx, ns)
		if d, ok := lib.find(m.Name); err == nil && ok && d.TeamOrigin != nil && d.File.Digest == m.Release {
			return *d.TeamOrigin
		}
	}
	return blueprintTeamOrigin{}
}

// Built-ins remain available without a configuration store.
func (s *graphjinService) localBlueprint(ctx context.Context, ns, name string) (blueprint, string, bool) {
	b, digest, _, ok := s.blueprintRelease(ctx, ns, name, "")
	return b, digest, ok
}

func (s *graphjinService) canSaveBlueprint(ctx context.Context) bool {
	return s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionInsert) && !s.conf().artifactSourceReadOnly()
}

func (d blueprintDraft) sameImport(other blueprintDraft) bool {
	return !d.Retired && d.File.Digest == other.File.Digest && sameBlueprintOrigin(d.Origin, other.Origin) && sameBlueprintTeamOrigin(d.TeamOrigin, other.TeamOrigin)
}

func sameBlueprintTeamOrigin(a, b *blueprintTeamOrigin) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (s *graphjinService) saveBlueprintDraft(ctx context.Context, ns string, draft blueprintDraft) (bool, error) {
	st := s.blueprintStore()
	if st == nil || !s.canSaveBlueprint(ctx) {
		return false, errBlueprintLibrary
	}
	lib, err := s.blueprintLibrary(ctx, ns)
	if err != nil {
		return false, err
	}
	if existing, ok := lib.find(draft.File.Blueprint.Name); ok {
		if !existing.sameImport(draft) {
			return false, errBlueprintName
		}
		return true, nil
	}
	lib.Drafts = append(lib.Drafts, draft)
	data, err := json.Marshal(lib)
	if err != nil || len(data) > 60*1024 || !core.SourceAccessStillCurrent(ctx) {
		return false, errBlueprintLibrary
	}
	var ok bool
	if tx, ok := accessConnection(ctx, st.db).(*sql.Tx); ok {
		local := *st
		local.tx = tx
		st = &local
	}
	if lib.version < 0 {
		ok, err = st.insertIfAbsent(ctx, blueprintLibraryKind, lib.key, lib, time.Time{})
	} else {
		ok, err = st.updateIfVersion(ctx, blueprintLibraryKind, lib.key, lib, lib.version, time.Time{})
	}
	if err != nil || !ok {
		if st.tx != nil && err != nil {
			return false, err
		}
		// Repeated imports racing the same version acknowledge only an exact match.
		current, readErr := s.blueprintLibrary(ctx, ns)
		if d, exists := current.find(draft.File.Blueprint.Name); readErr == nil && exists && d.sameImport(draft) {
			return true, nil
		}
		return false, errBlueprintLibrary
	}
	return false, nil
}

// As with a report lesson, a proof is useful only for this owner, revision
// and replay. A restart without a store key requires another preview.
func (s *graphjinService) blueprintProof(ctx context.Context, ns, action string, parts ...any) string {
	key := s.conf().storeSealKey
	if key == "" {
		root := s.liveService()
		if root.blueprintProofKey.Load() == nil {
			k := taskRandomHex()
			root.blueprintProofKey.CompareAndSwap(nil, &k)
		}
		key = *root.blueprintProofKey.Load()
	}
	scope := documentHash(action, blueprintScope(ctx, ns), workspaceScope(ctx).version, s.conf().storeVersion, parts)
	return DeriveStoreSecret(key, "blueprint/"+scope)
}

func (s *graphjinService) blueprintTransfer(ctx context.Context, ns string, cmd blueprintCommand) (blueprintTransferResult, error) {
	var out blueprintTransferResult
	if !s.blueprintsAllowed(ctx) || s.blueprintStore() == nil {
		return out, errBlueprintLibrary
	}
	var file blueprintFile
	var err error
	switch cmd.Action {
	case "inspect", "install":
		file, err = inspectBlueprintFile([]byte(cmd.File))
		if err != nil {
			return out, err
		}
		out.Review = s.blueprintProof(ctx, ns, "install", file.Digest)
	case "teach", "save":
		// Recompute the original example on both requests. Never accept the
		// browser's assertion that a count or corrected verdict was verified.
		lesson, readErr := s.blueprintLessonExample(ctx, ns, cmd.Task, cmd.Source)
		if readErr != nil {
			return out, readErr
		}
		report := lesson.example
		if cmd.Action == "teach" && cmd.Review != "" && cmd.Review != report.Review {
			return out, errBlueprintStale
		}
		if cmd.Maximum == nil || report.Value != cmd.Expected {
			return out, errBlueprintLesson
		}
		file, err = makeBlueprintFile(lesson.template, cmd.Name, *cmd.Maximum)
		if err != nil {
			return out, err
		}
		if file.rehearse() != nil {
			return out, errBlueprintFile
		}
		out.Passed, err = blueprintPasses(report.Value, file.Maximum)
		if err != nil {
			return out, errBlueprintLesson
		}
		out.Review = s.blueprintProof(ctx, ns, "save", cmd.Task, report.Review, file.Digest)
	case "review", "export":
		lib, err := s.blueprintLibrary(ctx, ns)
		draft, ok := lib.find(cmd.Name)
		if err != nil || !ok || draft.Imported || draft.Parent != "" || draft.Retired || !s.installationAdmin(ctx) {
			return out, errBlueprintExport
		}
		file, err = inspectBlueprintFile([]byte(draft.File.text()))
		if err != nil {
			return out, err
		}
		out.Review = s.blueprintProof(ctx, ns, "export", file.Digest, lib.version)
		if cmd.Action == "export" {
			owner, _ := artifactUserID(ctx)
			// Apply the existing owner/publisher transition, with the narrower
			// installation authority required to take a copy outside DeepORG.
			if _, _, _, err := skillPublicationState("publish", true, s.installationAdmin(ctx), "", annotationTierObserved, owner); err != nil || cmd.Review != out.Review {
				return out, errBlueprintStale
			}
		}
	default:
		return out, errBlueprintFile
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return out, errBlueprintStale
	}
	if cmd.Action == "install" || cmd.Action == "save" {
		if cmd.ApprovedSkill != nil {
			out.Existing, err = s.saveBlueprintWithSkill(ctx, ns, cmd, file, out.Review)
		} else {
			if cmd.Review != out.Review {
				return out, errBlueprintStale
			}
			out.Existing, err = s.saveBlueprintDraft(ctx, ns, blueprintDraft{File: file, Imported: cmd.Action == "install"})
		}
		if err != nil {
			return out, err
		}
	}
	if cmd.Action == "review" || cmd.Action == "export" || cmd.Action == "inspect" {
		out.File = file.text()
	}
	out.Name = file.Blueprint.Name
	return out, nil
}

type blueprintTransferResult struct {
	Name     string `json:"name"`
	File     string `json:"file"`
	Review   string `json:"review"`
	Existing bool   `json:"existing"`
	Passed   bool   `json:"passed"`
}
