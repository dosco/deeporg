import assert from "node:assert/strict";
import { setTimeout as pause } from "node:timers/promises";

const base = process.argv[2];
assert(base, "Pass the URL of a fresh agentic SaaS Ops demo.");
let cookie = "";
async function call(path, body, expected = 200) {
  const response = await fetch(new URL("/api/v1/" + path, base), {
    method: body === undefined ? "GET" : "POST",
    headers: { ...(cookie && { Cookie: cookie }), ...(body !== undefined && { "Content-Type": "application/json" }) },
    ...(body !== undefined && { body: JSON.stringify(body) }),
    signal: AbortSignal.timeout(150_000),
  });
  const result = await response.json();
  assert.equal(response.status, expected, JSON.stringify(result));
  if (response.headers.has("set-cookie")) cookie = response.headers.get("set-cookie").split(";")[0];
  return result;
}
const guide = (action, question) => call("demo/mrr", action ? { action, question } : undefined);

async function waitFor(step, transient) {
  let state;
  for (let i = 0; i < 65; i++) {
    state = await guide();
    if (state.step === step) return state;
    assert(transient.includes(state.step), `Expected ${step}, got ${JSON.stringify(state)}`);
    await pause(2000);
  }
  assert.fail(`Timed out waiting for ${step}: ${JSON.stringify(state)}`);
}

function verifyDollars(answer, cents) {
  const dollars = (cents / 100).toFixed(2).replace(/\.00$/, "");
  const output = answer.replaceAll(",", "");
  assert(new RegExp(`\\$\\s*${dollars.replace(".", "\\.")}(?:\\.00)?(?![0-9]|\\.[0-9])`).test(output) ||
    new RegExp(`\\b${dollars.replace(".", "\\.")}(?:\\.00)?\\s+(?:dollars|USD)\\b`, "i").test(output), answer);
}

assert.equal((await call("console/bootstrap")).mrr_guide, true);
await call("demo/mrr", undefined, 401);
await call("auth/session", { method: "demo" });
await call("demo/mrr", undefined, 401);
await call("auth/session", { method: "demo_mrr" });
const initial = await guide();
const comparison = initial.step === "start" ? await guide("start") : initial;
assert.equal(comparison.step, "draft", "Use a fresh demo with no prior walkthrough.");
const oracle = await call("graphql", { query: `query { subscriptions { status total: sum(column:mrr_cents) } }` });
assert(!oracle.errors, JSON.stringify(oracle));
const subscriptions = oracle.data.subscriptions;
const active = Number(subscriptions.find((group) => group.status === "active")?.total);
const sales = subscriptions.reduce((total, row) => total + Number(row.total), 0);
assert(Number.isSafeInteger(active) && active > 0 && sales > active);
verifyDollars(comparison.finance, active);
verifyDollars(comparison.sales, sales);
console.log(`Finance ${comparison.finance} and Sales ${comparison.sales} matched the database`);

const turn = await call("agent", {
  thread_id: comparison.thread,
  instruction: comparison.prompt,
});
assert.equal(turn.status, "needs_clarification", JSON.stringify(turn));
assert.match(turn.review?.question || "", /past.due|overdue|delinquen/i);
assert(turn.review.route === "Finance" || (!turn.review.route && turn.review.alternatives?.[0] === "Finance"), JSON.stringify(turn.review));
console.log(`Drafted and routed to Finance · ${turn.review.question}`);

const pending = await guide("send", "Compare the sum of mrr_cents in cents under each rule, excluding cancelled subscriptions");
assert.equal(pending.step, "authorize");
await call("demo/mrr", { action: "answer" }, 409);
assert.equal((await guide("authorize")).step, "answer");
const suggestion = await guide("suggest_answer");
assert.equal(suggestion.suggestion, "Only active subscriptions");
assert.equal((await guide()).step, "answer", "A model suggestion must leave the decision open");
console.log(`Reviewer assistance suggested “${suggestion.suggestion}”. The decision stayed open.`);
await guide("answer");
const resumed = await waitFor("align", ["waiting"]);
assert.equal(resumed.decision, "Only active subscriptions");
verifyDollars(resumed.answer, active);
console.log(`Background continuation · ${resumed.answer}`);

assert.equal((await guide("align")).step, "finance_endorse");
assert.equal((await call("agent/metrics")).organization_defaults.length, 0);
assert.equal((await guide("finance_endorse")).step, "sales_endorse");
await call("demo/mrr", { action: "publish" }, 409);
assert.equal((await call("agent/metrics")).organization_defaults.length, 0);
assert.equal((await guide("sales_endorse")).step, "publish");
assert.equal((await call("agent/metrics")).organization_defaults.length, 0);
assert.equal((await guide("publish")).step, "schedule");
const defaults = (await call("agent/metrics")).organization_defaults;
assert.equal(defaults.length, 1);
assert.match(defaults[0].calculation, /status.*active/);

const watch = await guide("schedule");
assert.equal(watch.step, "preview");
assert(watch.watch && watch.next);
await guide("preview");
const report = await waitFor("change", ["delivering"]);
verifyDollars(report.report, active);
assert.match(report.report, /\bactive\b/i);
assert(report.report_thread);
console.log(`Scheduled report · ${report.report}`);

assert.equal((await guide("change")).step, "preview_change");
assert.equal((await call("agent/metrics")).organization_defaults.length, 0);
await guide("preview_change");
const done = await waitFor("done", ["delivering"]);
assert(done.pause);
assert.equal((await guide()).step, "done");
const inbox = await call("graphql", { query: `query { gj_review { id kind status detail } }` });
const cards = inbox.data.gj_review.filter((item) => item.kind === "work_metric");
assert.equal(cards.length, 1);
assert.equal(cards[0].id, "binding_routine_" + watch.watch);
assert.equal(cards[0].status, "unavailable");
console.log("Changed Sales calculation paused the scheduled report and created one Inbox item");
