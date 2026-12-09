"""What a reply to the executor has to look like, and how to tell.

The executor's action is a JavaScript program, but its *reply* is not the bare
program: it is a JSON object carrying the program under ``javascriptCode``. A
policy that answers with the program alone is refused, asked again with a
correction appended, and scores nothing for the turn. A corpus that trained on
the bare program would teach exactly that refusal.

The rules here are checked against a live ``deeporg env serve --step`` server
(``TestPythonReplyRulesMatchTheServer`` in ``cmd/eval_step_python_test.go``), so
a fake built on them refuses what the real server refuses:

======================================  ========
reply                                   accepted
======================================  ========
``{"javascriptCode": "..."}``           yes
the same object pretty-printed          yes
the object with extra keys              yes
``Javascript Code: <program>``          yes
the bare program                        no
anything inside a markdown code fence   no
======================================  ========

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

# The stages a trainer answers. The distiller and responder are better served
# by a fixed support model (`env serve --step --support-model`); finalize is the
# executor's closing call when it runs out of steps, so it belongs to the policy.
TRAINED_STAGES = frozenset({"executor", "finalize"})

EXECUTOR_FIELD = "javascriptCode"
_EXECUTOR_LABEL = "Javascript Code:"
_OUTPUT_FUNCTION = "__axOutput"
OUTPUT_FUNCTION = _OUTPUT_FUNCTION
_JSON_RULE = "Return one valid JSON object"

CONTRACT_JSON_SCHEMA = "json_schema"
CONTRACT_FUNCTION = "function"
CONTRACT_UNKNOWN = "unknown"


def executor_reply(program: str) -> str:
    """The reply that carries ``program``, in the shape the executor accepts."""
    return json.dumps({EXECUTOR_FIELD: program})


def reply_from_call(name: str, arguments: Any) -> str:
    """The reply text for a native tool call a model made in place of a reply.

    Chat models trained on tool use often answer the prompt's function list
    with a structured call, which a renderer parses out of the message text.
    A call to the output function (``__axOutput``, offered in function mode)
    carries the reply as its arguments, so the arguments are the reply. Any
    other call, such as ``query_catalog`` called directly, is not an action the
    executor takes: it is passed on as a JSON object naming the call, so the
    stage refuses what the model actually did rather than an empty message.
    """
    if name == _OUTPUT_FUNCTION:
        if isinstance(arguments, str):
            return arguments.strip()
        return json.dumps(arguments)
    if isinstance(arguments, str):
        try:
            arguments = json.loads(arguments)
        except ValueError:
            pass
    return json.dumps({"name": name, "arguments": arguments})


def program_from_reply(text: str) -> str | None:
    """The program an executor reply carries, or None if the stage would refuse it."""
    stripped = (text or "").strip()
    if not stripped:
        return None
    if stripped.startswith("{"):
        try:
            decoded = json.loads(stripped)
        except ValueError:
            return None
        if not isinstance(decoded, dict):
            return None
        program = decoded.get(EXECUTOR_FIELD)
        if isinstance(program, str) and program.strip():
            return program
        return None
    if stripped.startswith(_EXECUTOR_LABEL):
        program = stripped[len(_EXECUTOR_LABEL):].strip()
        return program or None
    return None


def output_schema(observation: dict[str, Any] | None) -> dict[str, Any] | None:
    """The JSON schema the observed stage's reply must satisfy.

    The schema arrives in one of two places depending on the contract: inside
    ``response_format`` in JSON-schema mode, or as the ``__axOutput`` function's
    parameters in function mode. Either way it is the same object, and it is
    what a constrained decoder wants.
    """
    if not observation:
        return None
    response_format = observation.get("response_format") or {}
    if isinstance(response_format, dict):
        outer = response_format.get("schema") or response_format.get("json_schema") or {}
        if isinstance(outer, dict) and isinstance(outer.get("schema"), dict):
            return outer["schema"]
    for function in observation.get("functions") or []:
        if isinstance(function, dict) and function.get("name") == _OUTPUT_FUNCTION:
            parameters = function.get("parameters")
            if isinstance(parameters, dict):
                return parameters
    return None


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


def check_reply(observation: dict[str, Any] | None, text: str) -> tuple[bool, str]:
    """Whether the observed stage would accept ``text``, and why not if it would not.

    The executor is checked by :func:`program_from_reply`, which mirrors the
    server. Any other stage is checked against its own output schema: a JSON
    object holding every required field with the declared type. That second
    check is necessary rather than sufficient — the server also applies the
    field descriptions — and is meant for catching a reply that cannot
    possibly parse, not for certifying one that will.
    """
    stage = (observation or {}).get("stage", "")
    if stage == "executor":
        if program_from_reply(text) is None:
            return False, "the executor replies with a JSON object carrying the program under javascriptCode"
        return True, ""
    schema = output_schema(observation)
    stripped = (text or "").strip()
    try:
        decoded = json.loads(stripped)
    except ValueError:
        return False, "the reply is not a JSON object"
    if not isinstance(decoded, dict):
        return False, "the reply is not a JSON object"
    if not schema:
        return True, ""
    properties = schema.get("properties") or {}
    for name in schema.get("required") or []:
        if name not in decoded:
            return False, f"the reply is missing the required field {name!r}"
    for name, value in decoded.items():
        spec = properties.get(name)
        if not isinstance(spec, dict):
            continue
        allowed = spec.get("type")
        allowed = allowed if isinstance(allowed, list) else [allowed]
        if value is None and "null" in allowed:
            continue
        if "string" in allowed and not isinstance(value, str) and allowed == ["string"]:
            return False, f"the field {name!r} must be a string"
        if "enum" in spec and value not in spec["enum"]:
            return False, f"the field {name!r} must be one of {spec['enum']}"
    return True, ""
