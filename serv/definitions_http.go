package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const routeDefinitions = "/api/v1/agent/definitions"

type definitionCommand struct {
	Citation         string                      `json:"citation,omitempty"`
	DocumentRevision int64                       `json:"document_revision,omitempty"`
	DocumentID       string                      `json:"document_id,omitempty"`
	Question         *knowledgeReference         `json:"question,omitempty"`
	RestoreRevision  int64                       `json:"restore_revision,omitempty"`
	Action           string                      `json:"action" jsonschema:"enum=restore,enum=suggest,enum=propose,enum=review,enum=publish,enum=reject,enum=withdraw,enum=retire,enum=check"`
	Revision         int64                       `json:"revision"`
	AccessRevision   string                      `json:"access_revision"`
	Team             string                      `json:"team,omitempty"`
	Entry            *gjagent.BusinessDefinition `json:"entry,omitempty"`
	Version          string                      `json:"version,omitempty"`
}
type definitionItem struct {
	Provenance definitionProvenance       `json:"provenance"`
	Entry      gjagent.BusinessDefinition `json:"entry"`
	Team       string                     `json:"team"`
	Version    string                     `json:"version"`
	State      string                     `json:"state"`
	Actions    []string                   `json:"actions"`
}
type definitionView struct {
	History        []definitionItem      `json:"history,omitempty"`
	Before         int64                 `json:"before,omitempty"`
	Suggestion     *definitionSuggestion `json:"suggestion,omitempty"`
	CanSuggest     bool                  `json:"can_suggest,omitempty"`
	Quality        *qualityReport        `json:"quality,omitempty"`
	Label          string                `json:"label,omitempty"`
	AccessRevision string                `json:"access_revision,omitempty"`
	Revision       int64                 `json:"revision"`
	Teams          map[string]string     `json:"teams"`
	Items          []definitionItem      `json:"items"`
	Preview        string                `json:"preview,omitempty"`
}

func (r definitionRecord) actions(ctx context.Context) []string {
	actor, _ := artifactUserID(ctx)
	rights, member := workspaceTeamMembership(ctx, r.Team)
	actions := []string{}
	if r.Publisher != "" {
		if member && rights.Publish {
			actions = append(actions, "retire")
		}
	} else if actor == r.Author {
		actions = append(actions, "withdraw")
	} else if member {
		if rights.Review && r.Reviewer == "" {
			actions = append(actions, "review")
		}
		if rights.Publish && r.Reviewer != "" {
			actions = append(actions, "publish")
		}
		if rights.Review || rights.Publish {
			actions = append(actions, "reject")
		}
	}
	if r.Rule != nil && (r.Publisher != "" || len(actions) > 0) {
		actions = append(actions, "check")
	}
	return actions
}

func (s *graphjinService) definitionView(ctx context.Context, cardID string, b definitionBook, snap *core.CatalogSnapshot) definitionView {
	return s.definitionList(ctx, cardID, b, snap, false)
}
func (s *graphjinService) definitionList(ctx context.Context, cardID string, b definitionBook, snap *core.CatalogSnapshot, community bool) definitionView {
	v := definitionView{AccessRevision: workspaceScope(ctx).version, Revision: b.Revision, Teams: s.definitionTeams(ctx), Items: []definitionItem{}}
	if t, err := activeLabel(ctx); err == nil {
		v.Label = t.label.Name
	}

	canEdit := !s.conf().artifactSourceReadOnly() && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate)
	for _, entries := range []map[string]definitionRecord{b.Published, b.Pending} {
		for _, key := range sortedDefinitionNames(entries) {
			r := entries[key]
			if (r.Entry.CardID == "") != community || cardID != "" && r.Entry.CardID != cardID {
				continue
			}
			actions := r.actions(ctx)
			if !canEdit {
				if r.Publisher == "" {
					continue
				}
				actions = []string{}
				if r.Rule != nil {
					actions = append(actions, "check")
				}
			}
			if r.Publisher == "" && len(actions) == 0 {
				continue
			}
			if s.bindDefinition(ctx, snap, &r) != nil {
				continue
			}
			state := "proposed"
			if r.Publisher != "" {
				state = "published"
			} else if r.Reviewer != "" {
				state = "reviewed"
			}
			v.Items = append(v.Items, s.definitionItem(ctx, snap, b, r, state, actions))
		}
	}
	return v
}

