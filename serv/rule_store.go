package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// General advice has no executable payload. Calculations instead use the
// existing per-term publication record so both publishing paths serialize.
type decisionRule struct {
	Key         string            `json:"key"`
	Proof       string            `json:"proof"`
	Status      string            `json:"status"`
	Note        string            `json:"note,omitempty"`
	ValidatedAt string            `json:"validated_at,omitempty"`
	EndorsedAt  string            `json:"endorsed_at,omitempty"`
	EndorsedBy  string            `json:"endorsed_by,omitempty"`
	PublishedAt string            `json:"published_at,omitempty"`
	PublishedBy string            `json:"published_by,omitempty"`
	Candidate   *metricDefinition `json:"candidate,omitempty"`
	Base        string            `json:"base,omitempty"`
	// Only published guidance keeps a copy of the scope and approved answer.
	Route    string   `json:"route,omitempty"`
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	Answer   string   `json:"answer,omitempty"`
	Source   string   `json:"source,omitempty"`
	version  string
}

func (s *graphjinService) readGuidance(ctx context.Context, ns, team, key string) (map[string]decisionRule, error) {
	scope := metricTeamScope(ctx, ns, team)
	vars := map[string]any{"scope": scope}
	args := `where:{team_scope:{eq:$scope}}`
	if key != "" {
		args = `where:{team_scope:{eq:$scope},id:{eq:$key}}`
		vars["key"] = key
	}
	rows, err := s.internalStoreAllRows(ctx, "review_rules", args, "id team_scope version document", vars)
	if err != nil {
		return nil, err
	}
	rules := map[string]decisionRule{}
	for _, row := range rows {
		var rule decisionRule
		if err := json.Unmarshal([]byte(jsonMapString(row, "document")), &rule); err != nil {
			return nil, err
		}
		rule.version = stringMapValue(row, "version")
		if rule.version == "" || rule.Key != stringMapValue(row, "id") || scope != stringMapValue(row, "team_scope") {
			return nil, errReviewStale
		}
		rules[rule.Key] = rule
	}
	return rules, nil
}

func (s *graphjinService) saveGuidance(ctx context.Context, ns, team string, r *decisionRule) error {
	db, kind, _, ok := s.artifactDB()
	if !ok || !slices.Contains(s.metricPublishingTeams(ctx), team) {
		return errReviewAccess
	}
	table := artifactTableName(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, "review_rules")
	arg := func(i int) string { return taskVerifySQLPlaceholder(kind, i) }
	scope := metricTeamScope(ctx, ns, team)
	doc, err := json.Marshal(r)
	if err != nil {
		return err
	}
	version := taskRandomHex()
	if r.version == "" {
		q := fmt.Sprintf("INSERT INTO %s (id,team_scope,version,document) VALUES (%s,%s,%s,%s)", table, arg(1), arg(2), arg(3), arg(4))
		if _, err = s.internalStoreExec(ctx, db, kind, q, r.Key, scope, version, string(doc)); err != nil {
			if existing, e := s.readGuidance(ctx, ns, team, r.Key); e == nil && len(existing) > 0 {
				return errReviewStale
			}
			return err
		}
		r.version = version
		return nil
	}
	q := fmt.Sprintf("UPDATE %s SET version=%s, document=%s WHERE id=%s AND team_scope=%s AND version=%s", table, arg(1), arg(2), arg(3), arg(4), arg(5))
	res, err := s.internalStoreExec(ctx, db, kind, q, version, string(doc), r.Key, scope, r.version)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errReviewStale
	}
	r.version = version
	return nil
}

func (s *graphjinService) publishedGuidance(ctx context.Context, q humanReview) string {
	r, ok := s.reviewRoute(q.Route)
	account, _ := identityVarString(ctx, "account_id")
	if !ok || q.Account != account || !s.metricsEnabled(ctx) || r.RuleTeam == "" || r.Group != q.Group || q.Context != "" || q.ServicePin != "" || q.owned(ctx) ||
		!s.reviewer(ctx, q) || !slices.Contains(s.metricTeams(ctx), r.RuleTeam) {
		return ""
	}
	key := ruleKey(ctx, q.Namespace, r, q)
	items, err := s.readGuidance(ctx, q.Namespace, r.RuleTeam, key)
	rule := items[key]
	if err != nil || rule.Status != "published" || !slices.Contains(q.Options, rule.Answer) {
		return ""
	}
	return rule.Answer
}
