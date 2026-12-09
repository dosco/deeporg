# Proposal: train a model for your Ax agent with the examples and metric you already have

**Filed as https://github.com/ax-llm/ax/issues/973 on 2026-12-08.**

**Status:** built as draft PRs https://github.com/ax-llm/ax/pull/974 (core), https://github.com/ax-llm/ax/pull/975 (AxGen and AxFlow) and https://github.com/ax-llm/ax/pull/976 (Tinker SDK). DeepORG moves onto `axllm.train` once Ax releases them.

## Summary

Many Ax users already have what weight training needs. To optimize a program's prompts with GEPA or BootstrapFewShot, they write examples and a metric function that scores a prediction. Today that work can improve prompts but not a model.

We'd like the same examples and metric to train a model. The first step would be fine-tuning on passing runs. Then reinforcement learning (GRPO), using the engines people already train with: Hugging Face TRL, verl, or Tinker. A team with a narrow use case could then train a small, cheap model to run its own agent, without leaving Ax and without writing a training harness.

We're proposing this as Ax infrastructure. We built a training layer for one application, and we want to move it out of that application into Ax so every Ax user gets it. Our application would then use it like anyone else. Ax still doesn't become a trainer: the training engine, GPUs and hyperparameters stay with the user. What Ax gains is the layer between an agent and a training engine:

1. **Which stage is calling**, on every model request.
2. **A record of each model call** in the order it happened, with the reply format the runtime accepts.
3. **An option to build the executor prompt by adding to the end**, so each call can be trained as one continuing token sequence.
4. **A rollout helper.** It runs an agent on an example several times, with the model being trained answering the stages you're training and a fixed model answering the rest. It scores each run with your existing metric and returns the runs as training data.
5. **Adapters** that plug those runs into TRL, verl and Tinker, shipped by Ax as an optional install.
6. **A way to train an agent running in another process or language.** A TypeScript or Go application can hand each model call out to a Python trainer through a protocol Ax documents.

Items 1–3 are small changes to the core. Items 4–6 build on them and ship as an Ax training package.

## Why this belongs in Ax

The training loop itself is generic: run the agent, collect what the model saw and wrote, score the result, update the model. What isn't generic is the part only Ax knows:
- which stage a call belongs to
- how the prompt was rendered
- what reply the runtime accepts
- which tokens the model actually produced

Anyone building this outside Ax has to copy those internals, and the copies break whenever Ax changes.

We know because we built it outside Ax, for one application.

## What we learned building it outside Ax

We build DeepORG, which uses an `AxAgent` to answer questions over company databases. We turned it into an RL environment: graded tasks, a reset world per episode, a reward, and adapters for TRL, verl and Tinker. A small model has trained through TRL end to end. The application side was straightforward. The Ax side meant copying four things:

| What a trainer needs | How we had to get it | What went wrong |
|---|---|---|
| Which stage a model call is for | Matching the opening sentence of each stage's system prompt (``"You (`executor`)"`` and so on) | It breaks silently when Ax rewords a prompt, and a call we can't place goes to the wrong model |
| Sending only the trained stages to the trainer | A custom `AxAIService` that answers the distiller and responder with a fixed model, and pauses executor calls for the trainer | Works, but depends on the guess above |
| What a valid executor reply looks like | Rewritten in Python: `{"javascriptCode": ...}` or `Javascript Code: <program>` is accepted; a bare program or a fenced block is refused | It hardcodes `javascriptCode`, but the field is `pythonCode` under Ax's Python runtime |
| A record of each call | Rebuilt from trace events and the merged `chat_log` | The `chat_log` layout changed once, and our exporter quietly produced empty training sets for every provider. It's also grouped by stage rather than by time, so prompts have to be matched to programs stage by stage. |

We also hit one limit that no application can fix, because it comes from how Ax lays out the executor prompt. Section 3 covers it.

Each of these is a small change inside Ax, covered by conformance tests across the TypeScript, Python and Go targets. Outside Ax, every user who wants to train has to rediscover all of them.

## What moves out of DeepORG and into Ax

Everything in our training layer that is about Ax rather than about databases moves into Ax. DeepORG then deletes its copy and uses Ax's.

