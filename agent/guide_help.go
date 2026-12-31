package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dosco/graphjin/core/v4"
)

// GuideResult is intentionally separate from catalog evidence. Neither
// a syntax example nor a hit satisfies a table or write-target lookup.
type GuideResult struct {
	Matches []core.GuideSummary `json:"matches,omitempty"`
	Guide   *core.Guide         `json:"guide,omitempty"`
	Hint    string              `json:"hint,omitempty"`
}

// GuideHelp handles the two documentation modes shared by MCP and workers.
// A nil result and nil error leave the existing topic lookup unchanged.
func GuideHelp(args map[string]any) (*GuideResult, error) {
	_, search := args["search"]
	_, detail := args["id"]
	if !search && !detail {
		return nil, nil
	}
	if _, topic := args["for"]; topic || (search && detail) {
		return nil, fmt.Errorf("graphql_help accepts one of for, search or id")
	}
	key := "search"
	if detail {
		key = "id"
	}
	value, ok := args[key].(string)
	value = strings.TrimSpace(value)
	if !ok || value == "" || len(value) > 512 || !utf8.ValidString(value) {
		return nil, fmt.Errorf("graphql_help %s requires a nonempty string of at most 512 bytes", key)
	}
	if detail {
		g, found := core.LookupGuide(value)
		if !found {
			return nil, fmt.Errorf("unknown guide ID, use graphql_help with search to find a guide")
		}
		return &GuideResult{Guide: &g, Hint: "Examples use illustrative names. Verify schema, policy and available actions in the caller's catalog."}, nil
	}
	hits := core.SearchGuides(value, 4)
	if len(hits) == 0 {
		return &GuideResult{Hint: "No matching guides. Try a shorter task or a directive name."}, nil
	}
	return &GuideResult{Matches: hits, Hint: "Call graphql_help with one returned id for examples, results and limits."}, nil
}
