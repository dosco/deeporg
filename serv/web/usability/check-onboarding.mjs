// Run against a new installation using the production console build.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { mkdtemp, mkdir } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const [binary, playwrightPath, screenshotPath, legacyBinary] = process.argv.slice(2);
if (!binary || !playwrightPath) throw new Error("Pass the deeporg binary and Playwright index.mjs paths.");
const { chromium } = await import(pathToFileURL(resolve(playwrightPath)));
const work = await mkdtemp(join(tmpdir(), "deeporg-onboarding-"));
const listener = createServer();
await new Promise((done, fail) => listener.once("error", fail).listen(0, "127.0.0.1", done));
const port = listener.address().port;
await new Promise(done => listener.close(done));
const origin = "http://127.0.0.1:" + port;
if (screenshotPath) await mkdir(screenshotPath, { recursive: true });
const env = { ...process.env, DEEPORG_NO_BROWSER: "1", DEEPORG_STORE: join(work, "store.sqlite"),
  DEEPORG_LISTEN: "127.0.0.1:" + port, DEEPORG_SECRET_KEY: randomBytes(32).toString("hex") };
delete env.GO_ENV;
delete env.DEEPORG_CONFIG;
let server = spawn(resolve(binary), ["serve"], { env, cwd: work });
const password = "onboarding-test-password";
const planned = new Set();
let browser;
const pass = (...cases) => {
  cases.forEach(id => planned.add(id));
  console.log("Passed " + cases.join(", "));
};
const screenshot = async (page, name) => {
  if (!screenshotPath) return;
  await page.evaluate(() => document.fonts.ready);
  await page.screenshot({ path: join(screenshotPath, name + ".png"), animations: "disabled" });
};
const request = async (context, path, data, method) => {
  const response = await context.request.fetch(origin + "/api/v1/" + path, { data, method: method || (data ? "POST" : "GET") });
  return { status: response.status(), body: (await response.text()) };
};
const parse = result => {
  assert.ok(result.status < 300, "Unexpected API status " + result.status + " " + result.body.replace(/#token=[-\w]+/g, "#token=[redacted]"));
  return JSON.parse(result.body);
};
const inviteToken = link => new URLSearchParams(new URL(link).hash.slice(1)).get("token");
const firstRead = { query: "query FirstRead { invoices(limit: 1) { id } }" };
const dataRead = async (context, path) => {
  const { body } = await request(context, path + "/graphql", firstRead);
  return JSON.parse(body).data?.invoices?.[0]?.id;
};

function waitForStartup(process, needsSetup) {
  let output = "";
  return new Promise((done, fail) => {
    const timeout = setTimeout(() => fail(new Error("Server did not announce startup")), 30000);
    process.once("error", fail);
    process.once("exit", code => fail(new Error("Server exited with " + code)));
    process.stdout.on("data", chunk => {
      output += chunk;
      const match = needsSetup ? output.match(/http:\/\/[^\s]+\/setup\?token=[-\w]+/) : output.match(/DeepORG is running at (http:\/\/[^\s]+)/);
      if (match) {
        clearTimeout(timeout);
        done(needsSetup ? match[0] : match[1]);
      }
    });
    process.stderr.resume();
  });
}

async function stopServer() {
  if (server.exitCode != null || server.signalCode != null) return;
  const stopped = new Promise(done => server.once("exit", done));
  server.kill();
  await stopped;
}

async function waitForHTTP() {
  const end = Date.now() + 15000;
  while (Date.now() < end) {
    const response = await fetch(origin + "/api/v1/setup", { signal: AbortSignal.timeout(1000) }).catch(() => null);
    if (response?.ok) return;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error("The restarted installation did not serve setup requests.");
}

try {
  const setupLink = await waitForStartup(server, true);
  await waitForHTTP();
  browser = await chromium.launch(process.env.ONBOARDING_CHROME ? { executablePath: process.env.ONBOARDING_CHROME } : {});
  const ada = await browser.newContext();
  const page = await ada.newPage();
  const button = name => page.getByRole("button", { name, exact: true });
  const link = name => page.getByRole("link", { name, exact: true }).first();
  const passwordField = () => page.getByLabel(/^Password/);
  await page.goto(setupLink);
  await page.getByLabel("Organization name").fill("Northwind");
  await page.getByLabel("Email").fill("ada@example.test");
  await passwordField().fill(password);
  const token = new URL(setupLink).searchParams.get("token");
  assert.equal((await request(ada, "setup/admin", { token, email: "bad@example.test", password, account_name: " " })).status, 400);
  await button("Create account").click();
  await page.getByRole("heading", { name: "Finish setup" }).waitFor();
  await screenshot(page, "setup-desktop");
  assert.equal(new URL(page.url()).searchParams.has("token"), false);
  const directory = parse(await request(ada, "accounts"));
  assert.equal(directory.accounts.length, 1);
  assert.equal(directory.accounts[0].name, "Northwind");
  const path = "accounts/" + directory.accounts[0].id;
  assert.deepEqual(parse(await request(ada, path + "/access/me")).sources, []);
  pass("O01-naming");

  const oldBoot = parse(await request(ada, "setup")).boot;
  let databaseSaves = 0;
  let databaseSaveStatus;
  let databaseResponseInterrupted = false;
  await page.route("**/setup/database", async route => {
    databaseSaves++;
    try {
      const response = await route.fetch({ timeout: 60000 });
      databaseSaveStatus = response.status();
      if (response.ok()) await route.abort();
      else await route.fulfill({ response });
    } catch (error) {
      // The real restart can close the connection before the fault injector.
      databaseResponseInterrupted = error.code === "ECONNRESET" || /socket hang up/i.test(error.message);
      await route.abort().catch(() => {});
    }
  });
  await button("Use sample data").click();
  await button("Give me read access").waitFor({ timeout: 120000 });
  await page.unroute("**/setup/database");
  const mounted = parse(await request(ada, "setup"));
  assert.ok(databaseSaveStatus >= 200 && databaseSaveStatus < 300 || databaseResponseInterrupted);
  assert.equal(databaseSaves, 1);
  assert.equal(Boolean(mounted.needs_database), false);
  assert.ok(oldBoot && mounted.boot && oldBoot !== mounted.boot, "the database must be active in the restarted runtime");
  pass("O07-lost-first-connection-response");
  assert.equal(await dataRead(ada, path), undefined);
  await button("Give me read access").click();
  await button("Cancel").click();
  await button("Later").click();
  await page.getByRole("button", { name: /Cancel|Do this later/ }).click();
  assert.equal(await dataRead(ada, path), undefined);
  await link("Choose initial access").click();
  const firstDraft = parse(await request(ada, path + "/account-access/first-grant", { source: "sample", role: "user" }));
  const competing = parse(await request(ada, path + "/account-invites", { email: "timing@example.test", role: "member" }));
  assert.equal((await request(ada, path + "/account-access", firstDraft.draft, "PATCH")).status, 409);
  assert.equal(await dataRead(ada, path), undefined);
  assert.equal((await request(ada, path + "/account-invites?id=" + competing.id, {}, "DELETE")).status, 204);
  pass("O05-pending-link");
  const foundingReview = parse(await request(ada, path + "/account-access/first-grant", { source: "sample", role: "user" }));
  const memberDuringReview = parse(await request(ada, "setup/invites", { email: "during-review@example.test", role: "user" }));
  const admission = await browser.newContext();
  parse(await request(admission, "setup/invite", { token: new URL(memberDuringReview.link).searchParams.get("token"), password }));
  const admissionID = parse(await request(admission, "accounts")).user_id;
  await apply(path, { memberships: [{ user_id: admissionID, role: "member", label_id: "" }] });
  assert.equal((await request(ada, path + "/account-access", foundingReview.draft, "PATCH")).status, 409);
  assert.equal(await dataRead(admission, path), undefined);
  await apply(path, { memberships: [{ user_id: admissionID, role: "" }] });
  await admission.close();
  pass("O05-membership-changed-after-preview");
  await button("Give me read access").click();
  await button("Apply read access").click();
  const setupNext = button("Continue to model setup");
  const skipModel = page.getByRole("button", { name: /Cancel|Do this later/ });
  await setupNext.or(skipModel).first().waitFor();
  if (await setupNext.isVisible()) await setupNext.click();
  await skipModel.click();
  const invoice = await dataRead(ada, path);
  assert.ok(invoice !== undefined, "the first grant has to permit a real sample read");
  const firstGrant = parse(await request(ada, path + "/account-access")).policy;
  assert.deepEqual(firstGrant.source_ceiling, { sample: false });
  assert.equal(firstGrant.default_label || "", "");
  assert.deepEqual(firstGrant.teams || [], []);
  assert.equal(firstGrant.labels.length, 1);
  const firstGrantEvents = parse(await request(ada, path + "/account-access?history=1")).events;
  assert.equal(firstGrantEvents.filter(event => event.comment === "Set up initial read access").length, 1);
  const automaticCheck = parse(await request(ada, path + "/access/check-read", { source: "sample" }));
  const invoiceCheck = parse(await request(ada, path + "/access/check-read", { source: "sample", table: "invoices" }));
  assert.equal(invoiceCheck.status, "visible_row", JSON.stringify(invoiceCheck));
  assert.equal(automaticCheck.status, "visible_row", JSON.stringify(automaticCheck));
  const missingTable = parse(await request(ada, path + "/access/check-read", { source: "sample", table: "unknown_fixture_table" }));
  assert.deepEqual(missingTable, { source: "sample", status: "no_eligible_table" });
  await button("Check my read access").click();
  await page.getByText("Verified a visible row.").waitFor();
  assert.equal(parse(await request(ada, path + "/access/explain",
    { action: "update", database: "sample", table: "invoices", id: String(invoice) })).status, "denied");
  pass("O03", "O06-visible-and-no-eligible-table");

  await page.reload();
  await button("Continue to your team").click();
  const secondSetup = await ada.newPage();
  await secondSetup.goto(origin + "/setup/continue?step=model");
  await secondSetup.getByRole("navigation", { name: "Setup steps" }).getByRole("link", { name: "Choose a model" }).waitFor();
  assert.equal(await dataRead(ada, path), invoice);
  await secondSetup.close();
  pass("O02-reopen-after-model-skip-and-second-tab");
  await link("Create a team").click();
  await page.getByLabel("New team name").fill("Finance");
  await button("Add team").click();
  await page.getByLabel("New team name").fill("Scratch team");
  await button("Add team").click();
  await page.getByText("Create Scratch team", { exact: true }).waitFor();
  await button("Undo last change").click();
  assert.equal(await page.getByText("Create Scratch team", { exact: true }).count(), 0);
  const form = page.getByLabel("New team name").locator("xpath=ancestor::details");
  await form.locator("summary").click();
  await page.keyboard.press("Escape");
  const canceled = page.waitForEvent("dialog", { timeout: 5000 }).then(async dialog => {
    await dialog.dismiss();
    assert.match(dialog.message(), /unsaved account access/);
  });
  await Promise.all([canceled, page.getByRole("heading", { name: "People & access" }).evaluate(() => {
    const outside = document.createElement("a");
    outside.href = "/user/agent";
    document.body.append(outside);
    outside.click();
    outside.remove();
  })]);
  await page.getByRole("navigation", { name: "People and access sections" }).getByRole("link", { name: "People", exact: true }).click();
  await page.getByText("Create Finance", { exact: true }).waitFor();
  await page.getByRole("navigation", { name: "People and access sections" }).getByRole("link", { name: "Teams", exact: true }).click();
  await button("Discard changes").click();
  assert.equal(await page.getByText("Create Finance", { exact: true }).count(), 0);
  await page.getByLabel("New team name").fill("Finance");
  await button("Add team").click();
  await page.getByLabel("Change comment").fill("Fresh-install Finance team");
  await button("Review changes").click();
  await page.getByRole("region", { name: "Access change preview" }).getByText("Create Finance", { exact: true }).waitFor();
  await page.getByText("0 members affected").waitFor();
  await page.route("**/account-access", async route => {
    if (route.request().method() !== "PATCH") return route.continue();
    const reauthorized = page.waitForResponse(response => response.request().method() === "GET" &&
      new URL(response.url()).pathname.endsWith("/console/bootstrap") && response.ok());
    const committed = await route.fetch();
    // The stream invalidates access while the successful response is held.
    if (committed.ok()) await reauthorized;
    else void reauthorized.catch(() => {});
    await route.fulfill({ response: committed });
  });
  const saveResponse = page.waitForResponse(response => response.request().method() === "PATCH" &&
    response.url().endsWith("/account-access"));
  await button("Apply changes").click();
  const saved = await saveResponse;
  await page.unroute("**/account-access");
  assert.equal(saved.status(), 200, await saved.text());
  await page.getByText("Account access saved.").waitFor();
  assert.equal(parse(await request(ada, path + "/account-access")).policy.teams.filter(team => team.id === "finance").length, 1);
  const teamEvents = parse(await request(ada, path + "/account-access?history=1")).events;
  assert.equal(teamEvents.filter(event => event.comment === "Fresh-install Finance team").length, 1);
  pass("W03-draft-undo-discard-review-save");
  const shortcut = await ada.newPage();
  for (const entry of ["/admin/setup", "/setup/continue?step=team", "/access/people?manage=" + directory.accounts[0].id]) {
    await shortcut.goto(origin + entry);
    await shortcut.getByRole("link", { name: "Invite a teammate", exact: true }).first().click();
    await shortcut.getByText("Invite to Northwind", { exact: true }).waitFor();
    assert.equal(new URL(shortcut.url()).pathname, "/access/invitations");
  }
  await shortcut.goto(origin + "/access/profiles?manage=" + directory.accounts[0].id);
  await shortcut.getByRole("combobox", { name: /^Access profile\b/ }).selectOption("sample_reader");
  await shortcut.getByRole("link", { name: "Invite with this profile" }).click();
  await shortcut.getByText("Invite to Northwind", { exact: true }).waitFor();
  assert.equal(await shortcut.getByLabel("Access profile", { exact: true }).inputValue(), "sample_reader");
  const versionBeforeHandoff = parse(await request(ada, path + "/account-access")).policy.version;
  for (const [section, label, name] of [
    ["teams", "New team name", "Dispatch review"],
    ["profiles", "New profile name", "Dispatch reader"],
  ]) {
    const query = new URLSearchParams({ manage: directory.accounts[0].id, name });
    await shortcut.goto(origin + "/access/" + section + "?" + query);
    assert.equal(await shortcut.getByLabel(label).inputValue(), name);
    assert.equal(await shortcut.getByRole("button", { name: "Apply changes" }).count(), 0);
  }
  assert.equal(parse(await request(ada, path + "/account-access")).policy.version, versionBeforeHandoff);
  pass("P06-creation-handoffs-leave-policy-unchanged");
  await shortcut.close();
  pass("I01-setup-onboarding-people-and-saved-profile");
  await page.locator("select").filter({ has: page.locator("option[value=finance]") }).selectOption("finance");
  await link("Invite into this team").click();
  await page.getByLabel("Teammate email").fill("sam@example.test");
  await page.locator("select").filter({ has: page.locator("option[value=sample_reader]") }).selectOption("sample_reader");
  await button("Review invitation").click();
  await page.getByRole("heading", { name: "Invite sam@example.test to Northwind" }).waitFor();
  assert.deepEqual(parse(await request(ada, path + "/account-invites")).invites, []);
  await button("Create invite link").click();
  const privateLink = await page.getByLabel("Account invite link", { exact: true }).textContent();
  const sam = await browser.newContext();
  const incoming = await sam.newPage();
  await incoming.goto(privateLink);
  await incoming.getByLabel("Choose a password").fill(password);
  await screenshot(incoming, "accept-invitation-desktop");
  await incoming.getByRole("button", { name: "Create login and join" }).click();
  await incoming.getByRole("heading", { name: "You joined Northwind" }).waitFor();
  const myAccess = parse(await request(sam, path + "/access/me"));
  assert.equal(myAccess.profile, "Sample reader");
  assert.deepEqual(myAccess.teams, [{ name: "Finance" }]);
  assert.equal(await dataRead(sam, path), invoice);
  assert.equal(parse(await request(sam, path + "/access/explain",
    { action: "update", database: "sample", table: "invoices", id: String(invoice) })).status, "denied");
  const samToken = new URLSearchParams(new URL(privateLink).hash.slice(1)).get("token");
  assert.equal((await request(sam, "account-invite", { action: "accept", token: samToken })).status, 404);
  assert.equal((await request(sam, path + "/account-access")).status, 404);
  async function apply(accountPath, change) {
    const { policy } = parse(await request(ada, accountPath + "/account-access"));
    const patch = { version: policy.version, comment: "Onboarding verification", ...change };
    const review = parse(await request(ada, accountPath + "/account-access/preview", patch));
    parse(await request(ada, accountPath + "/account-access", { ...patch, review: review.review }, "PATCH"));
  }
  await apply(path, { assignments: { [myAccess.membership_id]: null } });
  assert.equal(await dataRead(sam, path), undefined);
  assert.deepEqual(parse(await request(sam, path + "/access/me")).teams, [{ name: "Finance" }]);
  await apply(path, { default_label: "sample_reader", assignments: { [myAccess.membership_id]: "sample_reader" } });
  assert.equal(await dataRead(sam, path), invoice);
  pass("I02", "W01-member-denial");

  const joDraft = parse(await request(ada, path + "/account-invites/preview",
    { email: "jo@example.test", role: "member", label_id: "", team_id: "finance" }));
  const joInvite = parse(await request(ada, path + "/account-invites/confirm", joDraft));
  const jo = await browser.newContext();
  const joToken = new URLSearchParams(new URL(joInvite.link).hash.slice(1)).get("token");
  parse(await request(jo, "account-invite", { action: "accept", token: joToken, password }));
  assert.deepEqual(parse(await request(jo, path + "/access/me")).sources, []);
  assert.deepEqual(parse(await request(jo, path + "/access/check-read", { source: "sample", table: "invoices" })),
    { source: "sample", status: "no_source_assigned" });
  assert.equal(await dataRead(jo, path), undefined);
  pass("I04-explicit-none", "O06-no-source-assigned");

  const billingProfile = { id: "billing_reader", name: "Billing reader", role: "user", sources: { sample: false } };
  await apply(path, { labels: [billingProfile] });
  async function joinNew(invitation, accountPath, profile) {
    const recipient = await browser.newContext();
    try {
      const joined = parse(await request(recipient, "account-invite", {
        action: "accept", token: inviteToken(invitation.link), password,
      }));
      assert.equal(joined.account_id, accountPath.split("/").at(-1));
      const access = parse(await request(recipient, accountPath + "/access/me"));
      assert.equal(access.profile, profile);
      assert.equal(await dataRead(recipient, accountPath), profile ? invoice : undefined);
      return access;
    } finally {
      await recipient.close();
    }
  }
  await page.goto(origin + "/access/invitations?manage=" + directory.accounts[0].id);
  await page.getByLabel("Teammate email").fill("pinned-default@example.test");
  await page.getByLabel("Access profile", { exact: true }).selectOption("@default");
  await button("Review invitation").click();
  await page.getByRole("region", { name: "Invitation review" }).getByText("Sample reader · No team").waitFor();
  await button("Create invite link").click();
  const pinned = { link: await page.getByLabel("Account invite link", { exact: true }).textContent() };
  await apply(path, { default_label: billingProfile.id });
  await joinNew(pinned, path, "Sample reader");
  const namedReview = parse(await request(ada, path + "/account-invites/preview",
    { email: "named-profile@example.test", role: "member", label_id: billingProfile.id }));
  const named = parse(await request(ada, path + "/account-invites/confirm", namedReview));
  await apply(path, { default_label: "" });
  await joinNew(named, path, "Billing reader");
  await page.reload();
  await page.getByLabel("Access profile", { exact: true }).waitFor();
  assert.equal(await page.locator("option[value='@default']").count(), 0);
  await apply(path, { default_label: "sample_reader" });
  pass("I04-explicit-default-and-named-profile", "I07-issued-profile-survives-default-change");

  const stale = parse(await request(ada, path + "/account-invites/preview",
    { email: "replacement@example.test", role: "member", label_id: "sample_reader" }));
  const replacement = parse(await request(ada, path + "/account-invites",
    { email: stale.email, role: "member" }));
  assert.equal((await request(ada, path + "/account-invites/confirm", stale)).status, 409);
  const fresh = parse(await request(ada, path + "/account-invites/preview",
    { email: stale.email, role: "member", label_id: "sample_reader" }));
  assert.equal(fresh.replaces, replacement.id);
  const renewed = parse(await request(ada, path + "/account-invites/confirm", fresh));
  assert.equal((await request(ada, path + "/account-invites/confirm", fresh)).status, 409);
  const retiredToken = new URLSearchParams(new URL(replacement.link).hash.slice(1)).get("token");
  assert.equal((await request(jo, "account-invite", { action: "preview", token: retiredToken })).status, 404);
  assert.equal((await request(ada, path + "/account-invites?id=" + renewed.id, {}, "DELETE")).status, 204);
  const history = parse(await request(ada, path + "/account-access?history=invitations"));
  assert.ok(history.events.some(event => event.action === "account_invite_accepted"));
  assert.ok(history.events.some(event => event.action === "account_invite_revoked"));
  const revokeEvent = history.events.find(event => event.action === "account_invite_revoked");
  const detail = parse(await request(ada, path + "/account-access?history_event=" + revokeEvent.id));
  assert.ok(detail.changes.some(change => change.key === renewed.id && change.invite_status === "Revoked"));
  assert.ok(!JSON.stringify(history).includes("#token="));
  pass("I05-stale-replay", "I06-replace-revoke", "W09-invitation-audit");

  {
    const email = "lost-issue@example.test";
    await page.goto(origin + "/access/invitations?manage=" + directory.accounts[0].id);
    await page.getByLabel("Teammate email").fill(email);
    await button("Review invitation").click();
    await page.getByText(/This server uses a local address/).waitFor();
    let status;
    const confirmRoute = "**/account-invites/confirm";
    await page.route(confirmRoute, async route => {
      status = (await route.fetch({ timeout: 5000 })).status();
      await route.abort();
    });
    await button("Create invite link").click();
    const row = () => page.getByRole("region", { name: "Pending invitations" }).getByRole("listitem").filter({ hasText: email });
    await row().waitFor();
    assert.ok(status < 300);
    await page.unroute(confirmRoute);
    await page.reload();
    await row().waitFor();
    assert.equal(await page.getByLabel("Account invite link", { exact: true }).count(), 0);
    assert.equal(parse(await request(ada, path + "/account-invites")).invites.filter(item => item.email === email).length, 1);
    await row().getByRole("button", { name: "Replace link" }).click();
    await button("Review invitation").click();
    await button("Create invite link").click();
    await page.getByLabel("Account invite link", { exact: true }).waitFor();
    await row().getByRole("button", { name: "Revoke invitation" }).click();
    await row().getByRole("button", { name: "Revoke link", exact: true }).click();
    await row().waitFor({ state: "detached" });
    pass("I06-lost-issuance-and-reload");
  }

  const operations = parse(await request(ada, "accounts", { name: "Operations" }));
  const ops = "accounts/" + operations.id;
  const adaID = parse(await request(ada, "accounts")).user_id;
  const samID = parse(await request(sam, "accounts")).user_id;
  assert.deepEqual(parse(await request(ada, ops + "/access/me")).sources, []);
  await apply(ops, { memberships: [{ user_id: samID, role: "admin", label_id: "" }] });
  await apply(ops, { memberships: [{ user_id: adaID, role: "" }] });
  await page.goto(origin + "/access/overview?manage=" + operations.id);
  await page.getByText("Operations · Managing only", { exact: true }).waitFor();
  assert.equal((await request(ada, ops + "/access/me")).status, 404);
  assert.equal(await dataRead(ada, path), invoice);
  assert.equal((await request(sam, ops + "/account-access")).status, 200);
  assert.deepEqual(parse(await request(sam, ops + "/access/me")).sources, []);
  assert.equal((await request(sam, "setup/details")).status, 403);
  const accountAdmin = await sam.newPage();
  await accountAdmin.goto(origin + "/access/profiles?manage=" + operations.id);
  await accountAdmin.getByText("Ask an installation admin to delegate a source and a data role first.").waitFor();
  if (await accountAdmin.getByRole("button", { name: "Add profile" }).count()) {
    assert.ok(await accountAdmin.getByRole("button", { name: "Add profile" }).isDisabled());
  }
  await accountAdmin.goto(origin + "/setup/continue");
  await accountAdmin.getByRole("alert").filter({ hasText: "Installation setup requires an installation administrator" }).waitFor();
  await accountAdmin.goto(origin + "/access/people?manage=9223372036854775807");
  await accountAdmin.getByText("Account access administration is unavailable.", { exact: true }).waitFor();
  assert.equal(await accountAdmin.getByRole("button", { name: "Find person" }).count(), 0);
  await accountAdmin.close();
  pass("W02-manage-without-membership", "O08-empty-second-account", "W06-undelegated-profile",
    "W01-invalid-target", "O02-account-admin-uses-manual-workspace");

  const changingTarget = await ada.newPage();
  let reached;
  const reachedServer = new Promise(resolve => { reached = resolve; });
  let release;
  const unblockRoster = new Promise(resolve => { release = resolve; });
  let replied;
  const repliedOrAborted = new Promise(resolve => { replied = resolve; });
  await changingTarget.route("**/" + ops + "/account-access", async route => {
    const response = await route.fetch({ timeout: 5000 });
    reached(response.status());
    await unblockRoster;
    try {
      await route.fulfill({ response });
    } catch {
      // Switching the managed account can cancel the original query.
    } finally {
      replied();
    }
  });
  try {
    await changingTarget.goto(origin + "/access/people?manage=" + operations.id);
    let expiry;
    try {
      assert.equal(await Promise.race([reachedServer, new Promise((_, reject) => {
        expiry = setTimeout(() => reject(new Error("Operations roster was not requested")), 10000);
      })]), 200);
    } finally {
      clearTimeout(expiry);
    }
    const target = changingTarget.getByRole("combobox", { name: /^Managing account\b/ });
    await target.selectOption(directory.accounts[0].id);
    await changingTarget.getByText("jo@example.test", { exact: true }).waitFor();
    release();
    await repliedOrAborted;
    assert.equal(await target.inputValue(), directory.accounts[0].id);
    await changingTarget.getByText("jo@example.test", { exact: true }).waitFor();
    assert.equal(await dataRead(ada, path), invoice);
  } finally {
    release();
    await changingTarget.close();
  }
  pass("W02-late-roster-after-target-change");

  await page.goto(origin + "/access/invitations?manage=" + operations.id);
  await page.getByLabel("Teammate email").fill("account-admin@example.test");
  assert.equal(await page.getByLabel("Account role", { exact: true }).inputValue(), "member");
  await page.getByLabel("Account role", { exact: true }).selectOption("admin");
  await button("Review invitation").click();
  await page.getByText("Account admin can manage people and account access.", { exact: true }).waitFor();
  await button("Create invite link").click();
  const administrator = await browser.newContext();
  try {
    const link = await page.getByLabel("Account invite link", { exact: true }).textContent();
    parse(await request(administrator, "account-invite", { action: "accept", token: inviteToken(link), password }));
    assert.deepEqual(parse(await request(administrator, "accounts")).accounts.map(({ id, role }) => ({ id, role })),
      [{ id: operations.id, role: "admin" }]);
    assert.equal((await request(administrator, "setup/details")).status, 403);
    assert.deepEqual(parse(await request(administrator, ops + "/access/me")).sources, []);
    const passwordLink = parse(await request(ada, "setup/people/reset", { email: "account-admin@example.test" }));
    const reset = await administrator.newPage();
    await reset.goto(passwordLink.link);
    await reset.getByRole("heading", { name: "Choose a new password" }).waitFor();
    await reset.getByLabel(/^New password/).fill("replacement-acceptance-test-password");
    await reset.getByRole("button", { name: "Save and sign in" }).click();
    await reset.waitForURL(url => url.pathname !== "/reset");
    assert.deepEqual(parse(await request(administrator, "accounts")).accounts.map(({ id, role }) => ({ id, role })),
      [{ id: operations.id, role: "admin" }]);
    assert.equal((await request(administrator, "setup/details")).status, 403);
  } finally {
    await administrator.close();
  }
  pass("I08-explicit-account-admin-and-password-reset-scope");

  const loginOnly = parse(await request(ada, "setup/invites", { email: "lee@example.test", role: "user" }));
  const leeToken = new URL(loginOnly.link).searchParams.get("token");
  const lee = await browser.newContext();
  parse(await request(lee, "setup/invite", { token: leeToken, password }));
  const leeDirectory = parse(await request(lee, "accounts"));
  assert.deepEqual(leeDirectory.accounts, []);
  const emptyHome = await lee.newPage();
  await emptyHome.goto(origin + "/user/agent");
  await emptyHome.getByRole("button", { name: "Copy my user ID" }).waitFor();
  await apply(path, { memberships: [{ user_id: leeDirectory.user_id, role: "member" }] });
  assert.equal(await dataRead(lee, path), invoice);
  await apply(path, { memberships: [{ user_id: leeDirectory.user_id, role: "" }] });
  await apply(path, { memberships: [{ user_id: leeDirectory.user_id, role: "member", label_id: "" }] });
  assert.equal(await dataRead(lee, path), undefined);
  await apply(path, { memberships: [{ user_id: leeDirectory.user_id, role: "" }], default_label: "" });
  await apply(path, { memberships: [{ user_id: leeDirectory.user_id, role: "member" }] });
  assert.equal(await dataRead(lee, path), undefined);
  const restoredLee = parse(await request(lee, path + "/access/me"));
  await apply(path, { default_label: "sample_reader", assignments: { [restoredLee.membership_id]: "sample_reader" } });
  assert.equal(await dataRead(lee, path), invoice);
  pass("I01-login-only", "I04-direct-default-explicit-none-and-no-default");

  {
    const paused = parse(await request(ada, ops + "/account-invites", { email: "lee@example.test", role: "member" }));
    const token = new URLSearchParams(new URL(paused.link).hash.slice(1)).get("token");
    const target = parse(await request(lee, "account-invite", { action: "preview", token }));
    const wrongLogin = await jo.newPage();
    await wrongLogin.goto(paused.link);
    await wrongLogin.getByText("Switch to the login for lee@example.test to accept.").waitFor();
    assert.equal(await wrongLogin.getByRole("button", { name: "Accept invitation" }).count(), 0);
    assert.equal((await request(jo, "account-invite", { action: "accept", token })).status, 403);
    await wrongLogin.close();
    pass("I03-existing-login-and-wrong-recipient");
    let reportCommit;
    const committed = new Promise(resolve => { reportCommit = resolve; });
    await emptyHome.route("**/api/v1/account-invite", async route => {
      if (route.request().postDataJSON()?.action !== "accept") return route.continue();
      let status;
      try {
        status = (await route.fetch({ timeout: 5000 })).status();
      } finally {
        try {
          await route.abort();
        } finally {
          reportCommit(status);
        }
      }
    });
    await emptyHome.goto(paused.link);
    await emptyHome.getByRole("button", { name: "Accept invitation" }).click();
    let expiry;
    try {
      const status = await Promise.race([committed, new Promise((_, reject) => {
        expiry = setTimeout(() => reject(new Error("Acceptance request was not observed")), 7000);
      })]);
      assert.equal(status, 200, "server must accept before dropping the response");
    } finally {
      clearTimeout(expiry);
    }
    const membership = parse(await request(lee, "accounts")).accounts.find(item => item.id === operations.id);
    assert.equal(membership?.role, "member", "acceptance did not commit before the response was dropped");
    await emptyHome.getByRole("heading", { name: "You joined Operations" }).waitFor({ timeout: 15000 });
    const recover = { action: "recover", account_id: target.account_id, invite_id: target.invite_id };
    assert.equal((await request(ada, "account-invite", recover)).status, 404);
    assert.equal((await request(lee, "account-invite", { ...recover, account_id: directory.accounts[0].id })).status, 404);
    assert.equal((await request(lee, "account-invite", { action: "accept", token })).status, 404);
    const originalMembership = parse(await request(lee, ops + "/access/me")).membership_id;
    await apply(ops, { memberships: [{ user_id: leeDirectory.user_id, role: "" }] });
    assert.equal((await request(lee, ops + "/access/me")).status, 404);
    assert.equal(await dataRead(lee, path), invoice);
    await apply(ops, { memberships: [{ user_id: leeDirectory.user_id, role: "member", label_id: "" }] });
    assert.equal((await request(lee, "account-invite", recover)).status, 404);
    const restored = parse(await request(lee, ops + "/access/me"));
    assert.notEqual(restored.membership_id, originalMembership);
    assert.deepEqual(restored.teams, []);
    assert.deepEqual(restored.sources, []);
    pass("I09-lost-acceptance-response", "W07-removal-and-reenrollment");
  }

  {
    // All personas use the loopback address. Clear the process-local failed
    // invite counter after the replaced-link and replay tests.
    await stopServer();
    server = spawn(resolve(binary), ["serve"], { env, cwd: work });
    await waitForStartup(server, false);
    await waitForHTTP();
    const email = "recovery@example.test";
    const lost = parse(await request(ada, ops + "/account-invites", { email, role: "member" }));
    const recovery = await browser.newContext();
    const tab = await recovery.newPage();
    let acceptanceCount = 0;
    let status;
    await tab.route("**/api/v1/account-invite", async route => {
      if (route.request().postDataJSON()?.action !== "accept") return route.continue();
      acceptanceCount++;
      status = (await route.fetch({ timeout: 5000 })).status();
      await recovery.clearCookies();
      await recovery.setOffline(true);
      await route.abort();
    });
    const preview = tab.waitForResponse(response => response.url().endsWith("/api/v1/account-invite"));
    await tab.goto(lost.link);
    const viewed = await preview;
    assert.equal(viewed.status(), 200, "The signup recovery fixture must have a valid invite");
    assert.equal((await viewed.json()).can_create_login, true);
    await tab.getByLabel("Choose a password").fill(password);
    await tab.getByRole("button", { name: "Create login and join" }).click();
    await tab.getByText("We couldn’t check whether you joined. Check again when the connection is available.").waitFor();
    assert.equal(await tab.evaluate(() => sessionStorage.getItem("deeporg.accountInvite")), null);
    assert.equal(new URL(tab.url()).hash, "");
    await recovery.setOffline(false);
    const guidance = tab.getByText("Sign in to check whether you already joined.");
    const retry = tab.getByRole("button", { name: "Check again" });
    await retry.or(guidance).first().waitFor();
    // Reconnecting can refetch before the manual control is clicked.
    if (await retry.isVisible()) await retry.click({ timeout: 1500 }).catch(() => {});
    await guidance.waitFor();
    assert.equal(status, 200);
    await tab.reload();
    await guidance.waitFor();
    await tab.getByLabel("Email").fill(email);
    await tab.getByLabel("Password", { exact: true }).fill(password);
    await tab.getByRole("button", { name: "Sign in", exact: true }).click();
    await tab.getByRole("heading", { name: "You joined Operations" }).waitFor();
    assert.equal(acceptanceCount, 1);
    assert.equal(await tab.evaluate(() => sessionStorage.getItem("deeporg.accountInvite")), null);
    assert.equal(await tab.evaluate(() => sessionStorage.getItem("deeporg.accountInviteAttempt")), null);
    pass("I09-signup-reload-and-sign-in", "R01-offline-after-acceptance");
  }

  const sectionLinks = {
    overview: "Manage your account", people: "Find person", teams: "New team name",
    profiles: "New profile name", sources: "Account limits", invitations: "Teammate email",
    temporary: "Temporary access and usage",
  };
  for (const section of [...Object.keys(sectionLinks), "history"]) {
    await page.goto(origin + "/access/" + section + "?manage=" + directory.accounts[0].id);
    await page.getByRole("heading", { name: "People & access" }).waitFor();
    if (section === "history") await page.locator(".access-workspace details > summary").first().waitFor();
    else await page.getByText(sectionLinks[section], { exact: true }).first().waitFor();
    for (const width of [320, 390, 768, 1024, 1280]) {
      await page.setViewportSize({ width, height: 720 });
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
        section + " overflows at " + width + "px");
      if ([390, 1280].includes(width)) await screenshot(page, section + "-" + width);
    }
  }
  await page.getByRole("navigation", { name: "People and access sections" }).getByRole("link", { name: "People", exact: true }).click();
  const firstPerson = page.locator(".access-person").first();
  const disclosure = firstPerson.locator(":scope > summary");
  await disclosure.focus();
  await page.keyboard.press("Enter");
  assert.equal(await firstPerson.getAttribute("open"), "");
  assert.ok(await disclosure.evaluate(node => node.matches(":focus-visible")));
  await page.keyboard.press("Enter");
  assert.equal(await firstPerson.getAttribute("open"), null);
  await page.getByLabel("Exact email or user ID").focus();
  await page.keyboard.press("Tab");
  assert.ok(await button("Find person").evaluate(node => document.activeElement === node));
  const cdp = await ada.newCDPSession(page);
  try {
    const { nodes } = await cdp.send("Accessibility.getFullAXTree");
    for (const [role, name] of [
      ["heading", "People & access"],
      ["textbox", "Exact email or user ID"],
      ["button", "Find person"],
    ]) {
      assert.ok(nodes.some(node => !node.ignored && node.role?.value === role && node.name?.value === name),
        role + " is missing from the browser accessibility tree: " + name);
    }
    await cdp.send("Emulation.setPageScaleFactor", { pageScaleFactor: 2 });
    await page.waitForFunction(() => visualViewport.scale >= 1.9);
    await screenshot(page, "people-zoom");
  } finally {
    await cdp.send("Emulation.setPageScaleFactor", { pageScaleFactor: 1 });
    await cdp.detach();
  }
  pass("R01-tab-order-accessibility-tree-and-zoom");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.evaluate(() => localStorage.setItem("graphjin-console-appearance", "light"));
  await page.reload();
  await page.getByRole("button", { name: "Find person" }).waitFor();
  assert.ok(await page.locator("html").evaluate(node => node.classList.contains("light")));
  await page.setViewportSize({ width: 390, height: 720 });
  await screenshot(page, "people-390-light");
  await incoming.goto(origin + "/user/access");
  await incoming.getByRole("heading", { name: "My access" }).waitFor();
  await incoming.setViewportSize({ width: 390, height: 720 });
  await screenshot(incoming, "my-access-390");
  pass("R01-viewport-themes-keyboard");

  await page.setViewportSize({ width: 1280, height: 720 });
  await page.goto(origin + "/access/teams?manage=" + directory.accounts[0].id);
  const finance = page.locator("select").filter({ has: page.locator("option[value=finance]") });
  const reviewer = page.getByLabel("Review for sam@example.test", { exact: true });
  const publisher = page.getByLabel("Publish for sam@example.test", { exact: true });
  async function saveDraft() {
    await button("Review changes").click();
    await button("Apply changes").click();
    await page.getByText("Account access saved.").waitFor();
  }
  await finance.selectOption("finance");
  await reviewer.check();
  await publisher.check();
  await page.getByLabel("Review topics (one per line)").fill("Invoice disputes");
  await saveDraft();
  await finance.selectOption("finance");
  await reviewer.uncheck();
  assert.ok(await publisher.isChecked());
  await saveDraft();
  let financePolicy = parse(await request(ada, path + "/account-access")).policy.teams.find(team => team.id === "finance");
  assert.equal(financePolicy.members[myAccess.membership_id].publish, true);
  assert.equal(Boolean(financePolicy.members[myAccess.membership_id].review), false);
  assert.deepEqual(financePolicy.subjects, ["Invoice disputes"]);
  await finance.selectOption("finance");
  await button("Archive team").click();
  await saveDraft();
  financePolicy = parse(await request(ada, path + "/account-access")).policy.teams.find(team => team.id === "finance");
  assert.equal(financePolicy.archived, true);
  assert.equal(await dataRead(sam, path), invoice);
  await page.getByLabel("New team name").fill("Finance");
  assert.ok(await button("Add team").isDisabled());
  pass("W05-review-publish-topics-archive");

  {
    const title = "Create 26 audit profile definitions";
    const labels = Array.from({ length: 26 }, (_, index) => ({
      id: "audit_reader_" + index, name: "Audit reader " + index, role: "user", sources: { sample: false },
    }));
    await apply(path, { labels, comment: title });
    const latest = parse(await request(ada, path + "/account-access?history=1"));
    const audit = latest.events.find(item => item.comment === title);
    assert.equal(audit.user_id, adaID);
    assert.equal(audit.change_count, labels.length * 2);
    const route = path + "/account-access?history_event=" + audit.id;
    const first = parse(await request(ada, route));
    const second = parse(await request(ada, route + "&after_change=" + first.next_after_change));
    const last = parse(await request(ada, route + "&after_change=" + second.next_after_change));
    assert.equal(first.changes.length, 25);
    assert.equal(second.changes.length, 25);
    assert.equal(last.changes.length, 2);
    assert.equal(last.next_after_change || "", "");
    const keys = [...first.changes, ...second.changes, ...last.changes].map(change => change.key);
    assert.deepEqual(keys.sort(), labels.flatMap(label => [label.id, label.id + "/sample"]).sort());
    assert.ok(latest.next_before);
    const older = parse(await request(ada, path + "/account-access?history=1&before=" + latest.next_before));
    assert.ok(older.events.length > 0);
    assert.ok(older.events.every(olderEvent => !latest.events.some(event => event.id === olderEvent.id)));
    await page.goto(origin + "/access/history?manage=" + directory.accounts[0].id);
    const event = page.locator(".access-history-item").filter({ hasText: title });
    const changeLabel = change => change.resource.replaceAll("_", " ") + " " + change.key;
    await event.locator(":scope > summary").click();
    await event.getByText(changeLabel(first.changes[0]), { exact: true }).waitFor();
    await event.getByRole("button", { name: "More changes" }).click();
    await event.getByText(changeLabel(second.changes[0]), { exact: true }).waitFor();
    await event.getByRole("button", { name: "More changes" }).click();
    await event.getByText(changeLabel(last.changes[0]), { exact: true }).waitFor();
    assert.equal((await request(sam, route)).status, 404);
    assert.equal((await request(ada, ops + "/account-access?history_event=" + audit.id)).status, 404);
    pass("W09-scoped-browser-audit-pagination");
  }

  {
    await stopServer();
    const dataWork = await mkdtemp(join(tmpdir(), "deeporg-onboarding-rows-"));
    const source = join(dataWork, "regional.sqlite");
    execFileSync(process.env.ONBOARDING_SQLITE || "sqlite3", [source, `
      CREATE TABLE orders (id INTEGER PRIMARY KEY, region TEXT NOT NULL, memo TEXT NOT NULL);
      CREATE TABLE private_orders (id INTEGER PRIMARY KEY, memo TEXT NOT NULL);
      INSERT INTO orders VALUES (1, 'north', 'only-north'), (2, 'south', 'never-visible');
      INSERT INTO private_orders VALUES (1, 'private-row');
    `]);
    const dataEnv = { ...env, DEEPORG_STORE: join(dataWork, "store.sqlite") };
    server = spawn(resolve(binary), ["serve"], { env: dataEnv, cwd: dataWork });
    const newSetup = await waitForStartup(server, true);
    await waitForHTTP();
    const rowAdmin = await browser.newContext();
    try {
      const token = new URL(newSetup).searchParams.get("token");
      parse(await request(rowAdmin, "setup/admin", {
        token, email: "regional-admin@example.test", password, account_name: "Regional",
      }));
      const inbox = await rowAdmin.newPage();
      await inbox.goto(origin + "/user/inbox");
      await inbox.getByRole("heading", { name: "Inbox", exact: true }).waitFor();
      assert.equal(new URL(inbox.url()).pathname, "/user/inbox");
      await inbox.close();
      pass("O08-inbox-before-data-or-model");
      const connected = parse(await request(rowAdmin, "setup/database", { url: "sqlite:" + source }));
      let restarted = false;
      for (let attempt = 0; attempt < 60; attempt++) {
        const state = await request(rowAdmin, "setup").catch(() => null);
        if (state?.status === 200) {
          const next = parse(state);
          if (!next.needs_database && next.boot && next.boot !== connected.boot) {
            restarted = true;
            break;
          }
        }
        await new Promise(resolve => setTimeout(resolve, 250));
      }
      assert.ok(restarted, "the restricted database must be active after restart");
      const regional = parse(await request(rowAdmin, "accounts")).accounts[0];
      const regionalPath = "accounts/" + regional.id;
      const roleRules = region => [
        { database: "main", table: "orders", access: "matching", column: "region", equals: "value", value: region },
        { database: "main", table: "private_orders", access: "hidden" },
      ];
      for (const [name, region] of [["north_reader", "north"], ["empty_reader", "unrepresented"]]) {
        const setup = parse(await request(rowAdmin, "setup"));
        parse(await request(rowAdmin, "setup/roles", { name, rules: roleRules(region), version: setup.config_revision }));
      }
      const initialAccess = await rowAdmin.newPage();
      await initialAccess.goto(origin + "/setup/continue?step=access");
      const role = initialAccess.getByRole("combobox", { name: /^Data role\b/ });
      await role.locator("option[value=empty_reader]").waitFor({ state: "attached" });
      assert.equal(await role.inputValue(), "");
      const reviewGrant = initialAccess.getByRole("button", { name: "Give me read access" });
      assert.ok(await reviewGrant.isDisabled());
      assert.equal((await request(rowAdmin, regionalPath + "/account-access/first-grant",
        { source: "main", role: "@identity" })).status, 403);
      await role.selectOption("north_reader");
      await reviewGrant.click();
      await initialAccess.getByRole("region", { name: "Review initial access" }).getByText(/read access to main/).waitFor();
      await initialAccess.getByRole("button", { name: "Apply read access" }).click();
      await initialAccess.getByRole("button", { name: /Continue to model setup|Check and save/ }).first().waitFor();
      const orders = { query: "query VisibleOrders { orders { id memo } }" };
      assert.deepEqual(parse(await request(rowAdmin, regionalPath + "/graphql", orders)).data.orders,
        [{ id: 1, memo: "only-north" }]);
      const check = async table => parse(await request(rowAdmin, regionalPath + "/access/check-read", { source: "main", table }));
      assert.deepEqual(await check("orders"), { status: "visible_row", source: "main" });
      assert.deepEqual(await check("private_orders"), { status: "no_eligible_table", source: "main" });
      const transport = regionalPath + "/account-access";
      const stored = parse(await request(rowAdmin, transport)).policy;
      assert.deepEqual(stored.source_ceiling, { main: false });
      assert.equal(stored.labels[0].role, "north_reader");
      const replacement = { version: stored.version, comment: "Verify an empty row scope",
        ceiling: { source_ceiling: { main: false }, label_roles: ["north_reader", "empty_reader"] },
        labels: [{ ...stored.labels[0], role: "empty_reader" }] };
      const reviewed = parse(await request(rowAdmin, transport + "/preview", replacement));
      parse(await request(rowAdmin, transport, { ...replacement, review: reviewed.review }, "PATCH"));
      assert.deepEqual(await check("orders"), { status: "no_visible_rows", source: "main" });
      assert.deepEqual(parse(await request(rowAdmin, regionalPath + "/graphql", orders)).data.orders, []);
      pass("O04-two-roles-and-restricted-sqlite-rows", "O06-empty-and-hidden-table");
    } finally {
      await rowAdmin.close();
    }
  }

  if (legacyBinary) {
    await stopServer();
    const upgradeWork = await mkdtemp(join(tmpdir(), "deeporg-upgrade-"));
    const upgradeEnv = { ...env, DEEPORG_STORE: join(upgradeWork, "store.sqlite") };
    server = spawn(resolve(legacyBinary), ["serve"], { env: upgradeEnv, cwd: upgradeWork });
    const oldLink = await waitForStartup(server, true);
    await waitForHTTP();
    const legacy = await browser.newContext();
    const oldToken = new URL(oldLink).searchParams.get("token");
    parse(await request(legacy, "setup/admin", { token: oldToken, email: "upgrade@example.test", password }));
    const oldDirectory = parse(await request(legacy, "accounts"));
    assert.equal(oldDirectory.accounts[0].name, "Default account");
    const oldPath = "accounts/" + oldDirectory.accounts[0].id;
    const invite = { email: "upgrade-member@example.test", role: "member" };
    const sent = parse(await request(legacy, oldPath + "/account-invites", invite));
    assert.equal((await request(legacy, oldPath + "/account-invites/preview", invite)).status, 404);
    const pending = parse(await request(legacy, oldPath + "/account-invites")).invites;
    assert.deepEqual(pending.map(item => item.id), [sent.id]);
    await stopServer();
    server = spawn(resolve(binary), ["serve"], { env: upgradeEnv, cwd: upgradeWork });
    await waitForStartup(server, false);
    await waitForHTTP();
    const newMember = await browser.newContext();
    const oldInvitePage = await newMember.newPage();
    await oldInvitePage.goto(sent.link);
    await oldInvitePage.getByLabel("Choose a password").fill(password);
    await oldInvitePage.getByRole("button", { name: "Create login and join" }).click();
    await oldInvitePage.getByRole("heading", { name: "You joined Default account" }).waitFor();
    assert.deepEqual(parse(await request(newMember, oldPath + "/access/me")).sources, []);
    assert.ok(parse(await request(legacy, oldPath + "/account-access?history=invitations")).events
      .some(item => item.action === "account_invite_accepted"));
    pass("R03-actual-old-server-and-upgrade");
  }
} catch (error) {
  console.error(String(error).replace(/([?#]token=)[-\w]+/g, "$1[redacted]")
    .replace(/((?:cookie|authorization|set-cookie):)[^\r\n]*/gi, "$1 [redacted]"));
  process.exitCode = 1;
} finally {
  console.log("Verified checks: " + [...planned].join(", "));
  await browser?.close();
  server.kill();
}
