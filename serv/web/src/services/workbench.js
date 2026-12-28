import { accountURL } from "./accounts";
import { fetchJSON, RequestError } from "./graphql";
import { readEvents } from "./sse";
import { operationKind } from "@/components/graphql/syntax";

const endpoint = import.meta.env.VITE_DEFAULT_ENDPOINT || "/api/v1/graphql";

export function completeQuery(account, context, signal) {
  return fetchJSON("/api/v1/graphql/complete", {
    account, signal, method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(context),
  });
}

// Use the text being sent to choose the transport, even immediately after an
// edit. Never retry an interrupted stream under a different membership.
export async function runOperation(account, params, { signal, headers, onResult }) {
  const stream = operationKind(params.query) === "subscription";
  const requestHeaders = new Headers(headers);
  requestHeaders.set("Content-Type", "application/json");
  requestHeaders.set("Accept", stream ? "text/event-stream" : "application/json");
  const response = await fetch(accountURL(endpoint, account), {
    method: "POST", credentials: "same-origin", headers: requestHeaders, signal,
    body: JSON.stringify(params),
  });
  if (stream && response.ok && response.body && response.headers.get("Content-Type")?.includes("text/event-stream")) {
    for await (const frame of readEvents(response)) {
      if (signal.aborted) return;
      if (frame.event === "next" || frame.event === "error") onResult(frame.data);
    }
    return;
  }
  const payload = await response.json().catch(() => null);
  if (!response.ok || !payload || (stream && !payload.errors)) {
    throw new RequestError(payload?.errors?.[0]?.message || payload?.error || `Request failed (${response.status})`, { status: response.status });
  }
  if (!signal.aborted) onResult(payload);
}
