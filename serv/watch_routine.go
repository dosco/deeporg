package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A routine is a watch whose delivery is an agent turn: when the watch fires,
// GraphJin asks the lead the stored prompt as the watch owner, in a thread,
// and the answer lands there like any other turn. It runs through the same
// thread run path as chat, so it gets the run lease, cancel, resume and the
// lost-run sweep, and the owner's skills, memories and saved agent apply to
// it as they do in chat.

const (
	watchRoutinePromptMaxBytes = 2048
	watchRoutineDefaultPrompt  = "This watch just fired. Explain what changed, why it matters, and what to look at next, quoting the numbers you find."
)

type watchAgentConfig struct {
	Report   *scheduledDocumentReport
	Prompt   string
	ThreadID string
	// Profile names an agent_profile: the routine answers in the owner's home
	// thread for that agent, with the agent's instructions.
	Profile string
	// Once makes the watch a one-time follow-up: it is deleted after it has
	// delivered once.
	Once bool
}

func parseWatchAgentConfig(m map[string]any) (watchAgentConfig, error) {
	src := m
	if nested := mapFromAny(m["agent"]); nested != nil {
		src = nested
	}
	cfg := watchAgentConfig{
		Prompt:   strings.TrimSpace(stringFromAny(src["prompt"])),
		ThreadID: strings.TrimSpace(stringFromAny(src["thread_id"])),
		Profile:  strings.TrimSpace(stringFromAny(src["profile"])),
		Once:     boolMapValue(src, "once"),
	}
	if cfg.Prompt == "" {
		cfg.Prompt = watchRoutineDefaultPrompt
	}
	if len(cfg.Prompt) > watchRoutinePromptMaxBytes {
		return cfg, fmt.Errorf("agent delivery prompt is longer than %d bytes", watchRoutinePromptMaxBytes)
	}
	return cfg, nil
}

// unattendedMinSteps is the step budget floor for runs nobody watches.
const unattendedMinSteps = 16

// queryCatalogTableIDs names the catalog details of the tables query reads,
// compiled as ctx's role, for a run to start with as evidence. Empty when the
// query does not compile or names nothing the caller's catalog has.
func (s *graphjinService) queryCatalogTableIDs(ctx context.Context, query string) []string {
	return s.catalogTableIDs(ctx, s.queryTables(ctx, query))
}

// queryTables is the {database, schema, table} of each table query reads.
func (s *graphjinService) queryTables(ctx context.Context, query string) [][3]string {
	if s.gj() == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	exp, err := s.gj().ExplainQuery(query, nil, s.gj().RequestRole(ctx))
	if err != nil || exp == nil {
		return nil
	}
	tables := make([][3]string, 0, len(exp.Tables))
	for _, t := range exp.Tables {
		tables = append(tables, [3]string{t.Database, t.Schema, t.Table})
	}
	return tables
}

// catalogTableIDs maps tables to the ids of the table cards ctx's caller can
// see in the catalog.
func (s *graphjinService) catalogTableIDs(ctx context.Context, tables [][3]string) []string {
	if len(tables) == 0 {
		return nil
	}
	snap, err := s.catalogSnapshotForContext(ctx)
	if err != nil || snap == nil {
		return nil
	}
	return tableCardIDs(snap.Cards, tables)
}

// tableCardIDs picks the table card for each {database, schema, table}; an
// empty database or schema matches any.
func tableCardIDs(cards []core.CatalogCard, tables [][3]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, want := range tables {
		for _, card := range cards {
			if card.Kind != "table" || !strings.EqualFold(card.TableName, want[2]) ||
				(want[0] != "" && !strings.EqualFold(card.DatabaseName, want[0])) ||
				(want[1] != "" && !strings.EqualFold(card.SchemaName, want[1])) {
				continue
			}
			if !seen[card.ID] {
				seen[card.ID] = true
				out = append(out, card.ID)
			}
			break
		}
	}
	return out
}

