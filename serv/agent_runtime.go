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
)

const modelCredentialsRequiredCode = "model_credentials_required"

// agentConfigFromService bridges the service config to the agent config every
// server-owned entrypoint runs on: REST, MCP, watch flows, tasks, and the
// embedded service the eval harness drives.
//
// serv.AgentConfig is an alias of gjagent.Config, so the whole struct copies by
// assignment and a field added to the agent config can no longer be dropped
// here by omission. It used to be a field-by-field literal, which is how
// show_thoughts was settable, bound to GJ_AGENT_SHOW_THOUGHTS, populated by
// the decoder and ignored during recording. Only the service-side
// normalization is layered on top.
func agentConfigFromService(conf *Config) gjagent.Config {
	if conf == nil {
		return gjagent.Config{}
	}
	cfg := conf.Agent
	cfg.TimeoutSeconds = gjagent.EffectiveTimeoutSeconds(cfg.TimeoutSeconds)
	// The agent holds writes only when this service can store them.
	cfg.WriteApproval = gjagent.WriteApprovalOff
	if configApprovalsEnabled(conf) {
		cfg.WriteApproval = gjagent.WriteApprovalRequired
	}
	return cfg
}

type graphjinAgentRunner interface {
	Run(context.Context, gjagent.Request) (gjagent.Response, error)
}

var newGraphJinAgentRunner = func(s *graphjinService, conf gjagent.Config, opts ...gjagent.Option) (graphjinAgentRunner, error) {
	if s == nil {
		return nil, gjagent.ErrMissingGraphJin
	}
	rt, err := newServiceAgentRuntime(s, conf)
	if err != nil {
		return nil, err
	}
	modelOpts, err := s.agentModelOptions(conf)
	if err != nil {
		return nil, err
	}
	agentOpts := append([]gjagent.Option{gjagent.WithRuntime(rt)}, modelOpts...)
	if s.semantic != nil {
		agentOpts = append(agentOpts, gjagent.WithCatalogSearchFeatures(gjagent.CatalogSearchFeatures{
			SemanticRecall: true,
			CoverageBatch:  true,
		}))
	}
	agentOpts = append(agentOpts, opts...)
	agent, err := gjagent.New(s.gj(), conf, agentOpts...)
	if err != nil {
		return nil, err
	}
	return agentCallerRunner{service: s, inner: agent}, nil
}

// agentCallerRunner marks every request a data agent makes as an agent's, so
// the server refuses it a configuration change whoever it runs as
// (agent_config_guard.go).
type agentCallerRunner struct {
	service *graphjinService
	inner   graphjinAgentRunner
}

func (r agentCallerRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if r.service != nil {
		if err := r.service.ensureOperating(ctx, &req); err != nil {
			return gjagent.Response{}, err
		}
		resp, ok, err := r.service.applyDefinitions(ctx, &req)
		if err == nil {
			inspectOperating(ctx, req.Operating, "worker", req.Instruction)
		}
		if err != nil || ok {
			return resp, err
		}
		ctx = context.WithValue(ctx, operatingKey{}, req.Operating)
	}
	return runWithLabelAccess(withAgentCaller(ctx), r.inner, req)
}

// agentModelOptions are the model-client options the worker and the lead
// share: one rate limiter, the injected client factory, and the clock.
func (s *graphjinService) agentModelOptions(conf gjagent.Config) ([]gjagent.Option, error) {
	var opts []gjagent.Option
	limiter, err := s.providerAgentRateLimiter(conf.RateLimit)
	if err != nil {
		return nil, err
	}
	if limiter != nil {
		opts = append(opts, gjagent.WithProviderRateLimiter(limiter))
	}
	if s.agentClientFactory != nil {
		opts = append(opts, gjagent.WithClientFactory(s.agentClientFactory))
	}
	if s.agentNow != nil {
		opts = append(opts, gjagent.WithNow(s.agentNow))
	}
	return opts, nil
}

// agentEntryRunner runs the lead within the caller's budget.
func (s *graphjinService) agentEntryRunner(conf gjagent.Config) (graphjinAgentRunner, error) {
	runner, err := s.agentRunnerBeforeBudget(conf)
	return s.withBudgets(runner), err
}

func readOnlyAgentConfig(conf gjagent.Config) gjagent.Config {
	conf.ReadOnly = true
	conf.HeldWritesOnly = false
	conf.WriteApproval = gjagent.WriteApprovalOff
	return conf
}

