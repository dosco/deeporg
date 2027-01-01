import React from "react";
import { Link } from "@/app/router";
import { ApprovalCard } from "@/components/ApprovalCard";
import { PermissionReview } from "@/components/PermissionReview";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { useChatArtifact, useChatArtifactPolling } from "@/lib/chat-artifacts";
import { useMutation } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";

const messages = {
  pending: "Waiting for an Inbox decision.",
  approved: "Approval recorded. Checking whether the change applied…",
  executed: "Approved and applied.",
  rejected: "Declined.",
  expired: "The approval expired. Ask for a fresh preview in this chat.",
  failed: "The access change could not be confirmed. Check My access before requesting it again.",
  stale: "The preview is out of date. Ask for a fresh access review in this chat.",
};

export function ChatPermissionReview({ thread, message, slot }) {
  const { account, client, queryKey, status, url } = useChatArtifact({
    kind: "permission-review", endpoint: "/api/v1/access/requests/chat", params: { slot }, thread, message,
  });
  const view = status.data;
  const pending = view?.status === "pending" || view?.status === "approved";
  useChatArtifactPolling(status.refetch, pending);
  function invalidate() {
    for (const key of ["access-grants", "account-access", "my-access", "account-access-history", "reviews",
      "notifications", "notifications-count", "console-bootstrap"]) {
      void client.invalidateQueries({ queryKey: [key] });
    }
  }

  const request = useMutation({
    mutationFn: () => fetchJSON(url, {
      account, method: "POST", headers: { "Content-Type": "application/json" }, body: "{}",
    }),
    onSuccess: saved => {
      client.setQueryData(queryKey, saved);
      invalidate();
    },
    onError: () => void status.refetch(),
  });

  if (view?.approval && !status.error) {
    const approval = view.approval;
    return <ApprovalCard key={approval.id} approval={{ ...approval, summary: approval.summary?.text }}
      account={account} onDecided={() => { invalidate(); return status.refetch(); }} />;
  }
  if (view?.status === "draft" && view.review && !status.error) {
    return <PermissionReview review={view.review} account={account} disabled={status.isFetching}
      onRequest={() => request.mutateAsync()} requestLabel={view.review.can_decide ? "Save for approval" : undefined} />;
  }
  const details = <>
    {status.error ? <>
      <p role="alert">{status.error.message}</p>
      <Button variant="outline" className="justify-self-start" onClick={() => void status.refetch()}>Reload access review</Button>
    </> : <p role="status">{messages[view?.status] || "Loading access review…"}</p>}
    {pending && <div className="flex flex-wrap items-center gap-2">
      <Link className="underline" to="/user/inbox">Open Inbox</Link>
      <Button variant="outline" size="sm" onClick={() => void status.refetch()}>Check decision</Button>
    </div>}
  </>;
  return view?.review ? <PermissionReview review={view.review} account={account} readOnly>{details}</PermissionReview>
    : <Card as="section" compact aria-label="Access review" className="grid w-full min-w-0 gap-2 text-sm">
      <h3 className="font-semibold">Access review</h3>
      {details}
    </Card>;
}
