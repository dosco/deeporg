package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v3"
	"github.com/dosco/graphjin/auth/v3"
	"github.com/dosco/graphjin/core/v3"
)

const (
	demoMRROwner   = "demo-mrr-requester"
	demoMRRAccount = "demo-mrr"
	demoMRRThread  = "th_demo_mrr"
	demoMRRWatch   = "Weekly MRR walkthrough"
	demoMRRActive  = "sum mrr_cents on subscriptions where status = active"
	demoMRRAll     = "sum mrr_cents on subscriptions"
	demoMRRRequest = "Ask Finance whether to include subscriptions with overdue payments in the weekly recurring revenue report. Draft the question. Once Finance answers, give me the total in dollars using their decision. Exclude cancelled subscriptions."
)

var demoMRROptions = []string{"Only active subscriptions", "Active and past_due subscriptions"}

func (s *graphjinService) mrrGuideEnabled() bool {
	if !s.demoSignInAvailable() || !s.demoSignIn.MRRGuide || !consoleSessionsEnabled(s.conf()) ||
		!s.conf().agentEnabled() || !s.threadsEnabled() || !s.memoryEnabled() || !s.watchesEnabled() || !s.notificationsEnabled() {
		return false
	}
	return slices.Contains(s.conf().ReviewDelegations, ReviewDelegation{UserID: demoMRROwner, AccountID: demoMRRAccount, Role: "user"})
}

func (s1 *HttpService) demoMRRGuide(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Cache-Control", "no-store")
		if !s.mrrGuideEnabled() || !consoleSameOrigin(r) {
			http.NotFound(w, r)
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		user, _ := artifactUserID(ctx)
		if user != demoMRROwner || workAccountID(ctx) != demoMRRAccount || runtimeRoleClass(ctx) != "user" {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "Open the walkthrough to sign in to its demo account."})
			return
		}
		g := mrrGuide{s: s, ctx: ctx}
		var err error
		var suggestion string
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			var req struct {
				Action   string
				Question string
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" ||
				dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
				writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "Expected a walkthrough action."})
				return
			}
			if req.Action == "suggest_answer" {
				suggestion, err = g.suggestAnswer()
			} else {
				err = g.act(req.Action, req.Question)
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var view mrrGuideView
		if err == nil {
			view, err = g.view()
		}
		if err != nil {
			if !errors.Is(err, errReviewStale) && s.log != nil {
				s.log.Warnf("MRR walkthrough: %v", err)
			}
			writeJSONStatus(w, http.StatusConflict, map[string]string{"error": "DeepORG couldn’t complete this step. Check the current state and try again."})
			return
		}
		view.Suggestion = suggestion
		writeJSONStatus(w, http.StatusOK, view)
	}), ah)
}

type mrrGuide struct {
	s   *graphjinService
	ctx context.Context
}

// The guide's fixed synthetic identities only exist on an opted-in local
// demo. Callers cannot supply a user, scope, role, or destination.
func (g mrrGuide) actor(name string, groups ...string) context.Context {
	ctx := g.s.ownerContext(g.ctx, "demo-mrr-"+name, "user", demoMRRAccount)
	ctx.Value(core.IdentityVarsKey).(map[string]any)[core.UserGroupsVar] = groups
	return ctx
}

func (g mrrGuide) finance() context.Context {
	return g.actor("finance", "Finance", "Accountants", "Finance leads")
}
func (g mrrGuide) sales() context.Context {
	return g.actor("sales", "Sales", "Sales leads")
}

type mrrGuideView struct {
	Step         string `json:"step"`
	Thread       string `json:"thread,omitempty"`
	Prompt       string `json:"prompt,omitempty"`
	Finance      string `json:"finance,omitempty"`
	Sales        string `json:"sales,omitempty"`
	Draft        string `json:"draft,omitempty"`
	Route        string `json:"route,omitempty"`
	Request      string `json:"request,omitempty"`
	Answer       string `json:"answer,omitempty"`
	Decision     string `json:"decision,omitempty"`
	Watch        string `json:"watch,omitempty"`
	Next         string `json:"next,omitempty"`
	ReportThread string `json:"report_thread,omitempty"`
	Report       string `json:"report,omitempty"`
	Pause        string `json:"pause,omitempty"`
	Suggestion   string `json:"suggestion,omitempty"`
	review       *humanReview
}

