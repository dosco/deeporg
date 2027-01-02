package serv

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Explore is a bounded view of current records. These are separate
// populations: one decision can have both a task and a monitored case.
type pulseExplore struct {
	Section  string         `json:"section"`
	Day      string         `json:"day,omitempty"`
	Activity *pulseActivity `json:"activity,omitempty"`
	Records  []pulseRecord  `json:"records"`
	From     *time.Time     `json:"from,omitempty"`
	Zone     string         `json:"zone,omitempty"`
}

type pulseRecord struct {
	ID          string                    `json:"id"`
	Title       string                    `json:"title,omitempty"`
	State       string                    `json:"state"`
	At          *time.Time                `json:"at,omitempty"`
	Due         *time.Time                `json:"due,omitempty"`
	Opened      *time.Time                `json:"opened,omitempty"`
	Checks      int                       `json:"checks,omitempty"`
	Required    int                       `json:"required,omitempty"`
	MessageSeq  string                    `json:"message_seq,omitempty"`
	ThreadID    string                    `json:"thread_id,omitempty"`
	Delegations *gjagent.DelegationCounts `json:"delegations,omitempty"`
}

// A source is a lifecycle, never an individual agent, skill or Blueprint.
// The same authorization gates discovery and reading. Constructing this list
// for the brief must not enumerate any work.
type pulseSource struct {
	section   string
	revisions []string
	read      func(ctx context.Context, ns, owner string, list *pulseExplore, now time.Time) (bool, error)
}

func (s *graphjinService) pulseSources(ctx context.Context, ns string) []pulseSource {
	var sources []pulseSource
	if s.canDiscoverDecisionHistory(ctx) {
		sources = append(sources, pulseSource{"decisions", []string{"reviews", "artifacts", "tasks", "watches", "runs"}, s.pulseDecisionList})
	}
	tasks, runs := s.pulseProgressAvailable(ctx), ns == "" && s.canReadRunActivity(ctx)
	if tasks {
		sources = append(sources, pulseSource{"tasks", []string{"tasks"}, s.pulseTaskList})
	}
	if ns == "" && (s.canScheduleBlueprintReport(ctx) || s.standingAllowed(ctx)) {
		sources = append(sources, pulseSource{"cases", []string{"tasks", "watches", "artifacts"}, s.pulseCaseList})
	}
	if runs {
		sources = append(sources, pulseSource{"runs", []string{"runs", "notifications"}, s.pulseRunList})
	}
	if tasks || runs {
		sources = append(sources, pulseSource{"activity", []string{"runs", "notifications", "tasks"}, s.pulseActivityList})
	}
	return sources
}

func pulseSections(sources []pulseSource) []string {
	var sections []string
	for _, source := range sources {
		sections = append(sections, source.section)
	}
	return sections
}

func (s *graphjinService) explorePulse(ctx context.Context, ns, owner, section, id, day string, investigate bool, now time.Time) pulseSnapshot {
	sources := s.pulseSources(ctx, ns)
	out := pulseSnapshot{AsOf: now, PolicyVersion: 1, RefreshMS: 30000, Sections: pulseSections(sources)}
	if section == "" && len(out.Sections) > 0 {
		section = out.Sections[0]
	}
	index := slices.Index(out.Sections, section)
	if index < 0 || id != "" && section != "decisions" || day != "" && section != "tasks" && section != "runs" {
		return out
	}
	source := sources[index]
	var domains []string
	for _, name := range source.revisions {
		domains = append(domains, consoleRevision(name, workAccountID(ctx), owner))
	}
	for attempt := 0; attempt < 2; attempt++ {
		before, err := s.pulseRevisions(ctx, domains)
		if err != nil {
			break
		}
		list := &pulseExplore{Section: section, Day: day, Records: []pulseRecord{}}
		var partial bool
		var result *pulseResult
		if id != "" {
			result, err = s.pulseDecision(ctx, ns, owner, id, investigate, now)
			list = nil
		} else {
			partial, err = source.read(ctx, ns, owner, list, now)
			if err == errPulseDay {
				// A bookmarked day can age out between visits.
				return out
			}
		}
		if err != nil || ctx.Err() != nil {
			break
		}
		after, err := s.pulseRevisions(ctx, domains)
		if err == nil && maps.Equal(before, after) && core.SourceAccessStillCurrent(ctx) {
			out.Explore, out.Result, out.Partial = list, result, partial
			if result != nil && result.Due != nil && result.Due.After(now) {
				out.RefreshMS = min(out.RefreshMS, max(1, result.Due.Sub(now).Milliseconds()))
			}
			return out
		}
	}
	out.Partial = true
	return out
}

func pulseTaskRecord(row map[string]any) pulseRecord {
	r := pulseRecord{ID: stringMapValue(row, "id"), Title: truncateUTF8(stringMapValue(row, "goal"), 100),
		At: pulseTime(stringMapValue(row, "updated_at")), State: "open"}
	verify := stringMapValue(row, "verify_status")
	switch stringMapValue(row, "status") {
	case "closed":
		r.At = pulseTime(stringMapValue(row, "closed_at"))
		r.State = "unchecked"
		if verify == "verified" {
			r.State = "verified"
		}
	case "verifying":
		r.State = "checking"
		if verify == "pending" {
			r.State = "pending"
			r.Due = pulseTime(stringMapValue(row, "verify_after"))
		}
	case "open":
		// A failed attempt can include a query error. It does not prove a miss.
		if verify == "failed" {
			r.State = "unverified"
		}
	default:
		r.State = "unknown"
	}
	return r
}

