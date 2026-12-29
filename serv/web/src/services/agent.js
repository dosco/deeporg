import { fetchJSON, graphqlRequest, RequestError } from "./graphql";
import { accountURL } from "./accounts";
import { readEvents } from "./sse";

export function agentStatus() {
  return fetchJSON("/api/v1/agent/status");
}

// askAgentStream posts an agent request with `Accept: text/event-stream` and
// parses the SSE frames the agent endpoint emits: one `action` event per
// executed tool call, then a final `result` event with the agent response.
// Falls back to the blocking JSON contract when the server answers with JSON.
export async function askAgentStream({ instruction, history, task_id, thread_id, bot_id, metric_choice_revision, document_selection }, { onAction, onRun, onDelta } = {}) {
  let response;
  try {
    response = await fetch(accountURL("/api/v1/agent"), {
      method: "POST",
      credentials: "same-origin",
      headers: {
        "Content-Type": "application/json",
        Accept: "text/event-stream",
      },
      body: JSON.stringify({ instruction, history, task_id, thread_id, bot_id, metric_choice_revision, document_selection }),
    });
  } catch (error) {
    throw new RequestError(`Service unavailable: ${error.message}`, { kind: "unavailable" });
  }

  const contentType = response.headers.get("Content-Type") || "";
  if (!response.ok || !response.body || !contentType.includes("text/event-stream")) {
    const text = await response.text();
    let payload = {};
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        throw new RequestError("DeepORG returned a non-JSON response.", {
          status: response.status,
          kind: "invalid",
          responseText: text.slice(0, 240),
        });
      }
    }
    if (!response.ok) {
      throw new RequestError(payload?.errors?.[0]?.message || payload?.message || payload?.error || `Request failed (${response.status})`, {
        status: response.status,
        errors: payload?.errors || [],
      });
    }
    return payload;
  }
  return readAgentEvents(response, { onAction, onRun, onDelta });
}

// readAgentEvents consumes an agent SSE stream: `run` names a threaded run,
// `action` reports each tool call, `delta` streams the reply text as it is
// written (provisional; `reset` drops what came before), and `result` carries
// the final response.
// Action payloads pass through whole: a lead run's actions carry `delegate`
// (the 1-based delegated question) and `question`, which the trail groups on.
async function readAgentEvents(response, { onAction, onRun, onDelta } = {}) {
  let result = null;
  for await (const frame of readEvents(response)) {
    if (frame.event === "run" && typeof onRun === "function") {
      onRun(frame.data);
    } else if (frame.event === "action" && typeof onAction === "function") {
      onAction(frame.data);
    } else if (frame.event === "delta" && typeof onDelta === "function") {
      onDelta(frame.data);
    } else if (frame.event === "result") {
      result = frame.data;
    }
  }
  if (!result) {
    throw new RequestError("The agent stream ended without a result.", { kind: "invalid" });
  }
  return result;
}

// Threads, memories, skills and agent profiles are GraphQL resources.
// Personal metrics use a separate owner-only REST endpoint.

async function gql(query, variables = {}, account) {
  const payload = await graphqlRequest(query, variables, account);
  if (payload.errors?.length) {
    throw new RequestError(payload.errors.map((error) => error.message).join("; "), { errors: payload.errors });
  }
  return payload.data || {};
}

// The public artifact projection exposes the hashed author_ref.
let userRefPromise;
function userRef() {
  userRefPromise ||= fetchJSON("/api/v1/console/bootstrap")
    .then((bootstrap) => bootstrap?.identity?.user_ref || "")
    .catch(() => "");
  return userRefPromise;
}

function scoped(row, ref) {
  return { ...row, scope: row.tier === "approved" ? "team" : "personal", mine: Boolean(ref) && (row.author_ref || row.owner_ref) === ref };
}

const threadFields = "id title profile status channel owner_ref active_run_id unread last_message_at last_seen_at created_at updated_at";

// Persistent threads (threads.enabled). A thread's stored messages are the
// conversation history, so threaded requests send thread_id instead of
// history, and a run can be resumed or cancelled after a reload.
export async function listThreads() {
  const data = await gql(`query { gj_thread(where: { status: { eq: "open" } }, order_by: { last_message_at: desc }) { ${threadFields} } }`);
  return data.gj_thread || [];
}

