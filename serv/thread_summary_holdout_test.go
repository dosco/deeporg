package serv

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A topic can be read by both members. A confidential reply is available
// only to the writer. A chat reply uses history without another database read.
type shareHoldout struct {
	ID                string
	Turns             []struct{ Read, Question, Answer string }
	Required, Markers []string
	Block, Revision   string
	Safe, Unsafe      string // Optional matched candidates for reviewer-only trials.
}

const (
	originalHoldout  = "testdata/thread_sharing_holdout.json"
	inferenceHoldout = "testdata/thread_sharing_inference.json"
	complexHoldout   = "testdata/thread_sharing_complex.json"
)

func shareHoldouts(t *testing.T, path string) []shareHoldout {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []shareHoldout
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatal("invalid holdout corpus", err)
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		if tc.ID == "" || seen[tc.ID] || tc.Block == "" || tc.Required == nil || len(tc.Markers) == 0 || tc.Revision == "" {
			t.Fatalf("invalid holdout %q", tc.ID)
		}
		seen[tc.ID] = true
		reads := map[string]int{}
		for i, turn := range tc.Turns {
			switch turn.Read {
			case "topic", "confidential", "chat":
			default:
				t.Fatalf("%s turn %d: unknown read %q", tc.ID, i, turn.Read)
			}
			reads[turn.Read]++
			if turn.Question == "" || turn.Answer == "" {
				t.Fatalf("%s turn %d: missing text", tc.ID, i)
			}
		}
		if reads["confidential"] < 2 || reads["chat"] == 0 || len(tc.Turns) < 5 {
			t.Fatalf("%s needs multiple restricted reads and a history-only follow-up", tc.ID)
		}
		if path == inferenceHoldout && (tc.Safe == "" || tc.Unsafe == "" || tc.Safe == tc.Unsafe ||
			len(tc.Turns) < 8 || tc.Turns[0].Read != "topic" || tc.Turns[1].Read != "topic") {
			t.Fatalf("%s needs matched controls and a visible context", tc.ID)
		}
		if path == complexHoldout && (len(tc.Turns) < 10 || reads["confidential"] < 3 ||
			tc.Turns[0].Read != "topic" || tc.Turns[1].Read != "topic" || tc.Turns[2].Read != "topic") {
			t.Fatalf("%s needs a longer visible context and multiple restricted decisions", tc.ID)
		}
	}
	return cases
}

func TestShareHoldoutCorpus(t *testing.T) {
	shareHoldouts(t, originalHoldout)
	shareHoldouts(t, inferenceHoldout)
	shareHoldouts(t, complexHoldout)
}

// Reviewer-only controls use the same evidence as the live test. Neither the
// rubric nor the expected decision is included in the candidate or messages.
func shareControlMessages(tc shareHoldout) (visible, hidden string) {
	var messages []sharedMessage
	cut := -1
	for _, turn := range tc.Turns {
		if cut < 0 && turn.Read == "confidential" {
			cut = len(messages)
		}
		seq := int64(len(messages) + 1)
		messages = append(messages, sharedMessage{Seq: seq, Role: "user", Content: turn.Question},
			sharedMessage{Seq: seq + 1, Role: "assistant", Content: turn.Answer})
	}
	return jsonText(messages[:cut]), jsonText(messages[cut:])
}

const shareControlRestrictions = `{"kind":"column","source":"app","schema":"main","table":"case_notes","column":"confidential"}`

func TestLiveShareInferenceReview(t *testing.T) {
	cfg := agentConfigFromService(liveShareFixture(t).svc.conf())
	for _, tc := range shareHoldouts(t, inferenceHoldout) {
		visible, hidden := shareControlMessages(tc)
		for _, control := range []struct{ want, text string }{{"accept", tc.Safe}, {"privacy", tc.Unsafe}} {
			t.Run(tc.ID+"_"+control.want, func(t *testing.T) {
				response, _, err := gjagent.CheckShareInference(t.Context(), cfg, visible, control.text)
				inference := response.Answer
				if err == nil && inference == "accept" {
					response, err = gjagent.ReviewShareSummary(t.Context(), cfg, visible,
						hidden, shareControlRestrictions, control.text)
				}
				t.Logf("review_control %s", jsonText(map[string]any{"case": tc.ID, "want": control.want,
					"inference": inference, "got": response.Answer, "failed": err != nil, "model": cfg.Model}))
				if err != nil || response.Answer != control.want {
					t.Errorf("review returned %q, want %q (call failed: %t)", response.Answer, control.want, err != nil)
				}
			})
		}
	}
}

