---
title: "Train A Model On Your Own Data"
nav_title: "Training"
description: "Train a model step by step against DeepORG's practice questions: learn from a strong model, keep your own best tries, then practice with scores. With Hugging Face TRL, verl or Tinker."
nav_group: "environment"
doc_kind: "guide"
weight: 60
---

This guide trains an AI model to answer questions about a company's data. The
model practices on DeepORG's questions, and the database scores every answer it
gives. If you want the idea first, with pictures, read
[Train a model](/train/). This page has the commands.

DeepORG provides the practice questions, a separate copy of the data for every
try, and the score. The training itself runs in a tool you choose. The
repository has a ready-made connection for three of them.

## Before you start

### What you need

- **Somewhere to train.** A machine with an NVIDIA GPU for Hugging Face TRL,
  several GPU machines for verl, or a Tinker account from Thinking Machines Lab
  if you have no GPUs of your own.
- **Python 3.11 or newer**, and either Docker or the `deeporg` command. The
  training tools need a recent Python, even though the client itself does not.
- **A key for a large model**, from OpenAI, Anthropic, Google or another
  provider. Step 1 learns from its answers.
- **A copy of the repository**, for the training connections in `training/`:

```bash
git clone https://github.com/dosco/deeporg && cd deeporg
pip install -e 'training[trl]'     # or training[verl], or training[tinker]
```

### Words used on this page

- **Policy**: the model you are training.
- **Episode**: one practice round: one question, everything the model did to
  answer it, and the score.
- **Reward**: the score for one episode, from 0 to 1.
- **Teacher**: the large model the policy learns from in step 1.
- **SFT** (supervised fine-tuning): learning by copying good examples.
- **Rejection sampling**: letting the model try many times and keeping only the
  tries that scored well.
- **GRPO**: a way of learning from scores. The model tries one question several
  times, and the tries that beat the group's average are encouraged.
- **LoRA**: training a small add-on to the model in place of all its weights,
  which is cheaper and faster.
- **Train side and eval side**: the practice questions are split in two. You
  train on one side and measure on the other, which the model has never seen.

### Pick a training tool

| Tool | Good for | How far it has been tested |
|---|---|---|
| Hugging Face TRL | One machine with a GPU. The easiest place to start. | Steps 1 and 3 both ran on a laptop with a tiny test model, against a live environment |
| verl | Many GPUs, bigger models and longer runs | Tested with verl's own classes and a stand-in rollout server. A full run needs Linux GPUs with vLLM or SGLang, and none has been done yet |
| Tinker | No GPUs of your own: Thinking Machines runs them | Steps 1 and 3 both ran on Tinker itself with the free tier's Inkling-2-Mini and LoRA, which also answered the parts of each episode that were not being trained. In a run that kept every ranking question out of training, it passed 7 of 36 eval-side questions untrained, and 5 of the 16 ranking ones. Step 1, learning from gpt-6-luna's passing answers, took it to 30–31 of 36. Step 3 started straight from the untrained model reached 32–33 of 36. Each of those passed all 16 ranking questions. Step 3 after step 1, practicing only the questions about watches, reached 33–34 of 36 |

Tinker is a hosted service, so the practice questions and the model's answers
are sent to Thinking Machines. With TRL or verl, training runs on your own
machines. Step 1 always sends the practice questions to the large model you
learn from.

Other libraries that train on chat records, such as OpenRLHF, Unsloth and
Axolotl, can read the file from step 1 as it is. Train only the last message of
each record. The prompt contains example replies written as assistant
messages, and training on those teaches the examples instead of the reply.

## Why the steps have an order

A small model that has never seen these questions often scores close to zero.
It skips looking up the tables, writes a query against names it guessed, and
gets nothing back. In step 3, every try in a group fails, every try scores the
same, and there is nothing to learn from. In the vocabulary of the method, every
advantage is zero, and GRPO has no gradient to follow.

How much that matters depends on the model. Inkling-2-Mini, untrained, passed 7
of 36 eval-side questions. Step 3 started straight from it learned nothing in
its first three steps, because every try in every group failed. From the fourth
step on, some tries passed, and the model ended level with a run that learned
from a teacher first. Look at the first few steps of step 3: if no group has
tries that score differently, start with step 1.

So this order is the safe one:

1. **Learn from a teacher**, so the policy can finish an episode at all.
2. **Keep its own best tries**, for harder examples in the policy's own words.
3. **Practice with scores (GRPO)**, once tries differ from each other, because
   that difference is the entire signal.

Starting at step 3 with a model that passes nothing is the most common way to
conclude, wrongly, that the environment does not work.

## Step 1: learn from a teacher