// routineServiceIdentity returns how to give a routine's agent the service
// identity, or nil to run as the watch's owner. Both must hold: the routine's
// saved agent is marked runs_as service, and the watch's owner is an admin.
// Anyone else's routine on that agent runs as themselves, so the service's
// role is never borrowed by someone who could not have granted it.
func (s *graphjinService) routineServiceIdentity(ownerCtx context.Context, def watchRuntimeDefinition, cfg watchAgentConfig) func(context.Context) context.Context {
	identity := s.conf().Agent.ServiceIdentity
	// A check-back carries the bot that was mentioned for instructions and
	// memory. A mention never delegates the service identity.
	if !identity.Configured() || cfg.Profile == "" || cfg.Once && cfg.ThreadID != "" {
		return nil
	}
	profile, err := s.visibleProfileRow(ownerCtx, cfg.Profile)
	if err != nil || profile == nil || profileRunsAs(profile) != profileRunsAsService {
		return nil
	}
	if !s.identityRoleIsAdmin(ownerCtx) {
		if s.log != nil {
			s.log.Warnf("watch %s: agent %s runs as the service identity, but the watch's owner is not an admin; the routine runs as its owner", def.ID, cfg.Profile)
		}
		return nil
	}
	return func(c context.Context) context.Context {
		origin := runOriginFrom(c)
		return withRunOrigin(s.runOwnerContext(c, def.OwnerID, identity.Role, def.AccountID, identity.UserID), origin)
	}
}

// watchRoutineAgentConfig is the agent config an unattended run uses: a
// routine, a follow-up, or the turn after one of their changes is decided.
// Nobody is watching it, so with write approvals on it may propose data and
// API writes and run none itself (HeldWritesOnly); without approvals it is
// read-only, as every routine used to be.
//
// It runs on the lead, like chat. Routines ran on the data agent alone for a
// while, to keep a lead from saying "I proposed the change" without asking
// for it. Measured again, the lead held as many changes, GraphJin's own
// outcome line (stateUnattendedOutcome) states what happened either way, and
// only the lead can follow the owner's skills and memories or schedule a
// check-back: on the routine eval's extended cases the data agent alone
// passed 12 of 30 runs and the lead 27 to 30.
func watchRoutineAgentConfig(conf *Config) gjagent.Config {
	agentConf := agentConfigFromService(conf)
	// Nobody is waiting on an unattended run, and a change it proposes takes
	// a lookup, the write and its expectation: give its data agents room to
	// finish.
	if agentConf.MaxSteps < unattendedMinSteps {
		agentConf.MaxSteps = unattendedMinSteps
	}
	if configApprovalsEnabled(conf) {
		agentConf.HeldWritesOnly = true
		agentConf.WriteApproval = gjagent.WriteApprovalRequired
	} else {
		agentConf.ReadOnly = true
	}
	return agentConf
}

// watchRoutineThreadID is the thread a watch's routine answers in when none is
// named. It is fixed per owner and watch, so concurrent deliveries share it.
func watchRoutineThreadID(ownerID, watchID string) string {
	return "th_w" + hashString(ownerID + ":routine:" + watchID)[:24]
}

const watchRoutineRunPrefix = "run_w"

// watchRoutineRunID is fixed per event, so a delivery that is attempted again
// cannot start a second run.
func watchRoutineRunID(eventID string) string {
	return watchRoutineRunPrefix + hashString("routine:" + eventID)[:24]
}

