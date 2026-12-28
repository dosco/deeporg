import { inboxMemberships } from "./accounts";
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
