import React from "react";
import { ApprovalCard } from "@/components/ApprovalCard";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { approvalChatEndpoint, useChatArtifact, useChatArtifactPolling } from "@/lib/chat-artifacts";
import { fetchJSON } from "@/services/graphql";

export function ChatDataApproval({ approval, thread, message, onDecided }) {
  const { account, status, url } = useChatArtifact({
    kind: "data-approval", endpoint: approvalChatEndpoint(approval.id), params: { view: "chat" }, thread, message,
  });
  const view = status.data;
  useChatArtifactPolling(status.refetch, view?.status === "pending" || view?.status === "approved");

  if (view?.legacy) {
    return <ApprovalCard approval={approval} account={account} onDecided={onDecided} />;
  }
  if (view && !status.error) {
    return <ApprovalCard
      key={JSON.stringify([view.status, view.can_decide, view.can_approve, view.can_check_commit, view.error])}
      approval={{ ...approval, status: view.status, outcome: view.outcome, error: view.error, result: { canCheckCommit: view.can_check_commit } }}
      account={account} readOnly={view.status === "pending" && !view.can_decide}
      disableApprove={view.status === "pending" && !view.can_approve}
      onDecided={onDecided}
      onDecision={async decision => {
        try {
          return await fetchJSON(url, {
            account, method: "POST", headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ decision, hash: approval.hash }),
          });
        } finally {
          // A decision might already have settled even if its response was lost.
          await status.refetch();
        }
      }}
    />;
  }
  return <Card as="section" compact aria-label="Data change approval" className="grid justify-items-start gap-2 text-sm">
    {status.error ? <>
      <p role="alert">{status.error.message}</p>
      <Button variant="outline" onClick={() => void status.refetch()}>Check approval again</Button>
    </> : <p role="status">Checking the current approval…</p>}
  </Card>;
}
