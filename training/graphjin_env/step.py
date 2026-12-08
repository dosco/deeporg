"""Driving a graded episode one model call at a time.

The usual arrangement points GraphJin at an inference endpoint and lets it call
out. A training loop often cannot work that way: the weights it is updating live
inside its own process, and standing up an HTTP server in front of them just to
be called back is a lot of machinery to get a completion across a function
boundary.

So this inverts it. The episode runs exactly as it always does — same reset,
same setup, same grading — but when the agent needs a completion the call is
parked and handed over as an observation. You send the completion back and the
episode resumes. Nothing about the scoring changes, which is the point: a policy
trained this way is measured by the same contract as one measured over the
network.

For GRPO the unit that matters is a group: several attempts at ONE task, whose
rewards are compared against each other. `group_rollout` collects one.
"""

from __future__ import annotations

import json
import threading
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from typing import Any, Callable, Sequence

from .client import Task
from .reply import TRAINED_STAGES


class StepError(RuntimeError):
    """Raised when the environment refuses a step request."""


class EpisodeGone(StepError):
    """The episode has ended or was reclaimed after sitting idle.

    A parked episode holds one of the environment's worlds, so the server takes
    it back if nobody drives it. Seeing this means the loop was too slow or
    stopped; the world is already back in the pool.
    """


class NothingAwaiting(StepError):
    """A completion was sent while the episode was not asking for one."""


class EpisodeTimeout(StepError):
    """The episode neither asked for a completion nor finished in time."""


class WorldUnavailable(StepError):
    """No world could be leased for a new episode (HTTP 503).

    The server blocks a reset until a world frees rather than refusing it, so
    this means the wait itself failed — the server is shutting down, or the
    request was cancelled. Retrying later is reasonable; retrying in a tight
    loop is not.
    """


# Errors after which the attempt can simply be run again: the episode is over
# and its world is back in the pool, so nothing on the server needs undoing.
RETRYABLE = (EpisodeGone, EpisodeTimeout, WorldUnavailable)


@dataclass
class StepState:
    """Where an episode is: what it is asking, or how it ended."""

    episode_id: str
    done: bool
    task_id: str = ""
    slug: str = ""
    observation: dict[str, Any] | None = None
    status: str = ""
    answer: str = ""
    passed: bool = False
    reward: float = 0.0
    score: dict[str, Any] = field(default_factory=dict)

    @staticmethod
    def from_json(payload: dict[str, Any]) -> "StepState":
        return StepState(
            episode_id=payload.get("episode_id", ""),
            done=bool(payload.get("done", False)),
            task_id=payload.get("task_id", ""),
            slug=payload.get("slug", ""),
            observation=payload.get("observation"),
            status=payload.get("status", ""),
            answer=payload.get("answer", ""),
            passed=bool(payload.get("pass", False)),
            reward=float(payload.get("reward", 0.0)),
            score=payload.get("score", {}) or {},
        )

    @property
    def messages(self) -> list[dict[str, str]]:
        """The rendered conversation, ready to hand to a tokenizer."""
        if not self.observation:
            return []
        return self.observation.get("messages", [])

    @property
    def stage(self) -> str:
        """Which of the run's policies is being asked.

        An agent run is several calls with different jobs. A loop training only
        the executor answers those and lets a support model take the rest —
        `env serve --step --support-model` arranges that server-side, and this
        says which one arrived anyway.
        """
        if not self.observation:
            return ""
        return self.observation.get("stage", "")