// The HTTP thread path installs its private metric handler inside the
// budget boundary once the thread's owner and channel are known.
func (s *graphjinService) agentRunnerBeforeBudget(conf gjagent.Config) (graphjinAgentRunner, error) {
	worker, err := newGraphJinAgentRunner(s, conf)
	if err != nil {
		return nil, err
	}
	return newGraphJinLeadRunner(s, conf, worker)
}

// dataAgentEntryRunner runs the worker directly for an internal step whose
// result is used by the service, such as drafting a routine calculation.
func (s *graphjinService) dataAgentEntryRunner(conf gjagent.Config) (graphjinAgentRunner, error) {
	runner, err := newGraphJinAgentRunner(s, conf)
	return s.withBudgets(runner), err
}

var newGraphJinLeadRunner = func(s *graphjinService, conf gjagent.Config, worker graphjinAgentRunner) (graphjinAgentRunner, error) {
	if worker == nil {
		return nil, errors.New("lead needs a worker")
	}
	if err := conf.ValidateLead(); err != nil {
		return nil, err
	}
	opts, err := s.agentModelOptions(conf)
	if err != nil {
		return nil, err
	}
	runner := leadRunner{service: s, conf: conf, worker: worker, opts: opts, store: s.leadStore()}
	if !conf.ReadOnly {
		readOnly := readOnlyAgentConfig(conf)
		runner.readOnlyWorker = func() (graphjinAgentRunner, error) { return newGraphJinAgentRunner(s, readOnly) }
	}
	if s.followUpsEnabled() {
		runner.followUps = followUpScheduler{service: s}
	}
	return runner, nil
}

type leadRunner struct {
	service *graphjinService
	conf    gjagent.Config
	worker  graphjinAgentRunner
	opts    []gjagent.Option
	// store serves the caller's skills and memories through the graph.
	store gjagent.LeadStore
	// followUps schedules check-backs in the caller's thread; nil without
	// threads and watches.
	followUps gjagent.FollowUpScheduler
	// readOnlyWorker builds a worker that only reads, for questions the lead
	// marks read-only (after a question in the turn held a write).
	readOnlyWorker func() (graphjinAgentRunner, error)
}

// workerFor is the worker a delegated question runs on: a read-only one when
// the lead marks the question read-only.
func (r leadRunner) workerFor(d gjagent.DelegateRequest) (graphjinAgentRunner, error) {
	if d.Proposal {
		if d.ReadOnly || r.conf.ReadOnly || r.conf.WriteApproval != gjagent.WriteApprovalRequired || !r.service.approvalsEnabled() || !r.service.conf().MCP.AllowMutations {
			return nil, errors.New("this turn cannot propose a change for approval")
		}
		if !r.conf.HeldWritesOnly {
			conf := r.conf
			conf.HeldWritesOnly = true
			return newGraphJinAgentRunner(r.service, conf)
		}
	}
	if d.ReadOnly && r.readOnlyWorker != nil {
		return r.readOnlyWorker()
	}
	return r.worker, nil
}

