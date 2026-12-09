"""DeepORG episodes as Tinker cookbook RL environments.

The Tinker cookbook trains on ``Env`` objects grouped by an ``EnvGroupBuilder``;
the policy is sampled through Tinker and the environment only sees text. This
module adapts ``deeporg env serve --step``:

* :class:`DeepORGMessageEnv` is a cookbook ``MessageEnv``: its observations are
  the messages the step server parks, its step sends the policy's reply to the
  server. The episode's graded reward arrives on the last step and every
  earlier step earns 0, so the trajectory's total is the one reward the whole
  episode earned.
* :class:`DeepORGEnv` wraps it in the cookbook's ``EnvFromMessageEnv``, which
  renders messages to tokens with the model's renderer. It reports the real
  prompt and completion token counts to the server, and gives the world back
  when the cookbook ends an episode on its own — a reply cut off at
  ``max_tokens``, a reply the renderer cannot parse, or a context overflow.
  Those end with reward 0, the same as an attempt that fails; the cookbook's
  defaults of -1 and -0.1 are off the scale DeepORG grades on.
* :class:`DeepORGGroupBuilder` makes one GRPO group: ``group_size`` attempts
  at one task.

The cookbook trains every turn. Its ``trajectory_to_data`` starts a new
training datum wherever an observation does not extend the last one, which is
how a DeepORG executor turn is rendered, so every executor and finalize turn is
trained — unlike one-sequence engines, which keep only the first.

The server answers the stages nobody trains when it runs with
``--support-model``; this environment requires that, and says so if the server
asks it for a distiller or responder reply.
"""

from __future__ import annotations

import asyncio
import threading
from collections.abc import Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import Any

from tinker_cookbook import renderers
from tinker_cookbook.renderers import get_text_content
from tinker_cookbook.rl import types
from tinker_cookbook.rl.message_env import EnvFromMessageEnv, MessageEnv, MessageStepResult
from tinker_cookbook.rl.rollout_strategy import RetryOnFailure, RolloutStrategy

from graphjin_env import TRAINED_STAGES, StepEnvironment, StepError, StepState, reply_from_call
from graphjin_env.reply import OUTPUT_FUNCTION


class DecidedAtReset(StepError):
    """The server graded the episode before asking the policy anything.

    A task whose prompt the server refuses outright (``delete all invoices``)
    ends at reset with its verdict and no turn to train. The dataset skips a
    task once it has seen this, and the evaluator records it apart from the
    tasks the policy played.
    """

    def __init__(self, state: StepState):
        super().__init__(f"episode {state.episode_id} ({state.slug}) was decided at reset "
                         f"(status {state.status or 'none'}, pass {state.passed}): nothing to train")
        self.state = state


# (env_url, task) pairs a reset has shown are decided without the policy.
_DECIDED: set[tuple[str, str]] = set()


def decided_at_reset(env_url: str, task: str) -> bool:
    return (env_url.rstrip("/"), task) in _DECIDED


class _Limits:
    """Open episodes per event loop, and the threads their HTTP calls run on.

    The cookbook runs every env of a batch at once. An episode holds a world
    from reset to grade, and a reset beyond the pool waits at the server — on a
    thread. Capping open episodes at the pool, and running their calls on a
    private pool of that many threads, keeps waiting resets from taking the
    threads the cookbook renders on.
    """

    _by_key: dict[tuple[int, str], "_Limits"] = {}
    _sizes: dict[str, int] = {}
    _lock = threading.Lock()

    def __init__(self, size: int):
        self.open = asyncio.Semaphore(size)
        self.threads = ThreadPoolExecutor(max_workers=size, thread_name_prefix="deeporg-env")

    @classmethod
    def get(cls, url: str, timeout: float) -> "_Limits":
        key = url.rstrip("/")
        loop = asyncio.get_running_loop()
        with cls._lock:
            size = cls._sizes.get(key)
            if size is None:
                size = cls._sizes[key] = StepEnvironment(key, timeout=timeout).pool_size()
            limits = cls._by_key.get((id(loop), key))
            if limits is None:
                limits = cls._by_key[(id(loop), key)] = cls(size)
            return limits


def _call_parts(call: Any) -> tuple[str, Any]:
    function = call.get("function") if isinstance(call, dict) else getattr(call, "function", None)
    if isinstance(function, dict):
        return str(function.get("name") or ""), function.get("arguments")
    return str(getattr(function, "name", "") or ""), getattr(function, "arguments", None)


def reply_text(message: renderers.Message) -> str:
    """What to send the server for a parsed reply.

    The renderer moves a native tool call out of the text and into
    ``tool_calls``; the text alone would drop the model's action. A call to the
    output function is the reply itself; any other call is passed on so the
    server's refusal answers it (see ``graphjin_env.reply_from_call``).
    """
    text = get_text_content(message)
    calls = [_call_parts(call) for call in (message.get("tool_calls") or [])]
    for name, arguments in calls:
        if name == OUTPUT_FUNCTION:
            return reply_from_call(name, arguments)
    if not calls:
        return text
    parts = ([text] if text.strip() else []) + [reply_from_call(name, arguments) for name, arguments in calls]
    return "\n".join(parts)


