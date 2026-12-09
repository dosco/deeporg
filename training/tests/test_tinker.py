"""The Tinker adapter, run by the Tinker cookbook's own rollout and data code.

Sampling on Tinker is paid, so the policy is a stand-in ``TokenCompleter`` that
writes its replies in real tokens. Everything else is the cookbook's: the
``qwen3`` renderer over the tiny model's tokenizer (rendering observations and
parsing replies), ``do_group_rollout`` with the builder's retry strategy,
``compute_advantages`` and ``assemble_training_data`` that turn trajectories
into the datums Tinker trains on, and ``FromConversationFileBuilder`` for SFT.

Skipped unless the cookbook and the tiny test model are available::

    pip install -e 'training[tinker]'
"""

from __future__ import annotations

import asyncio
import json
import os
import sys
import tempfile
import unittest

HERE = os.path.dirname(__file__)
sys.path.insert(0, os.path.join(HERE, ".."))
sys.path.insert(0, HERE)

try:
    from huggingface_hub import snapshot_download
    from tinker_cookbook import renderers
    from tinker_cookbook.completers import TokenCompleter, TokensWithLogprobs
    from tinker_cookbook.rl.data_processing import assemble_training_data, compute_advantages, trajectory_to_data
    from tinker_cookbook.rl.rollouts import do_group_rollout
    from tinker_cookbook.tokenizer_utils import get_tokenizer

    MODEL = snapshot_download("trl-internal-testing/tiny-Qwen2ForCausalLM-2.5", local_files_only=True)
except Exception as error:  # pragma: no cover - environment dependent
    MODEL = None
    SKIP_REASON = f"the Tinker cookbook or the tiny test model is unavailable: {error}"
else:
    SKIP_REASON = ""

    class ScriptedCompleter(TokenCompleter):
        """Answers with the first script entry whose trigger appears in the prompt."""

        def __init__(self, tokenizer, renderer, script):
            self.tokenizer = tokenizer
            self.stop = renderer.get_stop_sequences()
            self.script = script
            self.calls = 0

        async def __call__(self, model_input, stop, *, max_tokens=None):
            self.calls += 1
            prompt = self.tokenizer.decode(model_input.to_ints())
            reply, reason = next((reply, reason) for trigger, reply, reason in self.script(self.calls)
                                 if trigger is None or trigger in prompt)
            ids = self.tokenizer(reply, add_special_tokens=False)["input_ids"]
            if reason != "length":
                ids = ids + list(self.stop)
            await asyncio.sleep(0.01)
            return TokensWithLogprobs(tokens=ids, maybe_logprobs=[-0.5] * len(ids), stop_reason=reason)

from fake_step_server import CORRECTION, FakeStepServer  # noqa: E402
from graphjin_env import executor_reply  # noqa: E402

PASSING = ('const res = await execute_graphql({query: "query { support_tickets { count_id } }"});\n'
           'await final({status: "answered", answer: String(res.data.support_tickets[0].count_id)});')
EXPLORE = 'const r = await execute_graphql({query: "query { support_tickets { id } }"});'
SECOND_TURN_MARK = "Result:\n"  # only a later turn's action log shows a result


