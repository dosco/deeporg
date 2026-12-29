package serv

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

type knowledgeReference struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// These references belong to the console only. Never put a private answer,
// document title or membership identifier in the shared model context.
type definitionProvenance struct {
	Author       string           `json:"author"`
	Expert       string           `json:"expert,omitempty"`
	Reviewer     string           `json:"reviewer,omitempty"`
	Publisher    string           `json:"publisher,omitempty"`
	Submitted    time.Time        `json:"submitted,omitzero"`
	Reviewed     time.Time        `json:"reviewed,omitzero"`
	Published    time.Time        `json:"published,omitzero"`
	Citation     string           `json:"citation,omitempty"`
	Document     *documentSummary `json:"document,omitempty"`
	Revision     int64            `json:"revision,omitempty"`
	RestoredFrom int64            `json:"restored_from,omitempty"`
	Warning      string           `json:"warning,omitempty"`
}

func (s *graphjinService) attachDefinitionEvidence(ctx context.Context, r *definitionRecord, c definitionCommand) error {
	if ref := c.Question; ref != nil {
		if !s.canAskReview(ctx) || ref.ID == "" || ref.Version == "" {
			return errDefinitionAccess
		}
		q, err := s.loadReview(ctx, ref.ID)
		if err != nil || q == nil || q.Version != ref.Version || q.Namespace != s.reviewNamespace(ctx) || !s.canSuggestAnswer(ctx, *q) {
			return errDefinitionAccess
		}
		r.QuestionID, r.Expert, r.ExpertTeam = q.ID, q.Decider, q.Group
	}
	if c.DocumentID != "" || c.DocumentRevision != 0 {
		v, err := s.loadDocument(ctx, s.reviewNamespace(ctx), gjagent.DocumentRef{ID: c.DocumentID, Revision: c.DocumentRevision})
		if err != nil || c.DocumentRevision < 1 || v.Head != c.DocumentRevision {
			return errDefinitionAccess
		}
		r.Document = v.Document.DocumentRef
	}
	return nil
}

func (s *graphjinService) definitionEvidenceCurrent(ctx context.Context, snap *core.CatalogSnapshot, r definitionRecord) bool {
	if r.Expert != "" && !s.knowledgeExpertCurrent(ctx, r.Expert, r.ExpertTeam) {
		return false
	}
	if r.Document.ID != "" {
		v, e := s.loadDocument(ctx, s.reviewNamespace(ctx), r.Document)
		if e != nil || v.Head != r.Document.Revision {
			return false
		}
	}
	return r.SchemaPin == "" || r.SchemaPin == s.definitionSchema(ctx, snap, r.Entry)
}

// Hash only the visible field shape. Ignore row counts, samples, defaults
// and catalog rebuilds that leave the underlying schema unchanged.
func (s *graphjinService) definitionSchema(ctx context.Context, snap *core.CatalogSnapshot, d gjagent.BusinessDefinition) string {
	if d.CardID == "" {
		return ""
	}
	var shape []string
	for _, id := range []string{d.CardID, d.RelatedCard} {
		if id == "" {
			continue
		}
		card, ok := s.definitionCard(ctx, snap, id)
		if !ok {
			return ""
		}
		schema, err := s.gj().GetTableSchemaFor(ctx, card.DatabaseName, card.TableName)
		if err != nil || schema == nil {
			return ""
		}
		for _, c := range schema.Columns {
			if card.ColumnName == "" || card.ColumnName == c.Name || d.Formula != "" {
				shape = append(shape, reviewKey(id, c.Name, c.Type, strconv.FormatBool(c.Nullable), strconv.FormatBool(c.Array), c.ForeignKey))
			}
		}
	}
	slices.Sort(shape)
	return reviewKey(shape...)
}

func (r definitionRecord) verificationDate() time.Time {
	if !r.ReviewedAt.IsZero() {
		return r.ReviewedAt
	}
	return r.PublishedAt
}

func (s *graphjinService) definitionVerification(ctx context.Context, snap *core.CatalogSnapshot, b definitionBook, r definitionRecord) *gjagent.DefinitionVerification {
	v := &gjagent.DefinitionVerification{Citation: r.Citation}
	date := r.verificationDate()
	if !date.IsZero() {
		v.Date = date.Format(time.DateOnly)
	}
	var warnings []string
	if r.Publisher != "" && (date.IsZero() || !s.operatingNow().Before(date.AddDate(0, 6, 0))) {
		warnings = append(warnings, "Review due. Confirm this guidance before relying on it.")
	}
	if r.SchemaPin != "" && r.SchemaPin != s.definitionSchema(ctx, snap, r.Entry) {
		warnings = append(warnings, "The catalog schema changed. Check the definition.")
	}
	if r.Document.ID != "" {
		doc, err := s.loadDocument(ctx, s.reviewNamespace(ctx), r.Document)
		if err != nil || doc.Head != r.Document.Revision {
			warnings = append(warnings, "Supporting evidence changed or is unavailable.")
		}
	}
	if op, _ := ctx.Value(operatingKey{}).(*gjagent.OperatingContext); op != nil && op.Organization != nil {
		for _, term := range op.Organization.Sections["terminology"] {
			if strings.EqualFold(term.Name, r.Entry.Name) && !strings.EqualFold(term.Description, r.Entry.Meaning) {
				warnings = append(warnings, "The profile also defines this term with different wording. Confirm the intended meaning.")
				break
			}
		}
	}
	if r.Entry.Unit != "" {
		if card, ok := s.definitionCard(ctx, snap, r.Entry.CardID); ok && card.ColumnName != "" {
			if measures, err := s.measures(ctx); err != nil {
				warnings = append(warnings, "The source unit could not be checked.")
			} else {
				for _, m := range measures {
					if m.Database == card.DatabaseName && m.Schema == card.SchemaName && m.Table == card.TableName && m.Column == card.ColumnName && m.Unit != "" && !strings.EqualFold(r.Entry.Unit, m.Unit) && s.visibleMeasure(ctx, m) {
						warnings = append(warnings, "The source measure specifies a different unit. Use the source unit.")
						break
					}
				}
			}
		}
		for _, other := range b.Published {
			if other.Entry.CardID == r.Entry.CardID && other.Entry.Unit != "" && !strings.EqualFold(other.Entry.Unit, r.Entry.Unit) && s.bindDefinition(ctx, snap, &other) == nil {
				warnings = append(warnings, "Published units disagree. Verify against the source.")
				break
			}
		}
	}
	v.Warning = strings.Join(warnings, " ")
	return v
}

