package agent

import (
	"errors"
	"regexp"
	"strings"
)

// DocumentPlan pins metric revisions and intent. Preview results and local
// reserves belong to the viewing session, outside the shared revision.
type DocumentPlan struct {
	Measures []DocumentPlanMeasure `json:"measures"`
}

type DocumentPlanMeasure struct {
	MetricID string `json:"metric_id"`
	Op       string `json:"op,omitempty"`
	Value    string `json:"value,omitempty"`
	Prefer   string `json:"prefer,omitempty"`
	Reserve  string `json:"reserve,omitempty"`
}

var documentPlanInteger = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

func (p DocumentPlan) Validate() error {
	if len(p.Measures) < 1 || len(p.Measures) > 4 {
		return errors.New("choose one to four saved metrics")
	}
	seen := make(map[string]bool, len(p.Measures))
	for _, m := range p.Measures {
		if m.MetricID == "" || len(m.MetricID) > 128 || strings.TrimSpace(m.MetricID) != m.MetricID || seen[m.MetricID] {
			return errors.New("choose a distinct saved revision for each metric")
		}
		seen[m.MetricID] = true
		if m.Prefer != "" && m.Prefer != "min" && m.Prefer != "max" {
			return errors.New("choose minimize, maximize or no preference")
		}
		if m.Op == "" {
			if m.Value == "" && m.Reserve == "" && m.Prefer != "" {
				continue
			}
		} else if (m.Op == "gte" || m.Op == "lte") && len(m.Value) <= 80 && documentPlanInteger.MatchString(m.Value) &&
			(m.Reserve == "" || (len(m.Reserve) <= 80 && !strings.HasPrefix(m.Reserve, "-") && documentPlanInteger.MatchString(m.Reserve))) {
			continue
		}
		return errors.New("use an inclusive whole-number bound with an optional nonnegative reserve, or choose a ranking preference")
	}
	return nil
}
