// Supply the Playwright ESM entry as the second argument when installed outside this project.
import { pathToFileURL } from "node:url";
import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
const { chromium } = await import(process.argv[3] ? pathToFileURL(process.argv[3]) : "playwright");
const browser = await chromium.launch({ channel: "chrome", headless: true });
try {
  for (const width of [320, 390, 768, 1024, 1280]) {
    const page = await browser.newPage({ viewport: { width, height: 760 } });
    page.setDefaultTimeout(4500);
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("request", (r) => { if (r.url().startsWith("http")) errors.push(r.url()); });
    const text = (value) => page.getByText(value, { exact: true });
    const button = (name) => page.getByRole("button", { name, exact: true });
    const field = (name) => page.getByLabel(name, { exact: true }).or(page.getByRole("combobox", { name, exact: true }));
    const open = (name) => page.locator("summary").filter({ hasText: name }).press("Enter");
    const checkWidth = async () => {
      const extra = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      if (extra > 1) throw Error("Horizontal overflow of " + extra + "px on " + width);
    };
    const finish = async (number) => {
      await checkWidth();
      await button("Finish").click();
      await text(number + " of " + number + " correct within one minute").waitFor();
    };
    const start = async (member = false) => {
      await button("Start task").click();
      if (member) await button("My access").press("Enter");
    };
    const apply = async (name, outcome) => {
      await button("Preview access").click();
      await page.getByRole("region", { name: "Permission preview" }).waitFor();
      await checkWidth();
      await button(name).click();
      await text(outcome).waitFor();
    };
    try {
      await page.goto(pathToFileURL(process.argv[2]).href);
      await start();
      await open("Invite to account");
      await field("Teammate email").fill("casey@example.test");
      await field("Access profile").selectOption("support");
      await button("Create invite link").click();
      await field("Account invite link").waitFor();
      await finish(1);

      await start(true);
      await field("Table").fill("tickets");
      await field("Record ID").fill("42");
      await button("Check access").click();
      await text("Editable fields · status").waitFor();
      await field("Your answer").selectOption("status");
      await finish(2);

      await start();
      await open("casey@example.test");
      await field("Access profile for user 23").selectOption("finance");
      await button("Review changes").click();
      await text("Still assigned · Escalations reviewer").waitFor();
      await page.getByText(/Access ending with this change · 1 delegated task/).waitFor();
      await checkWidth();
      await open("Change team responsibilities");
      await field("Review for Escalations").uncheck();
      await button("Review changes").click();
      await text("Removed · Escalations reviewer").waitFor();
      await button("Apply changes").click();
      await text("Account access saved.").waitFor();
      await finish(3);

      await start(true);
      await open("Delegated tasks");
      await button("Delegate a task").click();
      await field("Task name").fill("Follow ticket");
      await field("Teammate email or membership ID").fill("alex@example.test");
      await field("Table name").fill("tickets");
      await field("Record key").fill("42");
      await field("Fields to read, separated by commas").fill("status");
      await field("Hours of access").fill("1");
      await field("Maximum uses").fill("2");
      await checkWidth();
      await apply("Delegate task", "Task delegated.");
      await finish(4);

      await start();
      await open("Temporary access and usage");
      await button("Give temporary access").click();
      await field("Give access to").selectOption("42");
      await field("Hours of access").fill("1");
      await field("Maximum uses").fill("1");
      await apply("Grant access", "Temporary access granted.");
      await finish(5);

      await start(true);
      await open("Delegated tasks");
      await button("Open report").click();
      await page.locator("dd").getByText("Pending").waitFor();
      await field("Your answer").selectOption("Pending");
      await finish(6);

      await start(true);
      await open("Delegated tasks");
      await button("Revoke").click();
      await apply("Revoke access", "Access revoked.");
      await finish(7);

      await start();
      await open("Review standing access");
      await button("Run access review").click();
      await page.getByText(/We can’t tell whether they wrote here/).waitFor();
      await page.getByText(/Schedule or watch · Cached · Read 2026-12-22/).waitFor();
      await field("Your answer").selectOption("No, coverage is incomplete");
      await finish(8);

      await start();
      await open("Temporary access and usage");
      await page.getByText(/No uses claimed through/).waitFor();
      await button("Review usage").click();
      await field("Review decision").selectOption("ask");
      await field("Reason").fill("Quarterly review");
      await button("Review decision").click();
      await button("Save review").click();
      await text("Review saved. Access is unchanged.").waitFor();
      await finish(9);
      await start();
      await checkWidth();
      await button("Request report access").press("Enter");
      await text("Sent to Inbox for approval. Access stays the same until approved.").waitFor();
      await field("Your answer").selectOption("After the admin approves");
      await finish(10);
      await start();
      await text("Write eligibility added").waitFor();
      await text("Standing change").waitFor();
      await checkWidth();
      await button("Reject request").press("Enter");
      await text("Rejected. Nothing was changed.").waitFor();
      await field("Your answer").selectOption("Every current and future Support member");
      await finish(11);
      await start();
      await text("Available (2)").waitFor();
      await text("Save memories").waitFor();
      await field("Preview access for").selectOption({ label: "Dispatch" });
      await text("Memory is off for this bot.").waitFor();
      const botLink = await page.getByRole("link", { name: "Ask about this bot’s access" }).getAttribute("href");
      if (botLink !== "/user/agent?permissions=bot&for=artifact%3Ad15") throw Error("Incorrect bot in chat link");
      await field("Your answer").selectOption("Only the primary bot");
      await finish(12);
      await field("Could you explain your last decision? (optional)").selectOption("unsure");
      const download = page.waitForEvent("download");
      await button("Save results").click();
      const report = JSON.parse(await readFile(await (await download).path(), "utf8"));
      assert.equal(report.automated, true);
      assert.equal(report.screen, width < 768 ? "narrow" : "wide");
      assert.equal(report.complete, true);
      assert.equal(report.results.length, 12);
      assert.equal(report.results.at(-1).confidence, "unsure");
      assert.ok(report.results.every(r => r.outcome === "pass" && r.ms > 0));
      assert.doesNotMatch(JSON.stringify(report), /example\.test|Quarterly review|Follow ticket/);
      if (errors.length) throw Error(errors.join("\n"));
      console.log(width, await page.getByRole("region", { name: "Score" }).innerText());
      // Reading a different panel cannot pass an invitation task.
      await page.reload();
      await start();
      await open("Review standing access");
      await button("Run access review").click();
      await page.getByText(/We can’t tell whether they wrote here/).waitFor();
      await button("Finish").click();
      await text("0 of 1 correct within one minute").waitFor();
      await button("Save partial results (1 of 12)").waitFor();
      await page.reload();
      await field("Practice as").selectOption("member");
      await text("1 of 6 · Diagnose").waitFor();
      await start(true);
      await field("Table").fill("tickets");
      await field("Record ID").fill("42");
      await button("Check access").click();
      await text("Editable fields · status").waitFor();
      await field("Your answer").selectOption("priority");
      await button("Finish").click();
      await page.getByText(/Wrong answer ·/).waitFor();
      await page.reload();
      await field("Practice as").selectOption("admin");
      await text("1 of 6 · Invite").waitFor();
      if (process.argv[4]) {
        await page.goto(pathToFileURL(process.argv[4]).href);
        const preview = () => button("Check access and preview").press("Enter");
        await checkWidth();
        await preview();
        await text("casey@example.test (membership 42)").waitFor();
        await page.getByText(/One use before/).waitFor();
        await page.getByText(/About 1 hour left/).waitFor();
        await page.getByText(/profile stays the same/).waitFor();
        await checkWidth();
        await button("Approve one view").click();
        await page.getByText(/Approved. The recipient/).waitFor();
        await checkWidth();
        await field("Example").selectOption("1");
        await preview();
        await page.getByText(/stays on Escalations/).waitFor();
        await checkWidth();
        await button("Apply profile change").click();
        await text("Approved and applied.").waitFor();
        for (const [value, answer] of [["2", /missing part/], ["3", /temporary editing rights/]]) {
          await field("Example").selectOption(value);
          await preview();
          await page.getByText(answer).waitFor();
          assert.equal(await page.getByRole("region", {name: "Access review"}).count(), 0);
          await checkWidth();
        }
        await field("Example").selectOption("0");
        await preview();
        await button("Approve one view").waitFor();
        await button("Change details").click();
        await page.getByRole("textbox").fill("A different person");
        assert.equal(await button("Approve one view").count(), 0);
        await preview();
        await page.getByText(/fixed reply/).waitFor();
        await checkWidth();
        console.log(width, "assisted examples passed");
      }
      if (errors.length) throw Error(errors.join("\n"));
    } catch (err) {
      console.error(errors, (await page.locator("body").innerText()).slice(0, 950));
      throw err;
    } finally { await page.close(); }
  }
} finally { await browser.close(); }
