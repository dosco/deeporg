"""Training and paired evaluation against DeepORG's frozen Ax hosts."""

from math import isfinite

from axllm.train import Curriculum, compare_checkpoints
from axllm.train.environment import validate_scenario
from axllm.train.remote import RemoteAgent, StepError


def _cases(agent, split, fixture_id=None):
    info = agent.info().get("metadata") or {}
    if not info.get("fixture_id") or (fixture_id is not None and info["fixture_id"] != fixture_id):
        raise ValueError("missing or mismatched frozen fixture")
    if type(info.get("max_difficulty")) is not int or info["max_difficulty"] < 1:
        raise ValueError("invalid difficulty limit")
    cases = [validate_scenario(ex) for ex in agent.examples()]
    if info.get("split") != split or not cases or any(c["split"] != split for c in cases):
        raise ValueError(f"expected a dedicated {split} scenario host")
    if len({c["seed"] for c in cases}) != len(cases):
        raise ValueError("duplicate seeds")
    if any(c["difficulty"] > info["max_difficulty"] for c in cases):
        raise ValueError("difficulty exceeds fixture levels")
    return cases


def curriculum(agent, *, fixture_id=None):
    """Return validated examples and the server's exact scheduling bounds."""
    return _cases(agent, "train", fixture_id), Curriculum(max_difficulty=agent.info()["metadata"]["max_difficulty"])


def _cost(prompt, sampled, rates):
    if rates is None or prompt is None or sampled is None:
        return None
    if len(rates) != 2 or any(v < 0 or not isfinite(v) for v in rates):
        raise ValueError("expected prompt and completion prices per million tokens")
    return (prompt * rates[0] + sampled * rates[1]) / 1_000_000


def train_grpo(url, client, renderer, *, candidate=None, fixture_id=None, rates=None, **options):
    """Train on the registered instructions when requested. Ax counts completed updates."""
    from axllm.train.tinker_sdk import grpo_train

    agent = RemoteAgent(url)
    cases, schedule = curriculum(agent, fixture_id=fixture_id)
    if candidate is not None:
        agent = agent.with_optimization(candidate)
    result = grpo_train(client, agent, cases, renderer=renderer,
                        curriculum=schedule, **options)
    return result, result.report(rates=rates)


def _usage(runs, rates):
    def total(key):
        values = [(r.info["grade"].get("tokens") or {}).get(key) for r in runs]
        return None if None in values else sum(values)

    prompt, completion = total("prompt"), total("completion")
    return {
        "prompt": prompt, "completion": completion, "cost": _cost(prompt, completion, rates),
        # Ax attaches a completion only to turns answered by the trainer.
        "support_calls": sum(t.completion is None for r in runs for t in r.turns),
        "tools": sum(r.info["tool_calls"] for r in runs),
        "queries": sum(len(r.info["grade"].get("executed_queries") or []) for r in runs),
        "latency_ms": sum(r.info["latency_ms"] for r in runs),
    }


def compare(url, baseline, *, sft=None, grpo=None, combined=None, fixture_id=None,
            rates=None, concurrency=1):
    """Compare model weights and registered instructions on the same reserved cases."""
    agent = RemoteAgent(url)
    cases = _cases(agent, "test", fixture_id)
    if baseline is None:
        raise ValueError("a baseline policy is required")
    has_gepa = "gepa" in (agent.info().get("candidates") or [])
    if combined is not None and not has_gepa:
        raise ValueError("combined requires a registered gepa candidate")
    arms = {"baseline": baseline, "gepa": baseline if has_gepa else None, "sft": sft,
            "grpo": grpo, "combined": combined}
    policies = {name: policy for name, policy in arms.items() if policy is not None}
    artifacts = {name: "gepa" for name in ("gepa", "combined") if name in policies}
    try:
        results = compare_checkpoints(
            agent, policies, cases, artifacts=artifacts, concurrency=concurrency, verify_pairs=True,
            metrics={"tools": lambda r: r.info["tool_calls"],
                     "queries": lambda r: len(r.info["grade"].get("executed_queries") or []),
                     "service_ms": lambda r: r.info["latency_ms"]},
        )
    except (StepError, OSError) as err:
        raise RuntimeError("unscored checkpoint comparison") from err
    for name, outcome in results.items():
        runs = outcome.pop("runs")
        if any(r.info["metadata"]["task_id"] != r.info.get("task_id") for r in runs):
            raise ValueError("public task ID disagrees with the graded task")
        # Preserve totals from the simulator, including calls made by support models.
        prices = (rates or {}).get(name)
        outcome["policy_sampling_cost"] = _cost(
            outcome["policy_prompt_tokens"], outcome["policy_completion_tokens"], prices)
        outcome.update(_usage(runs, prices),
                       infrastructure_failure_rate=outcome["errors"] / outcome["total"])
    return {"measured": results, "unavailable": sorted(arms.keys() - results.keys())}
