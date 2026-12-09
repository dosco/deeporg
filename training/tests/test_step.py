"""The step bridge client: turns, retries, the pool, and the reply contract.

Run with ``python3 -m unittest discover -s training/tests`` — the base package
has no dependencies, and neither do these tests.
"""

from __future__ import annotations

import json
import os
import sys
import threading
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
sys.path.insert(0, os.path.dirname(__file__))

from fake_step_server import FakeStepServer, load_fixture  # noqa: E402
from graphjin_env import (  # noqa: E402
    Completion,
    StepEnvironment,
    StepError,
    StepState,
    Turn,
    executor_reply,
    group_advantages,
    group_rollout,
    group_rollouts,
    lockstep_rollouts,
    output_schema,
    program_from_reply,
    reply_contract,
    rollout_episode,
    run_episode,
    training_sequence,
)
from graphjin_env.reply import check_reply, reply_from_call  # noqa: E402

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
        }
        refused = {
            "bare": program,
            "json_fenced": "```json\n" + json.dumps({"javascriptCode": program}) + "\n```",
            "js_fenced": "```javascript\n" + program + "\n```",
            "empty_code": json.dumps({"javascriptCode": "  "}),
            "not_an_object": json.dumps([program]),
        }
        for name, text in accepted.items():
            self.assertEqual(program_from_reply(text).strip(), program.strip(), name)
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

    def test_a_tool_call_to_the_output_function_is_the_reply(self) -> None:
        # Inkling on Tinker answered with native tool calls; the output
        # function's arguments are the reply, any other call is refused.
        observation = load_fixture("executor_function.json")["observation"]
        arguments = json.dumps({"javascriptCode": PASSING})
        self.assertTrue(check_reply(observation, reply_from_call("__axOutput", arguments))[0])
        self.assertTrue(check_reply(observation, reply_from_call("__axOutput", {"javascriptCode": PASSING}))[0])
        direct = reply_from_call("query_catalog", '{"id": "table:app:main.payments"}')
        self.assertFalse(check_reply(observation, direct)[0])
        self.assertEqual(json.loads(direct), {"name": "query_catalog",
                                              "arguments": {"id": "table:app:main.payments"}})

    def test_check_reply_uses_the_stage(self) -> None:
        observation = load_fixture("executor_json_schema.json")["observation"]
        self.assertTrue(check_reply(observation, executor_reply(PASSING))[0])
        self.assertFalse(check_reply(observation, PASSING)[0])


class RolloutTest(FakeServerCase):
    def test_rollout_keeps_every_turn_and_the_reward(self) -> None:
        answers = iter([PASSING, executor_reply(LOOKING), executor_reply(PASSING)])

        def complete(state: StepState) -> Completion:
            return Completion(next(answers), prompt_tokens=11, completion_tokens=7,
                              prompt_ids=[1, 2], completion_ids=[3], logprobs=[-0.5])

        rollout = rollout_episode(StepEnvironment(self.url), "count-tickets", complete)
        self.assertTrue(rollout.done)
        self.assertEqual(rollout.reward, 1.0)
        self.assertEqual([turn.stage for turn in rollout.turns], ["executor"] * 3)
        first, retry, second = rollout.turns
        # The refused bare program is asked again with the correction appended,
        # so the retry's conversation extends the first one.
        self.assertEqual(retry.messages[: len(first.messages)], first.messages)
        self.assertEqual(retry.messages[-2], {"role": "assistant", "content": PASSING})
        self.assertIn("Invalid Field", retry.messages[-1]["content"])
        # A fresh executor turn is re-rendered and does not.
        self.assertNotEqual(second.messages[: len(retry.messages)], retry.messages)
        self.assertEqual(first.completion_ids, [3])
        self.assertEqual(first.response_format["type"], "json_schema")
        self.assertTrue(all(turn.trained for turn in rollout.turns))
        self.assertEqual(self.fake.reported_tokens, [(11, 7)] * 3)

    def test_run_episode_still_returns_the_final_state(self) -> None:
        state = run_episode(StepEnvironment(self.url), "count-tickets", lambda _: executor_reply(PASSING))
        self.assertIsInstance(state, StepState)
        self.assertTrue(state.done and state.passed)

    def test_group_rollout_still_returns_final_states(self) -> None:
        group = group_rollout(self.url, "count-tickets", 3, lambda _: executor_reply(PASSING), concurrency=2)
        self.assertEqual([state.reward for state in group], [1.0, 1.0, 1.0])
        self.assertTrue(all(isinstance(state, StepState) for state in group))
        self.assertEqual(group_advantages(group), [0.0, 0.0, 0.0])


