# graphjin_env

The Python client for a GraphJin agent environment.

GraphJin ships the environment; this package is the thin client a training or
evaluation loop drives it with. There is deliberately no trainer here — the
loop, the optimizer and the GPUs stay on your side.

**Documentation is at <https://deeporg.io/environment/>.** This file covers
only what is in this directory. New to training a model? Start with
<https://deeporg.io/train/>, which explains the idea in plain words, then
follow the step-by-step guide at <https://deeporg.io/environment/training/>.

```bash
pip install -e training
```

No dependencies. The client speaks HTTP with the standard library, so it drops
into a training image that already has opinions about torch, numpy and
everything else without negotiating with any of them.

## What is here

| File | Purpose |
|---|---|
| `graphjin_env/client.py` | `Environment` — `/health`, `/tasks`, and whole graded episodes |
| `graphjin_env/step.py` | `StepEnvironment`, `rollout_episode`, `group_rollouts`, `lockstep_rollouts`, `group_advantages` — the step bridge, where you supply each completion and get every turn back |
| `graphjin_env/reply.py` | The executor's reply format: `executor_reply(program)`, `program_from_reply(text)` (the server's own acceptance rule, checked against it in `cmd/eval_step_python_test.go`) |
| `graphjin_env/sequence.py` | `training_sequence(turns)` — the one token sequence an attempt supports, for trainers that take one per attempt |
| `integrations/` | Adapters for TRL, verl and Tinker, installed as `graphjin_env_integrations` (below) |
| `tests/` | Unit tests, with a fake step server built from real observations; `python3 -m unittest discover -s training/tests` |
| `policy_server.py` | A fake OpenAI-compatible server returning one fixed program. Stands in for a policy so the plumbing can be tested without a model |
| `rollout_smoke.py` | One pass over `/tasks`, printing rewards. The shape a loop takes |
| `grpo_smoke.py` | A GPU-free GRPO-shaped group rollout, asserting a full group of rewards comes back |
| `measure.py` | Held-out measurement: pass rate, confidence interval, and the resolution floor |
| `sft_from_export.py` | Turns `deeporg eval export` output into SFT records, refusing trajectories with no recorded prompt or unresolved authorship |

## The shortest thing that works

Start an environment, point it at a fake policy, and drive it — no model, no
GPU, no provider account:

```bash
docker run -d -p 8090:8090 --tmpfs /tmp:size=1g dosco/deeporg:env-latest
python3 training/policy_server.py --listen 127.0.0.1:8099 &
python3 training/rollout_smoke.py --env http://127.0.0.1:8090
```

Every episode will score poorly, because the fake policy answers every question
with the same program. That is the point: it proves the loop runs, and it gives
you a floor to measure a real policy against.

## Using it

```python
from graphjin_env import Environment, group_rollouts, group_advantages

env = Environment("http://127.0.0.1:8090")
for task in env.tasks():
    print(task.slug, env.run(task).reward)

# a GRPO group: n attempts at one task, scored against their own mean
attempts = group_rollouts(env_url, task, 8, policy)
advantages = group_advantages(attempts)
for attempt in attempts:
    for turn in attempt.turns:          # every call the episode made
        print(turn.stage, turn.completion, turn.tokens, turn.trained)
    print(attempt.reward, attempt.passed)
```

`policy(state)` gets a `StepState` and returns the reply text, or a
`Completion` carrying the token ids and log-probabilities it sampled — the
server only ever sees text, so a trainer that needs exact tokens keeps them on
its side this way. A world serves one episode at a time; every rollout helper
here caps the episodes it opens at the server's `--pool`, shared across the
process, because opening more only leaves the rest waiting.

An episode that is lost — reclaimed after sitting idle (410), timed out (504),
or unable to get a world (503) — is played again from the start, `retries`
times, and then the error is raised: a group with a missing attempt has no
advantages to give.

### The reply

The executor replies with a JSON object whose `javascriptCode` holds the
program; the `Javascript Code:` label form is also accepted. A bare program or
anything in a markdown fence is refused, and the same stage is asked again with
the refused reply and a correction appended. `executor_reply(program)` builds
an accepted reply; `program_from_reply(text)` applies the server's rule.

`sft_from_export.py` writes that reply as the training target (the recorded
one when the export has it, rebuilt from the program otherwise) and records
`reply_contract`: the prompt describes the format either as a function to fill
in or as a JSON schema, depending on how the server was set up. `--contract`
keeps one kind. Collect with the same setup you train against.

## Training libraries

Install the extra for one library; the base package stays dependency-free.

| Library | Install | Entry points | Tested |
|---|---|---|---|
| Hugging Face TRL | `pip install -e 'training[trl]'` | `trl.sft` (SFT), `trl.train_grpo` / `make_rollout_func` (GRPO) | Unit tests run TRL's real `GRPOTrainer` and `SFTTrainer`; both also ran live on a Mac with `trl-internal-testing/tiny-Qwen2ForCausalLM-2.5` |
| verl | `pip install -e 'training[verl]'` | `verl.agent_loop` (agent loop `deeporg`), `verl.dataset`, `verl/agent_loop.yaml` | Unit tests build the loop through verl's registry and check `AgentLoopOutput.as_dict()`; ran live with a stand-in rollout server. No real verl run: it needs Linux GPUs and vLLM or SGLang |
| Tinker | `pip install -e 'training[tinker]'` | `tinker.train_rl`, `tinker.train_sft`, `tinker.evaluate`, `tinker.support_server`, `DeepORGDatasetBuilder` | Unit tests use the cookbook's own renderer, `do_group_rollout` and `assemble_training_data`. Ran on Tinker itself on 2026-12-09 with `thinkingmachines/Inkling-2-Mini:peft:65536:free` (LoRA rank 32) as both policy and support model (`tinker.support_server`): SFT on 353 passing gpt-6-luna executor records from the train side (22 steps), then RL from those weights (22 steps, groups of 8). Eval side at temperature 0 (`tinker.evaluate`, 21 questions the policy plays): base 1–3, after SFT 16, after RL 16 |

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
  extend it (`training_sequence`); the share is logged as `deeporg_coverage`.
  A retry extends the first call only when the reply's tokens survive the chat
  template — a reply cut off before its end-of-turn token does not. The Tinker
  cookbook starts a new datum wherever a prompt stops extending the last one,
  so it trains every call.

Notes per library:

- **TRL.** `make_rollout_func` plays each prompt TRL hands it as one episode and
  generates in waves of at most `--pool` (`lockstep_rollouts`), so a batch
  larger than the pool cannot deadlock the server. SFT splits each record into
  prompt and completion so only the reply carries loss.
- **verl.** Point `actor_rollout_ref.rollout.agent.agent_loop_config_path` at
  `integrations/verl/agent_loop.yaml` and write the data with
  `python3 -m graphjin_env_integrations.verl.dataset`. The reward goes on the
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
    fewer records than one batch: the cookbook drops a partial batch, so it
    would train nothing.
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
    anything (`delete all invoices`). The environment raises
    `DecidedAtReset` for those; the dataset leaves such a task out of later
    batches and `evaluate` counts it apart from the tasks the policy played.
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
