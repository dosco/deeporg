package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

func validMetricGroup(name string) bool {
	return name != "" && len(name) <= 128 && !core.IsReservedRoleName(name) &&
		strings.TrimSpace(name) == name && !strings.ContainsAny(name, "\r\n\t")
}

// Use the same eligibility check for claimed groups and policy teams.
func (m MemoryConfig) metricTeamAllowed(group string) bool {
	if !validMetricGroup(group) {
		return false
	}
	if len(m.MetricTeams) > 0 {
		return slices.Contains(m.MetricTeams, group)
	}
	// A publisher group isn't itself a team unless explicitly listed.
	return !slices.ContainsFunc(m.MetricPublishers, func(g MetricPublisherConfig) bool { return g.Group == group })
}

// Only verified group claims are eligible. Neither a role nor account
// membership on its own makes someone a member of a business team.
func (s *graphjinService) metricTeams(ctx context.Context) []string {
	vars, _ := ctx.Value(core.IdentityVarsKey).(map[string]any)
	groups, _ := vars[core.UserGroupsVar].([]string)
	// A sign-in missing a required tenant claim must never join a shared
	// empty-account audience. Single-tenant installs can still use groups.
	if account, _ := identityVarString(ctx, "account_id"); strings.TrimSpace(account) == "" && sourceModeNeedsNamespace(&s.conf().Core) {
		return []string{}
	}
	memory := s.conf().Memory
	teams := []string{}
	for _, group := range groups {
		if !strings.HasPrefix(group, workspaceTeamPrefix) && memory.metricTeamAllowed(group) {
			teams = append(teams, group)
		}
	}
	scope := workspaceScope(ctx)
	for _, team := range workspaceTeams(ctx) {
		if _, member := team.Members[scope.membership]; member && !team.Archived {
			teams = append(teams, workspaceTeamPrefix+team.ID)
		}
	}
	sort.Strings(teams)
	return slices.Compact(teams)
}

const defaultMetricSuggestionThreshold = 3

func (s *graphjinService) metricThreshold() int {
	if n := s.conf().Memory.MetricSuggestionThreshold; n >= 2 {
		return n
	}
	return defaultMetricSuggestionThreshold
}

func metricTeamScope(ctx context.Context, ns, team string) string {
	account := workAccountID(ctx)
	key, _ := json.Marshal([3]string{account, ns, team})
	return hashString(string(key))
}

func (s *graphjinService) metricPublishingTeams(ctx context.Context) []string {
	teams := []string{}
	if !s.canChangeMetric(ctx, systemActionUpdate) {
		return teams
	}
	vars, _ := ctx.Value(core.IdentityVarsKey).(map[string]any)
	groups, _ := vars[core.UserGroupsVar].([]string)
	for _, team := range s.metricTeams(ctx) {
		if strings.HasPrefix(team, workspaceTeamPrefix) {
			if rights, ok := workspaceTeamMembership(ctx, team); ok && rights.Publish {
				teams = append(teams, team)
			}
			continue
		}
		for _, g := range s.conf().Memory.MetricPublishers {
			if g.Team == team && validMetricGroup(g.Group) && !strings.EqualFold(g.Group, team) && slices.Contains(groups, g.Group) {
				teams = append(teams, team)
				break
			}
		}
	}
	return teams
}

// The index contains only opted-in calculations, never questions, checks,
// results or user names. The book key is opaque and scoped to one account
// and namespace. The table is private to the control store.
func metricContributionDDL(dbType, schema string) []string {
	table := artifactTableName(dbType, schema, "metric_contributions")
	create := "CREATE TABLE IF NOT EXISTS " + table + ` (
		id VARCHAR(64) PRIMARY KEY, team_scope VARCHAR(64) NOT NULL,
		book_id VARCHAR(64) NOT NULL,
		term VARCHAR(64) NOT NULL, initials VARCHAR(64) NOT NULL,
		calculation TEXT NOT NULL`
	if dbType == "mysql" || dbType == "mariadb" {
		return []string{create + ", INDEX (team_scope, term), INDEX (team_scope, initials), INDEX (book_id))"}
	}
	return []string{create + ")",
		"CREATE INDEX IF NOT EXISTS idx_metric_term ON " + table + " (team_scope, term)",
		"CREATE INDEX IF NOT EXISTS idx_metric_initials ON " + table + " (team_scope, initials)",
		"CREATE INDEX IF NOT EXISTS idx_metric_book ON " + table + " (book_id)"}
}

