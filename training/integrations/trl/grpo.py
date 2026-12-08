"""GRPO with Hugging Face TRL against ``deeporg env serve --step``.

TRL's ``GRPOTrainer`` takes a ``rollout_func``: given the prompts for a batch,
it returns token ids, log-probabilities and anything else the reward functions
should see. This module builds one that plays every prompt as a DeepORG
episode — the trainer's own model answers each observation the step server
parks — and reports the episode's graded reward as the reward.

What TRL expects and what an episode is do not line up exactly, and the gap is
handled rather than hidden:

* TRL trains one sequence per rollout. An executor turn is rendered afresh
  rather than appended to the last one, so only the first trained turn — plus
  any parse retries, which do extend it — forms an exact sequence. Later turns
  are played by the policy and count towards the reward but are not trained
  (``graphjin_env.sequence``). The share that was trained is logged as
  ``deeporg/turn_coverage``.
* The first executor prompt of a task is the same for every attempt, which is
  exactly the "same prompt, several completions" GRPO compares within a group.
* Episodes run in waves of at most the server's pool, generating each wave's
  open observations in one batch (``graphjin_env.lockstep_rollouts``).

Usage::

    from trl import GRPOConfig, GRPOTrainer
    from graphjin_env_integrations.trl import deeporg_reward, make_rollout_func, task_dataset

    trainer = GRPOTrainer(
        model=model_id,
        reward_funcs=deeporg_reward,
        args=GRPOConfig(num_generations=8, max_completion_length=1024, temperature=0.8, ...),
        train_dataset=task_dataset("http://127.0.0.1:8090"),
        rollout_func=make_rollout_func("http://127.0.0.1:8090"),
    )
"""

from __future__ import annotations

import statistics
from typing import Any, Callable

import torch
from datasets import Dataset

from graphjin_env import Completion, Environment, StepState, lockstep_rollouts, training_sequence

from .._common import chat_prompt_ids, split_stages


def task_dataset(env_url: str, *, limit: int | None = None) -> Dataset:
    """The served tasks as a dataset TRL can sample prompts from.

    The ``prompt`` is the task's slug: the rollout function resolves it on the
    server, which renders the real prompt itself, so the dataset never carries
    a copy of a prompt that could drift from what the environment asks.
    """
    tasks = Environment(env_url).tasks()
    if limit:
        tasks = tasks[:limit]
    return Dataset.from_list([{"prompt": task.slug, "category": task.category} for task in tasks])


class HFPolicy:
    """Answers observations by sampling from a Hugging Face model, keeping its tokens.

    The completion ids are the ones sampled and the prompt ids the ones the
    model conditioned on, so the trainer computes its loss over exactly what
    happened rather than over a re-tokenization of the text.
    """

    def __init__(self, model: Any, tokenizer: Any, *, temperature: float = 1.0, top_p: float = 1.0,
                 max_new_tokens: int = 1024, batch_size: int = 4):
        self.model = model
        self.tokenizer = tokenizer
        self.temperature = temperature
        self.top_p = top_p
        self.max_new_tokens = max_new_tokens
        self.batch_size = max(1, batch_size)

    @staticmethod
    def from_trainer(trainer: Any) -> "HFPolicy":
        args = trainer.args
        return HFPolicy(
            trainer.model, trainer.processing_class,
            temperature=args.temperature or 1.0, top_p=args.top_p or 1.0,
            max_new_tokens=args.max_completion_length,
            batch_size=args.per_device_train_batch_size,
        )

    def __call__(self, states: list[StepState]) -> list[Completion]:
        out: list[Completion] = []
        for start in range(0, len(states), self.batch_size):
            out.extend(self._generate(states[start:start + self.batch_size]))
        return out

    @torch.no_grad()
    def _generate(self, states: list[StepState]) -> list[Completion]:
        tokenizer = self.tokenizer
        prompts = [chat_prompt_ids(tokenizer, state.messages) for state in states]
        width = max(len(ids) for ids in prompts)
        pad = tokenizer.pad_token_id if tokenizer.pad_token_id is not None else tokenizer.eos_token_id
        device = next(self.model.parameters()).device
        input_ids = torch.tensor([[pad] * (width - len(ids)) + ids for ids in prompts], device=device)
        attention = torch.tensor([[0] * (width - len(ids)) + [1] * len(ids) for ids in prompts], device=device)
        was_training = self.model.training
        self.model.eval()
        try:
            output = self.model.generate(
                input_ids=input_ids, attention_mask=attention,
                do_sample=True, temperature=self.temperature, top_p=self.top_p,
                max_new_tokens=self.max_new_tokens, pad_token_id=pad,
                return_dict_in_generate=True, output_scores=True,
            )
            scores = self.model.compute_transition_scores(output.sequences, output.scores, normalize_logits=True)
        finally:
            if was_training:
                self.model.train()
        eos = set(_eos_ids(tokenizer))
        completions = []
        for row, prompt_ids in enumerate(prompts):
            generated = output.sequences[row, width:].tolist()
            logprobs = scores[row].tolist()
            ids: list[int] = []
            for token in generated:
                ids.append(token)
                if token in eos:
                    break
            completions.append(Completion(
                text=tokenizer.decode(ids, skip_special_tokens=True),
                prompt_tokens=len(prompt_ids), completion_tokens=len(ids),
                prompt_ids=prompt_ids, completion_ids=ids, logprobs=[float(x) for x in logprobs[: len(ids)]],
            ))
        return completions