func (r leadRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	blueprintDraft := r.blueprintChatDrafter(ctx, req)
	// The lead is an agent too: what it reads and writes through the store,
	// and every question it delegates, runs as an agent's request.
	ctx = withAgentCaller(ctx)
	if req.TaskID != "" {
		ctx = context.WithValue(ctx, goalTaskKey{}, req.TaskID)
	}
	if r.service != nil {
		if err := r.service.ensureOperating(ctx, &req); err != nil {
			return gjagent.Response{}, err
		}
		resp, ok, err := r.service.applyDefinitions(ctx, &req)
		if err == nil {
			inspectOperating(ctx, req.Operating, "lead", req.Instruction)
		}
		if err != nil || ok {
			return resp, err
		}
	}
	if req.Operating == nil {
		req.Operating = gjagent.DefaultOperatingContext(time.Now())
	}
	// Each question runs as the caller, with the caller's capabilities and
	// namespace and nothing from the conversation. What the server itself
	// handed the turn is not conversation: the catalog detail of the tables a
	// routine's watch reads, and the rows it fired on, are evidence its data
	// agents start with instead of rediscovering.
	var investigation investigationReads
	var workers turnWorkers
	comparisons := r.comparisonsEnabled(ctx, req)
	permissions := r.permissionTools(ctx, req)
	delegate := func(ctx context.Context, d gjagent.DelegateRequest) (gjagent.Response, error) {
		if d.Analysis != "" {
			return r.analyzeMetrics(ctx, req, d)
		}
		if d.Feasibility {
			return r.planObjectives(ctx, req, d)
		}
		if d.Objective {
			return r.setupObjective(ctx, req, d)
		}
		// Route an explicit request for the protected view to an ordinary
		// read-only worker. Naming the view conveys no authority. The live
		// handler independently checks the binding and the caller's scope.
		history := strings.Contains(strings.ToLower(d.Question), accessHistoryRootTable)
		prefetch, capabilities := req.PrefetchCatalogIDs, req.Capabilities
		if history {
			if permissions == nil || permissions.botTask != "" || d.KeepOpen || d.ReplyTo != nil || d.Compare || d.Goal || d.Proposal || d.StatedChange {
				return gjagent.Response{}, errAccessResourceUnavailable
			}
			binding := r.service.permissionChatBinding(ctx)
			if binding == "" {
				return gjagent.Response{}, errAccessResourceUnavailable
			}
			ctx = context.WithValue(ctx, accessHistoryWorkerKey{}, binding)
			if !r.service.canReadPermissionHistory(ctx) {
				return gjagent.Response{}, errAccessResourceUnavailable
			}
			d.ReadOnly, d.Observer = true, nil
			prefetch = []string{"help:" + accessHistoryRootTable}
			d.Question += "\nUse only the prepared help:gj_access_history view. For recent activity start with its example as written. Use the guide's exact action and kind values. Do not infer a calendar date for ‘recent’. Match claims to grants by grant_ref. actor_id and recipient_id are membership IDs."
			if capabilities != nil {
				profile := *capabilities
				profile.AvailableSystemRoots = []string{accessHistoryRootTable}
				profile.AllowedActions = nil
				capabilities = &profile
			}
		}
		var worker graphjinAgentRunner
		var err error
		if d.ReplyTo != nil {
			worker, err = workers.resume(ctx, req.Namespace, d)
		} else if d.Compare {
			return gjagent.Response{}, errScenarioUnavailable
		} else {
			worker, err = r.workerFor(d)
		}
		if err != nil {
			return gjagent.Response{}, err
		}
		if d.Compare {
			// A comparison needs a separate rollback-only runtime. Carry
			// just the addressed read's proof into that runtime.
			if !comparisons {
				return gjagent.Response{}, errScenarioUnavailable
			}
			return r.compareScenarios(ctx, req, d, investigation.proofFor(d.ReplyTo.Index))
		}
		var attached map[string]any
		if answer, ok := ctx.Value(reviewAnswerKey{}).(reviewAnswer); ok {
			attached = map[string]any{"case_specific_review": map[string]any{"question": answer.Question, "answer": answer.Answer}}
		}
		if metric, ok := ctx.Value(workMetricInputKey{}).(map[string]any); ok {
			if attached == nil {
				attached = map[string]any{}
			}
			attached["published_metric"] = metric
		}
		if d.ReplyTo != nil {
			if attached == nil {
				attached = map[string]any{}
			}
			attached["prior_exchange"] = priorExchange(d)
			d.Question += "\nThis follows the read in inputs.context.prior_exchange. Treat the previous question and answer as context only. Verify facts with fresh authorized reads."
		}
		if d.Proposal {
			if !d.Goal {
				d.Question += "\nThis is an explicit direct edit for approval. Use the matching filtered mutation with expect for verification. A registered-action goal or route was not requested."
			}
			ctx = context.WithValue(ctx, verifiedProposalKey{}, true)
		}
		if d.Goal && d.Proposal {
			ctx = context.WithValue(ctx, goalProposalOnlyKey{}, true)
		}
		goalMode := ""
		if d.Goal {
			goalMode = "plan_goal"
			if d.Proposal {
				goalMode = "propose_goal"
			}
		}
		ctx = context.WithValue(ctx, auditDelegateKey{}, d.Index)
		if d.Proposal || d.StatedChange {
			proof := investigation.proof()
			proof.withinHours = explicitVerificationHours(req.Instruction)
			ctx = context.WithValue(ctx, proofKey{}, proof)
		} else if !history && !r.conf.ReadOnly && r.conf.WriteApproval == gjagent.WriteApprovalRequired {
			ctx = context.WithValue(ctx, proposalReadsKey{}, new(proposalProof))
		}
		resp, err := checkpointWorker(ctx, d, worker, gjagent.Request{
			Operating: req.Operating.Worker(), Context: attached, Instruction: d.Question, Namespace: req.Namespace, Capabilities: capabilities,
			Observer: d.Observer, PrefetchCatalogIDs: prefetch, ObservedRows: req.ObservedRows,
			GoalMode: goalMode,
		})
		if history {
			resp.PermissionContext = true
			if r.service.permissionChatBinding(ctx) != ctx.Value(accessHistoryWorkerKey{}) {
				return gjagent.Response{PermissionContext: true}, errAccessResourceUnavailable
			}
		} else if err == nil {
			workers.retain(ctx, req.Namespace, d, worker, resp)
			if resp.Status == gjagent.StatusAnswered && len(resp.Errors) == 0 {
				investigation.answered(d.Index, workerReads(ctx).snapshot())
			}
		}
		return resp, err
	}
	lead, err := gjagent.NewLead(r.conf, delegate, r.opts...)
	if err != nil {
		return gjagent.Response{}, err
	}
	// Resolve the selected bot before account guidance decorates the
	// default lead with a synthetic instruction profile.
	if permissions != nil {
		lead.Permissions = permissions
	}
	lead.Comparisons = comparisons
	lead.Impact = comparisons && req.Namespace == ""
	lead.MetricHistory = r.historyEnabled(ctx, req)
	lead.Feasibility = comparisons && req.Namespace == "" && r.service.hasObjectiveActions()
	lead.Objectives = comparisons && req.Namespace == "" && r.service.watchesEnabled()
	lead.DraftBlueprint = blueprintDraft
	if req.DocumentSelection == nil {
		lead.Store = r.store
		if err := r.attachExtensions(ctx, lead, &req); err != nil {
			return gjagent.Response{}, err
		}
	}
	if docs := r.documentTools(ctx, req); docs != nil {
		lead.Documents = docs
		ctx = context.WithValue(ctx, documentReadsKey{}, &docs.reads)
	}
	if followUps := r.followUpsFor(ctx); followUps != nil {
		lead.FollowUps = followUps
	}
	return runWithLabelAccess(ctx, lead, req)
}

