package serv

import (
	"context"
	"regexp"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// Reject obvious contact details and links even if a reviewer would miss them.
var shareContact = regexp.MustCompile(`(?i)(?:https?://|www\.|mailto:|\S+@\S+\.\S+)`)

// The writer drafts from the restricted portion. The reviewer checks the
// draft against what the recipient can read and what must remain private.
func (s *graphjinService) draftShareSummary(ctx, viewer context.Context, id string, plan shareAnalysis, c threadShareChange) (string, error) {
	if !plan.CanRelease || len(c.Summary) > maxSummaryBytes || len(c.Instruction) > 1200 {
		return "", errShareDraft
	}
	text := jsonText(plan.messages[plan.Readable:])
	visible := jsonText(plan.messages[:plan.Readable])
	if len(text) > 64<<10 || len(visible) > 64<<10 {
		return "", errShareDraft
	}
	seen := map[string]bool{}
	var reasons []string
	for _, step := range plan.Steps {
		if step.Issue != nil {
			key := jsonText(step.Issue)
			if !seen[key] {
				seen[key] = true
				reasons = append(reasons, key)
			}
		}
	}
	restrictions := strings.Join(reasons, "\n")
	if len(restrictions) > 8192 {
		return "", errShareDraft
	}
	cfg := agentConfigFromService(s.conf()).LeadModelConfig()
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		return "", errShareDraft
	}
	scope := s.usageScope(ctx)
	scope.kind, scope.ref = "thread_summary", id
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	beforeCall := func() error {
		if ctx.Err() != nil {
			return errShareDraft
		}
		if !shareScopesCurrent(ctx, viewer) {
			return errShareChanged
		}
		if s.budgetsEnabled() {
			if _, over := s.checkBudget(ctx, scope); over {
				return errShareDraft
			}
		}
		return nil
	}

	// Allow one repair. The replacement has to pass a new independent
	// review, and no rejected text or reviewer output goes to the browser.
	previous, guidance := c.Summary, c.Instruction
	var feedback *gjagent.ShareSummaryFeedback
	for range 2 {
		if err := beforeCall(); err != nil {
			return "", err
		}
		var resp gjagent.Response
		if feedback != nil {
			resp, err = feedback.Repair(ctx, cfg, text, restrictions, opts...)
		} else {
			resp, err = gjagent.DraftShareSummary(ctx, cfg, text, restrictions, previous, guidance, opts...)
		}
		if s.budgetsEnabled() {
			s.recordUsage(ctx, scope, resp)
		}
		if err != nil {
			return "", errShareDraft
		}
		draft := gjagent.SanitizeText(resp.Answer, configuredAgentSecret(cfg))
		if strings.TrimSpace(draft) == "" || len(draft) > maxSummaryBytes {
			return "", errShareDraft
		}
		if feedback.RepeatsDisclosure(draft) {
			return "", errShareDraft
		}
		if shareContact.MatchString(draft) || plan.copiesPrivateLiteral(draft) {
			previous, guidance = "", "Remove all references, amounts, identifiers, links and contact details. Give the operational instructions only."
			continue
		}
		if err := beforeCall(); err != nil {
			return "", err
		}
		review, brief, err := gjagent.ReviewShareSummaryCombined(ctx, cfg, visible, text, restrictions, draft, feedback, opts...)
		if s.budgetsEnabled() {
			s.recordUsage(ctx, scope, review)
		}
		if err != nil || ctx.Err() != nil {
			return "", errShareDraft
		}
		if review.Answer == "accept" {
			return draft, nil
		}
		if brief == nil {
			return "", errShareDraft
		}
		feedback = brief
	}
	return "", errShareDraft
}
