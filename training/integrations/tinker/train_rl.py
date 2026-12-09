"""RL on Tinker against a DeepORG step environment.

Tinker samples the policy and runs the optimizer; DeepORG plays and grades the
episodes. Start the environment with a support model so the stages nobody
trains are answered server-side::

    deeporg env serve --suite public --split auto:0.8 --side train --pool 8 \\
      --step --support-model <a-small-fast-model>
    export TINKER_API_KEY=...
    python3 -m graphjin_env_integrations.tinker.train_rl \\
      env_url=http://127.0.0.1:8090 model_name=Qwen/Qwen3-8B log_path=./runs/deeporg-rl

Any ``tinker_cookbook.rl.train.Config`` field can be set the same way
(``learning_rate=``, ``max_tokens=`` …), and the dataset's fields under
``dataset_builder.`` (``dataset_builder.group_size=4``,
``dataset_builder.groups_per_batch=2``, ``dataset_builder.tasks=8``,
``dataset_builder.max_turns=6``). For Inkling, use
its ``tml_v0`` renderer (the default the cookbook recommends for it).

This spends Tinker credits.
"""

from __future__ import annotations

import asyncio
import sys

import chz
from tinker_cookbook import cli_utils, model_info
from tinker_cookbook.rl import train

from .dataset import DeepORGDatasetBuilder

DEFAULT_MODEL_NAME = "Qwen/Qwen3-8B"


def build_config_blueprint(model_name: str = DEFAULT_MODEL_NAME, env_url: str = "http://127.0.0.1:8090",
                           test_env_url: str | None = None, group_size: int = 8,
                           groups_per_batch: int = 8) -> chz.Blueprint[train.Config]:
    renderer_name = model_info.get_recommended_renderer_name(model_name)
    # The builder goes in as a class with its fields as sub-parameters, not as
    # an instance: chz refuses ``dataset_builder.group_size=4`` on the command
    # line when the parameter already holds a built value.
    return chz.Blueprint(train.Config).apply({
        "model_name": model_name,
        "recipe_name": "deeporg_rl",
        "renderer_name": renderer_name,
        "log_path": cli_utils.runs_path("deeporg_rl"),
        "dataset_builder": DeepORGDatasetBuilder,
        "dataset_builder.env_url": env_url,
        "dataset_builder.test_env_url": test_env_url,
        "dataset_builder.model_name_for_tokenizer": model_name,
        "dataset_builder.renderer_name": renderer_name,
        "dataset_builder.group_size": group_size,
        "dataset_builder.groups_per_batch": groups_per_batch,
        "learning_rate": 4e-5,
        "max_tokens": 2048,
        "eval_every": 0,
    })


def _arg(argv: list[str], name: str, default: str | None) -> str | None:
    for item in argv:
        if item.startswith(name + "="):
            return item.split("=", 1)[1]
    return default


def main(argv: list[str]) -> int:
    model_name = cli_utils.model_name_from_argv(argv, default=DEFAULT_MODEL_NAME)
    env_url = _arg(argv, "env_url", "http://127.0.0.1:8090")
    test_env_url = _arg(argv, "test_env_url", None)
    rest = [item for item in argv if not item.startswith(("env_url=", "test_env_url="))]
    blueprint = build_config_blueprint(model_name, env_url or "http://127.0.0.1:8090", test_env_url)
    blueprint.make_from_argv(rest)
    config = blueprint.make()
    cli_utils.check_log_dir(config.log_path, behavior_if_exists="ask")
    asyncio.run(train.main(config))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