func (s *graphjinService) watchRoutineThread(ownerCtx context.Context, def watchRuntimeDefinition, cfg watchAgentConfig) (string, error) {
	if cfg.ThreadID != "" {
		if _, err := s.ownedThreadStoreRow(ownerCtx, cfg.ThreadID); err != nil {
			return "", fmt.Errorf("agent delivery thread %s: %w", cfg.ThreadID, err)
		}
		return cfg.ThreadID, nil
	}
	if cfg.Profile != "" {
		home, err := s.profileHomeThread(ownerCtx, cfg.Profile)
		if err == nil {
			return stringMapValue(home, "id"), nil
		}
		if !errors.Is(err, errProfileNotFound) {
			return "", err
		}
		// The agent was deleted or unshared; answer in the watch's own thread
		// rather than drop the routine.
		if s.log != nil {
			s.log.Warnf("watch %s: agent %s is gone; routine answers in the watch thread", def.ID, cfg.Profile)
		}
	}
	id := watchRoutineThreadID(def.OwnerID, def.ID)
	if row, err := s.threadStoreRow(ownerCtx, id); err != nil {
		return "", err
	} else if row != nil {
		return id, nil
	}
	_, err := s.createThread(ownerCtx, threadSpec{ID: id, Title: "Watch: " + def.Name, Channel: "watch", ChannelRef: def.ID})
	if err != nil {
		// Another delivery may have created it first.
		if row, _ := s.threadStoreRow(ownerCtx, id); row != nil {
			return id, nil
		}
		return "", err
	}
	return id, nil
}

func (s *graphjinService) deliverWatchAgent(ctx context.Context, def watchRuntimeDefinition, event watchDeliveryEvent, cfg watchAgentConfig) (map[string]any, error) {
	receipt := map[string]any{"kind": cfg.deliveryKind(), "status": "failed"}
	if !s.backgroundWorkspaceMember(ctx, def.OwnerID, def.AccountID, def.OwnerRole) {
		return receipt, errors.New("the routine owner is no longer an account member")
	}
	if !s.threadsEnabled() {
		return receipt, errors.New("agent delivery needs agent threads; enable threads in the agent config")
	}
	origin := runOrigin{Origin: approvalOriginRoutine, WatchID: def.ID, EventID: event.ID, Profile: cfg.Profile, WatchLease: def.LeaseExpiresAt}
	runAs := s.routineServiceIdentity(s.watchOwnerContext(ctx, def), def, cfg)
	if runAs != nil {
		origin.DelegatedBy = def.OwnerID
		origin.RunAsID, origin.RunAsRole = s.conf().Agent.ServiceIdentity.UserID, s.conf().Agent.ServiceIdentity.Role
	}
	ownerCtx := withRunOrigin(s.watchOwnerContext(ctx, def), origin)
	agentCtx := ownerCtx
	if runAs != nil {
		agentCtx = runAs(ownerCtx)
	}
	threadID, err := s.watchRoutineThread(ownerCtx, def, cfg)
	if err != nil {
		return receipt, err
	}
	runID := watchRoutineRunID(event.ID)
	receipt["thread_id"], receipt["run_id"] = threadID, runID

	data := parseJSONValue(event.DataJSON)
	instruction := watchRoutineInstruction(def, cfg.Prompt, mapFromAny(data))
	req := gjagent.Request{
		Instruction: instruction,
		Context: map[string]any{
			"_watch_events": []any{map[string]any{"id": event.ID, "watch_id": def.ID, "data_json": data}},
			"watch":         map[string]any{"id": def.ID, "name": def.Name},
		},
		Capabilities: s.agentCapabilityProfile(agentCtx),
	}
	if err := s.ensureOperating(ownerCtx, &req); err != nil {
		return receipt, err
	}
	applyRoutineClock(&req, event, cfg.Once)
	opts := threadRunOptions{RunID: runID, Recurring: !cfg.Once, Display: watchRoutineDisplay(def, mapFromAny(data)) + "\n" + cfg.Prompt, RunAs: runAs}
	if cfg.Once {
		// A follow-up the agent scheduled: the note is the whole story.
		req.Instruction = cfg.Prompt
		opts.Display = "Follow-up: " + cfg.Prompt
		if cfg.ThreadID != "" && cfg.Profile != "" {
			opts.FollowUp, opts.BotID = true, cfg.Profile
		}
	}
	if s.queuedBackground() {
		opts.Background = &backgroundTurn{Routine: true}
	}
	run, err := s.prepareWatchRoutineRun(ownerCtx, threadID, &req, opts)
	if err != nil {
		return receipt, err
	}
	return s.executeRoutineRun(ownerCtx, agentCtx, def, event, cfg, run, req)
}

