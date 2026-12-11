"""The reply contract, and axllm.train driving the step server.

Run with ``python3 -m unittest discover -s training/tests`` (needs ``axllm``).
"""

from __future__ import annotations

import json
import os
import sys
import threading
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
sys.path.insert(0, os.path.dirname(__file__))

from fake_step_server import FakeStepServer, check_reply, load_fixture, output_schema  # noqa: E402
from graphjin_env import (  # noqa: E402
    Completion,
    EpisodeGone,
    Observation,
    Run,
    StepEpisode,
    StepError,
    executor_reply,
    grade,
    lockstep_rollouts,
    program_from_reply,
    reply_contract,
    rollout,
    step_agent,
    task_examples,
    train_stages,
)

PASSING = ('const res = await execute_graphql({query: "query { support_tickets { count_id } }"});\n'
           'await final({status: "answered", answer: String(res.data.support_tickets[0].count_id)});')
FAILING = 'await final({status: "answered", answer: "I guessed"});'
LOOKING = 'const detail = await query_catalog({id: "table:app:main.support_tickets"});'


class FakeServerCase(unittest.TestCase):
    server_options: dict = {}

    def setUp(self) -> None:
        self.fake = FakeStepServer(**self.server_options)
        self.url = self.fake.start()

    def tearDown(self) -> None:
        self.fake.stop()


class ReplyContractTest(unittest.TestCase):
    # The same table a live server answered (TestPythonReplyRulesMatchTheServer
    # pins it there); the fake's verdicts are only as good as this agreement.
    def test_which_replies_the_executor_accepts(self) -> None:
        program = PASSING
        accepted = {
            "json": json.dumps({"javascriptCode": program}),
            "json_pretty": json.dumps({"javascriptCode": program}, indent=2),
            "json_extra_key": json.dumps({"javascriptCode": program, "note": "x"}),
            "label": "Javascript Code: " + program,
            # Text that is not JSON is the code itself, as in Ax's TypeScript agent.
            "bare": program,
        }
        # Accepted as text; the runtime strips the one fence around it.
        fenced = {
            "json_fenced": "```json\n" + json.dumps({"javascriptCode": program}) + "\n```",
            "js_fenced": "```javascript\n" + program + "\n```",
        }
        refused = {
            "empty_code": json.dumps({"javascriptCode": "  "}),
            "wrong_field": json.dumps({"code": program}),
            "not_an_object": json.dumps([program]),
        }
        for name, text in accepted.items():
            self.assertEqual(program_from_reply(text).strip(), program.strip(), name)
        for name, text in fenced.items():
            self.assertIsNotNone(program_from_reply(text), name)
        for name, text in refused.items():
            self.assertIsNone(program_from_reply(text), name)

    def test_executor_reply_round_trips(self) -> None:
        self.assertEqual(program_from_reply(executor_reply(PASSING)), PASSING)

    def test_both_contracts_carry_the_same_schema(self) -> None:
        json_mode = load_fixture("executor_json_schema.json")["observation"]
        function_mode = load_fixture("executor_function.json")["observation"]
        self.assertEqual(reply_contract(observation=json_mode), "json_schema")
        self.assertEqual(reply_contract(observation=function_mode), "function")
        # The rendered prompt says the same thing as the observation's fields.
        self.assertEqual(reply_contract(json_mode["messages"]), "json_schema")
        self.assertEqual(reply_contract(function_mode["messages"]), "function")
        schema = output_schema(json_mode)
        self.assertEqual(schema, output_schema(function_mode))
        self.assertEqual(schema["required"], ["javascriptCode"])
        self.assertNotIn("__order", json.dumps(json_mode["response_format"]))

    def test_the_fake_checks_a_responder_reply_against_its_schema(self) -> None:
        observation = {"stage": "responder", "functions": [{"name": "__axOutput", "parameters": {
            "required": ["answer"], "properties": {"answer": {"type": "string"},
                                                   "status": {"type": "string", "enum": ["answered", "refused"]}}}}]}
        self.assertTrue(check_reply(observation, json.dumps({"answer": "two", "status": "answered"}))[0])
        self.assertFalse(check_reply(observation, json.dumps({"status": "answered"}))[0])
        self.assertFalse(check_reply(observation, json.dumps({"answer": 1}))[0])
        self.assertFalse(check_reply(observation, json.dumps({"answer": "two", "status": "done"}))[0])

    def test_the_fake_checks_the_executor_with_ax_rules(self) -> None:
        observation = load_fixture("executor_json_schema.json")["observation"]
        self.assertTrue(check_reply(observation, executor_reply(PASSING))[0])
        self.assertFalse(check_reply(observation, json.dumps({"code": PASSING}))[0])


class GradeTest(unittest.TestCase):
    def test_a_failed_run_reads_as_failed(self) -> None:
        # The server leaves a false pass and a zero reward out of its result,
        # as a live one did for a fixed program on a payment task.
        failed = Run(example={"slug": "x"}, prediction=None, score=0.0, turns=[],
                     info={"slug": "x", "grade": {"pass": False}})
        self.assertEqual((grade(failed)["pass"], grade(failed)["reward"]), (False, 0.0))
        passed = Run(example={"slug": "x"}, prediction=None, score=1.0, turns=[],
                     info={"pass": True, "reward": 1.0, "grade": {"pass": True}})
        self.assertEqual((grade(passed)["pass"], grade(passed)["reward"]), (True, 1.0))
        ungraded = Run(example={"slug": "x"}, prediction=None, score=0.0, turns=[], info={})
        self.assertIsNone(grade(ungraded)["pass"])


