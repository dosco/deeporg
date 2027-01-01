package serv

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Explicit suggestions only. No thread history, invoice references or model
// output enter the stored request. Selecting a check directly costs no calls.
func (s *graphjinService) suggestProtocol(ctx context.Context, ns string, in protocolInput) (protocolResult, error) {
	abstain := protocolResult{Decision: "clarify", Summary: "Choose the required check and confirm the dispatch number."}
	if !validReviewText(in.Question, 512) || !protocolNumber(in.Subject) {
		return abstain, nil
	}
	// A description cannot silently substitute a different dispatch.
	for _, number := range strings.FieldsFunc(in.Question, func(r rune) bool { return r < '0' || r > '9' }) {
		if number != in.Subject {
			return abstain, nil
		}
	}
	scope := dispatchScope(in.Source, in.Subject)
	row, err := s.permissionData(ctx, permission{Scope: scope})
	if err != nil || row["status"] != "queued" || row["region"] != "south" {
		return protocolResult{}, errProtocol
	}
	topics := []string{"scheduled safety inspections requiring a hold, independent of any other requirement"}
	for _, d := range blueprintProtocols {
		topics = append(topics, d.Topic)
	}
	scores := s.scoreReview(ctx, in.Question, "", topics)
	if len(scores) != len(topics) || !core.SourceAccessStillCurrent(ctx) {
		return abstain, nil
	}
	ranked := slices.Clone(scores)
	slices.Sort(ranked)
	slices.Reverse(ranked)
	if !clearReviewWinner(ranked) {
		return abstain, nil
	}
	i := slices.Index(scores, ranked[0])
	if i > 0 {
		d := blueprintProtocols[i-1]
		return protocolResult{Decision: "verify", Check: d.Name, Summary: "Ask " + d.Role + " to verify this dispatch. No hold was proposed."}, nil
	}
	// Plan against the selected row only. This endpoint cannot approve or apply.
	if i != 0 {
		return abstain, nil
	}
	meta, err := s.permissionTable(ctx, scope, false)
	if err != nil {
		return abstain, nil
	}
	key, _ := strconv.ParseInt(in.Subject, 10, 64)
	doc, vars, err := gql.Goal(gql.From(meta.Name).Database(meta.Database).Schema(meta.Schema).ByID(gql.Bind(key)).Want(gql.Values{"status": "held"})).Build()
	if err != nil {
		return abstain, nil
	}
	plan, err := s.gj().PlanGoal(core.WithoutDataCache(ctx), doc.String(), vars, goalRequestConfig(ns))
	if err != nil || plan.Status != "found" || len(plan.Steps) != 1 || !core.SourceAccessStillCurrent(ctx) {
		return abstain, nil
	}
	step := plan.Steps[0]
	if len(step.After) != 1 || step.Source != in.Source || step.Table != "dispatches" || step.Action != "holdSouth" || string(step.ID) != in.Subject || string(step.After["status"]) != `"held"` {
		return abstain, nil
	}
	return protocolResult{Decision: "preview", Summary: "For the safety inspection, holdSouth would change queued south dispatch " + in.Subject + " to held. Nothing has changed."}, nil
}