func (s *graphjinService) executeRoutineRun(ownerCtx, agentCtx context.Context, def watchRuntimeDefinition, event watchDeliveryEvent, cfg watchAgentConfig, run *threadRun, req gjagent.Request) (map[string]any, error) {
	var err error
	data := parseJSONValue(event.DataJSON)
	threadID := run.threadID
	receipt := map[string]any{"kind": cfg.deliveryKind(), "status": "failed", "thread_id": threadID, "run_id": run.runID}
	if def.Lifecycle == "ephemeral" && cfg.Report == nil {
		row, err := s.internalWatchStoreRow(ownerCtx, def.ID)
		if err != nil || !matchesThreadOwner(row, def.OwnerID, def.AccountID) || !watchEventCanRun(row, event.EvidenceJSON) {
			return receipt, errApprovalWatchLease
		}
	}
	if !cfg.Once {
		// The watch already knows what it is about: its query's tables. The
		// lead's data agents start with that detail (leadRunner.Run).
		req.PrefetchCatalogIDs = s.queryCatalogTableIDs(agentCtx, def.Query)
		// The rows it fired on were read by GraphJin and are in the task: a
		// verdict drawn from them is grounded without more discovery.
		if rows := watchRoutineRows(mapFromAny(data)); rows != nil {
			req.ObservedRows = rows
		}
	}

	var review *humanReview
	var runner graphjinAgentRunner
	if cfg.Report != nil {
		runner = documentReportRunner{s, def, event, *cfg.Report}
	} else if metric := mapFromAny(mapFromAny(data)["metric"]); stringMapValue(metric, "op") == watchMetricReport {
		runner = watchReportRunner{value: mapFromAny(data)["value"]}
	} else if review, err = s.routineReview(ownerCtx, run, def, cfg, &req); err == nil {
		if review != nil && review.ID != "" {
			runner = waitingRoutine{}
		} else {
			runner, err = s.agentRunnerBeforeBudget(watchRoutineAgentConfig(s.conf()))
			if err == nil {
				if !cfg.Once {
					req.Namespace = s.reviewNamespace(ownerCtx)
					runner = workMetricRunner{s: s, next: runner, id: workMetricID("", def.ID), watch: &def, prompt: cfg.Prompt, owner: def.OwnerID, account: def.AccountID, ns: req.Namespace}
				}
				runner = s.withBudgets(runner)
			}
		}
	}
	if err != nil {
		// The run row exists; record the failure in the thread rather than
		// leaving it for the lease sweep.
		run.execute(ownerCtx, failingAgentRunner{err: err}, req, s.watchRoutineSettle(req), nil) //nolint:errcheck
		return receipt, err
	}
	if def.Lifecycle == "ephemeral" && cfg.Report == nil {
		deadline, _ := parseWatchTime(def.LeaseExpiresAt)
		runner = leasedRoutineRunner{next: runner, expires: deadline}
	}
	resp, err := run.execute(ownerCtx, runner, req, func(ctx context.Context, resp gjagent.Response, err error) (gjagent.Response, error) {
		if cfg.Report != nil {
			return resp, err
		}
		return s.settleRoutineReview(ctx, req, review, resp, err)
	}, nil)
	if run.journal != nil && !run.committed {
		return receipt, errChatUnavailable
	}
	if resp.Review != nil {
		receipt["review_id"] = resp.Review.ID
	}
	receipt["answer_status"] = resp.Status
	if err != nil {
		return receipt, err
	}
	receipt["status"] = "delivered"
	receipt["delivered_at"] = time.Now().UTC().Format(time.RFC3339)
	if id := stringMapValue(mapFromAny(resp.Evidence), "work_metric_review"); id != "" {
		receipt["review_id"] = id
	} else if s.quietReport(ownerCtx, cfg.Report, resp) {
		s.markRoutineEventSeen(ownerCtx, def, event)
	} else if resp.Review == nil || !resp.Review.Linked {
		s.notifyRoutineAnswer(ownerCtx, def, event, threadID, resp)
	}
	return receipt, nil
}

