"""Client for a GraphJin environment server.

GraphJin ships the environment; this package is the thin client a training or
evaluation loop uses to drive it. There is deliberately no trainer here: the
loop, the optimizer and the GPUs stay on your side. Adapters for particular
training engines live in ``graphjin_env_integrations`` and are installed with
the matching extra (``pip install -e 'training[trl]'``).
"""

from .client import Environment, Episode, Task
from .reply import (
    TRAINED_STAGES,
    check_reply,
    executor_reply,
    output_schema,
    program_from_reply,
    reply_contract,
    reply_from_call,
)
from .sequence import TrainingSequence, training_sequence
from .step import (
    RETRYABLE,
    Completion,
    EpisodeGone,
    EpisodeTimeout,
    NothingAwaiting,
    Rollout,
    StepEnvironment,
    StepError,
    StepState,
    Turn,
    WorldUnavailable,
    group_advantages,
    group_rollout,
    group_rollouts,
    lockstep_rollouts,
    pool_slots,
    rollout_episode,
    run_episode,
)

__all__ = [
    "Environment",
    "Episode",
    "Task",
    "StepEnvironment",
    "StepState",
    "StepError",
    "EpisodeGone",
    "EpisodeTimeout",
    "NothingAwaiting",
    "WorldUnavailable",
    "RETRYABLE",
    "Completion",
    "Turn",
    "Rollout",
    "TrainingSequence",
    "TRAINED_STAGES",
    "run_episode",
    "rollout_episode",
    "group_rollout",
    "group_rollouts",
    "lockstep_rollouts",
    "pool_slots",
    "group_advantages",
    "training_sequence",
    "executor_reply",
    "program_from_reply",
    "check_reply",
    "output_schema",
    "reply_contract",
    "reply_from_call",
]
