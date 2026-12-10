package agent

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	ax "github.com/ax-llm/ax/packages/go"
)

// The reply contract: what every Response from Agent.Run or Lead.Run promises
// its caller, whichever agent produced it and however the run ended.
//
//   - Status is answered, needs_clarification, needs_approval, blocked or
//     error. A status a model invented outside that set is an error, never an
//     answer.
//   - A blocked reply carries a Refusal with a code, and only a blocked reply
//     carries one.
//   - An error reply carries at least one ErrorInfo.
//   - A needs_clarification reply carries its question as Answer and no errors.
//   - A needs_approval reply carries the held write as Approval, and only it
//     does; its answer states, in the engine's words, that nothing changed yet.
//   - An answered reply that speaks of a change waiting for approval, when the
//     turn held none, also says in the engine's words that nothing was
//     proposed this turn.
//
// The agents know different things about why a run was blocked: the worker
// knows its guard violations, the lead knows the refusals and failures of the
// questions it delegated. Each passes what it knows as replyFacts, and the
// rules above are applied here, once, for both. Before this file the lead
// re-implemented them one at a time, and each gap surfaced as a separate bug:
// a dropped refusal, a clarification reported as an error, a failure reported
// as a refusal.
type replyFacts struct {
	// refusal returns the refusal that stands behind a block, or nil.
	refusal func(Response) *Refusal
	// failures are errors from work that failed during the run. A block with
	// no refusal but with failures is reported as the error it was, so a
	// caller never retries a "refusal" that was really a timeout.
	failures []ErrorInfo
	// approval is a write the run held for the user's approval. Unless a
	// guard blocked the run, the reply is needs_approval carrying it.
	approval *Approval
	// guardBlocked is a block a recorded guard stands behind. A model that
	// says "blocked" on its own after holding a write does not hide it: the
	// change still waits for the user, so the reply must say so.
	guardBlocked bool
}

// settleReply makes resp satisfy the reply contract.
func settleReply(resp Response, facts replyFacts) Response {
	resp = normalizeReplyStatus(resp)
	if facts.approval != nil && (resp.Status != StatusBlocked || !facts.guardBlocked) {
		resp.Status = StatusNeedsApproval
		resp.Approval = facts.approval
	}
	if resp.Status == StatusNeedsApproval && resp.Approval == nil {
		resp.Status = StatusError
		resp.Errors = append(resp.Errors, ErrorInfo{
			Message:    "the reply says a change awaits approval but carries no proposal",
			Extensions: map[string]any{"code": "agent_approval_missing"},
		})
	}
	if resp.Status == StatusBlocked && resp.Refusal == nil && facts.refusal != nil {
		resp.Refusal = facts.refusal(resp)
	}
	if resp.Status == StatusBlocked && resp.Refusal == nil && len(facts.failures) != 0 {
		resp.Status = StatusError
		resp.Errors = append(resp.Errors, facts.failures...)
	}
	switch resp.Status {
	case StatusBlocked:
		if resp.Refusal == nil {
			resp.Refusal = unexplainedRefusal(resp)
		}
	case StatusError:
		resp.Refusal = nil
		if len(resp.Errors) == 0 {
			message := strings.TrimSpace(resp.Answer)
			if message == "" {
				message = "the agent run failed without reporting why"
			}
			resp.Errors = []ErrorInfo{{Message: message}}
		}
	case StatusNeedsClarification:
		resp.Refusal = nil
		resp.Errors = nil
	case StatusNeedsApproval:
		// The engine states what is pending: a model's wording could say the
		// change was made. An answer that already carries the engine's sentence
		// (the lead adds its own context around it) is kept.
		resp.Refusal = nil
		resp.Errors = nil
		if sentence := approvalAnswer(resp.Approval); !strings.Contains(resp.Answer, sentence) {
			resp.Answer = sentence
		}
	default:
		resp.Refusal = nil
	}
	if resp.Status != StatusNeedsApproval {
		resp.Approval = nil
	}
	if resp.Status == StatusAnswered && claimsPendingApproval(resp.Answer) && !strings.Contains(resp.Answer, noApprovalHeldSentence) {
		// Only the engine knows whether a change is waiting: it held none, so
		// the reply says that in the engine's words. A model asked to propose
		// a change once read the configuration, sent nothing and answered that
		// the change awaited approval, and the lead repeated it. The sentence
		// is true whenever nothing was held, so a reply that mentions approval
		// for another reason only gains a redundant line.
		resp.Answer = strings.TrimSpace(resp.Answer + "\n\n" + noApprovalHeldSentence)
		resp.Notices = append(resp.Notices, ResponseNotice{
			Kind:    noticeApprovalClaimNotHeld,
			Message: "The reply spoke of a change waiting for approval, but this turn held none.",
			Count:   1,
		})
	}
	return resp
}

