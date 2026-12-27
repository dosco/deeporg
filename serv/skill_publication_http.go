package serv

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

const routeAgentSkills = "/api/v1/agent/skills"

func (s1 *HttpService) skillPublicationsHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		if !s.skillsEnabled() || !auth.IsAuth(ctx) || !consoleSameOrigin(r) || isAgentCaller(ctx) ||
			!s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
			workspaceError(w, http.StatusNotFound, "Skills are unavailable.")
			return
		}
		member, scoped := ctx.Value(workspaceContextKey{}).(workspaceMembership)
		switch r.Method {
		case http.MethodGet:
			if !scoped || s.workspaceDirectory == nil {
				writeJSONStatus(w, http.StatusOK, skillManagementView{})
				return
			}
			view, err := s.skillManagement(ctx, member, s.installationAdmin(ctx))
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, http.StatusServiceUnavailable, "Could not load skill publishing.")
				return
			}
			writeJSONStatus(w, http.StatusOK, view)
		case http.MethodPost:
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			var change skillPublicationChange
			if media != "application/json" || dec.Decode(&change) != nil || dec.Decode(&struct{}{}) != io.EOF {
				workspaceError(w, http.StatusBadRequest, "Invalid skill request.")
				return
			}
			if change.Action == "import" {
				skill, err := parseSkillMarkdown(change.Markdown)
				if err != nil {
					workspaceError(w, http.StatusUnprocessableEntity, err.Error())
					return
				}
				writeJSONStatus(w, http.StatusOK, skill)
				return
			}
			if !scoped || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate) {
				workspaceError(w, http.StatusForbidden, "Skill publishing is unavailable.")
				return
			}
			err := s.changeSkillPublication(ctx, member, s.installationAdmin(ctx), change)
			var policy artifactPolicyError
			switch {
			case err == nil:
				w.WriteHeader(http.StatusNoContent)
			case errors.Is(err, errSkillNotFound):
				workspaceError(w, http.StatusNotFound, "Skill is unavailable.")
			case errors.Is(err, errSkillChanged):
				workspaceError(w, http.StatusConflict, err.Error())
			case errors.Is(err, errSkillAudience):
				workspaceError(w, http.StatusUnprocessableEntity, err.Error())
			case errors.Is(err, errSkillPublisher), errors.As(err, &policy):
				workspaceError(w, http.StatusForbidden, err.Error())
			default:
				workspaceError(w, http.StatusInternalServerError, "Could not update skill publishing.")
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}), ah)
}

type skillDraft struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
	Content     string `json:"content" yaml:"-"`
}

func parseSkillMarkdown(markdown string) (skillDraft, error) {
	var draft skillDraft
	markdown = strings.ReplaceAll(strings.TrimPrefix(markdown, "\ufeff"), "\r\n", "\n")
	start, body, _ := strings.Cut(markdown, "\n")
	if strings.TrimSpace(start) == "---" {
		lines := strings.Split(body, "\n")
		for i, line := range lines {
			if strings.TrimRight(line, " \t") != "---" {
				continue
			}
			if err := yaml.Unmarshal([]byte(strings.Join(lines[:i], "\n")), &draft); err != nil {
				return skillDraft{}, errors.New("The skill file has invalid YAML front matter.")
			}
			draft.Name = strings.Join(strings.Fields(draft.Name), " ")
			draft.Description = strings.Join(strings.Fields(draft.Description), " ")
			draft.Content = strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
			if err := validateSkillText(draft.Name, draft.Description, draft.Content); err != nil {
				return skillDraft{}, err
			}
			return draft, nil
		}
		return skillDraft{}, errors.New("Close the skill's YAML front matter with a line containing ---.")
	}
	draft.Content = strings.TrimSpace(markdown)
	if draft.Content == "" || len(draft.Content) > maxSkillContentBytes {
		return skillDraft{}, errors.New("Skill instructions must contain 1 to 8,192 bytes.")
	}
	return draft, nil
}
