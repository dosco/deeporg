"""A verl agent loop that plays each sample as a DeepORG episode, on ``axllm.train.verl``.

Ax's :class:`~axllm.train.verl.AxAgentLoop` does the work: it renders each
observation with the model's chat template, generates through verl's rollout
server keeping the sampled ids and log-probabilities, and returns one sequence
— the first trained turn plus its parse retries — with the run's score as the
reward. Given the step server as its program, it trains the server's stages,
opens no more episodes per process than the server's capacity, and plays an
episode lost to 410, 504 or 503 again. This subclass adds only DeepORG's
sample shape: a sample names its task in ``extra_info.slug`` (rows from
``graphjin_env_integrations.verl.dataset``), and the output carries the
server's pass flag.

Register it in the agent loop config verl reads from
``actor_rollout_ref.rollout.agent.agent_loop_config_path``::

    - name: deeporg
      _target_: graphjin_env_integrations.verl.agent_loop.DeepORGAgentLoop
      env_url: http://127.0.0.1:8090
"""

from __future__ import annotations

import asyncio
from typing import Any

from axllm.train.verl import AxAgentLoop, example_of
from verl.experimental.agent_loop.agent_loop import AgentLoopOutput, register

from graphjin_env import grade, step_agent


def task_of(kwargs: dict[str, Any]) -> dict[str, Any]:
    """The example a sample stands for: ``extra_info.slug``, else the prompt's last message as the slug."""
    extra = kwargs.get("extra_info") or {}
    if isinstance(extra, dict) and extra.get("slug"):
        return {"slug": str(extra["slug"])}
    if isinstance(extra, dict) and isinstance(extra.get("example"), dict):
        return example_of(kwargs)
    prompt = kwargs.get("raw_prompt")
    if prompt is not None and len(prompt) and isinstance(prompt[-1], dict):
        return {"slug": str(prompt[-1].get("content", ""))}
    raise ValueError("a DeepORG sample needs extra_info.slug or a raw_prompt naming the task")


@register("deeporg")
class DeepORGAgentLoop(AxAgentLoop):
    def __init__(self, *args: Any, env_url: str = "http://127.0.0.1:8090", reward_profile: str | None = None,
                 retries: int = 1, timeout: float = 600.0, **kwargs: Any):
        super().__init__(*args, program=step_agent(env_url, timeout=timeout), retries=retries, **kwargs)
        self.reward_profile = reward_profile

    async def run(self, sampling_params: dict[str, Any], **kwargs: Any) -> AgentLoopOutput:
        example = task_of(kwargs)
        if self.reward_profile:
            example["reward_profile"] = self.reward_profile
        loop = asyncio.get_running_loop()
        run = await loop.run_in_executor(self.threads, self._attempts, example, dict(sampling_params), loop)
        output = self._output(run)
        output.extra_fields.update({"deeporg_pass": bool(grade(run)["pass"]),
                                    "deeporg_coverage": output.extra_fields.get("axllm_coverage", 0.0)})
        return output
