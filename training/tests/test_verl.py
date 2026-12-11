"""The verl agent loop, built by verl's own registry and checked with verl's own output conversion.

verl's rollout needs Linux GPUs and vLLM or SGLang, so the server manager here
is a fake that samples from the tiny model's tokenizer. Everything else is
verl's: the registry entry, ``AgentLoopBase`` with its Continuous Token
builder, ``TokenOutput``, and ``AgentLoopOutput.as_dict`` which turns the
output into the tensors verl trains on.

Skipped unless verl and the tiny test model are available::

    pip install -e 'training[verl]'
"""

from __future__ import annotations

import asyncio
import json
import os
import sys
import unittest

HERE = os.path.dirname(__file__)
sys.path.insert(0, os.path.join(HERE, ".."))
sys.path.insert(0, HERE)

try:
    from huggingface_hub import snapshot_download
    from omegaconf import OmegaConf
    from transformers import AutoTokenizer
    from verl.experimental.agent_loop.agent_loop import DictConfigWrap, _agent_loop_registry
    from verl.workers.rollout.replica import TokenOutput

    MODEL = snapshot_download("trl-internal-testing/tiny-Qwen2ForCausalLM-2.5", local_files_only=True)
except Exception as error:  # pragma: no cover - environment dependent
    MODEL = None
    SKIP_REASON = f"verl or the tiny test model is unavailable: {error}"
else:
    SKIP_REASON = ""

from fake_step_server import FakeStepServer  # noqa: E402
from graphjin_env import EpisodeGone, executor_reply, program_from_reply  # noqa: E402

# A reply the executor refuses: a JSON object with no javascriptCode.
REFUSED = json.dumps({"sql": "SELECT 1"})

PASSING = ('const res = await execute_graphql({query: "query { support_tickets { count_id } }"});\n'
           'await final({status: "answered", answer: String(res.data.support_tickets[0].count_id)});')


class FakeServerManager:
    """Stands in for verl's LLMServerClient: async generate(prompt_ids) -> TokenOutput."""

    def __init__(self, tokenizer, replies):
        self.tokenizer = tokenizer
        self.replies = list(replies)
        self.calls: list[list[int]] = []
        self.in_flight = 0
        self.max_in_flight = 0

    async def generate(self, request_id, *, prompt_ids, sampling_params, **_):
        self.calls.append(list(prompt_ids))
        self.in_flight += 1
        self.max_in_flight = max(self.max_in_flight, self.in_flight)
        try:
            await asyncio.sleep(0.01)
            text = self.replies.pop(0) if self.replies else REFUSED
            ids = self.tokenizer(text, add_special_tokens=False)["input_ids"] + [self.tokenizer.eos_token_id]
            return TokenOutput(token_ids=ids, log_probs=[-0.5] * len(ids), stop_reason="completed")
        finally:
            self.in_flight -= 1


