package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const blueprintTeamKind = "blueprint_team_releases"

var errBlueprintTeam = errors.New("This shared Blueprint or your access changed. Refresh the library and review it again.")

const (
	blueprintTeamAudience    = "team"
	blueprintMemberAudience  = "member"
	blueprintAccountAudience = "account"
)

type blueprintAudience struct {
	Team        string `json:"team,omitempty"`
	Recipient   string `json:"recipient,omitempty"`
	AccountWide bool   `json:"account_wide,omitempty"`
}

func (a blueprintAudience) kind() string {
	if a.AccountWide {
		return blueprintAccountAudience
	}
	if a.Recipient != "" {
		return blueprintMemberAudience
	}
	return blueprintTeamAudience
}

func (a blueprintAudience) key() string {
	switch a.kind() {
	case blueprintAccountAudience:
		return "account"
	case blueprintMemberAudience:
		return "member:" + a.Recipient
	default:
		return a.Team
	}
}

type blueprintTeamOrigin struct {
	ID      string `json:"id"`
	Digest  string `json:"digest"`
	Version string `json:"version"`
}

type blueprintTeamRelease struct {
	blueprintTeamOrigin
	blueprintAudience
	Publisher         string                `json:"publisher_membership"`
	File              blueprintFile         `json:"file,omitzero"`
	Standing          *standingBlueprint    `json:"standing,omitempty"`
	Workflow          *workflowBlueprint    `json:"workflow,omitempty"`
	History           []blueprintRevision   `json:"history,omitempty"`
	Published         time.Time             `json:"published,omitzero"`
	Withdrawn         bool                  `json:"withdrawn,omitempty"`
	RollbackReceipt   string                `json:"rollback_receipt,omitempty"`
	Corrections       []blueprintCorrection `json:"corrections,omitempty"`
	CorrectionReceipt string                `json:"correction_receipt,omitempty"`
}

type blueprintTeamLibrary struct {
	Releases []blueprintTeamRelease `json:"releases"`
	version  int64
}

type blueprintTeamView struct {
	blueprintTeamOrigin
	Audience    string                    `json:"audience,omitempty"`
	Outgoing    bool                      `json:"outgoing,omitempty"`
	Team        string                    `json:"team"`
	TeamName    string                    `json:"team_name"`
	Blueprint   blueprint                 `json:"blueprint,omitzero"`
	Standing    *standingBlueprint        `json:"standing,omitempty"`
	Workflow    *workflowBlueprintView    `json:"workflow,omitempty"`
	Maximum     int                       `json:"maximum"`
	CanWithdraw bool                      `json:"can_withdraw"`
	CanManage   bool                      `json:"can_manage,omitempty"`
	Withdrawn   bool                      `json:"withdrawn,omitempty"`
	CanSuggest  bool                      `json:"can_suggest,omitempty"`
	CanReview   bool                      `json:"can_review_corrections,omitempty"`
	Corrections []blueprintCorrectionView `json:"corrections,omitempty"`
}

type blueprintTeamAction struct {
	blueprintAudience
	ID         string `json:"id,omitempty"`
	Version    string `json:"version,omitempty"`
	Name       string `json:"name,omitempty"`
	Correction string `json:"correction,omitempty"`
}

type blueprintTeamResponse struct {
	CanShare          bool                   `json:"can_share,omitempty"`
	CanPublishAccount bool                   `json:"can_publish_account,omitempty"`
	AudienceName      string                 `json:"audience_name,omitempty"`
	Teams             []blueprintChoice      `json:"teams,omitempty"`
	Releases          []blueprintTeamView    `json:"releases,omitempty"`
	Archived          []blueprintTeamView    `json:"archived,omitempty"`
	Changes           []blueprintFieldChange `json:"changes,omitempty"`
	File              *blueprintFile         `json:"file,omitempty"`
	Standing          *standingBlueprint     `json:"standing,omitempty"`
	Workflow          *workflowBlueprintView `json:"workflow,omitempty"`
	Review            string                 `json:"review,omitempty"`
	Name              string                 `json:"name,omitempty"`
	Saved             bool                   `json:"saved,omitempty"`
}

// The account lock already serializes team membership and access policy
// changes. Keep the shared release and private draft write on that store.
func (s *graphjinService) blueprintTeamStore(ctx context.Context) (*sqlAuthStore, workspaceMembership, bool) {
	member, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	st, directory := s.blueprintStore(), s.workspaceDirectory
	if !scoped || member.ID == 0 || member.MembershipID == 0 || workspaceScope(ctx).version == "" ||
		st == nil || directory == nil || st.db != directory.db || !s.blueprintsAllowed(ctx) {
		return nil, member, false
	}
	return st, member, true
}

