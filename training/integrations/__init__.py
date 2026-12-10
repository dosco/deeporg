"""Adapters that connect a DeepORG environment to particular training engines.

Each is a thin layer over ``axllm.train``'s adapter for the same engine:
``deeporg env serve --step`` speaks ax-step/1, so Ax drives it like any remote
agent. Installed as ``graphjin_env_integrations`` with an extra per engine::

    pip install -e 'training[trl]'      # Hugging Face TRL: SFT and GRPO
    pip install -e 'training[verl]'     # verl: a multi-turn agent loop
    pip install -e 'training[tinker]'   # Tinker (Thinking Machines): SFT and RL

What the layers add is what DeepORG needs and Ax does not do yet: the trained
stages taken from the server (executor and finalize), never more episodes open
than the server's capacity, an episode lost to 410, 504 or 503 run again, the
tokens each reply cost reported for the efficiency term, and the served tasks
as examples. Serve the step environment with ``--support-model`` so the
distiller and responder are answered server-side.
"""
