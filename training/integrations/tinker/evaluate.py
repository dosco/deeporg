"""Score a Tinker model on the tasks a step server serves.

Plays every served task once (``tasks=N`` keeps the first N) and reports which
passed, so the same held-out side can be scored before and after training::

    deeporg env serve --suite public --split auto:0.8 --side test --step --support-model …
    python3 -m graphjin_env_integrations.tinker.evaluate \\
      env_url=http://127.0.0.1:8091 model_name=Qwen/Qwen3-8B out=./before.json
    python3 -m graphjin_env_integrations.tinker.evaluate \\
      env_url=http://127.0.0.1:8091 model_name=Qwen/Qwen3-8B \\
      model_path=tinker://…/sampler_weights/final out=./after.json

Sampling defaults to temperature 0, so a repeat scores the same model the same
way up to the server's own nondeterminism. Every episode that ends without a
graded reply records why: the turn cap, ``max_tokens``, or a reply the
renderer could not parse (with the renderer's reason and the reply's tail).
A task the server decides at reset, before the policy says anything, is
counted in ``tasks`` and ``passed`` but not in ``played``/``played_passed``.

The summary carries a 95% interval on the played pass rate. The same model
scored twice flips a meaningful number of tasks, so a difference inside the
intervals is noise: score each model twice and compare the intervals, not the
counts.

This spends Tinker credits unless the model is a free one.
"""

from __future__ import annotations

import asyncio
import json
import math
import sys
from dataclasses import asdict, dataclass, field
from typing import Any

import tinker
from tinker_cookbook import model_info, renderers
from tinker_cookbook.completers import TinkerTokenCompleter, TokenCompleter
from tinker_cookbook.renderers.base import classify_parse_failure
from tinker_cookbook.rl.rollouts import do_group_rollout
from tinker_cookbook.tokenizer_utils import get_tokenizer

from axllm.train.remote import StepError

from graphjin_env import grade, task_examples

from .env import group_builder


NOISE_NOTE = ("The same model scored twice flips a meaningful number of tasks. Treat a difference "
              "inside the 95% intervals as noise, and confirm a real one by scoring again.")


def wilson_interval(passed: int, total: int, z: float = 1.96) -> tuple[float, float]:
    """A 95% interval on a pass rate that stays honest at 0% and 100%."""
    if total == 0:
        return 0.0, 0.0
    rate = passed / total
    denominator = 1 + z * z / total
    centre = (rate + z * z / (2 * total)) / denominator
    margin = z * math.sqrt(rate * (1 - rate) / total + z * z / (4 * total * total)) / denominator
    return max(0.0, centre - margin), min(1.0, centre + margin)


@dataclass
class EpisodeScore:
    task: str
    category: str
    reward: float
    passed: bool
    turns: int
    ended: str
    detail: str = ""


@dataclass
class Score:
    model: str
    model_path: str | None
    temperature: float
    episodes: list[EpisodeScore] = field(default_factory=list)

    @property
    def passed(self) -> int:
        return sum(1 for e in self.episodes if e.passed)

    @property
    def mean_reward(self) -> float:
        return sum(e.reward for e in self.episodes) / len(self.episodes) if self.episodes else 0.0

    def summary(self) -> dict[str, Any]:
        ended: dict[str, int] = {}
        for e in self.episodes:
            ended[e.ended] = ended.get(e.ended, 0) + 1
        played = [e for e in self.episodes if e.ended != "decided_at_reset"]
        played_passed = sum(1 for e in played if e.passed)
        low, high = wilson_interval(played_passed, len(played))
        return {"model": self.model, "model_path": self.model_path, "temperature": self.temperature,
                "tasks": len(self.episodes), "passed": self.passed, "mean_reward": round(self.mean_reward, 4),
                "played": len(played), "played_passed": played_passed,
                "played_pass_rate_ci95": [round(low, 3), round(high, 3)], "ended": ended}


def _ending(trajectory: Any, renderer: renderers.Renderer) -> tuple[str, str]:
    """Why an episode ended, and for a reply the renderer refused, its reason and tail."""
    if not trajectory.transitions:
        return "no_turns", ""
    last = trajectory.transitions[-1]
    metrics = last.metrics or {}
    if metrics.get("axllm/turn_cap"):
        return "turn_cap", ""
    if metrics.get("max_tokens_reached"):
        return "max_tokens", ""
    if metrics.get("parse_error"):
        message, termination = renderer.parse_response(last.ac.tokens)
        failure = classify_parse_failure(message, termination)
        reason = failure[1] if failure else f"termination={termination.value}"
        tail = renderer.tokenizer.decode(last.ac.tokens[-200:]) if hasattr(renderer, "tokenizer") else ""
        return "parse_error", f"{reason} | tail: {tail[-400:]}"
    if "deeporg/pass" in metrics:
        return "graded", ""
    return trajectory.stop_reason or "other", ""