func blueprintTeamKey(ctx context.Context, ns string) string {
	return documentHash(workAccountID(ctx), ns)
}

func readBlueprintTeamLibrary(ctx context.Context, st *sqlAuthStore, key string) (blueprintTeamLibrary, error) {
	lib := blueprintTeamLibrary{version: -1}
	row, err := st.scanRow(st.statement(authGet).Row(ctx, st.configConnection(ctx), blueprintTeamKind, key))
	if err != nil {
		return lib, err
	}
	if row != nil {
		if err := json.Unmarshal(row.data, &lib); err != nil {
			return lib, err
		}
		lib.version = row.version
	}
	return lib, nil
}

func writeBlueprintTeamLibrary(ctx context.Context, st *sqlAuthStore, key string, lib blueprintTeamLibrary) error {
	raw, err := json.Marshal(lib)
	if err != nil || len(raw) > 60*1024 || !core.SourceAccessStillCurrent(ctx) {
		return errBlueprintTeam
	}
	var saved bool
	if lib.version < 0 {
		saved, err = st.insertIfAbsent(ctx, blueprintTeamKind, key, lib, time.Time{})
	} else {
		saved, err = st.updateIfVersion(ctx, blueprintTeamKind, key, lib, lib.version, time.Time{})
	}
	if err != nil {
		return err
	}
	if !saved {
		return errBlueprintTeam
	}
	return nil
}

