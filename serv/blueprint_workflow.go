package serv

import (
	"context"
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

const workflowBlueprintVersion = "team-workflow/1"

type workflowBlueprint struct {
	Name    string `json:"name"`
	Check   string `json:"check,omitempty"`
	Outcome string `json:"outcome"`
}

type workflowStep struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Requires []string `json:"requires,omitempty"`
	Output   string   `json:"output"`
}

type workflowBlueprintView struct {
	workflowBlueprint
	Steps []workflowStep `json:"steps"`
}

type workflowBlueprintBinding struct {
	Definition workflowBlueprint    `json:"definition"`
	Origin     *blueprintTeamOrigin `json:"origin,omitempty"`
}

func (b workflowBlueprint) valid() bool {
	if len(b.Name) > 48 || !blueprintID.MatchString(b.Name) {
		return false
	}
	_, check := protocolDefinition(b.Check)
	switch b.Outcome {
	case "report":
		return check
	case "hold":
		return b.Check == "payment"
	case "escalate":
		return b.Check == "" || check
	default:
		return false
	}
}

func (b workflowBlueprint) digest() string { return documentHash(workflowBlueprintVersion, b) }

func sameWorkflowBinding(a, b *workflowBlueprintBinding) bool {
	return a != nil && b != nil && a.Definition == b.Definition && sameBlueprintTeamOrigin(a.Origin, b.Origin)
}

func (b workflowBlueprint) view() *workflowBlueprintView {
	out := &workflowBlueprintView{workflowBlueprint: b}
	var after []string
	if d, ok := protocolDefinition(b.Check); ok {
		out.Steps = append(out.Steps, workflowStep{ID: "handoff", Name: "Ask " + d.Role, Output: "Private team review"})
		out.Steps = append(out.Steps, workflowStep{ID: "verdict", Name: "Recheck the team’s result", Requires: []string{"handoff"}, Output: "Limited verdict for the dispatch"})
		after = []string{"verdict"}
	}
	switch b.Outcome {
	case "hold":
		out.Steps = append(out.Steps,
			workflowStep{ID: "approval", Name: "Review the dispatch hold in Inbox", Requires: after, Output: "Reviewed change scoped to this dispatch"},
			workflowStep{ID: "verify", Name: "Check the queue after the hold", Requires: []string{"approval"}, Output: "Verified queue outcome"})
	case "escalate":
		if b.Check != "" {
			out.Steps = append(out.Steps, workflowStep{ID: "link", Name: "Verify the ticket belongs to this dispatch", Requires: after, Output: "Current ticket-to-dispatch link"})
			after = []string{"link"}
		}
		out.Steps = append(out.Steps,
			workflowStep{ID: "approval", Name: "Review the delegated ticket goal in Inbox", Requires: after, Output: "Approved priority and status transitions"},
			workflowStep{ID: "verify", Name: "Check the ticket’s final state", Requires: []string{"approval"}, Output: "Verified goal outcome or recoverable progress"})
	}
	return out
}

func (s *graphjinService) workflowBinding(ctx context.Context, ns string, local *workflowBlueprint, wanted *blueprintTeamAction) (*workflowBlueprintBinding, error) {
	if wanted == nil {
		if local == nil || !local.valid() {
			return nil, errProtocol
		}
		return &workflowBlueprintBinding{Definition: *local}, nil
	}
	st, member, ok := s.blueprintTeamStore(ctx)
	if !ok || local != nil {
		return nil, errBlueprintTeam
	}
	return s.sharedWorkflowBinding(ctx, ns, st, member, *wanted)
}

func (s *graphjinService) sharedWorkflowBinding(ctx context.Context, ns string, st *sqlAuthStore, member workspaceMembership, wanted blueprintTeamAction) (*workflowBlueprintBinding, error) {
	lib, err := readBlueprintTeamLibrary(ctx, st, blueprintTeamKey(ctx, ns))
	if err != nil {
		return nil, err
	}
	pos := slices.IndexFunc(lib.Releases, func(r blueprintTeamRelease) bool {
		return r.ID == wanted.ID && r.Version == wanted.Version
	})
	if pos < 0 {
		return nil, errBlueprintTeam
	}
	r := lib.Releases[pos]
	if r.Workflow == nil || !r.Workflow.valid() || r.Workflow.digest() != r.Digest || !r.canAdopt(ctx, member) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errBlueprintTeam
	}
	return &workflowBlueprintBinding{Definition: *r.Workflow, Origin: &r.blueprintTeamOrigin}, nil
}

// A share is checked at the point work is created. Existing reviews and
// approvals continue with their pinned definition and current local authority.
func (s *graphjinService) workflowStartCurrent(ctx context.Context, ns string, b *workflowBlueprintBinding) bool {
	if b == nil || b.Origin == nil {
		return true
	}
	st := s.blueprintStore()
	member, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || st == nil || s.workspaceDirectory == nil || st.db != s.workspaceDirectory.db {
		return false
	}
	resolved, err := s.sharedWorkflowBinding(ctx, ns, st, member, blueprintTeamAction{ID: b.Origin.ID, Version: b.Origin.Version})
	return err == nil && resolved.Definition == b.Definition && *resolved.Origin == *b.Origin
}

func (s *graphjinService) coordinateWorkflow(ctx context.Context, ns string, cmd blueprintCommand) (protocolResult, error) {
	b, err := s.workflowBinding(ctx, ns, cmd.Workflow, cmd.TeamShare)
	if err != nil {
		return protocolResult{}, err
	}
	in := *cmd.Protocol
	if b.Definition.Outcome != "report" && (ns != "" || !s.blueprintWriteAllowed(ctx)) {
		return protocolResult{}, errProtocol
	}
	if cmd.Action == "review_workflow" {
		return protocolResult{Decision: "review", Workflow: b.Definition.view()}, nil
	}
	if (cmd.Action == "prepare" || cmd.Action == "ask") && b.Definition.Check != "" && in.Check == b.Definition.Check {
		if b.Definition.Outcome != "report" && in.Source != s.gj().DefaultDatabase() {
			return protocolResult{}, errProtocol
		}
		return s.requestWorkflowProtocol(ctx, ns, in.protocolRequest, cmd.Action, cmd.Review, b)
	}
	if cmd.Action == "propose_escalation" && b.Definition.Check == "" && b.Definition.Outcome == "escalate" && in.ID == "" {
		return s.proposeWorkflowAction(ctx, ns, cmd.Action, in, b)
	}
	return protocolResult{}, errProtocol
}
