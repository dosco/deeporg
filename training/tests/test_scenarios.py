"""Offline checks for the boundaries between the simulator, Ax and the trainer."""

import unittest
from unittest.mock import patch

from axllm.train import Completion, Group, Observation, Run, Turn, scenarios
from graphjin_env import RemoteAgent, grade, sft_records, task_examples
from graphjin_env.deeporg import training_agent
from graphjin_env.scenarios import compare, curriculum
from test_sft import trajectory
from sft_from_export import records


def run(score, passed, error=None, *, split="train", task_id="a"):
    turn = Turn(0, {"identity": {"stage": "executor"}, "accepted": True,
                    "messages": [{"role": "user", "content": "Count accounts."}], "reply": 'await final({answer:"8"});'}, True)
    return Run({}, {"answer": str(passed)}, score, [turn], error=error,
               info={"split": split, "passed": passed, "checks": {"answer": passed}, "latency_ms": 3, "tool_calls": 4,
                     "grade": {"tokens": {"prompt": 10, "completion": 2}}, "task_id": task_id,
                     "metadata": {"task_id": task_id, "split": split}})


class Host(RemoteAgent):
    def info(self):
        return {"revision": 3, "capacity": 1, "metadata": {"split": self.url.split("-")[0], "max_difficulty": 3,
                                             "fixture_id": "billing"},
                "candidates": ["gepa"] if self.url.endswith("-gepa") else [],
                "stages": ["executor"]}

    def examples(self):
        return scenarios(self.info()["metadata"]["split"], count=2, difficulty=2)