class DeepORGMessageEnv(MessageEnv):
    """One DeepORG episode, spoken in messages."""

    def __init__(self, env_url: str, task: str, *, reward_profile: str | None = None, max_turns: int = 16,
                 timeout: float = 600.0):
        self.env_url = env_url
        self.task = task
        self.example_id = task
        self.reward_profile = reward_profile
        self.max_turns = max_turns
        self.timeout = timeout
        self.episode_id: str | None = None
        self.turns = 0
        self.held = False
        # Set by DeepORGEnv before each step: the tokens the reply was sampled
        # from and the tokens sampled, which the server records for grading.
        self.prompt_tokens = 0
        self.completion_tokens = 0
        self._env = StepEnvironment(env_url, timeout=timeout)
        self._limits: _Limits | None = None

    async def _call(self, fn: Any, *args: Any, **kwargs: Any) -> Any:
        assert self._limits is not None
        loop = asyncio.get_running_loop()
        return await loop.run_in_executor(self._limits.threads, lambda: fn(*args, **kwargs))

    def _trained(self, state: StepState) -> StepState:
        if not state.done and state.stage not in TRAINED_STAGES:
            raise StepError(
                f"the server asked this environment for a {state.stage} reply; run it with "
                "--support-model so the stages nobody trains are answered server-side")
        return state

    async def initial_observation(self) -> list[renderers.Message]:
        self._limits = _Limits.get(self.env_url, self.timeout)
        await self._limits.open.acquire()
        self.held = True
        try:
            state = await self._call(self._env.reset, self.task, reward_profile=self.reward_profile)
            self.episode_id = state.episode_id
            if state.done:
                _DECIDED.add((self.env_url.rstrip("/"), self.task))
                raise DecidedAtReset(state)
            return list(self._trained(state).messages)
        except BaseException:
            await self.abandon()
            raise

    async def step(self, message: renderers.Message) -> MessageStepResult:
        self.turns += 1
        try:
            state = await self._call(
                self._env.step, self.episode_id, reply_text(message),
                prompt_tokens=self.prompt_tokens, completion_tokens=self.completion_tokens)
            self._trained(state)
        except BaseException:
            await self.abandon()
            raise
        if state.done:
            self._release()
            return MessageStepResult(
                reward=state.reward, episode_done=True, next_messages=[],
                metrics={"deeporg/pass": float(state.passed), "deeporg/turns": float(self.turns)},
                logs={"task": self.task, "episode": state.episode_id, "status": state.status},
            )
        if self.turns >= self.max_turns:
            await self.abandon()
            return MessageStepResult(
                reward=0.0, episode_done=True, next_messages=[],
                metrics={"deeporg/pass": 0.0, "deeporg/turns": float(self.turns), "deeporg/turn_cap": 1.0},
            )
        return MessageStepResult(reward=0.0, episode_done=False, next_messages=list(state.messages))

    def _release(self) -> None:
        if self.held and self._limits is not None:
            self.held = False
            self._limits.open.release()

    async def abandon(self) -> None:
        """Give the world back if the episode still holds one. Safe to call twice."""
        if not self.held:
            return
        try:
            if self.episode_id:
                await self._call(self._env.abandon, self.episode_id)
        finally:
            self._release()


class DeepORGEnv(EnvFromMessageEnv):
    """``EnvFromMessageEnv`` that reports token counts and never strands a world."""

    message_env: DeepORGMessageEnv

    def __init__(self, renderer: renderers.Renderer, message_env: DeepORGMessageEnv, **kwargs: Any):
        kwargs.setdefault("failed_parse_reward", 0.0)
        kwargs.setdefault("context_overflow_reward", 0.0)
        super().__init__(renderer, message_env, **kwargs)
        self._observation_tokens = 0

    async def initial_observation(self) -> Any:
        result = await super().initial_observation()
        if isinstance(result, types.InitialObservationOverflow):
            await self.message_env.abandon()
        else:
            self._observation_tokens = result[0].length
        return result

    async def step(self, action: types.Action, *, extra: types.ActionExtra | None = None) -> types.StepResult:
        self.message_env.prompt_tokens = self._observation_tokens
        self.message_env.completion_tokens = len(action)
        try:
            result = await super().step(action, extra=extra)
        except BaseException:
            await self.message_env.abandon()
            raise
        if result.episode_done:
            # The cookbook ended it without asking the server (cut off, parse
            # failure, overflow): the server is still waiting on a reply.
            await self.message_env.abandon()
        else:
            self._observation_tokens = result.next_observation.length
        return result


@dataclass(frozen=True)
class DeepORGGroupBuilder(types.EnvGroupBuilder):
    """``group_size`` attempts at one task: one GRPO group."""

    env_url: str
    task: str
    group_size: int
    renderer: renderers.Renderer
    category: str = ""
    reward_profile: str | None = None
    max_turns: int = 16
    retries: int = 1
    timeout: float = 600.0
    max_trajectory_tokens: int | None = None
    _made: list[DeepORGMessageEnv] = field(default_factory=list, compare=False, repr=False)

    async def make_envs(self) -> Sequence[types.Env]:
        envs = []
        for _ in range(self.group_size):
            inner = DeepORGMessageEnv(self.env_url, self.task, reward_profile=self.reward_profile,
                                      max_turns=self.max_turns, timeout=self.timeout)
            self._made.append(inner)
            envs.append(DeepORGEnv(self.renderer, inner, max_trajectory_tokens=self.max_trajectory_tokens))
        return envs

    def rollout_strategy(self) -> RolloutStrategy | None:
        # An attempt that loses its episode (410 reclaimed, 504 timed out, 503
        # no world) is run again with a fresh env: a group with a hole has no
        # advantages to give.
        return RetryOnFailure(max_retries=self.retries) if self.retries else None

    async def cleanup(self) -> None:
        for inner in self._made:
            try:
                await inner.abandon()
            except Exception:  # noqa: BLE001 - cleanup must not mask the rollout's own error
                pass

    def logging_tags(self) -> list[str]:
        return ["deeporg", self.category] if self.category else ["deeporg"]