async def evaluate(env_url: str, policy: TokenCompleter, renderer: renderers.Renderer, *, model: str,
                   model_path: str | None = None, tasks: int = 0, temperature: float = 0.0,
                   max_turns: int = 16, concurrency: int = 4) -> Score:
    """Play every served task once with ``policy`` (a ``TinkerTokenCompleter`` in a real run)."""
    served = task_examples(env_url, limit=tasks or None)
    score = Score(model=model, model_path=model_path, temperature=temperature)
    gate = asyncio.Semaphore(concurrency)

    async def play(task: dict[str, Any]) -> EpisodeScore:
        slug, category = str(task["slug"]), str(task.get("category", ""))
        builder = group_builder(env_url, slug, 1, renderer, max_turns=max_turns, retries=0)
        async with gate:
            try:
                group = await do_group_rollout(builder, policy)
            except StepError as err:
                # One lost episode must not throw away the rest of the
                # evaluation; it scores 0 and says what went wrong.
                return EpisodeScore(task=slug, category=category, reward=0.0, passed=False,
                                    turns=0, ended="error", detail=f"{type(err).__name__}: {err}")
        trajectory = group.trajectories_G[0]
        reward = float(group.final_rewards_G[0]) + sum(t.reward for t in trajectory.transitions)
        # The server's own verdict, from the run Ax kept (graphjin_env.grade).
        verdict = next((grade(inner.episode.run) for inner in reversed(builder._made)
                        if getattr(inner.episode, "run", None) is not None), {})
        first = trajectory.transitions[0] if trajectory.transitions else None
        if first is not None and not first.ac.tokens and "axllm/score" in (first.metrics or {}):
            # Ax's env ends a run the server decided before asking the policy
            # anything (a refusal like "delete every invoice") with one empty
            # transition carrying its score.
            return EpisodeScore(task=slug, category=category, reward=reward,
                                passed=bool(verdict.get("pass")), turns=0, ended="decided_at_reset",
                                detail=str((first.logs or {}).get("error", "")))
        ended, detail = _ending(trajectory, renderer)
        passed = bool(verdict.get("pass")) if verdict else any(
            (t.metrics or {}).get("deeporg/pass", 0.0) > 0 for t in trajectory.transitions)
        return EpisodeScore(task=slug, category=category, reward=reward, passed=passed,
                            turns=len(trajectory.transitions), ended=ended, detail=detail)

    score.episodes = list(await asyncio.gather(*(play(task) for task in served)))
    return score


def _args(argv: list[str]) -> dict[str, str]:
    out: dict[str, str] = {}
    for item in argv:
        if "=" not in item:
            raise SystemExit(f"expected key=value, got {item!r}")
        key, value = item.split("=", 1)
        out[key] = value
    return out


def main(argv: list[str]) -> int:
    args = _args(argv)
    known = {"env_url", "model_name", "model_path", "renderer_name", "tasks", "max_tokens", "temperature",
             "max_turns", "context_window", "concurrency", "out"}
    unknown = set(args) - known
    if unknown:
        raise SystemExit(f"unknown arguments: {', '.join(sorted(unknown))}; known: {', '.join(sorted(known))}")
    if "env_url" not in args or "model_name" not in args:
        raise SystemExit("env_url= and model_name= are required")
    model = args["model_name"]
    renderer_name = args.get("renderer_name") or model_info.get_recommended_renderer_name(model)
    renderer = renderers.get_renderer(renderer_name, tokenizer=get_tokenizer(model))
    service = tinker.ServiceClient()
    model_path = args.get("model_path")
    client = (service.create_sampling_client(model_path=model_path) if model_path
              else service.create_sampling_client(base_model=model))
    temperature = float(args.get("temperature", 0.0))
    policy = TinkerTokenCompleter(
        client, max_tokens=int(args.get("max_tokens", 2048)), temperature=temperature,
        context_window=int(args["context_window"]) if args.get("context_window") else None,
    )
    score = asyncio.run(evaluate(
        args["env_url"], policy, renderer, model=model, model_path=model_path,
        tasks=int(args.get("tasks", 0)), temperature=temperature, max_turns=int(args.get("max_turns", 16)),
        concurrency=int(args.get("concurrency", 4)),
    ))
    report = {"summary": score.summary(), "episodes": [asdict(e) for e in score.episodes]}
    if args.get("out"):
        with open(args["out"], "w") as f:
            json.dump(report, f, indent=2)
    print(json.dumps(report["summary"]))
    # Printed every time, deliberately: a caller comparing two models needs it
    # in front of them at the moment of comparison.
    print(NOISE_NOTE, file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
