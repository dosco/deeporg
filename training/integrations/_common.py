"""Small pieces every adapter needs, with no engine imports."""

from __future__ import annotations

from typing import Any, Callable, Sequence

from graphjin_env import TRAINED_STAGES, StepState


def chat_prompt_ids(tokenizer: Any, messages: Sequence[dict[str, Any]]) -> list[int]:
    """The token ids a chat model is given for ``messages``, generation prompt included.

    Recent tokenizers return a mapping from ``apply_chat_template`` where older
    ones return a list; this accepts both so the ids are always the ones the
    model is about to condition on.
    """
    rendered = tokenizer.apply_chat_template(
        [{"role": m.get("role", "user"), "content": m.get("content", "")} for m in messages],
        add_generation_prompt=True, tokenize=True,
    )
    if hasattr(rendered, "get") and not isinstance(rendered, list):
        rendered = rendered["input_ids"]
    if rendered and isinstance(rendered[0], list):
        rendered = rendered[0]
    return [int(token) for token in rendered]


def split_stages(
    states: Sequence[StepState],
    policy: Callable[[list[StepState]], list[Any]],
    support: Callable[[list[StepState]], list[Any]] | None,
) -> list[Any]:
    """Answer a batch, sending stages nobody is training to ``support`` when given.

    Without a support model the policy answers every stage, and the turns it
    takes for the distiller and responder are recorded as untrained.
    """
    if support is None:
        return policy(list(states))
    trained = [index for index, state in enumerate(states) if state.stage in TRAINED_STAGES]
    other = [index for index, state in enumerate(states) if state.stage not in TRAINED_STAGES]
    answers: list[Any] = [None] * len(states)
    if trained:
        for index, answer in zip(trained, policy([states[i] for i in trained])):
            answers[index] = answer
    if other:
        for index, answer in zip(other, support([states[i] for i in other])):
            answers[index] = answer
    return answers
