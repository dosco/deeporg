"""Client for a DeepORG environment server.

DeepORG ships the environment; this package is what a training or evaluation
loop uses to drive it. There is deliberately no trainer here: the loop, the
optimizer and the GPUs stay on your side.

Step-driven training goes through ``axllm.train``: ``deeporg env serve --step``
speaks ax-step/1, so ``axllm.train.remote.RemoteAgent`` (``step_agent`` here)
drives it, and Ax's TRL, verl and Tinker adapters train on it. This package
keeps what is DeepORG's own: the episode client for ``env serve`` without
``--step`` (``Environment``), the served tasks as examples, the executor's
reply rules, and shims for the gaps in the Ax API (``graphjin_env.deeporg``).
"""

from axllm.train import (
    Completion,
    Episode as StepEpisode,
    Group,
    Observation,
    Run,
    Turn,
    group_advantages,
    lockstep_rollouts,
    rollout,
    rollout_groups,
    sft_records,
    training_sequence,
)
from axllm.train.remote import EpisodeGone, EpisodeTimeout, NoCapacity, NothingAwaiting, RemoteAgent, StepError

from .client import Environment, Episode, Task
from .deeporg import grade, step_agent, task_examples, train_stages
from .reply import (
    TRAINED_STAGES,
    check_reply,
    executor_reply,
    output_schema,
    program_from_reply,
    reply_contract,
    reply_from_call,
)

# Errors after which the attempt can simply be run again.
RETRYABLE = (EpisodeGone, EpisodeTimeout, NoCapacity)

__all__ = [
    "Environment",
    "Episode",
    "Task",
    "StepEpisode",
    "RemoteAgent",
    "StepError",
    "EpisodeGone",
    "EpisodeTimeout",
    "NoCapacity",
    "NothingAwaiting",
    "RETRYABLE",
    "Completion",
    "Observation",
    "Turn",
    "Run",
    "Group",
    "TRAINED_STAGES",
    "rollout",
    "rollout_groups",
    "lockstep_rollouts",
    "group_advantages",
    "sft_records",
    "training_sequence",
    "step_agent",
    "task_examples",
    "train_stages",
    "grade",
    "executor_reply",
    "program_from_reply",
    "check_reply",
    "output_schema",
    "reply_contract",
    "reply_from_call",
]
