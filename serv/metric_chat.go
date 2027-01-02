package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"

	"github.com/dosco/graphjin/core/v4/gql"
)

// This is the private chat entry point only. Tasks, agent profiles, routine
// runs, MCP and worker evaluations must not inherit personal definitions.
type metricChat struct {
	s              *graphjinService
	next           graphjinAgentRunner
	thread         map[string]any
	priorRuns      []string
	choiceRevision string
}

// Administrators can inspect other people's threads. A run there should
// never answer with the administrator's own choices or learn from that history.
func privateMetricThread(ctx context.Context, thread map[string]any) bool {
	owner, ok := artifactUserID(ctx)
	account := workAccountID(ctx)
	return ok && matchesThreadOwner(thread, owner, account) &&
		stringMapValue(thread, "channel") == "web" && stringMapValue(thread, "profile") == ""
}

func (c metricChat) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if req.TaskID != "" || len(req.Context) != 0 || !c.s.metricsEnabled(ctx) || !privateMetricThread(ctx, c.thread) {
		if c.choiceRevision != "" {
			return metricFailure(errMetricUnavailable), nil
		}
		return c.next.Run(ctx, req)
	}
	if resp, ok := c.teamReply(ctx, req); ok {
		return resp, nil
	}
	// Another tab may have advanced the thread since the choice appeared.
	// Never teach a rule or ask the general agent to interpret a stale click.
	if c.choiceRevision != "" {
		if _, err := c.previousEvidence(ctx); err != nil {
			return metricFailure(errMetricUnavailable), nil
		}
		return metricFailure(errPublicationChanged), nil
	}
	if question, correction, ok := chatMetricCorrection(req); ok {
		question, revision, err := c.correctionTarget(ctx, question, correction)
		if err != nil {
			return metricFailure(err), nil
		}
		if name, _ := metricCorrection(correction); name == "" && metricSubject(question) == "" {
			return c.next.Run(ctx, req)
		}
		return gjagent.Checkpoint(ctx, "metric.save", []string{req.Namespace, question, correction, revision}, true, func() (gjagent.Response, error) {
			m, value, err := c.s.saveMetric(ctx, req.Namespace, question, correction, revision, false)
			if err != nil {
				return metricFailure(err), nil
			}
			return metricAnswer(req, m, value, !value.Unchanged, metricOrigin{}), nil
		})
	}
	if resp, ok := c.s.answerPersonalMetric(ctx, req); ok {
		return resp, nil
	}
	// Only an ordinary, caller-owned web conversation can use personal
	// measures for a comparison. Never carry this scope in model input.
	if req.DocumentSelection == nil && !req.PermissionHistory && !req.OutcomeMiss {
		ctx = context.WithValue(ctx, comparisonChatKey{}, true)
	}
	return c.next.Run(ctx, req)
}

func storedMetricEvidence(answer map[string]any) map[string]any {
	response := mapFromAny(parseJSONValue(jsonMapString(answer, "response_json")))
	return mapFromAny(response["evidence"])
}

// The thread is locked for this run. Only corrections and replies to a
// clarification need the preceding answer's server-side evidence. Check
// the actual last reply against the authorized history. Filtering the
// query by run ID could silently substitute an older clarification.
func (c metricChat) previousEvidence(ctx context.Context) (map[string]any, error) {
	rows, err := c.s.internalStoreRows(ctx, c.s.storeQuery("messages", "run_id response_json").
		Where(visibleLabelRows(ctx), gql.Eq("thread_id", stringMapValue(c.thread, "id")), gql.Eq("role", "assistant")).
		OrderBy(gql.Desc("seq")).
		Limit(1))
	if err != nil || len(rows) == 0 || !slices.Contains(c.priorRuns, stringMapValue(rows[0], "run_id")) {
		return nil, errMetricUnavailable
	}
	return storedMetricEvidence(rows[0]), nil
}

// A team answer can follow "Use Finance" or "MRR for Finance". Recover
// the metric name, but never use a shared revision for a personal edit.
func metricCorrectionQuestion(question string, evidence map[string]any) string {
	team := mapFromAny(evidence["team_metric"])
	if name := stringMapValue(team, "name"); name != "" {
		if parts := metricTeamQualifier.Split(metricWords(question), 2); len(parts) == 2 && strings.EqualFold(parts[1], stringMapValue(team, "team")) {
			question = parts[0]
		}
		if !(metricDefinition{Name: name}).matches(metricSubject(question)) {
			return name
		}
	}
	return question
}

