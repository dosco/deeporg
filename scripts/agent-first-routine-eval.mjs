import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHmac } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as pause } from "node:timers/promises";
import { accessPatch } from "../serv/web/src/app/accessPolicy.js";

const [base, scratch] = process.argv.slice(2);
const runInFinance = process.env.GJ_FIRST_ROUTINE_ACCOUNT === "finance";
const accountInviteEval = process.env.GJ_ACCOUNT_INVITE_EVAL === "1";
const accountAccessEval = process.env.GJ_ACCOUNT_ACCESS_EVAL === "1" || accountInviteEval;
assert(base && scratch, "Run the shell entry point against an isolated install.");
const source = join(scratch, "customer.sqlite");
const store = join(scratch, "store.db");
const password = "isolated-eval-password-only";
const newSession = () => ({ cookie: "" });
const admin = newSession(), owner = newSession(), reviewer = newSession(), other = newSession();
const recipient = newSession();
const recipientEmail = "reports@example.test";
const restrictedRole = "limited_receivables";
const operationsRole = "operations_analyst";
const api = "routines/setup";
const name = "Weekly overdue receivables";
const goal = "Report the total amount in cents for overdue receivables. Include only rows with payment_state overdue.";
const approve = "Approve this routine";
const revise = "Request changes";

