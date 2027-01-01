import React from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";

export function chatArtifactLink(thread, seq) {
  return "/user/agent?" + new URLSearchParams({ thread, message_seq: seq });
}

// Each card supplies its own endpoint and actions. The chat only supplies
// the message address and the selected account. Transient results never
// become part of the transcript or browser storage.
export function useChatArtifact({ kind, endpoint, params, thread, message }) {
  const identity = useOperatorIdentity();
  const client = useQueryClient();
  const account = identity.accountId;
  const queryKey = ["chat-artifact", kind, operatorIdentityKey(identity), thread, message, params];
  const url = endpoint + "?" + new URLSearchParams({ ...params, thread: thread || "", message: message || "" });
  const status = useQuery({
    queryKey, queryFn: ({ signal }) => fetchJSON(url, { account, signal }),
    enabled: Boolean(thread && message), retry: false, refetchOnWindowFocus: "always", gcTime: 0,
  });
  return { client, account, queryKey, url, status };
}

export function useChatArtifactPolling(refresh, waiting) {
  React.useEffect(() => {
    if (!waiting) return;
    const timer = setInterval(() => {
      if (!document.hidden) void refresh();
    }, 15000);
    return () => clearInterval(timer);
  }, [refresh, waiting]);
}