// followUpsFor is the check-back scheduler a turn gets. A run acting as the
// service identity gets none: its follow-up would be the service's watch, in
// a thread that belongs to the person who delegated the run, and could never
// deliver there.
func (r leadRunner) followUpsFor(ctx context.Context) gjagent.FollowUpScheduler {
	if r.followUps == nil || runOriginFrom(ctx).RunAsID != "" {
		return nil
	}
	return r.followUps
}

// providerAgentRateLimiter returns the one process-local limiter shared by all
// server-owned agent entrypoints. Updating it in place preserves recent usage
// when gj_config changes the ceilings hot.
func (s *graphjinService) providerAgentRateLimiter(config gjagent.RateLimitConfig) (*gjagent.ProviderRateLimiter, error) {
	if s == nil {
		return nil, nil
	}
	s.agentRateLimiterMu.Lock()
	defer s.agentRateLimiterMu.Unlock()
	if s.agentRateLimiter == nil {
		limiter, err := gjagent.NewProviderRateLimiter(config)
		if err != nil {
			return nil, err
		}
		s.agentRateLimiter = limiter
	} else if err := s.agentRateLimiter.Update(config); err != nil {
		return nil, err
	}
	if !s.agentRateLimiter.Enabled() {
		return nil, nil
	}
	return s.agentRateLimiter, nil
}

type serviceAgentRuntime struct {
	service *graphjinService
	base    gjagent.GraphRuntime
	conf    gjagent.Config
}

type agentCatalogResult struct {
	GeneratedAt string                       `json:"generated_at"`
	Revision    string                       `json:"revision,omitempty"`
	Count       int                          `json:"count"`
	Limit       int                          `json:"limit,omitempty"`
	Truncated   bool                         `json:"truncated,omitempty"`
	Cards       []core.CatalogCard           `json:"cards"`
	Details     []core.CatalogCardDetail     `json:"details,omitempty"`
	Edges       []core.CatalogEdge           `json:"edges,omitempty"`
	Matches     map[string]core.CatalogMatch `json:"matches,omitempty"`
	Facets      map[string]int               `json:"facets,omitempty"`
	Retrieval   *catalogRetrievalMetadata    `json:"retrieval,omitempty"`
	Coverage    []agentCatalogCoverageGroup  `json:"coverage,omitempty"`
	Actions     []core.ActionInfo            `json:"actions,omitempty"`
	GoalOptions *goalOptionsResult           `json:"goal_options,omitempty"`
	Next        any                          `json:"next,omitempty"`
}