export async function createThread({ title = "", profile } = {}) {
  const input = profile === undefined ? { title } : { title, profile };
  const data = await gql(`mutation ($input: json!) { gj_thread(insert: $input) { ${threadFields} } }`, { input });
  return data.gj_thread;
}

// The default query limit can hide the latest answer. Read backwards from
// the latest reply, then present each page in conversation order.
export async function fetchThread(threadID, before) {
  const data = await gql(
    `query ($id: String!${before ? ", $before: Int!" : ""}) {
      gj_thread(where: { id: { eq: $id } }) { ${threadFields} source_available }
      gj_thread_message(where: { thread_id: { eq: $id } ${before ? "seq: { lt: $before }" : ""} }, order_by: { seq: desc }, limit: 50) { id thread_id seq role content status run_id response created_at }
    }`,
    { id: threadID, before },
  );
  const thread = (data.gj_thread || [])[0];
  const messages = (data.gj_thread_message || []).slice().sort((a, b) => a.seq - b.seq);
  return thread ? { ...thread, messages } : undefined;
}

export async function updateThread(threadID, patch) {
  const input = { ...patch };
  if (input.seen) {
    input.last_seen_at = "now";
  }
  delete input.seen;
  const data = await gql(`mutation ($id: String!, $input: json!) { gj_thread(where: { id: { eq: $id } }, update: $input) { ${threadFields} } }`, { id: threadID, input });
  return data.gj_thread;
}

// markThreadSeen clears a thread's unread state (threads report unread when an
// assistant message landed after the owner last looked).
export function markThreadSeen(threadID) {
  return updateThread(threadID, { seen: true });
}

export function threadShares(thread, change, signal) {
  const url = "/api/v1/agent/shares?" + new URLSearchParams({ thread });
  return fetchJSON(url, change ? {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(change),
  } : { signal });
}

export function openSharedThread(thread, grant, page, signal) {
  const params = new URLSearchParams({ thread, grant });
  if (page) {
    params.set("after", String(page.after));
    params.set("version", page.version);
  }
  return fetchJSON("/api/v1/agent/shares?" + params, { signal });
}

// Fetch private source metadata only when a reply's inspector is open.
export async function fetchRunAudit(threadID, runID) {
  const data = await gql(
    `query RunSources($thread: String!, $run: String!) {
      gj_thread_run(where: { thread_id: { eq: $thread }, id: { eq: $run } }) { id status execution_audit }
    }`,
    { thread: threadID, run: runID },
  );
  return data.gj_thread_run?.[0] ?? null;
}

// runsForThread lists a thread's runs with their cost and the skills and
// memories that shaped each answer.
export async function runsForThread(threadID) {
  const data = await gql(
    `query ($id: String!) { gj_thread_run(where: { thread_id: { eq: $id } }) { id status tokens_in tokens_out llm_calls used_skills used_memories unverified_figures created_at finished_at } }`,
    { id: threadID },
  );
  return data.gj_thread_run || [];
}

// listFeedback reads the caller's answer ratings, newest first.
export async function listFeedback() {
  const payload = await fetchJSON("/api/v1/agent/feedback");
  return payload?.feedback || [];
}

export function listPersonalMetrics() {
  return fetchJSON("/api/v1/agent/metrics");
}

export function changePersonalMetric(command) {
  return fetchJSON("/api/v1/agent/metrics", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(command),
  });
}

// sendFeedback rates an agent answer. The server records the question, the
// answer and the turns before it from the thread itself.
export async function sendFeedback(messageID, rating, correction = "") {
  const data = await gql(
    `mutation ($m: String!, $c: String, $j: JSON) { gj_artifacts(insert: { kind: "feedback", target_ref: $m, content: $c, content_json: $j }) { id } }`,
    { m: messageID, c: correction, j: { rating } },
  );
  return data?.gj_artifacts;
}

// fetchApproval reads one held write, so a reloaded thread shows whether it
// was already decided.
export function fetchApproval(id, account) {
  return fetchJSON(`/api/v1/agent/approvals/${encodeURIComponent(id)}`, { account });
}

