"""What a reply to the executor has to look like, and how to tell.

The executor's action is a JavaScript program. Its reply carries the program
as a JSON object under ``javascriptCode``, which is what the training targets
here write. The rules are Ax's (``axllm.train.check_reply``), and they are
checked against a live ``deeporg env serve --step`` server
(``TestPythonReplyRulesMatchTheServer`` in ``cmd/eval_step_python_test.go``), so
a fake built on them refuses what the real server refuses:

=============================================  ========
reply                                          accepted
=============================================  ========
``{"javascriptCode": "..."}``                  yes
the same object pretty-printed or fenced       yes
the object with extra keys                     yes
``Javascript Code: <program>``                 yes
the bare program, fenced or not                yes
a JSON object without ``javascriptCode``       no
any other JSON value                           no
=============================================  ========

A refused reply is asked again with a correction appended, and scores nothing
for the turn.

The prompt around the reply is not fixed: the agent renders it for whichever
structured-output mechanism its model reports. Without a support model the
step server renders JSON-schema mode (``response_format``); with
``--support-model`` the executor follows the support model's provider, and an
OpenAI-compatible one renders function mode (an ``__axOutput`` function). The
reply above is accepted under both, but the prompt text differs, so a corpus
and the server it trains for should be rendered under the same contract.
:func:`reply_contract` says which one a prompt was rendered under.
"""

from __future__ import annotations

import json
from typing import Any

from axllm.train import check_reply as _ax_check_reply

# The stages a trainer answers. The distiller and responder are better served
# by a fixed support model (`env serve --step --support-model`); finalize is the
# executor's closing call when it runs out of steps, so it belongs to the policy.
TRAINED_STAGES = frozenset({"executor", "finalize"})

EXECUTOR_FIELD = "javascriptCode"
_OUTPUT_FUNCTION = "__axOutput"
_JSON_RULE = "Return one valid JSON object"
_EXECUTOR_CONTRACT = {"codeFieldName": EXECUTOR_FIELD, "codeFieldTitle": "Javascript Code"}

CONTRACT_JSON_SCHEMA = "json_schema"
CONTRACT_FUNCTION = "function"
CONTRACT_UNKNOWN = "unknown"


def executor_reply(program: str) -> str:
    """The reply that carries ``program``, in the shape the executor accepts."""
    return json.dumps({EXECUTOR_FIELD: program})


def program_from_reply(text: str) -> str | None:
    """The program an executor reply carries, or None if the stage would refuse it."""
    if not (text or "").strip():
        return None
    try:
        program = _ax_check_reply(_EXECUTOR_CONTRACT, text)
    except ValueError:
        return None
    return program if program.strip() else None


def reply_contract(
    messages: list[dict[str, Any]] | None = None,
    *,
    observation: dict[str, Any] | None = None,
) -> str:
    """Which structured-output contract a prompt was rendered under.

    Pass an exported record's messages, or a step observation. The answer is
    read from what the model was actually shown, never assumed.
    """
    if observation is not None:
        response_format = observation.get("response_format") or {}
        if isinstance(response_format, dict) and response_format.get("type") == "json_schema":
            return CONTRACT_JSON_SCHEMA
        for function in observation.get("functions") or []:
            if isinstance(function, dict) and function.get("name") == _OUTPUT_FUNCTION:
                return CONTRACT_FUNCTION
        messages = observation.get("messages")
    system = ""
    for message in messages or []:
        if message.get("role") == "system":
            system = message.get("content") or ""
            break
    if f"`{_OUTPUT_FUNCTION}`" in system:
        return CONTRACT_FUNCTION
    if _JSON_RULE in system:
        return CONTRACT_JSON_SCHEMA
    return CONTRACT_UNKNOWN
