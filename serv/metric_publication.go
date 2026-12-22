package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v3"
)

// One compare-and-set per team and normalized metric. Endorsements point
// to live suggestions. Published revisions survive contributor withdrawal.
type metricPublication struct {
	Consensus     *metricConsensus `json:"consensus,omitempty"`
	Decision      *decisionRule    `json:"decision,omitempty"`
	team, version string
	Name          string             `json:"name"`
	Pending       *metricEndorsement `json:"pending,omitempty"`
	Current       *metricEdition     `json:"current,omitempty"`
	Previous      *metricEdition     `json:"previous,omitempty"`
}

type metricEndorsement struct {
	ID           string `json:"id"`
	SuggestionID string `json:"suggestion_id"`
	EndorsedAt   string `json:"endorsed_at"`
	EndorsedBy   string `json:"endorsed_by"`
}

type metricEdition struct {
	Endorsement metricEndorsement `json:"endorsement"`
	Revision    metricRevision    `json:"revision"`
	PublishedAt string            `json:"published_at"`
	PublishedBy string            `json:"published_by"`
}

type metricDefaultView struct {
	ID          string `json:"id"`
	Team        string `json:"team"`
	Name        string `json:"name"`
	Calculation string `json:"calculation"`
	Question    string `json:"question"`
	PublishedAt string `json:"published_at"`
	PublishedBy string `json:"published_by"`
	EndorsedAt  string `json:"endorsed_at"`
	EndorsedBy  string `json:"endorsed_by"`
}

type metricReview struct {
	currentSuggestion string
	Team              string             `json:"team"`
	Name              string             `json:"name"`
	Version           string             `json:"version"`
	Candidates        []metricSuggestion `json:"candidates"`
	Pending           *metricEndorsement `json:"pending,omitempty"`
	Current           *metricDefaultView `json:"current,omitempty"`
	Previous          *metricDefaultView `json:"previous,omitempty"`
}

var errPublicationChanged = errors.New("The definition or its support changed. Refresh before deciding")

func metricPublicationDDL(dbType, schema string) []string {
	table := artifactTableName(dbType, schema, "metric_publications")
	create := "CREATE TABLE IF NOT EXISTS " + table + ` (
		id VARCHAR(64) PRIMARY KEY, team_scope VARCHAR(64) NOT NULL,
		term VARCHAR(64) NOT NULL, initials VARCHAR(64) NOT NULL,
		version VARCHAR(64) NOT NULL, document TEXT NOT NULL`
	if dbType == "mysql" || dbType == "mariadb" {
		return []string{create + ", INDEX (team_scope, term), INDEX (team_scope, initials))"}
	}
	return []string{create + ")",
		"CREATE INDEX IF NOT EXISTS idx_publication_term ON " + table + " (team_scope, term)",
		"CREATE INDEX IF NOT EXISTS idx_publication_initials ON " + table + " (team_scope, initials)"}
}

func publicationKey(scope, name string) string { return hashString(scope + metricKey(name)) }

func (s *graphjinService) metricPublications(ctx context.Context, ns string, teams []string, subject string) ([]metricPublication, error) {
	if len(teams) == 0 {
		return nil, nil
	}
	byScope, args, vars := metricScopeFilter(ctx, ns, teams, subject)
	return s.readPublications(ctx, byScope, args, vars)
}

