package agent

import (
	"encoding/json"
	"slices"
	"strings"
)

// ReviewProposal is a private draft. Only the service assigns an ID, and
// only a person's explicit send creates work in another team's Inbox.
type ReviewProposal struct {
	Knowledge       bool     `json:"knowledge,omitempty"`
	KnowledgeRoutes []string `json:"knowledge_routes,omitempty"`
	ChooseTeammate  bool     `json:"choose_teammate,omitempty"`
	TaskID          string   `json:"task_id,omitempty"`
	WatchID         string   `json:"watch_id,omitempty"`
	Linked          bool     `json:"linked,omitempty"`
	ID              string   `json:"id,omitempty"`
	Route           string   `json:"route,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	Alternatives    []string `json:"alternatives,omitempty"`
	Question        string   `json:"question,omitempty"`
	Options         []string `json:"options,omitempty"`
}

const leadReviewInstructions = `
When the user explicitly asks for a team decision, prepare the private draft first, even on a scheduled run. If the request gives the question and scope, end the code with final() immediately so the reply can draft it. Reserve askClarification() for questions to the requester. Wait for the team decision before calculating dependent results or proposing a change.
For local terms and practices check operating_context first. If there is no organization or no relevant section listed, the local guidance is absent. Never search for an unlisted section. If checking a listed section, read it only once. Once a required local fact is missing, finish any independent tasks and end the code with final() so the reply can draft a private knowledge question. Never call a tool to send or draft the question. Do not ask the data agent for a local term unless the request identifies a data source.
For other requests, first check available guidance and data. Finish independent work. If an unresolved local fact blocks the requested work (an ambiguous term, missing source unit, conflicting guidance or unknown practice), set review_knowledge=true and draft one factual review_question without choices. This includes gaps reported by workers or found during scheduled work. Preserve raw values. Skip optional details requested only if recorded. Otherwise draft a review only if a decision still needs another team's judgment. Missing access, failed queries and permission to write do not call for a team review.
For a team draft set status to needs_clarification and fill review_question with one short question, even if the answer mentions it. Set review_route from the list below when there is a suitable team. Leave review_route empty when the requester will choose a teammate. Only for a decision between real alternatives give two to six distinct plain-language review_options. For a factual question such as a missing local name or practice set review_knowledge=true, leave review_options empty and never invent possible answers. For repeated questions preserve scope, wording and choice order. Leave out private rows and conversation. Only the person can send this draft. Never claim a team was contacted or a decision was approved. Available destinations: `
const leadReviewFields = `, review_knowledge?:boolean "True when asking for an existing fact, local name, unit or practice. False when asking someone to choose a policy.", review_route?:string "One available team for a missing local rule.", review_question?:string "The specific decision this work needs.", review_options?:string[] "Choices for decisions only. Always empty for factual questions."`

func (req Request) HasReviewDestination() bool {
	return len(req.ReviewRoutes) > 0 || req.ReviewToMember
}

func canDraftReview(req Request, resp Response) bool {
	return req.HasReviewDestination() && resp.Status == StatusNeedsClarification && resp.Approval == nil && resp.Refusal == nil && len(resp.Errors) == 0
}

func leadReviewProposal(req Request, fields map[string]any) *ReviewProposal {
	p := &ReviewProposal{Route: strings.TrimSpace(stringValue(fields["review_route"])), Question: strings.TrimSpace(stringValue(fields["review_question"]))}
	if p.Question == "" || len(p.Question) > 600 {
		return nil
	}
	// A factual gap takes precedence over any model-generated guesses.
	// The service resolves its eligible teams from the current membership.
	if knowledge, _ := fields["review_knowledge"].(bool); knowledge {
		return &ReviewProposal{Knowledge: true, Question: p.Question}
	}
	if p.Route != "" && !slices.Contains(req.ReviewRoutes, p.Route) {
		return nil
	}
	if raw := fields["review_options"]; raw != nil {
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &p.Options) != nil {
			return nil
		}
	}
	return p
}