@unittest.skipIf(MODEL is None, SKIP_REASON)
class TinkerEnvTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tokenizer = get_tokenizer(MODEL)
        self.renderer = renderers.get_renderer("qwen3", tokenizer=self.tokenizer)

    def serve(self, **options) -> str:
        self.fake = FakeStepServer(tasks=["count-tickets"], **options)
        url = self.fake.start()
        self.addCleanup(self.fake.stop)
        import graphjin_env_integrations.tinker.env as module

        module._Limits._by_key.clear()
        module._Limits._sizes.clear()
        return url

    def group(self, url: str, size: int, script, **options):
        from graphjin_env_integrations.tinker import DeepORGGroupBuilder

        builder = DeepORGGroupBuilder(env_url=url, task="count-tickets", group_size=size,
                                      renderer=self.renderer, **options)
        policy = ScriptedCompleter(self.tokenizer, self.renderer, script)
        return asyncio.run(do_group_rollout(builder, policy)), policy

    def test_one_reward_per_episode_and_every_turn_trained(self) -> None:
        url = self.serve(pool=2)
        assert SECOND_TURN_MARK in self.fake._second[-1]["content"]
        assert SECOND_TURN_MARK not in self.fake._first["messages"][-1]["content"]

        def script(call):
            # Attempt one is refused twice (reward 0). Attempt two explores,
            # gets a re-rendered second turn, then answers (reward 1).
            first = "SELECT 1" if call == 1 else executor_reply(EXPLORE)
            return [(CORRECTION, "still not a program", "stop"),
                    (SECOND_TURN_MARK, executor_reply(PASSING), "stop"),
                    (None, first, "stop")]

        group, _ = self.group(url, 2, script)
        totals = sorted(group.get_total_rewards())
        self.assertEqual(totals, [0.0, 1.0])
        self.assertEqual(self.fake.open, 0)

        by_reward = {sum(t.reward for t in traj.transitions): traj for traj in group.trajectories_G}
        refused, answered = by_reward[0.0], by_reward[1.0]
        # The reward sits on the last step only; earlier steps earn nothing.
        self.assertEqual([t.reward for t in answered.transitions], [0.0, 1.0])
        self.assertEqual([t.episode_done for t in answered.transitions], [False, True])

        # The cookbook's own split: a parse retry extends the prompt it
        # corrects (one datum), a re-rendered executor turn does not (two).
        self.assertEqual(len(trajectory_to_data(refused, 1.0)), 1)
        self.assertEqual(len(trajectory_to_data(answered, 1.0)), 2)
        advantages = compute_advantages([group])
        data, _ = assemble_training_data([group], advantages)
        self.assertEqual(len(data), 3)
        self.assertEqual(sorted(float(a) for a in advantages[0]), [-0.5, 0.5])

        # The server was told how many tokens each reply was sampled from.
        prompt_tokens, completion_tokens = self.fake.reported_tokens[0]
        self.assertGreater(prompt_tokens, 1000)
        self.assertGreater(completion_tokens, 0)

    def test_a_reply_cut_off_gives_the_world_back(self) -> None:
        url = self.serve(pool=1)
        group, _ = self.group(url, 1, lambda call: [(None, executor_reply(PASSING)[:40], "length")])
        self.assertEqual(group.get_total_rewards(), [0.0])
        self.assertEqual(self.fake.open, 0)
        self.assertEqual(self.fake.completions, [], "a cut-off reply is never sent")

    def test_a_tool_call_reaches_the_server(self) -> None:
        # The renderer moves a native tool call out of the message text; the
        # first live Tinker run sent the server the empty text instead.
        url = self.serve(pool=1)
        output_call = ('<tool_call>\n' + json.dumps({"name": "__axOutput",
                                                     "arguments": {"javascriptCode": PASSING}}) + '\n</tool_call>')
        group, _ = self.group(url, 1, lambda call: [(None, output_call, "stop")])
        self.assertEqual(group.get_total_rewards(), [1.0])

        url = self.serve(pool=1)
        direct_call = '<tool_call>\n{"name": "query_catalog", "arguments": {"id": "table:x"}}\n</tool_call>'
        group, _ = self.group(url, 1, lambda call: [(None, direct_call, "stop")])
        self.assertEqual(group.get_total_rewards(), [0.0])
        sent = [text for _, _, text in self.fake.completions]
        self.assertTrue(sent and all('"query_catalog"' in text for text in sent), sent)
        self.assertEqual(self.fake.open, 0)

    def test_a_group_larger_than_the_pool_waits_for_worlds(self) -> None:
        url = self.serve(pool=2, reset_wait=10.0)
        group, _ = self.group(url, 5, lambda call: [(None, executor_reply(PASSING), "stop")])
        self.assertEqual(group.get_total_rewards(), [1.0] * 5)
        self.assertLessEqual(self.fake.max_open, 2)
        self.assertEqual(self.fake.reset_calls, 5)
        self.assertEqual(self.fake.open, 0)

    def test_a_lost_episode_is_played_again(self) -> None:
        url = self.serve(pool=2, fail_step={1: 410})
        group, _ = self.group(url, 2, lambda call: [(None, executor_reply(PASSING), "stop")], retries=1)
        self.assertEqual(group.get_total_rewards(), [1.0, 1.0])
        self.assertEqual(self.fake.reset_calls, 3)
        self.assertEqual(self.fake.open, 0)

    def test_a_server_without_a_support_model_is_refused_clearly(self) -> None:
        from graphjin_env import StepError

        url = self.serve(pool=1, support=False)
        with self.assertRaisesRegex(StepError, "--support-model"):
            self.group(url, 1, lambda call: [(None, executor_reply(PASSING), "stop")], retries=0)
        self.assertEqual(self.fake.open, 0)


