import React from "react";
import { useMutation, useQueryClient } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { decideApproval, fetchApproval } from "@/services/agent";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { PermissionPanelAction } from "./PermissionPanelAction";
import { PermissionReview } from "../PermissionReview";

// Only an explicit approval of this exact server preview reaches here. A changed
// or unavailable Inbox item must be reviewed separately. Never retry a decision.
async function approvePreview(id, account, review) {
  const item = await fetchApproval(id, account);
  const effects = item?.preview?.effects;
  if (!id || item?.id !== id || !item.hash || item.status !== "pending" ||
      item.preview?.kind !== "permissions" || item.preview.shared_profile || item.summary?.text !== review.title ||
      !Array.isArray(effects) || !effects.length || effects.length !== review.effects?.length ||
      effects.some(({ label, text }, i) => label !== review.effects[i].label || text !== review.effects[i].text)) {
    throw new Error("The Inbox request no longer matches this preview.");
  }
  return decideApproval(id, "approve", item.hash, account);
}

function CheckedAccess({ checks = [] }) {
  if (!checks.length) return null;
  const memory = checks.some(check => check.kind === "bot");
  return <div className={memory ? "grid gap-2 rounded-lg bg-muted p-3 text-sm" : "grid gap-1 break-words text-xs text-muted-foreground"}>
    {memory && <h3 className="font-semibold">Memory in a new chat</h3>}
    {checks.map((check, i) => {
      if (check.kind === "bot") {
        const bot = check.person === "default" ? "Primary bot" : check.person;
        return <p className="break-words" key={i}>{bot}{check.memory === "available" ? " can save memories for you in a new chat."
          : check.memory === "off" ? " has memory turned off for you."
          : " has no verified memory access for you."}</p>;
      }
      return <p key={i}>Checked · {check.kind === "row"
        ? [check.source, check.table, check.record, check.action].join(" / ")
        : "Account activity" + (check.person ? " for " + check.person : "")}</p>;
    })}
  </div>;
}

