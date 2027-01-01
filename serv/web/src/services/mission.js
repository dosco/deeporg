import * as operations from "./operations.generated";
import { fetchJSON, graphqlRequest } from "./graphql";

export const weekDays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

export async function fetchMissionTasks() {
  return dataRows(await graphqlRequest(operations.missionTasks), "gj_task");
}

export async function fetchMissionTask(id) {
  const rows = dataRows(await graphqlRequest(operations.missionTask, { id }), "gj_task");
  return rows[0] || null;
}

export async function fetchMissionTaskEntries(taskID) {
  return dataRows(await graphqlRequest(operations.missionTaskEntries, { task_id: taskID }), "gj_task_entry");
}

export async function fetchMissionWatches(includeOwner = false) {
  const payload = await graphqlRequest(includeOwner ? operations.missionWatchesWithOwner : operations.missionWatches);
  return {
    watches: payload?.data?.gj_watch || [],
    events: payload?.data?.gj_watch_event || [],
  };
}

export async function fetchMissionAnnotations() {
  return dataRows(await graphqlRequest(operations.missionAnnotations), "gj_artifacts");
}

export async function markWatchEventSeen(id) {
  const payload = await graphqlRequest(
    operations.markWatchEventSeen,
    { id, input: { seen: true } }
  );
  return payload?.data?.gj_watch_event;
}

export async function approveAnnotation(id) {
  const payload = await graphqlRequest(
    operations.approveAnnotation,
    { id, input: { tier: "approved" } }
  );
  return payload?.data?.gj_artifacts;
}

export async function demoteAnnotation(id) {
  const payload = await graphqlRequest(
    operations.demoteAnnotation,
    { id, input: { tier: "observed" } }
  );
  return payload?.data?.gj_artifacts;
}

export function isFeatureUnavailable(error) {
  return error?.kind === "graphql" && /\b(unknown|unsupported|disabled|not (?:available|configured|found)|cannot query)\b/i.test(error.message || "");
}

function dataRows(payload, root) {
  return payload?.data?.[root] || [];
}

export async function loadMetricWatch(id) {
  const payload = await graphqlRequest(
    operations.metricWatch,
    { id }
  );
  const watch = firstRow(payload?.data?.gj_watch);
  if (!watch?.edit_revision) throw new Error("This metric watch is no longer available.");
  return watch;
}

// saveMetricWatch creates or replaces a metric watch: a schedule, a plain
// query, and the threshold its number is checked against on every tick.
// Watches are keyed by owner and name, so saving an existing name updates it.
// A prompt or an agent makes it a routine; with an agent, the answer lands in
// that agent's home thread.
export async function saveMetricWatch({ id, name, query, schedule, metric, prompt, profile, editRevision, mergeFrom, changed }) {
  let delivery = { kind: "inbox" };
  if (prompt?.trim() || profile) {
    delivery = { kind: "agent" };
    if (prompt?.trim()) delivery.prompt = prompt.trim();
    if (profile) delivery.profile = profile;
  }
  const input = { name, query, schedule, metric, delivery_json: delivery, edit_revision: editRevision };
  if (id && changed && mergeFrom) {
    for (const key of ["query", "schedule", "metric", "delivery_json"]) {
      if (!changed.includes(key)) delete input[key];
    }
    input.merge_from = mergeFrom;
  }
  return saveWatch(id, input);
}

export function metricWatchHistory(id, signal) {
  return fetchJSON("/api/v1/watches/" + encodeURIComponent(id) + "/history", { signal });
}

export function undoMetricWatch(id, history) {
  return saveWatch(id, { edit_revision: history.edit_revision, undo_revision: history.definition_revision });
}

export function scheduleDocumentReport(report, schedule, action, expiresAt) {
  // A watch is upserted by name. Keep one schedule per saved report and
  // leave private titles, filter values and queries in the document store.
  return saveWatch(null, {
    name: "Report " + report.capture,
    ...(action === "pause" && { enabled: false, status: "paused" }),
    ...(action === "resume" && { enabled: true, status: "active" }),
    ...(expiresAt && { lifecycle: "ephemeral", lease_expires_at: expiresAt }),
    schedule,
    delivery_json: { kind: "document", report },
  });
}

async function saveWatch(id, input) {
  const payload = id
    ? await graphqlRequest(
        operations.updateMetricWatch,
        { id, input }
      )
    : await graphqlRequest(
        operations.createMetricWatch,
        { input }
      );
  return firstRow(payload?.data?.gj_watch);
}

export async function setWatchEnabled(id, enabled, account) {
  const payload = await graphqlRequest(
    operations.setWatchEnabled,
    { id, enabled },
    account
  );
  return firstRow(payload?.data?.gj_watch);
}

export async function deleteWatch(id) {
  await graphqlRequest(
    operations.deleteWatch,
    { id }
  );
}

// previewQuery runs a read once so the editor can offer the numbers in its
// result as metric paths.
export async function previewQuery(query) {
  const payload = await graphqlRequest(query);
  return payload?.data ?? null;
}

function firstRow(value) {
  return Array.isArray(value) ? value[0] || null : value || null;
}
