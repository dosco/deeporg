"""Serve a Tinker model as the step server's support model.

``deeporg env serve --step --support-model`` answers the stages nobody trains
(the distiller and the responder) through an OpenAI-compatible endpoint. Tinker
has no such endpoint, so this module is one: ``POST /v1/chat/completions``
renders the request with the model's cookbook renderer, samples it through a
``tinker.SamplingClient`` and parses the reply back, tool calls included::

    python3 -m graphjin_env_integrations.tinker.support_server \\
      --model thinkingmachines/Inkling-2-Mini:peft:65536:free --port 8299
    deeporg env serve --suite public --side train --step \\
      --support-provider openai-compatible --support-base-url http://127.0.0.1:8299/v1 \\
      --support-model thinkingmachines/Inkling-2-Mini:peft:65536:free

That lets the trained policy and the support stages run on the same base model,
so episodes are realistic without a second provider. ``--model-path`` serves a
saved sampler (``tinker://…``) instead of the base weights. ``GET /stats``
reports calls and tokens.

Sampling spends Tinker credits unless the model is a free one.
"""

from __future__ import annotations

import argparse
import json
import random
import sys
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

import tinker
from tinker_cookbook import model_info, renderers
from tinker_cookbook.third_party.openai_compat import openai_messages_to_tinker, openai_tools_to_tinker
from tinker_cookbook.tokenizer_utils import get_tokenizer

DEFAULT_MAX_TOKENS = 4096


def _is_rate_limit(err: BaseException) -> bool:
    status = getattr(err, "status_code", None) or getattr(getattr(err, "response", None), "status_code", None)
    return status == 429 or "429" in str(err) or "rate limit" in str(err).lower()


class SupportModel:
    """Renders, samples and parses one chat completion at a time per thread."""

    def __init__(self, sampling_client: Any, renderer: renderers.Renderer, model_name: str,
                 context_window: int | None = None, max_retries: int = 6):
        self.sampling_client = sampling_client
        self.renderer = renderer
        self.model_name = model_name
        self.context_window = context_window
        self.max_retries = max_retries
        self._lock = threading.Lock()
        self.stats = {"calls": 0, "prompt_tokens": 0, "completion_tokens": 0, "errors": 0, "rate_limited": 0}

    def _messages(self, request: dict[str, Any]) -> list[renderers.Message]:
        messages = openai_messages_to_tinker(request.get("messages") or [])
        tools = request.get("tools") or []
        if not tools:
            return messages
        system = ""
        if messages and messages[0]["role"] == "system":
            content = messages[0].get("content") or ""
            system = content if isinstance(content, str) else renderers.format_content_as_string(content)
            messages = messages[1:]
        prefix = self.renderer.create_conversation_prefix_with_tools(openai_tools_to_tinker(tools), system)
        return list(prefix) + list(messages)

    def _sample(self, model_input: Any, params: Any) -> Any:
        delay = 2.0
        for attempt in range(self.max_retries + 1):
            try:
                return self.sampling_client.sample(prompt=model_input, num_samples=1, sampling_params=params).result()
            except Exception as err:  # noqa: BLE001 - the SDK raises several types for one 429
                if not _is_rate_limit(err) or attempt == self.max_retries:
                    raise
                with self._lock:
                    self.stats["rate_limited"] += 1
                time.sleep(delay + random.uniform(0, delay / 2))
                delay = min(delay * 2, 60.0)
        raise AssertionError("unreachable")

    def complete(self, request: dict[str, Any]) -> dict[str, Any]:
        model_input = self.renderer.build_generation_prompt(self._messages(request))
        prompt_len = model_input.length
        max_tokens = int(request.get("max_completion_tokens") or request.get("max_tokens") or DEFAULT_MAX_TOKENS)
        if self.context_window:
            max_tokens = max(1, min(max_tokens, self.context_window - prompt_len))
        stop = request.get("stop") or self.renderer.get_stop_sequences()
        if isinstance(stop, str):
            stop = [stop]
        params = tinker.SamplingParams(
            temperature=float(request.get("temperature", 1.0)),
            top_p=float(request.get("top_p", 1.0)),
            max_tokens=max_tokens,
            stop=stop,
        )
        sequence = self._sample(model_input, params).sequences[0]
        message, termination = self.renderer.parse_response(sequence.tokens)
        with self._lock:
            self.stats["calls"] += 1
            self.stats["prompt_tokens"] += prompt_len
            self.stats["completion_tokens"] += len(sequence.tokens)
        return completion_response(message, termination, self.model_name, prompt_len, len(sequence.tokens))


