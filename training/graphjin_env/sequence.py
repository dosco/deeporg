"""Turning an episode's turns into the one sequence a trainer trains on.

Several training engines — TRL's GRPOTrainer and verl's agent loop among them —
want one token sequence per rollout: a prompt, then a completion in which the
policy's own tokens are marked trainable and anything the environment inserted
is masked out. That layout is exact only when each turn's prompt *extends* the
sequence so far: the earlier prompt, the policy's reply, then new text.

A DeepORG episode is not built that way. Each executor turn is rendered afresh —
the action log and live state are rewritten into the last user message — so
turn two does not begin with turn one. Laying the turns end to end anyway would
train turn two's reply in a context it was never sampled in. The one exception
is a parse retry: when a reply is refused, the next prompt is the previous one
plus the refused reply plus a correction, which does extend it.

So this keeps exactly what is exact. The sequence starts at the episode's first
trained turn and grows by each later turn whose prompt tokens extend it, with
the inserted tokens masked. It stops at the first turn that does not extend it.
Those turns were still played by the policy and still count towards the one
reward the episode earns; they are just not trained through this layout. The
coverage is reported so a trainer can see how much of its data that is.

Engines that accept several sequences per rollout (Tinker splits a trajectory
wherever an observation stops extending the last one) train every turn and do
not need this.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Sequence

from .step import Turn


@dataclass
class TrainingSequence:
    prompt_ids: list[int]
    completion_ids: list[int]
    # 1 for tokens the policy sampled, 0 for tokens the environment inserted.
    completion_mask: list[int]
    # Aligned with completion_ids; 0.0 where the environment inserted a token.
    # None when the policy did not report log-probabilities.
    logprobs: list[float] | None
    turns_used: int
    turns_trained: int

    @property
    def coverage(self) -> float:
        """The share of the episode's trained-stage turns this sequence carries."""
        return self.turns_used / self.turns_trained if self.turns_trained else 0.0


def training_sequence(turns: Sequence[Turn], *, max_completion_tokens: int | None = None) -> TrainingSequence | None:
    """The trainable sequence an episode's turns support, or None if it has none.

    Every trained-stage turn must carry ``prompt_ids`` and ``completion_ids`` —
    the tokens the policy was actually given and actually sampled. A turn
    without them was answered by something that did not report tokens, and
    rebuilding them by tokenizing the text again can disagree with what was
    sampled, so it is refused rather than guessed.
    """
    trained = [turn for turn in turns if turn.trained]
    if not trained:
        return None
    for turn in trained:
        if turn.prompt_ids is None or turn.completion_ids is None:
            raise ValueError(
                f"turn {turn.index} ({turn.stage}) has no token ids: the policy has to return the "
                "prompt and completion ids it used (graphjin_env.Completion) for this layout")

    first = trained[0]
    prompt_ids = list(first.prompt_ids)
    completion_ids = list(first.completion_ids)
    mask = [1] * len(completion_ids)
    with_logprobs = first.logprobs is not None
    logprobs = list(first.logprobs) if with_logprobs else []
    if with_logprobs and len(logprobs) != len(completion_ids):
        raise ValueError(f"turn {first.index} has {len(logprobs)} logprobs for {len(completion_ids)} tokens")
    sequence = prompt_ids + completion_ids
    used = 1

    for turn in trained[1:]:
        ids = list(turn.prompt_ids)
        if len(ids) < len(sequence) or ids[: len(sequence)] != sequence:
            break
        inserted = ids[len(sequence):]
        added = len(inserted) + len(turn.completion_ids)
        if max_completion_tokens is not None and len(completion_ids) + added > max_completion_tokens:
            break
        if with_logprobs and (turn.logprobs is None or len(turn.logprobs) != len(turn.completion_ids)):
            break
        completion_ids += inserted + list(turn.completion_ids)
        mask += [0] * len(inserted) + [1] * len(turn.completion_ids)
        if with_logprobs:
            logprobs += [0.0] * len(inserted) + list(turn.logprobs or [])
        sequence = ids + list(turn.completion_ids)
        used += 1

    if max_completion_tokens is not None and len(completion_ids) > max_completion_tokens:
        completion_ids = completion_ids[:max_completion_tokens]
        mask = mask[:max_completion_tokens]
        logprobs = logprobs[:max_completion_tokens]

    return TrainingSequence(
        prompt_ids=prompt_ids,
        completion_ids=completion_ids,
        completion_mask=mask,
        logprobs=logprobs if with_logprobs else None,
        turns_used=used,
        turns_trained=len(trained),
    )