func (s *graphjinService) pulseTaskList(ctx context.Context, _, owner string, list *pulseExplore, now time.Time) (bool, error) {
	end, err := s.pulseListWindow(ctx, list, now)
	if err != nil {
		return false, err
	}
	filter := pulseClosures(*list.From, end)
	if list.Day == "" {
		filter = gql.Or(filter, gql.Eq("status", "verifying"), gql.And(gql.Eq("status", "open"), gql.Eq("verify_status", "failed")))
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("tasks", "id goal status verify_status updated_at closed_at verify_after").
		Where(workOwnerScope(ctx, owner), filter).
		OrderBy(gql.Desc("updated_at"), gql.Asc("id")).Limit(pulseScanLimit+1))
	if err != nil {
		return false, err
	}
	for _, row := range rows[:min(len(rows), pulseScanLimit)] {
		list.Records = append(list.Records, pulseTaskRecord(row))
	}
	return len(rows) > pulseScanLimit, nil
}

func (s *graphjinService) pulseLinkedTask(ctx context.Context, row map[string]any) *pulseRecord {
	b := goalTaskFromApproval(row)
	if b.ID == "" || b.Pin == "" || !s.pulseProgressAvailable(ctx) {
		return nil
	}
	task, err := s.internalTaskStoreRow(ctx, b.ID)
	if err != nil || !matchesThreadOwner(task, stringMapValue(row, "owner_id"), workAccountID(ctx)) || taskDefinitionPin(task) != b.Pin {
		return nil
	}
	r := pulseTaskRecord(task)
	return &r
}

// Resolve the current assignment, publication, watch and actor grants just
// as an interactive monitor read would. Never tick a monitor from a GET.
func (s *graphjinService) pulseCases(ctx context.Context, w standingWorkflow, m standingMonitor, match string) []pulseRecord {
	if !m.Active || m.Pin == "" || len(m.Outcomes) == 0 || !w.allowed(s, ctx) {
		return nil
	}
	in, err := s.standingInput(ctx, w, m, false)
	if err != nil || in.pin != m.Pin {
		return nil
	}
	title := w.Title
	if w.ReportTask != "" {
		if m.Report == nil || m.Report.ID != w.ReportTask {
			return nil
		}
		title = in.publication.Rule.Name
	}
	var out []pulseRecord
	for i, o := range m.Outcomes {
		if o.Opened.IsZero() {
			continue
		}
		// Case numbers advance only on a new breach, including when the
		// retained window rolls forward. Closing a case preserves its ID.
		r := pulseRecord{ID: reviewKey(standingMonitorKey(ctx, w), strconv.Itoa(o.Number)), Title: title, Opened: &o.Opened}
		if o.Closed != nil {
			if match != "" && o.CaseKey != reviewKey(match) || o.Closed.Before(o.Opened) {
				continue
			}
			r.State, r.At = "recovered", o.Closed
		} else {
			if i != len(m.Outcomes)-1 || m.Case == "" || match != "" && match != m.Case {
				continue
			}
			r.State, r.At = "monitoring", &m.Checked
			r.Due = pulseTime(s.standingNextCheck(ctx, m))
			if m.Unknown {
				r.State = "unknown"
			} else if m.Report != nil {
				r.Checks, r.Required = m.RecoveryChecks, m.Mapping.Count.Checks
			}
		}
		out = append(out, r)
	}
	return out
}

func (s *graphjinService) pulseCaseList(ctx context.Context, _, _ string, list *pulseExplore, _ time.Time) (bool, error) {
	history, partial, err := s.standingHistories(ctx)
	if err != nil {
		return false, err
	}
	for _, h := range history {
		list.Records = append(list.Records, s.pulseCases(ctx, h.workflow, h.monitor, "")...)
	}
	slices.SortStableFunc(list.Records, func(a, b pulseRecord) int { return b.At.Compare(*a.At) })
	return partial, nil
}

func (s *graphjinService) pulseLinkedCase(ctx context.Context, row map[string]any) *pulseRecord {
	h, id := s.standingHistoryForApproval(ctx, row)
	if id == "" {
		return nil
	}
	records := s.pulseCases(ctx, h.workflow, h.monitor, id)
	if len(records) != 1 {
		return nil
	}
	return &records[0]
}

func (s *graphjinService) pulseRunList(ctx context.Context, _, _ string, list *pulseExplore, now time.Time) (bool, error) {
	end, err := s.pulseListWindow(ctx, list, now)
	if err != nil {
		return false, err
	}
	filter := pulseTimeWindow("finished_at", *list.From, end)
	if list.Day != "" {
		filter = pulseCompletedRuns(*list.From, end)
	}
	runs, partial, err := s.ownerRunActivity(ctx, filter, 50)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		// Thread titles can be copied from private prompts. Use the time and
		// a short reference instead, with a link back to the authorized chat.
		r := pulseRecord{ID: reviewKey(run.id), ThreadID: run.thread, State: run.status, At: pulseTime(run.finished)}
		r.MessageSeq, r.Delegations = run.messageSeq, run.delegations
		list.Records = append(list.Records, r)
	}
	return partial, nil
}
