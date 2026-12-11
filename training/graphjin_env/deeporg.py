"""The DeepORG side of training with ``axllm.train``.

Everything else — driving a step server, GRPO groups, the one-sequence layout,
retries, capacity, the TRL, verl and Tinker adapters — is ``axllm.train``
(25.5.0 and later) speaking ax-step/1 to ``deeporg env serve --step``. What is left here is DeepORG-specific:

* :func:`step_agent` — the server as an ``axllm.train.remote.RemoteAgent``.
* :func:`task_examples` — the served tasks as Ax examples, with an optional
  reward profile.
* :func:`train_stages` — the stages the server trains (executor and finalize).
* :func:`grade` — the pass flag, reward and grade a run earned, which the
  server returns beside the score and Ax keeps as ``Run.info``.
"""

from __future__ import annotations

from typing import Any

from axllm.train import Run
from axllm.train.remote import RemoteAgent

__all__ = ["grade", "step_agent", "task_examples", "train_stages"]


def step_agent(url: str, *, timeout: float = 600.0) -> RemoteAgent:
    """``deeporg env serve --step`` at ``url``, as an Ax remote agent."""
    return RemoteAgent(url, timeout=timeout)


def train_stages(agent: RemoteAgent) -> tuple[str, ...]:
    """The stages the server trains (executor and finalize)."""
    return tuple(agent.stages)


def task_examples(url: str, *, limit: int | None = None, reward_profile: str | None = None) -> list[dict[str, Any]]:
    """The tasks the server serves, as Ax examples (``GET /step/examples``).

    An example names its task; the server renders the prompt itself, so no
    example carries a copy of a prompt that could drift from what is asked.
    """
    examples = RemoteAgent(url).examples()
    if limit:
        examples = examples[:limit]
    if reward_profile:
        examples = [{**example, "reward_profile": reward_profile} for example in examples]
    return examples


def grade(run: Run) -> dict[str, Any]:
    """``{"pass", "reward", "grade", "task_id", "slug", "answer"}`` for a run on a DeepORG server."""
    info = getattr(run, "info", None) or {}
    verdict = {key: info.get(key) for key in ("pass", "reward", "grade", "task_id", "slug", "answer")}
    if "grade" in info or "pass" in info:
        # The server omits a false pass and a zero reward from a graded run.
        verdict["pass"] = bool(info.get("pass", False))
        verdict["reward"] = float(info.get("reward", 0.0))
    return verdict