async function call(session, route, body, expected = 200, method = body === undefined ? "GET" : "POST") {
  let res;
  const scoped = session.account && /^(graphql|console\/bootstrap|routines|agent|notifications)(?:[/?]|$)/.test(route);
  if (scoped) route = "accounts/" + session.account + "/" + route;
  try {
    res = await fetch(base + "/api/v1/" + route, {
      method,
      headers: {
        Connection: "close",
        ...(session.cookie ? { Cookie: session.cookie } : {}),
        ...(session.bearer ? { Authorization: `Bearer ${session.bearer}` } : {}),
        ...(body === undefined ? {} : { "Content-Type": "application/json", Origin: base }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(190000),
    });
  } catch (err) {
    throw new TypeError(`Could not reach ${route}`, { cause: err });
  }
  const raw = await res.text();
  assert.equal(res.status, expected, `${route}: ${raw.slice(0, 250)}`);
  const cookie = res.headers.getSetCookie()[0];
  if (cookie) session.cookie = cookie.split(";")[0];
  return res.headers.get("content-type")?.includes("application/json") ? JSON.parse(raw) : raw;
}

async function editAccess(session, route, baseline, next, expected = 200, comment = "Verify account access", members = []) {
  const result = await call(session, route, accessPatch(baseline, next, comment, members), expected, "PATCH");
  if (expected !== 200) return result;
  const { policy } = await call(session, route);
  assert.equal(result.version, policy.version);
  return policy;
}

async function waitFor(read, acceptable, label, attempts = 70) {
  for (let attempt = 0; attempt < attempts; attempt++) {
    let value;
    try {
      value = await read();
    } catch (err) {
      if (err.name !== "TypeError" && err.code !== "ENOENT") throw err;
    }
    if (acceptable(value)) return value;
    await pause(1000);
  }
  assert.fail("Timed out waiting for " + label);
}

const fields = "id status version actions direction detail";
const readReview = (session, id) => gql(session, `query ($id: String!) { gj_review(where: {id: {eq: $id}}) { ${fields} } }`, { id });
const watches = (session) => gql(session, "query { gj_watch { id name enabled status next_fire_at routine_thread_id } }");
const latest = async (id) => call(owner, api + "?review=" + encodeURIComponent(id));
async function gql(session, query, variables = {}, shouldFail = false) {
  const result = await call(session, "graphql", { query, variables });
  if (shouldFail instanceof RegExp) {
    assert.match(JSON.stringify(result.errors || []), shouldFail);
  } else if (shouldFail) {
    assert(result.errors?.length, JSON.stringify(result));
  } else {
    assert(!result.errors?.length, JSON.stringify(result.errors));
  }
  return result.data;
}

const mutate = (session, review, action, extra = {}, shouldFail = false) => gql(session,
  `mutation ($id: String!, $input: json!) {
    gj_review(where: { id: { eq: $id } }, update: $input) { ${fields} }
  }`, { id: review.id, input: { action, expected_version: review.version, ...extra } }, shouldFail);

const boot = await waitFor(() => readFile(join(scratch, "server.log"), "utf8"),
  (log) => /\/setup\?token=[A-Za-z0-9_-]+/.test(log || ""), "setup link");
const token = boot.match(/\/setup\?token=([A-Za-z0-9_-]+)/)[1];
const adminLogin = await call(admin, "setup/admin", { token, email: "admin@example.test", password });
assert.match(adminLogin.user_id, /^[1-9][0-9]*$/);
const previousBoot = (await call(admin, "setup")).boot;
if (accountAccessEval) {
  // Connect writable fixtures so the label and compiler role must enforce the restrictions.
  const sources = [["main", source], ["finance", join(scratch, "finance.sqlite")], ["ops", join(scratch, "ops.sqlite")]]
    .map(([name, path]) => ({ name, path, kind: "database", type: "sqlite", access: { write: "authenticated", delete: "authenticated" } }));
  sources.find(({ name }) => name === "ops").access.grants = [{ role: operationsRole, tables: [
    { name: "tickets", columns: ["id", "status"], blocked_operations: ["insert", "upsert", "delete"] },
  ] }];
  execFileSync(join(scratch, "deeporg"), ["config", "apply"], {
    cwd: scratch, input: JSON.stringify({ sources, roles: [{ name: operationsRole }] }),
  });
} else {
  await call(admin, "setup/database", { type: "sqlite", path: source });
}
await waitFor(() => call(admin, "setup"), (state) => state && state.boot !== previousBoot && !state.needs_database, "database setup");
console.log(accountAccessEval ? "Connected the Billing, Finance, and Ops fixtures with source writes enabled." : "Connected the separately seeded SQLite database through Setup.");
const modelSetup = await call(admin, "setup/model", { provider: "openai", model: "gpt-6-luna", api_key: process.env.OPENAI_API_KEY });
await waitFor(() => call(admin, "setup"), (state) => state && state.boot !== modelSetup.boot && !state.needs_model, "model setup");

const roleSetup = await call(admin, "setup/roles", { name: restrictedRole, rules: [
  { database: "main", table: "receivables", access: "matching", column: "payment_state", equals: "value", value: "paid" },
] });
if (roleSetup.restarting) await waitFor(() => call(admin, "setup"),
  (state) => state && state.boot !== roleSetup.boot, "restricted role setup");

if (accountAccessEval) {
  const saved = await call(admin, "setup/roles", { name: operationsRole, rules: [
    { database: "ops", table: "ops_settings", access: "hidden" },
  ] });
  if (saved.restarting) await waitFor(() => call(admin, "setup"), (state) => state.boot !== saved.boot, "operations analyst role setup");
}

async function invite(session, email, role = "user") {
  const result = await call(admin, "setup/invites", { email, role });
  const token = new URL(result.link).searchParams.get("token");
  assert(token);
  const login = await call(session, "setup/invite", { token, password });
  assert.match(login.user_id, /^[1-9][0-9]*$/);
  const directory = await call(session, "accounts");
  assert.equal(directory.user_id, login.user_id);
  assert.deepEqual(directory.accounts, [], "A new login cannot grant itself an account.");
  assert.deepEqual((await call(session, "inbox/notifications")).notifications, []);
  return directory.user_id;
}
const [initialAccount] = (await call(admin, "accounts")).accounts;
assert.match(initialAccount.id, /^[1-9][0-9]*$/);
assert.equal(initialAccount.role, "admin");
const accountMembers = (id, user) => `accounts/${id}/account-members?user_id=${user}`;
const scoped = (session, account) => ({ ...session, account });
async function provisionRoutineAccess(account) {
  const route = `accounts/${account.id}/account-access`;
  const { policy } = await call(admin, route);
  const sources = accountAccessEval ? { main: true, finance: true, ops: true } : { main: true };
  await editAccess(admin, route, policy, {
    ...policy, source_ceiling: sources, label_roles: ["@identity", "user", restrictedRole],
    labels: [{ id: "routine_member", name: "Routine member", role: "@identity", sources }],
    default_label: "routine_member",
    assignments: { [account.membership_id]: "routine_member" },
  }, 200, "Allow the test account to use the fixture sources");
}
await provisionRoutineAccess(initialAccount);
if (accountInviteEval) {
  await runAccountInviteEval();
  process.exit(0);
}
const ownerID = await invite(owner, "requester@example.test");
const reviewerID = await invite(reviewer, "finance@example.test");
const otherID = await invite(other, "unrelated@example.test", restrictedRole);
await invite(recipient, accountAccessEval ? "casey@example.test" : recipientEmail);
if (accountAccessEval) {
  await runAccountAccessEval();
  process.exit(0);
}

await call(scoped(owner, initialAccount.id), "console/bootstrap", undefined, 404);
for (const user of [ownerID, reviewerID, otherID]) {
  await call(admin, accountMembers(initialAccount.id, user), {}, 204);
}
const initialOwner = scoped(owner, initialAccount.id);
const seededThread = (await gql(initialOwner, 'mutation { gj_thread(insert: {title: "Existing conversation"}) { id } }')).gj_thread.id;
const adminDirectory = await call(admin, "accounts");
assert.equal(adminLogin.user_id, adminDirectory.user_id);
const ownerDirectories = await Promise.all([call(owner, "accounts"), call(owner, "accounts")]);
const directory = ownerDirectories[0];
assert.deepEqual(ownerDirectories[0], ownerDirectories[1], "Concurrent requests must resolve the same numeric user.");
const [initial] = directory.accounts;
assert.notEqual(directory.user_id, adminDirectory.user_id);
assert.equal(initial.id, initialAccount.id);
assert.match(initial.membership_id, /^[1-9][0-9]*$/);
await call(owner, "accounts", { name: "Unauthorized" }, 403);

const { id: finance } = await call(admin, "accounts", { name: "Finance sandbox" }, 201);
const { id: operations } = await call(admin, "accounts", { name: "Operations sandbox" }, 201);
for (const account of (await call(admin, "accounts")).accounts.filter((account) => [finance, operations].includes(account.id))) {
  await provisionRoutineAccess(account);
}

const ownerFinance = scoped(owner, finance);
const ownerOps = scoped(owner, operations);
await call(ownerFinance, "console/bootstrap", undefined, 404);
await call(admin, accountMembers(finance, directory.user_id), {}, 204);
await call(admin, accountMembers(operations, directory.user_id), {}, 204);
await call(admin, accountMembers(finance, directory.user_id), {}, 204);
assert.deepEqual((await call(owner, "accounts")).accounts.map((item) => item.id), [initial.id, finance, operations]);
await call(owner, `accounts/${finance}/account-members`, undefined, 404);
await call(owner, `accounts/${finance}/setup/people`, undefined, 404);
await call(owner, "graphql", { query: "{ receivables { id } }" }, 400);
await call(admin, accountMembers(initial.id, adminDirectory.user_id), {}, 204, "DELETE");
assert(!(await call(admin, "accounts")).accounts.some((a) => a.id === initial.id));
assert((await call(admin, "accounts")).managed_accounts.some((a) => a.id === initial.id));
await call(scoped(admin, initial.id), "console/bootstrap", undefined, 404);
await call(scoped(admin, finance), "console/bootstrap");
await call(admin, accountMembers(initial.id, adminDirectory.user_id) + "&role=admin", {}, 204);
await call(scoped(admin, initial.id), "console/bootstrap");

assert((await gql(initialOwner, "query { gj_thread { id } }")).gj_thread.some((row) => row.id === seededThread));
assert.deepEqual((await gql(ownerFinance, "query { gj_thread { id } }")).gj_thread, []);
const privateThread = (await gql(ownerFinance, 'mutation { gj_thread(insert: {title: "Finance-only conversation"}) { id } }')).gj_thread.id;
for (const session of [ownerOps, initialOwner, scoped(admin, initial.id), scoped(admin, finance)]) {
  assert.deepEqual((await gql(session, `query { gj_thread(where: {id: {eq: "${privateThread}"}}) { id } }`)).gj_thread, []);
}
// Seed the two account-specific Inbox views in this isolated store. The REST
// handlers still have to resolve the current principal, membership and scope.
const sqlite = (sql) => execFileSync("sqlite3", [store, "-cmd", ".timeout 5000", sql], { encoding: "utf8" }).trim();
const noticeTable = sqlite("SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE '%_notifications';");
const threadTable = sqlite("SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE '%_threads';");
assert.match(noticeTable, /^[A-Za-z_]+$/);
assert.match(threadTable, /^[A-Za-z_]+$/);
assert.match(privateThread, /^[A-Za-z_0-9:-]+$/);
assert.match(seededThread, /^[A-Za-z_0-9:-]+$/);
sqlite(`INSERT INTO "${noticeTable}" (id, owner_id, account_id, kind, title, created_at)
  SELECT 'workspace-check-finance', owner_id, account_id, 'routine_answer', 'Finance account notice', '2026-03-10T12:00:01.000000Z'
  FROM "${threadTable}" WHERE id = '${privateThread}';
  INSERT INTO "${noticeTable}" (id, owner_id, account_id, kind, title, created_at)
  SELECT 'workspace-check-original', owner_id, account_id, 'routine_answer', 'Original account notice', '2026-03-10T12:00:00.000000Z'
  FROM "${threadTable}" WHERE id = '${seededThread}';`);
const readInbox = () => call(owner, "inbox/notifications?limit=100");
const checkNotices = (rows) => rows.notifications.filter((item) => item.id.startsWith("workspace-check-"));
const inboxMembership = (await call(owner, "accounts")).accounts.find((item) => item.id === finance);
const inboxBefore = await readInbox();
assert.deepEqual(checkNotices(inboxBefore).map((item) => [item.id, item.workspace_id]), [
  ["workspace-check-finance", finance], ["workspace-check-original", initial.id],
]);
assert.equal(inboxBefore.unseen_count, 2);
await call(initialOwner, "notifications/workspace-check-finance/seen", {}, 404);
await call(ownerFinance, "notifications/workspace-check-finance/seen", {});
assert.equal((await readInbox()).unseen_count, 1);

const stream = await fetch(base + `/api/v1/accounts/${finance}/notifications/stream`, {
  headers: { Cookie: owner.cookie, Accept: "text/event-stream" }, signal: AbortSignal.timeout(15000),
});
assert.equal(stream.status, 200);
assert.match(stream.headers.get("cache-control") || "", /private, no-store/);
const streamReader = stream.body.getReader();
assert(!((await streamReader.read()).done), "Expected the stream to start before revocation.");
await call(admin, accountMembers(finance, directory.user_id), {}, 204, "DELETE");
await call(ownerFinance, "console/bootstrap", undefined, 404);
while (!(await streamReader.read()).done) { /* Drain data already sent before revocation. */ }
assert.deepEqual(checkNotices(await readInbox()).map((item) => item.id), ["workspace-check-original"]);
await call(admin, accountMembers(finance, directory.user_id), {}, 204);
assert.notEqual((await call(owner, "accounts")).accounts.find((a) => a.id === finance).membership_id, inboxMembership.membership_id);
assert.deepEqual((await gql(ownerFinance, "query { gj_thread { id } }")).gj_thread, []);
assert.deepEqual(checkNotices(await readInbox()).map((item) => item.id), ["workspace-check-original"]);

const restricted = await call(other, "accounts");
await call(admin, accountMembers(finance, restricted.user_id), {}, 204);
const readReceivables = (session) => gql(session, "query { receivables(order_by: {id: asc}) { id payment_state } }");
const paid = { receivables: [{ id: 2, payment_state: "paid" }] };
for (const session of [scoped(other, initial.id), scoped(other, finance)]) {
  assert.deepEqual(await readReceivables(session), paid, "Selecting an account must preserve the row restriction.");
}
for (const [thread, account] of [[seededThread, initial], [privateThread, inboxMembership]]) {
  assert.equal(sqlite(`SELECT owner_id || ':' || account_id FROM "${threadTable}" WHERE id = '${thread}'`),
    account.membership_id + ":" + account.id);
}
assert((await gql(initialOwner, "query { gj_thread { id } }")).gj_thread.some((row) => row.id === seededThread));
console.log("Inbox merged both accounts, routed updates to the right account and dropped a revoked stream. Stored work uses numeric membership and account IDs. Row restrictions held across accounts.");
const financeThread = (await gql(ownerFinance, 'mutation { gj_thread(insert: {title: "Scoped calculation"}) { id } }')).gj_thread.id;
const financeAnswer = await call(ownerFinance, "agent", {
  thread_id: financeThread, instruction: "What is the sum of amount_cents for overdue receivables? Give the number in cents.",
});
const financeOracle = execFileSync("sqlite3", [source, "SELECT SUM(amount_cents) FROM receivables WHERE payment_state = 'overdue';"], { encoding: "utf8" }).trim();
assert.equal(financeAnswer.status, "answered", JSON.stringify(financeAnswer.errors || financeAnswer.answer));
assert(financeAnswer.answer.replaceAll(",", "").includes(financeOracle), financeAnswer.answer);
assert.equal((await call(owner, "accounts")).user_id, directory.user_id);
assert.equal((await call(owner, "accounts")).accounts.find((item) => item.id === finance)?.id, finance);
const routineAccount = runInFinance ? finance : initial.id;
const addMember = async (session, account = routineAccount) =>
  call(admin, accountMembers(account, (await call(session, "accounts")).user_id), {}, 204);
if (runInFinance) await addMember(reviewer);
for (const session of [owner, reviewer, other, recipient]) session.account = routineAccount;
console.log("One sign-in resolved to three accounts and isolated private threads after revocation and rejoining.");


const bootstrap = await call(owner, "console/bootstrap");
assert.equal(bootstrap.mrr_guide, undefined, "This must be a normal configured server.");
assert.equal(bootstrap.first_routine, true);
assert.equal(bootstrap.routine_team_delivery, true);
assert.equal(bootstrap.identity.role, "user");
const status = await call(owner, "agent/status");
assert.equal(status.model, "gpt-6-luna");
assert.equal(status.selection?.reviews, true);
assert.equal(status.selection?.provider, process.env.GJ_AGENT_SELECTION_PROVIDER);
assert.equal(status.selection?.model, process.env.GJ_AGENT_SELECTION_MODEL);

const draft = await call(owner, api, { action: "draft", plan: { goal } });
assert.match(draft.query, /sum_amount_cents/i, draft.query);
const plan = { name, goal, query: draft.query, cadence: "weekly", day: "1", time: "09:00", timezone: "UTC" };
const expected = () => execFileSync("sqlite3", [source, "SELECT SUM(amount_cents) FROM receivables WHERE payment_state = 'overdue';"], { encoding: "utf8" }).trim();
const preview = await call(owner, api, { action: "preview", plan });
assert.equal(preview.value, expected());
assert(preview.next > new Date().toISOString());
assert.deepEqual((await watches(owner)).gj_watch, []);
console.log(`Luna drafted an aggregate matching the external SQLite report oracle (${preview.value} cents).`);

await call(owner, api, { action: "preview", plan: { ...plan, query: "mutation { receivables(insert: {id: 88}) {id} }" } }, 422);
await call(owner, api, { action: "send", plan, reviewer: "requester@example.test", request_id: "self" }, 422);
const send = { action: "send", plan, reviewer: "finance@example.test", request_id: "approved-report" };
await call(owner, api, { ...send, reviewer: recipientEmail, request_id: "non-member" }, 422);
const request = await call(owner, api, send);
assert.equal((await call(owner, api, send)).id, request.id);
await call(owner, api, { ...send, plan: { ...plan, time: "10:00" } }, 409);
await mutate(owner, request, "schedule_routine", {}, true);
assert.deepEqual((await readReview(other, request.id)).gj_review, []);
assert.deepEqual((await readReview(reviewer, request.id)).gj_review.map((row) => row.id), [request.id]);
await call(other, api + "?review=" + request.id, undefined, 404);
const incoming = (await gql(reviewer, `query { gj_review { ${fields} } }`)).gj_review.find((row) => row.id === request.id);
assert(incoming, "The existing Inbox must show the named teammate’s request.");
assert.equal(incoming.detail.routine_setup.query, plan.query);
assert(!JSON.stringify(incoming).includes(preview.value), "Do not share the requester's sample result.");
await mutate(owner, request, "answer", { value: approve }, true);
await mutate(other, request, "answer", { value: approve }, true);
assert.deepEqual((await watches(owner)).gj_watch, []);

const suggestion = (await mutate(reviewer, incoming, "match", { value: "The numbers are calculated the way Finance needs. Go ahead and put this on the calendar." })).gj_review;
assert.equal(suggestion.detail.choice, approve, JSON.stringify(suggestion.detail));
assert.equal((await latest(request.id)).status, "needs_review", "The decision model cannot approve or schedule.");
await mutate(reviewer, incoming, "answer", { value: approve });
const ready = await latest(request.id);
assert(ready.actions.includes("schedule_routine"));
assert.deepEqual((await watches(owner)).gj_watch, [], "Reviewer approval alone may not create a scheduled watch.");
await mutate(owner, request, "schedule_routine", {}, true);
const scheduled = (await mutate(owner, ready, "schedule_routine")).gj_review;
assert.equal(scheduled.status, "completed");
const watch = (await watches(owner)).gj_watch.find((row) => row.id === scheduled.detail.watch_id);
assert(watch?.enabled && watch.next_fire_at);
await mutate(owner, ready, "schedule_routine");
assert.equal((await watches(owner)).gj_watch.length, 1, "A retried activation must not duplicate a watch.");
console.log("The decision model suggested approval. Only the named reviewer could decide, and only the requester could schedule.");

const delivery = "routines/delivery?watch=" + encodeURIComponent(watch.id);
const audience = await call(owner, delivery);
const putAudience = (session, version, recipients, status = 200) => call(session, delivery, { version, recipients }, status, "PUT");
await call(reviewer, delivery, undefined, 404);
await putAudience(reviewer, audience.version, [recipientEmail], 404);
await putAudience(owner, audience.version, ["unrelated@example.test"], 422);
await putAudience(owner, audience.version, [recipientEmail], 422);
await addMember(recipient);
const anotherAccount = runInFinance ? initial.id : finance;
await call(scoped(owner, anotherAccount), "routines/setup?review=" + request.id, undefined, 404);
const activeAudience = await putAudience(owner, audience.version, [recipientEmail]);
assert.deepEqual(activeAudience.recipients, [recipientEmail]);
await putAudience(owner, audience.version, [], 409);

const rejected = await call(owner, api, { ...send, plan: { ...plan, name: "Second proposal" }, request_id: "rejected-report" });
const secondIncoming = (await readReview(reviewer, rejected.id)).gj_review[0];
await mutate(reviewer, secondIncoming, "answer", { value: revise });
const rejectedState = await latest(rejected.id);
await mutate(owner, rejectedState, "schedule_routine", {}, true);
assert.equal((await watches(owner)).gj_watch.length, 1);
await gql(owner, `mutation ($id: String!) {
  gj_watch(where: { id: { eq: $id } }, update: { query: "query { receivables { count_id } }" }) { id }
}`, { id: watch.id }, true);

// Move only the due time of this watch in the test install. The production
// scheduler still performs the read, event creation and thread delivery.
async function forceRoutineDue(session, watchID, offset) {
  assert.match(watchID, /^watch:[a-f0-9]+$/);
  const due = new Date(Date.now() - offset).toISOString();
  const table = execFileSync("sqlite3", [store, "SELECT name FROM sqlite_master WHERE type='table' AND name LIKE '%_watches';"], { encoding: "utf8" }).trim();
  assert.match(table, /^[a-zA-Z_]+$/);
  const changed = execFileSync("sqlite3", [store, "-cmd", ".timeout 5000", `UPDATE "${table}" SET next_fire_at = '${due}' WHERE id = '${watchID}'; SELECT changes();`], { encoding: "utf8" }).trim();
  assert.equal(changed, "1");
  // An unchanged active watch preserves its clock and wakes the normal scheduler.
  await gql(session, `mutation ($id: String!) {
    gj_watch(where: { id: { eq: $id } }, update: { enabled: true }) { id }
  }`, { id: watchID });
}

const tick = async (offset) => {
  const value = expected();
  await forceRoutineDue(owner, watch.id, offset);
  const delivered = await waitFor(async () => {
    const data = await gql(owner,
      `query ($id: String!) { gj_watch_event(where:{watch_id:{eq:$id}}, limit:20) { receipt_json data_json delivery_status } }`, { id: watch.id });
    for (const event of data.gj_watch_event) {
      const receipt = typeof event.receipt_json === "string" ? JSON.parse(event.receipt_json) : event.receipt_json;
      const snapshot = typeof event.data_json === "string" ? JSON.parse(event.data_json) : event.data_json;
      if (event.delivery_status === "delivered" && receipt?.answer_status === "answered" && snapshot?.value === value) return receipt;
    }
  }, Boolean, "the database-backed scheduled report");
  assert(delivered.thread_id && delivered.run_id);
  const report = `query ($thread: String!, $run: String!) {
    gj_thread_message(where: { thread_id: {eq: $thread}, run_id: {eq: $run}, role: {eq: "assistant"} }) { content }
  }`;
  const refs = { thread: delivered.thread_id, run: delivered.run_id };
  const messages = (await gql(owner, report, refs)).gj_thread_message;
  assert.equal(messages.length, 1);
  assert(messages[0].content.includes(`**${value}**`), messages[0].content);
  assert.deepEqual((await gql(reviewer, report, refs)).gj_thread_message, [], "The reviewer must not see the requester's report thread.");
};
const reportNotices = async (session) => (await call(session, "notifications")).notifications
  .filter((notice) => notice.kind === "team_routine_report");
const openReport = (session, notice, status = 200) =>
  call(session, "notifications/" + encodeURIComponent(notice.id) + "/routine-report", undefined, status);

await tick(10000);
const [firstNotice] = await reportNotices(recipient);
assert(firstNotice, "The separate recipient should have an Inbox report.");
const firstReport = await openReport(recipient, firstNotice);
assert.equal(firstReport.value, expected());
assert.equal(firstReport.plan.query, plan.query);
assert.equal(firstReport.previous, undefined);
assert(!JSON.stringify(firstNotice).includes(firstReport.value), "The notification preview must not carry the value.");
assert.deepEqual(await reportNotices(reviewer), []);
assert.deepEqual(await reportNotices(other), []);
await openReport(reviewer, firstNotice, 404);
await openReport(other, firstNotice, 404);
execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (6, 'overdue', 6500);"]);
await tick(1000);
const notices = await reportNotices(recipient);
assert.equal(notices.length, 2);
const [secondNotice] = notices;
const secondReport = await openReport(recipient, secondNotice);
assert.equal(secondReport.value, expected());
assert.equal(secondReport.previous.value, firstReport.value);

const threadEndpoint = "notifications/" + encodeURIComponent(secondNotice.id) + "/thread";
assert.equal(secondReport.conversation_available, true);
const recipientDirectory = await call(recipient, "accounts");
await call(admin, accountMembers(operations, recipientDirectory.user_id), {}, 204);
const unified = await call(recipient, "inbox/notifications?limit=100");
assert(unified.notifications.some((item) => item.id === secondNotice.id && item.workspace_id === routineAccount));
assert.deepEqual((await call(scoped(recipient, operations), "notifications")).notifications, []);
await call(scoped(recipient, operations), threadEndpoint, {}, 404);
const opened = await Promise.all([call(recipient, threadEndpoint, {}), call(recipient, threadEndpoint, {})]);
const [{ data: conversation }, { data: reopened }] = opened;
assert.equal(conversation.id, reopened.id, "Opening the same Inbox item must reuse the thread.");
assert.equal(conversation.channel, "notification");
await gql(recipient, `mutation { gj_thread(insert: {title: "Forged source", channel: "notification"}) { id } }`, {}, true);
await call(owner, threadEndpoint, {}, 404);
await call(other, threadEndpoint, {}, 404);
await call(scoped(admin, routineAccount), threadEndpoint, {}, 404);
const getConversation = (session) => gql(session, `query ($thread: String!) {
  gj_thread(where: {id: {eq: $thread}}) {id source_available}
  gj_thread_message(where: {thread_id: {eq: $thread}}) {id role content}
  gj_thread_run(where: {thread_id: {eq: $thread}}) {id status llm_calls}
}`, { thread: conversation.id });
const ask = (session, instruction, expectedStatus = 200, input = {}) =>
  call(session, "agent", { instruction, thread_id: conversation.id, ...input }, expectedStatus);
const numericAnswer = (answer) => (answer?.match(/\d[\d,]*/g) || []).map((value) => Number(value.replaceAll(",", "")));
const seeAnswer = (answer, cents) => {
  assert.equal(answer.status, "answered", JSON.stringify(answer.errors || answer.answer));
  assert(numericAnswer(answer.answer).includes(Number(cents)), answer.answer);
  assert(!answer.approval && !answer.review);
};

execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (7, 'overdue', 250);"]);
const scheduledAnswer = await ask(recipient, "How many cents did this report record? Give me the scheduled reading, not a fresh total.", 200,
  { context: { inbox_item: { data: { value: "987654321" } } } });
seeAnswer(scheduledAnswer, secondReport.value);
assert(!numericAnswer(scheduledAnswer.answer).includes(987654321), "Client context cannot replace Inbox evidence.");
assert(!numericAnswer(scheduledAnswer.answer).includes(Number(expected())), "The historical answer must use the stored reading.");
const currentAnswer = await ask(recipient, "How much is overdue right now, in cents, using the same calculation?");
seeAnswer(currentAnswer, expected());
assert(currentAnswer.actions?.some((action) => action.status === "ok" &&
  ["execute_graphql", "execute_sql", "execute_raw_query"].includes(action.tool) &&
  /sum[_\s(]/i.test(JSON.stringify(action.args || action.summary))), "A fresh total must come from a successful database aggregate.");
const transcript = await getConversation(recipient);
assert.equal(transcript.gj_thread[0].source_available, true);
assert.equal(transcript.gj_thread_message.length, 4);
assert.equal(transcript.gj_thread_run.length, 2);
for (const session of [owner, reviewer, other, scoped(admin, routineAccount)]) {
  assert.deepEqual(await getConversation(session), { gj_thread: [], gj_thread_message: [], gj_thread_run: [] });
  await ask(session, "What was the latest reading?", 404);
}
const replay = "agent/runs/" + encodeURIComponent(currentAnswer.run_id) + "/events";
assert.match(await call(recipient, replay), /event: result/);
await call(scoped(admin, routineAccount), replay, undefined, 404);
const transcriptURL = new URL(base + "/api/v1/accounts/" + routineAccount + "/graphql");
transcriptURL.searchParams.set("query", `query { gj_thread_message(where: {thread_id: {eq: "${conversation.id}"}}) { content } }`);
const transcriptGET = await fetch(transcriptURL, { headers: { Cookie: recipient.cookie } });
assert.equal(transcriptGET.status, 200);
assert.match(transcriptGET.headers.get("cache-control"), /private, no-store/);
assert.equal(transcriptGET.headers.get("etag"), null);
assert.equal((await transcriptGET.json()).data.gj_thread_message.length, 4);
console.log("Luna distinguished the recorded reading from a fresh database aggregate in the recipient’s private thread.");

const routineAccess = `accounts/${routineAccount}/account-access`;
const beforeCeiling = (await call(admin, routineAccess)).policy;
const narrowedCeiling = await editAccess(admin, routineAccess, beforeCeiling, { ...beforeCeiling, source_ceiling: { main: false } });
assert.equal((await openReport(recipient, secondNotice)).value, secondReport.value);
assert.deepEqual(await getConversation(recipient), { gj_thread: [], gj_thread_message: [], gj_thread_run: [] });
await ask(recipient, "What was the latest reading?", 404);
await call(recipient, replay, undefined, 404);
const { data: narrowedConversation } = await call(recipient, threadEndpoint, {});
assert.notEqual(narrowedConversation.id, conversation.id);
await editAccess(admin, routineAccess, narrowedCeiling, beforeCeiling);
console.log("The report stayed readable after narrowing its account ceiling, and its old follow-up transcript became unavailable.");

async function assertReportRevocation(session, thread, revoke) {
  const inFlight = await fetch(base + "/api/v1/accounts/" + routineAccount + "/agent", {
    method: "POST",
    headers: { Cookie: session.cookie, Origin: base, "Content-Type": "application/json", Accept: "text/event-stream" },
    body: JSON.stringify({ thread_id: thread, instruction: "Which invoices make up the current overdue total? Show their invoice IDs and amounts in cents." }),
    signal: AbortSignal.timeout(190000),
  });
  assert.equal(inFlight.status, 200);
  const reader = inFlight.body.getReader();
  const decoder = new TextDecoder();
  let events = "";
  while (!events.includes("event: run")) {
    const { done, value } = await reader.read();
    assert(!done, "Expected the run to start before testing in-flight revocation.");
    events += decoder.decode(value, { stream: true });
  }
  await revoke();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    events += decoder.decode(value, { stream: true });
  }
  const outcomeFrame = events.split("\n\n").find((frame) => frame.split("\n").includes("event: result"));
  if (outcomeFrame) {
    const outcome = JSON.parse(outcomeFrame.split("\n").find((line) => line.startsWith("data: ")).slice(6));
    assert.equal(outcome.status, "error");
    assert.match(outcome.errors[0].message, /source for this conversation is no longer available/);
    assert.equal(outcome.answer, undefined);
  }
  assert.doesNotMatch(events, /event: (delta|action)/, "An in-flight revocation must not release partial results.");
}
await assertReportRevocation(recipient, conversation.id, () =>
  call(admin, "setup/people", { email: recipientEmail, role: restrictedRole }));
await openReport(recipient, secondNotice, 404);
await ask(recipient, "Remind me what the report said.", 404);
await call(recipient, replay, undefined, 404);
assert.deepEqual(await getConversation(recipient), {
  gj_thread: [{ id: conversation.id, source_available: false }], gj_thread_message: [], gj_thread_run: [],
});
const broad = await gql(recipient, `query ($run: String!) {
  gj_thread_message(where: {run_id: {eq: $run}}) { content }
  gj_thread_run(where: {id: {eq: $run}}) { status }
}`, { run: currentAnswer.run_id });
assert.deepEqual(broad, { gj_thread_message: [], gj_thread_run: [] });
console.log("Revoking the recipient’s access during a live turn suppressed its answer and blocked subsequent turns and replay.");

await tick(1000);
assert.equal((await reportNotices(recipient)).length, 2, "A recipient who changed roles must not get the next report.");
const deliveryIssues = (await call(owner, "notifications")).notifications.filter((notice) => notice.kind === "team_routine_report_issue");
assert.equal(deliveryIssues.length, 1);
await call(admin, "setup/people", { email: recipientEmail, role: "user" });
await openReport(recipient, secondNotice);
const cleared = await putAudience(owner, activeAudience.version, []);
await openReport(recipient, secondNotice, 404);
await ask(recipient, "Remind me what the report said.", 404);
await call(recipient, replay, undefined, 404);
execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (8, 'overdue', 125);"]);
await tick(1000);
assert.equal((await reportNotices(recipient)).length, 2, "Removing a recipient must stop future notices.");
const grantedAgain = await putAudience(owner, cleared.version, [recipientEmail]);
await openReport(recipient, secondNotice, 404);
await ask(recipient, "Can you still see the old report?", 404);
assert.equal((await getConversation(recipient)).gj_thread[0].source_available, false);
console.log("Inbox delivery exposed the current and previous scheduled readings only to the selected teammate. A narrower role blocked old links and the next report, with one owner notice.");
console.log("Removing a recipient stopped future deliveries. Re-adding them left old links revoked.");

execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (9, 'overdue', 75);"]);
await tick(1000);
const afterRegrant = await reportNotices(recipient);
assert.equal(afterRegrant.length, 3);
const [recentNotice] = afterRegrant;
const recentReport = await openReport(recipient, recentNotice);
assert.equal(recentReport.value, expected());
assert.equal(recentReport.previous, undefined, "A new grant must start without the old grant's history.");

const staleSession = { ...recipient };
await call(admin, "setup/people", { email: recipientEmail, remove: true });
await openReport({ ...staleSession }, recentNotice, 401);
const replacement = newSession();
await invite(replacement, recipientEmail);
await addMember(replacement);
replacement.account = routineAccount;
await openReport({ ...staleSession }, recentNotice, 401);
await ask({ ...staleSession }, "What did that report say?", 401);
await openReport(replacement, recentNotice, 404);
await call(replacement, threadEndpoint, {}, 404);
await ask(replacement, "What did that report say?", 404);
await call(replacement, replay, undefined, 404);
assert.deepEqual(await getConversation(replacement), { gj_thread: [], gj_thread_message: [], gj_thread_run: [] });
const beforeOffboardedTick = (await reportNotices(replacement)).length;
execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (10, 'overdue', 100);"]);
await tick(1000);
assert.equal((await reportNotices(replacement)).length, beforeOffboardedTick, "The new account must not inherit scheduled delivery.");
const clearedOldAccount = await putAudience(owner, grantedAgain.version, []);
await putAudience(owner, clearedOldAccount.version, [recipientEmail]);
await openReport(replacement, recentNotice, 404);
console.log("Offboarding invalidated the old session. Re-inviting the same email did not inherit old conversations, report links, or future deliveries.");

{
  execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (11, 'overdue', 250);"]);
  await tick(1000);
  const [replacementNotice] = await reportNotices(replacement);
  assert(replacementNotice);
  const replacementEndpoint = "notifications/" + encodeURIComponent(replacementNotice.id) + "/thread";
  const { data: replacementThread } = await call(replacement, replacementEndpoint, {});
  const replacementID = (await call(replacement, "accounts")).user_id;
  await assertReportRevocation(replacement, replacementThread.id, () =>
    call(admin, accountMembers(routineAccount, replacementID), {}, 204, "DELETE"));
  await openReport(replacement, replacementNotice, 404);
  await addMember(replacement);
  await openReport(replacement, replacementNotice, 404);
  await call(replacement, "agent", { instruction: "What did the last report say?", thread_id: replacementThread.id }, 404);
  execFileSync("sqlite3", [source, "INSERT INTO receivables VALUES (12, 'overdue', 500);"]);
  await tick(1000);
  assert.deepEqual(await reportNotices(replacement), []);
  console.log("Membership withdrawal during a report follow-up stopped the stream. Rejoining did not restore its report grant.");

  const draftDecision = async (title) => {
    const { id: thread } = (await gql(owner, 'mutation ($title: String!) { gj_thread(insert: {title: $title}) {id} }', { title })).gj_thread;
    const turn = await call(owner, "agent", { thread_id: thread,
      instruction: "Ask a teammate whether pending invoices should be counted with overdue receivables. Draft the question and wait for their answer. Once they decide, report the matching total in cents." });
    assert.equal(turn.status, "needs_clarification", turn.answer);
    const proposal = turn.review;
    assert(proposal?.choose_teammate && proposal.id && proposal.question, JSON.stringify(proposal));
    const draftRows = await gql(owner, 'query ($run: String!) { gj_thread_message(where:{run_id:{eq:$run},role:{eq:"assistant"}}) {id} }', { run: turn.run_id });
    assert.equal(draftRows.gj_thread_message.length, 1);
    const sent = (await mutate(owner, proposal, "send", {
      message_id: draftRows.gj_thread_message[0].id, reviewer: "finance@example.test",
      question: "Should pending receivables count with overdue receivables?",
      options: ["Only overdue receivables", "Include pending receivables"],
    })).gj_review;
    assert.equal(sent.status, "needs_review");
    assert(sent.detail.background_offer);
    const outside = scoped(reviewer, anotherAccount);
    if (runInFinance) assert.deepEqual((await readReview(outside, sent.id)).gj_review, []);
    else await call(outside, "graphql", { query: "{ gj_review { id } }" }, 404);
    assert.deepEqual((await readReview(other, sent.id)).gj_review, []);
    const delegated = (await mutate(owner, sent, "delegate", { target: sent.detail.background_offer })).gj_review;
    assert.equal(delegated.detail.background_enabled, true);
    return { id: sent.id, thread };
  };
  const first = await draftDecision("Finance background review");
  const answer = async (id) => {
    const incoming = (await readReview(reviewer, id)).gj_review[0];
    assert(incoming?.actions.includes("answer"));
    await mutate(reviewer, incoming, "answer", { value: "Only overdue receivables" });
  };
  await answer(first.id);
  const completed = await waitFor(async () => (await readReview(owner, first.id)).gj_review[0],
    (r) => r?.status === "completed", "Finance background continuation", 190);
  const result = await gql(owner, 'query ($thread: String!, $run: String!) { gj_thread_message(where:{thread_id:{eq:$thread},run_id:{eq:$run},role:{eq:"assistant"}}) {content} }',
    { thread: first.thread, run: completed.detail.result_run_id });
  assert.equal(result.gj_thread_message.length, 1);
  assert(numericAnswer(result.gj_thread_message[0].content).includes(Number(expected())));
  console.log("A named Finance reviewer answered, and Luna resumed once under the requester's selected account membership.");

  const pending = await draftDecision("Finance background review before removal");
  await call(admin, accountMembers(routineAccount, directory.user_id), {}, 204, "DELETE");
  await call(owner, "console/bootstrap", undefined, 404);
  const relogin = newSession();
  assert.equal((await call(relogin, "auth/session", { method: "password", email: "requester@example.test", password })).user_id, directory.user_id);
  assert(!(await call(relogin, "accounts")).accounts.some((account) => account.id === routineAccount));
  await call(scoped(relogin, operations), "console/bootstrap");
  await answer(pending.id);
  const reviewsTable = sqlite("SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE '%_human_reviews';");
  assert.match(reviewsTable, /^[A-Za-z_]+$/);
  assert.match(pending.id, /^question_[a-f0-9]+$/);
  await waitFor(() => sqlite(`SELECT state || ':' || json_extract(document, '$.Attempt') FROM "${reviewsTable}" WHERE id='${pending.id}';`),
    (row) => row === "ready:0", "background consent cancellation after membership removal");
  await addMember(owner);
  assert.deepEqual((await readReview(owner, pending.id)).gj_review, []);
  const originalThread = runInFinance ? financeThread : seededThread;
  assert.deepEqual((await gql(owner, 'query ($id: String!) { gj_thread(where:{id:{eq:$id}}) {id} }',
    { id: originalThread })).gj_thread, []);
  console.log("Withdrawing the requester’s membership cancelled queued background access before Luna ran. A new membership did not restore the old review.");
}

async function runAccountAccessEval() {
  const { id } = await call(admin, "accounts", { name: "Access pilot" }, 201);
  const access = `accounts/${id}/account-access`;
  const initialData = await call(admin, access);
  assert.deepEqual(initialData.policy.source_ceiling, {});
  assert.deepEqual(initialData.policy.labels, []);
  await call(owner, access, undefined, 404);
  const grant = (user, role) => call(admin, `accounts/${id}/account-members?user_id=${user}&role=${role}`, {}, 204);
  const requester = (await call(owner, "accounts")).user_id;
  const expert = (await call(reviewer, "accounts")).user_id;
  const observer = (await call(other, "accounts")).user_id;
  await grant(requester, "member");
  await grant(expert, "admin");
  await grant(observer, "member");
  await call(admin, accountMembers(initialAccount.id, requester), {}, 204);
  await call(admin, accountMembers(initialAccount.id, expert), {}, 204);
  for (const session of [owner, reviewer, other]) session.account = id;
  assert(!JSON.stringify(await gql(owner, "query { gj_catalog { id } }")).includes("receivables"));
  await gql(owner, "query { receivables { id } }", {}, true);

  const accessState = await call(admin, access);
  const versions = new Map([[accessState.policy.version, accessState.policy]]);
  const save = async (session, policy, status = 200, comment, members) => {
    const previous = versions.get(policy.version);
    assert(previous, "Missing draft baseline");
    const result = await editAccess(session, access, previous, policy, status, comment, members);
    if (status === 200) versions.set(result.version, result);
    return result;
  };

  const membership = (id) => accessState.members.find((member) => member.user_id === id).membership_id;
  const rmid = membership(requester), emid = membership(expert), omid = membership(observer);
  const accountAdminView = await call(reviewer, access);
  assert.equal(accountAdminView.can_manage_ceiling, false);
  assert.deepEqual(accountAdminView.sources || [], []);
  assert.equal(accessState.can_manage_ceiling, true);
  await call(owner, access, undefined, 404);
  await call(reviewer, `accounts/${initialAccount.id}/account-access`, undefined, 404);
  await call(reviewer, accountMembers(initialAccount.id, observer), {}, 404);
  await call(reviewer, "setup/roles", { name: "unauthorized_installation_role", rules: [] }, 403);
  const setup = await call(admin, "setup/details");
  assert(setup.access_revision, "Setup did not return its current revision");
  const tableDraft = {
    version: setup.access_revision,
    comment: "Review the visibility of Billing and Finance tables together",
    changes: [
      { database: "main", tables: { billing_settings: "admins" } },
      { database: "finance", tables: { expenses: "admins" } },
    ],
  };
  await call(reviewer, "setup/access", tableDraft, 403, "PATCH");
  await call(admin, "setup/access", {
    ...tableDraft,
    changes: [tableDraft.changes[1], { database: "main", tables: { receivables: "admins" } }],
  }, 400, "PATCH");
  assert.equal((await call(admin, "setup/details")).access_revision, setup.access_revision);
  await call(admin, "setup/access", tableDraft, 200, "PATCH");
  const applied = await call(admin, "setup/details");
  assert.notEqual(applied.access_revision, setup.access_revision);
  assert.equal(applied.access_history[0].comment, tableDraft.comment);
  assert(applied.access_history[0].user_id, "The audit entry did not identify the administrator");
  assert.deepEqual(applied.access_history[0].sources.slice().sort(), ["finance", "main"]);
  await call(admin, "setup/access", tableDraft, 409, "PATCH");
  assert.equal((await call(admin, "setup/details")).access_revision, applied.access_revision);
  await call(admin, "setup/access", {
    version: applied.access_revision,
    comment: "Restore data visibility for the scoped access eval",
    changes: tableDraft.changes.map(({ database }) => ({ database, tables: {} })),
  }, 200, "PATCH");
  console.log("One Setup batch applied edits across Billing and Finance, recorded the actor and comment, and rejected a stale revision.");
  await call(reviewer, "accounts", { name: "Unauthorized account" }, 403);
  await save(reviewer, { ...accessState.policy, source_ceiling: { main: true } }, 403);
  await save(reviewer, { ...accessState.policy, label_roles: [restrictedRole] }, 403);
  const opsExcluded = await save(admin, { ...accessState.policy, source_ceiling: { main: false }, label_roles: ["user"] });
  const billingLabel = { id: "billing_reader", name: "Billing reader", role: "user", sources: { main: false } };
  const paidLabel = { id: "paid_billing", name: "Paid invoices only", role: restrictedRole, sources: { main: false } };
  await save(reviewer, { ...opsExcluded, labels: [paidLabel] }, 403);
  await save(reviewer, { ...opsExcluded, labels: [{ ...billingLabel, sources: { main: true } }] }, 403);
  await save(reviewer, { ...opsExcluded, labels: [{ ...billingLabel, sources: { ops: false } }] }, 403);
  const ceiling = await save(admin, { ...opsExcluded, source_ceiling: { main: false, finance: false, ops: true }, label_roles: ["user", restrictedRole, operationsRole] });
  const caseyLabel = { id: "operations_analyst", name: "Operations analyst", role: operationsRole, sources: { main: false, finance: false, ops: true } };
  const labeled = await save(reviewer, { ...ceiling,
    labels: [
      billingLabel,
      paidLabel,
    ],
  });
  assert.equal((await call(reviewer, access)).can_define_labels, true);
  assert.equal((await call(admin, access)).can_define_labels, true);
  await save(reviewer, { ...labeled, labels: [{ ...labeled.labels[0], sources: { main: true, ops: true } }] }, 403);
  const invalid = accessPatch(labeled, { ...labeled, description: "Should roll back" }, "Rejected batch", [
    { user_id: "9223372036854775807", role: "member" },
  ]);
  await call(reviewer, access, invalid, 400, "PATCH");
  assert.equal((await call(admin, access)).policy.version, labeled.version);
  const recipientID = (await call(recipient, "accounts")).user_id;
  const assigned = await save(reviewer, { ...labeled, description: "Source access pilot",
    labels: [billingLabel, { ...paidLabel, description: "Only paid invoices" }, caseyLabel],
    assignments: { [rmid]: "paid_billing", [emid]: "billing_reader", [omid]: "billing_reader" },
    teams: [{ id: "billing", name: "Billing", description: "Receivables reviewers", subjects: ["overdue receivables"], members: { [emid]: { review: true }, [omid]: {} } }],
  }, 200, "Give Casey scoped billing access and route the first review", [
    { user_id: recipientID, role: "member", label_id: caseyLabel.id },
  ]);
  const casey = scoped(recipient, id);
  assert.equal((await call(casey, "agent/status")).role_class, operationsRole);
  assert.deepEqual((await gql(casey, "query { receivables(id:2) { id } expenses(id:10) { id } }")).receivables, { id: 2 });
  assert.deepEqual((await gql(casey, "query { expenses(id:10) { amount_cents } }")).expenses, { amount_cents: 2795 });
  const updateTicket = 'mutation { tickets(id:501, update:{status:"triaged"}) { id status } }';
  assert.deepEqual((await gql(casey, updateTicket)).tickets, { id: 501, status: "triaged" });
  for (const query of [
    'mutation { receivables(id:2, update:{payment_state:"open"}) { id } }',
    'mutation { expenses(id:10, update:{amount_cents:0}) { id } }',
  ]) await gql(casey, query, {}, /unavailable for this operation/);
  for (const query of [
    'mutation { tickets(insert:{id:503,status:"open"}) { id } }',
    'mutation { tickets(where:{id:{eq:501}}, upsert:{id:501,status:"open"}) { id } }',
    'mutation { tickets(id:501, delete:true) { id } }',
  ]) await gql(casey, query, {}, /blocked: tickets/);
  await gql(casey, 'mutation { ops_settings(id:1, update:{value:"changed"}) { id } }', {}, /ops_settings.*(not found|does not exist)|blocked: ops_settings/);
  const ticketStatus = execFileSync("sqlite3", [join(scratch, "ops.sqlite"), "SELECT status FROM tickets WHERE id=501"], { encoding: "utf8" }).trim();
  assert.equal(ticketStatus, "triaged");
  const financeAccount = await call(admin, "accounts", { name: "Finance only" }, 201);
  const financeAccess = `accounts/${financeAccount.id}/account-access`;
  const financePolicy = (await call(admin, financeAccess)).policy;
  await editAccess(admin, financeAccess, financePolicy, {
    ...financePolicy, source_ceiling: { finance: false }, label_roles: ["user"],
    labels: [{ ...caseyLabel, name: "Finance reader", role: "user", sources: { finance: false } }],
  }, 200, "Assign Casey a different label in Finance", [{ user_id: recipientID, role: "member", label_id: caseyLabel.id }]);
  const caseyFinance = scoped(recipient, financeAccount.id);
  assert.equal((await call(caseyFinance, "agent/status")).role_class, "user");
  assert.deepEqual((await gql(caseyFinance, "query { expenses(id:10) { id } }")).expenses, { id: 10 });
  const discovery = (session) => gql(session, `query {
    gj_catalog(where: {kind: {in: ["source", "table", "column", "relationship"]}}, limit: 100) {
      id database_name table_name column_name owner_source evidence_json edges_json
    }
  }`);
  const mcpCatalog = async (session, args = { search: "tickets", explain: true }, expected = 200) => {
    const response = await fetch(`${base}/api/v1/accounts/${session.account}/mcp`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${session.cookie.slice(session.cookie.indexOf("=") + 1)}`,
        Accept: "application/json, text/event-stream",
        "Content-Type": "application/json",
        "Mcp-Protocol-Version": "2026-07-28",
        "Mcp-Method": "tools/call",
        "Mcp-Name": "query_catalog",
      },
      body: JSON.stringify({
        jsonrpc: "2.0", id: "access-catalog", method: "tools/call", params: {
          name: "query_catalog", arguments: args,
          _meta: {
            "io.modelcontextprotocol/protocolVersion": "2026-07-28",
            "io.modelcontextprotocol/clientCapabilities": {},
            "io.modelcontextprotocol/clientInfo": { name: "account-access-eval", version: "1" },
          },
        },
      }),
      signal: AbortSignal.timeout(15000),
    });
    const raw = await response.text();
    assert.equal(response.status, expected, raw.slice(0, 250));
    assert.match(response.headers.get("cache-control") || "", /private, no-store/);
    if (expected !== 200) return;
    const messages = response.headers.get("content-type")?.includes("text/event-stream")
      ? raw.split(/\r?\n\r?\n/).map((event) =>
        event.split(/\r?\n/).filter((line) => line.startsWith("data:")).map((line) => line.slice(5).trimStart()).join("\n"))
        .filter(Boolean).map((data) => JSON.parse(data))
      : [JSON.parse(raw)];
    const reply = messages.find(({ id }) => id === "access-catalog");
    assert(reply?.result?.structuredContent && !reply.result.isError, raw.slice(0, 500));
    return reply.result.structuredContent.cards || [];
  };
  const opsCatalog = JSON.stringify(await discovery(casey));
  assert.match(opsCatalog, /source:ops/);
  assert.match(opsCatalog, /tickets/);
  assert.doesNotMatch(opsCatalog, /ops_settings|internal_margin/);
  await gql(casey, "query { tickets { internal_margin } }", {}, true);
  const financeCatalog = JSON.stringify(await discovery(caseyFinance));
  assert.match(financeCatalog, /source:finance/);
  assert.match(financeCatalog, /expenses/);
  assert.doesNotMatch(financeCatalog, /source:ops|tickets|ops_settings|internal_margin|receivables/);
  await call(admin, accountMembers(initialAccount.id, recipientID), {}, 204);
  const caseyInitial = scoped(recipient, initialAccount.id);
  const fullCatalog = JSON.stringify(await discovery(caseyInitial));
  assert.match(fullCatalog, /internal_margin/);
  assert.match(fullCatalog, /ops_settings/);
  assert.equal(JSON.stringify(await discovery(casey)), opsCatalog, "Switching accounts must not change another account's catalog view.");
  assert.equal(JSON.stringify(await discovery(caseyFinance)), financeCatalog);
  assert((await mcpCatalog(caseyInitial)).some((card) => card.id === "table:ops:main.tickets"));
  const opsMCP = await mcpCatalog(casey);
  assert(opsMCP.some((card) => card.id === "table:ops:main.tickets"));
  assert.doesNotMatch(JSON.stringify(opsMCP), /ops_settings|internal_margin/);
  assert(!(await mcpCatalog(caseyFinance)).some((card) => card.id.startsWith("table:ops:")));
  const margin = { id: "column:ops:main.tickets.internal_margin", explain: true };
  assert.equal((await mcpCatalog(caseyInitial, margin)).length, 1);
  assert.deepEqual(await mcpCatalog(casey, margin), []);
  assert.deepEqual(await mcpCatalog(casey, { id: "table:ops:main.ops_settings" }), []);
  const opsRevision = (await call(casey, "console/bootstrap")).scope.access_revision;
  const financeRevision = (await call(caseyFinance, "console/bootstrap")).scope.access_revision;
  assert(opsRevision && financeRevision);
  await gql(caseyFinance, updateTicket, {}, true);
  const caseyMemberships = (await call(recipient, "accounts")).accounts;
  const financeMembership = caseyMemberships.find((account) => account.id === financeAccount.id).membership_id;
  const caseyOpsGrant = caseyMemberships.find((account) => account.id === id).membership_id;
  await call(reviewer, access, { version: assigned.version, assignments: { [financeMembership]: caseyLabel.id } }, 400, "PATCH");
  await call(reviewer, access, { version: assigned.version, team_members: [{ team_id: "billing", membership_id: financeMembership, rights: { review: true } }] }, 400, "PATCH");
  console.log("Casey used one account label to read Billing and Finance and update tickets. Other Ops writes and Billing and Finance writes were blocked.");
  const history = await call(reviewer, access + "?history=1");
  assert.equal(history.events[0].comment, "Give Casey scoped billing access and route the first review");
  assert.equal(history.events[0].user_id, expert);
  assert.equal(history.events[0].membership_id, emid);
  assert.equal(history.events[0].version, assigned.version);
  const auditDetail = await call(reviewer, access + "?history_event=" + history.events[0].id);
  await call(reviewer, `accounts/${initialAccount.id}/account-access?history_event=${history.events[0].id}`, undefined, 404);
  assert(auditDetail.changes.some((change) => change.resource === "label_assignment"));
  assert(auditDetail.changes.some((change) => change.resource === "team_member"));
  assert(auditDetail.changes.some((change) => change.resource === "membership" && change.after.user_id === recipientID));
  assert(auditDetail.changes.some((change) => change.after?.description === "Only paid invoices"));
  await call(owner, access + "?history=1", undefined, 404);
  await save(reviewer, labeled, 409);
  assert.equal((await call(owner, "agent/status")).role_class, restrictedRole);
  assert.equal((await call(scoped(owner, initialAccount.id), "agent/status")).role_class, "user");
  const paid = await gql(owner, "query { receivables { id payment_state } }");
  assert.deepEqual(paid.receivables, [{ id: 2, payment_state: "paid" }]);
  await gql(owner, "query { tickets { id } }", {}, true);
  await gql(owner, 'mutation { receivables(id:2, update:{payment_state:"open"}) {id} }', {}, true);
  assert.equal((await gql(scoped(owner, initialAccount.id), "query { tickets { id } }")).tickets.length, 2);
  const catalog = await gql(owner, "query { gj_catalog { id kind title } }");
  assert(!JSON.stringify(catalog).includes("tickets"));
  assert(!JSON.stringify(catalog).includes("ops.sqlite"));
  console.log("The billing label applied only in its account, intersected the existing row role, hid Ops and blocked writes.");

  const boot = await call(owner, "console/bootstrap");
  assert.equal(boot.team_names["team:billing"], "Billing");
  assert.equal((await call(owner, "agent/status")).model, "gpt-6-luna");
  assert.equal((await call(owner, "agent/status")).selection?.model, process.env.GJ_AGENT_SELECTION_MODEL);
  const input = { goal: "Report the sum of amount_cents for paid receivables only, in cents." };
  const drafted = await call(owner, api, { action: "draft", plan: input });
  assert.match(drafted.query, /sum_amount_cents/i);
  const plan = { ...input, name: "Paid billing", query: drafted.query, cadence: "weekly", day: "1", time: "09:00", timezone: "UTC" };
  const sample = await call(owner, api, { action: "preview", plan });
  const cents = execFileSync("sqlite3", [source, "SELECT SUM(amount_cents) FROM receivables WHERE payment_state='paid'"], { encoding: "utf8" }).trim();
  assert.equal(sample.value, cents);
  const sent = await call(owner, api, { action: "send", plan, route: "team:billing", request_id: "billing-review" });
  const initialAccess = `accounts/${initialAccount.id}/account-access`;
  const otherAccount = await call(admin, initialAccess);
  const otherReviewer = otherAccount.members.find((member) => member.user_id === expert).membership_id;
  await editAccess(admin, initialAccess, otherAccount.policy, { ...otherAccount.policy, teams: [{ id: "billing", name: "Separate billing team",
    members: { [otherReviewer]: { review: true, publish: true } } }] });
  assert.deepEqual((await readReview(scoped(reviewer, initialAccount.id), sent.id)).gj_review, [],
    "The same team ID and a reviewer grant in another account cannot expose this review.");
  assert.deepEqual((await readReview(reviewer, sent.id)).gj_review, [],
    "Team review rights cannot expose another label's review.");
  const matched = await save(admin, { ...assigned, assignments: {
    ...assigned.assignments, [emid]: paidLabel.id, [omid]: paidLabel.id,
  } }, 200, "Match the reviewer and observer to the requester's paid invoices label");
  const [incoming] = (await readReview(reviewer, sent.id)).gj_review;
  assert(incoming?.actions.includes("answer"));
  assert.equal(incoming.detail.route_label, "Billing");
  assert.deepEqual((await readReview(other, sent.id)).gj_review, [], "Team membership does not confer reviewer rights.");
  assert(!JSON.stringify(incoming.detail).includes(cents), "A review does not expose the data preview.");
  const suggested = (await mutate(reviewer, incoming, "match", { value: "The calculation looks good; go ahead with the schedule." })).gj_review;
  assert.equal(suggested.detail.choice, approve);
  assert.equal((await latest(sent.id)).status, "needs_review");
  await mutate(reviewer, incoming, "answer", { value: approve });
  const ready = await latest(sent.id);
  assert(ready.actions.includes("schedule_routine"));
  console.log("Luna calculated the expected result. The decision model suggested approval in the existing Inbox, and the designated team reviewer made the decision.");

  console.log("The access batch committed membership, label, and team changes with one attributed audit entry. An invalid batch left no changes.");
  const noReviewer = await save(admin, { ...matched, teams: [{ ...matched.teams[0], members: { [omid]: { review: true }, [emid]: {} } }] });
  assert(!(await latest(sent.id)).actions.includes("schedule_routine"), "A revoked reviewer's pending authority must not enable scheduling.");
  await mutate(owner, ready, "schedule_routine", {}, true);
  const beforeNarrowing = (await call(casey, "console/bootstrap")).scope.access_revision;
  const noBilling = await save(admin, { ...noReviewer, source_ceiling: { ops: true } });
  assert(noBilling.labels.every((label) => !Object.hasOwn(label.sources, "main")));
  await gql(owner, "query { receivables { id } }", {}, true);
  await gql(casey, "query { expenses { id } }", {}, true);
  const narrowedRevision = (await call(casey, "console/bootstrap")).scope.access_revision;
  assert.notEqual(narrowedRevision, beforeNarrowing);
  assert.equal((await call(casey, "agent/status")).role_class, operationsRole);
  assert.doesNotMatch(JSON.stringify(await discovery(casey)), /source:main|source:finance|billing_settings|expenses|receivables|internal_margin/);
  assert.equal((await call(caseyFinance, "console/bootstrap")).scope.access_revision, financeRevision);
  const allowBillingAgain = await save(admin, { ...noBilling, source_ceiling: { ops: true, main: false } });
  await gql(owner, "query { receivables { id } }", {}, true);
  const reassigned = await save(reviewer, { ...allowBillingAgain, labels: [billingLabel, paidLabel] });
  assert.deepEqual((await gql(owner, "query { receivables { id } }")).receivables, [{ id: 2 }]);
  await save(reviewer, { ...reassigned, assignments: { [emid]: "billing_reader", [omid]: "billing_reader" } });
  await gql(owner, "query { receivables { id } }", {}, true);
  assert.equal((await gql(scoped(owner, initialAccount.id), "query { receivables { count_id } }")).receivables[0].count_id, 5);
  await call(admin, accountMembers(id, expert), {}, 204, "DELETE");
  await call(reviewer, access, undefined, 404);
  await save(reviewer, reassigned, 404);
  assert.equal((await gql(scoped(reviewer, initialAccount.id), "query { receivables { count_id } }")).receivables[0].count_id, 5);
  await grant(expert, "member");
  await call(reviewer, access, undefined, 404);
  await gql(reviewer, "query { receivables { id } }", {}, true);
  const beforeWithdrawal = (await call(admin, access)).policy;
  await editAccess(admin, access, beforeWithdrawal, {
    ...beforeWithdrawal,
    labels: [...beforeWithdrawal.labels, { ...caseyLabel, sources: { ops: true } }],
    assignments: { ...beforeWithdrawal.assignments, [caseyOpsGrant]: caseyLabel.id },
  }, 200, "Restore Casey's scoped Ops access before verifying withdrawal");
  assert.equal((await gql(casey, updateTicket)).tickets.status, "triaged");
  await call(admin, accountMembers(id, recipientID), {}, 204, "DELETE");
  await call(casey, "graphql", { query: updateTicket }, 404);
  await call(casey, "graphql", { query: "query { gj_catalog { id } }" }, 404);
  await call(casey, "console/bootstrap", undefined, 404);
  await mcpCatalog(casey, {}, 404);
  assert.deepEqual((await gql(caseyFinance, "query { expenses(id:10) { id } }")).expenses, { id: 10 });
  await grant(recipientID, "member");
  assert.notEqual((await call(recipient, "accounts")).accounts.find((account) => account.id === id).membership_id, caseyOpsGrant);
  await gql(casey, updateTicket, {}, true);
  assert.doesNotMatch(JSON.stringify(await discovery(casey)), /source:ops|tickets|ops_settings/);
  assert.equal(JSON.stringify(await discovery(caseyFinance)), financeCatalog);
  assert.equal(JSON.stringify(await discovery(caseyInitial)), fullCatalog);
  console.log("Casey lost an active Ops write grant and retained Finance access. Rejoining did not revive the write grant. A removed admin kept their other membership and lost account administration.");
}

async function runAccountInviteEval() {
  const email = "casey-invite@example.test";
  const financeAdmin = newSession(), opsAdmin = newSession(), teamExpert = newSession(), casey = newSession();
  const financeAdminID = await invite(financeAdmin, "finance-admin@example.test");
  const opsAdminID = await invite(opsAdmin, "ops-admin@example.test");
  const expertID = await invite(teamExpert, "review-expert@example.test");

  async function account(name, source, manager, managerID) {
    const { id } = await call(admin, "accounts", { name }, 201);
    const access = `accounts/${id}/account-access`;
    const roster = (await call(admin, access)).policy;
    const label = { id: "report_reader", name: name + " report reader", role: "user", sources: { [source]: false } };
    const grants = await editAccess(admin, access, roster, {
      ...roster, source_ceiling: { [source]: false }, label_roles: ["user"], labels: [label],
      teams: [{ id: "reporting", name: name + " reporting", subjects: [name + " report"] }],
    }, 200, "Publish the " + name + " pilot label", [
      { user_id: managerID, role: "admin", label_id: label.id },
      { user_id: expertID, role: "member", label_id: label.id },
    ]);
    const members = (await call(admin, access)).members;
    const expert = members.find(({ user_id }) => user_id === expertID).membership_id;
    await editAccess(admin, access, grants, {
      ...grants, teams: [{ ...grants.teams[0], members: { [expert]: { review: true } } }],
    }, 200, "Give the pilot reviewer authority");
    return { id, access, name, manager: scoped(manager, id), expert: scoped(teamExpert, id), invites: `accounts/${id}/account-invites` };
  }

  const finance = await account("Finance", "finance", financeAdmin, financeAdminID);
  const ops = await account("Ops", "ops", opsAdmin, opsAdminID);
  const create = (account, values = {}, session = account.manager, status = 201) => call(session, account.invites, {
    email, role: "member", label_id: "report_reader", team_id: "reporting", comment: "Invite Casey to the " + account.name + " pilot", ...values,
  }, status);
  const tokenFor = (invitation) => {
    const link = new URL(invitation.link);
    assert.equal(link.pathname, "/invite/account");
    assert.equal(link.search, "");
    const secret = new URLSearchParams(link.hash.slice(1)).get("token");
    assert.match(secret, /^[a-zA-Z0-9_-]{43}$/);
    return secret;
  };
  const visit = (session, invitation, action, status = 200, password) =>
    call(session, "account-invite", { action, token: tokenFor(invitation), password }, status);

  // Only this fresh install's key is used to verify a fixture login without
  // involving an external identity provider in the live model evaluation.
  const fixtureKey = createHmac("sha256", process.env.DEEPORG_SECRET_KEY).update("deeporg/session/v1").digest("hex");
  const encode = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const claims = { sub: "casey-external-fixture", email, email_verified: true, exp: Math.floor(Date.now() / 1000) + 600 };
  const signed = encode({ alg: "HS256", typ: "JWT" }) + "." + encode(claims);
  const token = signed + "." + createHmac("sha256", fixtureKey).update(signed).digest("base64url");
  async function checkExternalSignIn(expected) {
    const session = newSession();
    const body = await call(session, "auth/session", { token }, expected);
    assert.equal(Boolean(session.cookie), expected === 200);
    if (expected === 200) assert.equal(body.user_id, "", "Verifying identity must not enroll it.");
    else assert.match(body.error, /ask an account admin to invite you/);
    await checkNoExternalAccess(expected === 200 ? session : { bearer: token });
    return session;
  }
  async function checkNoExternalAccess(session) {
    await call(session, "accounts", undefined, 401);
    for (const account of [finance, ops]) {
      await call(scoped(session, account.id), "graphql", { query: "{ gj_catalog { id } }" }, 404);
    }
  }

  await call(casey, "auth/session", { method: "password", email, password }, 401);
  await checkExternalSignIn(403);
  await create(finance, {}, ops.manager, 404);
  await create(finance, { role: "installation_admin" }, finance.manager, 400);
  const revoked = await create(finance);
  const pending = await call(finance.manager, finance.invites);
  assert.equal(pending.invites[0].email, email);
  assert(!JSON.stringify(pending).includes(tokenFor(revoked)));
  assert.equal((await visit(casey, revoked, "preview")).account_name, "Finance");
  const pendingSession = await checkExternalSignIn(200);
  await call(ops.manager, ops.invites + "?id=" + revoked.id, {}, 404, "DELETE");
  await call(finance.manager, finance.invites + "?id=" + revoked.id,
    { comment: "Withdraw the first Finance link" }, 204, "DELETE");
  const revokeAudit = (await call(finance.manager, finance.access + "?history=1")).events[0];
  assert.equal(revokeAudit.action, "account_invite_revoked");
  assert.equal(revokeAudit.user_id, financeAdminID);
  assert.equal(revokeAudit.comment, "Withdraw the first Finance link");
  await visit(casey, revoked, "preview", 404);
  await checkExternalSignIn(403);
  await call(admin, accountMembers(finance.id, financeAdminID) + "&role=member", {}, 204);
  await create(finance, {}, finance.manager, 404);
  await call(admin, accountMembers(finance.id, financeAdminID) + "&role=admin", {}, 204);
  await visit(casey, revoked, "accept", 404, password);
  await checkExternalSignIn(403);
  await checkNoExternalAccess(pendingSession);
  await call(casey, "auth/session", { method: "password", email, password }, 401);

  const first = await create(finance);
  assert.equal((await visit(casey, first, "preview")).can_create_login, true);
  const accepted = await visit(casey, first, "accept", 200, password);
  assert.equal(accepted.account_id, finance.id);
  const one = await call(casey, "accounts");
  assert.equal(one.user_id, accepted.user_id);
  assert.deepEqual(one.accounts.map(({ id }) => id), [finance.id]);
  const firstAccess = await call(finance.manager, finance.access);
  const financeMember = firstAccess.members.find(({ user_id }) => user_id === accepted.user_id).membership_id;
  assert.equal(firstAccess.policy.assignments[financeMember], "report_reader");
  assert.deepEqual(firstAccess.policy.teams[0].members[financeMember], {});

  const second = await create(ops);
  const anonymous = newSession();
  assert.equal((await visit(anonymous, second, "preview")).can_create_login, false);
  await visit(anonymous, second, "accept", 403, password);
  await visit(finance.manager, second, "accept", 403);
  assert.equal((await visit(casey, second, "accept")).user_id, accepted.user_id);
  const cases = (await call(casey, "accounts")).accounts;
  assert.deepEqual(cases.map(({ id }) => id).sort(), [finance.id, ops.id].sort());
  const opsAccess = await call(ops.manager, ops.access);
  const opsMember = opsAccess.members.find(({ user_id }) => user_id === accepted.user_id).membership_id;
  assert.notEqual(opsMember, financeMember);
  assert.deepEqual(opsAccess.policy.teams[0].members[opsMember], {});
  const acceptedAudit = (await call(ops.manager, ops.access + "?history=1")).events[0];
  assert.equal(acceptedAudit.action, "account_invite_accepted");
  assert.equal(acceptedAudit.user_id, accepted.user_id);
  await call(casey, ops.invites, undefined, 404);
  await create(ops, {}, scoped(casey, ops.id), 404);
  for (const [account, hidden] of [[finance, /tickets|source:ops/], [ops, /expenses|source:finance/]]) {
    const context = scoped(casey, account.id);
    const catalog = await gql(context, "{ gj_catalog { id } }");
    assert.doesNotMatch(JSON.stringify(catalog), hidden);
  }
  console.log("Uninvited password and verified token logins were refused. Finance and Ops granted separate memberships, labels and team access. Restoring the Finance admin did not revive their revoked link.");

  async function approveRoutine(account, instruction, field, oracle) {
    const requester = account.manager;
    assert.equal((await call(requester, "agent/status")).model, "gpt-6-luna");
    assert.equal((await call(requester, "agent/status")).selection?.model, process.env.GJ_AGENT_SELECTION_MODEL);
    const { query } = await call(requester, api, { action: "draft", plan: { goal: instruction } });
    assert.match(query, field);
    const plan = { name: account.name + " weekly report", goal: instruction, query, cadence: "weekly", day: "1", time: "09:00", timezone: "UTC" };
    assert.equal((await call(requester, api, { action: "preview", plan })).value, oracle);
    const sent = await call(requester, api, { action: "send", plan, route: "team:reporting", request_id: account.name + "-pilot-report" });
    const [incoming] = (await readReview(account.expert, sent.id)).gj_review;
    assert(incoming?.actions.includes("answer"));
    assert.deepEqual((await readReview(scoped(casey, account.id), sent.id)).gj_review, []);
    const match = (await mutate(account.expert, incoming, "match", { value: "This matches our definition. Please put it on the schedule." })).gj_review;
    assert.equal(match.detail.choice, approve);
    assert.equal((await call(requester, api + "?review=" + sent.id)).status, "needs_review");
    await mutate(account.expert, incoming, "answer", { value: approve });
    const ready = await call(requester, api + "?review=" + sent.id);
    const scheduled = (await mutate(requester, ready, "schedule_routine")).gj_review;
    const watchID = scheduled.detail.watch_id;
    const delivery = "routines/delivery?watch=" + encodeURIComponent(watchID);
    const audience = await call(requester, delivery);
    await call(requester, delivery, { version: audience.version, recipients: [email] }, 200, "PUT");
    await forceRoutineDue(requester, watchID, 1000);
    const recipient = scoped(casey, account.id);
    const notice = await waitFor(async () => (await call(recipient, "notifications")).notifications
      .find((notice) => notice.kind === "team_routine_report"), Boolean, account.name + " Inbox report", 150);
    const path = "notifications/" + encodeURIComponent(notice.id) + "/routine-report";
    assert.equal((await call(recipient, path)).value, oracle);
    console.log(account.name + " used Luna to draft the verified calculation, the decision model to suggest approval, and the existing Inbox to deliver its approved report.");
    return path;
  }

  const sqlValue = (db, query) => execFileSync("sqlite3", [join(scratch, db), query], { encoding: "utf8" }).trim();
  const [financeReport, opsReport] = await Promise.all([
    approveRoutine(finance, "Report the total amount_cents across all expenses, in cents.", /sum_amount_cents/i,
      sqlValue("finance.sqlite", "SELECT SUM(amount_cents) FROM expenses")),
    approveRoutine(ops, "Report the number of closed tickets. Count only tickets with status closed.", /count_id/i,
      sqlValue("ops.sqlite", "SELECT COUNT(*) FROM tickets WHERE status='closed'")),
  ]);
  const staleIssuer = await create(ops, { email: "lapsed-ops@example.test" });
  await call(admin, accountMembers(ops.id, opsAdminID) + "&role=member", {}, 204);
  await visit(newSession(), staleIssuer, "preview", 404);
  await call(admin, accountMembers(ops.id, opsAdminID) + "&role=admin", {}, 204);
  await visit(newSession(), staleIssuer, "accept", 404, password);
  const renewed = await create(ops, { email: "lapsed-ops@example.test" });
  const renewedPreview = await visit(newSession(), renewed, "preview");
  assert.equal(renewedPreview.account_name, "Ops");
  assert.equal(renewedPreview.can_create_login, true);
  await call(admin, accountMembers(ops.id, accepted.user_id), {}, 204, "DELETE");
  await call(scoped(casey, ops.id), opsReport, undefined, 404);
  await call(scoped(casey, finance.id), financeReport);
  assert.deepEqual((await call(casey, "accounts")).accounts.map(({ id }) => id), [finance.id]);
  console.log("Demoting the Ops admin permanently invalidated their outstanding invitation. Removing Casey from Ops blocked its report and preserved their Finance login and report.");
}
