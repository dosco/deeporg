package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/dosco/graphjin/auth/v3"
)

// The console manages the signed-in person's definitions, independently
// of feedback reports (which are readable by an operator).
type metricCommand struct {
	Action     string `json:"action"`
	MessageID  string `json:"message_id,omitempty"`
	Correction string `json:"correction,omitempty"`
	ID         string `json:"id,omitempty"`
}

type metricView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Calculation string `json:"calculation"`
	Question    string `json:"question"`
	Value       string `json:"value,omitempty"`
	Unchanged   bool   `json:"unchanged,omitempty"`
	CanRestore  bool   `json:"can_restore,omitempty"`
}

func viewMetric(m metricRevision) metricView {
	return metricView{ID: m.ID, Name: m.Rule.Name, Calculation: m.Rule.description(), Question: m.Check.Question}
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
	turns, err := s.internalStoreRows(ctx, "messages",
		`where: { thread_id: { eq: $thread }, run_id: { eq: $run }, role: { eq: "user" } }, limit: 1`,
		"content", map[string]any{"thread": threadID, "run": runID})
	if err != nil || len(turns) == 0 {
		return "", "", errFeedbackMessageNotFound
	}
	metric := storedMetricEvidence(answer)
	question = stringMapValue(turns[0], "content")
	revision = stringMapValue(metric, "revision")
	// A reply confirming "For MRR, use only active subscriptions" also
	// has a correction button. Its prompt is an instruction, not a question.
	if revision != "" && metricSubject(question) == "" {
		question = stringMapValue(metric, "name")
	}
	return question, revision, nil
}

func (s *graphjinService) metricCommand(ctx context.Context, ns string, cmd metricCommand) (any, error) {
	switch cmd.Action {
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
		row.Value = metricDisplay(value.Value, m.Rule.Unit)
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
		return nil, errors.New("Choose learn, check or undo")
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
						row = metricView{ID: m.ID, Name: "Unavailable definition"}
					}
					_, row.CanRestore = b.Previous[m.ID]
					out = append(out, row)
				}
			}
			writeJSONStatus(w, 200, map[string]any{"metrics": out, "writable": s.canChangeMetric(ctx, systemActionInsert)})
		case http.MethodPost:
			if !strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]), "application/json") {
				fail(415, "Expected JSON")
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
				case errors.Is(err, errMetricConflict), errors.Is(err, errMetricExists):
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