func (g mrrGuide) view() (mrrGuideView, error) {
	v := mrrGuideView{Step: "start"}
	thread, err := g.s.threadStoreRow(g.ctx, demoMRRThread)
	if err != nil || thread == nil {
		return v, err
	}
	if !matchesThreadOwner(thread, demoMRROwner, demoMRRAccount) {
		return v, errReviewAccess
	}
	v.Thread = demoMRRThread
	v.Step = "draft"
	messages, err := g.s.internalStoreAllRowsOrdered(g.ctx, "messages",
		`where:{thread_id:{eq:$id}}`, "id run_id role content response_json", "id", map[string]any{"id": demoMRRThread})
	if err != nil {
		return v, err
	}
	// The same conversation can also be used in ordinary chat. Identify
	// guide runs by their stored user instruction, and prefer the sent case
	// over a second unsent draft opened in another tab.
	guideRuns := make(map[string]bool)
	for _, msg := range messages {
		if stringMapValue(msg, "role") == "user" && stringMapValue(msg, "content") == demoMRRRequest {
			guideRuns[stringMapValue(msg, "run_id")] = true
		}
	}
	for _, msg := range slices.Backward(messages) {
		run := stringMapValue(msg, "run_id")
		if stringMapValue(msg, "role") != "assistant" || !guideRuns[run] {
			continue
		}
		draft := mapFromAny(mapFromAny(parseJSONValue(jsonMapString(msg, "response_json")))["review"])
		id := stringMapValue(draft, "id")
		if id == "" {
			continue
		}
		q, err := g.s.loadReview(g.ctx, id)
		if err != nil {
			return v, err
		}
		if q != nil && (!q.owned(g.ctx) || q.Thread != v.Thread || q.Run != run ||
			q.Route != "Finance" || !slices.Equal(q.Options, demoMRROptions) ||
			q.Status == reviewCancelled || q.expired(time.Now())) {
			continue
		}
		if v.Request == "" || q != nil {
			v.Request = stringMapValue(msg, "id")
			v.Draft, v.Route = stringMapValue(draft, "question"), stringMapValue(draft, "route")
		}
		if q != nil {
			v.review = q
			break
		}
	}
	if v.review == nil {
		if v.Request != "" {
			v.Step = "send"
		} else {
			v.Prompt = demoMRRRequest
		}
		for _, team := range []string{"Finance", "Sales"} {
			total, err := g.teamTotal(team)
			if err != nil {
				return v, err
			}
			if team == "Finance" {
				v.Finance = total
			} else {
				v.Sales = total
			}
		}
		return v, nil
	}
	q := v.review
	v.Draft, v.Route, v.Decision = q.Question, q.Route, q.Answer
	switch q.Status {
	case reviewWaiting:
		v.Step = "authorize"
		if q.Delegation != nil {
			v.Step = "answer"
		}
	case reviewQueued, reviewRunning:
		v.Step = "waiting"
	case reviewReady, reviewFailed:
		v.Step = "retry"
	case reviewDone:
		for _, msg := range messages {
			if stringMapValue(msg, "role") == "assistant" && stringMapValue(msg, "run_id") == q.resumeRun() {
				v.Answer = stringMapValue(msg, "content")
			}
		}
		return g.afterReview(v)
	default:
		return v, errReviewStale
	}
	return v, nil
}