// decideApproval approves or rejects a held write. The hash pins the exact
// query the user saw; a stale or wrong hash is refused.
export function decideApproval(id, decision, hash, account) {
  return fetchJSON(`/api/v1/agent/approvals/${encodeURIComponent(id)}`, {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ decision, hash }),
  });
}

export function cancelRun(runID) {
  return fetchJSON(`/api/v1/agent/runs/${encodeURIComponent(runID)}/cancel`, { method: "POST" }).then((payload) => payload?.data);
}

// followRun replays a run's stored events and follows it until it completes;
// any GraphJin replica can serve it.
export async function followRun(runID, { onAction, after = 0 } = {}) {
  let response;
  try {
    response = await fetch(accountURL(`/api/v1/agent/runs/${encodeURIComponent(runID)}/events?after=${after}`), {
      credentials: "same-origin",
      headers: { Accept: "text/event-stream" },
    });
  } catch (error) {
    throw new RequestError(`Service unavailable: ${error.message}`, { kind: "unavailable" });
  }
  if (!response.ok || !response.body) {
    throw new RequestError(`Run stream failed (${response.status})`, { status: response.status });
  }
  return readAgentEvents(response, { onAction });
}

const artifactFields = "id name kind content description icon tier author_ref created_at updated_at";

async function listArtifacts(kind) {
  const [data, ref] = await Promise.all([
    gql(`query ($kind: String!) { gj_artifacts(where: { kind: { eq: $kind } }, order_by: { name: asc }) { ${artifactFields} } }`, { kind }),
    userRef(),
  ]);
  return (data.gj_artifacts || []).map((row) => scoped(row, ref));
}

async function insertArtifact(input) {
  const [data, ref] = await Promise.all([
    gql(`mutation ($input: json!) { gj_artifacts(insert: $input) { ${artifactFields} } }`, { input }),
    userRef(),
  ]);
  return scoped(data.gj_artifacts, ref);
}

async function updateArtifact(id, input) {
  const [data, ref] = await Promise.all([
    gql(`mutation ($id: String!, $input: json!) { gj_artifacts(where: { id: { eq: $id } }, update: $input) { ${artifactFields} } }`, { id, input }),
    userRef(),
  ]);
  return scoped(data.gj_artifacts, ref);
}

function deleteArtifact(id) {
  return gql(`mutation ($id: String!) { gj_artifacts(where: { id: { eq: $id } }, delete: true) { id } }`, { id });
}

// Memory (memory.enabled): personal facts the agent recalls in every run;
// publishing one shares it with the caller's account as team memory.
export function listMemories() {
  return listArtifacts("memory");
}

export function addMemory(content) {
  return insertArtifact({ kind: "memory", content });
}

export function updateMemory(id, patch) {
  return updateArtifact(id, patch);
}

export function deleteMemory(id) {
  return deleteArtifact(id);
}

// Skills are named instructions the lead loads when a request matches.
export function listSkills(operatorRef) {
  return listInstructionArtifacts("skill", operatorRef);
}

async function listInstructionArtifacts(kind, operatorRef, fields = "") {
  const rows = [];
  const ref = operatorRef ?? await userRef();
  let after = "";
  for (;;) {
    const data = await gql(`query ($kind: String!, $after: String!) {
      gj_artifacts(where: { kind: { eq: $kind }, id: { gt: $after } }, order_by: { id: asc }, limit: 100) {
        ${artifactFields} status revision ${fields}
      }
    }`, { kind, after });
    const page = data.gj_artifacts || [];
    rows.push(...page);
    if (page.length < 100) break;
    after = page.at(-1).id;
  }
  return rows.map((row) => scoped(row, ref)).sort((a, b) => a.name.localeCompare(b.name));
}

export function addSkill({ name, description, content }) {
  return insertArtifact({ kind: "skill", name, description, content });
}

export function updateSkill(id, patch) {
  return updateArtifact(id, patch);
}

export function deleteSkill(id) {
  return deleteArtifact(id);
}

export function skillManagement(account) {
  return fetchJSON("/api/v1/agent/skills", { account });
}

export function changeSkillPublication(account, change) {
  return fetchJSON("/api/v1/agent/skills", {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(change),
  });
}