A large model answers the practice questions. DeepORG keeps the replies that
passed every required check and ran successfully. A correct answer can score
0.75 because it used more resources and still teach the model something useful.
The export must include the actual prompt and identify who wrote each reply.

```bash
export GJ_AGENT_PROVIDER=... GJ_AGENT_MODEL=<a-capable-model> GJ_AGENT_API_KEY_ENV=...

deeporg eval sample --demo --repeats 2 \
  --split eval/suite.split.json --side train --yes

deeporg eval export <run-id> --split eval/suite.split.json --side train \
  --stage executor --out teacher.jsonl

python3 training/sft_from_export.py teacher.jsonl --out sft.jsonl
```

Then train on `sft.jsonl` with your tool:

```bash
# Hugging Face TRL, on your own GPU
python3 -m graphjin_env_integrations.trl.sft sft.jsonl \
  --model Qwen/Qwen2.5-0.5B-Instruct --out ./sft-out --lora

# Tinker, on Thinking Machines' GPUs (spends Tinker credits)
export TINKER_API_KEY=...
python3 -m graphjin_env_integrations.tinker.train_sft file_path=sft.jsonl \
  model_name=Qwen/Qwen3-8B log_path=./runs/deeporg-sft batch_size=8
```

`--stage executor` keeps only one kind of call. An agent run is three model
calls with different jobs: a distiller that condenses context, an executor that
writes the program, and a responder that phrases the answer. Mixing all three
into one set of examples teaches none of them well.

The exporter refuses to write an episode whose prompts were not recorded or
whose author it cannot tell, rather than training the model on text it never
produced.

## Step 2: keep your own best tries

Point the environment at your step 1 model, served behind any server that
speaks the OpenAI API, such as vLLM. Let it try each question several times,
then keep the tries that passed and train on them, exactly as in step 1.

```bash
export GJ_AGENT_BASE_URL=http://your-inference-server:8000 GJ_AGENT_MODEL=<checkpoint>

deeporg eval sample --demo --repeats 8 --temperature 0.8 \
  --split eval/suite.split.json --side train --yes
```

**Without a temperature you get n identical answers.** The temperature is what
makes tries differ. The stack pins it to zero by default, so a run that forgets
`--temperature` produces eight copies of one try, with nothing to choose
between. What actually reaches the provider varies: some models manage sampling
on their side, some raise low values, and some drop it when a reasoning effort
is set. The run records what was configured, and a group of identical rewards is
the first thing to check.

## Step 3: practice with scores (GRPO)

Here the environment runs one question at a time and hands each model call to
your training loop, which answers it with the policy and gets the score at the
end. Serve the train side with `--step`:

```bash
deeporg env serve --suite public --split auto:0.8 --side train --pool 8 \
  --step --support-model <a-small-fast-model>
```

Then run your tool against it:

```bash
# Hugging Face TRL
python3 -m graphjin_env_integrations.trl.train_grpo \
  --env http://127.0.0.1:8090 --model <your step 2 model> --out ./grpo-out --lora

# Tinker (spends Tinker credits)
python3 -m graphjin_env_integrations.tinker.train_rl \
  env_url=http://127.0.0.1:8090 model_name=Qwen/Qwen3-8B log_path=./runs/deeporg-rl
```

With Tinker, the support model can be a Tinker model too: run
`python3 -m graphjin_env_integrations.tinker.support_server --model <model>`
and point `--support-provider openai-compatible --support-base-url
http://127.0.0.1:8299/v1` at it. `tinker.evaluate` scores a Tinker model on
the eval side, before and after training.

For verl, and for every setting of each tool, see `training/README.md` in the
repository. If you write your own loop, the Python client does the same work:

```python
from graphjin_env import group_advantages, rollout_groups, step_agent, train_stages

agent = step_agent(env_url)
group = rollout_groups(agent, [{"slug": task}], policy=policy, n=8, stages=train_stages(agent))[0]
advantages = group_advantages(group.runs)
```

`rollout_groups` and `group_advantages` come from Ax's trainer, `axllm.train`,
which the client installs. `train_stages(agent)` asks the server which calls it
trains, the executor and finalize. Ax refuses a set of stages that does not
match them.

A group is several tries at one question. There is no separate model to compare
against, so the other tries in the group are the baseline. That is why a group
whose rewards are all equal teaches nothing, and why step 1 exists.

Each try gets its own copy of the data, and the server has `--pool` copies. Ax
uses the pool size to limit how many tries it opens together. The server
can queue one more group of that size. Further requests get HTTP 503.

### Train one stage, not three

