"""Turn exported GraphJin trajectories into supervised fine-tuning records.

Input is what `deeporg eval export` writes: one trajectory per line. Output is
one training record per line in the common chat format, ``{"messages": [...]}``,
whose last message is the reply the policy has to learn to send.

That reply is not the program. The executor's prompt asks for a JSON object
carrying the program under ``javascriptCode``. The stage also accepts the bare
program, but a model taught the shape its prompt asks for is not relying on
that leniency. So the target is the reply the trace recorded when it carries
this step's program, and otherwise the program wrapped in exactly that object
(``graphjin_env.executor_reply``). Every record's target
is checked with the same rule the step server applies before it is written.

Train on the last assistant message only. The executor's prompt carries
few-shot examples as assistant-role messages, and an engine left on its default
of "every assistant message" learns the examples instead of the answer.

Each record also says which structured-output contract its prompt was rendered
under (``reply_contract``: ``json_schema``, ``json_object``, ``function`` or
``text``), as Ax recorded it on the model call and the export carried it; an
export from before Ax recorded it says ``unknown``. The reply is the
same under both, but the prompt text is not, and GRPO through the step server
samples under whichever contract that server renders — JSON-schema without a
support model, the support model's own with one. ``--contract`` keeps only the
records rendered under the contract you will train against.

Two things this refuses to do, because both produce a corpus that trains
something other than what you meant:

  * A trajectory whose trace recorded no rendered prompt has nothing to learn
    from — the program is there but not what was asked. Those are skipped and
    counted.
  * A step GraphJin's runtime wrote itself is not the policy's behaviour. The
    exporter marks them and drops them by default; this refuses any that got
    through, rather than teaching a model to imitate the environment's own
    repairs.
"""

from __future__ import annotations

import argparse
import collections
import json
import os
import sys
from typing import Any, Iterator

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from axllm.train import Run, Turn, sft_records  # noqa: E402
from graphjin_env.reply import TRAINED_STAGES, executor_reply, program_from_reply  # noqa: E402


def _normalized(program: str) -> str:
    return " ".join(program.split())


def reply_target(step: dict[str, Any]) -> tuple[str, str] | None:
    """The reply a step's prompt should be answered with, and where it came from.

    ``recorded`` is the reply the trace kept for this program; ``rebuilt`` is the
    program wrapped in the executor's reply object because the trace kept none
    that carried it. None means no reply the stage would accept can be built.
    """
    program = step.get("program", "") or ""
    recorded = (step.get("completion") or "").strip()
    stage = step.get("stage", "")
    if stage not in ("executor", "finalize"):
        # Other stages answer with their own fields, which only the recorded
        # reply carries.
        return (recorded, "recorded") if recorded else None
    if recorded:
        carried = program_from_reply(recorded)
        if carried is not None and _normalized(carried) == _normalized(program):
            return recorded, "recorded"
    if not program.strip():
        return None
    target = executor_reply(program)
    if program_from_reply(target) is None:  # pragma: no cover - executor_reply always parses
        return None
    return target, "rebuilt"


def _valid_step(step: Any) -> bool:
    """Validate the fields read from an exported TrajectoryStep before decoding its reply."""
    if not isinstance(step, dict) or not isinstance(step.get("stage"), str):
        return False
    prompt = step.get("prompt")
    return (
        isinstance(prompt, list) and bool(prompt)
        and all(isinstance(m, dict) and isinstance(m.get("role"), str)
                and isinstance(m.get("content"), str) for m in prompt)
        and all(isinstance(step.get(k) or "", str) for k in ("reply_contract", "program", "completion"))
        and isinstance(step.get("execution") or {}, dict)
    )


