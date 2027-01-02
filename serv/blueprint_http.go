package serv

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

type blueprintCommand struct {
	ImproveSkill  bool                    `json:"improve_skill,omitempty"`
	SkillRequest  string                  `json:"skill_request,omitempty"`
	DraftSkill    bool                    `json:"draft_skill,omitempty"`
	ApprovedSkill *blueprintSkillProposal `json:"approved_skill,omitempty"`
	Destination   *reportDestination      `json:"destination,omitempty"`
	Zone          string                  `json:"zone,omitempty"`
	DraftKind     string                  `json:"draft_kind,omitempty"`
	Cron          string                  `json:"cron,omitempty"`
	Workflow      *workflowBlueprint      `json:"workflow,omitempty"`
	Instruction   string                  `json:"instruction,omitempty"`
	Standing      bool                    `json:"standing,omitempty"`
	TeamShare     *blueprintTeamAction    `json:"team_share,omitempty"`
	Change        *blueprintChange        `json:"change,omitempty"`
	Monitor       *standingMapping        `json:"monitor,omitempty"`
	Revenue       *standingMapping        `json:"revenue,omitempty"`
	Protocol      *protocolInput          `json:"protocol,omitempty"`
	Name          string                  `json:"name,omitempty"`
	File          string                  `json:"file,omitempty"`
	Expected      string                  `json:"expected,omitempty"`
	Maximum       *int                    `json:"maximum,omitempty"`
	Action        string                  `json:"action"`
	Mapping       blueprintMapping        `json:"mapping,omitempty"`
	Review        string                  `json:"review,omitempty"`
	Task          string                  `json:"task,omitempty"`
	Source        string                  `json:"source,omitempty"`
}