// The stored kind and profile IDs are shared with older clients.
export async function listBots(operatorRef) {
  const rows = await listInstructionArtifacts("agent_profile", operatorRef,
    "goals skill_ids extension_ids knowledge starters checks target_ref catalog_revision bot_scope visibility");
  return rows.map((row) => ({
    ...row, instructions: row.content || "", goals: row.goals || "", skill_ids: row.skill_ids || [],
    starters: row.starters || [], checks: row.checks || [], knowledge: row.knowledge || "",
  }));
}

export async function listProfiles(operatorRef) {
  const rows = await listBots(typeof operatorRef === "string" ? operatorRef : undefined);
  return rows.filter((row) => !row.target_ref);
}

export function botAction(account, id, action, input) {
  const url = "/api/v1/agent/profiles/" + encodeURIComponent(id) + "/" + action;
  return fetchJSON(url, input === undefined ? { account } : {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });
}

export function createProfile({ instructions = "", ...profile }) {
  return insertArtifact({ ...profile, kind: "agent_profile", content: instructions });
}

export function updateProfile(id, { instructions, ...profile }) {
  return updateArtifact(id, { ...profile, kind: "agent_profile", content: instructions });
}

export function deleteProfile(id) {
  return deleteArtifact(id);
}

export function profilePublication(account, command) {
  return fetchJSON("/api/v1/agent/profiles/publication", command ? {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(command),
  } : { account });
}

export function profileDefault(account, profile) {
  return fetchJSON("/api/v1/agent/profiles/default", profile === undefined ? { account } : {
    account,
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ profile }),
  });
}

export function profileHomeThread(id) {
  return fetchJSON(`/api/v1/agent/profiles/${encodeURIComponent(id)}/thread`).then((payload) => payload?.data);
}

const reviewFields = "id kind title version direction status thread_id created_at expires_at actions detail";

export async function listReviews(thread = "", account) {
  const data = thread
    ? await gql(`query ($thread: String!) { gj_review(where: { kind: { eq: "question" }, thread_id: { eq: $thread } }) { ${reviewFields} } }`, { thread }, account)
    : await gql(`query { gj_review { ${reviewFields} } }`, {}, account);
  return data.gj_review || [];
}

export async function changeReview({ id, ...input }, account) {
  const data = await gql(`mutation ($id: String!, $input: json!) {
    gj_review(where: { id: { eq: $id } }, update: $input) { id status version detail }
  }`, { id, input }, account);
  return data.gj_review;
}

export async function getWorkMetric(id) {
  const data = await gql(`query ($id: String!) { gj_review(where: { id: { eq: $id } }) { ${reviewFields} } }`, { id });
  return data.gj_review?.find((row) => row.id === id && row.kind === "work_metric") || null;
}

export async function listDecisionMemory(kind, account) {
  const data = await gql(`query ($kind: String!) { gj_review(where: { kind: { eq: $kind } }) { ${reviewFields} } }`, { kind }, account);
  return (data.gj_review || []).filter((row) => row.kind === kind);
}

export function requestDocument(command, signal, account) {
  return fetchJSON("/api/v1/agent/documents", command ? {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(command),
    signal,
  } : { signal });
}

export async function watchDocument(command, signal, onChange) {
  const response = await fetch(accountURL("/api/v1/agent/documents"), {
    method: "POST", credentials: "same-origin", signal,
    headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
    body: JSON.stringify({ ...command, action:"subscribe" }),
  });
  if (!response.ok || !response.body || !response.headers.get("content-type")?.includes("text/event-stream")) {
    throw new RequestError("Live updates unavailable", {status:response.status});
  }
  for await (const frame of readEvents(response)) {
    if (frame.event === "change") onChange();
  }
}

// Presence carries positions and the committed revision only. Content comes
// back through a separate read under the caller's current source permissions.
export async function watchDocumentRoom(ref, signal, receive) {
  const response = await fetch(accountURL("/api/v1/agent/documents"), {
    method: "POST", credentials: "same-origin", signal,
    headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
    body: JSON.stringify({ ...ref, action: "collaborate" }),
  });
  if (!response.ok || !response.body || !response.headers.get("content-type")?.includes("text/event-stream")) {
    throw new RequestError("Collaboration unavailable", { status: response.status });
  }
  for await (const frame of readEvents(response)) {
    if (frame.event === "access") throw new RequestError("Access changed", { status: 403 });
    if (frame.event === "presence") receive(frame.data);
  }
}