func (s *graphjinService) blueprintTeamView(ctx context.Context, ns string) (blueprintTeamResponse, error) {
	var out blueprintTeamResponse
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok {
		return out, nil
	}
	out.CanShare = s.canManageBlueprint(ctx)
	out.CanPublishAccount = out.CanShare && member.Role == "admin"
	names := workspaceTeamNames(ctx)
	for ref, name := range names {
		if rights, member := workspaceTeamMembership(ctx, ref); member && rights.Publish && s.canManageBlueprint(ctx) {
			out.Teams = append(out.Teams, blueprintChoice{ID: ref, Name: name})
		}
	}
	slices.SortFunc(out.Teams, func(a, b blueprintChoice) int {
		if order := strings.Compare(a.Name, b.Name); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	lib, err := readBlueprintTeamLibrary(ctx, st, blueprintTeamKey(ctx, ns))
	if err != nil {
		return out, err
	}
	for _, shared := range lib.Releases {
		if shared.Workflow != nil && (!shared.Workflow.valid() || shared.Workflow.digest() != shared.Digest) {
			continue
		}
		canManage := out.CanShare && shared.canManage(ctx, member)
		if shared.Withdrawn && !canManage {
			continue
		}
		if shared.Withdrawn || shared.canAdopt(ctx, member) || shared.Recipient != "" && shared.Publisher == member.owner() {
			name := names[shared.Team]
			outgoing := shared.Recipient != "" && shared.Publisher == member.owner()
			if shared.AccountWide {
				name = member.Name
			} else if outgoing {
				name = "Member " + shared.Recipient
			} else if shared.Recipient != "" {
				name = "Shared with you"
			}
			view := blueprintTeamView{
				blueprintTeamOrigin: shared.blueprintTeamOrigin, Audience: shared.kind(), Outgoing: outgoing,
				Team: shared.Team, TeamName: name, Blueprint: shared.File.Blueprint, Standing: shared.Standing, Maximum: shared.File.Maximum,
				CanWithdraw: canManage && !shared.Withdrawn, CanManage: canManage, Withdrawn: shared.Withdrawn,
				CanReview:  canManage && shared.Publisher == member.owner(),
				CanSuggest: shared.Standing == nil && shared.Workflow == nil && shared.Publisher != member.owner() && s.canSaveBlueprint(ctx),
			}
			if shared.Workflow != nil {
				view.Workflow = shared.Workflow.view()
			}
			for _, correction := range shared.Corrections {
				mine := correction.Author == member.owner()
				if mine || view.CanReview {
					view.Corrections = append(view.Corrections, blueprintCorrectionView{ID: correction.ID, Maximum: correction.Maximum, Mine: mine})
				}
			}
			if shared.Withdrawn {
				out.Archived = append(out.Archived, view)
			} else {
				out.Releases = append(out.Releases, view)
			}
		}
	}
	return out, nil
}

func (r blueprintTeamRelease) canAdopt(ctx context.Context, member workspaceMembership) bool {
	if r.Withdrawn {
		return false
	}
	switch r.kind() {
	case blueprintAccountAudience:
		return true
	case blueprintMemberAudience:
		return member.owner() == r.Recipient
	default:
		_, assigned := workspaceTeamMembership(ctx, r.Team)
		return assigned
	}
}

func (r blueprintTeamRelease) canManage(ctx context.Context, member workspaceMembership) bool {
	switch r.kind() {
	case blueprintAccountAudience:
		return member.Role == "admin"
	case blueprintMemberAudience:
		return r.Publisher == member.owner()
	default:
		rights, assigned := workspaceTeamMembership(ctx, r.Team)
		return assigned && rights.Publish
	}
}

func (s *graphjinService) blueprintTeamCommand(ctx context.Context, ns string, cmd blueprintCommand) (blueprintTeamResponse, error) {
	var out blueprintTeamResponse
	st, membership, ok := s.blueprintTeamStore(ctx)
	if !ok || cmd.TeamShare == nil {
		return out, errBlueprintTeam
	}
	if cmd.Action == "review_team_share" || cmd.Action == "share_team" {
		input := *cmd.TeamShare
		if input.Recipient != "" {
			if input.Team != "" || input.AccountWide {
				return out, errBlueprintTeam
			}
			recipient, err := s.shareRecipientMembership(ctx, input.Recipient, membership.owner())
			if err != nil {
				return out, errBlueprintTeam
			}
			input.Recipient = recipient
		} else if input.AccountWide == (input.Team != "") {
			return out, errBlueprintTeam
		}
		cmd.TeamShare = &input
	}

	// Resolve teams before taking a connection and verify the request's
	// policy revision again while holding the account lock on writes.
	_ = workspaceTeams(ctx)
	run := func(ctx context.Context, st *sqlAuthStore) error {
		var err error
		out, err = s.applyBlueprintTeamCommand(ctx, ns, cmd, st, membership)
		return err
	}
	if cmd.Action == "review_team_share" || cmd.Action == "review_team_copy" || cmd.Action == "review_correction" || cmd.Action == "review_team_rollback" {
		err := run(ctx, st)
		return out, err
	}

	err := s.withBlueprintTeamWrite(ctx, st, membership, run)
	return out, err
}

func (s *graphjinService) withBlueprintTeamWrite(ctx context.Context, st *sqlAuthStore, member workspaceMembership, run func(context.Context, *sqlAuthStore) error) error {
	_, err := storeWithBusyRetry(ctx, st.dbType, func() (struct{}, error) {
		err := storeTransactionWithOptions(ctx, st.db, st.dbType, nil, func(c context.Context, tx *sql.Tx) error {
			c = withAccessTx(withStoreTx(c, tx), st.db, tx)
			if err := s.workspaceDirectory.lockMembershipChange(c, tx, member.ID, 0); err != nil {
				return err
			}
			if !core.SourceAccessStillCurrent(c) {
				return errBlueprintTeam
			}
			local := *st
			local.tx = tx
			return run(c, &local)
		})
		return struct{}{}, err
	})
	return err
}

func (s *graphjinService) applyBlueprintTeamCommand(ctx context.Context, ns string, cmd blueprintCommand, st *sqlAuthStore, member workspaceMembership) (blueprintTeamResponse, error) {
	var out blueprintTeamResponse
	input := *cmd.TeamShare
	key := blueprintTeamKey(ctx, ns)
	lib, err := readBlueprintTeamLibrary(ctx, st, key)
	if err != nil {
		return out, err
	}
	switch cmd.Action {
	case "review_team_share", "share_team":
		release := blueprintTeamRelease{blueprintAudience: input.blueprintAudience, Publisher: member.owner()}
		if !release.canManage(ctx, member) || !s.canManageBlueprint(ctx) {
			return out, errBlueprintTeam
		}
		if release.Recipient != "" {
			if _, err := s.workspaceDirectory.grant(ctx, release.Recipient, member.account()); err != nil {
				return out, errBlueprintTeam
			}
			out.AudienceName = "member " + release.Recipient
		} else if release.AccountWide {
			out.AudienceName = member.Name
		} else {
			out.AudienceName = workspaceTeamNames(ctx)[release.Team]
		}
		id := documentHash(key, release.blueprintAudience.key(), member.owner(), cmd.Name)
		var sourceRevision any
		var digest string
		if cmd.Workflow != nil {
			if cmd.Standing || !cmd.Workflow.valid() || cmd.Workflow.Name != cmd.Name || !s.protocolsAllowed(ctx) ||
				cmd.Workflow.Outcome != "report" && (ns != "" || !s.blueprintWriteAllowed(ctx)) {
				return out, errBlueprintTeam
			}
			release.Workflow, digest, sourceRevision = cmd.Workflow, cmd.Workflow.digest(), workflowBlueprintVersion
			id = documentHash(id, workflowBlueprintVersion)
		} else if cmd.Standing {
			i := slices.IndexFunc(standingWorkflows, func(w standingWorkflow) bool { return w.Name == cmd.Name })
			if i < 0 {
				return out, errBlueprintTeam
			}
			w := standingWorkflows[i]
			m, _, err := s.loadStanding(ctx, w)
			definition := w.define(m.Mapping)
			if err != nil || ns != "" || !s.standingAllowed(ctx) || !m.Active || m.Pin == "" || !definition.valid() ||
				cmd.Name != definition.Name || cmd.Expected != definition.Digest {
				return out, errBlueprintTeam
			}
			release.Standing, digest, sourceRevision = &definition, definition.Digest, m.Pin
			id = documentHash(id, definition.Workflow)
		} else {
			private, err := s.blueprintLibrary(ctx, ns)
			if err != nil {
				return out, err
			}
			draft, ok := private.find(cmd.Name)
			if !ok || draft.Retired || draft.Imported || draft.Parent != "" || draft.File.Digest != cmd.Expected {
				return out, errBlueprintTeam
			}
			file, err := inspectBlueprintFile([]byte(draft.File.text()))
			if err != nil {
				return out, err
			}
			release.File, digest, sourceRevision = file, file.Digest, private.version
		}
		out.Review = s.blueprintProof(ctx, ns, "team-share", id, digest, sourceRevision, lib.version)
		pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool { return r.ID == id })
		if cmd.Action == "review_team_share" {
			if pos >= 0 {
				out.Changes = compareBlueprintTeamDefinitions(lib.Releases[pos], release)
			}
			if release.Workflow != nil {
				out.Workflow = release.Workflow.view()
			} else if release.Standing != nil {
				out.Standing = release.Standing
			} else {
				out.File = &release.File
			}
			return out, nil
		}
		if out.Review != cmd.Review {
			return out, errBlueprintTeam
		}
		if pos >= 0 && lib.Releases[pos].Digest == digest && !lib.Releases[pos].Withdrawn {
			return blueprintTeamResponse{Saved: true}, nil
		}
		if pos >= 0 {
			lib.Releases[pos] = nextBlueprintTeamRelease(lib.Releases[pos], release, digest, "publish")
		} else {
			release.blueprintTeamOrigin = blueprintTeamOrigin{id, digest, taskRandomHex()}
			release.Published = time.Now().UTC()
			lib.Releases = append(lib.Releases, release)
		}
		return blueprintTeamResponse{Saved: true}, writeBlueprintTeamLibrary(ctx, st, key, lib)
	case "review_team_copy", "adopt_team", "withdraw_team":
		pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool { return r.ID == input.ID && r.Version == input.Version })
		if pos < 0 {
			return out, errBlueprintTeam
		}
		release := lib.Releases[pos]
		if cmd.Action == "withdraw_team" {
			if !release.canManage(ctx, member) || !s.canManageBlueprint(ctx) {
				return out, errBlueprintTeam
			}
			release.Withdrawn, release.Corrections = true, nil
			lib.Releases[pos] = release
			return blueprintTeamResponse{Saved: true}, writeBlueprintTeamLibrary(ctx, st, key, lib)
		}
		if release.Standing != nil || release.Workflow != nil || !release.canAdopt(ctx, member) || !s.canSaveBlueprint(ctx) {
			return out, errBlueprintTeam
		}
		file, err := inspectBlueprintFile([]byte(release.File.text()))
		if err != nil || file.Digest != release.Digest {
			return out, errBlueprintTeam
		}
		if input.Name != "" && input.Name != file.Blueprint.Name {
			file, err = makeBlueprintFile(file.Template, input.Name, file.Maximum)
			if err != nil {
				return out, err
			}
		}
		out.Review = s.blueprintProof(ctx, ns, "team-copy", release.blueprintTeamOrigin, release.blueprintAudience.key(), file.Digest)
		if cmd.Action == "review_team_copy" {
			out.File = &file
			return out, nil
		}
		if cmd.Review != out.Review {
			return out, errBlueprintTeam
		}
		draft := blueprintDraft{File: file, Imported: true, TeamOrigin: &release.blueprintTeamOrigin, Base: &release.File.Maximum}
		if _, err := s.saveBlueprintDraft(ctx, ns, draft); err != nil {
			return out, err
		}
		if err := recordBlueprintAdoption(ctx, st, ns, draft.TeamOrigin); err != nil {
			return out, err
		}
		return blueprintTeamResponse{Saved: true, Name: file.Blueprint.Name}, nil
	case "suggest_correction", "review_correction", "publish_correction", "dismiss_correction":
		return s.blueprintTeamCorrection(ctx, ns, cmd, st, member, key, lib)
	case "review_team_rollback", "rollback_team":
		return s.rollbackBlueprintTeam(ctx, ns, cmd, st, member, key, lib)
	default:
		return out, errBlueprintTeam
	}
}