class StepEnvironment:
    """A client for `deeporg env serve --step`."""

    def __init__(self, base_url: str = "http://127.0.0.1:8090", timeout: float = 600.0):
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout

    def pool_size(self) -> int:
        """How many episodes the server can hold open at once (its `--pool`).

        A reset beyond this blocks until another episode finishes. A loop that
        opens every episode of a batch before answering any of them therefore
        deadlocks the moment its batch is larger than the pool, so anything that
        batches has to work in waves of at most this many.
        """
        request = urllib.request.Request(f"{self.base_url}/health")
        with urllib.request.urlopen(request, timeout=self.timeout) as response:
            health = json.loads(response.read().decode())
        capabilities = health.get("capabilities") or {}
        if "step" not in (capabilities.get("drive_modes") or []):
            raise StepError("this environment was not started with --step")
        return max(1, int(capabilities.get("pool") or health.get("workers") or 1))

    def _post(self, path: str, body: dict[str, Any]) -> dict[str, Any]:
        request = urllib.request.Request(
            f"{self.base_url}{path}", data=json.dumps(body).encode(), method="POST"
        )
        request.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                return json.loads(response.read().decode())
        except urllib.error.HTTPError as error:
            detail = error.read().decode(errors="replace")
            error.close()
            # The server distinguishes these deliberately, and a loop needs to
            # tell them apart: one means retry the episode, one means a bug in
            # the loop's own bookkeeping.
            if error.code == 410:
                raise EpisodeGone(detail) from error
            if error.code == 409:
                raise NothingAwaiting(detail) from error
            if error.code == 504:
                raise EpisodeTimeout(detail) from error
            if error.code == 503:
                raise WorldUnavailable(detail) from error
            raise StepError(f"{path} failed with {error.code}: {detail}") from error

    def reset(self, task: Task | str, *, reward_profile: str | None = None) -> StepState:
        """Start an episode and return the first thing the model is asked."""
        body: dict[str, Any] = {}
        if isinstance(task, Task):
            body["task_id"] = task.task_id
        else:
            body["slug"] = task
        if reward_profile:
            body["reward_profile"] = reward_profile
        return StepState.from_json(self._post("/step/reset", body))

    def step(
        self,
        episode_id: str,
        completion: str,
        *,
        prompt_tokens: int = 0,
        completion_tokens: int = 0,
    ) -> StepState:
        """Send one completion and get whatever comes next.

        The token counts are reported rather than measured: efficiency is a term
        in the reward, so a loop that omits them scores as though its policy were
        free.
        """
        return StepState.from_json(
            self._post(
                "/step",
                {
                    "episode_id": episode_id,
                    "completion": completion,
                    "prompt_tokens": prompt_tokens,
                    "completion_tokens": completion_tokens,
                },
            )
        )

    def abandon(self, episode_id: str) -> None:
        """End an episode early and give its world back."""
        request = urllib.request.Request(
            f"{self.base_url}/step/{episode_id}", method="DELETE"
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout):
                return
        except urllib.error.HTTPError as error:
            if error.code == 410:
                return  # Already gone, which is what was wanted.
            raise StepError(f"abandon failed with {error.code}") from error



@dataclass
class Completion:
    """What a policy returns for one observation.

    Only ``text`` reaches the server. The token fields are for the trainer:
    an engine that sampled the completion itself has the exact prompt and
    completion token ids and their log-probabilities, and keeping them with the
    turn means nothing downstream has to tokenize the text again and hope it
    comes out the same.
    """

    text: str
    prompt_tokens: int = 0
    completion_tokens: int = 0
    prompt_ids: list[int] | None = None
    completion_ids: list[int] | None = None
    logprobs: list[float] | None = None
    extra: dict[str, Any] = field(default_factory=dict)

    @staticmethod
    def coerce(result: "str | tuple[str, int, int] | Completion") -> "Completion":
        if isinstance(result, Completion):
            return result
        if isinstance(result, tuple):
            text, prompt_tokens, completion_tokens = result
            return Completion(text, int(prompt_tokens), int(completion_tokens))
        return Completion(str(result))


@dataclass
class Turn:
    """One model call in an episode: what was asked and what was answered."""

    index: int
    stage: str
    messages: list[dict[str, Any]]
    functions: Any
    response_format: Any
    completion: str
    prompt_tokens: int = 0
    completion_tokens: int = 0
    prompt_ids: list[int] | None = None
    completion_ids: list[int] | None = None
    logprobs: list[float] | None = None
    extra: dict[str, Any] = field(default_factory=dict)

    @property
    def trained(self) -> bool:
        """Whether this call belongs to a stage a trainer is teaching."""
        return self.stage in TRAINED_STAGES

    @property
    def observation(self) -> dict[str, Any]:
        return {
            "stage": self.stage,
            "messages": self.messages,
            "functions": self.functions,
            "response_format": self.response_format,
        }


@dataclass
class Rollout:
    """A whole episode: every turn it took and how it was graded.

    One reward covers every turn. The environment grades the finished episode,
    not each call, so a trainer assigns the same return to every turn it trains
    on — which is what group-relative methods do anyway.
    """

    task: str
    episode_id: str
    turns: list[Turn]
    final: StepState
    attempts: int = 1

    @property
    def done(self) -> bool:
        return self.final.done

    @property
    def reward(self) -> float:
        return self.final.reward

    @property
    def passed(self) -> bool:
        return self.final.passed

    @property
    def score(self) -> dict[str, Any]:
        return self.final.score

    @property
    def trained_turns(self) -> list[Turn]:
        return [turn for turn in self.turns if turn.trained]


# A completion function is handed the current state and returns the model's
# text — plain, as (text, prompt_tokens, completion_tokens), or as a Completion.
Completer = Callable[[StepState], "str | tuple[str, int, int] | Completion"]
# A batch completer answers several episodes' observations in one call, which
# is how a trainer that generates in batches wants to be asked.
BatchCompleter = Callable[[list[StepState]], "list[str | tuple[str, int, int] | Completion]"]


