"""The verl dataset writer, run without verl.

Writing rows needs only the step server and Ax's ``axllm.train.verl_data``, so
this runs everywhere, unlike ``test_verl.py``.
"""

from __future__ import annotations

import os
import subprocess
import sys
import unittest

HERE = os.path.dirname(__file__)
sys.path.insert(0, os.path.join(HERE, ".."))
sys.path.insert(0, HERE)

from fake_step_server import FakeStepServer  # noqa: E402


class VerlDatasetTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeStepServer(tasks=["count-tickets", "count-accounts"])
        self.url = self.fake.start()

    def tearDown(self) -> None:
        self.fake.stop()

    def test_rows_carry_each_served_task_without_importing_verl(self) -> None:
        # A fresh interpreter, so a verl import anywhere on the way shows up.
        code = (
            "import json, sys\n"
            "from graphjin_env_integrations.verl.dataset import task_rows\n"
            "rows = task_rows(sys.argv[1])\n"
            "loaded = sorted(m for m in sys.modules if m == 'verl' or m.startswith('verl.'))\n"
            "print(json.dumps({'rows': rows, 'verl': loaded}))\n"
        )
        result = subprocess.run([sys.executable, "-c", code, self.url], capture_output=True, text=True,
                                env={**os.environ, "PYTHONPATH": os.pathsep.join([os.path.join(HERE, ".."), HERE])})
        self.assertEqual(result.returncode, 0, result.stderr)
        import json

        out = json.loads(result.stdout)
        self.assertEqual(out["verl"], [])
        rows = out["rows"]
        self.assertEqual([row["extra_info"]["example"]["slug"] for row in rows], ["count-tickets", "count-accounts"])
        self.assertEqual({(row["agent_name"], row["data_source"], row["ability"]) for row in rows},
                         {("deeporg", "deeporg", "aggregate")})


if __name__ == "__main__":
    unittest.main()
