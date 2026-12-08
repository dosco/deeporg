"""Write a verl dataset of DeepORG tasks.

verl reads parquet rows with a ``prompt`` (chat messages) and, for agent
loops, an ``agent_name``. A DeepORG row names its task in ``extra_info.slug``;
the agent loop asks the server for the real prompt, so the file never carries
a copy that could drift from what the environment renders.

    python3 -m graphjin_env_integrations.verl.dataset --env http://127.0.0.1:8090 --out train.parquet
"""

from __future__ import annotations

import argparse
from typing import Any

from graphjin_env import Environment


def task_rows(env_url: str, *, limit: int | None = None, agent_name: str = "deeporg") -> list[dict[str, Any]]:
    tasks = Environment(env_url).tasks()
    if limit:
        tasks = tasks[:limit]
    return [{
        "data_source": "deeporg",
        "agent_name": agent_name,
        "prompt": [{"role": "user", "content": task.slug}],
        "ability": task.category or "data",
        # Unused: the agent loop returns the environment's graded reward.
        "reward_model": {"style": "rule", "ground_truth": ""},
        "extra_info": {"slug": task.slug, "task_id": task.task_id, "index": index},
    } for index, task in enumerate(tasks)]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--env", default="http://127.0.0.1:8090")
    parser.add_argument("--out", required=True)
    parser.add_argument("--tasks", type=int, default=0)
    args = parser.parse_args()

    import pandas

    rows = task_rows(args.env, limit=args.tasks or None)
    pandas.DataFrame(rows).to_parquet(args.out)
    print(f"wrote {len(rows)} tasks to {args.out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
