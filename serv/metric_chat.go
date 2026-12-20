package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v3"
)

// This is the private chat entry point only. Tasks, agent profiles, routine
// runs, MCP and worker evaluations must not inherit personal definitions.
type metricChat struct {
	s        *graphjinService
	next     graphjinAgentRunner
	threadID string
}

// Administrators can inspect other people's threads. A run there should
// never answer with the administrator's own choices or learn from that history.
func privateMetricThread(ctx context.Context, thread map[string]any) bool {
	owner, ok := artifactUserID(ctx)
	account, _ := identityVarString(ctx, "account_id")
	return ok && matchesThreadOwner(thread, owner, account) &&
		stringMapValue(thread, "channel") == "web" && stringMapValue(thread, "profile") == ""
}

func (c metricChat) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if question, correction, ok := chatMetricCorrection(req); ok {
		revision, err := c.previousRevision(ctx, question, correction)
		if err != nil {
			return metricFailure(err), nil
		}
		m, value, err := c.s.saveMetric(ctx, req.Namespace, question, correction, revision, false)
		if err != nil {
			return metricFailure(err), nil
		}
		return metricAnswer(req, m, value, !value.Unchanged), nil
	}
	if resp, ok := c.s.answerPersonalMetric(ctx, req); ok {
		return resp, nil
	}
	return c.next.Run(ctx, req)
}

func storedMetricEvidence(answer map[string]any) map[string]any {
	response := mapFromAny(parseJSONValue(jsonMapString(answer, "response_json")))
	return mapFromAny(mapFromAny(response["evidence"])["personal_metric"])
}

// The thread is locked for this run. Read the preceding answer only when
// learning, so ordinary questions don't need to load stored response bodies.
func (c metricChat) previousRevision(ctx context.Context, question, correction string) (string, error) {
	if question == "" {
		return "", nil
	}
	rows, err := c.s.internalStoreRows(ctx, "messages",
		`where: { thread_id: { eq: $thread }, role: { eq: "assistant" } }, order_by: { seq: desc }, limit: 1`,
		"response_json", map[string]any{"thread": c.threadID})
	if err != nil || len(rows) == 0 {
		return "", errMetricUnavailable
	}
	evidence := storedMetricEvidence(rows[0])
	revision := stringMapValue(evidence, "revision")
	// A separate definition can be taught at any point in a conversation.
	name, _ := metricCorrection(correction)
	previous := metricDefinition{Name: stringMapValue(evidence, "name")}
	if name != "" && !previous.matches(name) {
		return "", nil
	}
	return revision, nil
}

func chatMetricCorrection(req gjagent.Request) (string, string, bool) {
	if strings.Contains(req.Instruction, "?") || len(req.Instruction) > maxFeedbackCorrectionBytes || metricOnce.MatchString(req.Instruction) {
		return "", "", false
	}
	text := metricWords(req.Instruction)
	name, calc := metricCorrection(text)
	last := ""
	if n := len(req.History); n >= 2 && req.History[n-1].Role == "assistant" && req.History[n-2].Role == "user" {
		last = req.History[n-2].Content
	}
	if name != "" {
		// Ordinary questions such as "For Europe, show sales" stay with
		// the lead. A partial calculation must never overwrite a rule.
		lower := strings.ToLower(text)
		if strings.HasPrefix(lower, "for ") {
			if !strings.Contains(lower, " only ") && !metricExclusion.MatchString(calc) {
				return "", "", false
			}
			// "For Europe, count only active subscriptions" is a region
			// filter. Require a matching prior question or a metric acronym.
			if metricKey(name) != metricKey(metricSubject(last)) && !(len(name) >= 2 && name == strings.ToUpper(name)) {
				return "", "", false
			}
		}
		return last, text, metricQualified.MatchString(calc) || metricFormula.MatchString(calc) || metricExclusion.MatchString(calc)
	}
	if last != "" && metricSubject(last) != "" && (metricQualified.MatchString(text) || metricExclusion.MatchString(text)) {
		lower := strings.ToLower(text)
		if strings.HasPrefix(lower, "we only ") || strings.HasPrefix(lower, "i only ") || metricExclusion.MatchString(text) {
			return last, text, true
		}
	}
	return "", "", false
}

func metricFailure(err error) gjagent.Response {
	if errors.Unwrap(err) != nil {
		err = errMetricUnavailable
	}
	status := gjagent.StatusNeedsClarification
	if errors.Is(err, errMetricUnavailable) || errors.Is(err, errMetricDisabled) || errors.Is(err, errMetricEmpty) {
		status = gjagent.StatusBlocked
	}
	return gjagent.Response{Status: status, Answer: err.Error()}
}

