import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { accountURL, inboxMemberships } from "./accounts";
import { readEvents } from "./sse";
import { fetchJSON } from "./graphql";

export const notificationsKey = ["notifications"];
export const notificationCountKey = ["notifications-count"];

export function listNotifications({ unseen = false, limit = 100, unified = false, signal } = {}) {
  const params = new URLSearchParams({ limit: String(limit) });
  if (unseen) {
    params.set("unseen", "1");
  }
  return fetchJSON(`/api/v1/${unified ? "inbox/" : ""}notifications?${params}`, { signal });
}

export function markNotificationSeen(id, seen = true, account) {
  return fetchJSON(`/api/v1/notifications/${encodeURIComponent(id)}/seen`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ seen }),
    account,
  });
}

export function markAllNotificationsSeen(account) {
  return fetchJSON("/api/v1/notifications/seen", { method: "POST", account });
}

export async function openNotificationThread(id, account) {
  const result = await fetchJSON(`/api/v1/notifications/${encodeURIComponent(id)}/thread`, { method: "POST", account });
  return result.data;
}

// Share the page request with the navigation badge when the Inbox is open.
export function notificationQuery(bootstrap, identity, enabled, list) {
  const unified = Boolean(bootstrap?.directory);
  const memberships = inboxMemberships(bootstrap?.directory?.accounts?.filter((item) => item.inbox_notifications));
  return {
    queryKey: [...(list ? notificationsKey : notificationCountKey), identity, unified, memberships],
    queryFn: ({ signal }) => listNotifications({ unseen: !list, limit: list ? 100 : 1, unified, signal }),
    enabled: Boolean(enabled),
    staleTime: list ? 30000 : Infinity,
  };
}

// Core sends a complete key order but only the rows that changed. Keep the
// checkpoint local to this connection so a new grant always starts empty.
export function applyInboxDelta(previous, delta) {
  if (!delta.reset && !previous) throw new Error("Missing initial Inbox list");
  const rows = new Map(delta.reset ? [] : previous.map(row => [row.id, row]));
  for (const id of delta.deleted || []) rows.delete(id);
  for (const row of delta.upserted || []) rows.set(row.id, row);
  if (rows.size !== delta.order.length) throw new Error("Incomplete Inbox order");
  return delta.order.map(id => {
    if (!rows.has(id)) throw new Error("Unknown Inbox item");
    const row = rows.get(id);
    rows.delete(id);
    return row;
  });
}

export function useInboxNotifications(bootstrap, identity, enabled) {
  const client = useQueryClient();
  const options = notificationQuery(bootstrap, identity, enabled, true);
  const scope = JSON.stringify(options.queryKey);
  const unified = Boolean(bootstrap?.directory);
  const [fallback, setFallback] = useState(null);
  const live = enabled && bootstrap?.identity?.authenticated && scope !== fallback;
  const query = useQuery({ ...options, enabled: enabled && !live, refetchOnMount: "always" });

  useEffect(() => {
    if (!live) return;
    const key = JSON.parse(scope);
    const generation = client.generation;
    const controller = new AbortController();
    const { signal } = controller;
    let stopped = false, watchdog;
    const current = () => !stopped && client.generation === generation;
    const arm = ms => {
      clearTimeout(watchdog);
      watchdog = setTimeout(() => controller.abort(), ms);
    };

    async function connect() {
      arm(5000);
      const path = unified ? "/api/v1/inbox/notifications" : "/api/v1/notifications";
      const response = await fetch(accountURL(path + "?sync=1"), {
        credentials: "same-origin", signal, headers: { Accept: "text/event-stream" },
      });
      if (!current() || signal.aborted) return;
      if (response.status === 401 || response.status === 403) {
        client.setQueryData(key, { notifications: [], unseen_count: 0 });
        return;
      }
      if (!response.ok || !response.headers.get("content-type")?.includes("text/event-stream")) return;
      let notifications;
      for await (const { event, data } of readEvents(response)) {
        if (!current() || signal.aborted) return;
        arm(65000);
        if (event === "ping") continue;
        if (event === "access") {
          client.clear();
          client.invalidateQueries({ queryKey: ["console-bootstrap"] });
          return;
        }
        if (event !== "inbox") return;
        notifications = applyInboxDelta(notifications, data);
        client.setQueryData(key, { notifications, unseen_count: data.unseen_count });
      }
    }

    // A buffering proxy, a missing stream, or a lost checkpoint returns this
    // page to ordinary reads refreshed by the shared console change hints.
    connect().catch(() => {}).finally(() => {
      clearTimeout(watchdog);
      if (current()) setFallback(scope);
    });
    return () => {
      stopped = true;
      clearTimeout(watchdog);
      controller.abort();
    };
  }, [client, live, scope, unified]);

  return live ? { ...query, isLoading: query.isPending } : query;
}