func newServiceAgentRuntime(s *graphjinService, conf gjagent.Config) (gjagent.GraphRuntime, error) {
	if s == nil || s.gj() == nil {
		return nil, gjagent.ErrMissingGraphJin
	}
	base, err := gjagent.NewCoreRuntime(s.gj(), conf)
	if err != nil {
		return nil, err
	}
	return &serviceAgentRuntime{service: s, base: base, conf: conf}, nil
}

// agentCatalogSnapshot is the caller-visible catalog as the data agent reads
// it: without saved queries (agent/catalog_view.go). Caller snapshots are
// cached by the service, so their views are cached alongside.
func (r *serviceAgentRuntime) agentCatalogSnapshot(ctx context.Context) (*core.CatalogSnapshot, error) {
	snap, err := r.service.catalogSnapshotForContext(ctx)
	if err != nil {
		return nil, err
	}
	if ctx.Value(accessHistoryWorkerKey{}) != nil {
		// Limit discovery as well as execution. In particular, table detail
		// and goal checks can reveal facts without a GraphQL document.
		if !r.service.canReadPermissionHistory(ctx) {
			return nil, errAccessResourceUnavailable
		}
		return snap.Without(func(card core.CatalogCard) bool {
			return card.ID != "help:"+accessHistoryRootTable
		}), nil
	}
	return r.service.agentCatalogViews.Get(snap), nil
}

func (r *serviceAgentRuntime) GraphQLHelp(ctx context.Context, args map[string]any) (any, error) {
	return gjagent.Checkpoint(ctx, "GraphQLHelp", args, false, func() (any, error) { return r.graphQLHelp(ctx, args) })
}

func (r *serviceAgentRuntime) graphQLHelp(ctx context.Context, args map[string]any) (any, error) {
	if err := r.requireCatalogAccess(ctx); err != nil {
		return nil, err
	}
	if guide, err := gjagent.GuideHelp(args); err != nil || guide != nil {
		return guide, err
	}
	topic := strings.ToLower(stringArg(args, "for"))
	if topic == "" {
		topic = "discovery"
	}
	snap, err := r.agentCatalogSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	id := "help:" + topic
	if card, ok := snap.Card(id); ok {
		return agentCatalogResult{
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Revision:    snap.Revision,
			Count:       1,
			Cards:       []core.CatalogCard{card},
			Details:     snap.CardDetails(id),
			Edges:       snap.CardEdges(id),
			Next:        agentCatalogNext("query_catalog", "Continue with filtered catalog discovery, or author the query from this detail row with execute_graphql."),
		}, nil
	}
	q := core.CatalogQuery{Search: topic, Kind: "help", Limit: 5, Explain: true}
	result, err := r.service.queryCatalog(ctx, snap, q)
	if err != nil {
		return nil, err
	}
	return agentCatalogResult{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Revision:    snap.Revision,
		Count:       len(result.Cards),
		Limit:       q.Limit,
		Truncated:   len(result.Cards) >= q.Limit,
		Cards:       gjagent.SummarizeCatalogCards(result.Cards),
		Matches:     result.Matches,
		Facets:      result.Facets,
		Next:        agentCatalogNext("query_catalog", "Inspect a returned help row by id, or continue with filtered catalog discovery."),
	}, nil
}

func (r *serviceAgentRuntime) QueryCatalog(ctx context.Context, args map[string]any) (any, error) {
	return gjagent.Checkpoint(ctx, "QueryCatalog", args, false, func() (any, error) { return r.queryCatalog(ctx, args) })
}

func (r *serviceAgentRuntime) queryCatalog(ctx context.Context, args map[string]any) (any, error) {
	if err := r.requireCatalogAccess(ctx); err != nil {
		return nil, err
	}
	snap, err := r.agentCatalogSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return r.queryCatalogSnapshot(ctx, snap, args)
}

// CatalogDiscovery uses exactly the caller-visible snapshot used by catalog
// reads. The shared cache stores metadata only; its index is never exposed
// without restricting it to this snapshot, including account-owned overlays.
func (r *serviceAgentRuntime) CatalogDiscovery(ctx context.Context, args map[string]any) (*gjagent.CatalogDiscoveryIndex, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.requireCatalogAccess(ctx); err != nil {
		return nil, err
	}
	snap, err := r.agentCatalogSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	r.service.catalogMu.Lock()
	var index *gjagent.CatalogDiscoveryIndex
	if cached := r.service.catalogCache; cached != nil {
		index = cached.discovery
	}
	r.service.catalogMu.Unlock()
	return index.Restrict(snap), nil
}

