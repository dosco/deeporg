"""The served tasks as a Tinker cookbook ``RLDataset``."""

from __future__ import annotations

import math
from collections.abc import Sequence

import chz
from tinker_cookbook import renderers
from tinker_cookbook.rl import types
from tinker_cookbook.tokenizer_utils import get_tokenizer

from graphjin_env import Environment, Task

from .env import DeepORGGroupBuilder, decided_at_reset


class DeepORGDataset(types.RLDataset):
    """Batches of ``groups_per_batch`` tasks, each played ``group_size`` times."""

    def __init__(self, env_url: str, tasks: Sequence[Task], *, groups_per_batch: int, group_size: int,
                 renderer: renderers.Renderer, epochs: int = 1, reward_profile: str | None = None,
                 max_turns: int = 16, retries: int = 1, max_trajectory_tokens: int | None = None):
        if groups_per_batch <= 0 or group_size <= 0 or epochs <= 0:
            raise ValueError("groups_per_batch, group_size and epochs must be positive")
        if not tasks:
            raise ValueError(f"{env_url} serves no tasks")
        self.env_url = env_url
        self.tasks = tuple(tasks)
        self.groups_per_batch = groups_per_batch
        self.group_size = group_size
        self.renderer = renderer
        self.epochs = epochs
        self.reward_profile = reward_profile
        self.max_turns = max_turns
        self.retries = retries
        self.max_trajectory_tokens = max_trajectory_tokens

    def __len__(self) -> int:
        return self.epochs * math.ceil(len(self.tasks) / self.groups_per_batch)

    def get_batch(self, index: int) -> Sequence[DeepORGGroupBuilder]:
        if not 0 <= index < len(self):
            raise IndexError(f"batch index {index} outside [0, {len(self)})")
        per_epoch = math.ceil(len(self.tasks) / self.groups_per_batch)
        start = (index % per_epoch) * self.groups_per_batch
        # A task the server decided at reset has no turn to train; once one
        # reset has shown it, later epochs leave it out instead of spending a
        # group on it again.
        return [
            DeepORGGroupBuilder(
                env_url=self.env_url, task=task.slug, category=task.category, group_size=self.group_size,
                renderer=self.renderer, reward_profile=self.reward_profile, max_turns=self.max_turns,
                retries=self.retries, max_trajectory_tokens=self.max_trajectory_tokens,
            )
            for task in self.tasks[start:start + self.groups_per_batch]
            if not decided_at_reset(self.env_url, task.slug)
        ]


@chz.chz
class DeepORGDatasetBuilder(types.RLDatasetBuilder):
    """Serializable config for :class:`DeepORGDataset`.

    ``env_url`` serves training tasks; ``test_env_url``, when given, serves the
    held-out side (``env serve --side test``) for the cookbook's evaluations.
    """

    env_url: str
    model_name_for_tokenizer: str
    renderer_name: str
    groups_per_batch: int = 8
    group_size: int = 8
    epochs: int = 1
    tasks: int = 0
    test_env_url: str | None = None
    test_group_size: int = 4
    reward_profile: str | None = None
    max_turns: int = 16
    retries: int = 1
    max_trajectory_tokens: int | None = None

    async def __call__(self) -> tuple[DeepORGDataset, DeepORGDataset | None]:
        renderer = renderers.get_renderer(self.renderer_name, tokenizer=get_tokenizer(self.model_name_for_tokenizer))

        def build(url: str, group_size: int, epochs: int) -> DeepORGDataset:
            served = Environment(url).tasks()
            if self.tasks:
                served = served[: self.tasks]
            return DeepORGDataset(
                url, served, groups_per_batch=self.groups_per_batch, group_size=group_size, renderer=renderer,
                epochs=epochs, reward_profile=self.reward_profile, max_turns=self.max_turns, retries=self.retries,
                max_trajectory_tokens=self.max_trajectory_tokens,
            )

        train = build(self.env_url, self.group_size, self.epochs)
        test = build(self.test_env_url, self.test_group_size, 1) if self.test_env_url else None
        return train, test