func (c metricChat) correctionTarget(ctx context.Context, question, correction string) (string, string, error) {
	if question == "" {
		return "", "", nil
	}
	evidence, err := c.previousEvidence(ctx)
	if err != nil {
		return "", "", err
	}
	question = metricCorrectionQuestion(question, evidence)
	personal := mapFromAny(evidence["personal_metric"])
	// A separate definition can be taught at any point in a conversation.
	name, _ := metricCorrection(correction)
	previous := metricDefinition{Name: stringMapValue(personal, "name")}
	if name != "" && !previous.matches(name) {
		return question, "", nil
	}
	return question, stringMapValue(personal, "revision"), nil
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
	if last != "" && (metricQualified.MatchString(text) || metricExclusion.MatchString(text)) {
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

const teamChoicePrompt = "Which team’s definition of "

// Resolve a short reply only to the preceding server-stored clarification.
// A stale button must never apply a replacement revision or another team.
func (c metricChat) teamReply(ctx context.Context, req gjagent.Request) (gjagent.Response, bool) {
	n := len(req.History)
	if n == 0 || req.History[n-1].Role != "assistant" || !strings.HasPrefix(req.History[n-1].Content, teamChoicePrompt) {
		return gjagent.Response{}, false
	}
	reply := strings.TrimSpace(req.Instruction)
	if len(reply) > 4 && strings.EqualFold(reply[:4], "use ") {
		reply = reply[4:]
	}
	evidence, err := c.previousEvidence(ctx)
	if err != nil {
		// The latest visible turn may be an older clarification. A fresh
		// question can still be answered without using that clarification.
		if c.choiceRevision == "" {
			return gjagent.Response{}, false
		}
		return metricFailure(errMetricUnavailable), true
	}
	var teams []string
	revisions := map[string]string{}
	for _, option := range anySliceFrom(evidence["metric_choices"]) {
		choice := mapFromAny(option)
		team := stringMapValue(choice, "team")
		teams = append(teams, team)
		revisions[team] = stringMapValue(choice, "revision")
	}
	team, err := metricTeamName(teams, reply)
	if err != nil {
		return metricFailure(err), true
	}
	if team == "" {
		return gjagent.Response{}, false
	}
	if revisions[team] == "" || (c.choiceRevision != "" && c.choiceRevision != revisions[team]) {
		return metricFailure(errPublicationChanged), true
	}
	req.Instruction = stringMapValue(evidence, "metric_subject")
	return c.s.answerScopedMetric(ctx, req, team, revisions[team])
}

// Group claims are case sensitive. Accept a casual reply only if there is
// exactly one possible match, and honor the exact label sent by a button.
func metricTeamName(teams []string, reply string) (string, error) {
	if slices.Contains(teams, reply) {
		return reply, nil
	}
	text, match := metricWords(reply), ""
	for _, team := range teams {
		if strings.EqualFold(team, text) {
			if match != "" {
				return "", errMetricTeam
			}
			match = team
		}
	}
	return match, nil
}

var metricTeamQualifier = regexp.MustCompile(`(?i) for `)

func (s *graphjinService) answerPersonalMetric(ctx context.Context, req gjagent.Request) (gjagent.Response, bool) {
	// An explicit team qualifies one question. Authorization always comes
	// from the signed identity, never from the words in the question.
	parts := metricTeamQualifier.Split(metricWords(req.Instruction), 2)
	if len(parts) == 2 && metricSubject(parts[0]) != "" {
		team, err := metricTeamName(s.metricTeams(ctx), parts[1])
		if err != nil {
			return metricFailure(err), true
		}
		if team != "" {
			req.Instruction = parts[0]
			return s.answerScopedMetric(ctx, req, team, "")
		}
	}
	return s.answerScopedMetric(ctx, req, "", "")
}

func (s *graphjinService) answerScopedMetric(ctx context.Context, req gjagent.Request, team, expectedID string) (gjagent.Response, bool) {
	subject := metricSubject(req.Instruction)
	if subject == "" {
		return gjagent.Response{}, false
	}
	teams := s.metricTeams(ctx)
	if team != "" && !slices.Contains(teams, team) {
		return metricFailure(errMetricUnavailable), true
	}
	b, err := s.metricBook(ctx, req.Namespace)
	if err != nil {
		return metricFailure(errMetricUnavailable), true
	}
	var choices metricChoices
	readable := func(d metricDefinition) bool { _, err := s.bindMetric(ctx, d); return err == nil }
	// A user's private selection wins even when the team store is offline.
	if team == "" {
		personal, err := (metricChoices{personal: b.Active}).selectMetric(req.Instruction, "", readable)
		if err != nil {
			return metricFailure(err), true
		}
		if personal.revision.ID != "" {
			return s.executeSelectedMetric(ctx, req, personal.revision, metricOrigin{}), true
		}
	}
	states, err := s.metricPublications(ctx, req.Namespace, teams, subject)
	if err != nil {
		return metricFailure(errMetricUnavailable), true
	}
	for _, id := range teams {
		t := metricTeam{id: id}
		for _, p := range states {
			if p.team == id && p.Current != nil {
				t.defaults = append(t.defaults, p.Current.Revision)
			}
		}
		choices.teams = append(choices.teams, t)
	}
	selection, err := choices.selectMetric(req.Instruction, team, func(d metricDefinition) bool { return s.visibleMetricRule(ctx, d) })
	if errors.Is(err, errMetricTeam) {
		var options []map[string]string
		for _, t := range choices.teams {
			if m, matchErr := matchMetric(t.defaults, subject); matchErr == nil && m.ID != "" {
				options = append(options, map[string]string{"team": t.id, "revision": m.ID})
			}
		}
		return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: teamChoicePrompt + subject + " should I use? Choose a team for this answer.",
			Evidence: map[string]any{"metric_subject": subject, "metric_choices": options}}, true
	}
	if err != nil {
		return metricFailure(err), true
	}
	origin := metricOrigin{team: selection.source}
	// A published organization metric makes a request for a missing
	// team definition unambiguous. Never substitute the organization
	// calculation or let the general agent guess the requested formula.
	if selection.revision.ID == "" && expectedID == "" {
		org, err := s.organizationDefaults(ctx, req.Namespace, subject)
		if err != nil {
			return metricFailure(errMetricUnavailable), true
		}
		if len(org) > 0 {
			if team != "" {
				return missingTeamMetric(subject), true
			}
			selection, err = (metricChoices{organization: org}).selectMetric(req.Instruction, "", func(d metricDefinition) bool { return s.visibleMetricRule(ctx, d) })
			if err != nil {
				return metricFailure(err), true
			}
			origin = metricOrigin{organization: true}
		}
	}
	m := selection.revision
	if expectedID != "" && expectedID != m.ID {
		return metricFailure(errPublicationChanged), true
	}
	if m.ID == "" {
		if team != "" {
			// A team name alone doesn't make "show orders for Finance"
			// a request for a saved metric. Let the lead handle it.
			if personal, matchErr := matchMetric(b.Active, subject); len(states) == 0 && personal.ID == "" && matchErr == nil {
				return gjagent.Response{}, false
			}
			return missingTeamMetric(subject), true
		}
		if !s.canChangeMetric(ctx, systemActionInsert) {
			return gjagent.Response{}, false
		}
		items, err := s.metricSuggestions(ctx, req.Namespace, b, subject)
		if err != nil || len(items) == 0 {
			return gjagent.Response{}, false
		}
		// Persist only opaque references. The console rechecks membership and
		// data permissions before rendering formulas, including after reload.
		ids := make([]string, 0, len(items))
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		answer := "Your teammates suggested a calculation for " + subject + ". Preview the value to see if it fits your question."
		if len(items) > 1 {
			answer = "Which calculation should I use for " + subject + "? You can preview each one before choosing."
		}
		return gjagent.Response{Status: gjagent.StatusNeedsClarification,
			Answer:   answer,
			Evidence: map[string]any{"metric_suggestions": ids},
		}, true
	}
	return s.executeSelectedMetric(ctx, req, m, origin), true
}

func missingTeamMetric(subject string) gjagent.Response {
	return gjagent.Response{Status: gjagent.StatusNeedsClarification, Answer: "I couldn't find a published team definition for " + subject + "."}
}

// A verified team can itself be named "organization".
type metricOrigin struct {
	catalog      bool
	team         string
	organization bool
}

func (s *graphjinService) executeSelectedMetric(ctx context.Context, req gjagent.Request, m metricRevision, origin metricOrigin) gjagent.Response {
	d := m.Rule
	query, vars, err := d.query()
	if err != nil {
		return metricFailure(errMetricUnavailable)
	}
	value, err := s.readMetric(ctx, req.Namespace, query, vars, d.Table, d.Operation+"_"+d.Column)
	if err != nil {
		return metricFailure(err)
	}
	return metricAnswer(req, m, value, false, origin)
}

func metricAnswer(req gjagent.Request, m metricRevision, read metricExecution, saved bool, origin metricOrigin) gjagent.Response {
	team := origin.team
	amount := m.Rule.display(read.Value, read.Currency)
	code := read.Currency
	if code == "" {
		code = m.Rule.Measure.Currency
	}
	source, label := "personal_metric", "your personal definition"
	if origin.catalog {
		source, label = "catalog_metric", "the published catalog definition"
	} else if origin.organization {
		source, label = "organization_metric", "the organization default"
	} else if team != "" {
		source, label = "team_metric", "the "+team+" team default"
	}
	action := gjagent.ActionEvent{
		Index: 1, Source: source, Tool: "execute_graphql", Status: "ok",
		Args: map[string]any{"query": read.Query},
		Summary: map[string]any{
			"has_data": true, "metric_revision": m.ID,
			"execution_id": read.ID, "parameters_hash": read.ParametersHash,
		},
	}
	if req.Observer != nil {
		req.Observer(action)
	}
	answer := fmt.Sprintf("%s is %s using %s (%s).", m.Rule.Name, amount, label, m.Rule.description())
	if saved {
		answer += " I’ll use it in your private chats."
	}
	details := map[string]any{"revision": m.ID, "name": m.Rule.Name, "action": action.Index, "execution_id": read.ID}
	if team != "" {
		details["team"] = team
	} else if !origin.organization && !origin.catalog {
		details["saved"] = saved
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer,
		Data:     map[string]any{"value": json.Number(read.Value), "unit": m.Rule.Unit, "currency": code, "display": amount},
		Actions:  []gjagent.ActionEvent{action},
		Evidence: map[string]any{source: details},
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
	return s.checkMetricReplay(ctx, ns, m, resp, "personal_metric")
}

func (s *graphjinService) checkMetricReplay(ctx context.Context, ns string, m metricRevision, resp gjagent.Response, source string) string {
	if resp.Status != gjagent.StatusAnswered {
		return "blocked"
	}
	actions, ok := resp.Actions.([]gjagent.ActionEvent)
	evidence := mapFromAny(mapFromAny(resp.Evidence)[source])
	if !ok || len(actions) != 1 || actions[0].Status != "ok" || actions[0].Summary["metric_revision"] != m.ID ||
		evidence["revision"] != m.ID || evidence["execution_id"] == nil || evidence["execution_id"] != actions[0].Summary["execution_id"] {
		return "selection_changed"
	}
	// Compare the entire successful query and every bound value with the
	// snapshot, including the source, typed predicates and amount unit.
	query, vars, err := m.Rule.query()
	if err != nil || actions[0].Args["query"] != query || actions[0].Summary["parameters_hash"] != hashString(string(vars)) ||
		m.Check.Unit != mapFromAny(resp.Data)["unit"] {
		return "calculation_changed"
	}
	if m.Check.Query != query || string(m.Check.Variables) != string(vars) {
		legacyQuery, legacyVars := m.Rule.legacyQuery()
		if legacyQuery == "" || m.Check.Query != legacyQuery || string(m.Check.Variables) != string(legacyVars) {
			return "calculation_changed"
		}
	}
	path := strings.Split(m.Check.Extract, ".")
	if len(path) != 3 || path[1] != "0" {
		return "invalid_check"
	}
	want, err := s.readMetric(ctx, ns, query, vars, path[0], path[2])
	if err != nil {
		return "blocked"
	}
	currency := want.Currency
	if currency == "" {
		currency = m.Rule.Measure.Currency
	}
	if mapFromAny(resp.Data)["currency"] != currency {
		return "calculation_changed"
	}
	if mapFromAny(resp.Data)["value"] != json.Number(want.Value) {
		return "inconclusive"
	}
	if !strings.Contains(resp.Answer, " is "+m.Rule.display(want.Value, want.Currency)+" using ") {
		return "answer_changed"
	}
	return "passed"
}
