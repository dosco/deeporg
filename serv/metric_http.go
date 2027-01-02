package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/dosco/graphjin/auth/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// The console manages the signed-in person's definitions, independently
// of feedback reports (which are readable by an operator).
type metricCommand struct {
	Op         string                     `json:"op,omitempty"`
	Value      json.RawMessage            `json:"value,omitempty"`
	Want       map[string]json.RawMessage `json:"want,omitempty"`
	Version    string                     `json:"version,omitempty"`
	Team       string                     `json:"team,omitempty"`
	Action     string                     `json:"action"`
	MessageID  string                     `json:"message_id,omitempty"`
	Correction string                     `json:"correction,omitempty"`
	ID         string                     `json:"id,omitempty"`
}

type metricView struct {
	Shared      []string `json:"shared_with,omitempty"`
	Adopted     bool     `json:"adopted,omitempty"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Calculation string   `json:"calculation"`
	Question    string   `json:"question"`
	Value       string   `json:"value,omitempty"`
	Unchanged   bool     `json:"unchanged,omitempty"`
	CanRestore  bool     `json:"can_restore,omitempty"`
}

func viewMetric(m metricRevision) metricView {
	return metricView{Shared: m.Shared, Adopted: m.Adopted, ID: m.ID, Name: m.Rule.Name, Calculation: m.Rule.description(), Question: m.Check.Question}
}

// A correction is for the answer the person saw. Recover its question
// from the same run, and the revision from the server's stored evidence.
// This avoids copying the full thread into the personal learning path.
func (s *graphjinService) metricSource(ctx context.Context, messageID string) (question, revision string, err error) {
	owner, _ := artifactUserID(ctx)
	answer, err := s.feedbackAnswer(ctx, owner, messageID)
	if err != nil {
		return "", "", err
	}
	threadID, runID := stringMapValue(answer, "thread_id"), stringMapValue(answer, "run_id")
	thread, err := s.threadStoreRow(ctx, threadID)
	if err != nil || runID == "" || !privateMetricThread(ctx, thread) {
		return "", "", errFeedbackMessageNotFound
	}
	turns, err := s.internalStoreRows(ctx, s.storeQuery("messages", "content").
		Where(visibleLabelRows(ctx), gql.Eq("thread_id", threadID), gql.Eq("run_id", runID), gql.Eq("role", "user")).
		Limit(1))
	if err != nil || len(turns) == 0 {
		return "", "", errFeedbackMessageNotFound
	}
	evidence := storedMetricEvidence(answer)
	metric := mapFromAny(evidence["personal_metric"])
	question = metricCorrectionQuestion(stringMapValue(turns[0], "content"), evidence)
	revision = stringMapValue(metric, "revision")
	// A reply confirming "For MRR, use only active subscriptions" also
	// has a correction button. Its prompt is an instruction, not a question.
	if revision != "" && metricSubject(question) == "" {
		question = stringMapValue(metric, "name")
	}
	return question, revision, nil
}

func (s *graphjinService) metricCommand(ctx context.Context, ns string, cmd metricCommand) (any, error) {
	if cmd.Action != "explain" && (cmd.Op != "" || len(cmd.Value) > 0 || cmd.Want != nil) {
		return nil, errMetricSyntax
	}
	switch cmd.Action {
	case "explain":
		return s.explainMetric(ctx, ns, cmd)
	case "check_organization":
		defaults, err := s.organizationDefaults(ctx, ns, "")
		if err != nil {
			return nil, err
		}
		for _, m := range defaults {
			if m.ID == cmd.ID && s.visibleMetricRule(ctx, m.Rule) {
				verdict, _ := s.checkOrganizationMetric(ctx, ns, m)
				return map[string]string{"verdict": verdict}, nil
			}
		}
		return nil, errPublicationChanged
	case "endorse", "publish", "cancel_endorsement", "unpublish", "rollback", "preview_review", "check_default":
		return s.metricPublicationCommand(ctx, ns, cmd)
	case "share", "withdraw":
		return s.changeMetricSharing(ctx, ns, cmd)
	case "adopt", "dismiss", "preview":
		return s.decideMetricSuggestion(ctx, ns, cmd)
	case "learn":
		if cmd.Correction == "" || len(cmd.Correction) > maxFeedbackCorrectionBytes {
			return nil, errMetricSyntax
		}
		question := ""
		if cmd.MessageID != "" {
			var revision string
			var err error
			question, revision, err = s.metricSource(ctx, cmd.MessageID)
			if err != nil {
				return nil, err
			}
			if cmd.ID != "" && cmd.ID != revision {
				return nil, errMetricConflict
			}
			cmd.ID = revision
		}
		m, value, err := s.saveMetric(ctx, ns, question, cmd.Correction, cmd.ID, cmd.MessageID == "" && cmd.ID == "")
		if err != nil {
			return nil, err
		}
		row := viewMetric(m)
		row.Unchanged = value.Unchanged
		row.Value = m.Rule.display(value.Value, value.Currency)
		return row, nil
	case "undo":
		return map[string]bool{"undone": true}, s.undoMetric(ctx, ns, cmd.ID)
	case "check":
		b, err := s.metricBook(ctx, ns)
		if err != nil {
			return nil, err
		}
		for _, m := range b.Active {
			if m.ID == cmd.ID {
				return map[string]string{"verdict": s.checkPersonalMetric(ctx, ns, m)}, nil
			}
		}
		return nil, errMetricConflict
	default:
		return nil, errors.New("Unrecognized metric action")
	}
}

func (s1 *HttpService) AgentMetrics(ah auth.HandlerFunc, ns *string) http.Handler {
	return apiV1Handler(s1, ns, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		fail := func(status int, msg string) { writeJSONStatus(w, status, map[string]any{"error": msg}) }
		if _, ok := artifactUserID(ctx); !ok {
			fail(http.StatusUnauthorized, "Sign in to use personal metrics")
			return
		}
		if !s.metricsEnabled(ctx) {
			fail(http.StatusForbidden, errMetricDisabled.Error())
			return
		}
		namespace := ""
		if ns != nil {
			namespace = *ns
		}
		switch r.Method {
		case http.MethodGet:
			b, err := s.metricBook(ctx, namespace)
			if err != nil {
				fail(500, "Could not read personal metrics")
				return
			}
			out := make([]metricView, 0, len(b.Active))
			if len(b.Active) > 0 {
				snap := s.metricCatalog(ctx)
				role := s.gj().RequestRole(ctx)
				for _, m := range b.Active {
					row := viewMetric(m)
					// A visible table can have restricted measures or predicates.
					// Compile the exact read as this caller, without fetching data.
					d, err := s.bindMetricIn(ctx, m.Rule, snap)
					if err != nil || !s.canReadMetricColumns(d, role) {
						row = metricView{ID: m.ID, Name: "Unavailable definition", Shared: m.Shared}
					}
					_, row.CanRestore = b.Previous[m.ID]
					out = append(out, row)
				}
			}
			suggestions, err := s.metricSuggestions(ctx, namespace, metricBook{}, "")
			if err != nil {
				fail(500, "Could not read team suggestions")
				return
			}
			teams := s.metricTeams(ctx)
			publishers := s.metricPublishingTeams(ctx)
			defaults, reviews, err := s.metricPublicationViews(ctx, namespace, teams, publishers, suggestions)
			if err != nil {
				fail(500, "Could not read team defaults")
				return
			}
			org, err := s.organizationDefaults(ctx, namespace, "")
			if err != nil {
				fail(500, "Could not read organization defaults")
				return
			}
			shared := make([]metricView, 0, len(org))
			for _, m := range org {
				if s.visibleMetricRule(ctx, m.Rule) {
					shared = append(shared, viewMetric(m))
				}
			}
			suggestions = slices.DeleteFunc(suggestions, func(item metricSuggestion) bool {
				return slices.Contains(b.Dismissed, item.ID) || conflictsWithPersonalMetric(b.Active, item.rule)
			})
			writeJSONStatus(w, 200, map[string]any{
				"metrics": out, "writable": s.canChangeMetric(ctx, systemActionInsert),
				"organization_defaults": shared, "team_defaults": defaults, "publishing_teams": publishers, "reviews": reviews,
				"teams": teams, "suggestions": suggestions, "threshold": s.metricThreshold(),
				"can_share": len(teams) > 0 && s.canChangeMetric(ctx, systemActionUpdate),
			})
		case http.MethodPost:
			if !strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]), "application/json") {
				fail(415, "Expected JSON")
				return
			}
			if r.URL.Query().Get("view") == "plan" {
				if namespace != "" {
					fail(404, "This plan is unavailable.")
					return
				}
				s.servePlanInspection(ctx, w, r)
				return
			}
			var cmd metricCommand
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
			dec.DisallowUnknownFields()
			if dec.Decode(&cmd) != nil || dec.Decode(&struct{}{}) != io.EOF {
				fail(400, "Invalid personal metric request")
				return
			}
			value, err := s.metricCommand(ctx, namespace, cmd)
			if err != nil {
				switch {
				case errors.Is(err, errMetricDisabled):
					fail(403, err.Error())
				case errors.Is(err, errPublicationChanged), errors.Is(err, errMetricConflict), errors.Is(err, errMetricExists), errors.Is(err, errSuggestionChanged):
					fail(409, err.Error())
				case errors.Is(err, errFeedbackMessageNotFound):
					fail(404, err.Error())
				case errors.Unwrap(err) != nil:
					fail(500, "Could not update personal metrics")
				default:
					fail(400, err.Error())
				}
				return
			}
			writeJSONStatus(w, 200, value)
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(405, "Use GET or POST")
		}
	}), ah)
}