func (s *graphjinService) serveBlueprints(ctx context.Context, ns string, w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("view") == "exchange" {
		s.serveExchange(ctx, ns, w, r)
		return
	}
	view := r.URL.Query().Get("view")
	standing := view == "revenue" || view == "standing"
	release := revenueRelease
	if view == "standing" {
		release = r.URL.Query().Get("workflow")
	}
	workflow, knownWorkflow := standingWorkflowFor(release)
	if task := r.URL.Query().Get("task"); standing && task != "" {
		workflow, knownWorkflow = reportMonitor(task), view == "standing" && release == ""
	}
	standingError := errRevenue.Error()
	if release != revenueRelease {
		standingError = "The monitor could not verify its inputs, schedule or permissions. Review the setup and try again."
	}
	protocol := r.URL.Query().Get("view") == "protocols"
	team := r.URL.Query().Get("view") == "team"
	if standing && (!knownWorkflow || !consoleSameOrigin(r) || ns != "" || !workflow.allowed(s, ctx)) {
		workspaceError(w, 403, standingError)
		return
	}
	if !consoleSameOrigin(r) || protocol && !s.protocolsAllowed(ctx) || !protocol && !standing && !s.blueprintsAllowed(ctx) {
		if protocol {
			workspaceError(w, 403, "Team checks require account membership and access to bots, skills, tasks and reviews.")
		} else {
			workspaceError(w, 403, "Blueprints require access to bots, skills, published metrics, tasks and chat.")
		}
		return
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if view == "chat_setup" {
		s.serveBlueprintChatSetup(ctx, ns, w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("view") == "running" {
			w.Header().Set("Cache-Control", "private, no-store")
			view, err := s.runningBlueprints(ctx, ns)
			if err != nil {
				workspaceError(w, 409, errBlueprintStale.Error())
				return
			}
			writeJSONStatus(w, 200, map[string]any{"assignments": view, "can_monitor": ns == "" && s.canScheduleBlueprintReport(ctx)})
			return
		}
		if r.URL.Query().Get("view") == "team_history" {
			w.Header().Set("Cache-Control", "private, no-store")
			q := r.URL.Query()
			view, err := s.blueprintTeamHistory(ctx, ns, q.Get("id"), q.Get("version"), q.Get("after"))
			if err != nil {
				workspaceError(w, 409, errBlueprintTeam.Error())
				return
			}
			writeJSONStatus(w, 200, view)
			return
		}
		if r.URL.Query().Get("view") == "agent" {
			w.Header().Set("Cache-Control", "private, no-store")
			checks, err := s.blueprintAgentChecks(ctx, ns)
			if err != nil {
				workspaceError(w, 409, errBlueprintStale.Error())
				return
			}
			sources, err := s.blueprintCountSources(ctx, ns, "")
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, 409, errBlueprintStale.Error())
				return
			}
			writeJSONStatus(w, 200, map[string]any{"checks": checks, "sources": sources})
			return
		}
		if team {
			w.Header().Set("Cache-Control", "private, no-store")
			data, err := s.blueprintTeamView(ctx, ns)
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, 409, errBlueprintTeam.Error())
				return
			}
			writeJSONStatus(w, 200, data)
			return
		}
		if standing {
			w.Header().Set("Cache-Control", "private, no-store")
			options, err := s.standingOptions(ctx, workflow)
			if err != nil {
				workspaceError(w, 409, standingError)
				return
			}
			writeJSONStatus(w, 200, options)
			return
		}
		if protocol {
			var options map[string]any
			if work := r.URL.Query().Get("work"); work != "" {
				var err error
				options, err = s.blueprintActionOptions(ctx, work)
				if err != nil || ns != "" {
					workspaceError(w, 409, errProtocol.Error())
					return
				}
			} else {
				options = s.protocolOptions(ctx)
			}
			if !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, 409, errProtocol.Error())
				return
			}
			writeJSONStatus(w, 200, options)
			return
		}
		name := r.URL.Query().Get("name")
		if name == "" {
			lib, err := s.blueprintLibrary(ctx, ns)
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				workspaceError(w, 409, errBlueprintLibrary.Error())
				return
			}
			// Browsing a draft is separate from reviewing an outgoing file.
			drafts := make([]map[string]any, 0, len(lib.Drafts))
			for _, d := range lib.Drafts {
				drafts = append(drafts, d.catalogEntry())
			}
			canDraft := s.canDraftBlueprintPolicy(ctx, ns)
			writeJSONStatus(w, 200, map[string]any{
				"drafts": drafts, "can_draft_policy": canDraft, "can_draft_recurring": canDraft && s.canCreateBlueprintMonitor(ctx),
				"can_save": s.canSaveBlueprint(ctx), "can_manage": s.canManageBlueprint(ctx), "can_export": s.installationAdmin(ctx),
			})
			return
		}
		b, _, ok := s.localBlueprint(ctx, ns, name)
		if !ok {
			workspaceError(w, 404, "Unknown Blueprint.")
			return
		}
		options, err := s.blueprintOptions(ctx, ns, b)
		if err != nil || !s.blueprintsAllowed(ctx) {
			workspaceError(w, 409, errBlueprintStale.Error())
			return
		}
		writeJSONStatus(w, 200, options)
	case http.MethodPost:
		var cmd blueprintCommand
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxBlueprintBytes+1024))
		d.DisallowUnknownFields()
		if d.Decode(&cmd) != nil || ensureJSONEOF(d) != nil {
			workspaceError(w, 400, "Invalid Blueprint request.")
			return
		}
		if (cmd.ApprovedSkill != nil && ((cmd.Action != "save" && cmd.Action != "request_skill") || view != "")) || ((cmd.DraftSkill || cmd.ImproveSkill || cmd.SkillRequest != "") && (cmd.Action != "draft_blueprint" || cmd.DraftKind != "recurring" || view != "")) {
			workspaceError(w, 400, "Invalid skill request.")
			return
		}
		if standing {
			w.Header().Set("Cache-Control", "private, no-store")
			if cmd.Action == "event" {
				workspaceError(w, 400, standingError)
				return
			}
			if view == "standing" {
				if cmd.Revenue != nil {
					workspaceError(w, 400, "Use the monitor mapping for a standing Blueprint.")
					return
				}
			} else if cmd.Monitor != nil {
				workspaceError(w, 400, "Use the Revenue Operations mapping for this view.")
				return
			} else {
				cmd.Monitor = cmd.Revenue
			}
			result, err := s.standingCommand(ctx, workflow, cmd, time.Now().UTC(), time.Time{})
			if err != nil {
				if errors.Is(err, errReportAudience) || errors.Is(err, errBlueprintTeam) || release == revenueRelease && errors.Is(err, errRevenueChanged) {
					standingError = err.Error()
				}
				workspaceError(w, 409, standingError)
				return
			}
			writeJSONStatus(w, 200, result)
			return
		}
		if protocol {
			if cmd.Protocol == nil {
				workspaceError(w, 400, errProtocol.Error())
				return
			}
			w.Header().Set("Cache-Control", "private, no-store")
			var result protocolResult
			var err error
			if cmd.Workflow != nil || cmd.TeamShare != nil {
				result, err = s.coordinateWorkflow(ctx, ns, cmd)
			} else {
				result, err = s.coordinateBlueprint(ctx, ns, cmd.Action, cmd.Review, *cmd.Protocol)
			}
			if errors.Is(err, errBlueprintRoute) || errors.Is(err, errQueueRecovered) || errors.Is(err, errBlueprintTicketLink) || errors.Is(err, errBlueprintTeam) {
				workspaceError(w, 409, err.Error())
				return
			}
			if err != nil {
				workspaceError(w, 409, errProtocol.Error())
				return
			}
			writeJSONStatus(w, 200, result)
			return
		}
		switch cmd.Action {
		case "example":
			w.Header().Set("Cache-Control", "private, no-store")
			if cmd.Source != "" {
				lesson, err := s.blueprintLessonExample(ctx, ns, cmd.Task, cmd.Source)
				if err != nil {
					workspaceError(w, 409, errBlueprintStale.Error())
					return
				}
				writeJSONStatus(w, 200, lesson.example)
				return
			}
		case "request_skill":
			w.Header().Set("Cache-Control", "private, no-store")
			id, err := s.requestBlueprintSkill(ctx, ns, cmd)
			if err != nil {
				workspaceError(w, 409, "The bot, skill review or your access changed. Draft the skill again before sending it.")
				return
			}
			writeJSONStatus(w, 200, map[string]string{"id": id})
			return
		case "draft_blueprint":
			// A recurring draft may need selection, drafting and a separate skill trial.
			if cmd.DraftKind == "recurring" {
				var stop context.CancelFunc
				limit := 65 * time.Second
				if cmd.ImproveSkill {
					limit = 120 * time.Second
				}
				ctx, stop = context.WithTimeout(parent, limit)
				defer stop()
			}
			extendDeadlineForAgent(w, s.conf())
			s.replyBlueprintDraft(ctx, ns, w, cmd)
			return
		case "review_team_share", "share_team", "review_team_copy", "adopt_team", "withdraw_team",
			"suggest_correction", "review_correction", "publish_correction", "dismiss_correction", "review_team_rollback", "rollback_team":
			w.Header().Set("Cache-Control", "private, no-store")
			data, err := s.blueprintTeamCommand(ctx, ns, cmd)
			if err != nil || !core.SourceAccessStillCurrent(ctx) {
				message := errBlueprintTeam.Error()
				if errors.Is(err, errBlueprintName) {
					message = errBlueprintName.Error()
				}
				workspaceError(w, 409, message)
				return
			}
			writeJSONStatus(w, 200, data)
			return
		case "compare", "apply":
			result, err := s.changeBlueprint(ctx, ns, cmd)
			if err != nil {
				workspaceError(w, 409, err.Error())
				return
			}
			writeJSONStatus(w, 200, result)
			return
		case "inspect", "install", "teach", "save", "review", "export":
			transfer, err := s.blueprintTransfer(ctx, ns, cmd)
			if err != nil {
				if errors.Is(err, errBlueprintExport) {
					workspaceError(w, 403, errBlueprintExport.Error())
					return
				}
				switch err {
				case errBlueprintLibrary, errBlueprintFile, errBlueprintName, errBlueprintLesson, errBlueprintSkill:
					workspaceError(w, 409, err.Error())
				default:
					workspaceError(w, 409, errBlueprintStale.Error())
				}
				return
			}
			writeJSONStatus(w, 200, transfer)
			return
		}
		report, err := s.runBlueprint(ctx, ns, cmd)
		if errors.Is(err, errThreadBusy) {
			workspaceError(w, 409, "The bot is busy. Try again when the current reply finishes.")
			return
		}
		if err != nil {
			workspaceError(w, 409, errBlueprintStale.Error())
			return
		}
		writeJSONStatus(w, 200, report)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *graphjinService) runBlueprint(ctx context.Context, ns string, cmd blueprintCommand) (blueprintReport, error) {
	var empty blueprintReport
	var origin blueprintTeamOrigin
	switch cmd.Action {
	case "reuse", "run", "example":
		row, err := s.internalTaskStoreRow(ctx, cmd.Task)
		saved, ok := blueprintAssignment(ctx, ns, row)
		if err != nil || !ok {
			return empty, errBlueprintStale
		}
		origin = saved.Origin
		if cmd.Action == "reuse" {
			// A saved job is not authority to bind a different release.
			// Validate its original dependencies before copying any inputs.
			m := saved.Mapping
			b, _, _, ok := s.blueprintRelease(ctx, ns, m.Name, m.Release)
			if !ok || m.Name != cmd.Name || m.Release == "" {
				return empty, errBlueprintStale
			}
			current, _, e := s.resolveBlueprintMetric(ctx, ns, m, b, nil, cmd.Task, origin)
			if e != nil || current != saved {
				return empty, errBlueprintStale
			}
			if m.Release == cmd.Expected && (origin.ID == "" || origin == s.countBlueprintOrigin(ctx, ns, m)) {
				return empty, errBlueprintStale
			}
			m.Release = cmd.Expected
			report, e := s.runBlueprint(ctx, ns, blueprintCommand{Action: "preview", Mapping: m})
			if e != nil {
				return empty, e
			}
			report.Reused = &m
			return report, nil
		}
		cmd.Mapping = saved.Mapping
	case "preview", "activate":
		if cmd.Task != "" {
			return empty, errBlueprintStale
		}
		origin = s.countBlueprintOrigin(ctx, ns, cmd.Mapping)
	default:
		return empty, errBlueprintStale
	}
	pinned := ""
	if cmd.Task != "" {
		pinned = cmd.Mapping.Release
	}
	b, digest, epoch, ok := s.blueprintRelease(ctx, ns, cmd.Mapping.Name, pinned)
	if !ok || digest != cmd.Mapping.Release {
		return empty, errBlueprintStale
	}
	binding, report, err := s.previewBlueprint(ctx, ns, cmd.Mapping, cmd.Task, b, epoch, origin)
	if err != nil {
		return empty, err
	}
	if cmd.Action == "activate" && cmd.Review != report.Review {
		return empty, errBlueprintStale
	}
	// A publication or its audience may have changed while the data ran.
	if _, release, seq, ok := s.blueprintRelease(ctx, ns, cmd.Mapping.Name, pinned); !ok || release != digest || seq != epoch {
		return empty, errBlueprintStale
	}
	current, _, err := s.resolveBlueprintMetric(ctx, ns, cmd.Mapping, b, nil, cmd.Task, origin)
	if err != nil || current != binding || cmd.Task == "" && origin != s.countBlueprintOrigin(ctx, ns, cmd.Mapping) {
		return empty, errBlueprintStale
	}
	if cmd.Action == "preview" || cmd.Action == "example" {
		return report, nil
	}
	if err := s.deliverBlueprint(ctx, ns, binding, &report, cmd.Action == "activate"); err != nil {
		return empty, err
	}
	return report, nil
}
func (s *graphjinService) serveExchange(ctx context.Context, ns string, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !consoleSameOrigin(r) || !s.blueprintsAllowed(ctx) || s.blueprintStore() == nil {
		workspaceError(w, 403, errExchange.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result any
	var err error
	switch r.Method {
	case http.MethodGet:
		result, err = s.exchangeDirectory(ctx, ns)
	case http.MethodPost:
		var cmd exchangeCommand
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxBlueprintBytes+1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&cmd) != nil || ensureJSONEOF(decoder) != nil {
			workspaceError(w, 400, "Invalid Exchange request.")
			return
		}
		result, err = s.exchangeAction(ctx, ns, cmd)
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !core.SourceAccessStillCurrent(ctx) {
		err = errExchange
	}
	if err != nil {
		status := 409
		if errors.Is(err, errExchangeAdmin) || errors.Is(err, errBlueprintExport) {
			status = 403
		}
		workspaceError(w, status, err.Error())
		return
	}
	writeJSONStatus(w, 200, result)
}
