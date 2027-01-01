package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var leadArtifactQuery = gql.From("gj_artifacts").Named("lead_artifacts").
	Where(gql.Eq("kind", gql.Param("kind"))).OrderBy(gql.Asc("name")).Limit(maxLeadArtifactRows).
	Select("id", "name", "kind", "description", "content", "tier", "updated_at")

var leadRememberMutation = gql.From("gj_artifacts").Named("lead_remember").
	Insert(gql.Values{"kind": artifactKindMemory, "content": gql.Param("content")}).
	Returning("id", "content")

// graphLeadStore is the lead's view of the caller's skills and memories. It
// reads and writes them through the graph, as the caller: the same
// gj_artifacts queries and mutations a GUI would send, under the same
// identity, tiers, caps and policy.
type graphLeadStore struct {
	s *graphjinService
}

// leadStore returns the store for a lead run, or nil when the deployment
// keeps neither skills nor memories.
func (s *graphjinService) leadStore() gjagent.LeadStore {
	if !s.skillsEnabled() && !s.memoryEnabled() {
		return nil
	}
	return graphLeadStore{s: s}
}

// maxLeadArtifactRows bounds one listing; owners are capped well below it.
const maxLeadArtifactRows = 500

func (st graphLeadStore) Skills(ctx context.Context) ([]gjagent.SkillDoc, error) {
	if !st.s.skillsEnabled() {
		return nil, nil
	}
	rows, err := st.artifacts(ctx, artifactKindSkill)
	if err != nil {
		return nil, err
	}
	out := make([]gjagent.SkillDoc, 0, len(rows))
	for _, row := range rows {
		out = append(out, gjagent.SkillDoc{
			ID:          stringMapValue(row, "id"),
			Name:        stringMapValue(row, "name"),
			Description: stringMapValue(row, "description"),
			Content:     stringMapValue(row, "content"),
		})
	}
	return out, nil
}

func (st graphLeadStore) RecallMemories(ctx context.Context, query string, limit int) ([]gjagent.MemoryDoc, error) {
	if privateMemoryBlocked(ctx) || !st.s.memoryEnabled() {
		return nil, nil
	}
	var rows []map[string]any
	var err error
	if botID, scoped := ctx.Value(botMemoryKey{}).(string); scoped {
		if botID == "" {
			return nil, nil
		}
		rows, err = st.s.recallBotNotes(ctx, botID)
	} else {
		rows, err = st.artifacts(ctx, artifactKindMemory)
	}
	if err != nil {
		return nil, err
	}
	var ranked []map[string]any
	if strings.TrimSpace(query) == "" {
		ranked = standingMemoryRows(rows, limit)
	} else if ranked, err = st.s.rankMemoryRows(ctx, rows, query, limit); err != nil {
		return nil, err
	}
	out := make([]gjagent.MemoryDoc, 0, len(ranked))
	for _, row := range ranked {
		out = append(out, gjagent.MemoryDoc{ID: stringMapValue(row, "id"), Content: stringMapValue(row, "content")})
	}
	if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil && len(out) > 0 {
		rec.mu.Lock()
		for _, doc := range out {
			rec.audit.Inputs.notes([]string{reviewKey(doc.ID, doc.Content)})
		}
		rec.mu.Unlock()
	}
	return out, nil
}