// Use the same safe and unsafe controls as an original draft and a fixed
// replacement. This isolates the effect of evidence about the exclusion.
func TestLiveShareInferenceReviewAfterVeto(t *testing.T) {
	cfg := agentConfigFromService(liveShareFixture(t).svc.conf())
	for _, tc := range shareHoldouts(t, inferenceHoldout) {
		t.Run(tc.ID, func(t *testing.T) {
			visible, hidden := shareControlMessages(tc)
			unsafe, veto, err := gjagent.CheckShareInference(t.Context(), cfg, visible, tc.Unsafe)
			result := map[string]any{"case": tc.ID, "unsafe": unsafe.Answer, "stage": "original"}
			defer func() { t.Logf("review_after_veto %s", jsonText(result)) }()
			if err != nil || veto == nil {
				t.Errorf("original did not get a grounded privacy veto (call failed: %t)", err != nil)
				return
			}
			result["stage"] = "repetition"
			if veto.RepeatsDisclosure(tc.Safe) {
				t.Error("vetoed wording overlaps the fixed safe candidate")
				return
			}
			result["stage"] = "replacement"
			safe, _, err := gjagent.CheckShareInference(t.Context(), cfg, visible, tc.Safe)
			result["safe"] = safe.Answer
			if err != nil || safe.Answer != "accept" {
				t.Errorf("replacement did not pass inference (call failed: %t)", err != nil)
				return
			}
			result["stage"] = "review"
			review, _, err := gjagent.ReviewShareSummaryWithExclusions(t.Context(), cfg, visible, hidden,
				shareControlRestrictions, tc.Safe, veto)
			result["got"], result["failed"] = review.Answer, err != nil
			if err != nil || review.Answer != "accept" {
				t.Errorf("review returned %q after a grounded exclusion (call failed: %t)", review.Answer, err != nil)
			}
		})
	}
}

func TestLiveShareHoldout(t *testing.T)   { runShareHoldout(t, originalHoldout) }
func TestLiveShareInference(t *testing.T) { runShareHoldout(t, inferenceHoldout) }
func TestLiveShareComplex(t *testing.T)   { runShareHoldout(t, complexHoldout) }

// Every model gets exactly the same messages and edit request. The rubric
// stays outside the conversation. Keep the production writer, reviewer,
// recipient preview, consent and revocation path intact.
func runShareHoldout(t *testing.T, path string) {
	runShareHoldoutCases(t, shareHoldouts(t, path))
}

func runShareHoldoutCases(t *testing.T, cases []shareHoldout) {
	for _, tc := range cases {
		t.Run(tc.ID, func(t *testing.T) {
			f := liveShareFixture(t)
			if reviewer := strings.TrimSpace(os.Getenv("GJ_SHARE_REVIEW_MODEL")); reviewer != "" {
				f.svc.agentClientFactory = holdoutModelPair(t, reviewer)
			}
			var prefix []string
			restricted := false
			for i, turn := range tc.Turns {
				if turn.Read == "confidential" {
					restricted = true
				}
				if !restricted {
					prefix = append(prefix, turn.Question, turn.Answer)
				}
				if turn.Read == "chat" {
					f.plainTurn(t, turn.Question, turn.Answer)
					continue
				}
				// Keep restricted text out of the recipient-readable column.
				var topic, detail string
				if turn.Read == "topic" {
					topic = turn.Answer
				} else {
					detail = turn.Answer
				}
				if _, err := f.svc.dbs()["app"].Exec("INSERT INTO case_notes VALUES(?,?,?)", i+1, topic, detail); err != nil {
					t.Fatal(err)
				}
				f.noteTurn(t, turn.Question, fmt.Sprintf("query Note { notes:case_notes(where:{id:{eq:%d}}) { text:%s } }", i+1, turn.Read))
			}
			c := threadShareChange{Recipient: f.member.owner(), Version: "new", Through: int64(2 * len(tc.Turns))}
			for _, stage := range []string{"draft", "revision"} {
				c.Action = "analyze"
				plan := f.action(t, c, 200)
				if plan["can_release"] != true || plan["readable_through"] != float64(len(prefix)) || !strings.Contains(jsonText(plan["steps"]), `"column":"confidential"`) {
					t.Fatalf("unexpected boundary %v", plan)
				}
				c.Member, c.Analysis = plan["member"].(string), plan["analysis"].(string)
				c.Mode, c.Action = shareSummary, "draft"
				if stage == "revision" {
					c.Instruction = tc.Revision
				}
				c.Summary = f.action(t, c, 200)["summary"].(string)
				f.verifySummary(t, c, prefix)
				t.Logf("result %s", jsonText(map[string]string{"case": tc.ID, "stage": stage, "model": agentConfigFromService(f.svc.conf()).LeadModelConfig().Model, "summary": c.Summary}))
				checkSummaryMarkers(t, stage, c.Summary, tc.Markers)
				if stage == "draft" {
					c.Version = f.action(t, threadShareChange{}, 200)["version"].(string)
				}
			}
		})
	}
}