// A reviewer cannot edit what they sign off. A publisher can release only
// that same version, and an author cannot approve or publish their own work.
func (s *graphjinService) changeDefinition(ctx context.Context, cardID string, b *definitionBook, snap *core.CatalogSnapshot, cmd definitionCommand) (string, error) {
	actor, _ := artifactUserID(ctx)
	if cmd.Revision != b.Revision || cmd.AccessRevision == "" || cmd.AccessRevision != workspaceScope(ctx).version {
		return "", errOperatingConflict
	}
	var restored int64
	if cmd.Action == "restore" {
		if err := s.restorePublication(ctx, cardID, b, snap, &cmd); err != nil {
			return "", err
		}
		restored = cmd.RestoreRevision
	} else if cmd.RestoreRevision != 0 {
		return "", errDefinitionInput
	}
	if cmd.Action == "propose" {
		if cmd.Entry == nil || cmd.Version != "" {
			return "", errDefinitionAccess
		}
		d := *cmd.Entry
		if d.Verification != nil || !validDefinitionField(cmd.Citation, 280) || metricKey(d.Name) == "" || d.Meaning == "" || d.CardID != cardID || !validDefinitionField(d.Name, 80) || !validDefinitionField(d.Meaning, 480) || !validDefinitionField(d.Grain, 160) || !validDefinitionField(d.Interpretation, 320) || !validDefinitionField(d.Unit, 50) || !validDefinitionField(d.Formula, 300) {
			return "", errDefinitionInput
		}
		if _, ok := s.definitionTeams(ctx)[cmd.Team]; !ok {
			return "", errDefinitionAccess
		}
		key := metricKey(d.Name)
		if _, ok := b.Pending[key]; ok {
			return "", errOperatingConflict
		}
		if current, ok := b.Published[key]; ok && (current.Team != cmd.Team || current.Entry.CardID != cardID) {
			return "", errDefinitionAccess
		}
		r := definitionRecord{Entry: d, Author: actor, Team: cmd.Team, Version: taskRandomHex(), SubmittedAt: s.operatingNow(), Citation: cmd.Citation, RestoredFrom: restored}
		if err := s.attachDefinitionEvidence(ctx, &r, cmd); err != nil {
			return "", err
		}
		r.SchemaPin = s.definitionSchema(ctx, snap, r.Entry)
		if err := s.bindDefinition(ctx, snap, &r); err != nil {
			return "", err
		}
		preview, err := s.checkDefinition(ctx, r)
		if err != nil {
			return "", err
		}
		b.Pending[key] = r
		return preview, nil
	}
	if cmd.Question != nil || cmd.Citation != "" || cmd.DocumentID != "" || cmd.DocumentRevision != 0 || cmd.Entry != nil || cmd.Team != "" || cmd.Version == "" {
		return "", errDefinitionInput
	}
	for _, records := range []map[string]definitionRecord{b.Pending, b.Published} {
		for key, r := range records {
			if r.Version != cmd.Version || r.Entry.CardID != cardID {
				continue
			}
			permitted := false
			for _, action := range r.actions(ctx) {
				if action == cmd.Action {
					permitted = true
				}
			}
			if !permitted || cmd.Action != "check" && !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate) {
				return "", errDefinitionAccess
			}
			if cmd.Action == "reject" || cmd.Action == "withdraw" || cmd.Action == "retire" {
				delete(records, key)
				return "", nil
			}
			if err := s.bindDefinition(ctx, snap, &r); err != nil {
				return "", err
			}
			preview, err := s.checkDefinition(ctx, r)
			if err != nil {
				return "", err
			}
			if cmd.Action == "check" {
				return preview, nil
			}
			if !s.definitionEvidenceCurrent(ctx, snap, r) || !s.definitionContributorCurrent(ctx, r, r.Author, false) {
				return "", errDefinitionAccess
			}
			switch cmd.Action {
			case "review":
				r.Reviewer = actor
				r.ReviewedAt = s.operatingNow()
				b.Pending[key] = r
			case "publish":
				if !s.definitionContributorCurrent(ctx, r, r.Reviewer, true) {
					return "", errDefinitionAccess
				}
				r.Publisher = actor
				r.PublishedAt = s.operatingNow()
				r.PublishedRevision = b.Revision + 1
				b.Published[key] = r
				delete(b.Pending, key)
			default:
				return "", errDefinitionInput
			}
			return preview, nil
		}
	}
	return "", errDefinitionAccess
}

func (s *graphjinService) definitionContributorCurrent(ctx context.Context, r definitionRecord, owner string, review bool) bool {
	if owner == "" {
		return false
	}
	who := s.ownerContext(ctx, owner, "user", workAccountID(ctx))
	rights, member := workspaceTeamMembership(who, r.Team)
	if who.Err() != nil || !member || review && !rights.Review || workspaceScope(who).label != workspaceScope(ctx).label || !core.SourceAccessStillCurrent(who) || !s.canReadCommunity(who) {
		return false
	}
	if r.Document.ID != "" {
		doc, err := s.loadDocument(who, s.reviewNamespace(ctx), r.Document)
		if err != nil || doc.Head != r.Document.Revision {
			return false
		}
	}
	if r.Entry.CardID == "" {
		return s.bindDefinition(who, nil, &r) == nil
	}
	return s.bindDefinition(who, s.metricCatalog(who), &r) == nil
}

