"""Supervised fine-tuning on Tinker from ``sft_from_export.py`` records.

Each record is ``{"messages": [...]}``, which the cookbook's
``FromConversationFileBuilder`` reads as is. Only the last message is trained
(``TrainOnWhat.LAST_ASSISTANT_MESSAGE``): the prompt holds the executor's
few-shot examples as assistant messages, and training on every assistant
message would teach the examples instead of the reply.

    export TINKER_API_KEY=...
    python3 -m graphjin_env_integrations.tinker.train_sft file_path=sft.jsonl \\
      model_name=Qwen/Qwen3-8B log_path=./runs/deeporg-sft batch_size=8

``batch_size`` (default 32) is the number of records per step; the cookbook
drops a partial last batch, so a file needs at least one full batch.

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


# Arguments this script reads itself; the rest go to the cookbook's train.Config.
OWN_ARGS = ("file_path=", "batch_size=", "max_length=")


def _own_arg(argv: list[str], name: str) -> str | None:
    return next((item.split("=", 1)[1] for item in argv if item.startswith(name + "=")), None)


def count_records(file_path: str) -> int:
    with open(file_path, encoding="utf-8") as handle:
        return sum(1 for line in handle if line.strip())


def main(argv: list[str]) -> int:
    model_name = cli_utils.model_name_from_argv(argv, default=DEFAULT_MODEL_NAME)
    file_path = _own_arg(argv, "file_path")
    if not file_path:
        raise SystemExit("file_path=<records.jsonl> is required")
    batch_size = int(_own_arg(argv, "batch_size") or 32)
    max_length = int(_own_arg(argv, "max_length") or 32768)
    # The cookbook drops a partial last batch, so a file smaller than one batch
    # would start a paid session that trains nothing.
    records = count_records(file_path)
    if records < batch_size:
        raise SystemExit(f"{file_path} has {records} records, fewer than batch_size={batch_size}: "
                         f"nothing would be trained. Pass batch_size={records} or less.")
    renderer_name = model_info.get_recommended_renderer_name(model_name)
    blueprint = chz.Blueprint(train.Config).apply({
        "log_path": cli_utils.runs_path("deeporg_sft"),
        "model_name": model_name,
        "recipe_name": "deeporg_sft",
        "renderer_name": renderer_name,
        "dataset_builder": dataset_builder(file_path, model_name, renderer_name, max_length=max_length,
                                           batch_size=batch_size),
        "learning_rate": 2e-4,
        "lr_schedule": "linear",
        "num_epochs": 1,
        "eval_every": 0,
    })
    blueprint.make_from_argv([item for item in argv if not item.startswith(OWN_ARGS)])
    config = blueprint.make()
    cli_utils.check_log_dir(config.log_path, behavior_if_exists="ask")
    asyncio.run(train.main(config))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