def records(trajectory: dict[str, Any], min_reward: float | None = None) -> Iterator[dict[str, Any]]:
    """Keep the recorded prompt, reply contract and split provenance alongside Ax's target."""
    provenance = trajectory.get("provenance", {})
    if not isinstance(provenance, dict) or not isinstance(trajectory.get("steps"), list):
        return
    if (trajectory.get("prompts_recorded") is not True or trajectory.get("authorship_resolved") is not True
            or provenance.get("split_side", "train") != "train" or trajectory.get("split", "train") != "train"
            or trajectory.get("error") or not trajectory.get("task_id") or "reward" not in trajectory):
        return
    if trajectory.get("pass", True) is not True or trajectory.get("passed", True) is not True:
        return
    info = {}
    if "pass" in trajectory or "passed" in trajectory or "checks" in trajectory:
        passed = trajectory.get("pass", trajectory.get("passed"))
        checks = trajectory.get("checks", {"domain": passed})
        info = {"passed": passed, "checks": checks}
    try:
        run = Run({}, None, trajectory["reward"], [], info=info)
    except ValueError:
        # Ax rejects malformed or contradictory grades. Keep the other exported rows.
        return
    options = {} if min_reward is None else {"min_score": min_reward}
    for step in trajectory["steps"]:
        if not _valid_step(step):
            continue
        stage, prompt = step["stage"], step["prompt"]
        if (step.get("author") != "model" or stage not in TRAINED_STAGES
                or step.get("accepted", True) is not True or step.get("is_error") or step.get("error")
                or step.get("finish_reason", "stop") != "stop" or step.get("refused")):
            continue
        target = reply_target(step)
        if not target:
            continue
        reply, source = target
        run.turns = [Turn(index=step.get("index", 0), trained=True, record={
            "identity": {"stage": stage}, "accepted": True, "messages": prompt, "reply": reply,
            "execution": step.get("execution"),
        })]
        for row in sft_records([run], **options):
            yield {**row, "reward": run.score, "task_id": trajectory["task_id"], "stage": stage,
                   "reply_contract": step.get("reply_contract") or "unknown", "reply_source": source,
                   "run_id": trajectory.get("run_id"), "provenance": provenance,
                   "dataset": trajectory.get("dataset"), "step": run.turns[0].index}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("export", help="JSONL written by `deeporg eval export`")
    parser.add_argument("--out", default="-", help="where to write records (default stdout)")
    parser.add_argument(
        "--min-reward",
        type=float,
        default=None,
        help="additional reward cutoff (default: verified passes, or 1.0 for legacy scalar grades)",
    )
    parser.add_argument(
        "--contract",
        choices=["any", "json_schema", "json_object", "function", "text"],
        default="any",
        help="keep only records whose prompt was rendered under this structured-output contract",
    )
    args = parser.parse_args()

    skipped_malformed = 0
    skipped_no_prompt = 0
    skipped_unresolved = 0
    skipped_contract = 0
    kept = 0
    contracts: collections.Counter[str] = collections.Counter()
    sources: collections.Counter[str] = collections.Counter()
    handle = sys.stdout if args.out == "-" else open(args.out, "w")
    try:
        for line in open(args.export):
            line = line.strip()
            if not line:
                continue
            try:
                trajectory = json.loads(line)
            except json.JSONDecodeError:
                skipped_malformed += 1
                continue
            if not isinstance(trajectory, dict):
                skipped_malformed += 1
                continue
            if not trajectory.get("prompts_recorded", False):
                skipped_no_prompt += 1
                continue
            if not trajectory.get("authorship_resolved", False):
                skipped_unresolved += 1
                continue
            for record in records(trajectory, args.min_reward):
                if args.contract != "any" and record["reply_contract"] != args.contract:
                    skipped_contract += 1
                    continue
                handle.write(json.dumps(record) + "\n")
                kept += 1
                contracts[record["reply_contract"]] += 1
                sources[record["reply_source"]] += 1
    finally:
        if handle is not sys.stdout:
            handle.close()

    print(f"wrote {kept} records", file=sys.stderr)
    if skipped_malformed:
        print(f"skipped {skipped_malformed} malformed JSONL rows", file=sys.stderr)
    if kept:
        print("  prompts rendered under: " + ", ".join(f"{name} {count}" for name, count in sorted(contracts.items())),
              file=sys.stderr)
        print("  reply targets: " + ", ".join(f"{name} {count}" for name, count in sorted(sources.items())),
              file=sys.stderr)
    if len(contracts) > 1:
        print("the corpus mixes structured-output contracts; pass --contract to keep the one the step "
              "server you will train against renders", file=sys.stderr)
    if skipped_contract:
        print(f"skipped {skipped_contract} records rendered under another contract", file=sys.stderr)
    if skipped_no_prompt:
        print(
            f"skipped {skipped_no_prompt} trajectories whose trace recorded no prompt — "
            "run the episodes through a provider whose traces carry the rendered prompt",
            file=sys.stderr,
        )
    if skipped_unresolved:
        print(
            f"skipped {skipped_unresolved} trajectories where the policy's programs could not be "
            "told apart from the runtime's own",
            file=sys.stderr,
        )
    if kept == 0:
        print("no usable records: see the notes above before training on this export", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
