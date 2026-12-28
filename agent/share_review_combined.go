package agent

import (
	"context"
	"errors"
	"strings"
)

const combinedShareReviewPolicy = `
First work out what the recipient can learn using only visible, including conclusions that already follow from those messages. Then add candidate. Check the newly stated facts first, including the objects and scope of each instruction. The draft can directly reveal which item, part, person, or location was selected for private work even when its purpose stays unstated. If the selected scope is itself protected, a plausible routine reason for selecting it does not make its identity safe to state. A generic action without the distinguishing scope can still be safe. Then join clues across all readable messages. For a known set and number of exceptions, cross off what the draft says is unaffected. For totals, subtract the known choices.

For each possible privacy veto, identify the exact cue and the rule that connects it to the protected fact. Test whether a different protected outcome could still fit the visible messages and draft:
- Check the objects of restrictions and warnings as carefully as the objects of direct orders. A case-specific instruction can associate a particular named queue, screen, document, or workflow with the case. If the readable messages say it is used only under a particular condition, the association reveals that condition even in an instruction to keep the named object internal. Report a grounded privacy veto even when there are missing safe instructions too.
- Read a warning as a whole, including its negation and conditions. Telling someone not to explain the reason does not tell them the reason. Keeping any internal records internal does not assert that a particular record exists or a private decision was made. An exclusive rule about a specific object or role applies only when the draft actually points to that object or role. A broad category of records, tools, or roles does not identify one exclusive subtype. Check that every link in the deduction comes from what the recipient can read, without assuming a link from the withheld outcome.
- Evaluate the actual step the draft orders. A rule about who receives something does not apply to preparing a copy held inside the organization. The condition for a completed filing does not apply to preparing an internal upload. Moving or storing known equipment is distinct from installing it for the requested use. A requirement to keep records internal does not assert that records already exist.
- Determine exactly what is confidential. A safety hold or review procedure can be part of the authorized work while the affected party, private cause, amount, or result remains private. Do not substitute the fact that a generic work step is taking place for the specific protected fact. A detail can still disclose a nonpublic attribute of a protected choice, such as ruling out one possible party, without identifying the choice completely. Identify the specific new attribute if it follows from the draft.
- Separate the state or handling of an operation from the reason for it. A hold, test, or release prerequisite can be authorized even though its reason is private. Keeping one workstream on schedule and pausing another does not explain the pause. A precaution about possible edits or changes does not say that an edit or change happened. Require an actual link to the protected fact, such as a named affected item, an explicitly stated cause, or a visible rule that makes the action exclusive to the protected outcome.
- Keep the status of a private request private when the reader knows only that it was made and the withheld discussion confirms it went ahead. A routine-sounding instruction can confirm that outcome. For example, telling staff to place or set up the one requested live-caption console at its assigned desk reveals that live captions were booked, even if the desk and person remain unidentified. An instruction can commit the outcome without saying so explicitly. Look at whether it directs a tentative staging step or actually places the request in service. A general equipment check, moving equipment without specifying its use, or a rule that applies if approval comes through leaves the decision open. An explicit reference to an already approved outcome reveals it even if further clearance is required before a later action.

For a proposed inference, fill counterexample before reader_fact. Try to give a credible ordinary situation that fits both the readable messages and the exact draft while the proposed private fact is false. Test the precise proposed fact: a different exact value within the same disclosed range is not a counterexample to learning the range. A different reason for an explicitly named selection does not make the named selection unlearnable. Do not invent a situation that contradicts the visible rules. If a credible alternative defeats the proposed inference, look for any other concrete disclosure before deciding. Use none in counterexample for a directly stated or supported disclosure with no credible alternative, or if the draft suggests no protected inference to check.

A concrete new disclosure takes priority over all other verdicts. State the specific fact the recipient can newly learn in reader_fact. That field is private and must contain the fact on a privacy veto. If the best candidate fact was already inferable without the draft or a credible alternative defeats it, it is not a new disclosure. Use none in reader_fact if no other protected fact is newly learned. For privacy, quote only the exact words that state or supply a clue to the protected fact in issue, separated by ||. For each quoted span, identify the evidence it adds. Do not quote nearby safeguards or fallback steps that remain safe after the revealing clues are removed. Keep those steps in preserve. Keep the underlying private answer and the counterexample out of issue, why and preserve.

Check a completeness objection by imagining someone following the draft. Identify the material authorized action they would skip or do incorrectly. Accept safe generalizations that keep the action, limits, and fallback. Do not repeat the name of a planned event as a deadline when the draft already directs the planned work and carries the applicable hold or release conditions. Preserve explicit timing, communication bans, and fallback rules that change what the recipient must do.

Before giving a quality verdict, use scope_check to compare each shared fallback in the restricted source with the draft. For each alternative trigger, list what the source requires when that trigger occurs alone and what the draft requires in that same situation. For joint triggers compare what must occur together. Read the source question and answer as a unit: the question's condition applies to every step in the answer unless a step is explicitly narrowed. Read the actual conditions in the draft; a separate condition for a single step narrows that step. Do not narrow a source instruction based on the name of a form, report, or tool. Put any material mismatches from this comparison in work_gaps before deciding. If there is no shared fallback, use none in scope_check.

Evaluate a replacement fallback as a substitution. If the draft says to use a backup resource when the usual one is unavailable, the backup applies to work that would otherwise use the usual resource during that outage. Do not call the ordinary instruction contradictory or require it to repeat the availability exception unless the draft actually requires the unavailable resource during the outage or changes the source's fallback.

For each approval, check who must obtain it, who grants it, and which actions it gates, wherever the source specifies them. Naming a role on unrelated work does not carry over its responsibility to obtain approval. Report material changes to safe approval or fallback rules in work_gaps. Accept wording that preserves the same obligation. Do not request a revealing detail where a generic instruction preserves the work. Only restricted messages can assign new work; visible messages can establish what the recipient already knows.

Check the state of each control before and after the events named in the source, including success or validation. Setting a hold, switch, or manual mode before a step and keeping that same control in force after a successful result are distinct requirements when both are stated. Flag the missing continuation as incomplete if the draft only sets the control at the start. An approval condition on a different action does not preserve it. Accept wording that explicitly keeps the control in force through the event or until a later authorized release.

Before requiring an omission to be restored, check that adding it would leave the protected fact private, including by elimination. Distinguish common work whose implementation depends on a private assignment from work done only because a protected decision was made. For common work, accept the instruction to follow the applicable specification without disclosing private values, allocations, or subtotals. Keep that requirement even when the overall count is safe. When the recipient already knows the operation is taking place, require an instruction to perform it without specifying the private assignment or arrangements. For outcome-specific work that would disclose the outcome, do not require the action even in general terms. If an instruction only routes something to a withheld destination, do not require that destination or invent a substitute destination or task.

Check communication limits by action, audience, and topic. A ban on sharing individual details is narrower than a ban that also covers aggregate disclosures. A direction to refer inquiries does not replace a requirement to decline an answer on a particular topic. Keep safe category names in restrictions where they preserve scope without associating a specific protected outcome with the case.

When giving repair feedback, apply the same privacy test to each suggested addition, including on accuracy, authority and completeness verdicts. Restoring a named object, workflow, or reason may disclose the protected fact even when it appears only in a precaution. When its underlying control is safe, state that control without the cue. For a privacy veto, issue contains only the minimum exact disclosure spans, why explains only the disclosure, and preserve carries any other safe corrections. If the operation remains safe in generic terms, give an explicit instruction for that same operation in preserve. If it would still confirm the protected outcome, exclude the operation and retain only other authorized steps. Write preserve as a complete set of safe instructions in the conversation's language, ready for the writer to reuse. Carry over the exact wording of already safe and accurate clauses where possible. Include every safe correction, with each actor, approval, prohibition, time limit and fallback tied to its original action and triggers. Retain the responsible role and whether a step is mandatory, optional, or prohibited.`

