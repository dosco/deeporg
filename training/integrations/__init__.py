"""Adapters that connect a DeepORG environment to particular training engines.

Installed as ``graphjin_env_integrations`` with an extra per engine, so the base
``graphjin_env`` client keeps its promise of no dependencies::

    pip install -e 'training[trl]'      # Hugging Face TRL: SFT and GRPO
    pip install -e 'training[verl]'     # verl: a multi-turn agent loop
    pip install -e 'training[tinker]'   # Tinker (Thinking Machines): SFT and RL

Every adapter handles the same four things the environment asks of a trainer:

* one reward covers every turn of an episode, so each trained turn gets the
  episode's advantage;
* only the executor (and its closing finalize call) is trained — serve the
  step environment with ``--support-model`` so the distiller and responder are
  answered by a fixed model, or the policy answers them untrained;
* never more episodes open than the server's ``--pool``, or resets block;
* an episode lost to 410, 504 or 503 is run again; a 409 is a bug in the loop.
"""

from ._common import chat_prompt_ids, split_stages

__all__ = ["chat_prompt_ids", "split_stages"]