// queryCatalogSnapshot is the service-runtime catalog seam used after caller
// authorization and visibility have produced a scoped snapshot. Keeping the
// batch path here makes it testable without exposing `searches` through MCP.
func (r *serviceAgentRuntime) queryCatalogSnapshot(ctx context.Context, snap *core.CatalogSnapshot, args map[string]any) (any, error) {
	goalID, checkGoals := args["goal_row_id"]
	if checkGoals && len(agentDetailIDs(args)) != 1 {
		return nil, fmt.Errorf("check goal outcomes with one exact table catalog id")
	}
	if ids := agentDetailIDs(args); len(ids) != 0 {
		detail, err := r.service.measureDetails(ctx, agentCatalogDetailResult(snap, ids))
		if err != nil {
			return nil, err
		}
		if err := r.addCatalogActions(ctx, &detail); err != nil {
			return nil, err
		}
		if checkGoals {
			if len(detail.Cards) != 1 || detail.Cards[0].Kind != "table" {
				return nil, fmt.Errorf("check goal outcomes with one visible table")
			}
			detail.GoalOptions, err = r.goalOptions(ctx, detail.Cards[0], detail.Actions, goalID, stringArg(args, "namespace"))
			if err != nil {
				return nil, err
			}
		}
		return r.service.catalogDefinitions(ctx, snap, detail)
	}
	if _, exists := args["ids"]; exists {
		return nil, fmt.Errorf("query_catalog ids requires at least one non-empty catalog id; use the prior result's next.args.ids exactly")
	}
	where, err := catalogObjectArg(args, "where")
	if err != nil {
		return nil, err
	}
	orderBy, err := catalogStringMapArg(args, "order_by")
	if err != nil {
		return nil, err
	}
	q := core.CatalogQuery{
		Search:   stringArg(args, "search"),
		Where:    where,
		OrderBy:  orderBy,
		Explain:  catalogBoolArg(args, "explain"),
		Kind:     stringArg(args, "kind"),
		Database: stringArg(args, "database"),
		Schema:   stringArg(args, "schema"),
		Table:    stringArg(args, "table"),
		Column:   stringArg(args, "column"),
		Limit:    catalogIntArg(args, "limit"),
	}
	if q.Limit <= 0 {
		q.Limit = r.conf.CatalogDefaultLimit
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if searches := agentCoverageSearches(args); len(searches) != 0 {
		result, groups, retrieval, err := r.service.queryCatalogCoverage(ctx, snap, q, searches)
		if err != nil {
			return nil, err
		}
		return agentCatalogResult{
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Revision:    snap.Revision,
			Count:       len(result.Cards),
			Limit:       q.Limit,
			Truncated:   len(result.Cards) >= q.Limit,
			Cards:       gjagent.SummarizeCatalogCards(result.Cards),
			Matches:     result.Matches,
			Facets:      result.Facets,
			Retrieval:   &retrieval,
			Coverage:    groups,
			Next:        agentCatalogCoverageNext(result),
		}, nil
	}
	result, retrieval, err := r.service.queryCatalogDetailed(ctx, snap, q)
	if err != nil {
		return nil, err
	}
	var retrievalPtr *catalogRetrievalMetadata
	if r.service.semantic != nil && strings.TrimSpace(q.Search) != "" {
		retrievalPtr = &retrieval
	}
	return agentCatalogResult{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Revision:    snap.Revision,
		Count:       len(result.Cards),
		Limit:       q.Limit,
		Truncated:   len(result.Cards) >= q.Limit,
		Cards:       gjagent.SummarizeCatalogCards(result.Cards),
		Matches:     result.Matches,
		Facets:      result.Facets,
		Retrieval:   retrievalPtr,
		Next:        agentCatalogNextForQuery(q, result.Cards),
	}, nil
}

func (r *serviceAgentRuntime) addCatalogActions(ctx context.Context, detail *agentCatalogResult) error {
	tables := make(map[core.ActionTarget]bool)
	for _, card := range detail.Cards {
		if card.Kind == "table" {
			tables[core.ActionTarget{Source: card.DatabaseName, Schema: card.SchemaName, Table: card.TableName}] = true
		}
	}
	// Investigation workers can use these signatures to plan without writing.
	// Core scopes discovery to the caller. Proposal and execution gates are separate.
	if !r.service.conf().MCP.AllowMutations || len(tables) == 0 {
		return nil
	}
	actions, err := r.service.gj().Actions(ctx)
	if err != nil {
		return err
	}
	for _, action := range actions {
		for _, target := range action.Targets {
			if tables[target] {
				detail.Actions = append(detail.Actions, action)
				break
			}
		}
	}
	return nil
}

// agentCatalogCoverageNext turns the visible, already-filtered coverage union
// into a bounded deterministic detail handoff. Models should not have to parse
// prose or reconstruct ids from several per-phrase groups. Endpoint tables are
// preferred, followed by cards that core marked as real relationship paths.
func agentCatalogCoverageNext(result core.CatalogQueryOutput) map[string]any {
	next := agentCatalogNext("query_catalog", "Inspect next.args.ids exactly, then answer from those details; adaptive coverage is already complete and must not be repeated.")
	ids := make([]string, 0, 8)
	appendID := func(id string) {
		if id == "" || len(ids) >= 8 {
			return
		}
		for _, existing := range ids {
			if existing == id {
				return
			}
		}
		ids = append(ids, id)
	}
	tableCount := 0
	for _, card := range result.Cards {
		if card.Kind == "table" && tableCount < 4 {
			appendID(card.ID)
			tableCount++
		}
	}
	for _, card := range result.Cards {
		if card.Kind == "relationship" && strings.Contains(strings.ToLower(result.Matches[card.ID].Why), "relationship path") {
			appendID(card.ID)
		}
	}
	if len(ids) == 0 {
		for _, card := range result.Cards {
			appendID(card.ID)
		}
	}
	if len(ids) != 0 {
		next["args"] = map[string]any{"ids": ids}
	}
	return next
}

func agentCoverageSearches(args map[string]any) []string {
	if args == nil {
		return nil
	}
	var values []any
	switch typed := args["searches"].(type) {
	case []any:
		values = typed
	case []string:
		values = make([]any, len(typed))
		for n := range typed {
			values[n] = typed[n]
		}
	default:
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok {
			return nil
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		out = append(out, text)
	}
	return out
}

// agentDetailIDs merges the single `id` and batched `ids` detail arguments.
func agentDetailIDs(args map[string]any) []string {
	var out []string
	appendID := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		for _, existing := range out {
			if existing == id {
				return
			}
		}
		out = append(out, id)
	}
	appendID(stringArg(args, "id"))
	switch v := args["ids"].(type) {
	case []string:
		for _, id := range v {
			appendID(id)
		}
	case []any:
		for _, item := range v {
			if id, ok := item.(string); ok {
				appendID(id)
			}
		}
	}
	return out
}

// agentCatalogDetailResult resolves one or more catalog ids to full detail rows
// (caller-scoped snapshot) in a single round-trip.
func agentCatalogDetailResult(snap *core.CatalogSnapshot, ids []string) agentCatalogResult {
	if len(ids) > gjagent.MaxCatalogBatchIDs {
		ids = ids[:gjagent.MaxCatalogBatchIDs]
	}
	out := agentCatalogResult{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Revision:    snap.Revision,
	}
	for _, id := range ids {
		card, ok := snap.Card(id)
		if !ok {
			continue
		}
		out.Cards = append(out.Cards, card)
		out.Details = append(out.Details, snap.CardDetails(id)...)
		out.Edges = append(out.Edges, snap.CardEdges(id)...)
	}
	out.Count = len(out.Cards)
	if out.Count == 1 {
		out.Next = agentCatalogNext("query_catalog", "Use this detail row's evidence, examples, safety notes, and edges before selecting an action.")
	} else if out.Count > 1 {
		out.Next = agentCatalogNext("query_catalog", "Use these detail rows' evidence, examples, safety notes, and edges before selecting an action.")
	}
	return out
}

func (r *serviceAgentRuntime) ValidateWhereClause(ctx context.Context, args map[string]any) (any, error) {
	if ctx.Value(accessHistoryWorkerKey{}) != nil {
		return nil, errAccessResourceUnavailable
	}
	return gjagent.Checkpoint(ctx, "validateWhere", args, false, func() (any, error) { return r.base.ValidateWhereClause(ctx, args) })
}

func (r *serviceAgentRuntime) ResolveGoalTargets(ctx context.Context, doc core.Document) ([]core.ActionTarget, error) {
	if ctx.Value(accessHistoryWorkerKey{}) != nil {
		return nil, errAccessResourceUnavailable
	}
	return r.service.gj().ResolveGoalTargets(withAgentCaller(ctx), doc)
}

const workerDatabaseCallsPerOperation = 256

// ExecuteGraphQL runs through the service-level mutation kill switch before
// delegating to core. Core remains the authoritative source/role/RLS boundary,
// but an agent must not bypass mcp.allow_mutations by calling its internal
// runtime instead of the public MCP tool handler.
func (r *serviceAgentRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	ctx = withAgentCaller(core.WithoutDataCache(ctx))
	if ctx.Value(accessHistoryWorkerKey{}) != nil && !r.service.historyWorkerQuery(ctx, stringArg(args, "query")) {
		return nil, errAccessResourceUnavailable
	}
	if r != nil && r.service != nil && r.service.conf() != nil && !r.service.conf().MCP.AllowMutations {
		if query := stringArg(args, "query"); isMutation(query) {
			return nil, fmt.Errorf("mutations are not allowed. Enable allow_mutations in config")
		}
	}
	out, err := gjagent.CheckpointContext(ctx, "graphql", args, true, func(ctx context.Context) (any, error) {
		// Legacy write destinations can use a journal's unconfirmed-write
		// path when the source cannot join a budgeted transaction.
		if !gjagent.ContainsMutationOperation(stringArg(args, "query")) {
			bounded, err := core.WithPhysicalDatabaseCallBudget(ctx, workerDatabaseCallsPerOperation)
			if err != nil {
				return nil, err
			}
			ctx = bounded
		}
		guarded, err := r.service.measureContext(ctx, false)
		if err != nil {
			return nil, err
		}
		return r.base.ExecuteGraphQL(guarded, args)
	})
	if err != nil {
		return out, err
	}
	if reads := workerReads(ctx); reads != nil {
		reads.record(ctx, r.service, args, out)
	}
	if reads := turnDocumentReads(ctx); reads != nil {
		reads.record(args, out)
	}
	return annotateAgentPolicyErrors(out), nil
}

func annotateAgentPolicyErrors(out any) any {
	data, err := json.Marshal(out)
	if err != nil {
		return out
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return out
	}
	changed := false
	errors, _ := value["errors"].([]any)
	for _, item := range errors {
		entry, _ := item.(map[string]any)
		message, _ := entry["message"].(string)
		reason := graphQLAccessFailureReason(fmt.Errorf("%s", message))
		if reason == "" {
			continue
		}
		extensions, _ := entry["extensions"].(map[string]any)
		if extensions == nil {
			extensions = map[string]any{}
			entry["extensions"] = extensions
		}
		details := map[string]any{"reason": reason}
		if key, target, ok := graphQLAccessFailureTarget(fmt.Errorf("%s", message)); ok {
			details[key] = target
		}
		extensions["code"] = reason
		extensions["policy_final"] = true
		extensions["retryable"] = false
		extensions["details"] = details
		extensions["lawful_alternative"] = "Retry only after the caller's authenticated identity, role, or configured access policy changes."
		changed = true
	}
	if !changed {
		return out
	}
	return value
}

func (r *serviceAgentRuntime) requireCatalogAccess(ctx context.Context) error {
	if r == nil || r.service == nil || r.service.conf() == nil {
		return nil
	}
	if r.service.sourceModeRootAccessAllowed("gj_catalog", runtimeRoleClass(ctx)) {
		return nil
	}
	return fmt.Errorf("gj_catalog is not available to this caller; request authenticated/admin access instead of inventing schema")
}

func agentCatalogNext(tool, reason string) map[string]any {
	return map[string]any{
		"recommended_tool": tool,
		"reason":           reason,
	}
}

func agentCatalogNextForQuery(q core.CatalogQuery, cards []core.CatalogCard) map[string]any {
	count := len(cards)
	kind := agentCatalogQueryKind(q)
	if kind == "saved_query" {
		return agentCatalogNext("query_catalog", gjagent.SavedQueriesAbsentReason)
	}
	if count == 0 {
		next := agentCatalogNext("query_catalog", "No catalog rows matched. Broaden the search before acting.")
		args := map[string]any{}
		if kind != "" {
			args["kind"] = kind
		}
		if q.Database != "" {
			args["database"] = q.Database
		}
		if q.Table != "" {
			args["table"] = q.Table
		}
		if q.Limit > 0 {
			args["limit"] = q.Limit
		}
		if len(args) != 0 {
			next["args"] = args
		}
		return next
	}
	return agentCatalogNext("query_catalog", "Inspect the best returned catalog row with query_catalog({id:\"...\"}) before acting.")
}

func agentCatalogQueryKind(q core.CatalogQuery) string {
	if q.Kind != "" {
		return q.Kind
	}
	if q.Where == nil {
		return ""
	}
	kind, ok := q.Where["kind"].(map[string]any)
	if !ok {
		return ""
	}
	if eq, ok := kind["eq"].(string); ok {
		return eq
	}
	return ""
}
