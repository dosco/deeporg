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

type rankingSnapshot struct {
	ranking *ReviewRanking
	columns []core.ResultColumn
	list    []map[string]any
}

func (rr reviewRankingRunner) snapshot(ctx context.Context) (*rankingSnapshot, error) {
	s, q := rr.service, rr.review
	route, ok := s.reviewRoute(q.Route)
	if !ok || route.Group != q.Group {
		return nil, errReviewAccess
	}
	r := route.Ranking
	d, pin, err := s.rankingRead(q.Namespace, r)
	if err != nil || pin != q.Ranking {
		return nil, errReviewStale
	}
	rc := &core.RequestConfig{}
	if q.Namespace != "" {
		rc.SetNamespace(q.Namespace)
	}
	res, err := s.gj().GraphQLBySavedQuery(withAgentCaller(ctx), d, nil, rc)
	if err != nil || res == nil || len(res.Errors) > 0 || len(res.Data) > 16000 {
		return nil, errReviewAccess
	}
	// Only the configured fields of this one list may reach the result,
	// including display hints. Saved queries can also return unrelated roots.
	var data map[string]json.RawMessage
	var list []map[string]any
	if json.Unmarshal(res.Data, &data) != nil || json.Unmarshal(data[r.Root], &list) != nil || list == nil || len(list) > 100 {
		return nil, errReviewInput
	}
	var columns []core.ResultColumn
	for _, col := range res.Columns() {
		if col.Root == r.Root && slices.Contains(r.Columns, strings.TrimPrefix(col.Path, r.Root+".")) {
			columns = append(columns, col)
		}
	}
	if len(columns) != len(r.Columns) {
		return nil, errReviewAccess
	}
	for _, row := range list {
		for k := range row {
			if !slices.Contains(r.Columns, k) {
				delete(row, k)
			}
		}
	}
	return &rankingSnapshot{r, columns, list}, nil
}

// Return source positions so every option is evaluated against the same
// fresh rows and ties retain their original order, even without an ID.
func (snap *rankingSnapshot) order(choice ReviewOrder) ([]int, error) {
	list := snap.list
	// The saved query supplies a stable tie-break. An unknown value must
	// never silently sort ahead of the first approved category.
	for _, row := range list {
		v, ok := row[choice.Field].(string)
		if !ok || v == "" || len(choice.Priority) > 0 && !slices.Contains(choice.Priority, v) {
			return nil, errReviewInput
		}
	}
	order := make([]int, len(list))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(i, j int) int {
		a, b := list[i], list[j]
		x, y := a[choice.Field].(string), b[choice.Field].(string)
		if len(choice.Priority) > 0 {
			return slices.Index(choice.Priority, x) - slices.Index(choice.Priority, y)
		}
		return strings.Compare(x, y)
	})
	return order, nil
}

func (rr reviewRankingRunner) Run(ctx context.Context, _ gjagent.Request) (gjagent.Response, error) {
	if !rr.service.reviewWorkCurrent(ctx, rr.review) {
		return gjagent.Response{}, errReviewStale
	}
	snap, err := rr.snapshot(ctx)
	if err != nil {
		return gjagent.Response{}, err
	}
	r, q := snap.ranking, rr.review
	idx := slices.Index(r.options(), q.Answer)
	if idx < 0 {
		return gjagent.Response{}, errReviewInput
	}
	choice := r.Choices[idx]
	order, err := snap.order(choice)
	if err != nil {
		return gjagent.Response{}, err
	}
	list := make([]map[string]any, len(order))
	for i, pos := range order {
		list[i] = snap.list[pos]
	}
	answer := fmt.Sprintf("%s chose %s. The current list has %d results.", q.Route, choice.Label, len(list))
	display := gjagent.RankedDisplay(snap.columns, r.Root, list)
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: answer, Data: map[string]any{r.Root: list}, Display: display, Evidence: map[string]any{"review_id": q.ID, "saved_query": r.SavedQuery}}, nil
}
