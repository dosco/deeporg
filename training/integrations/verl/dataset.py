"""Write a verl dataset of DeepORG tasks.

verl reads parquet rows with a ``prompt`` (chat messages) and, for agent
loops, an ``agent_name``. The rows are Ax's (``axllm.train.verl_data.example_rows``):
each carries the step server's example for one task (its id, slug and
category) in ``extra_info.example``, and the agent loop asks the server for the
real prompt, so the file never carries a copy that could drift from what the
environment renders.

    python3 -m graphjin_env_integrations.verl.dataset --env http://127.0.0.1:8090 --out train.parquet

Writing the file does not need verl: ``axllm.train.verl_data`` does not import
it, so the dataset can be made on a machine that only runs the step server.
"""

from __future__ import annotations

import argparse
from typing import Any

from axllm.train.verl_data import example_rows

from graphjin_env import task_examples


def task_rows(env_url: str, *, limit: int | None = None, agent_name: str = "deeporg",
              reward_profile: str | None = None) -> list[dict[str, Any]]:
    """The served tasks as verl rows (Ax's ``example_rows``), grouped by category."""
    return example_rows(task_examples(env_url, limit=limit, reward_profile=reward_profile),
                        agent_name=agent_name, data_source="deeporg",
                        ability=lambda example: example.get("category") or "data")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--env", default="http://127.0.0.1:8090", help="a step server (deeporg env serve --step)")
    parser.add_argument("--out", required=True)
    parser.add_argument("--tasks", type=int, default=0)
    parser.add_argument("--reward-profile", default=None)
    args = parser.parse_args()

    import pandas

    rows = task_rows(args.env, limit=args.tasks or None, reward_profile=args.reward_profile)
    pandas.DataFrame(rows).to_parquet(args.out)
    print(f"wrote {len(rows)} tasks to {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
