package serv

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type runningBlueprint struct {
	Maximum       int    `json:"maximum,omitempty"`
	Monitoring    bool   `json:"monitoring,omitempty"`
	Task          string `json:"task"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	State         string `json:"state"`
	LocalDigest   string `json:"local_digest,omitempty"`
	SharedVersion string `json:"shared_version,omitempty"`
	Last          string `json:"last,omitempty"`
	Checks        int    `json:"checks,omitempty"`
	Within        int    `json:"within_target,omitempty"`
	Approvals     int    `json:"approvals,omitempty"`
	Verified      int    `json:"verified,omitempty"`
	Verdict       string `json:"verdict,omitempty"`
	DraftCalls    int64  `json:"draft_calls,omitempty"`
	DraftTokens   int64  `json:"draft_tokens,omitempty"`
	approvalAt    string
}

func (s *graphjinService) runningBlueprints(ctx context.Context, ns string) ([]runningBlueprint, error) {
	owner, _ := artifactUserID(ctx)
	scope := workOwnerScope(ctx, owner)
	tasks, err := s.internalStoreAllRows(ctx, s.storeQuery("tasks", taskStoreFields).Where(scope, gql.Eq("status", "open")))
	if err != nil {
		return nil, err
	}
	open := make(map[string]bool, len(tasks))
	runs := make(map[string]*runningBlueprint)
	for _, task := range tasks {
		id := stringMapValue(task, "id")
		open[id] = true
		if a, ok := blueprintAssignment(ctx, ns, task); ok {
			runs[id] = &runningBlueprint{Task: id, Name: a.Mapping.Name, Kind: "report", State: "saved",
				LocalDigest: a.Mapping.Release, SharedVersion: a.Origin.Version, Maximum: a.Mapping.Maximum}
		}
	}
	if ns == "" {
		monitors, err := s.activeReportMonitors(ctx)
		if err != nil {
			return nil, err
		}
		for _, m := range monitors {
			if run := runs[m.Report.ID]; run != nil {
				run.Monitoring = true
			}
		}
	}
	if s.reviewAllowed(ctx, systemActionRead) {
		reviews, err := s.readReviews(ctx, gql.Eq("requester", reviewKey(workAccountID(ctx), ns, owner)))
		if err != nil {
			return nil, err
		}
		for _, q := range reviews {
			if q.Blueprint == nil || q.Blueprint.Workflow == nil || !q.owned(ctx) || q.Namespace != ns || !open[q.TaskID] {
				continue
			}
			state := q.Status
			if (state == reviewWaiting || state == reviewReady) && !time.Now().Before(q.Expires) {
				state = reviewExpired
			}
			run := workflowRun(q.TaskID, *q.Blueprint.Workflow, state, notificationTime(q.Created))
			run.Verdict = q.Blueprint.Verdict
			runs[q.TaskID] = run
		}
	}
	if s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) {
		if err := s.runningBlueprintApprovals(ctx, ns, scope, open, runs); err != nil {
			return nil, err
		}
	}
	if err := s.runningBlueprintUsage(ctx, scope, runs); err != nil {
		return nil, err
	}
	out := make([]runningBlueprint, 0, len(runs))
	for _, run := range runs {
		out = append(out, *run)
	}
	slices.SortFunc(out, func(a, b runningBlueprint) int {
		if byTime := strings.Compare(b.Last, a.Last); byTime != 0 {
			return byTime
		}
		return strings.Compare(a.Task, b.Task)
	})
	if !core.SourceAccessStillCurrent(ctx) {
		return nil, errBlueprintStale
	}
	return out, nil
}

func workflowRun(task string, binding workflowBlueprintBinding, state, last string) *runningBlueprint {
	run := &runningBlueprint{Task: task, Name: binding.Definition.Name, Kind: "workflow", State: state,
		LocalDigest: binding.Definition.digest(), Last: last}
	if binding.Origin != nil {
		run.SharedVersion = binding.Origin.Version
	}
	return run
}

func (s *graphjinService) runningBlueprintApprovals(ctx context.Context, ns string, scope gql.Predicate, open map[string]bool, runs map[string]*runningBlueprint) error {
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", "id origin status query namespace summary_json result_json created_at decided_at").
		Where(scope, gql.Eq("origin", "blueprint"), gql.Eq("namespace", ns)))
	if err != nil {
		return err
	}
	for _, row := range rows {
		lease := storedApprovalWatchLease(row)
		if lease == nil || lease.Blueprint == nil || lease.Blueprint.Workflow == nil || !open[lease.Blueprint.Task.ID] {
			continue
		}
		b := lease.Blueprint
		run := runs[b.Task.ID]
		if run == nil {
			run = workflowRun(b.Task.ID, *b.Workflow, "", "")
			runs[b.Task.ID] = run
		}
		run.Approvals++
		if at := stringMapValue(row, "created_at"); at > run.approvalAt {
			run.approvalAt = at
			run.State = stringMapValue(row, "status")
			run.Last = stringMapValue(row, "decided_at")
			if run.Last == "" {
				run.Last = at
			}
		}
		if isGoalApproval(row) && stringMapValue(row, "status") == approvalStatusExecuted && boolMapValue(mapFromAny(approvalPublicResult(row)), "verified") {
			run.Verified++
		}
	}
	return nil
}

func (s *graphjinService) runningBlueprintUsage(ctx context.Context, scope gql.Predicate, runs map[string]*runningBlueprint) error {
	if len(runs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(runs))
	for id := range runs {
		ids = append(ids, id)
	}
	for start := 0; start < len(ids); start += 100 {
		batch := ids[start:min(start+100, len(ids))]
		rows, err := s.internalStoreAllRows(ctx, s.storeQuery("task_entries", "id task_id origin status trace_id detail_json created_at").
			Where(scope, gql.In("task_id", batch), gql.Or(gql.Eq("origin", "verification"), gql.Eq("origin", "agent_run"))))
		if err != nil {
			return err
		}
		for _, row := range rows {
			run := runs[stringMapValue(row, "task_id")]
			if run == nil {
				continue
			}
			if run.Kind == "report" && stringMapValue(row, "origin") == "verification" && strings.HasPrefix(stringMapValue(row, "trace_id"), "blueprint_") {
				run.Checks++
				status := stringMapValue(row, "status")
				if status == "within_target" {
					run.Within++
				}
				if at := stringMapValue(row, "created_at"); at > run.Last {
					run.Last, run.State = at, status
				}
			}
			if run.Kind == "workflow" && stringMapValue(row, "origin") == "agent_run" &&
				stringMapValue(mapFromAny(parseJSONValue(jsonMapString(row, "detail_json"))), "blueprint_queue") == "verified" {
				run.Verified++
			}
		}
		if !s.budgetsEnabled() {
			continue
		}
		usage, err := s.internalStoreAllRows(ctx, s.storeQuery("agent_usage", "id ref llm_calls tokens_in tokens_out").
			Where(scope, gql.Eq("kind", "blueprint_draft"), gql.In("ref", batch),
				gql.Gt("created_at", notificationTime(time.Now().Add(-usageRetention)))))
		if err != nil {
			return err
		}
		for _, row := range usage {
			if run := runs[stringMapValue(row, "ref")]; run != nil {
				run.DraftCalls += int64MapValue(row, "llm_calls")
				run.DraftTokens += int64MapValue(row, "tokens_in") + int64MapValue(row, "tokens_out")
			}
		}
	}
	return nil
}