func (g mrrGuide) afterReview(v mrrGuideView) (mrrGuideView, error) {
	id := watchID(demoMRROwner, demoMRRWatch)
	watch, err := g.s.internalWatchStoreRow(g.ctx, id)
	if err != nil {
		return v, err
	}
	org, err := g.s.organizationDefaults(g.ctx, "", "MRR")
	if err != nil {
		return v, err
	}
	if watch != nil {
		if !matchesThreadOwner(watch, demoMRROwner, demoMRRAccount) {
			return v, errReviewAccess
		}
		v.Watch, v.Next = id, stringMapValue(watch, "next_fire_at")
		receipts, err := g.s.internalStoreAllRowsOrdered(g.ctx, "watch_events", `where:{watch_id:{eq:$id}}`, "id receipt_json created_at delivery_status", "created_at", map[string]any{"id": id})
		if err != nil {
			return v, err
		}
		v.Step = "preview"
		if len(org) == 0 {
			v.Step = "preview_change"
		}
		for _, e := range receipts {
			receipt := mapFromAny(parseJSONValue(jsonMapString(e, "receipt_json")))
			switch stringMapValue(receipt, "answer_status") {
			case gjagent.StatusAnswered:
				v.ReportThread = stringMapValue(receipt, "thread_id")
				msg, err := g.s.internalStoreRows(g.ctx, "messages",
					`where:{thread_id:{eq:$thread},run_id:{eq:$run},role:{eq:"assistant"}}`,
					"content", map[string]any{"thread": v.ReportThread, "run": receipt["run_id"]})
				if err != nil {
					return v, err
				}
				if len(msg) > 0 {
					v.Report = stringMapValue(msg[0], "content")
				}
				if v.Step == "preview" {
					v.Step = "change"
				}
			case gjagent.StatusBlocked:
				if stringMapValue(receipt, "review_id") == workMetricID("", id) {
					v.Step = "done"
					v.Pause = "The organization default is paused because Sales changed its calculation. The routine stopped before using a different definition."
				}
			}
		}
		if v.Step != "done" && len(receipts) > 0 {
			last := stringMapValue(receipts[len(receipts)-1], "delivery_status")
			if last == "pending" || strings.HasPrefix(last, "claimed:") {
				v.Step = "delivering"
			}
		}
		if len(org) > 0 {
			link, err := g.s.workMetric(g.ctx, workMetricScope(demoMRROwner, demoMRRAccount, ""), workMetricID("", id))
			if err != nil {
				return v, err
			}
			if link.Revision == "" {
				v.Step = "schedule"
			}
		}
		return v, nil
	}
	if len(org) > 0 {
		v.Step = "schedule"
		return v, nil
	}
	rows, err := g.s.consensusRows(g.finance(), "", "")
	if err != nil {
		return v, err
	}
	if len(rows) != 1 {
		return v, errReviewStale
	}
	stage := stringMapValue(rows[0], "status")
	v.Step = "align"
	if stage == "ready" {
		v.Step = "publish"
	}
	if stage == "proposed" {
		v.Step = "finance_endorse"
		if !slices.Contains(rows[0]["actions"].([]string), "endorse_organization") {
			v.Step = "sales_endorse"
		}
	}
	return v, nil
}

func (g mrrGuide) teamTotal(team string) (string, error) {
	ctx := g.finance()
	if team == "Sales" {
		ctx = g.sales()
	}
	pubs, err := g.s.metricPublications(ctx, "", []string{team}, "MRR")
	if err != nil {
		return "", err
	}
	if len(pubs) != 1 || pubs[0].Current == nil {
		return "", errReviewStale
	}
	p := workPublication{team, pubs[0].Current.Revision}
	resp, ok := g.s.replayWorkMetric(ctx, "", p)
	if !ok {
		return "", errReviewComparison
	}
	value := mapFromAny(resp.Data)
	return metricDisplay(fmt.Sprint(value["value"]), p.Rule.Unit), nil
}