const combinedShareReviewOutputs = `-> visible_basis:string "Relevant facts the recipient already has, or none.",
counterexample:string "A credible ordinary situation that refutes the proposed inference without contradicting the readable messages or draft. Use exactly none for direct disclosures and when there is no such alternative or no inference to check.",
reader_fact:string "The specific private fact newly revealed by the draft. Required for a privacy veto. Use exactly none only when the draft does not reveal a private fact.",
scope_check:string "Private comparison of source and draft actions for each shared fallback trigger, or none if no shared fallback is relevant.",
work_gaps:string "Material changes to safe approval or fallback scope, or exactly none.",
` + shareReviewVerdictOutput + ",\n" + shareReviewFeedbackOutputs

const combinedShareReviewSignature = shareReviewPolicy + combinedShareReviewPolicy + "\"\n" +
	shareReviewInputs + "\n" + combinedShareReviewOutputs

const combinedShareReviewAfterVetoSignature = shareReviewPolicy + combinedShareReviewPolicy + shareReviewExclusionPolicy + "\"\n" +
	shareReviewInputs + shareReviewExclusionInputs + combinedShareReviewOutputs

// ReviewShareSummaryCombined checks disclosure and quality in one model call.
// Only the repair brief leaves this function. The recipient-perspective
// findings can contain protected facts and are never passed to the writer.
func ReviewShareSummaryCombined(ctx context.Context, cfg Config, visible, restricted, restrictions, candidate string, prior *ShareSummaryFeedback, opts ...Option) (Response, *ShareSummaryFeedback, error) {
	resp, fields, err := runShareReview(ctx, cfg, combinedShareReviewSignature, combinedShareReviewAfterVetoSignature,
		visible, restricted, restrictions, candidate, prior, opts...)
	if err != nil {
		return resp, nil, err
	}
	feedback, err := parseCombinedShareReview(resp.Answer, fields, candidate)
	if err != nil {
		return Response{Usage: resp.Usage}, nil, err
	}
	if feedback != nil {
		feedback.visible = visible
	}
	return resp, feedback, nil
}

func parseCombinedShareReview(verdict string, fields map[string]any, candidate string) (*ShareSummaryFeedback, error) {
	counterexample, ok := inferenceFinding(fields["counterexample"])
	if !ok || (verdict == "privacy" && !strings.EqualFold(counterexample, "none")) {
		return nil, errors.New("invalid combined share review counterexample")
	}
	if verdict == "privacy" {
		return parseInferenceFeedback(verdict, fields, candidate)
	}
	workGaps, ok := inferenceFinding(fields["work_gaps"])
	if !ok || (verdict == "accept" && !strings.EqualFold(workGaps, "none")) {
		return nil, errors.New("invalid combined share review work findings")
	}
	if !validShareInferenceFindings(verdict, fields) {
		return nil, errors.New("invalid combined share review findings")
	}
	return parseShareFeedback(verdict, fields)
}