type leasedRoutineRunner struct {
	next    graphjinAgentRunner
	expires time.Time
}

func (r leasedRoutineRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	// The thread survives the initiating HTTP request. Reapply the watch's
	// deadline to the work itself, including when a queued run resumes.
	ctx, cancel := context.WithDeadline(ctx, r.expires)
	defer cancel()
	if ctx.Err() != nil {
		return gjagent.Response{}, ctx.Err()
	}
	return r.next.Run(ctx, req)
}

type watchReportRunner struct{ value any }

func (r watchReportRunner) Run(context.Context, gjagent.Request) (gjagent.Response, error) {
	answer := "The calculation returned no value."
	if r.value != nil {
		answer = fmt.Sprintf("The report value is **%v**.", r.value)
	}
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer}, nil
}

// Previews outlive changes to a member's data label. The thread is the
// place to authorize a later read, including after an approval decision.
func routineAnswerPreview(ctx context.Context, answer string) string {
	if workspaceScope(ctx).label != "" {
		return "Open the routine thread to read the answer."
	}
	return truncateUTF8(strings.TrimSpace(answer), 600)
}

// notifyRoutineAnswer tells the owner a routine answered, and marks the watch
// event seen: the notification and the thread now carry it, so it no longer
// waits in the watch inbox. A held write already posted its own notification,
// so the answer that proposed it only links to it.
func (s *graphjinService) notifyRoutineAnswer(ctx context.Context, def watchRuntimeDefinition, event watchDeliveryEvent, threadID string, resp gjagent.Response) {
	if !s.notificationsEnabled() {
		return
	}
	name := strings.TrimSpace(def.Name)
	if name == "" {
		name = "A watch"
	}
	// The title says what happened to the data, from the engine's facts.
	severity := notificationSeverityInfo
	title := name + " fired: no change proposed"
	switch {
	case resp.Document != nil && resp.Status == gjagent.StatusAnswered:
		title = "Your scheduled report is ready"
	case resp.Review != nil:
		severity, title = notificationSeverityAction, name+" prepared a private question for you to review"
	case resp.Status == gjagent.StatusNeedsApproval:
		title = name + " fired: a change waits for your approval"
	case resp.Status == gjagent.StatusError || resp.Status == gjagent.StatusBlocked:
		severity, title = notificationSeverityWarning, name+" fired: the agent could not finish"
	case strings.HasPrefix(resp.Answer, "Made "):
		title = name + " fired: the agent made a change on its own"
	}
	s.notify(ctx, notification{
		OwnerID: def.OwnerID, AccountID: def.AccountID,
		Kind: notificationRoutineAnswer, Severity: severity,
		Title: title, Body: routineAnswerPreview(ctx, resp.Answer),
		RefKind: "thread", RefID: threadID, Link: "/user/agent?thread=" + threadID,
		DedupeKey: "routine:" + event.ID,
	})
	s.markRoutineEventSeen(ctx, def, event)
}

func (s *graphjinService) markRoutineEventSeen(ctx context.Context, def watchRuntimeDefinition, event watchDeliveryEvent) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.internalStoreRows(context.WithoutCancel(ctx), s.storeQuery("watch_events", "id").
		Where(gql.Eq("id", event.ID), gql.Eq("seen", false)).
		Update(map[string]any{"seen": true, "seen_at": now, "updated_at": now})); err != nil {
		if s.log != nil {
			s.log.Warnf("watch event %s: mark seen after routine: %v", event.ID, err)
		}
		return
	}
	_ = s.bumpWorkRevision(context.WithoutCancel(ctx), "watch_events", def.AccountID, def.OwnerID)
}

