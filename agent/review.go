package agent

import (
	"encoding/json"
	"slices"
	"strings"
)

// ReviewProposal is a private draft. Only the service assigns an ID, and
// only a person's explicit send creates work in another team's Inbox.
type ReviewProposal struct {
	TaskID       string   `json:"task_id,omitempty"`
	WatchID      string   `json:"watch_id,omitempty"`
	Linked       bool     `json:"linked,omitempty"`
	ID           string   `json:"id,omitempty"`
	Route        string   `json:"route,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Alternatives []string `json:"alternatives,omitempty"`
	Question     string   `json:"question,omitempty"`
	Options      []string `json:"options,omitempty"`
}

const leadReviewInstructions = `
If a business decision needs another team's judgment, first check the available guidance and data. Finish independent work. Use needs_clarification and draft exactly one short review_question, plus review_route from the list below. Give two to six distinct plain-language review_options when there are alternatives. Omit them for a factual reply. Describe the scope without private rows or conversation. The person can edit and send this draft. Never claim a team was contacted or a decision was approved. Missing access, failed queries, an ordinary clarification to the requester and permission to write do not call for a team review. Available destinations: `
const leadReviewFields = `, review_route?:string "One available team for a missing business rule.", review_question?:string "The specific decision this work needs.", review_options?:string[] "Alternative answers for this case."`

func canDraftReview(req Request, resp Response) bool {
	return len(req.ReviewRoutes) > 0 && resp.Status == StatusNeedsClarification && resp.Approval == nil && resp.Refusal == nil && len(resp.Errors) == 0
}

func leadReviewProposal(routes []string, fields map[string]any) *ReviewProposal {
	p := &ReviewProposal{Route: strings.TrimSpace(stringValue(fields["review_route"])), Question: strings.TrimSpace(stringValue(fields["review_question"]))}
	if len(routes) == 0 || (p.Route != "" && !slices.Contains(routes, p.Route)) || p.Question == "" || len(p.Question) > 600 {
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
