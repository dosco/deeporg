"""Supervised fine-tuning with TRL on records from ``sft_from_export.py``.

Each record is ``{"messages": [...]}`` whose last message is the reply the
policy must learn. The prompt also contains assistant-role messages — the
executor's few-shot examples — so training on "every assistant message" would
teach the examples. Ax's ``axllm.train.trl.sft_dataset`` therefore splits
each record into TRL's prompt/completion form, where only the completion
carries loss; this module adds the check that every executor target is a
reply the executor accepts.

    python3 -m graphjin_env_integrations.trl.sft sft.jsonl --model Qwen/Qwen2.5-0.5B-Instruct --out ./sft-out
"""

from __future__ import annotations

import argparse
import json
from typing import Any

from axllm.train.trl import sft_dataset

from graphjin_env import program_from_reply


def load_records(path: str) -> list[dict[str, Any]]:
    """The records in ``path``, refusing an executor target the executor would refuse.

    Ax's :func:`~axllm.train.trl.sft_dataset` splits each record before its
    last message, so only the reply carries loss.
    """
    records = []
    with open(path, encoding="utf-8") as handle:
        for number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            record = json.loads(line)
            target = (record.get("messages") or [{}])[-1]
            if (record.get("stage", "executor") in ("executor", "finalize")
                    and program_from_reply(str(target.get("content", ""))) is None):
                raise ValueError(
                    f"record {number}: the target is not a reply the executor accepts — rebuild the "
                    "corpus with the current sft_from_export.py")
            records.append(record)
    return records


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("records")
    parser.add_argument("--model", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--epochs", type=float, default=1.0)
    parser.add_argument("--max-steps", type=int, default=-1)
    parser.add_argument("--learning-rate", type=float, default=1e-5)
    parser.add_argument("--max-length", type=int, default=16384)
    parser.add_argument("--batch-size", type=int, default=1)
    parser.add_argument("--lora", action="store_true", help="train a LoRA adapter instead of every weight")
    args = parser.parse_args()

    from trl import SFTConfig, SFTTrainer

    dataset = sft_dataset(load_records(args.records))
    peft_config = None
    if args.lora:
        from peft import LoraConfig

        peft_config = LoraConfig(r=16, lora_alpha=32, target_modules="all-linear", task_type="CAUSAL_LM")
    trainer = SFTTrainer(
        model=args.model,
        train_dataset=dataset,
        peft_config=peft_config,
        args=SFTConfig(
            output_dir=args.out, num_train_epochs=args.epochs, max_steps=args.max_steps,
            learning_rate=args.learning_rate, max_length=args.max_length,
            per_device_train_batch_size=args.batch_size, completion_only_loss=True,
            logging_steps=1, save_strategy="no", report_to="none",
        ),
    )
    trainer.train()
    trainer.save_model(args.out)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