@unittest.skipIf(MODEL is None, SKIP_REASON)
class TinkerSFTTest(unittest.TestCase):
    def test_only_the_reply_carries_weight(self) -> None:
        from graphjin_env_integrations.tinker.train_sft import dataset_builder

        reply = executor_reply(PASSING)
        record = {"stage": "executor", "reply_contract": "json_schema", "messages": [
            {"role": "system", "content": "You write programs."},
            {"role": "user", "content": "example question"},
            {"role": "assistant", "content": "a few-shot example that must not be trained"},
            {"role": "user", "content": "how many tickets?"},
            {"role": "assistant", "content": reply},
        ]}
        with tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False) as handle:
            handle.write(json.dumps(record) + "\n")
        train, _ = dataset_builder(handle.name, MODEL, "qwen3", max_length=4096, batch_size=1)()
        datum = train.get_batch(0)[0]
        weights = datum.loss_fn_inputs["weights"].to_numpy() if hasattr(
            datum.loss_fn_inputs["weights"], "to_numpy") else datum.loss_fn_inputs["weights"].data
        targets = datum.loss_fn_inputs["target_tokens"]
        target_ids = targets.to_numpy() if hasattr(targets, "to_numpy") else targets.data
        trained = self.tokenizer_decode([int(t) for t, w in zip(target_ids, weights) if w > 0])
        self.assertIn('"javascriptCode"', trained)
        self.assertNotIn("few-shot", trained)

    def tokenizer_decode(self, ids: list[int]) -> str:
        return get_tokenizer(MODEL).decode(ids)

    def test_a_file_smaller_than_one_batch_is_refused_before_any_call(self) -> None:
        # The cookbook drops a partial batch, so this file would start a session
        # that trains nothing; found on the first live Tinker run (8 records,
        # batch_size fixed at 32).
        from graphjin_env_integrations.tinker import train_sft

        with tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False) as handle:
            for _ in range(2):
                handle.write(json.dumps({"messages": [{"role": "user", "content": "q"},
                                                      {"role": "assistant", "content": "a"}]}) + "\n")
        with self.assertRaises(SystemExit) as raised:
            train_sft.main([f"file_path={handle.name}", "batch_size=4", "log_path=/nonexistent"])
        self.assertIn("batch_size=2 or less", str(raised.exception))


@unittest.skipIf(MODEL is None, SKIP_REASON)
class TinkerRLConfigTest(unittest.TestCase):
    def test_dataset_fields_can_be_set_from_the_command_line(self) -> None:
        # chz refuses sub-parameters of a parameter that holds a built value;
        # the first live run could not shrink its groups.
        from graphjin_env_integrations.tinker.train_rl import build_config_blueprint

        blueprint = build_config_blueprint("Qwen/Qwen3-8B", "http://127.0.0.1:8290")
        blueprint.make_from_argv(["dataset_builder.group_size=4", "dataset_builder.groups_per_batch=2",
                                  "dataset_builder.tasks=3", "dataset_builder.max_turns=5", "log_path=/tmp/x"])
        built = blueprint.make().dataset_builder
        self.assertEqual((built.group_size, built.groups_per_batch, built.tasks, built.max_turns),
                         (4, 2, 3, 5))
        self.assertEqual(built.env_url, "http://127.0.0.1:8290")
        self.assertEqual(built.renderer_name, "qwen3")


if __name__ == "__main__":
    unittest.main()