export default function AccessPlanner({ account, admin = false, initialRequest = "", reportRef, placeholder, promptCopy }) {
  const client = useQueryClient();
  const [request, setRequest] = React.useState(initialRequest);
  const [detail, setDetail] = React.useState(null);
  const [acted, setActed] = React.useState(false);
  const [sending, setSending] = React.useState(false);
  const input = React.useRef(null);
  const restoreFocus = React.useRef(false);
  const withReport = text => reportRef
    ? text + "\nAttached report ID " + reportRef.report + ", reviewing admin membership " + reportRef.reviewer + "."
    : text;
  const plan = useMutation({
    mutationFn: instruction => fetchJSON("/api/v1/agent", {
      account, method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ instruction: withReport(instruction), permissions_only: true }),
    }),
    retry: false,
  });
  const result = plan.data;
  const failed = result?.status === "error" || !!result?.errors?.length;
  const cards = failed || (result?.status && result.status !== "answered") ? [] : result?.permission_reviews || [];
  React.useEffect(() => {
    if (!cards.length && restoreFocus.current) {
      restoreFocus.current = false;
      input.current?.focus();
    }
  }, [cards.length, detail]);
  const example = admin ? "Give Sam the dispatch report for two hours and one use."
    : "Can I check the status of ticket 42 in Support?";
  const combined = detail ? detail.original + "\n" + request.trim() : request.trim();
  const fits = new TextEncoder().encode(withReport(combined)).length <= 4096;
  function refine(original, question = "", checks) {
    restoreFocus.current = true;
    setDetail({ original, question, checks });
    setRequest("");
    plan.reset();
  }
  function check() {
    if (!request.trim() || plan.isPending || cards.length || !fits) return;
    // Only the person's own words make up the revised request. Never pass
    // back an answer, proof, private result, or prior model conversation.
    plan.mutate(combined, { onSuccess: response => {
      if (!response.errors?.length && response.status === "needs_clarification" && response.answer) {
        refine(combined, response.answer, response.permission_checks);
      } else {
        setDetail(null);
        setRequest(combined);
      }
    } });
  }
  function reset(text = "") {
    restoreFocus.current = true;
    setDetail(null);
    setActed(false);
    setRequest(text);
    plan.reset();
  }
  function settle() {
    setActed(true);
    setSending(false);
    for (const key of ["access-grants", "account-access", "my-access", "account-access-history", "reviews",
      "account-invites", "notifications", "notifications-count", "console-bootstrap"]) {
      void client.invalidateQueries({ queryKey: [key] });
    }
  }
  return <section aria-label="Permissions Agent" className="grid min-w-0 gap-3 rounded-xl border p-3 text-sm">
    {!cards.length && <form className="grid min-w-0 gap-2" onSubmit={e => {
      e.preventDefault();
      check();
    }}>
      {detail && <>
        <p className="whitespace-pre-wrap break-words text-muted-foreground">{detail.original}</p>
        {detail.question && <p className="whitespace-pre-wrap break-words" role="status">{detail.question}</p>}
        <CheckedAccess checks={detail.checks} />
      </>}
      <label className="grid min-w-0 gap-2 font-semibold">{detail
        ? (detail.question && promptCopy ? "Reply to the agent" : "Add or correct a detail")
        : (promptCopy?.label || "What do you need to do?")}
        <Textarea ref={input} rows={detail ? 2 : 3} maxLength={4096} placeholder={detail ? "Reply in your own words…" : placeholder || example} value={request}
          disabled={plan.isPending || sending} onChange={e => { setActed(false); setRequest(e.target.value); plan.reset(); }} />
      </label>
      {reportRef && <p className="text-xs text-muted-foreground">Attached · {reportRef.name} and its reviewing admin</p>}
      {!fits ? <p role="alert">Shorten your request to check it again.</p> :
        <p className="text-xs text-muted-foreground">{detail ? "I’ll check your whole request again. Nothing changes until you confirm." :
          promptCopy?.help || "Ask a question or describe who needs access and for how long. Checking changes nothing."}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={plan.isPending || !request.trim() || !fits}>
          {plan.isPending ? "Checking access…" : (promptCopy?.submit || "Check access and preview")}
        </Button>
        {detail && <>
          <Button type="button" variant="quiet" disabled={plan.isPending} onClick={() => reset(combined.trim())}>Edit full request</Button>
          <Button type="button" variant="quiet" disabled={plan.isPending} onClick={() => reset()}>Start over</Button>
        </>}
      </div>
    </form>}
    {plan.error && <p role="alert">Couldn’t check access. {plan.error.message}</p>}
    {failed && <p role="alert">The agent couldn’t verify this request. Nothing changed. You can still check permissions in {admin ? "Account access and teams" : "My access"}.</p>}
    {result && !failed && !cards.length && <p className="whitespace-pre-wrap break-words" role="status">
      {result.answer || "Couldn’t verify this request. Check the person and the work they need to do."}
    </p>}
    {!failed && <CheckedAccess checks={result?.permission_checks} />}
    {cards.length > 0 && <div className="grid min-w-0 gap-3" aria-live="polite">
      {cards.map((review, i) => review.panel_action
        ? <PermissionPanelAction key={i} review={review} account={account} disabled={sending}
          onSending={() => setSending(true)} onSettled={settle} />
        : <PermissionReview key={review.review || i} account={account} review={review}
        disabled={sending} onSending={() => setSending(true)} onSettled={settle}
        onApprove={id => approvePreview(id, account, review)} />)}
      <div className="flex flex-wrap gap-2">
        {!acted && cards.every(card => !card.panel_action || card.panel_action === "invite" || card.panel_action === "follow_up") &&
          <Button type="button" size="sm" variant="outline" disabled={sending} onClick={() => refine(request)}>Change details</Button>}
        <Button type="button" size="sm" variant="quiet" disabled={sending} onClick={() => reset()}>Clear and start over</Button>
      </div>
    </div>}
  </section>;
}
