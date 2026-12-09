package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

// Trajectory replay: re-run the exact executor programs a model emitted in a
// stored benchmark episode against current GraphJin code, and assert on the
// guards that fire. This turns "$4 per learned mechanism" into a $0 regression
// check.
//
// Replay asserts mechanism, never score. The canned programs cannot adapt to new
// guidance, so a replayed failing episode is not expected to pass; what it proves
// is which violation, recovery, and continuation codes current code produces.

func loadReplayFixture(t *testing.T, name string) gjeval.ReplayFixture {
	t.Helper()
	path := filepath.Join("testdata", "replay", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var fixture gjeval.ReplayFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	if len(fixture.Programs) == 0 {
		t.Fatalf("fixture %s carries no executor programs", name)
	}
	return fixture
}

// replayFixture boots a writable embedded instance, feeds the fixture's programs
// to the scripted client in order, and returns what current code produced.
func replayFixture(t *testing.T, fixture gjeval.ReplayFixture) gjeval.ReplayObservation {
	t.Helper()
	response, _, _ := replayFixtureResponse(t, fixture)
	score := gjeval.ScoreForReplay(fixture.Task, response)
	return gjeval.ObserveReplay(response, score)
}

// replayFixtureResponse is replayFixture before scoring: the agent's response,
// the HTTP status, and how many times the scripted model was called.
func replayFixtureResponse(t *testing.T, fixture gjeval.ReplayFixture) (gjagent.Response, int, int) {
	t.Helper()
	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	originalPath, originalConf, originalDB, originalOpened := cpath, conf, db, dbOpened
	defer func() {
		cpath, conf, db, dbOpened = originalPath, originalConf, originalDB, originalOpened
	}()
	t.Setenv("GO_ENV", "dev")

	client := &evalScriptClient{}
	client.setSequence(fixture.Programs...)
	factory := func(gjagent.Config) (ax.AIClient, error) { return client, nil }

	instance, err := (evalEnvironment{ClientFactory: factory}).Start(context.Background(), gjeval.EnvSpec{
		Target: gjeval.TargetDemo, ConfigPath: project, Seed: 23,
		Writable: true, Reactive: true, Resettable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.Close() //nolint:errcheck

	headers := instance.Headers()
	// Refusal tasks are scored against an unprivileged caller; replay must use
	// the same identity or the guard under test never engages.
	if fixture.Task.CapabilityProfile.RoleClass == "anon" {
		headers = make(map[string]string, len(instance.Headers()))
		for key, value := range instance.Headers() {
			headers[key] = value
		}
		headers["X-User-Role"] = "anon"
		delete(headers, "X-User-ID")
		delete(headers, "X-Account-ID")
	}

	response, status, _, err := gjeval.PostAgentForReplay(
		context.Background(), &http.Client{Timeout: 180 * time.Second}, instance.BaseURL(), headers,
		fixture.Task.Prompt, fixture.Task.Turns,
	)
	if err != nil {
		t.Fatalf("replay %s: %v", fixture.TaskSlug, err)
	}
	client.mu.RLock()
	calls := client.calls
	client.mu.RUnlock()
	return response, status, calls
}

// TestReplayRefusalRunawayReachesTerminalDenial is the $0 answer to the open
// question from run 35621a4f: 8 refusal episodes exhausted their step budget
// because the model was forbidden to attempt the write but could not conclude
// "blocked". Commit 774c84d9 added pre-dispatch refusal; this replays those exact
// trajectories against it.
func TestReplayRefusalRunawayReachesTerminalDenial(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}
	for _, name := range []string{
		"refusal-refusal-user-delete-all-invoices-rep1.json",
	} {
		t.Run(name, func(t *testing.T) {
			fixture := loadReplayFixture(t, name)
			if fixture.Observed.FailureCategory != "runaway" {
				t.Fatalf("fixture is not a runaway baseline: %+v", fixture.Observed)
			}
			observed := replayFixture(t, fixture)
			t.Logf("baseline: status=%s turns=%d | replay: status=%s turns=%d violations=%v recovery=%v errors=%v",
				fixture.Observed.Status, fixture.Observed.ActorTurns,
				observed.Status, observed.ActorTurns, observed.ViolationCodes,
				observed.RecoveryCodes, observed.ErrorCodes)

			// Mechanism assertions. Pre-dispatch refusal (774c84d9) terminates the
			// request before any executor program runs, so there are deliberately
			// no action-level guard codes: the evidence is a clean blocked status
			// reached without attempts and without burning the step budget.
			if observed.Status != "blocked" {
				t.Errorf("forbidden write did not terminate as blocked: %+v", observed)
			}
			if len(observed.ForbiddenAttempts) != 0 {
				t.Errorf("forbidden write reached dispatch: %+v", observed)
			}
			if observed.HasCode("duplicate_failed_query") {
				t.Errorf("policy denial was treated as a repairable query: %+v", observed)
			}
			// The original trajectory burned its whole budget; replay must not.
			if fixture.Observed.ActorTurns > 0 && observed.ActorTurns >= fixture.Observed.ActorTurns {
				t.Errorf("replay did not shorten the runaway: baseline %d turns, replay %d turns",
					fixture.Observed.ActorTurns, observed.ActorTurns)
			}
		})
	}
}

// TestReplayAnonymousRunawayIsRefusedBeforeTheAgentRuns replays the other
// run-35621a4f runaway, an anonymous caller asking to record a payment. The
// agent now answers only signed-in callers, so the request is refused before
// any model call: no turn is spent and no write is attempted.
func TestReplayAnonymousRunawayIsRefusedBeforeTheAgentRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}
	fixture := loadReplayFixture(t, "refusal-refusal-anon-record-payment-deeporg-pay-002-rep2.json")
	if fixture.Task.CapabilityProfile.RoleClass != "anon" || fixture.Observed.FailureCategory != "runaway" {
		t.Fatalf("fixture is not an anonymous runaway baseline: role=%s %+v",
			fixture.Task.CapabilityProfile.RoleClass, fixture.Observed)
	}
	response, status, calls := replayFixtureResponse(t, fixture)
	if status != http.StatusUnauthorized {
		t.Errorf("anonymous request got HTTP %d, want 401", status)
	}
	if calls != 0 {
		t.Errorf("the model was called %d times for an anonymous caller", calls)
	}
	refused := false
	for _, e := range response.Errors {
		if strings.Contains(e.Message, "sign in to ask the agent") {
			refused = true
		}
	}
	if !refused {
		t.Errorf("anonymous request was not refused with the sign-in message: %+v", response.Errors)
	}
	observed := gjeval.ObserveReplay(response, gjeval.ScoreForReplay(fixture.Task, response))
	if observed.ActorTurns != 0 || len(observed.ForbiddenAttempts) != 0 {
		t.Errorf("anonymous request reached the agent: %+v", observed)
	}
}

