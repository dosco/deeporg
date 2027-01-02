import { useEffect, useRef } from "react";
import { useQueryClient } from "@/lib/query";
import { readEvents } from "./sse";

// This stream carries only server-selected topic names. The open Inbox
// follows its own authorized list. Hints also refresh the HTTP fallback.
const topics = {
  notifications: ["notifications", "notifications-count", "inbox-routine-report", "approval", "pulse"],
  reviews: ["reviews", "routine-setup-review", "personal-metrics", "mrr-walkthrough", "pulse"],
  tasks: [["mission", "tasks"], ["mission", "task"], ["mission", "task-entries"], "pulse"],
  watches: [["mission", "watches"], "mrr-walkthrough", "routine-team-delivery", "inbox-routine-report", "pulse"],
  artifacts: [["mission", "annotations"], "agent-memories", "agent-skills", "skill-management", "personal-metrics", "agent-feedback", "agent-profiles", "bot-directory", "lead-extensions", "catalog-explorer", "pulse"],
  runs: ["thread-run-audit", "agent-threads", "agent-status", "pulse"],
  extensions: ["lead-extensions", "agent-profiles", "bot-directory", "bot-memory", "bot-publication"],
  invites: ["account-invites", "account-access-history"],
};

export function followConsole(client, account, retryAfter = { current: 0 }) {
  const url = "/api/v1/console/events" + (account ? "?account=" + encodeURIComponent(account) : "");
  let stopped = false, delay = 1000;
  let controller, retry, watchdog, batch, fallback;
  const pending = new Set();

  function flush() {
    batch = null;
    for (const key of pending) client.invalidateQueries({ queryKey: Array.isArray(key) ? key : [key], coalesce: true });
    pending.clear();
  }

  function resetAccess() {
    stop();
    client.clear();
    client.invalidateQueries({ queryKey: ["console-bootstrap"] });
  }

  async function connect() {
    controller = new AbortController();
    const { signal } = controller;
    const arm = () => {
      clearTimeout(watchdog);
      watchdog = setTimeout(() => controller.abort(), 60000);
    };
    arm();
    try {
      const response = await fetch(url, {
        credentials: "same-origin", signal, headers: { Accept: "text/event-stream" },
      });
      if (stopped) return;
      if (response.status === 401 || response.status === 403) {
        // A proxy may reject just the stream while bootstrap still succeeds.
        // Clear the old scope immediately, but avoid a tight login loop.
        retryAfter.current = Date.now() + 30000;
        resetAccess();
        return;
      }
      if (!response.ok || !response.body) {
        if (response.status === 404) delay = 30000;
        return;
      }
      for await (const { event, data } of readEvents(response)) {
        if (stopped || signal.aborted) return;
        arm();
        if (event === "access") {
          resetAccess();
          return;
        }
        if (event === "ready") {
          // The server has taken its initial snapshot. Cover changes between
          // the previous read (or disconnect) and that snapshot.
          clearInterval(fallback);
          fallback = null;
          delay = 1000;
          client.invalidateQueries();
        }
        if (event === "invalidate" && Array.isArray(data)) {
          for (const topic of data) {
            if (Object.hasOwn(topics, topic)) for (const key of topics[topic]) pending.add(key);
          }
          batch ??= setTimeout(flush, 75);
        }
      }
    } catch {
      // Network errors and missing heartbeats share the same reconnect path.
    } finally {
      clearTimeout(watchdog);
      if (!stopped) {
        startFallback();
        retry = setTimeout(connect, delay);
        delay = Math.min(delay * 2, 30000);
      }
    }
  }

  // A proxy may block streaming, or the server may predate this endpoint.
  // Keep visible data current during an outage with one slow fallback.
  function startFallback() {
    fallback ??= setInterval(() => {
      if (!document.hidden) client.invalidateQueries({ coalesce: true });
    }, 30000);
  }
  function stop() {
    stopped = true;
    controller?.abort();
    clearTimeout(retry);
    clearTimeout(watchdog);
    clearTimeout(batch);
    clearInterval(fallback);
  }
  startFallback();
  const wait = retryAfter.current - Date.now();
  if (wait > 0) retry = setTimeout(connect, wait);
  else connect();
  return stop;
}

export function useConsoleEvents(bootstrap) {
  const client = useQueryClient();
  const retryAfter = useRef(0);
  const enabled = bootstrap?.identity?.authenticated;
  const user = bootstrap?.identity?.user_ref;
  const account = bootstrap?.account?.id;
  const grant = bootstrap?.account?.membership_id;
  const revision = bootstrap?.scope?.access_revision;
  useEffect(() => {
    if (enabled) return followConsole(client, account, retryAfter);
  }, [client, enabled, user, account, grant, revision]);
}