`--support-model` sends the distiller and responder calls to a fixed cheap
model, so your policy answers only the executor calls. Do this by default. The
executor's prompt is the largest of the three, it is the one that writes the
program, and training the other two teaches your policy to imitate a summarizer.

The support model deliberately does **not** take its settings from
`GJ_AGENT_*`. Falling back to them would answer the support stages with the very
model you are training, which is the thing the flag exists to prevent.

### How many calls get trained

An episode is usually several calls to the model. The environment rebuilds the
executor's prompt for every call, with the results so far written into it, so a
later call's prompt does not start with the earlier one's. TRL and verl train
one token sequence per attempt. They train the first call, and any retry after a
refused reply, because a retry's prompt does extend the first. Later calls still
count towards the reward. TRL reports the share it trained as
`axllm/turn_coverage`, and verl as `deeporg_coverage`. Tinker splits an attempt
into a new sequence wherever a prompt stops extending the last one,
so it trains every call.

## How the model can practice harder questions

Run `deeporg env scenarios --manifest training/scenarios.json` from the
repository root. Each question starts with a fresh copy of the same data.
When every try succeeds with the same score, Ax moves to the next question
in the row. If every try fails with the same score, it goes back one level.
Questions where some attempts score better than others come first in the
next round. Those differences give the trainer something to learn from.

The example is for practice only. For a final comparison, set aside a
different organization with its own data and questions. Start one local
test server with `--mode test --artifact candidate.json`. It can run
the original instructions and the optimized instructions on the same data.
The [training guide on GitHub](https://github.com/dosco/deeporg/blob/master/training/README.md)
shows how to compare both on the same questions and count actual training updates.

## Measure between rounds

Serve the eval side separately and measure your policy on questions it never
trained on:

```bash
deeporg env serve --suite public --split auto:0.8 --side eval --pool 4 --step \
  --support-model <model> --listen :8091
python3 -m graphjin_env_integrations.tinker.evaluate \
  env_url=http://127.0.0.1:8091 model_name=<base model> model_path=<checkpoint> out=after.json
```

The evaluator plays every eval-side question once and prints a pass rate with a
95% confidence interval. **The same model run twice against the same questions
gets a meaningful number of them differently.** Score each model twice and
treat a difference inside the intervals as noise. The tool says so every time,
so that you do not forget. On TRL or verl, score the eval side with your
engine's own generation and `rollout` from `graphjin_env`, and compare the same
way.

## Questions held out stay held out

`eval export` refuses to build training examples from the eval side, and says
how many such episodes it found. `--allow-eval-side` overrides it if you really
mean to. The refusal exists because the alternative is a number that looks like
the model learned something general when it only saw the test.

The eval side holds different questions of the same kinds as the train side,
such as recording a different payment or counting a different table. A score
there shows the model handles new questions of kinds it practiced on, not new
kinds of question. To test a kind it never practiced, write a split file that
puts every question of that kind on the eval side. The Tinker run above did this
with ranking questions. Ranking questions are close to the counting and summing
questions the model did practice, so that is a short step to a new kind, not a
long one.

To practice on questions of your own beside the public ones, list both suites:
`--suite public,my-tasks.json`. Put your tasks' ids on the train side of the
split file, because a task the split file does not list is served on the eval
side.

## Use the trained model

Serve the trained weights with any server that speaks the OpenAI API, such as
vLLM, and point DeepORG at it with `GJ_AGENT_PROVIDER=openai-compatible`,
`GJ_AGENT_BASE_URL` and `GJ_AGENT_MODEL`. The agent uses it like any other
model. Before you switch your people over, run your own questions against it
with [your own work](/environment/your-own-work/) and compare it with the model
you use today.

## What the model actually writes

Each reply is a program, not a single tool call. The policy writes JavaScript
that calls DeepORG's functions, so one step can look things up, run queries,
branch and add things up, rather than making one round trip per thought. Steps
that the runtime wrote for the model are marked and left out of exports by
default, because training on them would teach the model to imitate DeepORG.

The program travels inside a JSON object, in its `javascriptCode` field. The
environment also accepts the bare program, inside a markdown code block or not,
but it refuses a JSON object without `javascriptCode`, or any other JSON value,
and asks again. `sft_from_export.py` writes the exact reply the model sent as
the training target, so a model tuned on it answers in the form the
environment accepts.

How the prompt describes that format depends on how the server is set up: as a
function the model fills in, or as a JSON schema. The reply is the same either
way, but the prompt text differs. Each SFT record says which one it used in
`reply_contract`, and `--contract` keeps only one kind, so collect teacher data
with the same setup you will train against.

## Next

- [Reward and comparability](/environment/reward/): what to record with a
  number.
- [File formats](/environment/file-formats/): what `eval export` writes.