func (s *graphjinService) readPublications(ctx context.Context, byScope map[string]string, args string, vars map[string]any) ([]metricPublication, error) {
	rows, err := s.internalStoreAllRows(ctx, "metric_publications", args, "id team_scope version document", vars)
	if err != nil {
		return nil, fmt.Errorf("read team definitions: %w", err)
	}
	out := make([]metricPublication, 0, len(rows))
	for _, row := range rows {
		scope := stringMapValue(row, "team_scope")
		team, ok := byScope[scope]
		if !ok {
			continue
		}
		var p metricPublication
		if err := json.Unmarshal([]byte(jsonMapString(row, "document")), &p); err != nil {
			return nil, fmt.Errorf("decode team definition: %w", err)
		}
		p.team, p.version = team, stringMapValue(row, "version")
		if p.version == "" || publicationKey(scope, p.Name) != stringMapValue(row, "id") {
			return nil, errMetricUnavailable
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *graphjinService) saveMetricPublication(ctx context.Context, ns string, p metricPublication) (string, error) {
	if p.Consensus != nil || !slices.Contains(s.metricPublishingTeams(ctx), p.team) {
		return "", errMetricDisabled
	}
	return s.writePublication(ctx, metricTeamScope(ctx, ns, p.team), p)
}

// Both publication paths use one versioned record per scope and term.
func (s *graphjinService) writePublication(ctx context.Context, scope string, p metricPublication) (string, error) {
	db, kind, _, ok := s.artifactDB()
	if !ok {
		return "", errMetricDisabled
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "metric_publications")
	arg := func(i int) string { return taskVerifySQLPlaceholder(kind, i) }
	key, version := publicationKey(scope, p.Name), taskRandomHex()
	doc, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if p.version == "" {
		query := fmt.Sprintf("INSERT INTO %s (id,team_scope,term,initials,version,document) VALUES (%s,%s,%s,%s,%s,%s)", table, arg(1), arg(2), arg(3), arg(4), arg(5), arg(6))
		_, err = s.internalStoreExec(ctx, db, kind, query, key, scope, metricKey(p.Name), metricDefinition{Name: p.Name}.initials(), version, string(doc))
		if err != nil {
			rows, readErr := s.internalStoreRows(ctx, "metric_publications", `where: {id: {eq: $id}}, limit: 1`, "id", map[string]any{"id": key})
			if readErr == nil && len(rows) != 0 {
				return "", errPublicationChanged
			}
			return "", fmt.Errorf("insert team definition: %w", err)
		}
	} else {
		query := fmt.Sprintf("UPDATE %s SET version=%s, document=%s WHERE id=%s AND version=%s", table, arg(1), arg(2), arg(3), arg(4))
		res, err := s.internalStoreExec(ctx, db, kind, query, version, string(doc), key, p.version)
		if err != nil {
			return "", fmt.Errorf("update team definition: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return "", fmt.Errorf("confirm team definition: %w", err)
		}
		if n != 1 {
			return "", errPublicationChanged
		}
	}
	return version, nil
}

// Show reviewers the independent proposals even if they contributed,
// adopted or dismissed one themselves. Never put private checks into a review.
func (s *graphjinService) metricPublicationViews(ctx context.Context, ns string, teams, publishers []string, items []metricSuggestion) ([]metricDefaultView, []metricReview, error) {
	states, err := s.metricPublications(ctx, ns, teams, "")
	if err != nil {
		return nil, nil, err
	}
	defaults, reviews := []metricDefaultView{}, []metricReview{}
	if len(states) == 0 && len(publishers) == 0 {
		return defaults, reviews, nil
	}
	snap, role := s.metricCatalog(ctx), s.gj().RequestRole(ctx)
	view := func(team string, ed *metricEdition) *metricDefaultView {
		if ed == nil {
			return nil
		}
		m := ed.Revision
		d, err := s.bindMetricIn(ctx, m.Rule, snap)
		if err != nil || !s.canReadMetricColumns(d, role) {
			return nil
		}
		return &metricDefaultView{ID: m.ID, Team: team, Name: d.Name, Calculation: d.description(), Question: m.Check.Question, PublishedAt: ed.PublishedAt, PublishedBy: ed.PublishedBy, EndorsedAt: ed.Endorsement.EndorsedAt, EndorsedBy: ed.Endorsement.EndorsedBy}
	}
	type key struct{ team, term string }
	groups := map[key]*metricReview{}
	for _, p := range states {
		cur := view(p.team, p.Current)
		if cur != nil {
			defaults = append(defaults, *cur)
		}
		if !slices.Contains(publishers, p.team) {
			continue
		}
		r := &metricReview{Team: p.team, Version: p.version, Pending: p.Pending, Current: cur, Previous: view(p.team, p.Previous), Candidates: []metricSuggestion{}}
		if p.Current != nil {
			r.currentSuggestion = p.Current.Endorsement.SuggestionID
			if cur == nil {
				// A broken default must still be removable. Reveal no formula or name.
				r.Current = &metricDefaultView{ID: p.Current.Revision.ID, Team: p.team}
				r.Previous = nil
			}
		}
		if cur != nil || r.Previous != nil {
			r.Name = p.Name
		}
		groups[key{p.team, metricKey(p.Name)}] = r
	}
	for _, item := range items {
		if !slices.Contains(publishers, item.Team) {
			continue
		}
		k := key{item.Team, metricKey(item.Name)}
		r, ok := groups[k]
		if !ok {
			r = &metricReview{Team: item.Team, Name: item.Name, Candidates: []metricSuggestion{}}
			groups[k] = r
		}
		if r.currentSuggestion == item.ID || (r.Current != nil && r.Current.Calculation == "") {
			continue
		}
		r.Name = item.Name
		r.Candidates = append(r.Candidates, item)
	}
	for _, r := range groups {
		if r.Pending != nil || r.Current != nil || r.Previous != nil || len(r.Candidates) > 0 {
			if r.Name == "" {
				r.Name = "Unavailable definition"
			}
			reviews = append(reviews, *r)
		}
	}
	slices.SortFunc(defaults, func(a, b metricDefaultView) int {
		if a.Team != b.Team {
			return strings.Compare(a.Team, b.Team)
		}
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(reviews, func(a, b metricReview) int {
		if a.Team != b.Team {
			return strings.Compare(a.Team, b.Team)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return defaults, reviews, nil
}

func (s *graphjinService) visibleMetricRule(ctx context.Context, d metricDefinition) bool {
	_, err := s.bindMetric(ctx, d)
	return err == nil && s.canReadMetricColumns(d, s.gj().RequestRole(ctx))
}

func (s *graphjinService) checkTeamMetric(ctx context.Context, ns, team string, m metricRevision, defaults []metricRevision) string {
	req := gjagent.Request{Namespace: ns, Instruction: m.Check.Question}
	choices := metricChoices{teams: []metricTeam{{id: team, defaults: defaults}}}
	selected, err := choices.selectMetric(req.Instruction, team, func(d metricDefinition) bool { return s.visibleMetricRule(ctx, d) })
	if err != nil || selected.revision.ID != m.ID {
		return "selection_changed"
	}
	resp := s.executeSelectedMetric(ctx, req, selected.revision, metricOrigin{team: team})
	return s.checkMetricReplay(ctx, ns, m, resp, "team_metric")
}

func (s *graphjinService) metricPublicationCommand(ctx context.Context, ns string, cmd metricCommand) (any, error) {
	check := cmd.Action == "check_default"
	if !slices.Contains(s.metricTeams(ctx), cmd.Team) || (!check && !slices.Contains(s.metricPublishingTeams(ctx), cmd.Team)) {
		return nil, errMetricDisabled
	}
	states, err := s.metricPublications(ctx, ns, []string{cmd.Team}, "")
	if err != nil {
		return nil, err
	}
	var defaults []metricRevision
	for _, p := range states {
		if p.Current != nil {
			defaults = append(defaults, p.Current.Revision)
		}
	}
	if check {
		for _, m := range defaults {
			if m.ID == cmd.ID && s.visibleMetricRule(ctx, m.Rule) {
				return map[string]string{"verdict": s.checkTeamMetric(ctx, ns, cmd.Team, m, defaults)}, nil
			}
		}
		return nil, errPublicationChanged
	}
	var p metricPublication
	for _, current := range states {
		if current.version == cmd.Version {
			p = current
			break
		}
	}
	if cmd.Version != "" && p.version == "" {
		return nil, errPublicationChanged
	}
	owner, _ := artifactUserID(ctx)
	by, now := safeArtifactIdentity(owner, false), time.Now().UTC().Format(time.RFC3339Nano)
	var candidate metricSuggestion
	if cmd.Action == "endorse" || cmd.Action == "preview_review" || cmd.Action == "publish" {
		sid := cmd.ID
		if cmd.Action == "publish" {
			if p.Pending == nil || p.Pending.ID != cmd.ID {
				return nil, errPublicationChanged
			}
			sid = p.Pending.SuggestionID
		}
		items, err := s.metricSuggestions(ctx, ns, metricBook{}, "")
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.Team == cmd.Team && item.ID == sid {
				candidate = item
				break
			}
		}
		if candidate.ID == "" {
			return nil, errPublicationChanged
		}
		if p.version == "" {
			// An empty version is valid only while this name has no review
			// record. Reject a stale preview as well as a stale endorsement.
			for _, state := range states {
				if metricKey(state.Name) == metricKey(candidate.Name) {
					return nil, errPublicationChanged
				}
			}
			p = metricPublication{team: cmd.Team, Name: candidate.Name}
		}
		if metricKey(p.Name) != metricKey(candidate.Name) || (p.Current != nil && p.Current.Endorsement.SuggestionID == candidate.ID) {
			return nil, errPublicationChanged
		}
		if cmd.Action == "preview_review" {
			return s.previewMetric(ctx, ns, candidate.rule)
		}
	}
	if p.Current != nil && cmd.Action != "unpublish" && cmd.Action != "cancel_endorsement" && !s.visibleMetricRule(ctx, p.Current.Revision.Rule) {
		return nil, errMetricUnavailable
	}
	validate := func(m metricRevision) error {
		return s.validateTeamRevision(ctx, ns, cmd.Team, m, defaults)
	}
	var id string
	switch cmd.Action {
	case "endorse", "publish":
		if cmd.Action == "endorse" && p.Pending != nil {
			return nil, errPublicationChanged
		}
		m := newMetricRevision(candidate.rule, "What is our "+candidate.Name+"?", true)
		if err := validate(m); err != nil {
			return nil, err
		}
		if cmd.Action == "endorse" {
			id = taskRandomHex()
			p.Pending = &metricEndorsement{ID: id, SuggestionID: candidate.ID, EndorsedAt: now, EndorsedBy: by}
		} else {
			id = m.ID
			if p.Current != nil {
				p.Previous = p.Current
			}
			p.Current = &metricEdition{Endorsement: *p.Pending, Revision: m, PublishedAt: now, PublishedBy: by}
			p.Pending = nil
		}
	case "cancel_endorsement":
		if p.Pending == nil || p.Pending.ID != cmd.ID {
			return nil, errPublicationChanged
		}
		id, p.Pending = cmd.ID, nil
	case "unpublish":
		if p.Current == nil || p.Current.Revision.ID != cmd.ID || p.Pending != nil {
			return nil, errPublicationChanged
		}
		id, p.Previous, p.Current = cmd.ID, p.Current, nil
	case "rollback":
		if p.Previous == nil || p.Previous.Revision.ID != cmd.ID || p.Pending != nil {
			return nil, errPublicationChanged
		}
		restored := *p.Previous
		restored.Revision.ID = taskRandomHex()
		if err := validate(restored.Revision); err != nil {
			return nil, err
		}
		restored.PublishedAt, restored.PublishedBy = now, by
		id, p.Previous, p.Current = restored.Revision.ID, p.Current, &restored
	default:
		return nil, errPublicationChanged
	}
	p.Decision = nil
	version, err := s.saveMetricPublication(ctx, ns, p)
	if err != nil {
		return nil, err
	}
	return map[string]string{"action": cmd.Action, "id": id, "version": version}, nil
}

func (s *graphjinService) validateTeamRevision(ctx context.Context, ns, team string, m metricRevision, defaults []metricRevision) error {
	if !s.visibleMetricRule(ctx, m.Rule) {
		return errMetricUnavailable
	}
	next := slices.DeleteFunc(slices.Clone(defaults), func(old metricRevision) bool { return metricKey(old.Rule.Name) == metricKey(m.Rule.Name) })
	if s.checkTeamMetric(ctx, ns, team, m, append(next, m)) != "passed" {
		return errMetricUnavailable
	}
	return nil
}
