"""Supervised fine-tuning with TRL on records from ``sft_from_export.py``.

Each record is ``{"messages": [...]}`` whose last message is the reply the
policy must learn. The prompt also contains assistant-role messages — the
executor's few-shot examples — so training on "every assistant message" would
teach the examples. The records are therefore split into TRL's
prompt/completion form, where only the completion carries loss.

    python3 -m graphjin_env_integrations.trl.sft sft.jsonl --model Qwen/Qwen2.5-0.5B-Instruct --out ./sft-out
"""

from __future__ import annotations

import argparse
import json
from typing import Any

from datasets import Dataset

from graphjin_env import program_from_reply


def prompt_completion_rows(path: str) -> list[dict[str, Any]]:
    """Records as TRL prompt/completion rows, refusing any target the executor would refuse."""
    rows = []
    with open(path, encoding="utf-8") as handle:
        for number, line in enumerate(handle, 1):
            if not line.strip():
                continue
            record = json.loads(line)
            messages = record["messages"]
            target = messages[-1]
            if target.get("role") != "assistant":
                raise ValueError(f"record {number}: the last message is not the assistant's reply")
            if record.get("stage", "executor") in ("executor", "finalize") and program_from_reply(target["content"]) is None:
                raise ValueError(
                    f"record {number}: the target is not a reply the executor accepts — rebuild the "
                    "corpus with the current sft_from_export.py")
            rows.append({"prompt": messages[:-1], "completion": [target]})
    return rows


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

    dataset = Dataset.from_list(prompt_completion_rows(args.records))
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
