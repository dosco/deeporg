package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

// A worker can use these literals in JavaScript instead of transcribing long
// opaque IDs. Only explicitly labelled revisions from this instruction are
// eligible. They are neither verified records nor evidence of permission.
const metricReferencesKey = "_graphjin_metric_ids"

var labelledMetricID = regexp.MustCompile(`(?i)\bmetric(?:[ _-]+revision(?:[ _-]+id)?|[ _-]+id)\b["']?\s*[:=]?\s*["']?([a-f0-9]{32})\b`)

const metricReferencesHint = "For a saved metric, use inputs.context." + metricReferencesKey +
	" in JavaScript. These are the exact metric IDs labelled in this request in order of appearance, starting at index 0. Match each to its requested constraint. Pass the array value as metric_id, never retype a long ID or guess a replacement. Preserve the same IDs on submission."

func bindMetricReferences(context map[string]any, instruction string) bool {
	// An attachment, replay or previous turn cannot supply this binding.
	delete(context, metricReferencesKey)
	// Bound the extra context. If there are too many references, do not
	// provide a partial list that might shift the meaning of an index.
	ids := requestMetricIDs(instruction)
	if len(ids) == 0 {
		return false
	}
	context[metricReferencesKey] = ids
	return true
}

func requestMetricIDs(instruction string) []string {
	matches := labelledMetricID.FindAllStringSubmatch(instruction, 9)
	if len(matches) == 0 || len(matches) > 8 {
		return nil
	}
	ids := make([]string, len(matches))
	for i, match := range matches {
		ids[i] = match[1]
	}
	return ids
}

// Point out a transcription mismatch on a failed comparison only. Do not
// pick an ID for the worker, reveal catalog values, or replay an operation.
func comparisonReferenceError(err error, instruction string, raw any) error {
	if raw == nil {
		return err
	}
	ids := requestMetricIDs(instruction)
	if len(ids) == 0 {
		return err
	}
	var expect map[string]any
	if text, ok := raw.(string); ok {
		if json.Unmarshal([]byte(text), &expect) != nil {
			return err
		}
	} else {
		expect = mapValue(raw)
	}
	spec := mapValue(expect["scenarios"])
	if spec == nil || spec["select"] != nil {
		return err
	}
	for i, bound := range append([]any{expect}, anySlice(spec["constraints"])...) {
		id, _ := mapValue(bound)["metric_id"].(string)
		if id != "" && !slices.Contains(ids, id) {
			field := "expect.metric_id"
			if i > 0 {
				field = fmt.Sprintf("expect.scenarios.constraints[%d].metric_id", i-1)
			}
			return fmt.Errorf("%w. %s differs from the labelled IDs in the request. Check inputs.context.%s against the original request. Never substitute another metric or drop a limit", err, field, metricReferencesKey)
		}
	}
	return err
}
