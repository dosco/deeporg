import { test } from "vitest";
import assert from "node:assert/strict";
import { tasksFor, score } from "./tasks.mjs";

test("both roles use the same tasks as the combined session", () => {
  const admin = tasksFor("admin"), member = tasksFor("member");
  assert.equal(admin.length, 6);
  assert.equal(member.length, 6);
  assert.deepEqual(new Set([...admin, ...member]), new Set(tasksFor("all")));
  assert.throws(() => tasksFor("unrecognized"));
});

test("one minute includes the boundary and never excuses a wrong action", () => {
  const task = tasksFor("member")[0];
  const saved = { saved: true };
  assert.deepEqual(score(task, saved, task.answer, 60000), { task: task.title, outcome: "pass", ms: 60000 });
  assert.equal(score(task, saved, task.answer, 60000.1).outcome, "slow");
  assert.equal(score(task, saved, "wrong", 90000).outcome, "wrong_answer");
  assert.equal(score(task, {}, task.answer, 1000).outcome, "incomplete");
  assert.equal(score(task, { saved: true, stuck: true }, task.answer, 1000).outcome, "incomplete");
  assert.equal(score(task, { incorrect: true, stuck: true }, task.answer, 1000).outcome, "wrong_action");
  assert.equal(score(task, { saved: true, incorrect: true }, task.answer, 1).outcome, "wrong_action");
});
