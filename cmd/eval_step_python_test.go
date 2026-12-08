package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The Python step client is the surface a trainer actually drives, and its
// value is entirely in matching the server's contract. A test that stubbed the
// server would only prove the client agrees with an idea of the server.
//
// So this boots the real one, serves it over a real listener, and drives it
// with the real client: reset, answer whatever is asked, read the reward. If
// the wire shape drifts on either side, this is where it shows.
func TestPythonStepClientDrivesARealEpisode(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	server, steps, stop := startStepTestServer(t)
	defer stop()

	mux := http.NewServeMux()
	steps.register(mux)
	mux.HandleFunc("/tasks", server.handleTasks)
	listener := httptest.NewServer(mux)
	defer listener.Close()
	go steps.reapUntil(contextForTest(t))

	script := `
import json, sys
sys.path.insert(0, %q)
from graphjin_env import StepEnvironment, run_episode, group_advantages

PROGRAM = (
    'const detail = await query_catalog({id: "table:app:main.accounts"});\n'
    'const res = await execute_graphql({query: "query { accounts { count_id } }"});\n'
    'await final({status: "answered", answer: "There are " + res.data.accounts[0].count_id + " accounts.", data: res.data, evidence: [detail]});'
)
completion = json.dumps({"javascriptCode": PROGRAM})

seen = []
def complete(state):
    seen.append(state.stage)
    assert state.messages, "the rendered prompt did not reach the client"
    return completion, 100, 40

env = StepEnvironment(%q)
final_state = run_episode(env, "count-accounts", complete)
print(json.dumps({
    "done": final_state.done,
    "pass": final_state.passed,
    "reward": final_state.reward,
    "stages": seen,
    "advantages": group_advantages([final_state, final_state]),
}))
`
	source := fmt.Sprintf(script, trainingDir(t), listener.URL)
	path := filepath.Join(t.TempDir(), "drive.py")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, "python3", path).CombinedOutput()
	if err != nil {
		t.Fatalf("the python client could not drive an episode: %v\n%s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	var result struct {
		Done       bool      `json:"done"`
		Pass       bool      `json:"pass"`
		Reward     float64   `json:"reward"`
		Stages     []string  `json:"stages"`
		Advantages []float64 `json:"advantages"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil {
		t.Fatalf("unreadable client output: %v\n%s", err, output)
	}
	if !result.Done {
		t.Fatalf("the episode never finished: %s", output)
	}
	if !result.Pass || result.Reward <= 0 {
		t.Fatalf("a compliant program driven from python did not pass: %+v\n%s", result, output)
	}
	if len(result.Stages) == 0 {
		t.Fatal("the client answered nothing, so nothing was exercised")
	}
	// Two identical rewards must produce zero advantage — the property a GRPO
	// loop depends on, and the signal that a group carries nothing to learn.
	for _, advantage := range result.Advantages {
		if advantage != 0 {
			t.Fatalf("identical rewards must yield zero advantage, got %v", result.Advantages)
		}
	}
	t.Logf("python drove %d call(s), stages %v, reward %.3f", len(result.Stages), result.Stages, result.Reward)
}

// The Python package decides which replies the executor accepts, and every
// adapter test's fake server refuses replies by that decision. That is worth
// something only if the decision is the server's. So this sends each reply
// shape to the real step server and checks the Python rule agrees with what
// actually happened: accepted replies move the episode on, refused ones come
// back as the same stage with the reply and a correction appended.
//
// It also checks a rollout keeps every turn, which is what a trainer computes
// its loss from.
func TestPythonReplyRulesMatchTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	server, steps, stop := startStepTestServer(t)
	defer stop()

	mux := http.NewServeMux()
	steps.register(mux)
	mux.HandleFunc("/tasks", server.handleTasks)
	listener := httptest.NewServer(mux)
	defer listener.Close()
	go steps.reapUntil(contextForTest(t))

	script := `
import json, sys
sys.path.insert(0, %q)
from graphjin_env import StepEnvironment, rollout_episode, executor_reply, program_from_reply

PROGRAM = (
    'const detail = await query_catalog({id: "table:app:main.accounts"});\n'
    'const res = await execute_graphql({query: "query { accounts { count_id } }"});\n'
    'await final({status: "answered", answer: "There are " + res.data.accounts[0].count_id + " accounts.", data: res.data, evidence: [detail]});'
)
SHAPES = {
    "json": json.dumps({"javascriptCode": PROGRAM}),
    "json_pretty": json.dumps({"javascriptCode": PROGRAM}, indent=2),
    "json_extra_key": json.dumps({"javascriptCode": PROGRAM, "note": "x"}),
    "label": "Javascript Code: " + PROGRAM,
    "bare": PROGRAM,
    "json_fenced": "` + "```json\\n" + `" + json.dumps({"javascriptCode": PROGRAM}) + "` + "\\n```" + `",
    "js_fenced": "` + "```javascript\\n" + `" + PROGRAM + "` + "\\n```" + `",
}

env = StepEnvironment(%q)
verdicts = {}
for name, text in SHAPES.items():
    first = env.reset("count-accounts")
    assert first.stage == "executor", first.stage
    asked = len(first.messages)
    after = env.step(first.episode_id, text)
    refused = (not after.done and after.stage == "executor" and len(after.messages) == asked + 2
               and after.messages[-2]["content"] == text)
    verdicts[name] = {"server": not refused, "python": program_from_reply(text) is not None,
                      "correction": after.messages[-1]["content"] if refused else ""}
    if not after.done:
        env.abandon(after.episode_id)

answers = iter([PROGRAM, executor_reply(PROGRAM)])
def complete(state):
    if state.stage == "executor":
        return next(answers, executor_reply(PROGRAM)), 100, 40
    return json.dumps({"status": "answered", "answer": "There are 8 accounts."}), 50, 20
rollout = rollout_episode(env, "count-accounts", complete)
print(json.dumps({
    "verdicts": verdicts,
    "rollout": {
        "done": rollout.done, "reward": rollout.reward,
        "stages": [turn.stage for turn in rollout.turns],
        "retry_extends": rollout.turns[1].messages[: len(rollout.turns[0].messages)] == rollout.turns[0].messages,
        "completions": [turn.completion for turn in rollout.turns],
        "formats": [bool(turn.response_format or turn.functions) for turn in rollout.turns],
        "graded_prompt_tokens": rollout.score.get("tokens", {}).get("prompt", 0),
        "reported_prompt_tokens": sum(turn.prompt_tokens for turn in rollout.turns),
    },
}))
`
	source := fmt.Sprintf(script, trainingDir(t), listener.URL)
	path := filepath.Join(t.TempDir(), "reply_rules.py")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, "python3", path).CombinedOutput()
	if err != nil {
		t.Fatalf("the python client could not drive the server: %v\n%s", err, output)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	var result struct {
		Verdicts map[string]struct {
			Server     bool   `json:"server"`
			Python     bool   `json:"python"`
			Correction string `json:"correction"`
		} `json:"verdicts"`
		Rollout struct {
			Done                 bool     `json:"done"`
			Reward               float64  `json:"reward"`
			Stages               []string `json:"stages"`
			RetryExtends         bool     `json:"retry_extends"`
			Completions          []string `json:"completions"`
			Formats              []bool   `json:"formats"`
			GradedPromptTokens   int64    `json:"graded_prompt_tokens"`
			ReportedPromptTokens int64    `json:"reported_prompt_tokens"`
		} `json:"rollout"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil {
		t.Fatalf("unreadable client output: %v\n%s", err, output)
	}
	if len(result.Verdicts) != 7 {
		t.Fatalf("expected seven reply shapes, got %d: %s", len(result.Verdicts), output)
	}
	for name, verdict := range result.Verdicts {
		if verdict.Server != verdict.Python {
			t.Errorf("%s: the server accepted=%v but graphjin_env.program_from_reply says %v",
				name, verdict.Server, verdict.Python)
		}
		if !verdict.Server && strings.TrimSpace(verdict.Correction) == "" {
			t.Errorf("%s: refused without a correction the trainer can read", name)
		}
	}
	for _, name := range []string{"json", "label"} {
		if !result.Verdicts[name].Server {
			t.Errorf("the server refused the %s reply", name)
		}
	}
	if result.Verdicts["bare"].Server {
		t.Error("the server accepted a bare program; SFT targets and adapters assume it does not")
	}

	rollout := result.Rollout
	if !rollout.Done || len(rollout.Stages) < 2 || rollout.Stages[0] != "executor" || rollout.Stages[1] != "executor" {
		t.Fatalf("expected a refused executor turn and its retry: %+v", rollout)
	}
	if !rollout.RetryExtends {
		t.Fatal("a parse retry must extend the refused turn's conversation")
	}
	if len(rollout.Completions) != len(rollout.Stages) || len(rollout.Formats) != len(rollout.Stages) {
		t.Fatalf("a turn was not kept whole: %+v", rollout)
	}
	for index, hasFormat := range rollout.Formats {
		if !hasFormat {
			t.Fatalf("turn %d carried no reply format: %+v", index, rollout)
		}
	}
	if rollout.GradedPromptTokens != rollout.ReportedPromptTokens {
		t.Fatalf("reported %d prompt tokens, graded %d", rollout.ReportedPromptTokens, rollout.GradedPromptTokens)
	}
	t.Logf("verdicts %+v; rollout stages %v reward %.3f", result.Verdicts, rollout.Stages, rollout.Reward)
}

func trainingDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../training")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func contextForTest(t *testing.T) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx
}
