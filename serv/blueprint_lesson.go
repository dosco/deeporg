package serv

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// The source key identifies one exact publication, optionally through a
// particular job binding. Only the generic count contract enters a release.
type blueprintCountSource struct {
	DefaultDatabase bool   `json:"default_database,omitempty"`
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	publication     workPublication
}

func (s *graphjinService) blueprintCountSources(ctx context.Context, ns, wanted string) ([]blueprintCountSource, error) {
	return s.blueprintSources(ctx, ns, wanted, true)
}

// Recurring proposals bind directly to a publication. Only lessons may
// originate from a task or routine and need to inspect the owner's jobs.
func (s *graphjinService) blueprintSources(ctx context.Context, ns, wanted string, includeJobs bool) ([]blueprintCountSource, error) {
	if !s.blueprintsAllowed(ctx) || !s.canSaveBlueprint(ctx) || s.blueprintStore() == nil {
		return nil, errBlueprintStale
	}
	pubs, err := s.blueprintPublications(ctx, ns)
	if err != nil {
		return nil, err
	}
	sources := make([]blueprintCountSource, 0, len(pubs))
	type publicationKey struct{ team, name string }
	byName := make(map[publicationKey]workPublication, len(pubs))
	for _, p := range pubs {
		byName[publicationKey{p.team, metricKey(p.Rule.Name)}] = p
		id := s.blueprintProof(ctx, ns, "count-source", blueprintPublicationID(p))
		if wanted == "" || id == wanted {
			sources = append(sources, blueprintCountSource{ID: id, Kind: "metric", Name: p.blueprintLabel(), DefaultDatabase: p.Rule.Database == s.gj().DefaultDatabase(), publication: p})
		}
	}
	if !includeJobs || len(pubs) == 0 || (wanted != "" && len(sources) != 0) || !s.reviewAllowed(ctx, systemActionUpdate) {
		return sources, nil
	}
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	scope := labelStorageKey(ctx, workMetricScope(owner, account, ns))
	links, err := s.workMetrics(ctx, scope, "")
	if err != nil {
		return nil, err
	}
	for _, m := range links {
		if m.Revision == "" || m.Failed || !s.canManageWorkMetric(ctx, ns, m.ID) {
			continue
		}
		p, ok := byName[publicationKey{m.Team, metricKey(m.Name)}]
		if !ok || !m.matchesFormula(p.Rule) {
			continue
		}
		id := s.blueprintProof(ctx, ns, "work-count-source", m.ID, m.version, m.Pin, blueprintPublicationID(p))
		if wanted != "" && id != wanted {
			continue
		}
		job, err := s.metricJob(ctx, owner, account, m.ID)
		if errors.Is(err, errReviewAccess) {
			continue
		}
		if err != nil {
			return nil, err
		}
		current, visible, err := s.workMetricState(ctx, ns, job, m)
		if err != nil {
			return nil, err
		}
		if !visible || m.status(job, current) != "active" || blueprintPublicationID(current) != blueprintPublicationID(p) {
			continue
		}
		kind := "task"
		if job.watch != "" {
			kind = "routine"
		}
		sources = append(sources, blueprintCountSource{ID: id, Kind: kind, Name: job.title + " · " + p.Rule.Name, publication: p})
	}
	return sources, nil
}

type blueprintLesson struct {
	template string
	maximum  int
	example  blueprintReport
}

func (s *graphjinService) blueprintLessonExample(ctx context.Context, ns, task, source string) (blueprintLesson, error) {
	var lesson blueprintLesson
	if (task == "") == (source == "") {
		return lesson, errBlueprintLesson
	}
	if source == "" {
		row, err := s.internalTaskStoreRow(ctx, task)
		assignment, ok := blueprintAssignment(ctx, ns, row)
		if err != nil || !ok || assignment.Mapping.Release != "" {
			return lesson, errBlueprintStale
		}
		lesson.template, lesson.maximum = assignment.Mapping.Name, assignment.Mapping.Maximum
		lesson.example, err = s.runBlueprint(ctx, ns, blueprintCommand{Action: "example", Task: task})
		return lesson, err
	}
	// A routine can run under a service identity. Replay only the selected
	// calculation with the author's interactive access, never its delivery.
	choices, err := s.blueprintCountSources(ctx, ns, source)
	if err != nil || len(choices) != 1 {
		return lesson, errBlueprintStale
	}
	p := choices[0].publication
	value, err := s.replayBlueprintCount(ctx, ns, p)
	if err != nil {
		return lesson, err
	}
	if current, err := s.blueprintCountSources(ctx, ns, source); err != nil || len(current) != 1 || !core.SourceAccessStillCurrent(ctx) {
		return lesson, errBlueprintStale
	}
	lesson.template = publishedCountTemplate.Name
	lesson.maximum = -1 // A published count has no reviewed maximum yet.
	lesson.example = blueprintReport{
		Value: value, Review: s.blueprintProof(ctx, ns, "count-example", source, value),
		Summary: fmt.Sprintf("%s is %s (%s).", p.Rule.Name, value, strings.TrimSpace(p.Rule.description())),
	}
	return lesson, nil
}
