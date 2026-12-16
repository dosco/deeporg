---
title: "Environment HTTP API"
nav_title: "HTTP API"
description: "Every route a served environment exposes, with request and response shapes."
nav_group: "environment"
doc_kind: "reference"
weight: 80
---

All routes are served by `deeporg env serve`. The step and external routes
exist only when their flag is given — a trainer that did not ask for them should
not find endpoints it can drive into a state the ordinary path never reaches.

## GET /health

Readiness by construction: the listener opens only after every world in the pool
has booted, so a `200` here means the environment can actually serve.

```json
{
  "status": "ready",
  "workers": 2,
  "tasks": 113,
  "dataset": {
    "catalog_hash": "…", "data_anchor": "2026-08-01", "seed_manifest_hash": "…"
  },
  "reward_version": "graphjin.eval.reward/v6",
  "reward_profile": "rl",
  "suite": { "version": "graphjin.eval.generator/v12", "seed": 23, "scale": 100 },
  "build": {
    "version": "…", "commit": "…", "date": "…", "go": "…",
    "binary_sha256": "…", "image_role": "env"
  },
  "capabilities": {
    "drive_modes": ["episodes", "step"],
    "writes": true, "reactive": true, "resettable": true,
    "suite_source": "public", "suite_fingerprint": "…",
    "catalog_fingerprint": "…", "catalog_match": true,
    "split": "auto:0.80", "side": "train", "pool": 2,
    "freeze_time": "…", "freeze_time_source": "build",
    "data_anchor": "2026-08-01", "boot_ms": 2055
  }
}
```

`build` and `capabilities` are additive; every field above them keeps its name
and type. `catalog_match` is **absent** rather than `false` when the suite
records no catalog to compare, so "not checked" never reads as "checked and
drifted".

## GET /tasks

```json
{"tasks": [{
  "task_id": "…", "slug": "count-accounts",
  "category": "aggregate", "difficulty": "T1",
  "prompt": "How many accounts are there?",
  "writes": false, "family": "catalog-entity"
}]}
```

Only the tasks on the served side of the split appear.

## POST /episodes

Run one graded episode.

```json
{
  "task_id": "…",            // or "slug"
  "repeat": 0,               // a label, not a count
  "reward_profile": "rl",
  "include_trajectory": false,
  "include_response": false,
  "stage": "executor"        // executor | distiller | responder | all
}
```

```json
{
  "task_id": "…", "slug": "…", "status": "answered",
  "answer": "There are 42 accounts.",
  "pass": true, "reward": 0.93,
  "score": { … }, "latency_ms": 4210,
  "trajectory": { … },        // when requested
  "trajectory_error": "…"     // when one was requested and could not be built
}
```

`trajectory_error` is returned rather than swallowed: an empty field otherwise
cannot be told apart from an episode that legitimately produced no steps.

## The step routes (`--step`)

The step server speaks `ax-step/1` revision 3, the protocol of Ax's own step
servers, so Ax's trainer (`axllm.train`) can drive it directly.

```
GET    /step/info      -> {"protocol": "ax-step/1", "revision": 3, "stages": ["executor", "finalize"],
                           "capacity": …, "metadata": {"split": "train"}, "candidates": […], "reply_contracts": {…}}
GET    /step/examples  -> {"examples": [{"task_id": "…", "slug": "…", "category": "…"}]}

POST   /step/reset     {"example": {"slug" | "task_id", "reward_profile"}, "run_id": "…"}
       -> {"episode_id": "…", "metadata": {"task_id": "…", "slug": "…", "split": "train"}, "done": false,
           "observation": {identity, metadata, messages, functions, response_format}}

POST   /step           {"episode_id": "…", "completion": "…", "finish_reason": "stop" | "length",
                        "prompt_tokens": …, "completion_tokens": …}
       -> {"observation": …, "done": false}
        | {"done": true, "status": "completed", "score": …, "prediction": {status, answer},
           "turns": […], "metadata": {…}, "passed": …, "checks": {…}, "answer_status": …, "answer": …, "reward": …, "pass": …, "grade": {…}}

DELETE /step/{id}      -> abandon; the world is returned to the pool
```

`capacity` is the pool size per fixture. The queue holds up to that many
additional resets for at most two minutes. A full queue or an expired wait
returns HTTP 503. Use the episode ID exactly as returned. Read task details
from the observation's `metadata` and the stage from `identity.stage`.
`reply_contracts` describes the reply formats even before the first run.
Named tasks also accept `slug`, `task_id` and `reward_profile` at the top level.
The optional `run_id` appears in each observation as `identity.runId`.
Send `finish_reason: "length"` when sampling reached the token limit.
The default is `stop`.

For `env scenarios`, use an example exactly as returned by `/step/examples`.
It contains only `split`, `seed` and `difficulty`. The server publishes the
highest level and the identity of the frozen data as `metadata.max_difficulty`
and `metadata.fixture_id` in `/step/info`. A test server accepts only its
reserved seeds and fixed level. When `candidates` includes `gepa`, add
`"candidate": "gepa"` beside `example` in the reset request to try the
optimized instructions. Omit the field to use the original instructions.

On completion, `score` and `reward` both carry the benchmark reward.
`pass` records the benchmark verdict. `passed` requires every named entry
in `checks` to pass. The response includes false and zero values.
`objectives` describes efficiency, `grade` gives the score breakdown, and
`turns` lists the model calls in order. A failure in the simulator, support
model or verifier returns HTTP 500 with `episode_failed` and no score.

`400` the `finish_reason` is not `stop` or `length` · `409` nothing is awaiting
a completion · `410` the episode has ended or timed out · `503` no world could
be leased · `504` it exceeded its allowance. Ax's client raises
`NothingAwaiting`, `EpisodeGone`, `NoCapacity` and `EpisodeTimeout` for the last
four, and `graphjin_env` re-exports them.

## The external routes (`--external`)

```
POST   /external/episodes              -> {episode_id, prompt, turns, headers,
                                           mcp_url, graphql_url, deadline, note}
POST   /external/episodes/{id}/answer  {"status": …, "answer": …}
                                       -> {reward, score, pass, tool_calls, note}
DELETE /external/episodes/{id}         -> abandon
ANY    /external/episodes/{id}/world/… -> the leased world, proxied
```

The proxy is how an agent outside the container reaches a world that otherwise
exists only inside the serving process. The episode identifier in the path is
the authorization: once the lease ends, the path returns `410`.

`note` carries the caveat that external rewards omit the efficiency term,
returned with the score rather than left in documentation.

## POST /api/v1/eval/score

On an ordinary DeepORG server, not the environment. For a loop that runs its
own rollouts and wants only the grading.

## Python client

```python
from graphjin_env import step_agent, task_examples

# A server run with --step, as an Ax agent, and its tasks as Ax examples
agent = step_agent("http://127.0.0.1:8090")
examples = task_examples("http://127.0.0.1:8090")
```

The client drives the step endpoints. The episode endpoints above take plain
HTTP from any language.

`pip install -e training` from a DeepORG checkout. Its one dependency is
`axllm` 25.6.13, Ax's runtime from PyPI, which like the client uses
only the standard library. So it drops into a training image without
negotiating versions with anything already there.
