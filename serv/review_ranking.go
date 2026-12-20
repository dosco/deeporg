package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v3"
	"github.com/dosco/graphjin/core/v3"
)

// ReviewRanking binds a fixed question to a bounded, ordered saved read.
// It is optional. Free-form questions always go back to the read-only agent.
type ReviewRanking struct {
	Question   string        `mapstructure:"question" jsonschema:"required"`
	SavedQuery string        `mapstructure:"saved_query" jsonschema:"required"`
	Root       string        `mapstructure:"root" jsonschema:"required"`
	Columns    []string      `mapstructure:"columns" jsonschema:"required"`
	Choices    []ReviewOrder `mapstructure:"choices" jsonschema:"required"`
}

type ReviewOrder struct {
	Label    string   `mapstructure:"label" jsonschema:"required"`
	Field    string   `mapstructure:"field" jsonschema:"required"`
	Priority []string `mapstructure:"priority"`
}

var reviewName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (r ReviewRanking) options() []string {
	out := make([]string, len(r.Choices))
	for i, c := range r.Choices {
		out[i] = c.Label
	}
	return out
}

func (r ReviewRanking) valid() bool {
	if !reviewName.MatchString(r.Root) || len(r.Columns) == 0 || !reviewName.MatchString(r.SavedQuery) || len(r.Choices) < 2 || !validReviewQuestion(r.Question, r.options()) {
		return false
	}
	for i, col := range r.Columns {
		if !reviewName.MatchString(col) || slices.Contains(r.Columns[:i], col) {
			return false
		}
	}
	for _, c := range r.Choices {
		if !slices.Contains(r.Columns, c.Field) {
			return false
		}
		for i, p := range c.Priority {
			if !validReviewText(p, 140) || slices.Contains(c.Priority[:i], p) {
				return false
			}
		}
	}
	return true
}

func (s *graphjinService) rankingRead(ns string, r *ReviewRanking) (*core.SavedQueryDetails, string, error) {
	if r == nil || !r.valid() {
		return nil, "", errReviewInput
	}
	// Resolve the deployment's query directly. A personal saved query of
	// the same name cannot substitute its contents for this reviewed read.
	d, err := s.gj().GetSavedQuery(qualifyAllowListName(ns, r.SavedQuery))
	if err != nil || d == nil || d.Namespace != ns {
		return nil, "", errReviewStale
	}
	op, err := core.Operation(d.Query)
	if err != nil || op.Type != core.OpQuery || d.Operation != "" && !strings.EqualFold(d.Operation, "query") {
		return nil, "", errReviewInput
	}
	return d, reviewKey(mustMarshalString(r), mustMarshalString(d)), nil
}

type reviewRankingRunner struct {
	service *graphjinService
	review  humanReview
}

func (rr reviewRankingRunner) Run(ctx context.Context, _ gjagent.Request) (gjagent.Response, error) {
	s, q := rr.service, rr.review
	route, ok := s.reviewRoute(q.Route)
	if !ok || route.Group != q.Group {
		return gjagent.Response{}, errReviewAccess
	}
	r := route.Ranking
	d, pin, err := s.rankingRead(q.Namespace, r)
	if err != nil || pin != q.Ranking {
		return gjagent.Response{}, errReviewStale
	}
	idx := slices.Index(r.options(), q.Answer)
	if idx < 0 {
		return gjagent.Response{}, errReviewInput
	}
	rc := &core.RequestConfig{}
	if q.Namespace != "" {
		rc.SetNamespace(q.Namespace)
	}
	res, err := s.gj().GraphQLBySavedQuery(withAgentCaller(ctx), d, nil, rc)
	if err != nil || res == nil || len(res.Errors) > 0 || len(res.Data) > 16000 {
		return gjagent.Response{}, errReviewAccess
	}
	// Only the configured fields of this one list may reach the result,
	// including display hints. Saved queries can also return unrelated roots.
	var data map[string]json.RawMessage
	var list []map[string]any
	if json.Unmarshal(res.Data, &data) != nil || json.Unmarshal(data[r.Root], &list) != nil || list == nil || len(list) > 100 {
		return gjagent.Response{}, errReviewInput
	}
	var columns []core.ResultColumn
	for _, col := range res.Columns() {
		if col.Root == r.Root && slices.Contains(r.Columns, strings.TrimPrefix(col.Path, r.Root+".")) {
			columns = append(columns, col)
		}
	}
	if len(columns) != len(r.Columns) {
		return gjagent.Response{}, errReviewAccess
	}
	for _, row := range list {
		for k := range row {
			if !slices.Contains(r.Columns, k) {
				delete(row, k)
			}
		}
	}
	choice := r.Choices[idx]
	// The saved query supplies a stable tie-break. An unknown value must
	// never silently sort ahead of the first approved category.
	for _, row := range list {
		v, ok := row[choice.Field].(string)
		if !ok || v == "" || len(choice.Priority) > 0 && !slices.Contains(choice.Priority, v) {
			return gjagent.Response{}, errReviewInput
		}
	}
	slices.SortStableFunc(list, func(a, b map[string]any) int {
		x, y := a[choice.Field].(string), b[choice.Field].(string)
		if len(choice.Priority) > 0 {
			return slices.Index(choice.Priority, x) - slices.Index(choice.Priority, y)
		}
		return strings.Compare(x, y)
	})
	answer := fmt.Sprintf("%s chose %s. The current list has %d results.", q.Route, choice.Label, len(list))
	display := gjagent.RankedDisplay(columns, r.Root, list)
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer, Data: map[string]any{r.Root: list}, Display: display, Evidence: map[string]any{"review_id": q.ID, "saved_query": r.SavedQuery}}, nil
}
