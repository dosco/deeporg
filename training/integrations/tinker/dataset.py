"""The served tasks as a Tinker cookbook ``RLDataset``, on ``axllm.train.tinker``."""

from __future__ import annotations

from collections.abc import Sequence
from typing import Any

import chz
from axllm.train.tinker import AxDataset
from tinker_cookbook import renderers
from tinker_cookbook.rl import types
from tinker_cookbook.tokenizer_utils import get_tokenizer

from graphjin_env import step_agent, task_examples
from graphjin_env.deeporg import host_split

from .env import DeepORGGroupBuilder


class DeepORGDataset(AxDataset):
    """Batches of ``groups_per_batch`` tasks, each played ``group_size`` times.

    Ax's dataset, making DeepORG's group builder. Other keywords
    (``max_turns``, ``retries``, ``max_trajectory_tokens`` …) are its fields.
    """

    def __init__(self, env_url: str, examples: Sequence[dict], *, groups_per_batch: int, group_size: int,
                 renderer: renderers.Renderer, epochs: int = 1, candidate: str | None = None,
                 **options: Any):
        if not examples:
            raise ValueError(f"{env_url} serves no tasks")
        super().__init__(step_agent(env_url, candidate=candidate), examples, metric=None, support=None,
                         groups_per_batch=groups_per_batch, group_size=group_size, renderer=renderer,
                         epochs=epochs, group_builder_cls=DeepORGGroupBuilder, **options)


@chz.chz
class DeepORGDatasetBuilder(types.RLDatasetBuilder):
    """Serializable config for :class:`DeepORGDataset`.

    ``env_url`` serves training tasks; ``test_env_url``, when given, serves the
    held-out side (``env serve --side eval``) for the cookbook's evaluations.
    Ax's ``AxDatasetBuilder`` takes its examples from an import path; this one
    asks each server for the tasks it serves (``GET /step/examples``).
    """

    env_url: str
    model_name_for_tokenizer: str
    renderer_name: str
    groups_per_batch: int = 8
    group_size: int = 8
    epochs: int = 1
    tasks: int = 0
    candidate: str | None = None
    test_env_url: str | None = None
    test_group_size: int = 4
    reward_profile: str | None = None
    max_turns: int = 16
    retries: int = 1
    max_trajectory_tokens: int | None = None

    async def __call__(self) -> tuple[DeepORGDataset, DeepORGDataset | None]:
        renderer = renderers.get_renderer(self.renderer_name, tokenizer=get_tokenizer(self.model_name_for_tokenizer))

        def build(url: str, group_size: int, epochs: int, *, held_out: bool = False) -> DeepORGDataset:
            if held_out:
                agent = step_agent(url)
                if host_split(agent) not in ("test", "eval"):
                    raise ValueError("evaluation requires a separate held-out host")
                examples = agent.examples()[:self.tasks or None]
            else:
                examples = task_examples(url, limit=self.tasks or None, reward_profile=self.reward_profile)
            return DeepORGDataset(
                url, examples, groups_per_batch=self.groups_per_batch, group_size=group_size, renderer=renderer,
                epochs=epochs, candidate=None if held_out else self.candidate, max_turns=self.max_turns, retries=self.retries,
                max_trajectory_tokens=self.max_trajectory_tokens,
            )

        train = build(self.env_url, self.group_size, self.epochs)
        test = build(self.test_env_url, self.test_group_size, 1, held_out=True) if self.test_env_url else None
        return train, test
