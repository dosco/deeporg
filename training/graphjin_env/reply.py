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
and the server it trains for should be rendered under the same contract. Ax
records the contract on every chat log entry, and ``deeporg eval export``
carries it on each step as ``reply_contract``; a live step's observation
carries the request's ``functions`` and ``response_format`` themselves.
"""

from __future__ import annotations

from axllm.train import check_reply as _ax_check_reply
from axllm.train import code_reply as _ax_code_reply

# The stages a trainer answers. The distiller and responder are better served
# by a fixed support model (`env serve --step --support-model`); finalize is the
# executor's closing call when it runs out of steps, so it belongs to the policy.
TRAINED_STAGES = frozenset({"executor", "finalize"})

EXECUTOR_FIELD = "javascriptCode"
_EXECUTOR_CONTRACT = {"codeFieldName": EXECUTOR_FIELD, "codeFieldTitle": "Javascript Code"}


def executor_reply(program: str) -> str:
    """The reply that carries ``program``, in the shape the executor accepts."""
    return _ax_code_reply(_EXECUTOR_CONTRACT, program)


def program_from_reply(text: str) -> str | None:
    """The program an executor reply carries, or None if the stage would refuse it."""
    if not (text or "").strip():
        return None
    try:
        program = _ax_check_reply(_EXECUTOR_CONTRACT, text)
    except ValueError:
        return None
    return program if program.strip() else None

