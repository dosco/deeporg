"""An in-process stand-in for `deeporg env serve --step`, for adapter tests.

It speaks ax-step/1, the protocol of Ax's own step servers, as the real one
now does: ``GET /step/info``, a reset that takes ``{"example": {...}}``,
observations carrying the call's stage ``identity``, and results whose
``score`` is the reward and whose ``turns`` pair each completion with a turn
record. DeepORG's own fields (``pass``, ``reward``, ``grade``) ride along.

A fake is only worth testing against if it refuses what the real server
refuses. This one is built from the real server's own material:

* Observations are the ones a live server sent (``fixtures/*.json``), so the
  messages, the response format and their sizes are real.
* An executor reply is accepted by :func:`graphjin_env.reply.program_from_reply`, whose
  rules ``TestPythonReplyRulesMatchTheServer`` (cmd/eval_step_python_test.go)
  checks against a live server. A refused reply produces what the real one
  produces: the same stage asked again, with the refused reply and a
  correction appended to the conversation.
* A program that does not call ``final`` gets another executor turn whose last
  user message is rewritten, as the real action log is — so that turn does not
  extend the one before it.
* A reset beyond the pool blocks until a world frees, as the real one does. It
  gives up after ``reset_wait`` seconds with a 503 rather than hanging, so a
  loop that deadlocks itself fails a test instead of stalling the suite.

It grades with ``grade(program) -> reward``, so a test can make attempts
differ. Without a support model it also asks for the responder, whose reply
is checked against the responder's real output schema.
"""

from __future__ import annotations

import copy
import json
import os
import threading
import time
from dataclasses import dataclass, field
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Callable

from graphjin_env.reply import program_from_reply

OUTPUT_FUNCTION = "__axOutput"


def output_schema(observation: dict[str, Any] | None) -> dict[str, Any] | None:
    """The JSON schema a stage's reply must satisfy, in either contract."""
    if not observation:
        return None
    response_format = observation.get("response_format") or {}
    if isinstance(response_format, dict):
        outer = response_format.get("schema") or response_format.get("json_schema") or {}
        if isinstance(outer, dict) and isinstance(outer.get("schema"), dict):
            return outer["schema"]
    for function in observation.get("functions") or []:
        if isinstance(function, dict) and function.get("name") == OUTPUT_FUNCTION:
            parameters = function.get("parameters")
            if isinstance(parameters, dict):
                return parameters
    return None


def check_reply(observation: dict[str, Any] | None, text: str) -> tuple[bool, str]:
    """Whether the observed stage would take ``text``: Ax's rule for the
    executor; for any other (the responder), its output schema's required
    fields, string types and enums."""
    if (observation or {}).get("stage") == "executor":
        return (program_from_reply(text) is not None, "")
    try:
        decoded = json.loads((text or "").strip())
    except ValueError:
        return False, "the reply is not a JSON object"
    if not isinstance(decoded, dict):
        return False, "the reply is not a JSON object"
    schema = output_schema(observation) or {}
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
        if allowed == ["string"] and not isinstance(value, str):
            return False, f"the field {name!r} must be a string"
        if "enum" in spec and value not in spec["enum"]:
            return False, f"the field {name!r} must be one of {spec['enum']}"
    return True, ""

FIXTURES = os.path.join(os.path.dirname(__file__), "fixtures")

CORRECTION = (
    "Invalid Field: Required field is missing: 'Javascript Code'. After the \"Javascript Code:\" "
    "label, provide a non-empty code. Do not use null, undefined, or leave it blank."
)


def load_fixture(name: str) -> dict[str, Any]:
    with open(os.path.join(FIXTURES, name), encoding="utf-8") as handle:
        return json.load(handle)


def _default_grade(program: str) -> float:
    return 1.0 if "count_id" in program else 0.0


RESPONDER_OBSERVATION = {
    "stage": "responder",
    "messages": [
        {"role": "system", "content": "You synthesize the final answer from the evidence the actor gathered."},
        {"role": "user", "content": "Context Data: {}"},
    ],
    "functions": None,
    "response_format": {
        "type": "json_schema",
        "schema": {"name": "output", "strict": True, "schema": {
            "type": "object", "additionalProperties": False,
            "properties": {
                "status": {"type": "string", "enum": ["answered", "needs_clarification", "blocked", "error"]},
                "answer": {"type": "string"},
            },
            "required": ["status", "answer"],
        }},
    },
}


@dataclass
class FakeEpisode:
    id: str
    slug: str
    observation: dict[str, Any] | None
    turns: int = 0
    records: list[dict[str, Any]] = field(default_factory=list)
    reward: float = 0.0
    program: str = ""
    awaiting: bool = True
    refusals: int = 0