func replaceMetricContributions(ctx context.Context, tx *sql.Tx, dbType, schema, ns string, b metricBook) error {
	table := artifactTableName(dbType, schema, "metric_contributions")
	arg := func(i int) string { return taskVerifySQLPlaceholder(dbType, i) }
	if b.hadShares {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE book_id = "+arg(1), b.key); err != nil {
			return err
		}
	}
	query := fmt.Sprintf("INSERT INTO %s (id, team_scope, book_id, term, initials, calculation) VALUES (%s, %s, %s, %s, %s, %s)",
		table, arg(1), arg(2), arg(3), arg(4), arg(5), arg(6))
	for _, m := range b.Active {
		if m.Adopted || len(m.Shared) == 0 {
			continue
		}
		rule, err := json.Marshal(m.Rule)
		if err != nil {
			return err
		}
		for _, team := range m.Shared {
			_, err := tx.ExecContext(ctx, query, taskRandomHex(), metricTeamScope(ctx, ns, team), b.key,
				metricKey(m.Rule.Name), m.Rule.initials(), string(rule))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

type metricSuggestion struct {
	ID           string `json:"id"`
	Team         string `json:"team"`
	Name         string `json:"name"`
	Calculation  string `json:"calculation"`
	Contributors int    `json:"contributors"`
	rule         metricDefinition
}

// A suggestion ID binds an audience to one normalized name and exact typed,
// source-qualified rule. An edit to the rule invalidates an old adoption link.
func metricSuggestionID(scope string, d metricDefinition) string {
	d.Name = metricKey(d.Name)
	raw, _ := json.Marshal(d)
	return hashString(scope + string(raw))
}

// Adopting an exact name such as MRR could shadow a personal definition
// named Monthly Recurring Revenue. A second long name with those initials
// could also turn a previously unambiguous question into a clarification.
func conflictsWithPersonalMetric(active []metricRevision, d metricDefinition) bool {
	if m, _ := matchMetric(active, d.Name); m.ID != "" {
		return true
	}
	if short := d.initials(); short != "" {
		m, _ := matchMetric(active, short)
		return m.ID != "" && metricKey(m.Rule.Name) != short
	}
	return false
}

// Both shared stores use the same team audience and metric lookup keys.
func metricScopeFilter(ctx context.Context, ns string, teams []string, subject string) (map[string]string, string, map[string]any) {
	byScope := map[string]string{}
	scopes := make([]string, 0, len(teams))
	for _, team := range teams {
		scope := metricTeamScope(ctx, ns, team)
		scopes = append(scopes, scope)
		byScope[scope] = team
	}
	args := `where: { team_scope: { in: $scopes } }`
	vars := map[string]any{"scopes": scopes}
	if subject != "" {
		args = `where: { team_scope: { in: $scopes }, or: [{ term: { eq: $term } }, { initials: { eq: $term } }] }`
		vars["term"] = metricKey(subject)
	}
	return byScope, args, vars
}

func (s *graphjinService) metricSuggestions(ctx context.Context, ns string, b metricBook, subject string) ([]metricSuggestion, error) {
	out := []metricSuggestion{}
	teams := s.metricTeams(ctx)
	if len(teams) == 0 {
		return out, nil
	}
	byScope, args, vars := metricScopeFilter(ctx, ns, teams, subject)
	rows, err := s.internalStoreAllRows(ctx, "metric_contributions", args, "team_scope book_id calculation", vars)
	if err != nil {
		return nil, fmt.Errorf("list metric contributions: %w", err)
	}
	if len(rows) < s.metricThreshold() {
		return out, nil
	}
	type support struct {
		rule   metricDefinition
		team   string
		owners map[string]bool
	}
	counts := map[string]*support{}
	for _, row := range rows {
		scope, book := stringMapValue(row, "team_scope"), stringMapValue(row, "book_id")
		if byScope[scope] == "" || book == "" {
			continue
		}
		var d metricDefinition
		if json.Unmarshal([]byte(jsonMapString(row, "calculation")), &d) != nil || (subject != "" && !d.matches(subject)) {
			continue
		}
		id := metricSuggestionID(scope, d)
		if counts[id] == nil {
			counts[id] = &support{rule: d, team: byScope[scope], owners: map[string]bool{}}
		}
		counts[id].owners[book] = true
	}
	var snap *core.CatalogSnapshot
	role := s.gj().RequestRole(ctx)
	exact := false
	for id, c := range counts {
		if len(c.owners) < s.metricThreshold() || slices.Contains(b.Dismissed, id) {
			continue
		}
		if conflictsWithPersonalMetric(b.Active, c.rule) {
			continue
		}
		if snap == nil {
			snap = s.metricCatalog(ctx)
		}
		d, err := s.bindMetricIn(ctx, c.rule, snap)
		if err != nil || !s.canReadMetricColumns(d, role) {
			continue
		}
		out = append(out, metricSuggestion{ID: id, Team: c.team, Name: d.Name, Calculation: d.description(), Contributors: len(c.owners), rule: d})
		exact = exact || metricKey(subject) == metricKey(d.Name)
	}
	if exact {
		out = slices.DeleteFunc(out, func(item metricSuggestion) bool { return metricKey(subject) != metricKey(item.Name) })
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		if out[i].Team != out[j].Team {
			return out[i].Team < out[j].Team
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

var errSuggestionChanged = errors.New("This suggestion is no longer available. Refresh your metrics")

func (s *graphjinService) changeMetricSharing(ctx context.Context, ns string, cmd metricCommand) (any, error) {
	if !s.canChangeMetric(ctx, systemActionUpdate) {
		return nil, errMetricDisabled
	}
	if cmd.Team == "" || !slices.Contains(s.metricTeams(ctx), cmd.Team) {
		return nil, errMetricDisabled
	}
	b, err := s.metricBook(ctx, ns)
	if err != nil {
		return nil, err
	}
	for i, m := range b.Active {
		if m.ID != cmd.ID {
			continue
		}
		shared := slices.Contains(m.Shared, cmd.Team)
		if cmd.Action == "share" {
			if m.Adopted {
				return nil, errMetricDisabled
			}
			if !shared {
				if s.checkPersonalMetric(ctx, ns, m) != "passed" {
					return nil, errMetricUnavailable
				}
				b.Active[i].Shared = append(m.Shared, cmd.Team)
			}
		} else if shared {
			b.Active[i].Shared = slices.DeleteFunc(m.Shared, func(team string) bool { return team == cmd.Team })
		} else {
			return nil, errMetricConflict
		}
		if !shared || cmd.Action == "withdraw" {
			if err := s.writeMetricBook(ctx, ns, b); err != nil {
				return nil, err
			}
		}
		return map[string]bool{"shared": cmd.Action == "share"}, nil
	}
	return nil, errMetricConflict
}

func (s *graphjinService) decideMetricSuggestion(ctx context.Context, ns string, cmd metricCommand) (any, error) {
	if cmd.Action != "preview" && !s.canChangeMetric(ctx, systemActionInsert) {
		return nil, errMetricDisabled
	}
	b, err := s.metricBook(ctx, ns)
	if err != nil {
		return nil, err
	}
	items, err := s.metricSuggestions(ctx, ns, b, "")
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID != cmd.ID {
			continue
		}
		switch cmd.Action {
		case "dismiss":
			b.Dismissed = append(b.Dismissed, item.ID)
			if len(b.Dismissed) > 100 {
				b.Dismissed = b.Dismissed[1:]
			}
			return map[string]bool{"dismissed": true}, s.writeMetricBook(ctx, ns, b)
		case "preview":
			return s.previewMetric(ctx, ns, item.rule)
		case "adopt":
			m, read, err := s.saveMetricRule(ctx, ns, b, item.rule, metricSave{createOnly: true, adopted: true})
			if err != nil {
				return nil, err
			}
			row := viewMetric(m)
			row.Value = metricDisplay(read.Value, m.Rule.Unit)
			return row, nil
		}
	}
	return nil, errSuggestionChanged
}

func (s *graphjinService) previewMetric(ctx context.Context, ns string, d metricDefinition) (map[string]string, error) {
	q, vars := d.query()
	read, err := s.readMetric(ctx, ns, q, vars, d.Table, d.Operation+"_"+d.Column)
	if err != nil {
		return nil, err
	}
	return map[string]string{"preview": metricDisplay(read.Value, d.Unit)}, nil
}
