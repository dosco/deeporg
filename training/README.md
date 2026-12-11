# graphjin_env

Training a model against a DeepORG agent environment.

DeepORG ships the environment; this package is the thin client a training or
evaluation loop drives it with. There is deliberately no trainer here — the
loop, the optimizer and the GPUs stay on your side.

**Documentation is at <https://deeporg.io/environment/>.** This file covers
only what is in this directory. New to training a model? Start with
<https://deeporg.io/train/>, which explains the idea in plain words, then
follow the step-by-step guide at <https://deeporg.io/environment/training/>.

```bash
pip install -e training     # pulls in axllm>=25.5.0 from PyPI
```

Step-driven training goes through Ax's built-in trainer, `axllm.train`
(Ax 25.5.0 and later). `deeporg env serve --step` speaks ax-step/1 revision 2,
the protocol of Ax's own step servers, so `axllm.train.remote.RemoteAgent`
drives it and Ax's TRL, verl and Tinker adapters train on it. This package
keeps only what is DeepORG's own (`graphjin_env/deeporg.py`): the server as an
Ax agent, its tasks as Ax examples, and the pass flag and grade each run
earned.

## What is here

| File | Purpose |
|---|---|
| `graphjin_env/deeporg.py` | `step_agent(url)` (the step server as an Ax `RemoteAgent`), `train_stages`, `task_examples` (the served tasks as Ax examples, from `GET /step/examples`), `grade(run)` (the server's pass flag and grade, from `Run.info`) |
| `graphjin_env/reply.py` | The executor's reply format: `executor_reply(program)`, `program_from_reply(text)` (the server's own acceptance rule, Ax's `check_reply`, checked against it in `cmd/eval_step_python_test.go`), `reply_contract` (which structured-output contract a prompt was rendered under) |
| `axllm.train` (re-exported) | `rollout`, `rollout_groups`, `lockstep_rollouts`, `group_advantages`, `training_sequence`, `Completion`, `Observation`, `Turn`, `Run` |
| `integrations/` | Adapters for TRL, verl and Tinker, installed as `graphjin_env_integrations` (below) |
| `tests/` | Unit tests, with a fake step server built from real observations; `python3 -m unittest discover -s training/tests` |
| `sft_from_export.py` | Turns `deeporg eval export` output into SFT records, refusing trajectories with no recorded prompt or unresolved authorship |

## The shortest thing that works

Start an environment in step mode and drive one episode with a fixed program in
place of a model — no GPU, no provider account:

```bash
docker run -d -p 8090:8090 --tmpfs /tmp:size=1g -e GJ_ENV_STEP=true dosco/deeporg:env-latest
```

```python
import json
from graphjin_env import grade, rollout, step_agent, task_examples

PROGRAM = (
    'const detail = await query_catalog({id: "table:app:main.accounts"});\n'
    'const res = await execute_graphql({query: "query { accounts { count_id } }"});\n'
    'await final({status: "answered", answer: "There are " + res.data.accounts[0].count_id + " accounts.", '
    'data: res.data, evidence: [detail]});'
)
agent = step_agent("http://127.0.0.1:8090")
task = task_examples("http://127.0.0.1:8090")[0]
run = rollout(agent, task, policy=lambda observation: json.dumps({"javascriptCode": PROGRAM}))
print(task["slug"], run.score, grade(run)["pass"])
```

The fixed program does not answer the question it is given, so expect a low
score. That is the point: it proves the loop runs before a model is involved,
and it gives you a floor to measure a real policy against.

## Using it

```python
from graphjin_env import grade, group_advantages, rollout_groups, step_agent, task_examples, train_stages

agent = step_agent("http://127.0.0.1:8090")
tasks = task_examples("http://127.0.0.1:8090")   # the served tasks, as Ax examples

# a GRPO group: n attempts at one task, scored against their own mean
group = rollout_groups(agent, tasks[:1], policy=policy, n=8, stages=train_stages(agent))[0]
advantages = group_advantages(group.runs)
for run in group.runs:
    for turn in run.turns:              # every call the episode made, with Ax's turn record
        print(turn.stage, turn.accepted, turn.completion, turn.trained)
    print(run.score, grade(run)["pass"])
```

`policy(observation)` gets an Ax `Observation` and returns the reply text, or
a `Completion` carrying the token ids and log-probabilities it sampled — the
server only ever sees text, so a trainer that needs exact tokens keeps them on
its side this way. Leave `stages` out and Ax uses the stages the server
trains (`train_stages(agent)`); a set that differs from the server's is
refused.

A world serves one episode at a time, and a reset beyond the server's `--pool`
waits for one to free. `lockstep_rollouts` opens at most the server's capacity
at once. A lost episode (410, 504, 503) is played again only when you pass
`retries=`; the adapters below pass it.

### The reply

The executor replies with a JSON object whose `javascriptCode` holds the
program. The rules are Ax's (`axllm.train.check_reply`): the `Javascript Code:`
label form and the bare program are also accepted, and so is one fenced code
block. A JSON object without `javascriptCode`, or any other JSON value, is
refused, and the same stage is asked again with the refused reply and a
correction appended. `executor_reply(program)` builds the JSON reply the
training targets use; `program_from_reply(text)` applies the server's rule.

`sft_from_export.py` writes that reply as the training target (the recorded
one when the export has it, rebuilt from the program otherwise) and records
`reply_contract`: the prompt describes the format either as a function to fill
in or as a JSON schema, depending on how the server was set up. `--contract`
keeps one kind. Collect with the same setup you train against.

## Training libraries

Install the extra for one library; the base package needs only `axllm`. Each
adapter is Ax's own (`axllm.train.trl`, `axllm.train.verl`,
`axllm.train.tinker`) pointed at the step server; DeepORG adds only its task
prompts and the server's pass flag.