| Today in DeepORG | Becomes in Ax |
|---|---|
| Guessing the stage from prompt text (`agent/stage.go`) | Item 1, the stage identity. Our copy is deleted. |
| Rebuilding call records from trace events and `chat_log` (`agent/eval/trajectory.go`) | Item 2, turn records |
| The Python reply rules (`training/graphjin_env/reply.py`) | Item 2, the reply contract exposed as data |
| Turning an episode's calls into training sequences (`sequence.py`) | Item 4, the rollout helper |
| The TRL, verl and Tinker adapters (`training/integrations/`) | Item 5 |
| The model client that pauses calls for an outside trainer (`cmd/eval_step.go`) and the Python step client (`step.py`) | Item 6, the cross-process client and protocol |

What stays in DeepORG is what is about our domain, the parts that make our rewards meaningful:
- the worlds and their reset between episodes
- the tasks, and the database queries that compute each right answer
- the checks on how an answer was reached and whether anything unsafe happened

That's the same split any Ax user has. Ax runs the agent and hands runs to the trainer; the user's metric decides what a run is worth.

## What a user would write

The snippet below is illustrative: the names are proposals, not existing API. Say a team triages support tickets, has 2,000 labelled tickets, and wants a small model to run its triage agent:

```python
from axllm import agent, ai
from axllm.train import rollout_groups, sft_records
from axllm.train.trl import grpo_rollout_func

triage = agent(
    "ticket:string -> team:class 'billing, bugs, account', reply:string",
    functions=[lookup_customer, recent_orders],
)

def metric(prediction, example):            # the same metric GEPA uses
    return 1.0 if prediction["team"] == example["team"] else 0.0

# 1. Fine-tune on a strong model's passing runs.
runs = rollout_groups(triage, train_examples, policy=ai("openai", model="<strong model>"),
                      metric=metric, n=2)
write_jsonl(sft_records(runs, min_score=1.0, stages={"executor"}))

# 2. GRPO with TRL: the model being trained answers the executor, and a fixed cheap model
#    answers the distiller and responder.
rollout_func = grpo_rollout_func(triage, metric=metric, support=ai("openai", model="<cheap model>"))
```

What the user keeps doing themselves:
- **The examples and the metric.** The metric is the reward, so it has to be hard to game. One of our hard-won lessons: score how an answer was reached, not only the answer, and make an unsafe action score zero rather than lose a few points.
- **Resetting side effects.** If the agent's functions change real state, the user decides how each run gets a clean copy. A read-only agent needs nothing.
- **The training engine, GPUs and hyperparameters.**

## 1. Say which stage is calling

**Today.** As far as we can tell, an `AxAIService` receives the rendered prompt, the functions, the response format and the options. Nothing in that says which agent, which stage or which turn the call belongs to. Ax knows: its trace events carry a component id for each stage. It just isn't attached to the request.

**Proposal.** Add a read-only stage identity to every model request an agent makes:

```ts
type AxStageIdentity = {
  agentId: string;
  stage: 'distiller' | 'executor' | 'responder' | string; // applications may add their own
  componentId: string;  // the same id the trace events use
  turn: number;         // executor turn within this run, from 0
  runId?: string;
};
```

The maintainers should decide where it goes: a new request field, or `usageContext.attributes`, which already reaches usage events. Training needs it to reach the `AxAIService` and to be the same in every language.

**Useful well beyond training:**
- a different model per stage, to save cost
- usage and latency per stage
- clearer debugging

## 2. Record each model call

**Proposal.** An agent run returns, or emits as events, one record per model call, in the order the calls happened:

```ts
type AxTurnRecord = {
  identity: AxStageIdentity;
  messages: AxChatRequest['chatPrompt'];   // exactly what the model was given
  functions?: AxFunction[];
  responseFormat?: unknown;
  outputContract: 'json_schema' | 'function' | 'text';
  reply: string;                           // the model's raw text
  accepted: boolean;                       // whether Ax could parse it
  correction?: string;                     // what Ax asked for after refusing it
  usage?: AxTokenUsage;
  execution?: { code: string; result: unknown }; // executor turns only
};
```

Expose the runtime's reply contract as data too: the code field name and title, and the accepted reply shapes. Ax already holds this in its runtime contract (`code_field_name`, `code_field_title`). Trainers that read it keep working when the runtime language changes.

The records need the exact text. A trainer learns from precisely what the model was shown and what it wrote, so a summary or a re-rendering won't do.

## 3. An option to build the executor prompt by adding to the end

This one changes how an agent behaves, so it should be an option, not a default.