def completion_response(message: renderers.Message, termination: Any, model_name: str,
                        prompt_tokens: int, completion_tokens: int) -> dict[str, Any]:
    """An OpenAI chat completion for a parsed reply."""
    # Thinking goes in reasoning_content, as OpenAI-compatible servers send it:
    # a caller parsing content as the reply must not see it.
    content = message.get("content", "")
    reasoning = ""
    if isinstance(content, list):
        reasoning = "\n".join(p.get("thinking", "") for p in content if p.get("type") == "thinking")
        content = renderers.get_text_content(message)
    out: dict[str, Any] = {"role": "assistant", "content": content or None}
    if reasoning:
        out["reasoning_content"] = reasoning
    calls = message.get("tool_calls") or []
    if calls:
        out["tool_calls"] = [
            {"id": call.id or f"call_{i}", "type": "function",
             "function": {"name": call.function.name, "arguments": call.function.arguments}}
            for i, call in enumerate(calls)
        ]
    if calls:
        finish = "tool_calls"
    elif getattr(termination, "is_stop_sequence", True):
        finish = "stop"
    else:
        finish = "length"
    return {
        "id": f"chatcmpl-tinker-{uuid.uuid4().hex[:12]}",
        "object": "chat.completion",
        "created": int(time.time()),
        "model": model_name,
        "choices": [{"index": 0, "message": out, "finish_reason": finish}],
        "usage": {"prompt_tokens": prompt_tokens, "completion_tokens": completion_tokens,
                  "total_tokens": prompt_tokens + completion_tokens},
    }


def make_handler(model: SupportModel) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def _send(self, status: int, body: dict[str, Any]) -> None:
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self) -> None:  # noqa: N802 - http.server API
            if self.path.rstrip("/").endswith("/stats"):
                self._send(200, dict(model.stats))
            elif self.path.rstrip("/").endswith("/models"):
                self._send(200, {"object": "list", "data": [{"id": model.model_name, "object": "model"}]})
            else:
                self._send(404, {"error": {"message": f"no route {self.path}"}})

        def do_POST(self) -> None:  # noqa: N802 - http.server API
            if not self.path.rstrip("/").endswith("/chat/completions"):
                self._send(404, {"error": {"message": f"no route {self.path}"}})
                return
            try:
                request = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))) or b"{}")
                if request.get("stream"):
                    self._send(400, {"error": {"message": "streaming is not supported; send stream=false"}})
                    return
                self._send(200, model.complete(request))
            except Exception as err:  # noqa: BLE001 - report every failure to the caller
                with model._lock:
                    model.stats["errors"] += 1
                status = 429 if _is_rate_limit(err) else 500
                self._send(status, {"error": {"message": f"{type(err).__name__}: {err}"}})

        def log_message(self, fmt: str, *args: Any) -> None:
            pass

    return Handler


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--model", required=True, help="Tinker base model, e.g. thinkingmachines/Inkling-2-Mini:peft:65536:free")
    parser.add_argument("--model-path", default=None, help="a saved sampler (tinker://…) to serve instead of the base weights")
    parser.add_argument("--renderer", default=None, help="cookbook renderer (default: the one the cookbook recommends)")
    parser.add_argument("--context-window", type=int, default=None, help="cap prompt + max_tokens at this many tokens")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8299)
    args = parser.parse_args(argv)

    renderer_name = args.renderer or model_info.get_recommended_renderer_name(args.model)
    renderer = renderers.get_renderer(renderer_name, tokenizer=get_tokenizer(args.model))
    service = tinker.ServiceClient()
    if args.model_path:
        client = service.create_sampling_client(model_path=args.model_path)
    else:
        client = service.create_sampling_client(base_model=args.model)
    model = SupportModel(client, renderer, args.model, context_window=args.context_window)
    server = ThreadingHTTPServer((args.host, args.port), make_handler(model))
    print(f"serving {args.model} ({renderer_name}) on http://{args.host}:{args.port}/v1", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
