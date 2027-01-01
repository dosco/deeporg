package catalog

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// GuideSummary is a compact search hit. IDs of language guides are catalog IDs.
type GuideSummary struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	When  string `json:"when"`
}

// GuideArgument omits absent fields in the compact tool response. The older
// feature_spec catalog JSON retains its original keys and null values.
type GuideArgument struct {
	Name     string   `json:"name"`
	Type     string   `json:"type,omitempty"`
	Required bool     `json:"required,omitempty"`
	Values   []string `json:"values,omitempty"`
	Summary  string   `json:"summary,omitempty"`
}

// Guide documents one operation. All names in examples are illustrative.
// A guide carries no information about the caller's data or permissions.
type Guide struct {
	GuideSummary
	Language  string          `json:"language"`
	Questions []string        `json:"questions,omitempty"`
	Summary   string          `json:"summary"`
	Arguments []GuideArgument `json:"arguments,omitempty"`
	Examples  []GuideExample  `json:"examples"`
	Outcome   string          `json:"outcome"`
	Limits    []string        `json:"limits,omitempty"`
	Related   []string        `json:"related,omitempty"`
}

// GuideExample pairs a document or snippet with illustrative variable values.
type GuideExample struct {
	Code      string          `json:"code"`
	Variables json.RawMessage `json:"variables,omitempty"`
}

// Markdown renders the same information as the structured detail response.
func (g Guide) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\n%s\n\n%s\n", g.Title, g.When, g.Summary)
	if len(g.Questions) > 0 {
		b.WriteString("\n### Questions this guide can help with\n\n")
		for _, q := range g.Questions {
			fmt.Fprintf(&b, "- %s\n", q)
		}
	}
	if len(g.Arguments) > 0 {
		b.WriteString("\n### Arguments\n\n")
		for _, a := range g.Arguments {
			fmt.Fprintf(&b, "- `%s`", a.Name)
			if a.Type != "" {
				fmt.Fprintf(&b, " (%s)", a.Type)
			}
			if a.Required {
				b.WriteString(" **required**")
			}
			if len(a.Values) > 0 {
				fmt.Fprintf(&b, " · %s", strings.Join(a.Values, ", "))
			}
			if a.Summary != "" {
				b.WriteString(" " + a.Summary)
			}
			b.WriteByte('\n')
		}
	}
	for _, example := range g.Examples {
		fmt.Fprintf(&b, "\n```%s\n%s\n```\n", g.Language, example.Code)
		if len(example.Variables) != 0 {
			fmt.Fprintf(&b, "\nExample variables\n\n```json\n%s\n```\n", example.Variables)
		}
	}
	fmt.Fprintf(&b, "\n%s\n", g.Outcome)
	if len(g.Limits) > 0 {
		b.WriteString("\n### Limits and common mistakes\n\n")
		for _, item := range g.Limits {
			fmt.Fprintf(&b, "- %s\n", item)
		}
	}
	if len(g.Related) > 0 {
		fmt.Fprintf(&b, "\n### Related guides\n\n%s\n", strings.Join(g.Related, ", "))
	}
	return b.String()
}

type guideEntry struct {
	guide Guide
	terms map[string]int
}

var guideIndex = buildGuides()

