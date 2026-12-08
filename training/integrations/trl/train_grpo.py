"""Run GRPO with TRL against a DeepORG step environment.

    deeporg env serve --suite public --split auto:0.8 --side train --pool 8 \\
      --step --support-model <a-small-fast-model>
    python3 -m graphjin_env_integrations.trl.train_grpo --env http://127.0.0.1:8090 \\
      --model <your-sft-checkpoint> --num-generations 8 --max-steps 200 --out ./grpo-out

Generation runs on the trainer's own model, so this needs no inference server.
A run that should be fast belongs on vLLM: TRL's ``use_vllm`` keeps weights in
sync for a custom ``rollout_func``, and ``--policy`` can be swapped for one that
samples through it.
"""

from __future__ import annotations

import argparse


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--env", default="http://127.0.0.1:8090")
    parser.add_argument("--model", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--num-generations", type=int, default=8)
    parser.add_argument("--batch-size", type=int, default=0, help="prompts per device step (default: one group)")
    parser.add_argument("--max-steps", type=int, default=100)
    parser.add_argument("--max-completion-length", type=int, default=1024)
    parser.add_argument("--temperature", type=float, default=0.8)
    parser.add_argument("--learning-rate", type=float, default=1e-6)
    parser.add_argument("--tasks", type=int, default=0, help="train on only the first N served tasks")
    parser.add_argument("--reward-profile", default=None)
    parser.add_argument("--max-turns", type=int, default=16)
    parser.add_argument("--lora", action="store_true")
    args = parser.parse_args()

    from trl import GRPOConfig, GRPOTrainer

    from . import deeporg_reward, make_rollout_func, task_dataset

    peft_config = None
    if args.lora:
        from peft import LoraConfig

        peft_config = LoraConfig(r=16, lora_alpha=32, target_modules="all-linear", task_type="CAUSAL_LM")
    trainer = GRPOTrainer(
        model=args.model,
        reward_funcs=deeporg_reward,
        train_dataset=task_dataset(args.env, limit=args.tasks or None),
        rollout_func=make_rollout_func(args.env, reward_profile=args.reward_profile, max_turns=args.max_turns),
        peft_config=peft_config,
        args=GRPOConfig(
            output_dir=args.out,
            num_generations=args.num_generations,
            per_device_train_batch_size=args.batch_size or args.num_generations,
            max_steps=args.max_steps,
            max_completion_length=args.max_completion_length,
            temperature=args.temperature,
            learning_rate=args.learning_rate,
            logging_steps=1,
            save_strategy="no",
            report_to="none",
        ),
    )
    trainer.train()
    trainer.save_model(args.out)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