// prepareWatchRoutineRun waits for a thread that is busy with another turn,
// such as the owner asking a follow-up, instead of dropping the routine. It
// waits as long as a turn may take.
func (s *graphjinService) prepareWatchRoutineRun(ctx context.Context, threadID string, req *gjagent.Request, opts threadRunOptions) (*threadRun, error) {
	deadline := time.Now().Add(time.Duration(agentConfigFromService(s.conf()).TurnSeconds()) * time.Second)
	wait := time.Second
	for {
		run, err := s.prepareThreadRunWith(ctx, threadID, req, opts)
		if !errors.Is(err, errThreadBusy) || time.Now().After(deadline) {
			return run, err
		}
		if err := sleepContext(ctx, wait); err != nil {
			return nil, err
		}
		if wait < 8*time.Second {
			wait *= 2
		}
	}
}

func (s *graphjinService) watchRoutineSettle(req gjagent.Request) func(context.Context, gjagent.Response, error) (gjagent.Response, error) {
	return func(ctx context.Context, resp gjagent.Response, err error) (gjagent.Response, error) {
		resp, err = s.settleAgentResponse(ctx, req, taskWarmStart{}, resp, err)
		return s.stateUnattendedOutcome(ctx, resp), err
	}
}

// stateUnattendedOutcome makes GraphJin, not the model, say what a run nobody
// watched did to the data. A model can write "I proposed the change" without
// asking for it; the engine knows whether a write was held, ran under an
// autonomy rule, or did not happen, and leads the answer with that.
//
// A held write already carries the engine's own sentence (approvalAnswer).
func (s *graphjinService) stateUnattendedOutcome(ctx context.Context, resp gjagent.Response) gjagent.Response {
	if resp.Status == gjagent.StatusNeedsApproval {
		// A lead that has read GraphJin's no-change line in the thread's
		// earlier turns can open its reply with it out of habit, and a reply
		// that states its change is written before the change is held. The
		// line is GraphJin's, and with a change held it is false.
		if answer := strings.TrimSpace(resp.Answer); strings.HasPrefix(answer, unattendedNoChange(runOriginFrom(ctx))) {
			resp.Answer = strings.TrimSpace(strings.TrimPrefix(answer, unattendedNoChange(runOriginFrom(ctx))))
		}
		return resp
	}
	outcome := unattendedNoChange(runOriginFrom(ctx))
	if changes := s.autonomousChangesInRun(ctx, runThreadFrom(ctx).runID); len(changes) != 0 {
		outcome = "Made " + strings.Join(changes, "; ") + " on its own, as configured."
	}
	answer := strings.TrimSpace(resp.Answer)
	continuation := runOriginFrom(ctx).Origin == approvalOriginContinuation
	switch {
	case answer == "":
		if len(resp.Errors) == 0 {
			resp.Answer = outcome
		}
	case continuation && strings.HasSuffix(answer, outcome), !continuation && strings.HasPrefix(answer, outcome):
		// The lead has seen GraphJin's line in the thread's earlier turns and
		// wrote the same one itself, where it belongs: once is enough.
	case continuation:
		// A follow-up leads with the decision's result; the engine's line
		// closes it.
		resp.Answer = resp.Answer + "\n\n" + outcome
	default:
		resp.Answer = outcome + "\n\n" + resp.Answer
	}
	return resp
}

func unattendedNoChange(origin runOrigin) string {
	if origin.Origin == approvalOriginContinuation {
		return "No further change was proposed."
	}
	return "No change was proposed."
}

// autonomousChangesInRun lists the writes an autonomy rule ran in this run.
func (s *graphjinService) autonomousChangesInRun(ctx context.Context, runID string) []string {
	if runID == "" || !s.approvalsEnabled() {
		return nil
	}
	rows, err := s.internalStoreRows(context.WithoutCancel(ctx), s.storeQuery("approvals", "summary_json").
		Where(gql.Eq("run_id", runID), gql.Eq("status", "executed"), gql.Like("decided_by", "autonomy:%")).
		Limit(20))
	if err != nil {
		return nil
	}
	var out []string
	for _, row := range rows {
		if summary := approvalSummaryText(row); summary != "" {
			out = append(out, "a change ("+summary+")")
		}
	}
	return out
}

