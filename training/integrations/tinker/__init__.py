"""Tinker (Thinking Machines) integration through the Tinker cookbook.

``pip install -e 'training[tinker]'``. RL: ``env.py`` and ``dataset.py``, run by
``train_rl.py``. SFT: ``train_sft.py``. Scoring a model on a served side:
``evaluate.py``. A Tinker model as the server's support model:
``support_server.py``. All of them spend Tinker credits unless the model is
a free one.
"""

from .dataset import DeepORGDataset, DeepORGDatasetBuilder
from .env import DeepORGEnv, DeepORGGroupBuilder, DeepORGMessageEnv, group_builder, reply_text

__all__ = ["DeepORGDataset", "DeepORGDatasetBuilder", "DeepORGEnv", "DeepORGGroupBuilder", "DeepORGMessageEnv",
           "group_builder", "reply_text"]