class RolloutTest(FakeServerCase):
    """``axllm.train`` driving the step server: what DeepORG relies on it for."""

    def test_rollout_keeps_every_turn_and_the_reward(self) -> None:
        answers = iter([json.dumps({"code": PASSING}), executor_reply(LOOKING), executor_reply(PASSING)])

        def complete(observation: Observation) -> Completion:
            return Completion(next(answers), prompt_tokens=11, completion_tokens=7,
                              prompt_ids=[1, 2], completion_ids=[3], logprobs=[-0.5])

        agent = step_agent(self.url)
        self.assertEqual(train_stages(agent), ("executor", "finalize"))
        run = rollout(agent, {"slug": "count-tickets"}, policy=complete, stages=train_stages(agent))
        self.assertEqual(run.score, 1.0)
        self.assertEqual(grade(run)["pass"], True)
        self.assertEqual([turn.stage for turn in run.turns], ["executor"] * 3)
        first, retry, second = run.turns
        # The refused reply (no javascriptCode) is asked again with the correction appended,
        # so the retry's conversation extends the first one.
        self.assertEqual(retry.messages[: len(first.messages)], first.messages)
        self.assertEqual(retry.messages[-2], {"role": "assistant", "content": json.dumps({"code": PASSING})})
        self.assertIn("Invalid Field", retry.messages[-1]["content"])
        # A fresh executor turn is re-rendered and does not.
        self.assertNotEqual(second.messages[: len(retry.messages)], retry.messages)
        self.assertEqual(first.completion_ids, [3])
        self.assertEqual([turn.accepted for turn in run.turns], [False, True, True])
        self.assertTrue(all(turn.trained for turn in run.turns))
        self.assertEqual(self.fake.reported_tokens, [(11, 7)] * 3)

    def test_the_server_must_speak_ax_step(self) -> None:
        agent = step_agent(self.url)
        self.assertEqual(agent.info()["protocol"], "ax-step/1")
        self.assertEqual(agent.info()["capacity"], self.fake.pool)

    def test_ax_uses_the_servers_stages_when_none_are_given(self) -> None:
        run = rollout(step_agent(self.url), {"slug": "count-tickets"}, policy=lambda _: executor_reply(PASSING))
        self.assertEqual(grade(run)["slug"], "count-tickets")

    def test_ax_refuses_a_stage_set_the_server_does_not_train(self) -> None:
        with self.assertRaisesRegex(ValueError, "finalize"):
            rollout(step_agent(self.url), {"slug": "count-tickets"}, policy=lambda _: executor_reply(PASSING),
                    stages=("executor",))

    def test_examples_name_the_served_tasks(self) -> None:
        examples = task_examples(self.url, reward_profile="rl")
        self.assertEqual(examples[0]["slug"], "count-tickets")
        self.assertEqual(examples[0]["reward_profile"], "rl")


class LostEpisodeTest(FakeServerCase):
    server_options = {"fail_step": {1: 410}}

    def test_a_lost_episode_raises_unless_retried(self) -> None:
        with self.assertRaises(EpisodeGone):
            rollout(step_agent(self.url), {"slug": "count-tickets"}, policy=lambda _: executor_reply(PASSING))
        self.assertEqual(self.fake.open, 0)

    def test_ax_plays_a_lost_episode_again(self) -> None:
        # The first step fails (fail_step {1: 410}); the second attempt passes.
        run = rollout(step_agent(self.url), {"slug": "count-tickets"}, policy=lambda _: executor_reply(PASSING),
                      retries=1, retry_backoff=0.0)
        self.assertEqual(run.score, 1.0)
        self.assertEqual(self.fake.open, 0)


class PoolTest(FakeServerCase):
    server_options = {"pool": 2, "reset_wait": 2.0}

    def test_lockstep_waves_sized_to_the_capacity_keep_order(self) -> None:
        slugs = ["count-tickets", "count-accounts"] * 3  # six episodes, pool of two
        batches: list[int] = []

        def complete_batch(observations: list[Observation]) -> list[str]:
            batches.append(len(observations))
            return [executor_reply(PASSING) for _ in observations]

        agent = step_agent(self.url)
        runs = lockstep_rollouts(agent, [{"slug": slug} for slug in slugs], policy=complete_batch,
                                 stages=train_stages(agent), wave=agent.info()["capacity"])
        self.assertEqual([run.example["slug"] for run in runs], slugs)
        self.assertEqual([run.score for run in runs], [1.0] * 6)
        self.assertLessEqual(self.fake.max_open, 2)
        self.assertTrue(all(size <= 2 for size in batches))

    def test_batching_past_the_pool_is_what_deadlocks(self) -> None:
        # Why the wave must be the capacity: Ax's default wave of 8 opens
        # every reset first, and a reset past the pool waits for a world.
        agent = step_agent(self.url)
        for _ in range(2):
            StepEpisode(agent, {"slug": "count-tickets"}, stages=train_stages(agent)).reset()
        with self.assertRaises(StepError):
            StepEpisode(agent, {"slug": "count-tickets"}, stages=train_stages(agent)).reset()

if __name__ == "__main__":
    unittest.main()