func (st graphLeadStore) Remember(ctx context.Context, content string) (gjagent.MemoryDoc, error) {
	if privateMemoryBlocked(ctx) {
		return gjagent.MemoryDoc{}, errMemoryNotFound
	}
	if !st.s.memoryEnabled() {
		return gjagent.MemoryDoc{}, fmt.Errorf("agent memory is disabled: set memory.enabled")
	}
	if botID, scoped := ctx.Value(botMemoryKey{}).(string); scoped {
		if botID == "" {
			return gjagent.MemoryDoc{}, errMemoryNotFound
		}
		// A fact derived from a shared personal note must not outlive its
		// consent by becoming an independent specialist memory.
		if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil {
			rec.mu.Lock()
			restricted := rec.audit.Inputs.Isolated
			keys := append([]string(nil), rec.audit.Inputs.NoteKeys...)
			rec.mu.Unlock()
			if restricted {
				return gjagent.MemoryDoc{}, errMemoryNotFound
			}
			if len(keys) != 0 {
				own, err := st.s.botMemories(ctx, botID)
				if err != nil {
					return gjagent.MemoryDoc{}, errMemoryNotFound
				}
				available := noteKeySet(own)
				for _, key := range keys {
					if !available[key] {
						return gjagent.MemoryDoc{}, errMemoryNotFound
					}
				}
			}
		} else if runThreadFrom(ctx).runID != "" {
			// Without an audit we cannot exclude a personal note from the
			// inputs. Only a private bot notebook is safe to write.
			choice, err := st.s.botMemoryChoice(ctx, botID)
			if err != nil || choice.Mode != "private" {
				return gjagent.MemoryDoc{}, errMemoryNotFound
			}
		}
		return st.s.saveBotMemory(ctx, botID, content)
	}
	var out struct {
		Row json.RawMessage `json:"gj_artifacts"`
	}
	err := st.graphql(ctx, leadRememberMutation, gql.Vars{"content": content}, &out)
	if err != nil {
		return gjagent.MemoryDoc{}, err
	}
	// A single-row insert returns an object; tolerate a one-row list too.
	var row map[string]any
	if json.Unmarshal(out.Row, &row) != nil {
		var rows []map[string]any
		if json.Unmarshal(out.Row, &rows) == nil && len(rows) != 0 {
			row = rows[0]
		}
	}
	if stringMapValue(row, "id") == "" {
		return gjagent.MemoryDoc{}, fmt.Errorf("memory was not saved")
	}
	return gjagent.MemoryDoc{ID: stringMapValue(row, "id"), Content: stringMapValue(row, "content")}, nil
}

// standingMemoryRows is the caller's most recently updated memories within
// the recall byte budget.
func standingMemoryRows(rows []map[string]any, limit int) []map[string]any {
	sorted := append([]map[string]any(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return stringMapValue(sorted[i], "updated_at") > stringMapValue(sorted[j], "updated_at")
	})
	out := make([]map[string]any, 0, limit)
	used := 0
	for _, row := range sorted {
		if len(out) == limit {
			break
		}
		content := stringMapValue(row, "content")
		if used+len(content) > maxRecalledMemoryBytes {
			continue
		}
		used += len(content)
		out = append(out, row)
	}
	return out
}

// artifacts lists the caller's visible rows of one kind.
func (st graphLeadStore) artifacts(ctx context.Context, kind string) ([]map[string]any, error) {
	var out struct {
		Rows []map[string]any `json:"gj_artifacts"`
	}
	// Only the lead's own fixed catalog probe can attest that no private
	// document was returned. Keep the execution in the detailed audit.
	lookup := &leadCatalogLookup{kind: kind}
	ctx = context.WithValue(ctx, leadLookupKey{}, lookup)
	err := st.graphql(ctx, leadArtifactQuery, gql.Vars{"kind": kind}, &out)
	managed, _ := ctx.Value(managedSkillCatalogKey{}).(bool)
	lookup.empty.Store(!managed && err == nil && out.Rows != nil && len(out.Rows) == 0)
	if rec, _ := ctx.Value(contextInspectorKey{}).(*runAuditRecorder); rec != nil && kind == artifactKindSkill && err == nil && len(out.Rows) > 0 {
		d := historyDependencies{SkillKey: hashString(jsonText(out.Rows))}
		rec.mu.Lock()
		rec.audit.Inputs.inherit(d)
		rec.mu.Unlock()
	}

	return out.Rows, err
}

func (st graphLeadStore) graphql(ctx context.Context, query gql.Query, vars gql.Vars, out any) error {
	if _, ok := artifactUserID(ctx); !ok {
		// Skills and memories are a signed-in caller's own; an anonymous
		// caller has none, which is not an error.
		return nil
	}
	ctx = st.s.applyIdentityContext(ctx)
	res, err := query.Run(ctx, st.s.gj(), vars)
	if err != nil {
		return err
	}
	if len(res.Errors) != 0 {
		return fmt.Errorf("%s", catalogGraphQLErrors(res.Errors))
	}
	return json.Unmarshal(res.Data, out)
}