func (s *graphjinService) answerPersonalMetric(ctx context.Context, req gjagent.Request) (gjagent.Response, bool) {
	if metricSubject(req.Instruction) == "" {
		return gjagent.Response{}, false
	}
	b, err := s.metricBook(ctx, req.Namespace)
	if err != nil {
		return metricFailure(errMetricUnavailable), true
	}
	// Only the caller's book is a trusted source today. Never derive a
	// team, endorsement or one-time scope from the request's free text.
	choices := metricChoices{personal: b.Active}
	selection, err := choices.selectMetric(req.Instruction, "", func(d metricDefinition) bool {
		_, err := s.bindMetric(ctx, d)
		return err == nil
	})
	if err != nil {
		return metricFailure(err), true
	}
	m := selection.revision
	if m.ID == "" {
		return gjagent.Response{}, false
	}
	d := m.Rule
	query, vars := d.query()
	value, err := s.readMetric(ctx, req.Namespace, query, vars, d.Table, d.Operation+"_"+d.Column)
	if err != nil {
		return metricFailure(err), true
	}
	return metricAnswer(req, m, value, false), true
}

func metricDisplay(value, unit string) string {
	if unit != "cents" {
		return value
	}
	// Keep integral cents exact, even outside the float64 precision range.
	negative := strings.HasPrefix(value, "-")
	digits := strings.TrimPrefix(value, "-")
	if _, err := strconv.ParseUint(digits, 10, 64); err != nil {
		return value + " cents"
	}
	for len(digits) < 3 {
		digits = "0" + digits
	}
	fraction := digits[len(digits)-2:]
	whole := digits[:len(digits)-2]
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if negative {
		whole = "-" + whole
	}
	return "$" + whole + "." + fraction
}

func metricAnswer(req gjagent.Request, m metricRevision, read metricExecution, saved bool) gjagent.Response {
	amount := metricDisplay(read.Value, m.Rule.Unit)
	action := gjagent.ActionEvent{
		Index: 1, Source: "personal_metric", Tool: "execute_graphql", Status: "ok",
		Args: map[string]any{"query": read.Query},
		Summary: map[string]any{
			"has_data": true, "metric_revision": m.ID,
			"execution_id": read.ID, "parameters_hash": read.ParametersHash,
		},
	}
	if req.Observer != nil {
		req.Observer(action)
	}
	answer := fmt.Sprintf("%s is %s using your personal definition (%s).", m.Rule.Name, amount, m.Rule.description())
	if saved {
		answer += " I’ll use it in your private chats."
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer,
		Data:    map[string]any{"value": json.Number(read.Value), "unit": m.Rule.Unit},
		Actions: []gjagent.ActionEvent{action},
		Evidence: map[string]any{"personal_metric": map[string]any{
			"revision": m.ID, "name": m.Rule.Name, "saved": saved,
			"action": action.Index, "execution_id": read.ID,
		}},
	}
}

// Replay the original question in the same deterministic chat path with no
// history or write permissions. A miss is a failed selection, never a reason
// to send the question to a provider or to teach the answer to the agent.
func (s *graphjinService) checkPersonalMetric(ctx context.Context, ns string, m metricRevision) string {
	resp, ok := s.answerPersonalMetric(ctx, gjagent.Request{Namespace: ns, Instruction: m.Check.Question})
	if !ok || resp.Status == gjagent.StatusNeedsClarification {
		return "selection_changed"
	}
	if resp.Status != gjagent.StatusAnswered {
		return "blocked"
	}
	actions, ok := resp.Actions.([]gjagent.ActionEvent)
	evidence := mapFromAny(mapFromAny(resp.Evidence)["personal_metric"])
	if !ok || len(actions) != 1 || actions[0].Status != "ok" || actions[0].Summary["metric_revision"] != m.ID ||
		evidence["revision"] != m.ID || evidence["execution_id"] == nil || evidence["execution_id"] != actions[0].Summary["execution_id"] {
		return "selection_changed"
	}
	// Compare the entire successful query and every bound value with the
	// snapshot, including the source, typed predicates and amount unit.
	if actions[0].Args["query"] != m.Check.Query || actions[0].Summary["parameters_hash"] != hashString(string(m.Check.Variables)) || m.Check.Unit != mapFromAny(resp.Data)["unit"] {
		return "calculation_changed"
	}
	path := strings.Split(m.Check.Extract, ".")
	if len(path) != 3 || path[1] != "0" {
		return "invalid_check"
	}
	want, err := s.readMetric(ctx, ns, m.Check.Query, m.Check.Variables, path[0], path[2])
	if err != nil {
		return "blocked"
	}
	if mapFromAny(resp.Data)["value"] != json.Number(want.Value) {
		return "inconclusive"
	}
	if !strings.Contains(resp.Answer, " is "+metricDisplay(want.Value, m.Check.Unit)+" using ") {
		return "answer_changed"
	}
	return "passed"
}
