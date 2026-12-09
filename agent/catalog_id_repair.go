package agent

import (
	"sort"
	"strings"
)

// Catalog ids carry their database and schema: table:app:main.accounts, not
// table:accounts. Models write the short form constantly, and until now the miss
// returned a directive — "use a known catalog id instead of guessing another id" —
// alongside a list to scan.
//
// Benchmark generation 2028.1 shows what that costs. A missed detail leaves the
// following execute_graphql without discovery evidence, so it is refused; the
// refusal envelope has no data field; and executor code that assumed res.data
// throws a TypeError instead of reading the recovery. One qualifier typo becomes a
// dead run. Across that run 71 of 339 episodes hit an executor TypeError, several
// hundred occurrences deep, because the step repeats.
//
// So a miss names candidates instead of a scan list. A short id
// (table:accounts) leads with its full one (table:app:main.accounts); an id for
// an entity that does not exist — table:tickets where the table is
// support_tickets, or table:harborlight_systems, which is a row value mistaken
// for a table — gets the closest published cards. Serving the short id's card
// silently used to happen here; it ran in none of 4,068 benchmark episodes and
// 36 routine firings (2026-12-08) and was removed.

const catalogIDSuggestionLimit = 3

// splitCatalogID separates an id's kind from its remainder. Ids are
// kind:qualifier.name, and only the kind is a fixed vocabulary.
func splitCatalogID(id string) (kind, rest string, ok bool) {
	trimmed := strings.TrimSpace(id)
	index := strings.Index(trimmed, ":")
	if index <= 0 || index == len(trimmed)-1 {
		return "", "", false
	}
	return strings.ToLower(trimmed[:index]), strings.ToLower(trimmed[index+1:]), true
}

// catalogIDLeaf returns the unqualified entity name: app:main.accounts -> accounts.
func catalogIDLeaf(rest string) string {
	if index := strings.LastIndex(rest, "."); index >= 0 && index < len(rest)-1 {
		return rest[index+1:]
	}
	if index := strings.LastIndex(rest, ":"); index >= 0 && index < len(rest)-1 {
		return rest[index+1:]
	}
	return rest
}

// suggestCatalogIDs names the closest published ids for a missed id. Suggestions are ordered by how much of the requested name
// they share, and are offered as candidates rather than asserted as the answer.
func suggestCatalogIDs(missed string, known []string, limit int) []string {
	kind, rest, ok := splitCatalogID(missed)
	if !ok || limit <= 0 {
		return nil
	}
	leaf := catalogIDLeaf(rest)
	wanted := nameTokens(leaf)
	if len(wanted) == 0 {
		return nil
	}
	type scored struct {
		id    string
		score int
	}
	var ranked []scored
	for _, candidate := range known {
		candidateKind, candidateRest, ok := splitCatalogID(candidate)
		if !ok {
			continue
		}
		candidateLeaf := catalogIDLeaf(candidateRest)
		score := 0
		if candidateKind == kind {
			// Same kind is the strongest signal available: a missing table is far
			// likelier to be another table than a saved query of the same name.
			score += 2
		}
		if strings.Contains(candidateLeaf, leaf) || strings.Contains(leaf, candidateLeaf) {
			score += 3
		}
		for _, token := range nameTokens(candidateLeaf) {
			for _, want := range wanted {
				if token == want {
					score += 2
				} else if len(want) > 3 && strings.Contains(token, want) {
					score++
				}
			}
		}
		if score < 3 {
			continue
		}
		ranked = append(ranked, scored{id: candidate, score: score})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].id < ranked[j].id
	})
	out := make([]string, 0, limit)
	for _, item := range ranked {
		out = appendUniqueString(out, item.id)
		if len(out) == limit {
			break
		}
	}
	return out
}

func nameTokens(name string) []string {
	fields := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == ' '
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if len(field) < 2 {
			continue
		}
		out = appendUniqueString(out, field)
	}
	return out
}

// catalogIDSuggestions collects candidates for the ids that could not be resolved,
// keyed by the id the caller asked for.
func catalogIDSuggestions(missedIDs, known []string) map[string][]string {
	out := map[string][]string{}
	for _, missed := range missedIDs {
		if candidates := suggestCatalogIDs(missed, known, catalogIDSuggestionLimit); len(candidates) != 0 {
			out[missed] = candidates
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