type failingAgentRunner struct{ err error }

func (r failingAgentRunner) Run(context.Context, gjagent.Request) (gjagent.Response, error) {
	return gjagent.Response{}, r.err
}

// watchRoutineInstruction is the prompt plus a plain-language brief of the
// event. It names no field paths or watch ids: the agent repeats what it is
// given, and an answer citing a field the run never observed is rejected, so a
// brief like "orders.0.count_id is 3" made routines exhaust their steps. The
// full event rides in the run context (_watch_events).
//
// A data event's rows are the routine's subject, so they are part of the task
// (watchRoutineEventRows): a routine that cannot see the rows it fired on
// goes looking for them, and one that can often needs no data agent at all.
// Their keys are columns the run context carries, so citing them is grounded.
func watchRoutineInstruction(def watchRuntimeDefinition, prompt string, data map[string]any) string {
	out := prompt + "\n\n" + watchRoutineBrief(data)
	if rows := watchRoutineEventRows(data); rows != "" {
		out += " The rows it returned: " + rows
	}
	return out + "\nFor a requested desired-state change on specific business rows, first read their current keys, guarded fields and values to change. Propose a route through registered actions for the owner's approval. Include the measurable outcome and follow-up window."
}

const watchRoutineEventRowsMaxBytes = 3000

// watchRoutineEventRows is a data event's rows as compact JSON, capped in
// size; empty when watchRoutineRows has none.
func watchRoutineEventRows(data map[string]any) string {
	rows := watchRoutineRows(data)
	if rows == nil {
		return ""
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return ""
	}
	if len(raw) > watchRoutineEventRowsMaxBytes {
		return truncateUTF8(string(raw), watchRoutineEventRowsMaxBytes) + " (truncated; the full event is in the run context)"
	}
	return string(raw)
}

// watchRoutineRows is a data event's rows, without the pagination cursors;
// nil for metric, schedule and absence events, whose brief already says what
// happened.
func watchRoutineRows(data map[string]any) map[string]any {
	switch stringFromAny(data["kind"]) {
	case "metric", "schedule", "absence":
		return nil
	}
	rows := map[string]any{}
	for key, value := range data {
		if strings.HasSuffix(key, "_cursor") || key == "kind" {
			continue
		}
		rows[key] = value
	}
	if len(rows) == 0 {
		return nil
	}
	return rows
}

var watchRoutineOpWords = map[string]string{
	"gt": "above", "gte": "at or above", "lt": "below", "lte": "at or below", "eq": "at", "ne": "other than",
}

func watchRoutineBrief(data map[string]any) string {
	switch stringFromAny(data["kind"]) {
	case "metric":
		m := mapFromAny(data["metric"])
		op := stringFromAny(m["op"])
		rule := ""
		switch op {
		case "changed":
			rule = "it fires when the number changes"
		case "change_pct":
			rule = fmt.Sprintf("it fires when the number moves by %v%% or more", m["threshold"])
		default:
			rule = fmt.Sprintf("it fires when the number is %s %v", watchRoutineOpWords[op], m["threshold"])
		}
		if crossings, ok := data["crossings"].([]any); ok {
			parts := make([]string, 0, len(crossings))
			for _, c := range crossings {
				cm := mapFromAny(c)
				parts = append(parts, fmt.Sprintf("%v (%v)", cm["key"], cm["value"]))
			}
			return fmt.Sprintf("This was triggered by a watch firing for %s; %s for a group.", strings.Join(parts, ", "), rule)
		}
		line := fmt.Sprintf("This was triggered by a watch firing: the number it watches is now %v", data["value"])
		if prev, ok := data["previous"]; ok {
			line += fmt.Sprintf(", it was %v", prev)
		}
		return line + "; " + rule + "."
	case "schedule":
		return "This was triggered by a scheduled check."
	case "absence":
		return "This was triggered because a watch saw no new data in its window."
	}
	return "This was triggered by a watch firing."
}

