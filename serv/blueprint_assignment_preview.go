package serv

import (
	"context"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const blueprintAssignmentPreviewLimit = 12

type blueprintAssignmentPreview struct {
	Rows        []blueprintAssignmentCheck `json:"rows"`
	Limited     bool                       `json:"limited,omitempty"`
	Unavailable bool                       `json:"unavailable,omitempty"`
}

type blueprintAssignmentCheck struct {
	Task     string `json:"task"`
	Maximum  int    `json:"maximum"`
	Value    string `json:"value,omitempty"`
	Before   string `json:"before,omitempty"`
	Proposed string `json:"proposed,omitempty"`
}

// Report releases keep the same executable contract. Read each verified
// assignment once with its pinned mapping, then test both maxima against that
// count. The transient observations are outside the release review proof.
func (s *graphjinService) previewBlueprintAssignments(ctx context.Context, ns, name string, proposed int) *blueprintAssignmentPreview {
	view := &blueprintAssignmentPreview{Rows: []blueprintAssignmentCheck{}}
	ctx, cancel := context.WithTimeout(core.WithoutDataCache(ctx), 10*time.Second)
	defer cancel()
	owner, _ := artifactUserID(ctx)
	const scanLimit = 100
	rows, err := s.internalStoreRows(ctx, s.storeQuery("tasks", "id owner_id account_id status goal snapshot_json").
		Where(workOwnerScope(ctx, owner), gql.Eq("status", "open"), gql.Like("id", "task:bp_%")).
		OrderBy(gql.Asc("id")).Limit(scanLimit+1))
	if err != nil {
		view.Unavailable = true
		return view
	}
	view.Limited = len(rows) > scanLimit
	for _, row := range rows[:min(len(rows), scanLimit)] {
		task, ok := blueprintAssignment(ctx, ns, row)
		if !ok || task.Mapping.Name != name {
			continue
		}
		if len(view.Rows) == blueprintAssignmentPreviewLimit || ctx.Err() != nil {
			view.Limited = true
			break
		}
		view.Rows = append(view.Rows, s.previewBlueprintAssignment(ctx, ns, task, stringMapValue(row, "id"), proposed))
	}
	return view
}

func (s *graphjinService) previewBlueprintAssignment(ctx context.Context, ns string, task blueprintBinding, id string, proposed int) blueprintAssignmentCheck {
	m := task.Mapping
	out := blueprintAssignmentCheck{Task: id, Maximum: m.Maximum}
	b, _, epoch, ok := s.blueprintRelease(ctx, ns, m.Name, m.Release)
	if !ok {
		return out
	}
	_, report, err := s.previewBlueprint(ctx, ns, m, id, b, epoch, task.Origin)
	if err != nil {
		return out
	}
	passes, err := blueprintPasses(report.Value, proposed)
	if err != nil {
		return out
	}
	verdict := func(pass bool) string {
		if pass {
			return "within"
		}
		return "above"
	}
	out.Value, out.Before, out.Proposed = report.Value, verdict(report.Passed), verdict(passes)
	return out
}
