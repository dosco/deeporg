"""DeepORG episodes as Tinker cookbook RL environments, on ``axllm.train.tinker``.

Ax's :class:`~axllm.train.tinker.AxMessageEnv` does the work: it drives the
step server through ``RemoteAgent``, sends the reply a renderer parsed (a call
to Ax's output function is the reply itself), reports each reply's token
counts, caps the open episodes at the server's capacity, plays a lost episode
again and stops an episode at ``max_turns``. This module adds only what is
DeepORG's own:

* The server's pass flag reaches the cookbook's metrics as ``deeporg/pass``.
* A server that asks the trainer for a stage DeepORG does not train is
  refused with the fix: run it with ``--support-model``.
"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

from axllm.train import Observation
from axllm.train.remote import StepError
from axllm.train.tinker import AxEnv, AxGroupBuilder, AxMessageEnv, reply_of
from tinker_cookbook import renderers
from tinker_cookbook.rl.message_env import MessageStepResult

from graphjin_env import TRAINED_STAGES, grade, step_agent

# Kept for callers of the old names: Ax's env and reply rule are DeepORG's now.
DeepORGEnv = AxEnv
reply_text = reply_of


class DeepORGMessageEnv(AxMessageEnv):
    """One DeepORG episode: Ax's message env, with the server's pass flag in its metrics."""

    def _messages(self, observation: Observation) -> list[renderers.Message]:  # type: ignore[override]
        if observation.stage not in TRAINED_STAGES:
            raise StepError(0, "untrained_stage",
                            f"the server asked this environment for a {observation.stage} reply; run it with "
                            "--support-model so the stages nobody trains are answered server-side")
        return AxMessageEnv._messages(observation)

    async def step(self, message: renderers.Message) -> MessageStepResult:
        result = await super().step(message)
        if result.episode_done:
            run = self.episode.run
            passed = bool(grade(run)["pass"]) if run is not None and not result.metrics.get("axllm/turn_cap") else False
            result.metrics["deeporg/pass"] = float(passed)
            result.logs.setdefault("task", str(self.example.get("slug", "")))
        return result


@dataclass(frozen=True)
class DeepORGGroupBuilder(AxGroupBuilder):
    """``group_size`` attempts at one task: one GRPO group, tagged by the task's category."""

    tag: str = "deeporg"
    tag_fields: tuple[str, ...] = ("category",)
    max_turns: int | None = 16
    retries: int = 1
    message_env_cls: type[AxMessageEnv] = DeepORGMessageEnv


def group_builder(env_url: str, task: str | Mapping[str, Any], group_size: int, renderer: renderers.Renderer,
                  *, candidate: str | None = None, **options: Any) -> DeepORGGroupBuilder:
    """A group of ``group_size`` attempts at one task: its slug, or an example from ``task_examples``."""
    example = {"slug": task} if isinstance(task, str) else dict(task)
    return DeepORGGroupBuilder(program=step_agent(env_url, candidate=candidate), example=example, metric=None, support=None,
                               group_size=group_size, renderer=renderer, **options)
