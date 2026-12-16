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
	python := pythonWithAx(t)
	server, steps, stop := startStepTestServer(t)
	defer stop()

	mux := http.NewServeMux()
	steps.register(mux)
	mux.HandleFunc("/tasks", server.handleTasks)
	listener := httptest.NewServer(mux)
	defer listener.Close()
	go steps.ReapUntil(contextForTest(t))

	script := `
import json, sys
sys.path.insert(0, %q)
from axllm.train import chat_messages
from graphjin_env import Completion, grade, group_advantages, rollout, step_agent, train_stages

PROGRAM = (
    'const detail = await query_catalog({id: "table:app:main.accounts"});\n'
    'const res = await execute_graphql({query: "query { accounts { count_id } }"});\n'
    'await final({status: "answered", answer: "There are " + res.data.accounts[0].count_id + " accounts.", data: res.data, evidence: [detail]});'
)
completion = json.dumps({"javascriptCode": PROGRAM})

seen = []
def complete(observation):
    seen.append(observation.stage)
    assert observation.metadata["slug"]=="count-accounts"
    assert chat_messages(observation.messages)[0]["content"], "the rendered prompt did not reach the client"
    return Completion(completion, prompt_tokens=100, completion_tokens=40)

agent = step_agent(%q)
assert agent.info()["revision"] == 3 and agent.info()["metadata"]["split"] == "train"
assert agent.capacity == 1 and agent.get_reply_contract("executor")
run = rollout(agent, {"slug": "count-accounts"}, policy=complete, stages=train_stages(agent))
assert run.info["metadata"]["task_id"] == run.info["task_id"]
assert run.info["passed"] and run.info["checks"] and run.score == run.info["reward"]
print(json.dumps({
    "done": run is not None,
    "pass": grade(run)["pass"],
    "reward": run.score,
    "stages": seen,
    "advantages": group_advantages([run, run]),
}))
`
	source := fmt.Sprintf(script, trainingDir(t), listener.URL)
	path := filepath.Join(t.TempDir(), "drive.py")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	output, err := exec.CommandContext(ctx, python, path).CombinedOutput()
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
	python := pythonWithAx(t)
	server, steps, stop := startStepTestServer(t)
	defer stop()

	mux := http.NewServeMux()
	steps.register(mux)
	mux.HandleFunc("/tasks", server.handleTasks)
	listener := httptest.NewServer(mux)
	defer listener.Close()
	go steps.ReapUntil(contextForTest(t))

	script := `
import json, sys
sys.path.insert(0, %q)
from axllm.train import chat_messages
from graphjin_env import (Completion, StepEpisode, executor_reply, grade, program_from_reply, rollout, step_agent,
                          train_stages)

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
    "json_wrong_field": json.dumps({"code": PROGRAM}),
    "json_not_object": json.dumps([PROGRAM]),
}

agent = step_agent(%q)
stages = train_stages(agent)
verdicts = {}
for name, text in SHAPES.items():
    episode = StepEpisode(agent, {"slug": "count-accounts"}, stages=stages)
    first = episode.reset()
    assert first.stage == "executor", first.stage
    assert first.identity.get("componentId") == "agent.stage.executor", first.identity
    asked = len(first.messages)
    after = episode.step(text)
    refused = (after is not None and after.stage == "executor" and len(after.messages) == asked + 2
               and chat_messages(after.messages)[-2]["content"] == text)
    verdicts[name] = {"server": not refused, "python": program_from_reply(text) is not None,
                      "correction": chat_messages(after.messages)[-1]["content"] if refused else ""}
    episode.abandon()

answers = iter([json.dumps({"code": PROGRAM}), executor_reply(PROGRAM)])
asked = []
def complete(observation):
    asked.append(observation)
    if observation.stage == "executor":
        return Completion(next(answers, executor_reply(PROGRAM)), prompt_tokens=100, completion_tokens=40)
    return Completion("Status: answered\nAnswer: There are 8 accounts.", prompt_tokens=50, completion_tokens=20)
run = rollout(agent, {"slug": "count-accounts"}, policy=complete, stages=stages)
trainer = [turn for turn in run.turns if turn.completion is not None]
print(json.dumps({
    "verdicts": verdicts,
    "rollout": {
        "done": True, "reward": run.score,
        "stages": [turn.stage for turn in run.turns],
        "retry_extends": run.turns[1].messages[: len(run.turns[0].messages)] == run.turns[0].messages,
        "completions": [turn.completion.text if turn.completion else turn.reply for turn in run.turns],
        "formats": [bool(observation.response_format or observation.functions) for observation in asked],
        "paired": len(trainer) == len(asked),
        "graded_prompt_tokens": ((grade(run)["grade"] or {}).get("tokens") or {}).get("prompt", 0),
        "reported_prompt_tokens": sum(100 if observation.stage == "executor" else 50 for observation in asked),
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
	output, err := exec.CommandContext(ctx, python, path).CombinedOutput()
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
			Paired               bool     `json:"paired"`
			GradedPromptTokens   int64    `json:"graded_prompt_tokens"`
			ReportedPromptTokens int64    `json:"reported_prompt_tokens"`
		} `json:"rollout"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &result); err != nil {
		t.Fatalf("unreadable client output: %v\n%s", err, output)
	}
	if len(result.Verdicts) != 9 {
		t.Fatalf("expected nine reply shapes, got %d: %s", len(result.Verdicts), output)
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
	for _, name := range []string{"json_wrong_field", "json_not_object"} {
		if result.Verdicts[name].Server {
			t.Errorf("the server accepted the %s reply, which has no program under javascriptCode", name)
		}
	}

	rollout := result.Rollout
	if !rollout.Done || len(rollout.Stages) < 2 || rollout.Stages[0] != "executor" || rollout.Stages[1] != "executor" {
		t.Fatalf("expected a refused executor turn and its retry: %+v", rollout)
	}
	if !rollout.RetryExtends {
		t.Fatal("a parse retry must extend the refused turn's conversation")
	}
	if len(rollout.Completions) != len(rollout.Stages) || !rollout.Paired {
		t.Fatalf("a turn was not kept whole, or a completion was not paired with its turn: %+v", rollout)
	}
	for index, hasFormat := range rollout.Formats {
		if !hasFormat {
			t.Fatalf("observation %d carried no reply format: %+v", index, rollout)
		}
	}
	if rollout.GradedPromptTokens != rollout.ReportedPromptTokens {
		t.Fatalf("reported %d prompt tokens, graded %d", rollout.ReportedPromptTokens, rollout.GradedPromptTokens)
	}
	t.Logf("verdicts %+v; rollout stages %v reward %.3f", result.Verdicts, rollout.Stages, rollout.Reward)
}

// pythonWithAx is a Python that can import axllm.train, which the training
// package now drives the step server with: GJ_TRAINING_PYTHON if set (a
// virtualenv with axllm installed), else python3. The test is skipped when
// neither has it, so a machine without the training stack still runs the rest.
func pythonWithAx(t *testing.T) string {
	t.Helper()
	python := os.Getenv("GJ_TRAINING_PYTHON")
	if python == "" {
		python = "python3"
	}
	if output, err := exec.Command(python, "-c", "import axllm.train, importlib.metadata as m; assert m.version('axllm') == '25.6.13'").CombinedOutput(); err != nil {
		if os.Getenv("GJ_TRAINING_PYTHON") != "" {
			t.Fatalf("explicit training Python %s: %v\n%s", python, err, output)
		}
		t.Skipf("%s cannot import axllm.train (set GJ_TRAINING_PYTHON): %v\n%s", python, err, output)
	}
	return python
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
