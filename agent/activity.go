package agent

import "encoding/json"

// DelegationCounts counts logical requests in the settled reply, independent
// of tools, attempts, worker sessions and transport. A missing breakdown
// means no attributable worker evidence.
type DelegationCounts struct {
	Total  int `json:"total"`
	Errors int `json:"errors"`
}

// DelegationCounts reads the same paired results and evidence that leadRun.finish
// produces, including after a checkpoint round trip. Never infer worker
// activity from tool events, usage or arbitrary data returned by a query.
func (r Response) DelegationCounts() *DelegationCounts {
	if r.PermissionContext || r.DocumentContext || r.ConnectorContext {
		return nil
	}
	switch r.Status {
	case StatusAnswered, StatusBlocked, StatusNeedsClarification, StatusNeedsApproval, StatusError:
	default:
		return nil
	}
	data, _ := r.Data.(map[string]any)
	evidence, _ := r.Evidence.(map[string]any)
	results, _ := data["delegations"].([]any)
	refs, _ := evidence["delegations"].([]any)
	if len(results) == 0 || len(results) != len(refs) {
		return nil
	}
	seen := make(map[int]bool, len(results))
	counts := &DelegationCounts{}
	for i, result := range results {
		item, _ := result.(map[string]any)
		ref, _ := refs[i].(map[string]any)
		// Checkpoint uses UseNumber to preserve integer identifiers.
		index := ref["delegate"]
		if n, ok := index.(json.Number); ok {
			value, err := n.Int64()
			if err != nil {
				return nil
			}
			index = value
		}
		id, ok := numberValue(index)
		if !ok || id < 1 || id > leadMaxQuestions || float64(int(id)) != id || seen[int(id)] {
			return nil
		}
		seen[int(id)] = true
		switch item["status"] {
		case StatusError:
			counts.Errors++
		case StatusAnswered, StatusNeedsApproval, StatusNeedsClarification, StatusBlocked:
		default:
			return nil
		}
		counts.Total++
	}
	return counts
}