class ScenarioTests(unittest.TestCase):
    def test_structured_verification_controls_sft(self):
        good = run(.75, True)
        bad = run(1.0, False)
        self.assertEqual(len(sft_records([good, bad])), 1)
        bad.info["passed"] = True
        with self.assertRaisesRegex(ValueError, "passed contradicts checks"):
            sft_records([bad])
        missing = run(1, True)
        missing.turns[0].record["messages"] = []
        self.assertFalse(sft_records([missing]))
        good.info["split"] = "eval"
        self.assertFalse(sft_records([good]))
        good.info["split"] = "train"
        good.example["split"] = "test"
        self.assertFalse(sft_records([good]))
        item = {**trajectory(), "pass": True, "reward": .75, "run_id": "abc"}
        self.assertEqual(list(records(item))[0]["run_id"], "abc")
        for patch_ in ({"checks": {"permission": False}}, {"pass": False},
                       {"provenance": {"split_side": "eval"}}, {"authorship_resolved": False},
                       {"prompts_recorded": False}, {"split": "test"}):
            self.assertFalse(list(records({**item, **patch_})))
        for kwargs in ({"accepted": False}, {"is_error": True}, {"stage": "responder"},
                       {"execution": {"isError": True}}, {"finish_reason": "length"}):
            self.assertFalse(list(records(trajectory(**kwargs))))

    def test_historical_grade_errors_do_not_discard_valid_neighbors(self):
        good = {**trajectory(), "passed": True, "reward": .75}
        rows = [good, {**good, "checks": {"answer": False}}, {**good, "pass": False},
                {**good, "checks": {"answer": 1}}, {**good, "reward": float("nan")},
                {**good, "passed": False, "reward": .95}, good]
        self.assertEqual([row["reward"] for item in rows for row in records(item)], [.75, .75])

    def test_curriculum_bounds_and_signal(self):
        cases, schedule = curriculum(Host("train"))
        good, bad = run(.75, True), run(.1, False)
        groups = [Group(cases[0], [good, good]), Group(cases[1], [bad, bad]),
                  Group(cases[0], [bad, good]), Group(cases[1], [run(0, False, "failed"), bad])]
        self.assertEqual([c["difficulty"] for c in schedule.next_batch(groups)], [2, 3, 1, 2])
        with self.assertRaises(ValueError):
            curriculum(Host("test"))
        with self.assertRaises(ValueError):
            curriculum(Host("train"), fixture_id="different")

    @patch("graphjin_env.deeporg.RemoteAgent", Host)
    def test_training_candidate_is_explicit(self):
        self.assertEqual(training_agent("train-gepa", candidate="gepa")._candidate, "gepa")
        self.assertIsNone(training_agent("train-gepa")._candidate)
        with self.assertRaises(ValueError):
            training_agent("train", candidate="gepa")
        with self.assertRaises(ValueError):
            training_agent("test-gepa", candidate="gepa")

    def test_training_split_and_grade(self):
        with patch.object(RemoteAgent, "info", return_value={"revision": 3}):
            with self.assertRaises(ValueError):
                task_examples("invalid")
        missing_split = run(.75, True)
        missing_split.info["metadata"] = {}
        self.assertFalse(sft_records([missing_split]))
        bad = run(.3, False)
        bad.info.update(reward=1, metadata={"split": "test"})
        bad.info["pass"] = True
        self.assertFalse(grade(bad)["pass"])
        self.assertEqual(grade(bad)["reward"], .3)
        self.assertFalse(sft_records([bad]))
        self.assertFalse(sft_records([run(.3, False)]))
        self.assertFalse(sft_records([run(0, False)]))

    @patch("graphjin_env.scenarios.RemoteAgent", Host)
    def test_unverified_pair_is_unscored(self):
        with patch("axllm.train.rollout", return_value=run(0, False, "oracle unavailable")):
            with self.assertRaisesRegex(RuntimeError, "incomplete pair"):
                compare("test-gepa", lambda _: "base")
        changed = run(.75, True, split="test", task_id="other")
        with patch("axllm.train.rollout", side_effect=[run(.75, True, split="test")] * 3 + [changed]):
            with self.assertRaisesRegex(ValueError, "task changed between checkpoints"):
                compare("test-gepa", lambda _: "base")

        mismatch = run(.75, True, split="test")
        mismatch.info["task_id"] = "different"
        with patch("axllm.train.rollout", return_value=mismatch):
            with self.assertRaisesRegex(ValueError, "public task ID"):
                compare("test", lambda _: "base")
            mismatch.info["metadata"].pop("task_id")
            with self.assertRaisesRegex(ValueError, "metadata.task_id"):
                compare("test", lambda _: "base")

    @patch("graphjin_env.scenarios.RemoteAgent", Host)
    def test_policy_retries_and_support_are_accounted_separately(self):
        def play(host, ex, policy, *, forward_options):
            result = run(.75, True, split="test", task_id=f"task-{ex['seed']}")
            policy(Observation({"stage": "executor"}, []))  # refused attempt
            result.turns[0].completion = policy(Observation({"stage": "executor"}, []))
            result.turns.append(Turn(1, {"identity": {"stage": "responder"}}, False))
            if ex["seed"] == 2:
                del result.info["grade"]["tokens"]["completion"]
            return result

        def base(obs):
            return Completion("base", prompt_tokens=7, completion_tokens=3)

        with patch("axllm.train.rollout", side_effect=play):
            with self.assertRaisesRegex(ValueError, "fixture"):
                compare("test", base, fixture_id="other")
            result = compare("test", base, fixture_id="billing", rates={"baseline": (1, 2)})
        measured = result["measured"]["baseline"]
        self.assertEqual(measured["support_calls"], 2)
        self.assertEqual(measured["policy_calls"], 4)
        self.assertEqual(measured["policy_prompt_tokens"], 28)
        self.assertEqual(measured["policy_completion_tokens"], 12)
        self.assertAlmostEqual(measured["policy_sampling_cost"], 52 / 1_000_000)
        self.assertEqual(measured["prompt"], 20)
        self.assertIsNone(measured["completion"])
        self.assertIsNone(measured["cost"])

    @patch("graphjin_env.scenarios.RemoteAgent", Host)
    def test_paired_candidates_on_one_host(self):
        # Ax owns pairing, intervals and scoring. Only the transport is replaced.
        def play(host, ex, policy, *, forward_options):
            observation = Observation({"stage": "executor"}, [], metadata={"candidate": host._candidate})
            reply = policy(observation)
            score = {"base": .25, "revised": .75, "low": .1, "best": 1}[reply.text]
            result = run(score, score > .5, split=ex["split"], task_id=f"task-{ex['seed']}")
            result.turns[0].completion = reply
            return result

        def base(obs):
            text = "revised" if obs.metadata["candidate"] == "gepa" else "base"
            return Completion(text, prompt_tokens=7, completion_tokens=3)

        with patch("axllm.train.rollout", side_effect=play):
            results = compare("test-gepa", base, sft=lambda _: "base",
                              grpo=lambda _: "low", combined=lambda _: "best",
                              rates={"baseline": (1, 2), "sft": (1, 2)})
            self.assertEqual(results["unavailable"], [])
            measured = results["measured"]
            self.assertEqual(measured["baseline"]["policy_calls"], 2)
            self.assertEqual(measured["baseline"]["policy_prompt_tokens"], 14)
            self.assertEqual(measured["baseline"]["policy_completion_tokens"], 6)
            self.assertAlmostEqual(measured["baseline"]["cost"], 28 / 1_000_000)
            self.assertIsNone(measured["gepa"]["policy_sampling_cost"])
            self.assertAlmostEqual(measured["baseline"]["policy_sampling_cost"], 26 / 1_000_000)
            self.assertIsNone(measured["sft"]["policy_sampling_cost"])
            self.assertEqual(measured["gepa"]["wins"], 2)
            self.assertEqual(measured["grpo"]["losses"], 2)
            self.assertEqual(measured["sft"]["ties"], 2)
            self.assertEqual(measured["combined"]["prompt"], 20)
            self.assertEqual(measured["combined"]["tools"], 8)
            self.assertEqual(measured["combined"]["infrastructure_failure_rate"], 0)
            self.assertEqual(measured["combined"]["pass_rate"], 1)
            self.assertEqual(len(measured["combined"]["interval"]), 2)
            self.assertEqual(measured["gepa"]["improvements"], 2)
            self.assertEqual(measured["gepa"]["metrics"]["tools"], 4)
            self.assertEqual(len(compare("test", base)["unavailable"]), 4)
            with self.assertRaises(ValueError):
                compare("test", base, combined=base)
            with self.assertRaises(ValueError):
                compare("train", base)
