package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type definitionSuggestion struct {
	Entry    gjagent.BusinessDefinition `json:"entry"`
	Question string                     `json:"question"`
}

var errDraftUnavailable = errors.New("a draft could not be generated, check the model and usage budget or enter a definition manually")

func (s *graphjinService) canDraftDefinition(ctx context.Context) bool {
	cfg := agentConfigFromService(s.conf()).LeadModelConfig()
	return s.conf().agenticSurfaceEnabled() && (s.agentClientFactory != nil || cfg.APIKeyConfigured()) && len(s.definitionTeams(ctx)) > 0
}

func (s *graphjinService) suggestDefinition(ctx context.Context, snap *core.CatalogSnapshot, id string, b definitionBook, cmd definitionCommand) (*definitionSuggestion, error) {
	if cmd.AccessRevision == "" || cmd.AccessRevision != workspaceScope(ctx).version || cmd.Revision != b.Revision {
		return nil, errOperatingConflict
	}
	card, ok := s.definitionCard(ctx, snap, id)
	if !ok || cmd.Entry != nil || cmd.Team != "" || cmd.Version != "" || !s.canDraftDefinition(ctx) || isAgentCaller(ctx) || !core.SourceAccessStillCurrent(ctx) {
		return nil, errDefinitionAccess
	}
	schema, err := s.gj().GetTableSchemaFor(ctx, card.DatabaseName, card.TableName)
	if err != nil || schema == nil {
		return nil, errDefinitionAccess
	}
	fields := map[string]string{}
	for _, c := range schema.Columns {
		if card.ColumnName == "" || c.Name == card.ColumnName {
			fields[c.Name] = c.Type
		}
		if len(fields) == 32 {
			break
		}
	}
	raw, _ := json.Marshal(map[string]any{"kind": card.Kind, "table": card.TableName, "column": card.ColumnName, "fields": fields})
	if len(raw) > 8192 || len(fields) == 0 {
		return nil, errDraftUnavailable
	}
	field, err := s.draftFields(ctx, func(ctx context.Context, cfg gjagent.Config, opts ...gjagent.Option) (gjagent.Response, map[string]any, error) {
		return gjagent.DraftDefinition(ctx, cfg, string(raw), opts...)
	})
	if err != nil {
		return nil, err
	}
	entry := gjagent.BusinessDefinition{CardID: id, Name: field("term"), Meaning: field("meaning")}
	q := field("question")
	if entry.Name == "" || entry.Meaning == "" || q == "" || !validDefinitionField(entry.Name, 80) || !validDefinitionField(entry.Meaning, 480) || !validDefinitionField(q, 320) {
		return nil, errDraftUnavailable
	}
	return &definitionSuggestion{entry, q}, nil
}

type contextIssue struct {
	Code    string `json:"code"`
	CardID  string `json:"card_id,omitempty"`
	Subject string `json:"subject,omitempty"`
	Message string `json:"message"`
}
type qualityReport struct {
	CheckedAt time.Time      `json:"checked_at"`
	Issues    []contextIssue `json:"issues"`
	Total     int            `json:"total"`
	Tables    int            `json:"tables"`
}

