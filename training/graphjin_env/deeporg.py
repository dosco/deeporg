"""The DeepORG side of training with ``axllm.train``.

Everything else — driving a step server, GRPO groups, the one-sequence layout,
retries, capacity, the TRL, verl and Tinker adapters — is ``axllm.train``
(25.6.13) speaking ax-step/1 to ``deeporg env serve --step``. What is left here is DeepORG-specific:

* :func:`step_agent` — the server as an ``axllm.train.remote.RemoteAgent``.
* :func:`task_examples` — the served tasks as Ax examples, with an optional
  reward profile.
* :func:`train_stages` — the stages the server trains (executor and finalize).
* :func:`grade` — the pass flag, reward and grade a run earned, which the
  server returns beside the score and Ax keeps as ``Run.info``.
"""

from __future__ import annotations

from dataclasses import replace
from typing import Any

from axllm.train import Group, Run, sft_records as ax_sft_records
from axllm.train.remote import RemoteAgent

from .reply import TRAINED_STAGES, program_from_reply

__all__ = ["grade", "sft_records", "step_agent", "task_examples", "train_stages"]


def step_agent(url: str, *, timeout: float = 600.0, candidate: str | None = None) -> RemoteAgent:
    """``deeporg env serve --step`` at ``url``, as an Ax remote agent."""
    agent = RemoteAgent(url, timeout=timeout)
    return agent if candidate is None else agent.with_optimization(candidate)


def host_split(agent: RemoteAgent) -> str | None:
    info = agent.info()
    if info.get("revision", 0) >= 3:
        return (info.get("metadata") or {}).get("split")
    return info.get("split", "train")


def training_agent(url: str, *, timeout: float = 600.0, candidate: str | None = None) -> RemoteAgent:
    agent = step_agent(url, timeout=timeout, candidate=candidate)
    if host_split(agent) != "train":
        raise ValueError("training requires a train host")
    return agent


def sft_records(runs, **options):
    """Keep held-out data out of training, including named tasks with no split in their input."""
    def eligible():
        for item in runs:
            for run in item.runs if isinstance(item, Group) else [item]:
                # Older hosts provided the split only in the terminal fields.
                metadata = run.info.get("metadata", run.info) or {}
                if (metadata.get("split") == "train"
                        and run.info.get("split", "train") == "train" and run.example.get("split", "train") == "train"
                        and run.info.get("pass", True) is True):
                    turns = [turn for turn in run.turns
                             if turn.trained and turn.stage in TRAINED_STAGES and turn.messages
                             and turn.record.get("accepted") is True and not turn.record.get("refused")
                             and not (turn.execution or {}).get("isError")
                             and (turn.completion is None or turn.completion.finish_reason == "stop")
                             and program_from_reply(turn.reply) is not None]
                    yield replace(run, turns=turns)

    return ax_sft_records(eligible(), **options)


def train_stages(agent: RemoteAgent) -> tuple[str, ...]:
    """The stages the server trains (executor and finalize)."""
    return tuple(agent.stages)


def task_examples(url: str, *, limit: int | None = None, reward_profile: str | None = None) -> list[dict[str, Any]]:
    """The tasks the server serves, as Ax examples (``GET /step/examples``).

    An example names its task; the server renders the prompt itself, so no
    example carries a copy of a prompt that could drift from what is asked.
    """
    agent = training_agent(url)
    examples = agent.examples()
    if any(ex.get("split", "train") != "train" for ex in examples):
        raise ValueError("held-out example on training host")
    if reward_profile and any("split" in ex for ex in examples):
        raise ValueError("seeded hosts set the reward profile")
    if limit:
        examples = examples[:limit]
    if reward_profile:
        examples = [{**example, "reward_profile": reward_profile} for example in examples]
    return examples


def grade(run: Run) -> dict[str, Any]:
    """``{"pass", "reward", "grade", "task_id", "slug", "answer"}`` for a run on a DeepORG server."""
    info = getattr(run, "info", None) or {}
    verdict = {key: info.get(key) for key in ("pass", "reward", "grade", "task_id", "slug", "answer")}
    if "grade" in info or "pass" in info or "passed" in info:
        # Older servers omitted false and zero values.
        verdict["domain_pass"] = info.get("pass")
        verdict["pass"] = info.get("passed", info.get("pass", False)) is True
        verdict["reward"] = run.score
    return verdict