class RetryTest(FakeServerCase):
    server_options = {"fail_step": {1: 410, 2: 504}}

    def test_a_lost_episode_is_run_again(self) -> None:
        group = group_rollouts(self.url, "count-tickets", 1, lambda _: executor_reply(PASSING), retries=2)
        self.assertEqual(group[0].attempts, 3)
        self.assertEqual(group[0].reward, 1.0)
        self.assertEqual(self.fake.open, 0)

    def test_a_group_with_a_hole_is_an_error(self) -> None:
        with self.assertRaises(StepError):
            group_rollouts(self.url, "count-tickets", 1, lambda _: executor_reply(PASSING), retries=0)


class PoolTest(FakeServerCase):
    server_options = {"pool": 2, "reset_wait": 2.0}

    def test_groups_never_hold_more_episodes_than_the_pool(self) -> None:
        barrier = threading.Barrier(2)

        def group() -> None:
            barrier.wait()
            group_rollouts(self.url, "count-tickets", 4, lambda _: executor_reply(PASSING), concurrency=8)

        threads = [threading.Thread(target=group) for _ in range(2)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join(30)
        self.assertLessEqual(self.fake.max_open, 2)
        self.assertEqual(self.fake.reset_calls, 8)

    def test_lockstep_works_in_waves_and_keeps_order(self) -> None:
        tasks = ["count-tickets", "count-accounts"] * 3  # six episodes, pool of two
        batches: list[int] = []

        def complete_batch(states: list[StepState]) -> list[str]:
            batches.append(len(states))
            return [executor_reply(PASSING if state.slug == "count-tickets" else FAILING) for state in states]

        rollouts = lockstep_rollouts(self.url, tasks, complete_batch)
        self.assertEqual([rollout.task for rollout in rollouts], tasks)
        self.assertEqual([rollout.reward for rollout in rollouts], [1.0, 0.0] * 3)
        self.assertLessEqual(self.fake.max_open, 2)
        self.assertTrue(all(size <= 2 for size in batches))

    def test_batching_past_the_pool_is_what_deadlocks(self) -> None:
        # The failure lockstep exists to prevent: open the whole batch first.
        env = StepEnvironment(self.url)
        env.reset("count-tickets")
        env.reset("count-tickets")
        with self.assertRaises(StepError):
            env.reset("count-tickets")


class SequenceTest(unittest.TestCase):
    """The one-sequence layout, with a tokenizer whose ids are characters."""

    @staticmethod
    def render(messages: list[dict[str, str]]) -> list[int]:
        text = "".join(f"<{m['role']}>{m['content']}</s>" for m in messages) + "<assistant>"
        return [ord(c) for c in text]

    def turn(self, index: int, messages: list[dict[str, str]], reply: str, stage: str = "executor") -> Turn:
        return Turn(index=index, stage=stage, messages=messages, functions=None, response_format=None,
                    completion=reply, prompt_ids=self.render(messages),
                    completion_ids=[ord(c) for c in reply + "</s>"], logprobs=[-1.0] * (len(reply) + 4))

    def test_a_retry_extends_the_sequence_and_a_fresh_turn_ends_it(self) -> None:
        first_messages = [{"role": "system", "content": "S"}, {"role": "user", "content": "Q"}]
        retry_messages = first_messages + [{"role": "assistant", "content": "bad"},
                                           {"role": "user", "content": "fix it"}]
        fresh_messages = [{"role": "system", "content": "S"}, {"role": "user", "content": "Q with log"}]
        turns = [
            self.turn(0, first_messages, "bad"),
            self.turn(1, retry_messages, '{"javascriptCode":"x"}'),
            self.turn(2, fresh_messages, '{"javascriptCode":"y"}'),
        ]
        sequence = training_sequence(turns)
        self.assertEqual(sequence.turns_used, 2)
        self.assertEqual(sequence.turns_trained, 3)
        self.assertEqual(sequence.prompt_ids, turns[0].prompt_ids)
        # Prompt + completion is exactly the retry turn's prompt + its reply.
        self.assertEqual(sequence.prompt_ids + sequence.completion_ids,
                         turns[1].prompt_ids + turns[1].completion_ids)
        inserted = "".join(chr(i) for i, m in zip(sequence.completion_ids, sequence.completion_mask) if m == 0)
        self.assertEqual(inserted, "<user>fix it</s><assistant>")
        self.assertEqual(len(sequence.logprobs), len(sequence.completion_ids))

    def test_untrained_stages_are_left_out(self) -> None:
        responder = self.turn(0, [{"role": "user", "content": "say it"}], "{}", stage="responder")
        self.assertIsNone(training_sequence([responder]))

    def test_turns_without_tokens_are_refused_not_guessed(self) -> None:
        turn = Turn(index=0, stage="executor", messages=[], functions=None, response_format=None, completion="x")
        with self.assertRaises(ValueError):
            training_sequence([turn])


if __name__ == "__main__":
    unittest.main()
