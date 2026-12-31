package serv

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

const (
	dependencyWatchInterval = 5 * time.Second
	dependencyWatchMaxHints = 256
)

type dependencyWatchPilot struct {
	watchID string
	mu      sync.Mutex
	pending dependencyWriteHints
}

type dependencyWriteHints struct {
	tables map[[2]string]struct{}
	all    bool
}

func newDependencyWatchPilot(id string) *dependencyWatchPilot {
	if id = strings.TrimSpace(id); id == "" {
		return nil
	}
	return &dependencyWatchPilot{watchID: id}
}

func (p *dependencyWatchPilot) note(refs []core.RowRef) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ref := range refs {
		if p.pending.all {
			break
		}
		if ref.Kind != core.CacheKindTable || ref.Scope == "" || ref.Table == "" {
			continue
		}
		if p.pending.tables == nil {
			p.pending.tables = make(map[[2]string]struct{})
		}
		key := dependencyTableKey(ref.Scope, ref.Table)
		p.pending.tables[key] = struct{}{}
		if len(p.pending.tables) > dependencyWatchMaxHints {
			p.pending = dependencyWriteHints{all: true}
		}
	}
}

func dependencyTableKey(source, table string) [2]string {
	return [2]string{strings.ToLower(source), strings.ToLower(table)}
}

func (p *dependencyWatchPilot) take() dependencyWriteHints {
	p.mu.Lock()
	defer p.mu.Unlock()
	hints := p.pending
	p.pending = dependencyWriteHints{}
	return hints
}

func (h dependencyWriteHints) affects(plan core.QueryDependencyPlan) bool {
	if h.all {
		return true
	}
	for _, d := range plan.Tables {
		if _, ok := h.tables[dependencyTableKey(d.Source, d.Table)]; ok {
			return true
		}
	}
	return false
}

func (s *graphjinService) startDependencyWatchPilot(parent context.Context) {
	pilot := s.liveService().dependencyPilot
	if pilot == nil || !s.watchesEnabled() || !strings.EqualFold(s.conf().Core.EffectiveWatchesConfig().Runner, "all") {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.addCloseFn(cancel)
	s.revisionConsumerWG.Add(1)
	go func() {
		defer s.revisionConsumerWG.Done()
		ticker := time.NewTicker(dependencyWatchInterval)
		defer ticker.Stop()
		for {
			attempt, cancel := context.WithTimeout(ctx, watchValidationProbeTimeout)
			err := s.refreshDependencyWatch(attempt, pilot, time.Now().UTC())
			cancel()
			if err != nil && ctx.Err() == nil && s.log != nil {
				s.log.Warn("Dependency watch observation failed")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// refreshDependencyWatch measures one selected watch after a matching write.
// It records only whether the measurement would have crossed a threshold.
// The schedule owns the watch's real state, clock and deliveries.
func (s *graphjinService) refreshDependencyWatch(ctx context.Context, pilot *dependencyWatchPilot, now time.Time) error {
	hints := pilot.take()
	s.runtimeSwapMu.RLock()
	defer s.runtimeSwapMu.RUnlock()
	ctx = core.WithoutDataCache(ctx)
	gj := s.gj()
	if gj == nil || !s.watchesEnabled() {
		return nil
	}
	row, err := s.internalWatchStoreRow(ctx, pilot.watchID)
	if err != nil || !watchRowRunnable(row) {
		return err
	}
	metric, metered := parseWatchMetricJSON(jsonMapString(row, "metric_json"))
	cron := stringMapValue(row, "schedule_cron")
	if !metered || metric.Op == watchMetricReport || cron == "" || watchLifecycle(stringMapValue(row, "lifecycle")) != "durable" {
		return nil
	}
	schedule, err := parseWatchSchedule(cron, stringMapValue(row, "schedule_tz"))
	if err != nil {
		return err
	}
	def := watchScheduleDefinition(s, row)
	work := metricWatchDependencyWork(row)
	work.role = def.OwnerRole
	if !s.backgroundWorkspaceMember(ctx, work.owner, work.account, work.role) {
		return nil
	}
	ownerCtx := s.watchOwnerContext(ctx, def)
	scope, ok := s.dependencyScopeRevision(ownerCtx, work)
	if !ok || ownerCtx.Err() != nil || !core.SourceAccessStillCurrent(ownerCtx) {
		return nil
	}
	catalog := s.dependencyCatalogRevision((&mcpServer{service: s}).currentConfigCatalogRevision(ctx))
	indexed, err := s.dependencyIndexRow(ctx, work)
	if err != nil {
		return err
	}
	plan, current := currentDependencyPlan(indexed, work, scope, catalog)
	if !current {
		ownerCtx, err = s.watchOperatingContext(ownerCtx, !metric.grouped())
		if err != nil {
			return err
		}
		vars, err := watchMetricVariables(ownerCtx, def.VariablesJSON, now, schedule.location())
		if err != nil {
			return err
		}
		plan, err = gj.PlanQueryDependencies(ownerCtx, def.Query, vars, nil)
		if err != nil {
			plan = core.QueryDependencyPlan{Incomplete: true}
		}
		if !core.SourceAccessStillCurrent(ownerCtx) {
			return nil
		}
		if err := s.saveDependencyPlan(ctx, work, scope, catalog, plan); err != nil {
			return err
		}
	}
	if plan.Incomplete || len(plan.Tables) == 0 || !hints.affects(plan) {
		return nil
	}

	_, crossings, err := s.evaluateWatchMetricTick(ownerCtx, row, def, metric, schedule, now)
	if err != nil || !core.SourceAccessStillCurrent(ownerCtx) {
		return err
	}
	latest, err := s.internalWatchStoreRow(ctx, work.id)
	if err != nil || !watchRowRunnable(latest) {
		return err
	}
	fresh := metricWatchDependencyWork(latest)
	fresh.role = s.trustedWatchRunnerRole(fresh.role)
	if fresh != work || !core.SourceAccessStillCurrent(ownerCtx) {
		return nil
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return nil
	}
	_, err = s.internalStoreExec(ctx, db, kind, dependencyIndexProbe,
		work.key(), work.definition, scope, catalog, now.Format(time.RFC3339Nano), len(crossings) != 0)
	return err
}