func (s *graphjinService) definitionItem(ctx context.Context, snap *core.CatalogSnapshot, b definitionBook, r definitionRecord, state string, actions []string) definitionItem {
	p := definitionProvenance{
		Author: safeArtifactIdentity(r.Author, false), Reviewer: safeArtifactIdentity(r.Reviewer, false),
		Publisher: safeArtifactIdentity(r.Publisher, false), Expert: safeArtifactIdentity(r.Expert, false),
		Submitted: r.SubmittedAt, Reviewed: r.ReviewedAt, Published: r.PublishedAt,
		Citation: r.Citation, Revision: r.PublishedRevision, RestoredFrom: r.RestoredFrom,
		Warning: s.definitionVerification(ctx, snap, b, r).Warning,
	}
	if r.Document.ID != "" {
		if v, err := s.loadDocument(ctx, s.reviewNamespace(ctx), r.Document); err == nil {
			p.Document = &documentSummary{DocumentRef: r.Document, Title: v.Document.Title}
		}
	}
	return definitionItem{Provenance: p, Entry: r.Entry, Team: r.Team, Version: r.Version, State: state, Actions: actions}
}

// The book is append-only. Page snapshots first, then authorize each
// historical binding against today's catalog after releasing the DB cursor.
const historyPage = 16

var historyRows = mustStoreRows(operatingRows.Where(gql.Match(operatingCols.Revision, "lt", gql.Param("v2"))).OrderBy(operatingCols.Revision.Desc()).Limit(historyPage).Select(operatingCols.Revision, operatingCols.Document))

func (s *graphjinService) publicationHistory(ctx context.Context, snap *core.CatalogSnapshot, label, id string, b definitionBook, args url.Values, out *definitionView) error {
	key := metricKey(args.Get("history"))
	if key == "" || !labelMatches(ctx, label) {
		return errDefinitionInput
	}
	before := b.Revision + 1
	if raw := args.Get("before"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 || n > before {
			return errDefinitionInput
		}
		before = n
	}
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return errDefinitionAccess
	}
	rows, err := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, historyRows).Query(ctx, db, "definitions:"+label, before)
	if err != nil {
		return err
	}
	defer rows.Close()
	var versions []definitionRecord
	var last int64
	for rows.Next() {
		var raw string
		if err = rows.Scan(&last, &raw); err != nil {
			return err
		}
		var past definitionBook
		if err = json.Unmarshal([]byte(raw), &past); err != nil {
			return err
		}
		r, ok := past.Published[key]
		if !ok || r.Publisher == "" || r.Entry.CardID != id || r.PublishedRevision != 0 && r.PublishedRevision != last {
			continue
		}
		if r.PublishedRevision == 0 {
			if len(versions) > 0 && versions[len(versions)-1].Version == r.Version {
				continue
			}
			r.PublishedRevision = last
		}
		versions = append(versions, r)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if last > 1 {
		out.Before = last
	}
	for _, r := range versions {
		if s.bindDefinition(ctx, snap, &r) != nil {
			continue
		}
		actions := []string{}
		if _, ok := out.Teams[r.Team]; ok && b.Pending[key].Version == "" && b.Published[key].Version != r.Version {
			actions = append(actions, "restore")
		}
		out.History = append(out.History, s.definitionItem(ctx, snap, b, r, "history", actions))
	}
	return nil
}

// Restoration is a new proposal. The stored publication supplies the text,
// team and citation. Current bindings and every approval are required again.
func (s *graphjinService) restorePublication(ctx context.Context, id string, b *definitionBook, snap *core.CatalogSnapshot, c *definitionCommand) error {
	t, err := activeLabel(ctx)
	if err != nil || c.RestoreRevision < 1 || c.RestoreRevision > b.Revision || c.Version == "" || c.Entry != nil || c.Question != nil || c.DocumentID != "" || c.DocumentRevision != 0 || c.Citation != "" || c.Team != "" {
		return errDefinitionInput
	}
	prev, err := s.definitionBook(ctx, t.key, c.RestoreRevision)
	if err != nil {
		return errDefinitionAccess
	}
	for key, r := range prev.Published {
		if r.Version != c.Version || r.PublishedRevision != 0 && r.PublishedRevision != c.RestoreRevision || r.Publisher == "" || r.Entry.CardID != id || b.Published[key].Version == r.Version || s.bindDefinition(ctx, snap, &r) != nil {
			continue
		}
		if r.Document.ID != "" {
			doc, e := s.loadDocument(ctx, s.reviewNamespace(ctx), r.Document)
			if e != nil || doc.Head != r.Document.Revision {
				return errDefinitionAccess
			}
		}
		c.DocumentRevision = r.Document.Revision
		c.Action, c.Version, c.Team, c.Entry, c.Citation, c.DocumentID = "propose", "", r.Team, &r.Entry, r.Citation, r.Document.ID
		return nil
	}
	return errDefinitionAccess
}
