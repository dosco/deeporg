import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { setTimeout as pause } from "node:timers/promises";

const [base, scratch] = process.argv.slice(2);
assert(base && scratch, "Run the shell entry point against an isolated install.");
const source = join(scratch, "customer.sqlite");
const store = join(scratch, "store.db");
const password = "isolated-eval-password-only";
const newSession = () => ({ cookie: "" });
const admin = newSession(), owner = newSession(), reviewer = newSession(), other = newSession();
const recipient = newSession();
const recipientEmail = "reports@example.test";
const restrictedRole = "limited_receivables";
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

async function waitFor(read, acceptable, label) {
  for (let attempt = 0; attempt < 70; attempt++) {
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
  if (shouldFail) assert(result.errors?.length, JSON.stringify(result));
  else assert(!result.errors?.length, JSON.stringify(result.errors));
  return result.data;
}

const mutate = (session, review, action, extra = {}, shouldFail = false) => gql(session,
  `mutation ($id: String!, $input: json!) {
    gj_review(where: { id: { eq: $id } }, update: $input) { ${fields} }
  }`, { id: review.id, input: { action, expected_version: review.version, ...extra } }, shouldFail);

const boot = await waitFor(() => readFile(join(scratch, "server.log"), "utf8"),
  (log) => /\/setup\?token=[A-Za-z0-9_-]+/.test(log || ""), "setup link");
const token = boot.match(/\/setup\?token=([A-Za-z0-9_-]+)/)[1];
await call(admin, "setup/admin", { token, email: "admin@example.test", password });
const dbSetup = await call(admin, "setup/database", { type: "sqlite", path: source });
await waitFor(() => call(admin, "setup"), (state) => state && state.boot !== dbSetup.boot && !state.needs_database, "database setup");
console.log("Connected the separately seeded SQLite database through Setup.");
const modelSetup = await call(admin, "setup/model", { provider: "openai", model: "gpt-6-luna", api_key: process.env.OPENAI_API_KEY });
await waitFor(() => call(admin, "setup"), (state) => state && state.boot !== modelSetup.boot && !state.needs_model, "model setup");

const roleSetup = await call(admin, "setup/roles", { name: restrictedRole, rules: [
  { database: "main", table: "receivables", access: "matching", column: "payment_state", equals: "value", value: "paid" },
] });
if (roleSetup.restarting) await waitFor(() => call(admin, "setup"),
  (state) => state && state.boot !== roleSetup.boot, "restricted role setup");

async function invite(session, email, role = "user") {
  const result = await call(admin, "setup/invites", { email, role });
  const token = new URL(result.link).searchParams.get("token");
  assert(token);
  await call(session, "setup/invite", { token, password });
}
await invite(owner, "requester@example.test");
await invite(reviewer, "finance@example.test");
await invite(other, "unrelated@example.test", restrictedRole);
await invite(recipient, recipientEmail);

const seededThread = (await gql(owner, 'mutation { gj_thread(insert: {title: "Existing conversation"}) { id } }')).gj_thread.id;
const unresolvedPreview = await call(admin, "setup/identity-migration");
assert(unresolvedPreview.totals.unresolved > 0, JSON.stringify(unresolvedPreview.totals));
const adminDirectory = await call(admin, "accounts");
const ownerDirectories = await Promise.all([call(owner, "accounts"), call(owner, "accounts")]);
const directory = ownerDirectories[0];
assert.deepEqual(ownerDirectories[0], ownerDirectories[1], "Concurrent requests must resolve the same numeric user.");
const [home] = directory.accounts;
assert.match(directory.user_id, /^[1-9][0-9]*$/);
assert.match(home.id, /^[1-9][0-9]*$/);
assert.notEqual(directory.user_id, adminDirectory.user_id);
assert.equal(home.id, adminDirectory.accounts[0].id);
assert(home.legacy);
const previewIdentity = await call(admin, "setup/identity-migration");
assert(previewIdentity.groups.some((row) => row.resource === "threads" && row.status === "mapped" && row.user_id === directory.user_id && row.account_id === home.id));
await call(owner, "setup/identity-migration", undefined, 403);
await call(owner, "accounts", { name: "Unauthorized" }, 403);

const { id: secondary } = await call(admin, "accounts", { name: "Finance sandbox" }, 201);
const { id: operations } = await call(admin, "accounts", { name: "Operations sandbox" }, 201);
const accountMembers = (id, user) => `accounts/${id}/account-members?user_id=${user}`;
const scoped = (session, account) => ({ ...session, account });
const ownerFinance = scoped(owner, secondary);
const ownerOps = scoped(owner, operations);
await call(ownerFinance, "console/bootstrap", undefined, 404);
await call(admin, accountMembers(secondary, directory.user_id), {}, 204);
await call(admin, accountMembers(operations, directory.user_id), {}, 204);
await call(admin, accountMembers(secondary, directory.user_id), {}, 204);
assert.deepEqual((await call(owner, "accounts")).accounts.map((item) => item.id), [home.id, secondary, operations]);
await call(owner, `accounts/${secondary}/account-members`, undefined, 404);
await call(owner, `accounts/${secondary}/setup/people`, undefined, 404);

const homeOwner = scoped(owner, home.id);
assert((await gql(homeOwner, "query { gj_thread { id } }")).gj_thread.some((row) => row.id === seededThread));
assert.deepEqual((await gql(ownerFinance, "query { gj_thread { id } }")).gj_thread, []);
const privateThread = (await gql(ownerFinance, 'mutation { gj_thread(insert: {title: "Finance-only conversation"}) { id } }')).gj_thread.id;
for (const session of [ownerOps, homeOwner, admin, scoped(admin, home.id), scoped(admin, secondary)]) {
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
const inboxBefore = await readInbox();
assert.deepEqual(checkNotices(inboxBefore).map((item) => [item.id, item.workspace_id]), [
  ["workspace-check-finance", secondary], ["workspace-check-original", home.id],
]);
assert.equal(inboxBefore.unseen_count, 2);
await call(homeOwner, "notifications/workspace-check-finance/seen", {}, 404);
await call(ownerFinance, "notifications/workspace-check-finance/seen", {});
assert.equal((await readInbox()).unseen_count, 1);

const stream = await fetch(base + `/api/v1/accounts/${secondary}/notifications/stream`, {
  headers: { Cookie: owner.cookie, Accept: "text/event-stream" }, signal: AbortSignal.timeout(15000),
});
assert.equal(stream.status, 200);
assert.match(stream.headers.get("cache-control") || "", /private, no-store/);
const streamReader = stream.body.getReader();
assert(!((await streamReader.read()).done), "Expected the stream to start before revocation.");
await call(admin, accountMembers(secondary, directory.user_id), {}, 204, "DELETE");
await call(ownerFinance, "console/bootstrap", undefined, 404);
while (!(await streamReader.read()).done) { /* Drain data already sent before revocation. */ }
assert.deepEqual(checkNotices(await readInbox()).map((item) => item.id), ["workspace-check-original"]);
await call(admin, accountMembers(secondary, directory.user_id), {}, 204);
assert.deepEqual((await gql(ownerFinance, "query { gj_thread { id } }")).gj_thread, []);
assert.deepEqual(checkNotices(await readInbox()).map((item) => item.id), ["workspace-check-original"]);

const restricted = await call(other, "accounts");
await call(admin, accountMembers(secondary, restricted.user_id), {}, 204);
const readReceivables = (session) => gql(session, "query { receivables(order_by: {id: asc}) { id payment_state } }");
const paid = { receivables: [{ id: 2, payment_state: "paid" }] };
for (const session of [other, scoped(other, home.id), scoped(other, secondary)]) {
  assert.deepEqual(await readReceivables(session), paid, "Selecting an account must preserve the row restriction.");
}
const directoryBeforePreview = sqlite("SELECT count(*) FROM _graphjin_workspace_users; SELECT count(*) FROM _graphjin_workspace_members;");
const fullPreview = await call(admin, "setup/identity-migration");
assert(!fullPreview.groups.some((row) => row.account_id === secondary), "Preview should inventory legacy work.");
assert.equal(sqlite("SELECT count(*) FROM _graphjin_workspace_users; SELECT count(*) FROM _graphjin_workspace_members;"), directoryBeforePreview);
assert((await gql(homeOwner, "query { gj_thread { id } }")).gj_thread.some((row) => row.id === seededThread));
console.log("Inbox merged both accounts, routed updates to the right account and dropped a revoked stream. The preview left records and row permissions intact.");
const financeThread = (await gql(ownerFinance, 'mutation { gj_thread(insert: {title: "Scoped calculation"}) { id } }')).gj_thread.id;
const financeAnswer = await call(ownerFinance, "agent", {
  thread_id: financeThread, instruction: "What is the sum of amount_cents for overdue receivables? Give the number in cents.",
});
const financeOracle = execFileSync("sqlite3", [source, "SELECT SUM(amount_cents) FROM receivables WHERE payment_state = 'overdue';"], { encoding: "utf8" }).trim();
assert.equal(financeAnswer.status, "answered", JSON.stringify(financeAnswer.errors || financeAnswer.answer));
assert(financeAnswer.answer.replaceAll(",", "").includes(financeOracle), financeAnswer.answer);
assert.equal((await call(owner, "accounts")).user_id, directory.user_id);
assert.equal((await call(owner, "accounts")).accounts.find((item) => item.id === secondary)?.id, secondary);
for (const session of [owner, reviewer, other, recipient]) session.account = home.id;
console.log("One sign-in resolved to three accounts. Scoped requests preserved legacy work and isolated private threads after revocation and rejoining.");


const bootstrap = await call(owner, "console/bootstrap");
assert.equal(bootstrap.mrr_guide, undefined, "This must be a normal configured server.");
assert.equal(bootstrap.first_routine, true);
assert.equal(bootstrap.routine_team_delivery, true);
assert.equal(bootstrap.identity.role, "user");
const status = await call(owner, "agent/status");
assert.equal(status.model, "gpt-6-luna");
assert.equal(status.selection?.reviews, true);
assert.equal(status.selection?.model, "jev-latest");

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
assert.equal((await latest(request.id)).status, "needs_review", "Jev cannot approve or schedule.");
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
console.log("Jev suggested approval. Only the named reviewer could decide, and only the requester could schedule.");

const delivery = "routines/delivery?watch=" + encodeURIComponent(watch.id);
const audience = await call(owner, delivery);
const putAudience = (session, version, recipients, status = 200) => call(session, delivery, { version, recipients }, status, "PUT");
await call(reviewer, delivery, undefined, 404);
await putAudience(reviewer, audience.version, [recipientEmail], 404);
await putAudience(owner, audience.version, ["unrelated@example.test"], 422);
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
const tick = async (offset) => {
  assert.match(watch.id, /^watch:[a-f0-9]+$/);
  const value = expected();
  const due = new Date(Date.now() - offset).toISOString();
  const table = execFileSync("sqlite3", [store, "SELECT name FROM sqlite_master WHERE type='table' AND name LIKE '%_watches';"], { encoding: "utf8" }).trim();
  assert.match(table, /^[a-zA-Z_]+$/);
  const changed = execFileSync("sqlite3", [store, "-cmd", ".timeout 5000", `UPDATE "${table}" SET next_fire_at = '${due}' WHERE id = '${watch.id}'; SELECT changes();`], { encoding: "utf8" }).trim();
  assert.equal(changed, "1");
  // An unchanged active watch preserves its clock and wakes the normal scheduler.
  await gql(owner, `mutation ($id: String!) {
    gj_watch(where: { id: { eq: $id } }, update: { enabled: true }) { id }
  }`, { id: watch.id });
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
assert(unified.notifications.some((item) => item.id === secondNotice.id && item.workspace_id === home.id));
assert.deepEqual((await call(scoped(recipient, operations), "notifications")).notifications, []);
await call(scoped(recipient, operations), threadEndpoint, {}, 404);
const opened = await Promise.all([call(recipient, threadEndpoint, {}), call(recipient, threadEndpoint, {})]);
const [{ data: conversation }, { data: reopened }] = opened;
assert.equal(conversation.id, reopened.id, "Opening the same Inbox item must reuse the thread.");
assert.equal(conversation.channel, "notification");
await gql(recipient, `mutation { gj_thread(insert: {title: "Forged source", channel: "notification"}) { id } }`, {}, true);
await call(owner, threadEndpoint, {}, 404);
await call(other, threadEndpoint, {}, 404);
await call(admin, threadEndpoint, {}, 404);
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
for (const session of [owner, reviewer, other, admin]) {
  assert.deepEqual(await getConversation(session), { gj_thread: [], gj_thread_message: [], gj_thread_run: [] });
  await ask(session, "What was the latest reading?", 404);
}
const replay = "agent/runs/" + encodeURIComponent(currentAnswer.run_id) + "/events";
assert.match(await call(recipient, replay), /event: result/);
await call(admin, replay, undefined, 404);
const transcriptURL = new URL(base + "/api/v1/accounts/" + home.id + "/graphql");
transcriptURL.searchParams.set("query", `query { gj_thread_message(where: {thread_id: {eq: "${conversation.id}"}}) { content } }`);
const transcriptGET = await fetch(transcriptURL, { headers: { Cookie: recipient.cookie } });
assert.equal(transcriptGET.status, 200);
assert.match(transcriptGET.headers.get("cache-control"), /private, no-store/);
assert.equal(transcriptGET.headers.get("etag"), null);
assert.equal((await transcriptGET.json()).data.gj_thread_message.length, 4);
console.log("Luna distinguished the recorded reading from a fresh database aggregate in the recipient’s private thread.");

const inFlight = await fetch(base + "/api/v1/accounts/" + home.id + "/agent", {
  method: "POST",
  headers: { Cookie: recipient.cookie, Origin: base, "Content-Type": "application/json", Accept: "text/event-stream" },
  body: JSON.stringify({ thread_id: conversation.id, instruction: "Which invoices make up the current overdue total? Show their invoice IDs and amounts in cents." }),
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
await call(admin, "setup/people", { email: recipientEmail, role: restrictedRole });
for (;;) {
  const { done, value } = await reader.read();
  if (done) break;
  events += decoder.decode(value, { stream: true });
}
const outcomeFrame = events.split("\n\n").find((frame) => frame.split("\n").includes("event: result"));
assert(outcomeFrame, "Expected a terminal response after revoking access.");
const outcome = JSON.parse(outcomeFrame.split("\n").find((line) => line.startsWith("data: ")).slice(6));
assert.equal(outcome.status, "error");
assert.match(outcome.errors[0].message, /source for this conversation is no longer available/);
assert.equal(outcome.answer, undefined);
assert.doesNotMatch(events, /event: (delta|action)/, "An in-flight revocation must not release partial results.");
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