func buildGuides() map[string]guideEntry {
	entries := make(map[string]guideEntry)
	add := func(g Guide, keywords string) {
		terms := make(map[string]int)
		index := func(text string, weight int) {
			prev := ""
			for _, token := range tokenizeCatalogText(text) {
				k := singular(token)
				terms[k] = max(terms[k], weight)
				// Preserve meaningful pairs such as "group by" and "as of"
				// even though by/of carry little weight on their own.
				if prev != "" {
					pair := prev + " " + k
					terms[pair] = max(terms[pair], weight)
				}
				prev = k
			}
		}
		// Index each question independently. Joining them would allow a
		// phrase to match across the boundary between unrelated examples.
		g.Questions = guideQuestions[g.ID]
		for _, q := range g.Questions {
			index(q, 6)
		}
		index(g.ID, 10)
		index(g.Title, 10)
		index(g.When, 8)
		index(keywords, 8)
		index(g.Summary, 3)
		index(g.Outcome, 3)
		for _, arg := range g.Arguments {
			index(arg.Name, 6)
			index(strings.Join(arg.Values, " "), 3)
		}
		for _, example := range g.Examples {
			index(example.Code, 1)
		}
		entries[g.ID] = guideEntry{g, terms}
	}
	for _, f := range languageFeatures {
		lesson := languageLessons[f.ID]
		g := Guide{
			GuideSummary: GuideSummary{"language:" + f.ID, f.Name, lesson.when},
			Language:     "graphql", Summary: f.Summary,
			Outcome: lesson.outcome, Limits: slices.Clone(f.CommonMistakes),
		}
		for i, code := range f.Examples {
			ex := GuideExample{Code: code}
			if vars := languageBindings[f.ID]; i < len(vars) && vars[i] != "" {
				ex.Variables = json.RawMessage(vars[i])
			}
			g.Examples = append(g.Examples, ex)
		}
		for _, arg := range f.Arguments {
			g.Arguments = append(g.Arguments, GuideArgument(arg))
		}
		if f.DialectSupport != "" {
			g.Limits = append(g.Limits, f.DialectSupport)
		}
		if lesson.limit != "" {
			g.Limits = append(g.Limits, lesson.limit)
		}
		for _, id := range strings.Fields(lesson.related) {
			g.Related = append(g.Related, "language:"+id)
		}
		add(g, lesson.terms)
	}
	for _, g := range goGuides {
		add(g, "")
	}
	return entries
}

// LookupGuide returns an independent copy. The immutable index is shared by
// callers, so copying just the top-level struct would let a reader edit help.
func LookupGuide(id string) (Guide, bool) {
	entry, ok := guideIndex[strings.TrimSpace(id)]
	if !ok {
		return Guide{}, false
	}
	g := entry.guide
	g.Questions = slices.Clone(g.Questions)
	g.Arguments = slices.Clone(g.Arguments)
	for i := range g.Arguments {
		g.Arguments[i].Values = slices.Clone(g.Arguments[i].Values)
	}
	g.Examples = slices.Clone(g.Examples)
	for i := range g.Examples {
		g.Examples[i].Variables = slices.Clone(g.Examples[i].Variables)
	}
	g.Limits = slices.Clone(g.Limits)
	g.Related = slices.Clone(g.Related)
	return g, true
}

// SearchGuides ranks documentation separately from user data. Match exact
// identifiers first, then intent and syntax. An empty search browses by ID.
func SearchGuides(search string, limit int) []GuideSummary {
	search = strings.TrimSpace(search)
	tokens := tokenizeCatalogText(search)
	terms := singulars(tokens)
	for i := 1; i < len(tokens); i++ {
		terms = append(terms, singular(tokens[i-1])+" "+singular(tokens[i]))
	}
	terms = uniqueTokens(terms)
	type hit struct {
		id    string
		score int
	}
	hits := make([]hit, 0, len(guideIndex))
	for id, entry := range guideIndex {
		score := 0
		for _, term := range terms {
			switch term {
			case "the", "a", "an", "i", "we", "to", "in", "on", "are", "is", "of", "for", "and", "with", "my", "how", "do", "can", "what", "when", "by", "or", "it", "from", "this", "that", "me", "use", "get", "without", "which", "should", "graphql":
				continue
			}
			score += entry.terms[term]
		}
		if strings.EqualFold(search, id) || strings.EqualFold(search, entry.guide.Title) {
			score += 10000
		}
		if score > 0 || search == "" {
			hits = append(hits, hit{id, score})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.id, b.id)
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]GuideSummary, len(hits))
	for i, h := range hits {
		out[i] = guideIndex[h.id].guide.GuideSummary
	}
	return out
}
