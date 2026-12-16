"""SFT records must teach the JSON reply the executor's prompt asks for, not the bare program."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(__file__)
sys.path.insert(0, os.path.join(HERE, ".."))

import sft_from_export  # noqa: E402
from fake_step_server import load_fixture  # noqa: E402
from graphjin_env import program_from_reply  # noqa: E402

PROGRAM = 'const r = await execute_graphql({query: "query { accounts { count_id } }"});\nawait final({status: "answered", answer: "8"});'


def trajectory(**step: object) -> dict:
    prompt = load_fixture("executor_json_schema.json")["observation"]["messages"]
    base = {"author": "model", "stage": "executor", "prompt": prompt, "program": PROGRAM,
            "reply_contract": "json_schema"}
    base.update(step)
    return {"reward": 1.0, "task_id": "gjv1_x", "prompts_recorded": True, "authorship_resolved": True,
            "steps": [base]}


class SFTRecordTest(unittest.TestCase):
    def target(self, **step: object) -> dict:
        records = list(sft_from_export.records(trajectory(**step), 1.0))
        self.assertEqual(len(records), 1)
        return records[0]

    def test_the_recorded_reply_is_the_target(self) -> None:
        reply = json.dumps({"javascriptCode": PROGRAM}, indent=2)
        record = self.target(completion=reply)
        self.assertEqual(record["messages"][-1]["content"], reply)
        self.assertEqual(record["reply_source"], "recorded")
        self.assertEqual(record["reply_contract"], "json_schema")

    def test_an_export_without_replies_gets_the_wrapped_program(self) -> None:
        record = self.target()
        content = record["messages"][-1]["content"]
        self.assertNotEqual(content, PROGRAM, "the target is the JSON reply the prompt asks for")
        self.assertEqual(program_from_reply(content), PROGRAM)
        self.assertEqual(record["reply_source"], "rebuilt")

    def test_an_export_from_before_ax_recorded_the_contract_says_unknown(self) -> None:
        record = self.target(reply_contract=None)
        self.assertEqual(record["reply_contract"], "unknown")

    def test_a_reply_carrying_another_program_is_not_used(self) -> None:
        record = self.target(completion=json.dumps({"javascriptCode": "await final({});"}))
        self.assertEqual(program_from_reply(record["messages"][-1]["content"]), PROGRAM)
        self.assertEqual(record["reply_source"], "rebuilt")

    def test_the_command_filters_by_contract(self) -> None:
        with tempfile.TemporaryDirectory() as scratch:
            source = os.path.join(scratch, "export.jsonl")
            function_prompt = load_fixture("executor_function.json")["observation"]["messages"]
            with open(source, "w") as handle:
                handle.write(json.dumps(trajectory()) + "\n")
                handle.write('{"reward":\nnull\n')
                handle.write(json.dumps({**trajectory(), "steps": [None, {"stage": "executor"}]}) + "\n")
                handle.write(json.dumps(trajectory(prompt=function_prompt, reply_contract="function")) + "\n")
                handle.write(json.dumps(trajectory()) + "\n")
            out = os.path.join(scratch, "sft.jsonl")
            result = subprocess.run(
                [sys.executable, os.path.join(HERE, "..", "sft_from_export.py"), source,
                 "--out", out, "--contract", "json_schema"],
                capture_output=True, text=True, check=True)
            with open(out) as handle:
                lines = [json.loads(line) for line in handle]
            self.assertEqual([line["reply_contract"] for line in lines], ["json_schema", "json_schema"])
            self.assertIn("skipped 2 malformed JSONL rows", result.stderr)
            self.assertIn("skipped 1 records rendered under another contract", result.stderr)


if __name__ == "__main__":
    unittest.main()