def _eos_ids(tokenizer: Any) -> list[int]:
    ids = tokenizer.eos_token_id
    return list(ids) if isinstance(ids, (list, tuple)) else [ids]


def make_rollout_func(
    env_url: str,
    *,
    reward_profile: str | None = None,
    max_turns: int = 16,
    retries: int = 1,
    policy: Callable[[Any], Callable[[list[StepState]], list[Completion]]] | None = None,
    support: Callable[[list[StepState]], list[Any]] | None = None,
) -> Callable[[list[Any], Any], dict[str, list]]:
    """Build a TRL ``rollout_func`` that plays each prompt as a graded episode.

    ``policy(trainer)`` returns the batch completer for the current weights; by
    default the trainer's own model samples (:class:`HFPolicy`). ``support``
    answers stages nobody is training when the server has no support model.

    TRL hands the function one prompt per completion it expects back — a task
    repeated ``num_generations`` times — so each prompt is one episode.
    """
    make_policy = policy or HFPolicy.from_trainer

    def rollout_func(prompts: list[Any], trainer: Any) -> dict[str, list]:
        tokenizer = trainer.processing_class
        sample = make_policy(trainer)
        tasks = [_task_of(prompt) for prompt in prompts]
        rollouts = lockstep_rollouts(
            env_url, tasks, lambda states: split_stages(states, sample, support),
            reward_profile=reward_profile, max_turns=max_turns, retries=retries,
        )
        limit = trainer.args.max_completion_length
        fallback = _eos_ids(tokenizer)[:1]
        out: dict[str, list] = {key: [] for key in (
            "prompt_ids", "completion_ids", "logprobs", "env_mask",
            "deeporg_reward", "deeporg_pass", "deeporg_turns", "deeporg_coverage")}
        for task, rollout in zip(tasks, rollouts):
            sequence = training_sequence(rollout.turns, max_completion_tokens=limit)
            if sequence is None:
                # No turn the policy is trained on — the episode still belongs to
                # its group, so it keeps its reward and contributes no gradient.
                out["prompt_ids"].append(tokenizer(task)["input_ids"] or fallback)
                out["completion_ids"].append(fallback)
                out["logprobs"].append([0.0])
                out["env_mask"].append([0])
                out["deeporg_coverage"].append(0.0)
            else:
                out["prompt_ids"].append(sequence.prompt_ids)
                out["completion_ids"].append(sequence.completion_ids)
                out["logprobs"].append(sequence.logprobs or [0.0] * len(sequence.completion_ids))
                out["env_mask"].append(sequence.completion_mask)
                out["deeporg_coverage"].append(sequence.coverage)
            out["deeporg_reward"].append(rollout.reward)
            out["deeporg_pass"].append(rollout.passed)
            out["deeporg_turns"].append(len(rollout.turns))
        log = getattr(trainer, "_metrics", None)
        if isinstance(log, dict) and "train" in log:
            log["train"]["deeporg/turn_coverage"].append(statistics.fmean(out["deeporg_coverage"]))
            log["train"]["deeporg/pass_rate"].append(statistics.fmean(map(float, out["deeporg_pass"])))
            log["train"]["deeporg/turns"].append(statistics.fmean(out["deeporg_turns"]))
        return out

    return rollout_func


def _task_of(prompt: Any) -> str:
    if isinstance(prompt, str):
        return prompt
    if isinstance(prompt, list) and prompt and isinstance(prompt[-1], dict):
        return str(prompt[-1].get("content", ""))
    raise ValueError(f"cannot read a task slug from prompt {prompt!r}")


def deeporg_reward(prompts: list[Any], completions: list[Any], deeporg_reward: list[float] | None = None,
                   **_: Any) -> list[float]:
    """The graded reward the environment gave each episode.

    The environment grades; this only passes its verdict to TRL, so the
    reward TRL optimizes is the same number the public benchmark reports.
    """
    if deeporg_reward is None:
        raise ValueError("deeporg_reward needs the rollout function from make_rollout_func")
    return [float(value) for value in deeporg_reward]
