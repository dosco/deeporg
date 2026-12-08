"""A verl agent loop that plays each sample as a DeepORG episode.

verl's multi-turn RL runs an *agent loop* per sample: it gets the sample's
fields, generates through ``server_manager`` (vLLM or SGLang, with the current
weights) and returns one ``AgentLoopOutput`` — prompt ids, response ids, a
response mask, log-probabilities and, optionally, the reward. This loop:

* resets an episode on ``deeporg env serve --step`` for the sample's task;
* answers every observation the server parks by rendering its messages with
  the model's chat template and generating with verl's rollout server, keeping
  the exact token ids and log-probabilities it sampled;
* steps the episode with the decoded text until it is graded, and puts the
  graded reward on the output, so no verl reward function is involved.

The output is one sequence, as verl wants: the first executor turn plus any
parse retries, which extend it (``graphjin_env.sequence`` explains why later
turns cannot join it). Later turns are played and count towards the reward;
``extra_fields["deeporg_coverage"]`` reports the share that was trained.

Register it in the agent loop config verl reads from
``actor_rollout_ref.rollout.agent.agent_loop_config_path``::

    - name: deeporg
      _target_: graphjin_env_integrations.verl.agent_loop.DeepORGAgentLoop
      env_url: http://127.0.0.1:8090
      max_turns: 16

and write the dataset with ``python3 -m graphjin_env_integrations.verl.dataset``,
which sets ``agent_name: deeporg`` on every row.

Concurrency. verl runs many loops at once in each worker process. Every
episode holds a world from reset to grade; a reset beyond the server's pool
waits at the server. Within a process, episodes are capped at the pool and
their HTTP calls run on a private thread pool of that size, so waiting resets
can never starve the threads that running episodes (or verl's own tokenizer
work) need. Across processes the server is the queue; each loop advances on
its own, so a waiting reset cannot deadlock the others.
"""

from __future__ import annotations

import asyncio
import threading
from concurrent.futures import ThreadPoolExecutor
from typing import Any
from uuid import uuid4

from verl.experimental.agent_loop.agent_loop import AgentLoopBase, AgentLoopOutput, register

from graphjin_env import RETRYABLE, Completion, Rollout, StepEnvironment, StepState, rollout_episode, training_sequence


def task_of(kwargs: dict[str, Any]) -> str:
    """The task a sample stands for: ``extra_info.slug``, else the prompt's last message."""
    extra = kwargs.get("extra_info") or {}
    if isinstance(extra, dict) and extra.get("slug"):
        return str(extra["slug"])
    prompt = kwargs.get("raw_prompt")
    if prompt is not None and len(prompt) and isinstance(prompt[-1], dict):
        return str(prompt[-1].get("content", ""))
    raise ValueError("a DeepORG sample needs extra_info.slug or a raw_prompt naming the task")


class _Limits:
    """Per-process episode slots and HTTP threads for one step server."""

    _by_url: dict[str, "_Limits"] = {}
    _lock = threading.Lock()

    def __init__(self, size: int):
        self.size = size
        self.slots = threading.BoundedSemaphore(size)
        self.threads = ThreadPoolExecutor(max_workers=size, thread_name_prefix="deeporg-env")

    @classmethod
    def get(cls, url: str, concurrency: int | None, timeout: float) -> "_Limits":
        key = url.rstrip("/")
        with cls._lock:
            limits = cls._by_url.get(key)
            if limits is None:
                pool = StepEnvironment(key, timeout=timeout).pool_size()
                limits = cls(max(1, min(pool, concurrency or pool)))
                cls._by_url[key] = limits
            return limits


@register("deeporg")
class DeepORGAgentLoop(AgentLoopBase):
    def __init__(self, *args: Any, env_url: str = "http://127.0.0.1:8090", reward_profile: str | None = None,
                 max_turns: int = 16, retries: int = 1, concurrency: int | None = None,
                 timeout: float = 600.0, **kwargs: Any):
        super().__init__(*args, **kwargs)
        self.env_url = env_url
        self.reward_profile = reward_profile
        self.max_turns = max_turns
        self.retries = retries
        self.timeout = timeout
        self.prompt_length = self.rollout_config.prompt_length
        self.response_length = self.rollout_config.response_length
        self.limits = _Limits.get(env_url, concurrency, timeout)

    async def run(self, sampling_params: dict[str, Any], **kwargs: Any) -> AgentLoopOutput:
        task = task_of(kwargs)
        loop = asyncio.get_running_loop()
        rollout = await loop.run_in_executor(
            self.limits.threads, self._play, task, dict(sampling_params), loop)
        return self._output(rollout)

    # -- the episode, on one of this server's threads ---------------------
    def _play(self, task: str, sampling_params: dict[str, Any], loop: asyncio.AbstractEventLoop) -> Rollout:
        env = StepEnvironment(self.env_url, timeout=self.timeout)
        request_id = uuid4().hex

        def complete(state: StepState) -> Completion:
            prompt_ids = self.continuous_token_builder.build_initial_tokens(list(state.messages))
            output = asyncio.run_coroutine_threadsafe(
                self.server_manager.generate(request_id=request_id, prompt_ids=prompt_ids,
                                             sampling_params=sampling_params),
                loop,
            ).result()
            ids = list(output.token_ids)
            return Completion(
                text=self.tokenizer.decode(ids, skip_special_tokens=True),
                prompt_tokens=len(prompt_ids), completion_tokens=len(ids),
                prompt_ids=list(prompt_ids), completion_ids=ids,
                logprobs=list(output.log_probs) if output.log_probs else None,
            )

        for tries in range(self.retries + 1):
            with self.limits.slots:
                try:
                    rollout = rollout_episode(env, task, complete, reward_profile=self.reward_profile,
                                              max_turns=self.max_turns)
                except RETRYABLE:
                    # A group with a hole has no advantages, so a lost episode
                    # is played again rather than dropped.
                    if tries == self.retries:
                        raise
                    continue
            rollout.attempts = tries + 1
            return rollout
        raise AssertionError("unreachable")

    def _output(self, rollout: Rollout) -> AgentLoopOutput:
        sequence = training_sequence(rollout.turns, max_completion_tokens=self.response_length)
        extra = {
            "deeporg_pass": rollout.passed, "deeporg_turns": len(rollout.turns),
            "deeporg_coverage": sequence.coverage if sequence else 0.0,
            "deeporg_attempts": rollout.attempts, "deeporg_episode": rollout.episode_id,
            "turn_scores": [], "tool_rewards": [],
        }
        if sequence is None:
            # Nothing the policy is trained on: it keeps its place and reward in
            # the group but carries no gradient.
            pad = self.tokenizer.eos_token_id
            return AgentLoopOutput(
                prompt_ids=[pad], response_ids=[pad], response_mask=[0],
                response_logprobs=[0.0], reward_score=rollout.reward,
                num_turns=len(rollout.turns), metrics={}, extra_fields=extra,
            )
        if len(sequence.prompt_ids) > self.prompt_length:
            raise ValueError(
                f"the first prompt of {rollout.task!r} is {len(sequence.prompt_ids)} tokens, more than "
                f"actor_rollout_ref.rollout.prompt_length={self.prompt_length}; raise it (and "
                "data.max_prompt_length) — DeepORG prompts are several thousand tokens")
        return AgentLoopOutput(
            prompt_ids=sequence.prompt_ids,
            response_ids=sequence.completion_ids,
            response_mask=sequence.completion_mask,
            response_logprobs=sequence.logprobs,
            reward_score=rollout.reward,
            num_turns=len(rollout.turns),
            metrics={},
            extra_fields=extra,
        )