func (g mrrGuide) act(action, question string) error {
	v, err := g.view()
	if err != nil {
		return err
	}
	if action != v.Step {
		return errReviewStale
	}
	switch action {
	case "start":
		return g.start()
	case "send":
		// The proposal must come from the guide's real, persisted agent turn.
		msg, err := g.s.feedbackAnswer(g.ctx, demoMRROwner, v.Request)
		if err != nil {
			return err
		}
		draft := mapFromAny(mapFromAny(parseJSONValue(jsonMapString(msg, "response_json")))["review"])
		_, err = g.s.reviewDecision(g.ctx, "", reviewCommand{ID: stringMapValue(draft, "id"), Action: "send", MessageID: v.Request, Route: "Finance",
			Question: strings.TrimSpace(question), Options: demoMRROptions})
		return err
	case "authorize":
		offer := g.s.reviewOffer(g.ctx, *v.review)
		if offer == nil {
			return errReviewAccess
		}
		_, err := g.s.reviewDecision(g.ctx, "", reviewCommand{ID: v.review.ID, Action: "delegate", Version: v.review.Version, Target: offer.grant.Pin})
		return err
	case "answer":
		_, err := g.s.reviewDecision(g.finance(), "", reviewCommand{ID: v.review.ID, Action: "answer", Version: v.review.Version, Value: demoMRROptions[0]})
		return err
	case "retry":
		_, err := g.s.reviewDecision(g.ctx, "", reviewCommand{ID: v.review.ID, Action: "continue", Version: v.review.Version})
		return err
	case "align":
		return g.publishTeam("Sales", demoMRRActive)
	case "finance_endorse":
		return g.consensus(g.finance(), "endorse_organization")
	case "sales_endorse":
		return g.consensus(g.sales(), "endorse_organization")
	case "publish":
		return g.consensus(g.finance(), "publish_organization")
	case "schedule":
		return g.schedule()
	case "preview", "preview_change":
		return g.tick(v.Next)
	case "change":
		pubs, err := g.s.metricPublications(g.sales(), "", []string{"Sales"}, "MRR")
		if err != nil {
			return err
		}
		if len(pubs) != 1 || pubs[0].Previous == nil || len(pubs[0].Previous.Revision.Rule.Filters) != 0 {
			return errReviewStale
		}
		_, err = g.s.metricPublicationCommand(g.sales(), "", metricCommand{Team: "Sales", Action: "rollback", ID: pubs[0].Previous.Revision.ID, Version: pubs[0].version})
		return err
	}
	return errReviewInput
}

func (g mrrGuide) suggestAnswer() (string, error) {
	v, err := g.view()
	if err != nil {
		return "", err
	}
	if v.Step != "answer" {
		return "", errReviewStale
	}
	note := "Leave overdue accounts out of the recurring revenue total for this report."
	result, err := g.s.reviewDecision(g.finance(), "", reviewCommand{
		ID: v.review.ID, Version: v.review.Version, Action: "match", Value: note,
	})
	if err != nil {
		return "", err
	}
	if choice := stringMapValue(mapFromAny(result["detail"]), "choice"); choice != "" {
		return choice, nil
	}
	return "DeepORG couldn’t match the note to a single answer. Review the choices yourself.", nil
}

func (g mrrGuide) start() error {
	for _, team := range []string{"Finance", "Sales"} {
		formula := demoMRRActive
		if team == "Sales" {
			formula = demoMRRAll
		}
		if err := g.seedCandidate(team, formula); err != nil {
			return err
		}
		if err := g.publishTeam(team, formula); err != nil {
			return err
		}
	}
	// Sales already has colleagues who prefer the active-only calculation.
	// Leave it as a suggestion until the person playing Sales endorses it.
	if err := g.seedCandidate("Sales", demoMRRActive); err != nil {
		return err
	}
	_, err := g.s.createThread(g.ctx, threadSpec{ID: demoMRRThread, Title: "Why Finance and Sales report different MRR"})
	return err
}

func (g mrrGuide) seedCandidate(team, formula string) error {
	cohort := "active"
	if formula == demoMRRAll {
		cohort = "all"
	}
	for i := 0; i < g.s.metricThreshold(); i++ {
		person := g.actor(fmt.Sprintf("contributor-%s-%s-%d", strings.ToLower(team), cohort, i), team)
		m, _, err := g.s.learnMetric(person, "", "What is our MRR?", formula)
		if err != nil {
			return err
		}
		if _, err = g.s.metricCommand(person, "", metricCommand{Action: "share", Team: team, ID: m.ID}); err != nil {
			return err
		}
	}
	return nil
}

