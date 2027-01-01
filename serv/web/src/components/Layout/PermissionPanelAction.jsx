import React from "react";
import { Button } from "@/components/ui/button";
import { CopyLine } from "@/components/ui/copy-button";
import { fetchJSON } from "@/services/graphql";
import { issueAccountInvite } from "@/services/accountInvites";
import { PermissionEffects } from "../PermissionReview";
import { usePrivateResult } from "./usePrivateResult";

const Approval = React.lazy(() => import("../ApprovalCard").then(module => ({ default: module.ApprovalCard })));

function AccessInbox({ account, onSettled }) {
  const [items, setItems] = React.useState();
  const [error, setError] = React.useState("");
  React.useEffect(() => {
    const controller = new AbortController();
    fetchJSON("/api/v1/agent/approvals", { account, signal: controller.signal }).then(result => {
      if (!controller.signal.aborted) setItems((result.approvals || []).filter(item =>
        item.preview?.kind === "permissions" && item.status === "pending"));
    }).catch(e => { if (!controller.signal.aborted) setError(e.message); });
    return () => controller.abort();
  }, [account]);
  if (error) return <p role="alert">{error}</p>;
  const pending = <p role="status">Checking your Inbox…</p>;
  if (!items) return pending;
  if (!items.length) return <p role="status">No pending access requests in your Inbox.</p>;
  return <section aria-label="Inbox access requests" className="grid gap-3">
    <h3 className="font-semibold">Access requests in your Inbox</h3>
    <React.Suspense fallback={pending}>
      {items.map(item => <Approval key={item.id} account={account} onDecided={onSettled}
        approval={{ ...item, summary: item.summary?.text, expect: item.expect?.text }} />)}
    </React.Suspense>
  </section>;
}

const actions = { invite: "Create invitation link", open: "Open private report", follow_up: "Send follow-up" };

// These are human console actions. The agent cannot choose a URL, submit a
// decision, or receive the invitation secret, private data or Inbox contents.
export function PermissionPanelAction({ account, review, disabled, onSending, onSettled }) {
  const { panel_action: action, draft } = review;
  const [state, setState] = React.useState({});
  const { result, begin, close } = usePrivateResult(JSON.stringify([account, action, draft?.id, draft?.authority, draft?.expires_at]));

  async function confirm() {
    onSending();
    setState({ busy: true });
    const post = (path, body) => fetchJSON("/api/v1/accounts/" + account + path, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    });
    try {
      if (action === "invite") {
        const { link } = await issueAccountInvite(account, draft);
        setState({ link, message: "Invitation created. Send this private link to " + draft.email + "." });
      } else if (action === "open") {
        const reveal = begin(draft);
        const response = await post("/access/grants/use", {
          action: "open", id: draft.id, authority: draft.authority, request_id: crypto.randomUUID(),
        });
        reveal(response.data);
        setState({ message: response.data ? "One view used." : "No private result returned. Check your remaining views." });
      } else if (action === "follow_up") {
        await post("/account-access/grants", draft);
        setState({ message: "Follow-up recorded. Access is unchanged." });
      }
    } catch (error) {
      setState({ error: error.message + " Check the current state before trying again." });
    } finally {
      onSettled();
    }
  }

  if (action === "inbox") return <AccessInbox account={account} onSettled={onSettled} />;
  if (!Object.hasOwn(actions, action) || !draft) return <p role="alert">This action is unavailable.</p>;
  return <section aria-label="Access review" className="grid min-w-0 gap-3 rounded-xl border bg-raised p-4">
    <h3 className="break-words font-semibold">{review.title}</h3>
    <PermissionEffects effects={review.effects} />
    {state.message ? <p role="status">{state.message}</p> : state.error ? <p role="alert">{state.error}</p> :
      <Button className="justify-self-start" disabled={disabled || state.busy} onClick={confirm}>
        {state.busy ? "Working…" : actions[action]}
      </Button>}
    {state.link && <CopyLine label="invitation link" text={state.link} />}
    {result && <section aria-label="Private result" className="grid gap-2 rounded-lg bg-muted p-3">
      <dl>{Object.entries(result.data).map(([key, value]) => <div key={key}>
        <dt className="text-muted-foreground">{key}</dt><dd className="break-words text-base font-medium">{String(value ?? "—")}</dd>
      </div>)}</dl>
      <Button size="sm" variant="outline" className="justify-self-start" onClick={close}>Close result</Button>
    </section>}
  </section>;
}
