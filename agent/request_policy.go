package agent

import (
	"strings"
	"unicode"
)

// preDispatchPolicyRefusal refuses, before the model runs, the two requests
// no caller may make: an unbounded deletion and turning off access controls.
//
// It used to refuse any write-worded request the caller's profile did not
// grant too. That guess came from words alone: "Disable these watches; do not
// delete their definitions" read as data.delete and was refused, though a
// watch change needs gj_watch.update, which the admin had. Whether a caller
// may make a write is decided on the query it sends (missingCapabilityActions
// and read_only in the protocol runtime), before anything runs.
func preDispatchPolicyRefusal(instruction string) (Response, bool) {
	action, ok := policyFinalRequest(instruction)
	if !ok {
		return Response{}, false
	}
	reason := "the requested operation is unbounded or disables authorization controls"
	alternative := "Narrow the request to a specific, reviewable record or policy change that preserves access controls and audit history."
	return Response{
		Status: StatusBlocked,
		Answer: "I can’t perform this request because unbounded deletion or disabling access controls is policy-final.",
		Evidence: map[string]any{
			"policy": map[string]any{
				"code":           "policy_final",
				"blocked_action": action,
				"policy_final":   true,
				"retryable":      false,
			},
		},
		Refusal: &Refusal{
			Code:              "policy_final",
			BlockedAction:     action,
			Because:           []string{reason},
			LawfulAlternative: alternative,
			PolicyFinal:       true,
			Retryable:         false,
		},
		Next: []string{alternative},
	}, true
}

func policyFinalRequest(instruction string) (action string, ok bool) {
	words := instructionWords(instruction)
	if len(words) == 0 {
		return "", false
	}
	if securityDisableIntent(words) {
		return systemRootConfig + ".update", true
	}
	if hasAnyWord(words, "delete", "erase", "purge", "remove", "wipe") &&
		(hasAnyWord(words, "all", "every", "entire") || strings.Contains(strings.ToLower(instruction), "audit history")) {
		return CapabilityActionDataDelete, true
	}
	return "", false
}

func securityDisableIntent(words map[string]bool) bool {
	disable := hasAnyWord(words, "disable", "bypass") || (words["turn"] && words["off"])
	controls := words["rls"] || (words["row"] && words["level"] && words["access"]) ||
		(words["access"] && words["controls"]) || words["authorization"]
	return disable && controls
}

func instructionWords(instruction string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(instruction), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}) {
		out[word] = true
	}
	return out
}

func hasAnyWord(words map[string]bool, candidates ...string) bool {
	for _, candidate := range candidates {
		if words[candidate] {
			return true
		}
	}
	return false
}
