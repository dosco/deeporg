"""A verl agent loop that plays each sample as a DeepORG episode, on ``axllm.train.verl``.

Ax's :class:`~axllm.train.verl.AxAgentLoop` does the work: it renders each
observation with the model's chat template, generates through verl's rollout
server keeping the sampled ids and log-probabilities, and returns one sequence
— the first trained turn plus its parse retries — with the run's score as the
reward. Given the step server as its program, it trains the server's stages,
opens no more episodes per process than the server's capacity, and plays an
episode lost to 410, 504 or 503 again. This subclass adds only the reward
profile, rows written before the dataset used Ax's ``example_rows`` (which
named their task in ``extra_info.slug``), and the server's pass flag in the
output.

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

from graphjin_env import grade
from graphjin_env.deeporg import training_agent


def task_of(kwargs: dict[str, Any]) -> dict[str, Any]:
    """The example a sample stands for: an older row's ``extra_info.slug``, else Ax's ``example_of``."""
    extra = kwargs.get("extra_info") or {}
    if isinstance(extra, dict) and extra.get("slug") and not isinstance(extra.get("example"), dict):
        return {"slug": str(extra["slug"])}
    return example_of(kwargs)


@register("deeporg")
class DeepORGAgentLoop(AxAgentLoop):
    def __init__(self, *args: Any, env_url: str = "http://127.0.0.1:8090", reward_profile: str | None = None,
                 candidate: str | None = None, retries: int = 1, timeout: float = 600.0, **kwargs: Any):
        super().__init__(*args, program=training_agent(env_url, timeout=timeout, candidate=candidate),
                         retries=retries, **kwargs)
        self.reward_profile = reward_profile

    async def run(self, sampling_params: dict[str, Any], **kwargs: Any) -> AgentLoopOutput:
        example = task_of(kwargs)
        if example.get("split", "train") != "train" or ("split" in example and self.reward_profile):
            raise ValueError("use unmodified training scenarios")
        if self.reward_profile:
            example["reward_profile"] = self.reward_profile
        loop = asyncio.get_running_loop()
        run = await loop.run_in_executor(self.threads, self._attempts, example, dict(sampling_params), loop)
        output = self._output(run)
        output.extra_fields.update({"deeporg_pass": bool(grade(run)["pass"]),
                                    "deeporg_coverage": output.extra_fields.get("axllm_coverage", 0.0)})
        return output
