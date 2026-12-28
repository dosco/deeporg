package serv

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
)

// One current choice per task or recurring agent delivery. Keep the
// publication reference and a fingerprint, never a query, result or JWT.
type workMetric struct {
	ID       string `json:"id"`
	Pin      string `json:"pin,omitempty"`
	Name     string `json:"name,omitempty"`
	Team     string `json:"team,omitempty"` // Empty means organization.
	Revision string `json:"revision,omitempty"`
	Formula  string `json:"formula,omitempty"`
	Failed   bool   `json:"failed,omitempty"`
	version  string
}

const taskMetricPrefix = "binding_task_"
const routineMetricPrefix = "binding_routine_"

func workMetricID(task, watch string) string {
	if watch != "" {
		return routineMetricPrefix + watch
	}
	if task != "" {
		return taskMetricPrefix + task
	}
	return ""
}

func workMetricScope(owner, account, ns string) string {
	return reviewKey("work_metric", owner, account, ns)
}

func (s *graphjinService) workMetrics(ctx context.Context, scope, id string) ([]workMetric, error) {
	filter := gql.Eq("owner_scope", scope)
	if id != "" {
		filter = gql.Eq("id", reviewKey(id))
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("work_metrics", "id owner_scope version document").Where(filter))
	if err != nil {
		return nil, err
	}
	var links []workMetric
	for _, row := range rows {
		var m workMetric
		if stringMapValue(row, "owner_scope") != scope {
			return nil, errReviewAccess
		}
		if err := json.Unmarshal([]byte(jsonMapString(row, "document")), &m); err != nil {
			return nil, err
		}
		m.version = stringMapValue(row, "version")
		if m.version == "" || m.ID == "" || reviewKey(m.ID) != stringMapValue(row, "id") || (id != "" && id != m.ID) {
			return nil, errReviewStale
		}
		links = append(links, m)
	}
	return links, nil
}

func (s *graphjinService) workMetric(ctx context.Context, scope, id string) (workMetric, error) {
	if id == "" {
		return workMetric{}, nil
	}
	rows, err := s.workMetrics(ctx, scope, id)
	if err != nil {
		return workMetric{}, err
	}
	if len(rows) == 0 {
		return workMetric{ID: id}, nil
	}
	return rows[0], nil
}

func (s *graphjinService) saveWorkMetric(ctx context.Context, scope string, m *workMetric) error {
	db, kind, _, ok := s.artifactDB()
	if !ok || s.conf().artifactSourceReadOnly() {
		return errReviewAccess
	}
	doc, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key, version := reviewKey(m.ID), taskRandomHex()
	if m.version == "" {
		if err = s.insertStoreRow(ctx, "work_metrics", map[string]any{
			"id": key, "owner_scope": scope, "version": version, "document": string(doc),
		}); err != nil {
			if current, e := s.workMetric(ctx, scope, m.ID); e == nil && current.version != "" {
				return errReviewStale
			}
			return err
		}
	} else {
		q := `mutation { work_metrics(
    where: {id: {eq: $v3}, owner_scope: {eq: $v4}, version: {eq: $v5}},
    update: {version: $v1, document: $v2}
  ) { affected_rows } }`
		res, err := s.internalStoreExec(ctx, db, kind, q, version, string(doc), key, scope, m.version)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errReviewStale
		}
	}
	m.version = version
	return nil
}

// The application's own version check protects the goal, schedule, prompt
// and identity. Changing any of these requires a new explicit choice.
type metricJob struct {
	title, pin, task, watch string
	row                     map[string]any
	routineCtx              context.Context
}

func workMetricExecutor(ctx context.Context) string {
	user, _ := artifactUserID(ctx)
	return reviewKey(user, workAccountID(ctx), runtimeRoleClass(ctx))
}

func (s *graphjinService) metricJob(ctx context.Context, owner, account, id string) (metricJob, error) {
	var j metricJob
	switch {
	case strings.HasPrefix(id, taskMetricPrefix):
		j.task = strings.TrimPrefix(id, taskMetricPrefix)
		if j.task == "" || !s.tasksEnabled() {
			return j, errReviewAccess
		}
		row, err := s.internalTaskStoreRow(ctx, j.task)
		if err != nil {
			return j, err
		}
		j.title = stringMapValue(row, "goal")
		j.pin = taskReviewPin(row, owner, account)
		j.row = row
	case strings.HasPrefix(id, routineMetricPrefix):
		j.watch = strings.TrimPrefix(id, routineMetricPrefix)
		if j.watch == "" || !s.watchesEnabled() {
			return j, errReviewAccess
		}
		row, err := s.internalWatchStoreRow(ctx, j.watch)
		if err != nil {
			return j, err
		}
		if !matchesThreadOwner(row, owner, account) {
			return j, errReviewAccess
		}
		if metric, ok := parseWatchMetricJSON(jsonMapString(row, "metric_json")); ok && metric.Op == watchMetricReport {
			return j, errReviewAccess
		}
		cfg, _, err := parseWatchDeliveryConfig(jsonMapString(row, "delivery_json"))
		if err != nil || cfg.Kind != "agent" || cfg.Agent.Once {
			return j, errReviewAccess
		}
		j.title = stringMapValue(row, "name")
		def := watchRuntimeDefinition{ID: j.watch, OwnerID: owner, OwnerRole: stringMapValue(row, "owner_role"), AccountID: account}
		j.routineCtx = s.watchOwnerContext(ctx, def)
		// The same profile ID can change its instructions or switch from
		// owner to service execution without editing the watch.
		var profile string
		if cfg.Agent.Profile != "" {
			instructions := s.requestProfile(j.routineCtx, map[string]any{"profile": cfg.Agent.Profile})
			profile = mustMarshalString(instructions)
			if runAs := s.routineServiceIdentity(j.routineCtx, def, cfg.Agent); runAs != nil {
				j.routineCtx = runAs(j.routineCtx)
			}
		}
		j.pin = reviewKey(watchReviewPin(row, stringMapValue(row, "task_id")), profile, workMetricExecutor(j.routineCtx))
		j.row = row
	default:
		return j, errReviewAccess
	}
	if j.pin == "" {
		return j, errReviewAccess
	}
	return j, nil
}