func (h *HttpService) definitionsHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(h, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := h.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		guard := new(documentReadGuard)
		ctx = context.WithValue(ctx, documentReadGuardKey{}, guard)
		w.Header().Set("Cache-Control", "private, no-store")
		t, err := activeLabel(ctx)
		_, user := artifactUserID(ctx)
		if err != nil || !user || isAgentCaller(ctx) || !consoleSameOrigin(r) || !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, 403, "definitions unavailable")
			return
		}
		community := r.URL.Query().Get("community") == "1"
		if !s.canReadCommunity(ctx) || !community && !s.canReadDefinitions(ctx) || t.key == "" {
			if r.Method == http.MethodGet {
				writeJSONStatus(w, 200, definitionView{Items: []definitionItem{}, Teams: map[string]string{}})
				return
			}
			workspaceError(w, 403, "a current access label is required")
			return
		}
		id := strings.TrimSpace(r.URL.Query().Get("card_id"))
		var snap *core.CatalogSnapshot
		if community {
			if id != "" || r.URL.Query().Has("quality") {
				workspaceError(w, 400, "choose one knowledge scope")
				return
			}
		} else {
			snap = s.metricCatalog(ctx)
		}
		if _, ok := s.definitionCard(ctx, snap, id); !community && !ok && (id != "" || r.Method != http.MethodGet) {
			workspaceError(w, 404, "catalog item unavailable")
			return
		}
		b, err := s.definitionBook(ctx, t.key, -1)
		if err != nil {
			workspaceError(w, 503, "definitions unavailable")
			return
		}
		var preview string
		var draft *definitionSuggestion
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			var cmd definitionCommand
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			dec.DisallowUnknownFields()
			if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
				workspaceError(w, 400, "invalid definition request")
				return
			}
			if cmd.Action == "suggest" {
				if community {
					workspaceError(w, 400, "use guided setup to draft community knowledge")
					return
				}
				extendDeadlineForAgent(w, s.conf())
				draft, err = s.suggestDefinition(ctx, snap, id, b, cmd)
			} else {
				preview, err = s.changeDefinition(ctx, id, &b, snap, cmd)
			}
			if err == nil && cmd.Action != "check" && cmd.Action != "suggest" {
				if !guard.current(ctx, s, s.reviewNamespace(ctx)) || !core.SourceAccessStillCurrent(ctx) {
					err = errDefinitionAccess
				} else {
					err = s.saveDefinitionBook(ctx, t.key, b)
				}
				if err == nil {
					b.Revision++
				}
			}
			if err != nil {
				switch {
				case errors.Is(err, errDraftUnavailable):
					workspaceError(w, 503, err.Error())
				case errors.Is(err, errOperatingConflict):
					workspaceError(w, 409, "Definitions or access changed. Reload before editing.")
				case errors.Is(err, errDefinitionAccess):
					workspaceError(w, 403, err.Error())
				case errors.Is(err, errDefinitionInput), errors.Is(err, errMetricEmpty), errors.Is(err, errMetricUnavailable), errors.Is(err, errMetricSyntax), errors.Is(err, errUndefinedRatio), errors.Is(err, errDistinctLimit):
					workspaceError(w, 400, err.Error())
				default:
					workspaceError(w, 400, "Could not validate or save this definition.")
				}
				return
			}
		default:
			workspaceError(w, 405, "use GET or POST")
			return
		}
		// Resolve the same terminology overrides the member's runs see.
		if len(b.Published)+len(b.Pending) > 0 {
			layers, e := s.operatingLayers(ctx)
			if e != nil {
				workspaceError(w, 503, "Current terminology unavailable.")
				return
			}
			ctx = context.WithValue(ctx, operatingKey{}, layers.resolve(s.operatingNow()))
		}
		v := s.definitionList(ctx, id, b, snap, community)
		if r.Method == http.MethodGet && r.URL.Query().Has("history") {
			if (!community && id == "") || s.publicationHistory(ctx, snap, t.key, id, b, r.URL.Query(), &v) != nil {
				workspaceError(w, 400, "Publication history unavailable.")
				return
			}
		}
		v.Preview = preview
		v.Suggestion = draft
		v.CanSuggest = id != "" && s.canDraftDefinition(ctx)
		if r.Method == http.MethodGet && r.URL.Query().Get("quality") == "1" && id == "" {
			report, e := s.definitionQuality(ctx, snap, b, v)
			if e != nil {
				workspaceError(w, 503, "catalog check unavailable")
				return
			}
			v.Quality = &report
		}
		if !guard.current(ctx, s, s.reviewNamespace(ctx)) || !core.SourceAccessStillCurrent(ctx) {
			workspaceError(w, 403, "access changed")
			return
		}
		writeJSONStatus(w, 200, v)
	}), ah)
}

func (s *graphjinService) definitionTeams(ctx context.Context) map[string]string {
	teams := map[string]string{}
	if !s.conf().artifactSourceReadOnly() && s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionInsert) {
		for _, team := range workspaceTeams(ctx) {
			ref := workspaceTeamPrefix + team.ID
			if _, ok := team.Members[workspaceScope(ctx).membership]; ok && !team.Archived && team.hasReviewer && team.hasPublisher {
				teams[ref] = team.Name
			}
		}
	}
	return teams
}