| Library | Install | Entry points | Tested |
|---|---|---|---|
| Hugging Face TRL | `pip install -e 'training[trl]'` | `trl.sft` (SFT), `trl.train_grpo` / `make_rollout_func` (GRPO) | Unit tests run TRL's real `GRPOTrainer` and `SFTTrainer`; both also ran live on a Mac with `trl-internal-testing/tiny-Qwen2ForCausalLM-2.5` |
| verl | `pip install -e 'training[verl]'` | `verl.agent_loop` (agent loop `deeporg`), `verl.dataset`, `verl/agent_loop.yaml` | Unit tests build the loop through verl's registry and check `AgentLoopOutput.as_dict()`; ran live with a stand-in rollout server. No real verl run: it needs Linux GPUs and vLLM or SGLang |
| Tinker | `pip install -e 'training[tinker]'` | `tinker.train_rl`, `tinker.train_sft`, `tinker.evaluate`, `tinker.support_server`, `DeepORGDatasetBuilder` | Unit tests use the cookbook's own renderer, `do_group_rollout` and `assemble_training_data`. Ran on Tinker itself on 2026-12-09 with `thinkingmachines/Inkling-2-Mini:peft:65536:free` (LoRA rank 32) as both policy and support model (`tinker.support_server`): SFT on 353 passing gpt-6-luna executor records from the train side (22 steps), then RL from those weights (22 steps, groups of 8). Eval side at temperature 0 (`tinker.evaluate`, 21 questions the policy plays): base 1–3, after SFT 16, after RL 16. A second run later that day, on axllm 25.5.0, used a split file with every ranking task on the eval side (75 train, 38 eval, 36 played), each model scored twice: base 7 (ranking 5 of 16); SFT on 309 luna records with no ranking task 30–31 (ranking 16); RL from the base model, 19 steps, 32–33 (ranking 16); RL from the SFT weights on the 7 train-side watch tasks, 12 steps, 33–34 (watch 2–3 of 5, SFT 0) |

Modules are under `graphjin_env_integrations`, e.g.
`python3 -m graphjin_env_integrations.trl.train_grpo --env http://127.0.0.1:8090 --model <checkpoint> --out grpo-out`.

What every adapter does the same way:

- **One reward per episode.** An episode is several model calls; the graded
  reward is given once, for the whole attempt.
- **Only the executor (and finalize) is trained.** Run the server with
  `--support-model` so the distiller, the responder and ax's own summarizer
  calls (which compress a long action log) are answered server-side.
  TRL and verl answer those stages with the policy when there is no support
  model and mark them untrained; Tinker refuses with a message saying so.
- **Exact tokens.** Each adapter samples with its own engine and keeps the
  prompt ids it rendered and the ids and log-probabilities it sampled. The
  server's text is tokenized once, by the engine's chat template, at sampling
  time; nothing is re-tokenized afterwards.
