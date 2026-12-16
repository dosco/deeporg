"""GRPO with Hugging Face TRL against ``deeporg env serve --step``, on ``axllm.train.trl``.

Ax does the work. :func:`axllm.train.trl.grpo_rollout_func` plays each prompt
TRL hands it as one graded episode, in lock-step waves sized to the server's
capacity, plays a wave that lost an episode again, and lays each run out as
one training sequence (the first trained turn plus its parse retries; later
turns are played but not trained, and the trained share is logged as
``axllm/turn_coverage``). :class:`~axllm.train.trl.HFPolicy` samples the
trainer's own model and keeps the sampled ids and log-probabilities.

What this module adds is DeepORG's prompt: a task's slug (or the example
:func:`task_dataset` writes). The server renders the real prompt itself, so
the dataset never carries a copy that could drift.

Usage::

    from trl import GRPOConfig, GRPOTrainer
    from graphjin_env_integrations.trl import deeporg_reward, make_rollout_func, task_dataset

    trainer = GRPOTrainer(
        model=model_id,
        reward_funcs=deeporg_reward,
        args=GRPOConfig(num_generations=8, max_completion_length=1024, temperature=0.8, ...),
        train_dataset=task_dataset("http://127.0.0.1:8090"),
        rollout_func=make_rollout_func("http://127.0.0.1:8090"),
    )
"""

from __future__ import annotations

import json
from typing import Any, Callable

from axllm.train import Completion, Observation
from axllm.train.trl import HFPolicy, example_dataset, grpo_rollout_func, metric_reward
from datasets import Dataset

from graphjin_env import task_examples
from graphjin_env.deeporg import training_agent

__all__ = ["HFPolicy", "deeporg_reward", "make_rollout_func", "task_dataset"]

# The graded reward the server gave each episode, passed to TRL unchanged.
deeporg_reward = metric_reward


def task_dataset(env_url: str, *, limit: int | None = None, reward_profile: str | None = None) -> Dataset:
    """The served tasks as a dataset TRL samples prompts from (Ax's ``example_dataset``)."""
    return example_dataset(task_examples(env_url, limit=limit, reward_profile=reward_profile))


def make_rollout_func(
    env_url: str,
    *,
    reward_profile: str | None = None,
    candidate: str | None = None,
    retries: int = 1,
    policy: Callable[[Any], Callable[[list[Observation]], list[Completion]]] | None = None,
) -> Callable[[list[Any], Any], dict[str, list]]:
    """A TRL ``rollout_func`` that plays each prompt as a graded DeepORG episode.

    ``policy(trainer)`` returns the batch policy for the current weights; by
    default the trainer's own model samples (:class:`HFPolicy`). The server
    answers the stages nobody trains, so start it with ``--support-model``.
    """
    play = grpo_rollout_func(training_agent(env_url, candidate=candidate), policy=policy, lockstep=True, retries=retries)

    def rollout_func(prompts: list[Any], trainer: Any) -> dict[str, list]:
        return play([_example_prompt(prompt, reward_profile) for prompt in prompts], trainer)

    return rollout_func


def _example_prompt(prompt: Any, reward_profile: str | None) -> str:
    """The prompt as the JSON example Ax reads: a bare slug becomes ``{"slug": …}``."""
    if isinstance(prompt, list) and prompt and isinstance(prompt[-1], dict):
        prompt = prompt[-1].get("content", "")
    if not isinstance(prompt, str) or not prompt.strip():
        raise ValueError(f"cannot read a task from prompt {prompt!r}")
    try:
        example = json.loads(prompt)
    except ValueError:
        example = None
    if not isinstance(example, dict):
        example = {"slug": prompt.strip()}
    if example.get("split", "train") != "train" or ("split" in example and reward_profile):
        raise ValueError("use unmodified training scenarios")
    if reward_profile:
        example.setdefault("reward_profile", reward_profile)
    return json.dumps(example, sort_keys=True)
