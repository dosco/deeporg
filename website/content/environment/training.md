---
title: "Training A Policy Against It"
nav_title: "Training"
description: "Teacher distillation, then rejection sampling, then GRPO — and why that order is forced rather than chosen."
nav_group: "environment"
doc_kind: "guide"
weight: 60
---

DeepORG ships the environment, not the trainer. The loop, the optimizer and the
GPUs stay on your side. What follows is what the environment gives you and the
order in which it is usable.

## Why the workflows have an order

A small base model dropped into this environment scores approximately zero, and
it scores zero for a structural reason: it skips discovery, writes a query
against guessed identifiers, and gets nothing back. Every attempt in a group
fails, every advantage is zero, and GRPO has no gradient to follow.

So the order is not a preference:

1. **Distil from a teacher** so the policy can complete an episode at all.
2. **Rejection-sample** from the tuned policy to get harder, on-policy data.
3. **GRPO** once attempts differ from each other, because that difference is the
   entire signal.

Starting at step 3 is the most common way to conclude, incorrectly, that the
environment does not work.

## 1. Distil from a teacher

Run a capable model over the training side and keep what passed.

```bash
export GJ_AGENT_PROVIDER=... GJ_AGENT_MODEL=<a-capable-model> GJ_AGENT_API_KEY_ENV=...

deeporg eval sample --demo --repeats 2 \
  --split eval/suite.split.json --side train --yes

deeporg eval export <run-id> --split eval/suite.split.json --side train \
  --stage executor --out teacher.jsonl

python3 training/sft_from_export.py teacher.jsonl --out sft.jsonl --min-reward 1.0
```

`--stage executor` is not optional in spirit. An agent run is three model calls
with different jobs — a distiller that condenses context, an executor that
writes the program, a responder that phrases the answer. Mixing all three into
one corpus teaches none of them.

The exporter refuses to emit a trajectory whose prompts were not recorded or
whose authorship cannot be resolved, rather than emitting a record that trains
the model on text it never produced.

## 2. Rejection-sample from the tuned policy

Point the environment at your checkpoint and collect several attempts per task
at a temperature above zero.

```bash
export GJ_AGENT_BASE_URL=http://your-inference-server:8000 GJ_AGENT_MODEL=<checkpoint>

deeporg eval sample --demo --repeats 8 --temperature 0.8 \
  --split eval/suite.split.json --side train --yes
```

**Without a temperature you get n identical answers.** The stack pins sampling to
zero by default, so a sampling run that forgets `--temperature` produces a group
with nothing to select from. What actually reaches the provider varies — some
models manage sampling server-side, some clamp low values upward, some drop it
when a reasoning effort is set — so the run records what was configured, and a
group of identical rewards is the symptom to check first.

## 3. GRPO

Serve the training side with `--step` and let your loop supply completions.

```bash
deeporg env serve --suite public --split auto:0.8 --side train --pool 8 \
  --step --support-model <a-small-fast-model>
```

```python
from graphjin_env import group_rollouts, group_advantages

attempts = group_rollouts(env_url, task, 8, policy)
advantages = group_advantages(attempts)
```

A group is n attempts at one task. With no baseline model, the other attempts
are the baseline — which is why a group whose rewards are all equal contributes
nothing, and why step 1 exists.

A world serves one episode at a time, so the client never opens more episodes
than `--pool` at once; the server would only make the rest wait.

### Train one stage, not three

`--support-model` routes the distiller and responder to a fixed cheap model
while the policy serves only the executor. This is the default posture rather
than an optimization: the executor prompt is the largest of the three, it is the
one that writes the program, and training the other two teaches your policy to
imitate a summarizer.

The support model deliberately does **not** inherit `GJ_AGENT_*`. Falling back
would serve the support stages with the very model under evaluation, which is
the thing the flag exists to prevent.

## Using a training library

The `training/` folder of the repository has adapters for three training
libraries. Each one plays every attempt as a whole episode, gives the trainer
the reward the environment graded, and keeps open episodes within `--pool`.

```bash
pip install -e 'training[trl]'     # or training[verl], training[tinker]
```

| Library | What the adapter does | How far it has been tested |
|---|---|---|
| Hugging Face TRL | SFT on the records from step 1, and GRPO through `GRPOTrainer`'s `rollout_func`, sampling from the model being trained | Both ran on a laptop with a tiny test model against a live environment |
| verl | An agent loop named `deeporg` that generates through verl's rollout server | Tested with verl's own classes and a stand-in rollout server. A full run needs Linux GPUs with vLLM or SGLang, and none has been done yet |
| Tinker | An RL environment for the Tinker cookbook, and SFT on the records from step 1 | Both ran on Tinker itself against a live environment, using the free tier's Inkling-2-Mini with LoRA. The runs were short, two SFT steps and two RL steps, to check that the parts connect, not to improve the model |

Other libraries that train on chat records, such as OpenRLHF, Unsloth and
Axolotl, can read the file from step 1 as it is. Train only the last message of
each record. The prompt contains example replies written as assistant
messages, and training on those teaches the examples instead of the reply.

`training/README.md` has the commands for each library.

### How many calls get trained

An episode is usually several calls to the model. The environment rebuilds the
executor's prompt for every call, with the results so far written into it, so a
later call's prompt does not start with the earlier one's. TRL and verl train
one token sequence per attempt. They train the first call, and any retry after a
refused reply, because a retry's prompt does extend the first. Later calls still
count towards the reward, and each adapter reports the share it trained as
`deeporg_coverage`. Tinker splits an attempt into a new sequence wherever a
prompt stops extending the last one, so it trains every call.

## Measuring between epochs

Serve the held-out side separately and measure:

```bash
deeporg env serve --suite public --split auto:0.8 --side eval --pool 4 --listen :8091
python3 training/measure.py --env http://127.0.0.1:8091 --repeats 2
```

`measure.py` prints a pass rate with a confidence interval and, always, the
resolution floor. **The same binary run twice against the same suite flips a
meaningful number of tasks.** Treat small differences as noise; the tool says so
every time rather than letting you forget.

## Held-out work stays held out

`eval export` refuses to build a training corpus from eval-side episodes, and
says how many it found. `--allow-eval-side` overrides it if you genuinely mean
to. The refusal exists because the alternative is a number that looks like
generalization and is not.

## What the model actually emits

The action space is a program, not a tool call. A completion carries JavaScript
that calls DeepORG functions, so one step can query, branch, and
aggregate rather than making a round trip per thought. Steps the runtime
authored on the model's behalf are marked and dropped from exports by default —
training on them would teach the model to imitate the harness.

The program travels inside a JSON object, in its `javascriptCode` field. The
environment refuses a bare program, or a reply inside a markdown code block,
and asks again. `sft_from_export.py` writes the exact reply the model sent as
the training target, so a model tuned on it answers in the form the
environment accepts.

How the prompt describes that format depends on how the server is set up: as a
function the model fills in, or as a JSON schema. The reply is the same either
way, but the prompt text differs. Each SFT record says which one it used in
`reply_contract`, and `--contract` keeps only one kind, so collect teacher data
with the same setup you will train against.

## Next

- [Reward and comparability](/environment/reward/) — what to record with a number.
- [File formats](/environment/file-formats/) — what `eval export` actually writes.
