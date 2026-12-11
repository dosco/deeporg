"""The TRL adapter, run through TRL's real GRPOTrainer against the fake step server.

Skipped unless TRL and its tiny test model are available::

    pip install -e 'training[trl]'
    python3 -c "from huggingface_hub import snapshot_download as s; s('trl-internal-testing/tiny-Qwen2ForCausalLM-2.5')"
"""

from __future__ import annotations

import json
import os
import sys
import tempfile
import unittest

HERE = os.path.dirname(__file__)
sys.path.insert(0, os.path.join(HERE, ".."))
sys.path.insert(0, HERE)

try:
    import torch
    from datasets import Dataset
    from huggingface_hub import snapshot_download
    from trl import GRPOConfig, GRPOTrainer

    MODEL = snapshot_download("trl-internal-testing/tiny-Qwen2ForCausalLM-2.5", local_files_only=True)
except Exception as error:  # pragma: no cover - environment dependent
    MODEL = None
    SKIP_REASON = f"TRL or its tiny test model is unavailable: {error}"
else:
    SKIP_REASON = ""

from fake_step_server import FakeStepServer  # noqa: E402
from graphjin_env import Completion, Observation, executor_reply, program_from_reply  # noqa: E402

PASSING = ('const res = await execute_graphql({query: "query { support_tickets { count_id } }"});\n'
           'await final({status: "answered", answer: String(res.data.support_tickets[0].count_id)});')


@unittest.skipIf(MODEL is None, SKIP_REASON)
class TRLGRPOTest(unittest.TestCase):
    def setUp(self) -> None:
        self.fake = FakeStepServer(tasks=["count-tickets", "count-accounts"], pool=2, support=True)
        self.url = self.fake.start()

    def tearDown(self) -> None:
        self.fake.stop()

    def trainer(self, **overrides) -> "GRPOTrainer":
        from graphjin_env_integrations.trl import HFPolicy, deeporg_reward, make_rollout_func

        self.prompts_seen: list[list[str]] = []
        self.sampled: list[Completion] = []

        def policy(trainer):
            model = HFPolicy.from_trainer(trainer)
            tokenizer = trainer.processing_class

            def complete(states: list[Observation]) -> list[Completion]:
                # One attempt per group answers with a correct program written
                # in real tokens, the other is the model's own sample: rewards
                # then differ inside the group, which is the only way a GRPO
                # step moves the weights. An Ax observation does not say which
                # episode it belongs to, so this goes by position in the wave:
                # the second episode answers at once and leaves, and the
                # first stays first while its samples run without an answer.
                out = []
                for position, state in enumerate(states):
                    sampled = model([state])[0]
                    if position % 2:
                        text = executor_reply(PASSING)
                        ids = tokenizer(text, add_special_tokens=False)["input_ids"] + [tokenizer.eos_token_id]
                        sampled = Completion(text, prompt_tokens=len(sampled.prompt_ids), completion_tokens=len(ids),
                                             prompt_ids=sampled.prompt_ids, completion_ids=ids,
                                             logprobs=[-1.0] * len(ids))
                    out.append(sampled)
                self.sampled.extend(out)
                return out

            return complete

        rollout_func = make_rollout_func(self.url, policy=policy)

        def recording(prompts, trainer):
            self.prompts_seen.append(list(prompts))
            return rollout_func(prompts, trainer)

        args = dict(
            output_dir=tempfile.mkdtemp(), num_generations=2, per_device_train_batch_size=2,
            max_steps=1, max_completion_length=48, temperature=1.0, learning_rate=1e-3,
            logging_steps=1, save_strategy="no", report_to="none", use_cpu=True,
        )
        args.update(overrides)
        return GRPOTrainer(
            model=MODEL, reward_funcs=deeporg_reward,
            train_dataset=Dataset.from_list([{"prompt": "count-tickets"}, {"prompt": "count-accounts"}]),
            rollout_func=recording, args=GRPOConfig(**args),
        )

    def test_a_grpo_step_trains_on_the_environments_reward(self) -> None:
        trainer = self.trainer()
        before = {name: param.detach().clone() for name, param in trainer.model.named_parameters()}
        trainer.train()

        # TRL hands over one prompt per completion it expects: a task repeated
        # num_generations times. Each became its own episode.
        self.assertEqual(len(self.prompts_seen), 1)
        prompts = self.prompts_seen[0]
        self.assertEqual(len(prompts), 2)
        self.assertEqual(len(set(prompts)), 1, "a group must be attempts at one task")
        self.assertEqual(self.fake.reset_calls, 2)
        self.assertLessEqual(self.fake.max_open, 2)

        # Every reply the server saw went through the executor's real parse
        # rule. The scripted reply passes; the tiny model's random samples
        # never call final(), so its attempt ends unanswered with reward 0.
        accepted = [text for _, stage, text in self.fake.completions
                    if stage == "executor" and program_from_reply(text) is not None]
        self.assertIn(executor_reply(PASSING), accepted, "the scripted reply was not accepted")

        history = [entry for entry in trainer.state.log_history if "reward" in entry]
        self.assertEqual(len(history), 1)
        self.assertAlmostEqual(history[0]["reward"], 0.5)
        self.assertGreater(history[0]["reward_std"], 0.0)
        moved = any(not torch.equal(before[name], param.detach())
                    for name, param in trainer.model.named_parameters())
        self.assertTrue(moved, "a group whose rewards differ must move the weights")


@unittest.skipIf(MODEL is None, SKIP_REASON)
class TRLSFTRowsTest(unittest.TestCase):
    def write(self, records: list[dict]) -> str:
        import json

        handle = tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False)
        with handle:
            for record in records:
                handle.write(json.dumps(record) + "\n")
        return handle.name

    def test_rows_put_only_the_reply_in_the_completion(self) -> None:
        from axllm.train.trl import sft_dataset

        from graphjin_env_integrations.trl.sft import load_records

        messages = [{"role": "system", "content": "s"}, {"role": "user", "content": "example"},
                    {"role": "assistant", "content": "a few-shot example"}, {"role": "user", "content": "q"},
                    {"role": "assistant", "content": executor_reply(PASSING)}]
        rows = sft_dataset(load_records(self.write([{"stage": "executor", "messages": messages}])))
        self.assertEqual(rows[0]["prompt"], messages[:-1])
        self.assertEqual(rows[0]["completion"], messages[-1:])

    def test_a_target_the_executor_would_refuse_is_rejected(self) -> None:
        from graphjin_env_integrations.trl.sft import load_records

        for target in (json.dumps({"sql": "SELECT 1"}), json.dumps([PASSING])):
            path = self.write([{"stage": "executor", "messages": [
                {"role": "user", "content": "q"}, {"role": "assistant", "content": target}]}])
            with self.assertRaisesRegex(ValueError, "not a reply the executor accepts"):
                load_records(path)


if __name__ == "__main__":
    unittest.main()