**Today.** The executor prompt puts a fixed part first and a changing part after it, so the fixed part can be cached (`cache_order: "stable_before_dynamic"`). The changing fields are `actionLog`, `liveRuntimeState`, `guidanceLog`, `relevanceHints` and `contextPressure`, and they're rewritten every turn. The model's previous reply comes back only inside the rewritten action log, in a different form from how it was written.

**Why this blocks training.** TRL's GRPO trainer and verl's agent loop train one token sequence per attempt. Each turn's prompt has to continue the sequence so far: the earlier prompt, the model's reply, then new text. The engine can then mark the model's own tokens as trainable and hide the rest. With today's layout, only the first executor call of an attempt can be trained, plus retries after a refused reply, which do continue the sequence. Every later call is played, scored and wasted. Tinker can split an attempt into several sequences, so it trains every call, but without the shared context. Agents that take many steps lose the most.

**Proposal.** An executor option, perhaps `promptLayout: 'append'`. The prompt is the fixed part, then the first request. Each turn then adds the model's reply as an assistant message and a user message with what's new: the execution result, any guidance, and what changed in the runtime state.

**Costs and open questions:**
- **Length.** The prompt grows every turn. A summary checkpoint can't add to the end, so it would start a new sequence. Trainers can handle that.
- **Runtime state** would have to be sent as what changed rather than a full snapshot.
- **Caching gets better.** The whole earlier prompt can be reused from the cache, not only the fixed part.
- **Answer quality may shift** under this layout. We'll measure it on our benchmark against today's layout, and suggest that anyone enabling it compares too.

## 4. A rollout helper

Built on items 1–3, run in the same process:

```python
groups = rollout_groups(program, examples, policy=..., support=..., metric=..., n=8, temperature=0.8)
# one group per example; each run holds its AxTurnRecords, its metric score, and the token ids
# and log-probabilities of every trained call when the policy reports them
```

- **`policy`** is any `AxAIService`. For training, it wraps the model being trained, so the engine's own sampler produces the tokens and nothing has to be tokenized again.
- **`support`** answers the stages that aren't being trained.
- **`metric`** has the same signature GEPA already uses.
- **A group is n runs of one example.** GRPO compares runs within a group. A group where every run scores the same teaches nothing. The commonest cause is sampling at temperature 0, so the helper should warn about it.

## 5. Adapters for TRL, verl and Tinker

These ship as an Ax package, something like `axllm-train` with extras `[trl]`, `[verl]` and `[tinker]`, so the core package gains no dependencies:

- **SFT records** in the chat format most fine-tuning tools read, with the reply exactly as the runtime accepts it. Our first exporter trained on the bare program, which the runtime then refuses. That's an easy mistake when the reply format isn't exposed.
- **TRL:** a GRPO rollout function and an SFT recipe.
- **verl:** an agent loop.
- **Tinker:** an environment and group builder for tinker-cookbook, plus an SFT recipe.

We have working versions of all of these, about 2,500 lines, and would adapt them to the API above.

## 6. Training an agent that runs in another process or language

Many Ax agents run in TypeScript or Go applications, while training engines are Python. For those, Ax could ship a small client in each language that hands every trained-stage model call to an outside process. Alongside it, a short documented HTTP protocol:
- start a run
- receive an observation: stage, messages, functions, reply format
- send a reply
- receive the final score

This is how DeepORG drives its Go agent from a Python trainer today. Section 4's helper would accept such a remote agent as well as an in-process one.

## What we'd contribute

- **Items 1 and 2** first: the TypeScript reference, the IR changes, and conformance fixtures so the Python and Go targets match.
- **Item 3** after we agree on the design, with our measurement of both layouts.
- **Items 4–6** by moving the working code we already have into Ax, reshaped to whatever API the maintainers prefer.
- **Keeping it working.** We maintain the adapters as the training engines change, and DeepORG's own training runs exercise them continuously.

## Questions for the maintainers

1. Should the stage identity be a new request field, or go in `usageContext.attributes`?
2. Should turn records be a return value, or an event stream like the existing trace events?
3. Is an optional prompt layout that only adds to the end acceptable, given the trade-off with summaries?
4. How should the training package be laid out: a separate `axllm-train` package in this repo, or a module of `axllm` with optional extras?
5. Should the cross-process protocol and its clients be generated from the IR like the rest of Ax, or written by hand per language?
