import { useEffect, useState } from "react";
import { useQuery } from "@/lib/query";
import { useConsole } from "@/components/Layout/console-context";
import { operatorIdentityKey, useOperatorIdentity } from "./identity";
import { fetchJSON } from "./graphql";

export function usePulse(search = "", enabled = true) {
  const identity = useOperatorIdentity();
  const { bootstrap } = useConsole();
  const query = useQuery({
    queryKey: ["pulse", operatorIdentityKey(identity), bootstrap?.account?.membership_id || "", bootstrap?.scope?.namespace || "", search],
    queryFn: async ({ signal }) => {
      // Measure elapsed time from before the read so network latency can't
      // extend a server-issued lease. The browser and server clocks may differ.
      const started = Date.now();
      const data = await fetchJSON("/api/v1/console/pulse" + search, { account: identity.accountId, signal });
      const duration = Date.parse(data.review_expires_at) - Date.parse(data.as_of);
      return { ...data, started, expires: Number.isFinite(duration) ? started + duration : null };
    },
    enabled,
    gcTime: 0,
    staleTime: 0,
    retry: false,
    refetchOnWindowFocus: "always",
  });
  const { data, error, isFetching, refetch } = query;
  const [, tick] = useState(0);
  const expires = data?.expires;
  useEffect(() => {
    if (!enabled || !expires) return;
    const remaining = expires - Date.now();
    if (remaining > 2_147_483_647) return;
    const timer = setTimeout(() => tick(n => n + 1), Math.max(0, remaining));
    return () => clearTimeout(timer);
  }, [enabled, expires]);
  useEffect(() => {
    if (!enabled || isFetching || (!data && !error)) return;
    const ms = error ? 30_000 : (Number(data.refresh_ms) || 30_000) - (Date.now() - data.started);
    const timer = setTimeout(() => {
      if (!document.hidden) void refetch();
    }, Math.max(100, Math.min(ms, 30_000)));
    return () => clearTimeout(timer);
  }, [data, enabled, error, isFetching, refetch]);
  return { ...query, expired: Boolean(expires && Date.now() >= expires) };
}

export function pulseReviewLink(id, account, fromQueue, after) {
  const params = new URLSearchParams({ review: id, from: fromQueue ? "pulse-queue" : "pulse" });
  if (account) params.set("review-account", account);
  if (fromQueue && after) params.set("after", after);
  return "/user/inbox?" + params;
}

export function pulseResultLink(id, account, page = 1) {
  return "/user/pulse?" + new URLSearchParams({
    view: "explore", section: "decisions", result: id, ...(account && { account }), ...(page > 1 && { page }),
  });
}
