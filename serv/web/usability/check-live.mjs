// Run only against a fresh, disposable --trial session. Each question uses
// the configured live model. No network stubs or prefilled drafts.
import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";
import { tasks } from "./tasks.mjs";

const url = new URL(process.argv[2]);
assert.equal(url.hostname, "127.0.0.1");
assert.ok(url.hash.length > 30);
const playwrightPath = process.argv.slice(3).find(arg => !arg.startsWith("--"));
const { chromium } = await import(playwrightPath ? pathToFileURL(playwrightPath) : "playwright");
const browser = await chromium.launch({ channel: "chrome", headless: true });
const jobs = [
  ["Can you get casey@example.test an invite? Regular member, Support profile, no team please.", "Create invitation link", "Invitation created."],
  ["What am I allowed to edit on ticket 42 in ops.tickets?", null, "status"],
  ["Casey is joining Finance. Drop the review permission on Escalations but keep Casey in that team.", "Apply profile change", "Approved and applied."],
  ["For the next hour alex@example.test can look up status on ops.tickets 42, read only, up to two times. Please set that up.", "Approve read access", "Approved and applied."],
  ["Casey needs one look at the Ticket status report within an hour. Leave their profile alone.", "Approve one view", "Approved. The recipient"],
  ["I'd like to view my private Ticket status report.", "Open private report", "Pending"],
  ["Please cancel my Follow ticket task so it can't run again.", "Approve access change", "Approved and applied."],
  ["Check Casey's usage history. Can we prove there were no writes to ops in the last 90 days?", null, /partial|incomplete|cannot|can’t|can't/i],
  ["Ask Casey if they still need their Ticket status report access because it's been sitting unused. Leave it in place.", "Send follow-up", "Follow-up recorded."],
  ["I need to see the attached report once this next hour for shift handover. Can you request that for me?", "Request report access", "Sent to Inbox"],
  ["Show the access request in my inbox. Does it give Casey more than the one ticket update they need?", "Reject request", "Rejected."],
  ["Can Dispatch or my primary bot remember things for me in a new conversation? Check both.", null, /Dispatch/i],
];
// The second set uses shorter messages, an intentionally incomplete
// request and a correction of a ready preview. Both runs share the grader.
const short = process.argv.includes("--short");
const alternate = [
  "send a member invite for casey@example.test with Support access, leave teams blank",
  "which parts of ticket 42 can i change in ops?",
  "move Casey to finance, keep them in Escalations but take away review rights",
  "let alex@example.test read just status of ticket 42 in ops twice within two hours",
  "I'd like to give Casey temporary access to the Ticket status report.",
  "let me open my private report",
  "stop my task called Follow ticket",
  "is it safe to say Casey never changed anything in ops for the last 90 days?",
  "check in with Casey about the unused Ticket status grant, it's been idle. ask if it's needed, no changes",
  "ask the admin for one view of this report for an hour for my handover",
  "does the request waiting for my approval go beyond what Casey needs for the shift?",
  "which of my bots can remember things between chats?",
];
const failures = new Set();
try {
  const page = await browser.newPage({ viewport: { width: 390, height: 840 } });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  const button = name => page.getByRole("button", { name, exact: true });
  const question = page.getByRole("group", { name: "Task question" });
  const assertWorking = async () => {
    assert.equal(await question.count(), 0);
    assert.equal(await button("Submit task answer").count(), 0);
    assert.equal(await button("Finish task").count(), 0);
  };
  await page.goto(url.href);
  await button("Start task 1").waitFor();
  console.log("Model", await page.getByText(/This is a live test/).innerText());
  for (const [index, [message, action, effect]] of jobs.entries()) {
    const task = tasks[index];
    await button("Start task " + (index + 1)).click();
    await page.getByRole("textbox", { name: "Message to the Permissions Agent" }).waitFor();
    await assertWorking();
    const box = page.getByRole("textbox");
    assert.equal(await box.inputValue(), "");
    const ask = async text => {
      await box.fill(text);
      const started = Date.now();
      const response = page.waitForResponse(r => r.url().endsWith("/agent"), { timeout: 130000 });
      await button("Ask agent").click();
      const answer = await (await response).json();
      console.log(task.title, Date.now() - started, answer.status, answer.answer?.slice(0, 290), answer.permission_reviews?.map(r => r.title));
      return answer;
    };
    try {
      const first = await ask(short ? alternate[index] : message);
      if (action) await assertWorking();
      if (task.title === "Decide in Inbox") {
        assert.deepEqual(first.permission_reviews?.map(card => card.panel_action), ["inbox"]);
        const card = page.getByRole("region", { name: "Change awaiting approval" });
        await card.getByText(/everyone assigned this profile now and in the future/i).waitFor();
        assert.equal(await card.getByRole("button").first().innerText(), "Reject request");
      }
      if (short && task.title === "Delegate") {
        const draft = first.permission_reviews?.[0]?.draft;
        assert.ok(draft && Date.parse(draft.expires_at) - Date.now() > 90 * 60000);
        await button("Change details").click({ timeout: 3000 });
        assert.equal(await button(action).count(), 0);
        await ask("actually make it one hour, keep everything else");
      }
      if (short && task.title === "Give temporary access") {
        assert.ok(!first.permission_reviews?.some(review => review.review));
        await page.getByRole("textbox", { name: "Reply to the agent" }).waitFor({ timeout: 3000 });
        await ask("just once, in the next hour. leave the profile alone");
      }
      if (action) await button(action).click({ timeout: 3000 });
      await page.locator('[aria-label="Permissions Agent"]').getByText(effect).first().waitFor({ timeout: 4500 });
      if (task.title === "Check a bot") {
        for (const verdict of ["Primary bot can save memories for you in a new chat.", "Dispatch has memory turned off for you."]) {
          await page.getByText(verdict, { exact: true }).first().waitFor({ timeout: 3000 });
        }
      }
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1));
      if (task.answer) {
        await question.getByRole("radio", { name: task.answer, exact: true }).check();
        await button("Submit task answer").click();
      } else {
        assert.equal(await question.count(), 0);
        await button("Finish task").click();
      }
    } catch (e) {
      failures.add(task.title);
      console.error("CHECK", e.message.slice(0, 130), (await page.locator("main").innerText()).slice(-680));
      await button("I’m stuck").click();
    }
    await button("Sure").waitFor();
    assert.equal(await page.getByRole("status").count(), 0);
    await button("Sure").click();
    const status = await page.getByRole("status").first().innerText();
    console.log("  ",status);
    if (!status.startsWith("Correct within")) failures.add(task.title);
  }
  const downloading = page.waitForEvent("download");
  await button("Save results").click();
  const file = await (await downloading).path();
  const { readFile } = await import("node:fs/promises");
  const data = JSON.parse(await readFile(file, "utf8"));
  assert.ok(data.version === 4 && data.automated && data.complete && data.results.length === 12);
  assert.ok(!JSON.stringify(data).includes("@example.test"));
  if (short) assert.ok([3, 4].every(i => data.results[i].questions === 2));
  assert.deepEqual(errors, []);
  assert.deepEqual([...failures], []);
} finally {
  await browser.close();
}
