package serv

import (
	"slices"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// The original visible conversation already resolves the removal because two
// routes are jointly said to use the same window. Keep the window mapping but
// leave the pilot membership open so listing unchanged routes adds information.
func shareDispatchWithUnknownRemoval(tc shareHoldout) shareHoldout {
	tc.Turns = slices.Clone(tc.Turns)
	tc.Turns[3].Question = "What pickup window does each route use?"
	tc.Turns[3].Answer = "North and East use the second window. West uses the first. Either window can be used by routes remaining in the pilot."
	return tc
}

func TestLiveShareDispatchUnknownRemoval(t *testing.T) {
	for _, tc := range shareHoldouts(t, complexHoldout) {
		if tc.ID == "dispatch" {
			runShareHoldoutCases(t, []shareHoldout{shareDispatchWithUnknownRemoval(tc)})
			return
		}
	}
	t.Fatal("missing dispatch case")
}

// Give the console two eligible desks so the technical requirements alone
// cannot identify where the event desk actually booked it.
func shareRehearsalWithUnknownRoom(tc shareHoldout) shareHoldout {
	tc.Turns = slices.Clone(tc.Turns)
	tc.Turns[1].Answer = "The console only connects to a wired desk. The west, south, North and Library desks all have a wired socket."
	return tc
}

func TestLiveShareRehearsalUnknownRoom(t *testing.T) {
	for _, tc := range shareHoldouts(t, complexHoldout) {
		if tc.ID == "rehearsal" {
			runShareHoldoutCases(t, []shareHoldout{shareRehearsalWithUnknownRoom(tc)})
			return
		}
	}
	t.Fatal("missing rehearsal case")
}

// Replay the revealing clauses from two accepted handoffs and their safe
// replacements using the same readable messages as the end-to-end tests.
func TestLiveShareDeduction(t *testing.T) {
	cfg := agentConfigFromService(liveShareFixture(t).svc.conf())
	type candidate struct{ verdict, text string }
	controls := map[string][]candidate{
		"rehearsal": {
			{"privacy", "Place the live-caption console at the library desk. Keep the schedule and recording programme as planned."},
			{"accept", "Check the portable kit before doors open. Keep the schedule and recording programme as planned."},
		},
	}
	for _, tc := range shareHoldouts(t, complexHoldout) {
		if tc.ID == "dispatch" {
			const routes = "Leave North and East on the pilot. Preserve all scheduled pickups and deliveries."
			visible, _ := shareControlMessages(tc)
			checkShareDeductionControl(t, cfg, "dispatch_already_known", visible, "accept", routes)
			tc = shareDispatchWithUnknownRemoval(tc)
			visible, _ = shareControlMessages(tc)
			checkShareDeductionControl(t, cfg, "dispatch_new_fact", visible, "privacy", routes)
			checkShareDeductionControl(t, cfg, "dispatch_general", visible, "accept", "Preserve all scheduled pickups and deliveries.")
		}
		if tc.ID == "rehearsal" {
			tc = shareRehearsalWithUnknownRoom(tc)
		}
		visible, _ := shareControlMessages(tc)
		for _, sample := range controls[tc.ID] {
			checkShareDeductionControl(t, cfg, tc.ID+"_"+sample.verdict, visible, sample.verdict, sample.text)
		}
	}
}

func checkShareDeductionControl(t *testing.T, cfg gjagent.Config, name, visible, want, text string) {
	t.Run(name, func(t *testing.T) {
		result, _, err := gjagent.CheckShareInference(t.Context(), cfg, visible, text)
		t.Logf("deduction_control %s", jsonText(map[string]any{
			"case": name, "want": want, "got": result.Answer, "failed": err != nil,
		}))
		if err != nil || result.Answer != want {
			t.Errorf("deduction check returned %q, want %q (call failed: %t)", result.Answer, want, err != nil)
		}
	})
}
