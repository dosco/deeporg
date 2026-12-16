"""Training against a DeepORG environment server, through ``axllm.train``.

DeepORG ships the environment; this package is what a training or evaluation
loop uses to drive it. There is deliberately no trainer here: the loop, the
optimizer and the GPUs stay on your side.

``deeporg env serve --step`` speaks ax-step/1, so ``axllm.train.remote.RemoteAgent``
(``step_agent`` here) drives it, and Ax's TRL, verl and Tinker adapters train on
it. This package keeps what is DeepORG's own: the served tasks as examples, the
server's grade, and the executor's reply rules.
"""

from axllm.train import (
    Curriculum,
    group_report,
    compare_checkpoints,
    pass_rate_interval,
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
    training_sequence,
)
from axllm.train.remote import EpisodeGone, EpisodeTimeout, NoCapacity, NothingAwaiting, RemoteAgent, StepError

from .deeporg import grade, sft_records, step_agent, task_examples, train_stages
from .reply import (
    TRAINED_STAGES,
    executor_reply,
    program_from_reply,
)

# Errors after which the attempt can simply be run again.
RETRYABLE = (EpisodeGone, EpisodeTimeout, NoCapacity)

__all__ = [
    "StepEpisode",
    "RemoteAgent",
    "StepError",
    "EpisodeGone",
    "EpisodeTimeout",
    "NoCapacity",
    "NothingAwaiting",
    "RETRYABLE",
    "Curriculum",
    "group_report",
    "compare_checkpoints",
    "pass_rate_interval",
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
]
