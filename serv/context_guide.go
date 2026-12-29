package serv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
)

const routeGuide = routeOperating + "/guide"

type guideInput struct {
	Basis string `json:"basis"`
	Notes string `json:"notes,omitempty"`
}
type guidePreview struct {
	Label         string            `json:"label,omitempty"`
	Profile       map[string]string `json:"profile,omitempty"`
	Calendar      []string          `json:"calendar,omitempty"`
	ReportingZone string            `json:"reporting_zone"`
	Tables        []string          `json:"tables,omitempty"`
	Measures      []string          `json:"measures,omitempty"`
	Queries       []string          `json:"queries,omitempty"`
	Documents     []string          `json:"documents,omitempty"`
	Terms         []string          `json:"terms,omitempty"`
}
type guideDraft struct {
	Profile   map[string]string          `json:"profile"`
	Entry     gjagent.BusinessDefinition `json:"entry"`
	Questions []string                   `json:"questions"`
}
type guideView struct {
	AccessRevision string       `json:"access_revision,omitempty"`
	Basis          string       `json:"basis"`
	Preview        guidePreview `json:"preview"`
	Draft          *guideDraft  `json:"draft,omitempty"`
	Available      bool         `json:"available"`
}

// Never use a selected admin preview label. The same authenticated member
// and current permissions must produce exactly the sample they reviewed.
func (s *graphjinService) guideSample(ctx context.Context, titles bool) (guideView, error) {
	var v guideView
	owner, ok := artifactUserID(ctx)
	if !ok || isAgentCaller(ctx) || !s.artifactStoreConfigured() || !core.SourceAccessStillCurrent(ctx) {
		return v, errChatAccess
	}
	m, member := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if s.workspaceDirectory != nil && !member {
		return v, errChatAccess
	}
	t, err := activeLabel(ctx)
	if err != nil || t.key == "" && !(m.Role == "admin" || s.installationAdmin(ctx)) {
		return v, errChatAccess
	}
	layers, err := s.operatingLayers(ctx)
	if err != nil {
		return v, err
	}
	delete(layers, "personal")
	op := layers.resolve(s.operatingNow())
	if op.LabelKey != t.key {
		return v, errChatAccess
	}
	p := &v.Preview
	if op.Label != nil {
		p.Label = op.Label.Name
	}
	if op.Organization != nil {
		p.Profile = op.Organization.Summary
		for _, e := range op.Organization.Sections["terminology"] {
			p.Terms = append(p.Terms, e.Name)
		}
	}
	p.ReportingZone = op.Reporting.Zone
	for _, e := range op.Events {
		if len(p.Calendar) == 12 {
			break
		}
		p.Calendar = append(p.Calendar, strings.TrimSpace(e.Name+" · "+e.Date+" "+e.Repeat))
	}
	if s.canReadCommunity(ctx) {
		b, err := s.definitionBook(ctx, t.key, -1)
		if err != nil {
			return v, err
		}
		op.Revisions["definitions"] = b.Revision
		for _, key := range sortedDefinitionNames(b.Published) {
			r := b.Published[key]
			if len(p.Terms) >= 24 {
				break
			}
			if r.Entry.CardID == "" && s.bindDefinition(ctx, nil, &r) == nil {
				p.Terms = append(p.Terms, r.Entry.Name)
			}
		}
	}
	if snap := s.metricCatalog(ctx); snap != nil {
		type tableKey struct{ db, schema, name string }
		tables := []tableKey{}
		visible := map[tableKey]map[string]bool{}
		for _, card := range snap.Cards {
			if card.Sensitive {
				continue
			}
			if titles && card.Kind == "saved_query" && len(p.Queries) < 8 && validDefinitionField(card.Title, 120) && card.Title != "" {
				p.Queries = append(p.Queries, card.Title)
			}
			if card.Kind != "table" || strings.HasPrefix(card.TableName, "gj_") || len(tables) >= 12 {
				continue
			}
			k := tableKey{card.DatabaseName, card.SchemaName, card.TableName}
			schema, err := s.gj().GetTableSchemaFor(ctx, k.db, k.name)
			if err != nil || schema == nil || schema.Blocked || schema.Name != k.name || schema.Schema != k.schema {
				continue
			}
			tables = append(tables, k)
			visible[k] = map[string]bool{}
			for _, col := range schema.Columns {
				visible[k][col.Name] = true
			}
		}
		// Intersect role-visible columns with the filtered catalog. Skip
		// query text, sampled records, comments and connection information.
		fields := map[tableKey][]string{}
		for _, card := range snap.Cards {
			key := tableKey{card.DatabaseName, card.SchemaName, card.TableName}
			if card.Kind == "column" && !card.Sensitive && visible[key][card.ColumnName] && len(fields[key]) < 10 {
				fields[key] = append(fields[key], card.ColumnName)
			}
		}
		for _, key := range tables {
			name := key.name
			if key.schema != "" {
				name = key.schema + "." + name
			}
			if key.db != "" {
				name = key.db + "." + name
			}
			p.Tables = append(p.Tables, name+" ("+strings.Join(fields[key], ", ")+")")
		}
		for _, measure := range layers["installation"].Measures {
			if len(p.Measures) == 12 {
				break
			}
			if s.visibleMeasure(ctx, measure) {
				prefix := measure.Database + "."
				if measure.Schema != "" {
					prefix += measure.Schema + "."
				}
				text := prefix + measure.Table + "." + measure.Column + " · " + measure.Unit + " · scale " + strconv.Itoa(measure.Scale)
				if measure.CurrencyColumn != "" {
					text += " · currency from " + measure.CurrencyColumn
				} else if measure.Currency != "" {
					text += " · " + measure.Currency
				}
				p.Measures = append(p.Measures, text)
			}
		}
	}
	if titles && t.key != "" && s.documentAllowed(ctx, systemActionRead) {
		docs, err := s.listDocuments(ctx, "")
		if err != nil {
			return v, err
		}
		for _, d := range docs {
			if len(p.Documents) == 8 {
				break
			}
			if d.Role == docOwner && d.Title != "" && validDefinitionField(d.Title, 160) {
				p.Documents = append(p.Documents, d.Title)
			}
		}
	}
	cfg := agentConfigFromService(s.conf()).LeadModelConfig()
	v.Available = s.conf().agenticSurfaceEnabled() && (s.agentClientFactory != nil || cfg.APIKeyConfigured())
	v.AccessRevision = workspaceScope(ctx).version
	v.Basis = reviewKey("guide-v1", workAccountID(ctx), owner, t.key, workspaceScope(ctx).version, jsonText(op.Revisions), jsonText(p))
	if !core.SourceAccessStillCurrent(ctx) {
		return guideView{}, errChatAccess
	}
	return v, nil
}

