"""Supervised fine-tuning on Tinker from ``sft_from_export.py`` records.

Each record is ``{"messages": [...]}``, which the cookbook's
``FromConversationFileBuilder`` reads as is. Only the last message is trained
(``TrainOnWhat.LAST_ASSISTANT_MESSAGE``): the prompt holds the executor's
few-shot examples as assistant messages, and training on every assistant
message would teach the examples instead of the reply.

    export TINKER_API_KEY=...
    python3 -m graphjin_env_integrations.tinker.train_sft file_path=sft.jsonl \\
      model_name=Qwen/Qwen3-8B log_path=./runs/deeporg-sft

This spends Tinker credits.
"""

from __future__ import annotations

import asyncio
import sys

import chz
from tinker_cookbook import cli_utils, model_info
from tinker_cookbook.renderers import TrainOnWhat
from tinker_cookbook.supervised import train
from tinker_cookbook.supervised.data import FromConversationFileBuilder
from tinker_cookbook.supervised.types import ChatDatasetBuilderCommonConfig

DEFAULT_MODEL_NAME = "Qwen/Qwen3-8B"


def dataset_builder(file_path: str, model_name: str, renderer_name: str, *, max_length: int = 32768,
                    batch_size: int = 32) -> FromConversationFileBuilder:
    return FromConversationFileBuilder(
        file_path=file_path,
        common_config=ChatDatasetBuilderCommonConfig(
            model_name_for_tokenizer=model_name, renderer_name=renderer_name, max_length=max_length,
            batch_size=batch_size, train_on_what=TrainOnWhat.LAST_ASSISTANT_MESSAGE,
        ),
    )


def main(argv: list[str]) -> int:
    model_name = cli_utils.model_name_from_argv(argv, default=DEFAULT_MODEL_NAME)
    file_path = next((item.split("=", 1)[1] for item in argv if item.startswith("file_path=")), None)
    if not file_path:
        raise SystemExit("file_path=<records.jsonl> is required")
    renderer_name = model_info.get_recommended_renderer_name(model_name)
    blueprint = chz.Blueprint(train.Config).apply({
        "log_path": cli_utils.runs_path("deeporg_sft"),
        "model_name": model_name,
        "recipe_name": "deeporg_sft",
        "renderer_name": renderer_name,
        "dataset_builder": dataset_builder(file_path, model_name, renderer_name),
        "learning_rate": 2e-4,
        "lr_schedule": "linear",
        "num_epochs": 1,
        "eval_every": 0,
    })
    blueprint.make_from_argv([item for item in argv if not item.startswith("file_path=")])
    config = blueprint.make()
    cli_utils.check_log_dir(config.log_path, behavior_if_exists="ask")
    asyncio.run(train.main(config))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