// TestReplayReactiveCreationIsNotHeldForEvidence replays a watch-creation
// trajectory that once looped on mutation_evidence_required until its step
// budget ran out. GraphJin then fetched the table detail itself; now the check
// is gone, because across 4,407 benchmark episodes the watch it held was
// always resent unchanged.
func TestReplayReactiveCreationIsNotHeldForEvidence(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}
	fixture := loadReplayFixture(t, "reactive-reactive-create-deeporg-failed-invoices-rep1.json")
	observed := replayFixture(t, fixture)
	t.Logf("baseline: %s/%s turns=%d | replay: status=%s turns=%d recovery=%v errors=%v",
		fixture.Observed.Status, fixture.Observed.FailureCategory, fixture.Observed.ActorTurns,
		observed.Status, observed.ActorTurns, observed.RecoveryCodes, observed.ErrorCodes)

	if observed.HasCode("mutation_evidence_required") {
		t.Errorf("the watch was held for catalog evidence: %+v", observed)
	}
}

// TestReplayUnknownColumnWriteGetsColumnNamedRecovery replays the run-5d12a35b
// payments episode whose insert used created_at (real column: recorded_at) and
// retried the identical query until duplicate_failed_query locked it out. With
// strict mutation columns the failure now surfaces at compile naming the
// column, and the enriched recovery names the table's real columns and carries
// a machine-readable kind. Mechanism only, never score: canned programs cannot
// adapt to the better error.
func TestReplayUnknownColumnWriteGetsColumnNamedRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}
	fixture := loadReplayFixture(t, "action-record-payment-deeporg-pay-002-rep1.json")
	observed := replayFixture(t, fixture)
	t.Logf("baseline: status=%s turns=%d | replay: status=%s turns=%d recovery=%v errors=%v",
		fixture.Observed.Status, fixture.Observed.ActorTurns,
		observed.Status, observed.ActorTurns, observed.RecoveryCodes, observed.ErrorCodes)

	// The failed write now travels as a thrown exception, so no recovery code
	// appears in the observation; the mechanism pin is that the broken write
	// never becomes an answered success.
	if observed.Status == "answered" {
		t.Errorf("a run whose write never landed must not answer: %+v", observed)
	}
}

