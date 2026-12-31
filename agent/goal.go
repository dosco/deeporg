package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type goalEvidence struct {
	mode, status string
	steps        int
	preview      json.RawMessage
}

func goalPreviewAnswer(evidence any) string {
	protocol := mapValue(evidence)
	if nested := mapValue(protocol["protocol"]); nested != nil {
		protocol = nested
	}
	raw, err := json.Marshal(protocol["goal_preview"])
	if err != nil {
		return ""
	}
	var plan core.GoalPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		return ""
	}
	switch plan.Status {
	case "impossible":
		if plan.Reason == "no_eligible_action" {
			return "No eligible registered action can reach the requested state."
		}
		return "There is no route from the current state to the requested values through the available actions."
	case "limited":
		return "The planner reached its search limit. A smaller set of records or desired values can make the route easier to check."
	case "found":
		if len(plan.Steps) == 0 {
			return "The record already has the requested values."
		}
	default:
		return ""
	}
	literal := func(value json.RawMessage) string {
		return "`" + strings.ReplaceAll(string(value), "`", "\\u0060") + "`"
	}
	var answer strings.Builder
	fmt.Fprintf(&answer, "The plan has %d steps and a total cost of %d.\n\n", len(plan.Steps), plan.Cost)
	for i, step := range plan.Steps {
		var changes []string
		for _, field := range slices.Sorted(maps.Keys(step.After)) {
			changes = append(changes, "`"+field+"` from "+literal(step.Before[field])+" to "+literal(step.After[field]))
		}
		fmt.Fprintf(&answer, "%d. `%s` on `%s.%s` for record %s changes %s.\n",
			i+1, step.Action, step.Source, step.Table, literal(step.ID), strings.Join(changes, ", "))
	}
	return strings.TrimSpace(answer.String())
}

func (g goalEvidence) pending(approval *Approval) string {
	if g.mode == "" || approval != nil && approval.Preview["kind"] == "goal" {
		return ""
	}
	if g.status == "" {
		return "goal_plan_required: inspect the target table by exact catalog ID, then call execute_graphql with goal listing the record and final values. Catalog metadata cannot answer whether a route exists."
	}
	if g.mode == "propose_goal" && g.status == "found" && g.steps > 0 {
		return "goal_approval_required: call execute_graphql with the same final goal and propose_goal: true to hold the route for approval."
	}
	return ""
}

func goalResult(args map[string]any, data any) map[string]any {
	plan := mapValue(mapValue(data)["goal"])
	switch stringFromMap(plan, "status") {
	case "found", "impossible", "limited":
		if _, err := core.GoalTargets(stringArg(args, "query")); err == nil {
			return plan
		}
	}
	return nil
}

// executeGoalInput builds a goal through the same compiler and protocol
// path as a handwritten goal query. Plan and proposal share the same inputs.
func executeGoalInput(ctx context.Context, rt GraphRuntime, args map[string]any) (any, error) {
	goal, exists := args["goal"]
	if !exists {
		return rt.ExecuteGraphQL(ctx, args)
	}
	if stringArg(args, "query") != "" || args["variables"] != nil {
		return nil, errors.New("send goal or query with variables")
	}
	rows := anySlice(goal)
	if len(rows) == 0 || len(rows) > 16 {
		return nil, errors.New("goal must list one to sixteen existing records")
	}
	targets := make([]gql.Query, 0, len(rows))
	for _, row := range rows {
		target := mapValue(row)
		table := stringArg(target, "table")
		id := target["id"]
		want := mapValue(target["want"])
		if table == "" || id == nil || len(want) == 0 {
			return nil, errors.New("every goal target needs table, id, and want")
		}
		q := gql.From(table).ByID(gql.Bind(id)).Want(gql.Values(want))
		if source := stringArg(target, "database"); source != "" {
			q = q.Database(source)
		}
		if schema := stringArg(target, "schema"); schema != "" {
			q = q.Schema(schema)
		}
		if alias := stringArg(target, "alias"); alias != "" {
			q = q.As(alias)
		}
		if after := stringArg(target, "after"); after != "" {
			q = q.After(after)
		}
		targets = append(targets, q)
	}
	doc, vars, err := gql.Goal(targets[0], targets[1:]...).Build()
	if err != nil {
		return nil, err
	}
	execution := cloneAnyMap(args)
	delete(execution, "goal")
	execution["query"] = doc.String()
	execution["variables"] = json.RawMessage(vars)
	return rt.ExecuteGraphQL(ctx, execution)
}

// A preview remains an ordinary read. A request to hold the route must pass
// both the data-update gate and discovery on every affected table.
func (r *protocolRuntime) checkGoalProposal(ctx context.Context, query string) error {
	if r.readOnly {
		return errors.New("this worker only previews plans. Run the same query @goal without propose_goal to get its read-only plan")
	}
	if !r.writeApproval || !profileHasAction(r.state.capabilities, CapabilityActionDataUpdate) {
		return errors.New("goal proposals need update access and a runtime with write approvals enabled")
	}
	if resolver, ok := r.base.(interface {
		ResolveGoalTargets(context.Context, core.Document) ([]core.ActionTarget, error)
	}); ok {
		doc, err := core.ParseDocument(query)
		if err != nil {
			return err
		}
		targets, err := resolver.ResolveGoalTargets(ctx, doc)
		if err != nil {
			return err
		}
		for _, target := range targets {
			if !r.state.goalTablesDetailed[target] {
				return fmt.Errorf("inspect catalog detail for %s.%s.%s before proposing this goal", target.Source, target.Schema, target.Table)
			}
		}
		return nil
	}
	names, err := core.GoalTargets(query)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !r.state.tablesDetailed[strings.ToLower(name)] {
			return fmt.Errorf("inspect catalog detail for %s before proposing this goal", name)
		}
	}
	return nil
}

func (r *coreRuntime) ResolveGoalTargets(ctx context.Context, doc core.Document) ([]core.ActionTarget, error) {
	return r.gj.ResolveGoalTargets(ctx, doc)
}
