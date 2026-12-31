package serv

import "errors"

// Inputs to selection are already scoped to the caller, tenant and namespace.
// Only the service can supply teams with verified membership. Sharing and
// endorsement are independent of this decision. An empty team ID means a
// private conversation, even for someone who belongs to several teams.
type metricChoices struct {
	personal     []metricRevision
	teams        []metricTeam
	organization []metricRevision
}

type metricTeam struct {
	id          string
	defaults    []metricRevision
	suggestions []metricRevision
}

type metricSelection struct {
	revision         metricRevision
	source           string
	mayOfferAdoption bool
}

var (
	errMetricAmbiguous = errors.New("Several of your metrics have those initials. Please use the full name")
	errMetricTeam      = errors.New("Your teams use different definitions. Which team should I use?")
)

// An exact name takes precedence over initials. A more specific request
// (e.g. a breakdown or date range) never matches a bare total.
func matchMetric(rules []metricRevision, subject string) (metricRevision, error) {
	var found metricRevision
	ambiguous := false
	for _, m := range rules {
		if metricKey(m.Rule.Name) == metricKey(subject) {
			return m, nil
		}
		if m.Rule.matches(subject) {
			ambiguous = found.ID != ""
			found = m
		}
	}
	if ambiguous {
		return metricRevision{}, errMetricAmbiguous
	}
	return found, nil
}

// Select before applying access checks. Losing access to a selected definition
// must never silently change the answer to a different team's calculation.
func (c metricChoices) selectMetric(question, team string, readable func(metricDefinition) bool) (metricSelection, error) {
	var none, result metricSelection
	subject := metricSubject(question)
	if subject == "" {
		return none, nil
	}
	selectFrom := func(rules []metricRevision, source string) (metricSelection, error) {
		m, err := matchMetric(rules, subject)
		if err != nil || m.ID == "" {
			return none, err
		}
		if !readable(m.Rule) {
			return none, errMetricUnavailable
		}
		return metricSelection{revision: m, source: source}, nil
	}
	if team == "" {
		if choice, err := selectFrom(c.personal, "personal"); err != nil || choice.revision.ID != "" {
			return choice, err
		}
	}
	eligible, conflict, offer := team == "", false, false
	for _, t := range c.teams {
		if team != "" && t.id != team {
			continue
		}
		eligible = true
		choice, err := selectFrom(t.defaults, t.id)
		if err != nil {
			return none, err
		}
		if team == "" && !offer {
			// A suggestion is optional, even if since endorsed. A private
			// choice already returned above, so it cannot count as support.
			suggestion, err := selectFrom(t.suggestions, t.id)
			offer = err == nil && suggestion.revision.ID != ""
		}
		if choice.revision.ID == "" {
			continue
		}
		if result.revision.ID == "" {
			result = choice
		} else if !result.revision.Rule.equivalent(choice.revision.Rule) {
			conflict = true
		}
	}
	if !eligible {
		return none, errMetricUnavailable
	}
	if conflict {
		return none, errMetricTeam
	}
	if result.revision.ID == "" {
		var err error
		result, err = selectFrom(c.organization, "organization")
		if err != nil {
			return none, err
		}
	}
	result.mayOfferAdoption = offer
	return result, nil
}

// Filters are sorted and values are typed at parse time. The query includes
// the database, schema, table, operation, column and every predicate.
func (d metricDefinition) equivalent(other metricDefinition) bool {
	q, vars, err := d.query()
	q2, vars2, err2 := other.query()
	return err == nil && err2 == nil && q == q2 && string(vars) == string(vars2) && d.Measure == other.Measure && d.Unit == other.Unit
}
