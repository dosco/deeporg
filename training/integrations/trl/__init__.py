"""Hugging Face TRL: SFT on exported records, GRPO through the step server.

``pip install -e 'training[trl]'``. See ``grpo.py`` and ``sft.py``.
"""

from .grpo import HFPolicy, deeporg_reward, make_rollout_func, task_dataset
from .sft import load_records

__all__ = ["HFPolicy", "deeporg_reward", "make_rollout_func", "task_dataset", "load_records"]