// watchRoutineDisplay is the one line the thread shows for the event.
func watchRoutineDisplay(def watchRuntimeDefinition, data map[string]any) string {
	switch stringFromAny(data["kind"]) {
	case "metric":
		m := mapFromAny(data["metric"])
		if crossings, ok := data["crossings"].([]any); ok {
			keys := make([]string, 0, len(crossings))
			for _, c := range crossings {
				keys = append(keys, fmt.Sprint(mapFromAny(c)["key"]))
			}
			return fmt.Sprintf("Watch %q fired for %s (%s %v).", def.Name, strings.Join(keys, ", "), stringFromAny(m["op"]), m["threshold"])
		}
		line := fmt.Sprintf("Watch %q fired: %s is %v", def.Name, stringFromAny(m["path"]), data["value"])
		if prev, ok := data["previous"]; ok {
			line += fmt.Sprintf(" (was %v)", prev)
		}
		if t, ok := m["threshold"]; ok {
			line += fmt.Sprintf(", %s %v", stringFromAny(m["op"]), t)
		}
		return line + "."
	case "schedule":
		return fmt.Sprintf("Scheduled check %q (%s).", def.Name, stringFromAny(data["scheduled_for_local"]))
	case "absence":
		return fmt.Sprintf("Watch %q saw no data in its window.", def.Name)
	}
	return fmt.Sprintf("Watch %q fired.", def.Name)
}

// watchRoutineThreadProjection names the thread an agent-delivery watch
// answers in, so clients can link to it before the first firing.
func watchRoutineThreadProjection(row map[string]any) string {
	cfg, _, err := parseWatchDeliveryConfig(jsonMapString(row, "delivery_json"))
	if err != nil || !cfg.threadDelivery() {
		return ""
	}
	if cfg.Agent.ThreadID != "" {
		return cfg.Agent.ThreadID
	}
	if cfg.Agent.Profile != "" {
		return profileHomeThreadID(stringMapValue(row, "owner_id"), cfg.Agent.Profile)
	}
	return watchRoutineThreadID(stringMapValue(row, "owner_id"), stringMapValue(row, "id"))
}

// A thread run carries its thread's agent on the context, so a routine watch
// created from an agent's chat answers back in that agent's home thread.

type runThreadProfileKey struct{}

func withRunThreadProfile(ctx context.Context, profile string) context.Context {
	if profile = strings.TrimSpace(profile); profile == "" {
		return ctx
	}
	return context.WithValue(ctx, runThreadProfileKey{}, profile)
}

func runThreadProfile(ctx context.Context) string {
	profile, _ := ctx.Value(runThreadProfileKey{}).(string)
	return profile
}

// resolveWatchRoutineProfile fills an agent delivery's profile from the run's
// thread when the delivery names neither a thread nor an agent, and checks
// that a named agent is one the owner can see.
func (s *graphjinService) resolveWatchRoutineProfile(ctx context.Context, deliveryJSON string) (string, error) {
	cfg, enabled, err := parseWatchDeliveryConfig(deliveryJSON)
	if err != nil || !enabled || cfg.Kind != "agent" || cfg.Agent.ThreadID != "" {
		return deliveryJSON, err
	}
	profile := cfg.Agent.Profile
	if profile == "" {
		if profile = runThreadProfile(ctx); profile == "" {
			return deliveryJSON, nil
		}
		m := mapFromAny(parseJSONValue(deliveryJSON))
		if nested := mapFromAny(m["agent"]); nested != nil {
			nested["profile"] = profile
		} else {
			m["profile"] = profile
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return "", err
		}
		deliveryJSON = string(raw)
	}
	row, err := s.visibleProfileRow(ctx, profile)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", fmt.Errorf("agent delivery profile %s not found", profile)
	}
	return deliveryJSON, nil
}