@unittest.skipIf(MODEL is None, SKIP_REASON)
class VerlAgentLoopTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeStepServer(tasks=["count-tickets", "count-accounts"], pool=2, support=True)
        self.url = self.fake.start()
        self.tokenizer = AutoTokenizer.from_pretrained(MODEL)

    def tearDown(self) -> None:
        self.fake.stop()

    def loop(self, replies, *, prompt_length=16384, response_length=512, **options):
        import hydra

        import graphjin_env_integrations.verl.agent_loop  # noqa: F401 - registers "deeporg"

        self.assertIn("deeporg", _agent_loop_registry)
        config = OmegaConf.create({
            "actor_rollout_ref": {"rollout": {"prompt_length": prompt_length, "response_length": response_length}},
            "data": {"truncation": "error"},
        })
        manager = FakeServerManager(self.tokenizer, replies)
        # The same instantiate call verl's AgentLoopWorker makes, with the
        # registry entry plus the options a user puts in the agent loop yaml.
        entry = {**_agent_loop_registry["deeporg"], "env_url": self.url, **options}
        loop = hydra.utils.instantiate(
            config=entry, trainer_config=DictConfigWrap(config=config), server_manager=manager,
            tokenizer=self.tokenizer, processor=None, dataset_cls=None,
            data_config=DictConfigWrap(config.data), hf_model_type="qwen2",
        )
        return loop, manager

    @staticmethod
    def sample(slug: str) -> dict:
        # The row shape graphjin_env_integrations.verl.dataset writes (Ax's example_rows).
        return {"raw_prompt": [{"role": "user", "content": json.dumps({"slug": slug})}],
                "extra_info": {"example": {"slug": slug}, "index": 0}}

    def test_a_refused_reply_and_its_retry_become_one_masked_sequence(self) -> None:
        loop, manager = self.loop([REFUSED, executor_reply(PASSING)])
        output = asyncio.run(loop.run({"temperature": 1.0}, **self.sample("count-tickets")))

        self.assertEqual(output.reward_score, 1.0)
        self.assertEqual(output.num_turns, 2)
        self.assertEqual(output.extra_fields["deeporg_coverage"], 1.0)
        # The server saw text decoded from the sampled tokens, and graded it.
        self.assertEqual([stage for _, stage, _ in self.fake.completions], ["executor", "executor"])
        self.assertIsNotNone(program_from_reply(self.fake.completions[1][2]))

        # The retry prompt extends the first: prompt, first reply, then the
        # correction the server inserted (mask 0), then the second reply.
        first, second = manager.calls
        self.assertEqual(output.prompt_ids, first)
        sampled = [len(self.tokenizer(REFUSED, add_special_tokens=False)["input_ids"]) + 1,
                   len(self.tokenizer(executor_reply(PASSING), add_special_tokens=False)["input_ids"]) + 1]
        self.assertEqual(sum(output.response_mask), sum(sampled))
        self.assertEqual(output.response_mask[: sampled[0]], [1] * sampled[0])
        self.assertEqual(output.response_mask[-sampled[1]:], [1] * sampled[1])
        self.assertIn(0, output.response_mask)
        self.assertEqual(first + output.response_ids[: len(second) - len(first)], second)
        self.assertEqual(self.fake.reported_tokens[0], (len(first), sampled[0]))

        # verl's own conversion: the reward lands on the last response token.
        tensors = output.as_dict()
        self.assertEqual(tuple(tensors["responses"].shape), (len(output.response_ids),))
        self.assertEqual(tuple(tensors["rollout_log_probs"].shape), (len(output.response_ids),))
        self.assertEqual(float(tensors["rm_scores"][-1]), 1.0)
        self.assertEqual(float(tensors["rm_scores"].sum()), 1.0)

    def test_a_later_turn_is_played_but_not_trained(self) -> None:
        explore = executor_reply('const r = await execute_graphql({query: "query { support_tickets { id } }"});')
        loop, manager = self.loop([explore, executor_reply(PASSING)])
        output = asyncio.run(loop.run({}, **self.sample("count-tickets")))
        self.assertEqual(output.reward_score, 1.0)
        self.assertEqual(output.num_turns, 2)
        self.assertEqual(output.extra_fields["deeporg_coverage"], 0.5)
        self.assertEqual(output.prompt_ids, manager.calls[0])
        self.assertEqual(output.response_mask, [1] * len(output.response_ids))

    def test_too_long_a_first_prompt_is_a_config_error(self) -> None:
        loop, _ = self.loop([executor_reply(PASSING)], prompt_length=64)
        with self.assertRaisesRegex(ValueError, "prompt_length"):
            asyncio.run(loop.run({}, **self.sample("count-tickets")))
        self.assertEqual(self.fake.open, 0)

    def test_many_loops_at_once_stay_within_the_pool(self) -> None:
        loop, manager = self.loop([executor_reply(PASSING)] * 6)

        async def batch():
            return await asyncio.gather(*(loop.run({}, **self.sample(slug))
                                          for slug in ["count-tickets", "count-accounts"] * 3))

        outputs = asyncio.run(batch())
        self.assertEqual(len(outputs), 6)
        self.assertLessEqual(self.fake.max_open, 2)
        self.assertEqual(self.fake.reset_calls, 6)
        self.assertEqual(sorted(o.reward_score for o in outputs), [1.0] * 6)

    def test_a_lost_episode_is_played_again(self) -> None:
        self.fake.fail_step = {1: 410}
        loop, _ = self.loop([executor_reply(PASSING), executor_reply(PASSING)])
        output = asyncio.run(loop.run({}, **self.sample("count-tickets")))
        self.assertEqual(output.reward_score, 1.0)
        self.assertEqual(self.fake.reset_calls, 2)

        self.fake.fail_step = {3: 410, 4: 410}
        loop, _ = self.loop([executor_reply(PASSING)] * 2, retries=1)
        with self.assertRaises(EpisodeGone):
            asyncio.run(loop.run({}, **self.sample("count-tickets")))


if __name__ == "__main__":
    unittest.main()