const (
	noticeApprovalClaimNotHeld = "approval_claim_not_held"
	// noApprovalHeldSentence is scoped to the turn: a change an earlier turn
	// proposed may still be waiting.
	noApprovalHeldSentence = "No change was proposed for approval in this turn, so nothing new is waiting for approval."
)

// pendingApprovalWords are the words that, in a sentence that also says
// "approval", describe a change as waiting for one.
var pendingApprovalWords = map[string]bool{
	"await": true, "awaits": true, "awaiting": true, "waiting": true, "waits": true, "pending": true,
	"held": true, "holds": true, "needs": true, "requires": true, "until": true, "submitted": true,
}

// claimsPendingApproval reports whether a reply has a sentence that says
// something waits for approval. A sentence that denies it ("nothing is
// pending approval") also matches; the engine's sentence is true then too.
func claimsPendingApproval(answer string) bool {
	for _, sentence := range strings.FieldsFunc(strings.ToLower(answer), func(r rune) bool {
		return r == '.' || r == '!' || r == '?' || r == '\n' || r == ';'
	}) {
		words := strings.FieldsFunc(sentence, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
		})
		approval, pending := false, false
		for _, word := range words {
			approval = approval || word == "approval"
			pending = pending || pendingApprovalWords[word]
		}
		if approval && pending {
			return true
		}
	}
	return false
}

// normalizeReplyStatus maps an empty status to answered and any status
// outside the contract to an error. It runs before the guards as well, so a
// model cannot slip an answer past them under an unknown status.
func normalizeReplyStatus(resp Response) Response {
	switch resp.Status {
	case StatusAnswered, StatusNeedsClarification, StatusBlocked, StatusError, StatusNeedsApproval:
	case "":
		resp.Status = StatusAnswered
	default:
		resp.Errors = append(resp.Errors, ErrorInfo{
			Message:    fmt.Sprintf("the agent replied with status %q, which is not answered, needs_clarification, needs_approval, blocked or error", resp.Status),
			Extensions: map[string]any{"code": "agent_status_invalid"},
		})
		resp.Status = StatusError
	}
	return resp
}

// unexplainedRefusal is the refusal for a block that no guard or delegated
// question explains: it keeps the code of the reply's own error when it has
// one (a model that emitted no runnable code), and is agent_blocked for a
// model that declined on its own.
func unexplainedRefusal(resp Response) *Refusal {
	because := strings.TrimSpace(resp.Answer)
	if because == "" && len(resp.Errors) != 0 {
		because = strings.TrimSpace(resp.Errors[0].Message)
	}
	if because == "" {
		because = "the agent declined the request"
	}
	code := firstErrorCode(resp.Errors)
	if code == "" {
		code = "agent_blocked"
	}
	return &Refusal{
		Code:              code,
		Because:           []string{because},
		LawfulAlternative: "Rephrase the request with the missing details, or ask an operator.",
		Retryable:         true,
	}
}

// firstErrorCode is the code of the first error that carries one.
func firstErrorCode(errors []ErrorInfo) string {
	for _, err := range errors {
		if code := strings.TrimSpace(stringFromMap(err.Extensions, "code")); code != "" {
			return code
		}
	}
	return ""
}

// forwardErrorReply is the reply for an Ax run that ended in an error instead
// of an output. A clarification the model asked for is a reply, not a
// failure; an exhausted step budget and a model that never emitted runnable
// code carry their own codes.
func forwardErrorReply(err error) Response {
	var axErr ax.AxError
	if errors.As(err, &axErr) && axErr.Category == "clarification" {
		return Response{Status: StatusNeedsClarification, Answer: clarificationAnswer(axErr.Payload)}
	}
	if isNoRuntimeCodeError(err) {
		return Response{
			Status: StatusBlocked,
			Answer: "I could not complete the GraphJin agent loop because the model did not emit a runnable action. No unsafe GraphJin execution was performed.",
			Errors: []ErrorInfo{{
				Message:    err.Error(),
				Extensions: map[string]any{"code": "agent_no_runtime_code", "protocol": "graphjin_discovery"},
			}},
		}
	}
	if isActorStepsExhaustedError(err) {
		return Response{Status: StatusError, Errors: []ErrorInfo{{
			Message:    "agent actor loop exceeded max steps",
			Extensions: map[string]any{"code": "agent_actor_steps_exhausted", "retryable": false},
		}}}
	}
	return Response{Status: StatusError, Errors: []ErrorInfo{PublicErrorInfo(err, "", "")}}
}