func (h *HttpService) guideHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(h, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := h.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		if !consoleSameOrigin(r) || r.URL.Query().Has("label_id") {
			workspaceError(w, 403, "use your current access label")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			workspaceError(w, 405, "use GET or POST")
			return
		}
		titles := r.URL.Query().Get("titles") == "1"
		v, err := s.guideSample(ctx, titles)
		if err != nil {
			workspaceError(w, 403, "setup preview unavailable")
			return
		}
		if r.Method == http.MethodPost {
			var in guideInput
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
			dec.DisallowUnknownFields()
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !validDefinitionField(in.Notes, 1200) {
				workspaceError(w, 400, "check your setup notes")
				return
			}
			if in.Basis == "" || in.Basis != v.Basis {
				workspaceError(w, 409, "your sources or settings changed, refresh the preview")
				return
			}
			raw, _ := json.Marshal(v.Preview)
			if !v.Available || len(raw) > 24576 {
				workspaceError(w, 503, errDraftUnavailable.Error())
				return
			}
			extendDeadlineForAgent(w, s.conf())
			field, e := s.draftFields(ctx, func(ctx context.Context, cfg gjagent.Config, opts ...gjagent.Option) (gjagent.Response, map[string]any, error) {
				return gjagent.DraftOnboarding(ctx, cfg, string(raw), in.Notes, opts...)
			})
			if e != nil {
				workspaceError(w, 503, errDraftUnavailable.Error())
				return
			}
			draft := &guideDraft{Profile: map[string]string{"description": field("description")}, Entry: gjagent.BusinessDefinition{Category: "Terminology", Name: field("term"), Meaning: field("meaning")}, Questions: []string{field("calendarQuestion"), field("measureQuestion"), field("question")}}
			if x := field("participation"); x != "" {
				draft.Profile["business_model"] = x
			}
			for _, x := range draft.Questions {
				if x == "" || !validDefinitionField(x, 400) {
					workspaceError(w, 503, errDraftUnavailable.Error())
					return
				}
			}
			if draft.Profile["description"] == "" || draft.Entry.Name == "" || draft.Entry.Meaning == "" || !validDefinitionField(draft.Entry.Name, 80) || !validDefinitionField(draft.Entry.Meaning, 480) || validateOrganization(operatingSettings{Values: draft.Profile}, true) != nil {
				workspaceError(w, 503, errDraftUnavailable.Error())
				return
			}
			after, err := s.guideSample(ctx, titles)
			if err != nil || after.Basis != in.Basis {
				workspaceError(w, 409, "your sources or settings changed, refresh the preview")
				return
			}
			v.Draft = draft
		}
		writeJSONStatus(w, 200, v)
	}), ah)
}
