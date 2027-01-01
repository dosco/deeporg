package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

var errBlueprintStale = errors.New("This Blueprint or your access changed. Check the bot, pinned skill and published count before trying again.")

type blueprintMapping struct {
	Name        string `json:"name"`
	Release     string `json:"release,omitempty"`
	Profile     string `json:"profile"`
	Skill       string `json:"skill"`
	Publication string `json:"publication"`
	Date        string `json:"date,omitempty"`
	Before      string `json:"before,omitempty"`
	Maximum     int    `json:"maximum"`
}

type blueprintChoice struct {
	Cron          string   `json:"cron,omitempty"`
	Zone          string   `json:"zone,omitempty"`
	ExpiresAt     string   `json:"expires_at,omitempty"`
	Maximum       int      `json:"maximum,omitempty"`
	Release       string   `json:"release,omitempty"`
	SharedVersion string   `json:"shared_version,omitempty"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Dates         []string `json:"dates,omitempty"`
}

type blueprintBinding struct {
	Mapping blueprintMapping    `json:"blueprint"`
	Pin     string              `json:"pin"`
	Origin  blueprintTeamOrigin `json:"origin,omitzero"`
}

type blueprintReport struct {
	Reused   *blueprintMapping `json:"reused,omitempty"`
	Value    string            `json:"value"`
	Summary  string            `json:"summary"`
	Passed   bool              `json:"passed"`
	Review   string            `json:"review"`
	Task     string            `json:"task,omitempty"`
	Thread   string            `json:"thread,omitempty"`
	Existing bool              `json:"existing,omitempty"`
}

func (s *graphjinService) blueprintsAllowed(ctx context.Context) bool {
	return !isAgentCaller(ctx) && !s.conf().Agent.ReadOnly && s.profilesEnabled() && s.skillsEnabled() && s.metricsEnabled(ctx) && s.tasksEnabled() &&
		s.canOpenNotificationThread(ctx) && s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionUpdate) &&
		s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionRead) && s.nativeSystemRootAccess(ctx, tasksRootTable, systemActionInsert) &&
		s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) && core.SourceAccessStillCurrent(ctx)
}

func blueprintByName(name string) (blueprint, bool) {
	for _, b := range blueprintCatalog {
		if b.Name == name {
			return b, true
		}
	}
	return blueprint{}, false
}

func blueprintPublicationID(p workPublication) string {
	return documentHash(p.team, p.ID, workFormula(p.Rule))
}

// Read only the date columns exposed to this caller on the published table.
// Adding a cutoff may narrow the published set but cannot remove its filters.
func (s *graphjinService) blueprintDates(ctx context.Context, d metricDefinition) map[string]string {
	schema, err := s.gj().GetTableSchemaFor(ctx, d.Database, d.Table)
	if err != nil || schema == nil || schema.Schema != d.Schema || schema.Blocked {
		return nil
	}
	out := map[string]string{}
	for _, c := range schema.Columns {
		kind := strings.ToLower(c.Type)
		if isDateColumn(c) && (strings.Contains(kind, "date") || strings.HasPrefix(kind, "timestamp")) && metricIdentifier.MatchString(c.Name) && !slices.ContainsFunc(d.Filters, func(f metricFilter) bool { return f.Column == c.Name }) {
			out[c.Name] = c.Type
		}
	}
	return out
}

func (s *graphjinService) blueprintPublications(ctx context.Context, ns string) ([]workPublication, error) {
	pubs, err := s.eligibleWorkMetrics(ctx, ns)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(pubs, func(p workPublication) bool { return !p.blueprintCount() }), nil
}

func (p workPublication) blueprintCount() bool {
	return p.Rule.Operation == "count" && p.Rule.Measure.CurrencyColumn == "" && workFormula(p.Rule) != ""
}

func (p workPublication) blueprintLabel() string {
	team := p.team
	if team == "" {
		team = "Organization"
	}
	return team + " · " + p.Rule.Name + " · " + p.Rule.description()
}

func (s *graphjinService) blueprintOptions(ctx context.Context, ns string, b blueprint) (map[string]any, error) {
	pubs, err := s.blueprintPublications(ctx, ns)
	if err != nil {
		return nil, err
	}
	var choices []blueprintChoice
	for _, p := range pubs {
		opt := blueprintChoice{ID: blueprintPublicationID(p), Name: p.blueprintLabel()}
		if b.Metric.Window == "before" {
			for field := range s.blueprintDates(ctx, p.Rule) {
				opt.Dates = append(opt.Dates, field)
			}
			if len(opt.Dates) == 0 {
				continue
			}
			slices.Sort(opt.Dates)
		}
		choices = append(choices, opt)
	}
	owner, _ := artifactUserID(ctx)
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("tasks", taskStoreFields).Where(workOwnerScope(ctx, owner), gql.Eq("status", "open")))
	if err != nil {
		return nil, err
	}
	var saved []blueprintChoice
	for _, row := range rows {
		assignment, ok := blueprintAssignment(ctx, ns, row)
		if ok && assignment.Mapping.Name == b.Name {
			label := stringMapValue(row, "goal")
			if release := assignment.Mapping.Release; len(release) >= 12 {
				label += " · " + release[:12]
			}
			saved = append(saved, blueprintChoice{ID: stringMapValue(row, "id"), Name: label, Maximum: assignment.Mapping.Maximum, Release: assignment.Mapping.Release, SharedVersion: assignment.Origin.Version})
		}
	}
	return map[string]any{"metrics": choices, "assignments": saved, "can_monitor": ns == "" && s.canScheduleBlueprintReport(ctx)}, nil
}

func blueprintScope(ctx context.Context, ns string) string {
	owner, _ := artifactUserID(ctx)
	return labelStorageKey(ctx, documentHash(workMetricScope(owner, workAccountID(ctx), ns), localAccountInstance(ctx), runtimeRoleClass(ctx)))
}

func (a blueprintBinding) id(ctx context.Context, ns string) string {
	return "task:bp_" + documentHash(blueprintScope(ctx, ns), a)[:32]
}

func (m blueprintMapping) goal() string {
	name := strings.ReplaceAll(m.Name, "-", " ")
	if m.Before != "" {
		name += " before " + m.Before
	}
	return fmt.Sprintf("Check %s (target at most %d)", name, m.Maximum)
}

// A task snapshot is editable. Its contents alone never convey authority.
// Match the original server-derived task ID and owner, then re-resolve all
// references and the current publication before each delivery.
func blueprintAssignment(ctx context.Context, ns string, row map[string]any) (blueprintBinding, bool) {
	var a blueprintBinding
	owner, _ := artifactUserID(ctx)
	ok := matchesThreadOwner(row, owner, workAccountID(ctx)) && stringMapValue(row, "status") == "open" &&
		strings.HasPrefix(stringMapValue(row, "id"), "task:bp_") &&
		json.Unmarshal([]byte(jsonMapString(row, "snapshot_json")), &a) == nil &&
		a.Pin != "" && a.id(ctx, ns) == stringMapValue(row, "id") && stringMapValue(row, "goal") == a.Mapping.goal()
	return a, ok
}

func (s *graphjinService) resolveBlueprint(ctx context.Context, ns string, m blueprintMapping, b blueprint) (blueprintBinding, workPublication, error) {
	return s.resolveBlueprintMetric(ctx, ns, m, b, nil, "", blueprintTeamOrigin{})
}

// Only a scheduled replay of a previously reviewed assignment supplies a
// grant. It names exactly one publication, never a set of group claims.
func (s *graphjinService) resolveBlueprintMetric(ctx context.Context, ns string, m blueprintMapping, b blueprint, grant *workMetric, task string, origin blueprintTeamOrigin) (blueprintBinding, workPublication, error) {
	var zero blueprintBinding
	var pub workPublication
	if b.Name != m.Name || m.Maximum < 0 || m.Maximum > maxBlueprintMaximum || !s.blueprintsAllowed(ctx) {
		return zero, pub, errBlueprintStale
	}
	bot, botRevision, skillRevision := s.blueprintActor(ctx, m.Profile, m.Skill)
	if bot == nil {
		return zero, pub, errBlueprintStale
	}
	if grant != nil {
		current, err := s.currentWorkMetric(ctx, ns, *grant, true)
		if err != nil || current.ID == "" || !current.blueprintCount() || !grant.matchesFormula(current.Rule) || blueprintPublicationID(current) != m.Publication {
			return zero, pub, errBlueprintStale
		}
		pub = current
	} else {
		pubs, err := s.blueprintPublications(ctx, ns)
		if err != nil {
			return zero, pub, errBlueprintStale
		}
		for _, p := range pubs {
			if blueprintPublicationID(p) == m.Publication {
				pub = p
				break
			}
		}
		if pub.ID == "" {
			return zero, pub, errBlueprintStale
		}
	}
	var dateType string
	if b.Metric.Window == "before" {
		dateType = s.blueprintDates(ctx, pub.Rule)[m.Date]
		if _, err := time.Parse(time.DateOnly, m.Before); err != nil || dateType == "" {
			return zero, pub, errBlueprintStale
		}
	} else if m.Date != "" || m.Before != "" {
		return zero, pub, errBlueprintStale
	}
	current := pinBlueprint(ctx, ns, m, b, bot, botRevision, skillRevision, dateType)
	current.Origin = origin
	if task != "" && current.id(ctx, ns) != task {
		previous, err := s.priorBlueprintBinding(ctx, ns, task, current, b, bot, botRevision, skillRevision, dateType)
		return previous, pub, err
	}
	return current, pub, nil
}

func pinBlueprint(ctx context.Context, ns string, m blueprintMapping, b blueprint, bot *gjagent.ProfileInstructions, botRevision, skillRevision int64, dateType string) blueprintBinding {
	pin := documentHash(b.digest(), blueprintScope(ctx, ns), m, bot, botRevision, skillRevision, dateType, workspaceScope(ctx).version)
	return blueprintBinding{Mapping: m, Pin: pin}
}

func (s *graphjinService) previewBlueprint(ctx context.Context, ns string, m blueprintMapping, task string, b blueprint, epoch int64, origin blueprintTeamOrigin) (blueprintBinding, blueprintReport, error) {
	var out blueprintReport
	binding, p, err := s.resolveBlueprintMetric(ctx, ns, m, b, nil, task, origin)
	if err != nil || (task != "" && binding.id(ctx, ns) != task) {
		return binding, out, errBlueprintStale
	}
	return s.previewBoundBlueprint(ctx, ns, binding, p, epoch)
}

func (s *graphjinService) previewBoundBlueprint(ctx context.Context, ns string, binding blueprintBinding, p workPublication, epoch int64) (blueprintBinding, blueprintReport, error) {
	var out blueprintReport
	m := binding.Mapping
	value, description, err := s.readBlueprintCount(ctx, ns, p, m)
	if err != nil {
		return binding, out, err
	}
	out.Passed, err = blueprintPasses(value, m.Maximum)
	if err != nil {
		return binding, out, errBlueprintStale
	}
	out.Value = value
	verdict := "above target"
	if out.Passed {
		verdict = "within target"
	}
	out.Summary = fmt.Sprintf("%s · %s. %s is %s (%s).", m.goal(), verdict, p.Rule.Name, value, description)
	out.Review = s.blueprintProof(ctx, ns, "activate", binding, value, epoch)
	return binding, out, nil
}

func (s *graphjinService) readBlueprintCount(ctx context.Context, ns string, p workPublication, m blueprintMapping) (string, string, error) {
	value, err := s.replayBlueprintCount(ctx, ns, p)
	if err != nil {
		return "", "", err
	}
	description := p.Rule.description()
	if m.Before != "" {
		q, vars, err := p.Rule.filteredAggregate()
		if err != nil {
			return "", "", errBlueprintStale
		}
		vars["before"] = m.Before
		doc, raw, err := q.Where(gql.Lt(m.Date, gql.Param("before"))).Build(vars)
		if err != nil {
			return "", "", errBlueprintStale
		}
		read, err := s.readMetric(ctx, ns, doc.String(), raw, p.Rule.Table, "count_"+p.Rule.Column)
		if err != nil {
			return "", "", errBlueprintStale
		}
		value = read.Value
		description += fmt.Sprintf(" with %s before %s", m.Date, m.Before)
	}
	_, err = strconv.ParseUint(value, 10, 53)
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return "", "", errBlueprintStale
	}
	return value, description, nil
}

func (s *graphjinService) replayBlueprintCount(ctx context.Context, ns string, p workPublication) (string, error) {
	resp, ok := s.replayWorkMetric(ctx, ns, p)
	if !ok {
		return "", errBlueprintStale
	}
	observed, err := (watchMetric{Path: "value", Op: watchMetricReport}).observe(resp.Data)
	if err != nil || observed.Value == nil || !core.SourceAccessStillCurrent(ctx) {
		return "", errBlueprintStale
	}
	value := fmt.Sprint(observed.Value)
	if _, err := strconv.ParseUint(value, 10, 53); err != nil {
		return "", errBlueprintStale
	}
	return value, nil
}

func blueprintPasses(value string, maximum int) (bool, error) {
	return evaluateTaskVerifyExpectation(json.Number(value), taskVerifySpec{Expect: taskVerifyExpectation{Op: "le", Value: json.RawMessage(strconv.Itoa(maximum))}})
}

// Use the home thread's writer claim inside the same installation transaction
// as the task insert. A failed delivery leaves no runnable assignment.
func (s *graphjinService) deliverBlueprint(ctx context.Context, ns string, a blueprintBinding, report *blueprintReport, activate bool) error {
	owner, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	id := a.id(ctx, ns)
	speaker := participantBotID(ctx, a.Mapping.Profile)
	var tid string

	db, kind, _, _, ok := s.taskDB()
	if !ok {
		return errBlueprintStale
	}
	run := "blueprint_" + taskRandomHex()
	_, err := storeWithBusyRetry(ctx, kind, func() (bool, error) {
		report.Existing = false
		return true, storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
			c := withAccessTx(withStoreTx(ctx, tx), db, tx)
			// A new chat is also rolled back if the task cap or delivery fails.
			home, err := s.profileHomeThread(c, a.Mapping.Profile)
			if err != nil {
				return err
			}
			// Require needs a Core-owned transaction. Here the assignment
			// and message share a caller-owned transaction. Lock the idle
			// thread with a guarded update and verify the claim below.
			tid = stringMapValue(home, "id")
			_, err = s.internalStoreRows(c, s.storeQuery("threads", "id").
				Where(workOwnerScope(c, owner), gql.Eq("id", tid), gql.Eq("active_run_id", "")).
				Update(map[string]any{"active_run_id": run}))
			if err != nil {
				return err
			}
			t, err := s.ownedThreadStoreRow(c, tid)
			if err != nil || !matchesThreadOwner(t, owner, account) || threadBotID(t) != speaker || stringMapValue(t, "status") != "open" || threadHasSource(t) {
				return errBlueprintStale
			}
			if stringMapValue(t, "active_run_id") != run {
				return errThreadBusy
			}
			row, err := s.internalTaskStoreRow(c, id)
			if err != nil {
				return err
			}
			if row == nil && activate {
				_, err = newTaskControlPlane(s).saveTask(c, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"goal": a.Mapping.goal(), "snapshot_json": mustMarshalString(a)}}, id)
				if err != nil {
					return err
				}
			} else {
				if stored, ok := blueprintAssignment(c, ns, row); !ok || stored != a {
					return errBlueprintStale
				}
				if activate {
					report.Existing = true
					return s.releaseThreadRun(c, tid, run)
				}
			}
			if !core.SourceAccessStillCurrent(c) {
				return errBlueprintStale
			}
			msg := messageSpec{ThreadID: tid, SpeakerID: speaker, OwnerID: owner, AccountID: account, Role: "assistant", Content: report.Summary, Status: "answered"}
			if a.Mapping.Release == "" {
				msg.ResponseJSON = mustMarshalString(map[string]string{
					"status": "answered", "answer": report.Summary, "blueprint_check": id,
				})
			}
			_, err = s.appendMessage(c, msg)
			if err != nil {
				return err
			}
			status, body := "above_target", "The checked count was above the target."
			if report.Passed {
				status, body = "within_target", "The checked count was within the target."
			}
			if _, _, err := newTaskControlPlane(s).appendTaskEntry(c, taskEntrySpec{
				TaskID: id, Origin: "verification", TraceID: run, Status: status, Body: body,
			}); err != nil {
				return err
			}
			return s.releaseThreadRun(c, tid, run)
		})
	})
	if err != nil {
		return err
	}
	report.Task, report.Thread = id, tid
	if report.Existing {
		return nil
	}
	s.markTaskChanged("Blueprint check")
	if err := s.bumpArtifactRevision(ctx, "tasks"); err != nil {
		return err
	}
	s.consoleChanged(ctx, "threads", account, owner)
	return nil
}

func (s *graphjinService) blueprintActor(ctx context.Context, profile, skillID string) (*gjagent.ProfileInstructions, int64, int64) {
	var bot *gjagent.ProfileInstructions
	var revision int64
	if profile == "default" {
		// Pin the chosen skill to this assignment only. Home has no profile
		// artifact and does not gain ambient access to the assignment.
		skills, err := s.profileSkills(ctx, []string{skillID}, false)
		if err != nil || len(skills) != 1 || skills[0].ID != skillID {
			return nil, 0, 0
		}
		bot = &gjagent.ProfileInstructions{Name: "Primary bot", Skills: skills}
	} else {
		row, err := s.visibleProfileRow(ctx, profile)
		if err != nil || row == nil || stringMapValue(row, "id") != profile || stringMapValue(row, "target_ref") != "" || profileRunsAs(row) == profileRunsAsService {
			return nil, 0, 0
		}
		revision = int64MapValue(row, "revision")
		bot = s.botInstructions(ctx, row)
		if bot == nil || !slices.ContainsFunc(bot.Skills, func(skill gjagent.SkillDoc) bool { return skill.ID == skillID }) {
			return nil, 0, 0
		}
	}
	skillRow, err := s.rawArtifactRow(ctx, skillID)
	if err != nil || skillRow == nil {
		return nil, 0, 0
	}
	return bot, revision, int64MapValue(skillRow, "revision")
}