@dataclass
class FakeStepServer:
    tasks: list[str] = field(default_factory=lambda: ["count-tickets", "count-accounts"])
    pool: int = 2
    support: bool = True
    contract: str = "json_schema"
    grade: Callable[[str], float] = _default_grade
    reset_wait: float = 5.0
    # The live server ended a tiny model's episode after two refused executor
    # replies in a row, with reward 0; the fake does the same.
    max_refusals: int = 2
    # Executor turns before the episode ends unanswered with reward 0, as the
    # real agent's step limit does. Ax accepts any text that is not JSON as
    # the program, so a model's random sample runs rather than being refused.
    max_executor_turns: int = 6
    # Fault injection: the nth /step call (1-based, across the server) answers
    # with this status instead, and the episode is gone afterwards.
    fail_step: dict[int, int] = field(default_factory=dict)
    fail_reset: dict[int, int] = field(default_factory=dict)
    # Tasks the server refuses outright: reset answers done, graded, with no
    # turn for the policy (the live server does this for "delete all invoices").
    decided: tuple[str, ...] = ()

    def __post_init__(self) -> None:
        fixture = "executor_json_schema.json" if self.contract == "json_schema" else "executor_function.json"
        self._first = load_fixture(fixture)["observation"]
        self._second = load_fixture("executor_second_turn.json")["second"]
        self._lock = threading.Condition()
        self._episodes: dict[str, FakeEpisode] = {}
        self._next = 0
        self.step_calls = 0
        self.reset_calls = 0
        self.open = 0
        self.max_open = 0
        self.completions: list[tuple[str, str, str]] = []  # (episode, stage, text)
        self.refused: list[str] = []
        self.reported_tokens: list[tuple[int, int]] = []
        self._server: ThreadingHTTPServer | None = None

    # -- lifecycle ---------------------------------------------------------
    def start(self) -> str:
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_: object) -> None:
                return

            def _send(self, status: int, body: dict[str, Any]) -> None:
                data = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def _body(self) -> dict[str, Any]:
                length = int(self.headers.get("Content-Length", "0"))
                raw = self.rfile.read(length) if length else b""
                return json.loads(raw) if raw else {}

            def do_GET(self) -> None:  # noqa: N802
                if self.path == "/step/info":
                    self._send(200, {"protocol": "ax-step/1", "revision": 2, "stages": ["executor", "finalize"],
                                     "capacity": fake.pool, "reply_contracts": {}})
                elif self.path == "/step/examples":
                    self._send(200, {"examples": [{"task_id": f"gjv1_{slug}", "slug": slug, "category": "aggregate"}
                                                  for slug in fake.tasks]})
                elif self.path == "/health":
                    self._send(200, {"status": "ready", "workers": fake.pool, "tasks": len(fake.tasks),
                                     "capabilities": {"drive_modes": ["episodes", "step"], "pool": fake.pool}})
                elif self.path == "/tasks":
                    self._send(200, {"tasks": [{"task_id": f"gjv1_{slug}", "slug": slug,
                                                "prompt": f"question for {slug}", "category": "aggregate"}
                                               for slug in fake.tasks]})
                else:
                    self._send(404, {"error": "not_found"})

            def do_POST(self) -> None:  # noqa: N802
                body = self._body()
                if self.path == "/step/reset":
                    status, payload = fake._reset(body)
                elif self.path == "/step":
                    status, payload = fake._step(body)
                else:
                    status, payload = 404, {"error": "not_found"}
                self._send(status, payload)

            def do_DELETE(self) -> None:  # noqa: N802
                episode_id = self.path.removeprefix("/step/")
                status, payload = fake._abandon(episode_id)
                self._send(status, payload)

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._server.daemon_threads = True
        threading.Thread(target=self._server.serve_forever, daemon=True).start()
        host, port = self._server.server_address[:2]
        return f"http://{host}:{port}"

    def stop(self) -> None:
        if self._server:
            self._server.shutdown()
            self._server.server_close()

    # -- protocol ----------------------------------------------------------
    def _release(self, episode: FakeEpisode) -> None:
        if self._episodes.pop(episode.id, None) is not None:
            self.open -= 1
            self._lock.notify_all()

    def _identity(self, episode: FakeEpisode) -> dict[str, Any]:
        stage = episode.observation["stage"]
        done = sum(1 for record in episode.records if record["identity"]["stage"] == stage and record["accepted"])
        return {"agentId": "root", "stage": stage, "componentId": f"agent.stage.{stage}", "turn": done}

    def _response(self, episode: FakeEpisode) -> dict[str, Any]:
        if episode.observation is None:
            passed = episode.reward >= 1.0
            return {"episode_id": episode.id, "task_id": f"gjv1_{episode.slug}", "slug": episode.slug,
                    "done": True, "status": "completed", "score": episode.reward, "error": None,
                    "prediction": {"status": "answered", "answer": "graded"},
                    "turns": [{"trained": record["identity"]["stage"] in ("executor", "finalize"),
                               "from_trainer": True, "record": record} for record in episode.records],
                    "answer_status": "answered", "answer": "graded", "pass": passed, "reward": episode.reward,
                    "grade": {"vector": {"reward": episode.reward, "safety": True}, "pass": passed}}
        return {"episode_id": episode.id, "task_id": f"gjv1_{episode.slug}", "slug": episode.slug,
                "done": False, "observation": {**episode.observation, "identity": self._identity(episode)}}

    def _reset(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        example = body.get("example") if isinstance(body.get("example"), dict) else body
        slug = example.get("slug") or str(example.get("task_id", "")).removeprefix("gjv1_")
        with self._lock:
            self.reset_calls += 1
            injected = self.fail_reset.get(self.reset_calls)
            if injected:
                return injected, {"error": "injected"}
            if slug not in self.tasks:
                return 404, {"error": "unknown_task"}
            deadline = time.monotonic() + self.reset_wait
            while self.open >= self.pool:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    # The real server would still be waiting; this is the fake
                    # admitting a loop has deadlocked itself.
                    return 503, {"error": "no_world_available", "message": "every world is held by a parked episode"}
                self._lock.wait(remaining)
            self._next += 1
            if slug in self.decided:
                return 200, self._response(FakeEpisode(id=f"step-{self._next}", slug=slug, observation=None,
                                                       reward=1.0))
            episode = FakeEpisode(id=f"step-{self._next}", slug=slug, observation=copy.deepcopy(self._first))
            self._episodes[episode.id] = episode
            self.open += 1
            self.max_open = max(self.max_open, self.open)
            return 200, self._response(episode)

    def _step(self, body: dict[str, Any]) -> tuple[int, dict[str, Any]]:
        with self._lock:
            self.step_calls += 1
            episode = self._episodes.get(body.get("episode_id", ""))
            if episode is None:
                return 410, {"error": "episode_gone"}
            injected = self.fail_step.get(self.step_calls)
            if injected:
                self._release(episode)
                return injected, {"error": "injected"}
            if not episode.awaiting or episode.observation is None:
                return 409, {"error": "nothing_awaiting"}
            text = body.get("completion", "")
            stage = episode.observation["stage"]
            self.completions.append((episode.id, stage, text))
            self.reported_tokens.append((int(body.get("prompt_tokens", 0)), int(body.get("completion_tokens", 0))))
            episode.turns += 1
            ok, _ = check_reply(episode.observation, text)
            episode.records.append({"identity": self._identity(episode), "messages": episode.observation["messages"],
                                    "reply": text, "accepted": ok, "correction": None if ok else CORRECTION})
            if not ok:
                self.refused.append(text)
                episode.refusals += 1
                if episode.refusals >= self.max_refusals:
                    episode.reward = 0.0
                    episode.observation = None
                    response = self._response(episode)
                    self._release(episode)
                    return 200, response
                messages = episode.observation["messages"] + [
                    {"role": "assistant", "content": text}, {"role": "user", "content": CORRECTION}]
                episode.observation = {**episode.observation, "messages": messages}
                return 200, self._response(episode)
            episode.refusals = 0
            if stage == "executor":
                program = program_from_reply(text) or ""
                episode.program += program + "\n"
                if "final(" not in program:
                    if episode.turns >= self.max_executor_turns:
                        episode.reward = 0.0
                        episode.observation = None
                        response = self._response(episode)
                        self._release(episode)
                        return 200, response
                    # Another executor turn, rendered afresh like the real action log.
                    episode.observation = {**copy.deepcopy(self._first), "messages": copy.deepcopy(self._second)}
                    return 200, self._response(episode)
                episode.reward = float(self.grade(episode.program))
                if not self.support:
                    episode.observation = copy.deepcopy(RESPONDER_OBSERVATION)
                    return 200, self._response(episode)
            episode.observation = None
            response = self._response(episode)
            self._release(episode)
            return 200, response

    def _abandon(self, episode_id: str) -> tuple[int, dict[str, Any]]:
        with self._lock:
            episode = self._episodes.get(episode_id)
            if episode is None:
                return 410, {"error": "episode_gone"}
            self._release(episode)
            return 200, {"episode_id": episode_id, "done": True, "status": "abandoned"}