// Recompute from the requesting member's catalog. Never cache issue lists
// per account or reveal an inaccessible relationship, formula or name.
func (s *graphjinService) definitionQuality(ctx context.Context, snap *core.CatalogSnapshot, b definitionBook, v definitionView) (qualityReport, error) {
	report := qualityReport{CheckedAt: s.operatingNow(), Issues: []contextIssue{}}
	if snap == nil {
		return report, errDefinitionAccess
	}
	add := func(code, id, subject, msg string) {
		report.Total++
		if len(report.Issues) < 100 {
			report.Issues = append(report.Issues, contextIssue{code, id, subject, msg})
		}
	}
	defined := map[string]bool{}
	units := map[string]string{}
	for _, item := range v.Items {
		d := item.Entry
		if item.State != "published" {
			if prior, exists := b.Published[metricKey(d.Name)]; exists && prior.Entry != d && s.bindDefinition(ctx, snap, &prior) == nil {
				add("pending_change", d.CardID, d.Name, "A proposed revision differs from the published definition. Review both versions.")
			}
			continue
		}
		defined[d.CardID] = true
		record := b.Published[metricKey(d.Name)]
		if date := record.verificationDate(); date.IsZero() || !report.CheckedAt.Before(date.AddDate(0, 6, 0)) {
			add("review_due", d.CardID, d.Name, "No verification in the last six months. Check whether the meaning still applies.")
		}
		if record.SchemaPin != "" && record.SchemaPin != s.definitionSchema(ctx, snap, d) {
			add("binding_changed", d.CardID, d.Name, "The catalog schema changed. Check the definition.")
		}
		if d.Unit != "" {
			if other := units[d.CardID]; other != "" && !strings.EqualFold(d.Unit, other) {
				add("unit_conflict", d.CardID, d.Name, "Definitions on this card disagree about the unit.")
			}
			units[d.CardID] = d.Unit
		}
	}
	for _, name := range sortedDefinitionNames(b.Published) {
		r := b.Published[name]
		if _, member := workspaceTeamMembership(ctx, r.Team); !member {
			continue
		}
		if _, ok := s.definitionCard(ctx, snap, r.Entry.CardID); ok && s.bindDefinition(ctx, snap, &r) != nil {
			add("binding_changed", r.Entry.CardID, "", "A definition can no longer be verified. Check the schema, measures and permissions.")
		}
	}
	measures, err := s.measures(ctx)
	if err != nil {
		return report, err
	}
	type columnKey struct{ db, schema, table, column string }
	known := map[columnKey]string{}
	for _, m := range measures {
		if s.visibleMeasure(ctx, m) {
			known[columnKey{m.Database, m.Schema, m.Table, m.Column}] = m.Unit
		}
	}
	ids := map[columnKey]string{}
	for _, c := range snap.Cards {
		if c.Kind == "column" {
			ids[columnKey{c.DatabaseName, c.SchemaName, c.TableName, c.ColumnName}] = c.ID
		}
	}
	for _, card := range snap.Cards {
		if card.Kind != "table" || strings.HasPrefix(card.TableName, "gj_") {
			continue
		}
		schema, e := s.gj().GetTableSchemaFor(ctx, card.DatabaseName, card.TableName)
		if e != nil || schema == nil || schema.Blocked || schema.Schema != card.SchemaName {
			continue
		}
		report.Tables++
		if !defined[card.ID] {
			add("missing_definition", card.ID, card.TableName, "A table has no published definition. Describe what one row represents.")
		}
		for _, c := range schema.Columns {
			if c.PrimaryKey || c.ForeignKey != "" || c.Array || !isNumericColumn(c) {
				continue
			}
			k := columnKey{card.DatabaseName, card.SchemaName, card.TableName, c.Name}
			id := ids[k]
			if id == "" {
				continue
			}
			unit := known[k]
			if unit == "" && strings.HasSuffix(c.Name, "_cents") {
				unit = "cents"
			}
			subject := card.TableName + "." + c.Name
			if unit == "" && units[id] == "" {
				add("missing_unit", id, subject, "Check whether this numeric field needs a unit or a scale.")
			}
			if unit != "" && units[id] != "" && !strings.EqualFold(unit, units[id]) {
				add("unit_conflict", id, subject, "The definition and source measure use different units. Source settings take precedence.")
			}
		}
	}
	return report, nil
}

// Both draft operations use the configured lead, budget and secret filter.
func (s *graphjinService) draftFields(ctx context.Context, call func(context.Context, gjagent.Config, ...gjagent.Option) (gjagent.Response, map[string]any, error)) (func(string) string, error) {
	cfg := agentConfigFromService(s.conf()).LeadModelConfig()
	opts, err := s.agentModelOptions(cfg)
	if err != nil {
		return nil, errDraftUnavailable
	}
	scope := s.usageScope(ctx)
	if s.budgetsEnabled() {
		if _, over := s.checkBudget(ctx, scope); over {
			return nil, errDraftUnavailable
		}
	}
	resp, values, err := call(ctx, cfg, opts...)
	if s.budgetsEnabled() {
		s.recordUsage(ctx, scope, resp)
	}
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return nil, errDraftUnavailable
	}
	return func(key string) string {
		return gjagent.SanitizeText(gjagent.StringField(values, key), configuredAgentSecret(cfg))
	}, nil
}