def _turn(index: int, state: StepState, completion: Completion) -> Turn:
    observation = state.observation or {}
    return Turn(
        index=index,
        stage=state.stage,
        messages=list(observation.get("messages") or []),
        functions=observation.get("functions"),
        response_format=observation.get("response_format"),
        completion=completion.text,
        prompt_tokens=completion.prompt_tokens,
        completion_tokens=completion.completion_tokens,
        prompt_ids=completion.prompt_ids,
        completion_ids=completion.completion_ids,
        logprobs=completion.logprobs,
        extra=dict(completion.extra),
    )


def rollout_episode(
    env: StepEnvironment,
    task: Task | str,
    complete: Completer,
    *,
    reward_profile: str | None = None,
    max_turns: int = 32,
) -> Rollout:
    """Drive one episode to its graded end and keep every turn it took.

    Whatever the agent asks gets answered, however many times it asks. The turn
    cap is a guard against a loop that never terminates, not a model budget —
    the environment enforces the real one.
    """
    state = env.reset(task, reward_profile=reward_profile)
    turns: list[Turn] = []
    try:
        while not state.done:
            if len(turns) >= max_turns:
                env.abandon(state.episode_id)
                raise StepError(f"episode {state.episode_id} asked for more than {max_turns} completions")
            completion = Completion.coerce(complete(state))
            turns.append(_turn(len(turns), state, completion))
            state = env.step(
                state.episode_id, completion.text,
                prompt_tokens=completion.prompt_tokens, completion_tokens=completion.completion_tokens,
            )
    except EpisodeGone:
        raise
    except BaseException:
        # A crash mid-episode would otherwise leave a world parked until the
        # server's idle timer reclaims it.
        env.abandon(state.episode_id)
        raise
    return Rollout(task=_task_name(task), episode_id=state.episode_id, turns=turns, final=state)


def run_episode(
    env: StepEnvironment,
    task: Task | str,
    complete: Completer,
    *,
    reward_profile: str | None = None,
    max_turns: int = 32,
) -> StepState:
    """Drive one episode to its graded end and return how it ended.

    The same as :func:`rollout_episode` without the turns, for a caller that
    only wants the reward.
    """
    return rollout_episode(env, task, complete, reward_profile=reward_profile, max_turns=max_turns).final


def _task_name(task: Task | str) -> str:
    return task.slug or task.task_id if isinstance(task, Task) else task


# One slot per world, shared by every rollout in this process that talks to the
# same server, so separate groups running side by side cannot oversubscribe it.
_pool_slots: dict[str, threading.BoundedSemaphore] = {}
_pool_lock = threading.Lock()


def pool_slots(base_url: str, timeout: float = 600.0) -> threading.BoundedSemaphore:
    """The process-wide limiter for one server, sized to its pool."""
    key = base_url.rstrip("/")
    with _pool_lock:
        slots = _pool_slots.get(key)
        if slots is None:
            slots = threading.BoundedSemaphore(StepEnvironment(key, timeout=timeout).pool_size())
            _pool_slots[key] = slots
        return slots


def group_rollouts(
    base_url: str,
    task: Task | str,
    n: int,
    complete: Completer,
    *,
    concurrency: int | None = None,
    reward_profile: str | None = None,
    timeout: float = 600.0,
    retries: int = 1,
    max_turns: int = 32,
) -> list[Rollout]:
    """Collect one GRPO group with every attempt's turns: n attempts at one task.

    An attempt that loses its episode — reclaimed after sitting idle (410), timed
    out (504), or unable to lease a world (503) — is run again from the start,
    up to ``retries`` times. A group with a hole cannot produce advantages, so
    after that the error is raised rather than a short group returned.

    ``concurrency`` defaults to the server's pool, and never exceeds it however
    many groups this process runs at once.
    """
    if n < 1:
        raise ValueError(f"a group needs at least one attempt, got {n}")
    slots = pool_slots(base_url, timeout)
    workers = max(1, min(n, concurrency or n))

    def attempt(_: int) -> Rollout:
        env = StepEnvironment(base_url, timeout=timeout)
        for tries in range(retries + 1):
            with slots:
                try:
                    rollout = rollout_episode(
                        env, task, complete, reward_profile=reward_profile, max_turns=max_turns)
                except RETRYABLE:
                    if tries == retries:
                        raise
                    continue
            rollout.attempts = tries + 1
            return rollout
        raise AssertionError("unreachable")

    if workers == 1:
        return [attempt(index) for index in range(n)]
    with ThreadPoolExecutor(max_workers=workers) as pool:
        return list(pool.map(attempt, range(n)))