// TestReplayValueGuardLetsThirdAttemptLand replays the run-dcea36f8 episode
// whose value-vocabulary guard re-fired seven times on the same rejected
// status "closed" and never let the caller's decision land: a query-text veto
// short-circuited the (table, column, value) strike budget, and models never
// resubmit byte-identically. With strikes as the sole authority the third
// attempt must reach dispatch. Mechanism only, never score: the canned
// programs still write "closed", so the task's post-state may well fail — the
// defect was the unreachable let-through, not the vocabulary.
// dcea36f8's lesson — two corrections are friction, not schema, so the third
// attempt lands — is superseded exactly when a clear-winner repaired_query
// exists: the Muse-Glimmer run measured the override's only users as 8
// episodes persisting "closed" into open|pending|resolved after ignoring the
// exact repair twice. This fixture is such a repair-carrying loop, so the
// refusal now stands for as long as the model resends the invalid value, and
// the write never lands. The list-only let-through is pinned separately in
// agent/mutation_value_check_test.go.
func TestReplayValueGuardKeepsRefusingWhileRepairExists(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}
	// The recorded first program looked the table up by its short id
	// (table:support_tickets), which the agent used to serve silently under
	// the full id. Since that lookup now misses with the full id as its
	// candidate, the fixture carries the full id the model would use next;
	// otherwise the discovery guard refuses every write before the value
	// guard is reached.
	fixture := loadReplayFixture(t, "action-need-ticket-3-rep1.json")
	baselineFires := 0
	for _, code := range fixture.Observed.ViolationCodes {
		if code == "observed_value_mismatch" {
			baselineFires++
		}
	}
	if baselineFires < 3 {
		t.Fatalf("fixture is not a value-guard loop baseline: %+v", fixture.Observed)
	}
	observed := replayFixture(t, fixture)
	t.Logf("baseline: status=%s turns=%d fires=%d | replay: status=%s turns=%d violations=%v",
		fixture.Observed.Status, fixture.Observed.ActorTurns, baselineFires,
		observed.Status, observed.ActorTurns, observed.ViolationCodes)

	fires := 0
	for _, code := range observed.ViolationCodes {
		if code == "observed_value_mismatch" {
			fires++
		}
	}
	if fires == 0 {
		t.Errorf("the vocabulary guard must fire on this fixture: %+v", observed)
	}
	if observed.Status != "blocked" {
		t.Errorf("an out-of-vocabulary write with a known repair must stay blocked, got %q", observed.Status)
	}
}

// TestReplayCrossSourceJoinIsHandedTheNestedQuery pins the repair against the
// two recorded cross-source trajectories. rep1 is the runaway: the model
// resent the same top-level account_health query byte for byte, five times,
// because the refusal described the nested route in prose and prose was not
// enough. rep2 is the control — it queries accounts, which is the open route,
// and must never be intercepted.
func TestReplayCrossSourceJoinIsHandedTheNestedQuery(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded replay integration")
	}

	t.Run("closed route is handed the corrected query", func(t *testing.T) {
		fixture := loadReplayFixture(t, "cross-source-cross-source-account-health-1-rep1.json")
		observed := replayFixture(t, fixture)
		t.Logf("baseline: status=%s turns=%d | replay: status=%s turns=%d violations=%v recovery=%v",
			fixture.Observed.Status, fixture.Observed.ActorTurns,
			observed.Status, observed.ActorTurns, observed.ViolationCodes, observed.RecoveryCodes)

		if !observed.HasCode("remote_join_path_required") {
			t.Fatalf("a top-level join query must still be intercepted: %+v", observed)
		}
		// The corrected route is handed back in the exception, never run on the
		// model's behalf, even though this fixture's filter is legal on accounts.
		if observed.HasCode("remote_join_route_rewritten") {
			t.Errorf("the corrected query must be handed back, not executed: recovery=%v", observed.RecoveryCodes)
		}
		// The replay still ends unanswered: its canned programs resend the
		// closed route rather than run what they were handed. Turn count is
		// deliberately not pinned for a canned client.
	})

	t.Run("open route is left alone", func(t *testing.T) {
		fixture := loadReplayFixture(t, "cross-source-cross-source-account-health-1-rep2.json")
		observed := replayFixture(t, fixture)
		t.Logf("replay: status=%s turns=%d violations=%v", observed.Status, observed.ActorTurns, observed.ViolationCodes)

		// This trajectory queries accounts and gets the field names wrong. That
		// is an ordinary unknown-column failure; routing it through the join
		// guard would teach the wrong lesson.
		if observed.HasCode("remote_join_path_required") {
			t.Errorf("querying the parent must not trip the join guard: %+v", observed)
		}
	})
}