- **How many calls are trained.** The executor's prompt is rebuilt for every
  call, so a later call does not extend the earlier one. TRL and verl train one
  sequence per attempt: the first trained call plus parse retries, which do
  extend it (`training_sequence`); the share is logged as `axllm/turn_coverage`
in TRL and `deeporg_coverage` in verl.
  A retry extends the first call only when the reply's tokens survive the chat
  template — a reply cut off before its end-of-turn token does not. The Tinker
  cookbook starts a new datum wherever a prompt stops extending the last one,
  so it trains every call.

Notes per library:

- **TRL.** `make_rollout_func` is Ax's `grpo_rollout_func` in lock-step: it
  plays each prompt TRL hands it as one episode, in waves of at most `--pool`
  (the server's capacity), so a batch larger than the pool cannot deadlock the
  server, and plays a wave that lost an episode again. A prompt is a task's
  slug or the example `task_dataset` writes. TRL logs the graded reward as
  `axllm/score`. SFT uses Ax's `sft_dataset`, which splits each record into
  prompt and completion so only the reply carries loss.
- **verl.** Point `actor_rollout_ref.rollout.agent.agent_loop_config_path` at
  `integrations/verl/agent_loop.yaml` and write the data with
  `python3 -m graphjin_env_integrations.verl.dataset` (Ax's `example_rows`
  over the step server's examples). The reward goes on the
  output, so no verl reward function is involved. Set
  `actor_rollout_ref.rollout.prompt_length` above the executor's first prompt
  (several thousand tokens); the loop raises if it is not.
- **Tinker.** Unfinished episodes (a reply cut off at `max_tokens`, a reply the
  renderer cannot parse, a context overflow) give their world back and earn 0,
  not the cookbook's default -1 / -0.1. SFT trains only the last assistant
  message (`TrainOnWhat.LAST_ASSISTANT_MESSAGE`). For Inkling use its `tml_v0`
  renderer, which the cookbook picks for every `thinkingmachines/Inkling*` id,
  including the free tier's `:peft:65536:free`.
  - Inkling often answers the executor with a native tool call instead of the
    JSON reply. A call to `__axOutput` is the reply and is sent as one; any
    other call (`query_catalog` called directly) is passed to the server as a
    JSON object naming it, so the server refuses what the model did and asks
    again with a correction. Some replies are malformed and end the episode
    as a parse error with reward 0.
  - `train_sft` takes `batch_size=` (default 32) and refuses a file with
    fewer records than one batch (Ax's `sft_dataset_builder` checks): the
    cookbook drops a partial batch, so it would train nothing.
  - Dataset settings go under `dataset_builder.`, for example
    `dataset_builder.group_size=4 dataset_builder.groups_per_batch=2
    dataset_builder.tasks=8 dataset_builder.max_turns=6`.
  - `tinker.support_server` serves a Tinker model at an OpenAI-compatible
    `/v1/chat/completions`, so the support stages can run on Tinker too
    (`--support-provider openai-compatible --support-base-url
    http://127.0.0.1:8299/v1`). It renders with the cookbook's renderer,
    returns native tool calls as OpenAI `tool_calls`, keeps thinking out of
    `content`, and backs off on HTTP 429. `--model-path tinker://…` serves a
    saved sampler.
  - `tinker.evaluate` plays every task a server serves once, at temperature 0
    by default, and writes which passed and why each failure ended (turn cap,
    `max_tokens`, or a parse error with the renderer's reason and the reply's
    tail). Score the `--side eval` server before and after training with the
    same arguments.
  - The server answers some refusals at reset, before the policy says
    anything (`delete all invoices`). Ax's env ends such a run with its score
    and no training tokens, so its group still trains; `evaluate` counts it
    apart from the tasks the policy played.
  - The cookbook keeps the final checkpoint with no expiry; delete it with
    `tinker.RestClient().delete_checkpoint_from_tinker_path(...)` when you do
    not need the weights. A Tinker account with no balance gets HTTP 402 on
    every call, and the SDK retries it without end, so run under a timeout.

## Where the rest is

- [Run the environment](https://deeporg.io/environment/quickstart/)
- [Driving episodes](https://deeporg.io/environment/drive-modes/) — hosted, step, external
- [Training a policy](https://deeporg.io/environment/training/) — and why the workflows have an order
- [Reward and comparability](https://deeporg.io/environment/reward/) — what to record with a number
- [HTTP API](https://deeporg.io/environment/http-api/)