def group_rollout(
    base_url: str,
    task: Task | str,
    n: int,
    complete: Completer,
    *,
    concurrency: int = 1,
    reward_profile: str | None = None,
    timeout: float = 600.0,
) -> list[StepState]:
    """Collect one GRPO group: n attempts at a single task, as final states.

    The advantage a group produces is each attempt's reward against the group's
    own mean, so the attempts have to be at the same task and they have to be
    able to differ. If every reward comes back identical the policy is sampling
    greedily and the group carries no signal — check the server's temperature
    before looking anywhere else.

    :func:`group_rollouts` returns the same group with every turn kept, which
    is what a trainer needs to compute a loss.
    """
    rollouts = group_rollouts(
        base_url, task, n, complete,
        concurrency=concurrency, reward_profile=reward_profile, timeout=timeout,
    )
    return [rollout.final for rollout in rollouts]


def lockstep_rollouts(
    base_url: str,
    tasks: Sequence[Task | str],
    complete_batch: BatchCompleter,
    *,
    reward_profile: str | None = None,
    timeout: float = 600.0,
    retries: int = 1,
    max_turns: int = 32,
    wave: int | None = None,
) -> list[Rollout]:
    """Drive many episodes at once, asking for their completions in batches.

    A trainer that generates in batches wants every open episode's observation
    at the same time. The catch is the pool: an episode holds its world until
    it finishes, and a reset beyond the pool blocks until one does — so opening
    a whole batch before answering any of it deadlocks the moment the batch is
    larger than the pool. This works in waves of at most ``wave`` episodes
    (default: the server's pool), answers each wave's open observations in one
    ``complete_batch`` call per round, and returns rollouts in the order the
    tasks were given.

    An episode lost to a retryable error is queued again for a later wave, up
    to ``retries`` times.
    """
    env = StepEnvironment(base_url, timeout=timeout)
    size = max(1, wave or env.pool_size())
    results: list[Rollout | None] = [None] * len(tasks)
    tries = [0] * len(tasks)
    pending = list(range(len(tasks)))

    with ThreadPoolExecutor(max_workers=size) as pool:
        while pending:
            current, pending = pending[:size], pending[size:]
            states: dict[int, StepState] = {}
            turns: dict[int, list[Turn]] = {index: [] for index in current}
            failed: list[int] = []

            def reset(index: int) -> tuple[int, StepState | BaseException]:
                try:
                    return index, env.reset(tasks[index], reward_profile=reward_profile)
                except RETRYABLE as error:
                    return index, error

            for index, outcome in pool.map(reset, current):
                if isinstance(outcome, BaseException):
                    failed.append(index)
                else:
                    states[index] = outcome

            try:
                while True:
                    active = [index for index in current if index in states and not states[index].done]
                    if not active:
                        break
                    for index in active:
                        if len(turns[index]) >= max_turns:
                            raise StepError(
                                f"episode {states[index].episode_id} asked for more than {max_turns} completions")
                    answers = [Completion.coerce(answer)
                               for answer in complete_batch([states[index] for index in active])]
                    if len(answers) != len(active):
                        raise StepError(
                            f"the batch completer answered {len(answers)} of {len(active)} observations")
                    for index, answer in zip(active, answers):
                        turns[index].append(_turn(len(turns[index]), states[index], answer))

                    def advance(item: tuple[int, Completion]) -> tuple[int, StepState | BaseException]:
                        index, answer = item
                        try:
                            return index, env.step(
                                states[index].episode_id, answer.text,
                                prompt_tokens=answer.prompt_tokens, completion_tokens=answer.completion_tokens)
                        except RETRYABLE as error:
                            return index, error

                    for index, outcome in pool.map(advance, list(zip(active, answers))):
                        if isinstance(outcome, BaseException):
                            failed.append(index)
                            del states[index]
                        else:
                            states[index] = outcome
            except BaseException:
                for index, state in states.items():
                    if not state.done:
                        env.abandon(state.episode_id)
                raise

            for index, state in states.items():
                results[index] = Rollout(
                    task=_task_name(tasks[index]), episode_id=state.episode_id,
                    turns=turns[index], final=state, attempts=tries[index] + 1)
            for index in failed:
                tries[index] += 1
                if tries[index] > retries:
                    raise StepError(f"task {_task_name(tasks[index])!r} lost its episode {tries[index]} time(s)")
                pending.append(index)

    return [result for result in results if result is not None]


def group_advantages(group: Sequence[Any]) -> list[float]:
    """Each attempt's reward relative to the group's mean.

    This is the whole reason a group is the unit: with no baseline model to
    compare against, the other attempts at the same question are the baseline.
    An all-identical group yields all zeros, which is correct and also a signal
    that nothing was learned from it. Accepts final states or rollouts.
    """
    if not group:
        return []
    mean = sum(item.reward for item in group) / len(group)
    return [item.reward - mean for item in group]