func (g mrrGuide) publishTeam(team, formula string) error {
	publisher := g.finance()
	if team == "Sales" {
		publisher = g.sales()
	}
	pubs, err := g.s.metricPublications(publisher, "", []string{team}, "MRR")
	if err != nil {
		return err
	}
	var p metricPublication
	if len(pubs) > 0 {
		p = pubs[0]
	}
	d, err := parseMetric("MRR", formula)
	if err != nil {
		return err
	}
	d, err = g.s.bindMetric(publisher, d)
	if err != nil {
		return err
	}
	if p.Current != nil && sameOrganizationMetric(p.Current.Revision.Rule, d) {
		return nil
	}
	if p.Pending == nil {
		items, err := g.s.metricSuggestions(publisher, "", metricBook{}, "MRR")
		if err != nil {
			return err
		}
		i := slices.IndexFunc(items, func(m metricSuggestion) bool { return m.Team == team && sameOrganizationMetric(m.rule, d) })
		if i < 0 {
			return errReviewComparison
		}
		data, err := g.s.metricPublicationCommand(publisher, "", metricCommand{Team: team, Action: "endorse", ID: items[i].ID, Version: p.version})
		if err != nil {
			return err
		}
		result := data.(map[string]string)
		p.Pending = &metricEndorsement{ID: result["id"]}
		p.version = result["version"]
	}
	_, err = g.s.metricPublicationCommand(publisher, "", metricCommand{Team: team, Action: "publish", ID: p.Pending.ID, Version: p.version})
	return err
}

func (g mrrGuide) consensus(actor context.Context, action string) error {
	rows, err := g.s.consensusRows(actor, "", "")
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return errReviewStale
	}
	_, err = g.s.reviewDecision(actor, "", reviewCommand{ID: stringMapValue(rows[0], "id"), Action: action, Version: stringMapValue(rows[0], "version")})
	return err
}

func (g mrrGuide) schedule() error {
	org, err := g.s.organizationDefaults(g.ctx, "", "MRR")
	if err != nil {
		return err
	}
	if len(org) != 1 {
		return errReviewStale
	}
	id := watchID(demoMRROwner, demoMRRWatch)
	row, err := g.s.internalWatchStoreRow(g.ctx, id)
	if err != nil {
		return err
	}
	if row == nil {
		_, err = newWatchControlPlane(g.s).mutateRow(g.ctx, core.ManagedMutationRoot{Table: watchesRootTable, Operation: "insert", Input: map[string]any{
			"name": demoMRRWatch, "schedule": map[string]any{"cron": "0 9 * * 1", "timezone": "UTC"},
			"delivery_json": map[string]any{"kind": "agent", "prompt": "Write one sentence for the weekly report with the published MRR in dollars and which subscriptions count."},
		}})
		if err != nil {
			return err
		}
	}
	link := workMetricID("", id)
	rows, err := g.s.workMetricRows(g.ctx, "", link)
	if err != nil {
		return err
	}
	if len(rows) != 1 {
		return errReviewAccess
	}
	if stringMapValue(rows[0], "status") == "active" {
		return nil
	}
	_, err = g.s.reviewDecision(g.ctx, "", reviewCommand{ID: link, Action: "bind_metric", Target: org[0].ID, Version: stringMapValue(rows[0], "version")})
	return err
}

func (g mrrGuide) tick(expected string) error {
	row, err := g.s.internalWatchStoreRow(g.ctx, watchID(demoMRROwner, demoMRRWatch))
	if err != nil {
		return err
	}
	if !matchesThreadOwner(row, demoMRROwner, demoMRRAccount) || !watchRowRunnable(row) {
		return errReviewAccess
	}
	sched, err := parseWatchSchedule(stringMapValue(row, "schedule_cron"), stringMapValue(row, "schedule_tz"))
	if err != nil {
		return err
	}
	raw := stringMapValue(row, "next_fire_at")
	if raw != expected {
		return errReviewStale
	}
	due, ok := parseWatchTime(raw)
	if !ok {
		return errReviewStale
	}
	// Advance only this demo watch to its stored next tick. Use the same
	// event and delivery as the scheduler, without moving the system clock.
	if _, _, err = g.s.fireWatchSchedule(g.ctx, row, sched, raw, due, due); err != nil {
		return err
	}
	id, _ := watchScheduleEventID(stringMapValue(row, "id"), due)
	event, err := g.s.internalWatchEventStoreRow(g.ctx, id)
	if err != nil {
		return err
	}
	if event == nil {
		return errReviewStale
	}
	return g.s.processWatchDeliveryRow(context.WithoutCancel(g.ctx), event)
}
