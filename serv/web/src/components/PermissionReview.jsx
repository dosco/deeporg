import React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { fetchJSON } from "@/services/graphql";

const effectTone = {
  "Access added": "text-brand",
  "Read eligibility added": "text-brand",
  "Source eligibility added": "text-brand",
  "Write eligibility added": "text-brand",
  "Team right removed": "text-destructive",
  "Access removed": "text-destructive",
  "Profile removed": "text-destructive",
  "Default removed": "text-destructive",
  "Source access removed": "text-destructive",
  "Source eligibility removed": "text-destructive",
  "Write eligibility removed": "text-destructive",
  "Work that stops": "text-destructive",
  "Standing change": "text-heading",
};

function TimeLeft({ deadline }) {
  const [now, setNow] = React.useState(Date.now);
  React.useEffect(() => {
    if (deadline <= Date.now()) return;
    const timer = setInterval(() => {
      const current = Date.now();
      setNow(current);
      if (current >= deadline) clearInterval(timer);
    }, 15000);
    return () => clearInterval(timer);
  }, [deadline]);
  const minutes = Math.ceil((deadline - now) / 60000);
  if (minutes <= 0) return <span className="text-destructive"> Deadline passed.</span>;
  if (minutes > 1440) return null;
  const amount = minutes % 60 === 0 ? minutes / 60 : minutes;
  const unit = minutes % 60 === 0 ? "hour" : "minute";
  return <span className="font-medium text-foreground"> About {amount} {unit}{amount === 1 ? "" : "s"} left.</span>;
}

// Localize only a deadline supplied by the service. Preserve the original
// instant in the time element and keep other effects verbatim.
function Limits({ text, showRemaining }) {
  const match = /^(.*) before (\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z)\.$/.exec(text);
  if (!match || !Number.isFinite(Date.parse(match[2]))) return text;
  const date = new Date(match[2]);
  return <>{match[1]} before <time dateTime={match[2]} title={match[2]}>{date.toLocaleString(undefined, {
    month: "short", day: "numeric", year: "numeric", hour: "numeric", minute: "2-digit", second: "2-digit", timeZoneName: "short",
  })}</time>.{showRemaining && <TimeLeft deadline={date.getTime()} />}</>;
}

export function PermissionEffects({ effects, showRemaining = false }) {
  if (!effects?.length) return null;
  return (
    <dl className="grid min-w-0 divide-y divide-border text-sm">
      {effects.map(({ label, text }, index) => (
        <div key={index} className="grid min-w-0 gap-1 py-2 sm:grid-cols-[minmax(8rem,1fr)_minmax(0,3fr)] sm:gap-3">
          <dt className={cn("font-medium", effectTone[label])}>{label}</dt>
          <dd className="min-w-0 break-words text-muted-foreground">{label === "Limits" ? <Limits text={text} showRemaining={showRemaining} /> : text}</dd>
        </div>
      ))}
    </dl>
  );
}

export function PermissionReview({ review, account, disabled, onSending, onSettled, onApprove, onRequest, requestLabel, readOnly, children }) {
  const [state, setState] = React.useState({ status: "ready" });
  const draft = review.draft;
  const shared = ["profile_source", "remove_profile"].includes(draft?.kind);
  const direct = review.can_decide && onApprove && !shared;
  const singleView = draft?.kind === "temporary" && draft.limit === 1;
  const sending = state.status === "sending";
  const approve = draft?.kind === "profile" ? "Apply profile change"
    : draft?.kind === "record" && !draft.to ? "Approve read access"
      : singleView ? "Approve one view" : "Approve access change";
  const request = draft?.kind === "temporary" && draft.reviewer && !draft.person ? "Request report access" : "Request approval";
  const action = requestLabel || (direct ? approve : shared && review.can_decide ? "Send to Inbox for review" : request);
  const technical = ["Report ID", "Preview ID", "Data role"];
  const effects = review.effects?.filter(effect => !technical.includes(effect.label));
  const details = review.effects?.filter(effect => technical.includes(effect.label));

  async function requestApproval() {
    setState({ status: "sending" });
    onSending?.();
    let submitted = false;
    try {
      if (onRequest) {
        await onRequest();
        setState({ status: "sent" });
        return;
      }
      const receipt = await fetchJSON("/api/v1/access/requests", {
        account,
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ draft: review.draft, review: review.review }),
      });
      if (!receipt?.id) throw new Error("Couldn’t confirm the request. Check Inbox.");
      submitted = true;
      if (!direct) {
        setState({ status: "sent" });
        return;
      }
      const decision = await onApprove(receipt.id);
      if (decision?.status !== "executed") throw new Error("Couldn’t confirm that access changed.");
      setState({ status: "applied" });
    } catch (error) {
      // Once an Inbox item exists, a lost reply can hide a completed
      // decision. Never offer the same approval a second time.
      setState({ status: submitted ? "unknown" : "error",
        message: submitted ? error.message + " Check the decision in Inbox." : error.message });
    } finally {
      onSettled?.();
    }
  }

  return (
    <section aria-label="Access review" className="grid w-full min-w-0 gap-2 rounded-2xl bg-raised p-4 shadow-[0_0_0_1px_var(--border),var(--soft-shadow)]">
      <h3 className="min-w-0 break-words font-semibold">{review.title}</h3>
      {shared && <p className="font-medium text-destructive">This changes the whole profile. Everyone assigned to it can be affected.</p>}
      <PermissionEffects effects={effects} showRemaining={state.status === "ready" && !!draft} />
      {!!details?.length && <details className="text-sm">
        <summary className="cursor-pointer text-muted-foreground">Technical details</summary>
        <PermissionEffects effects={details} />
      </details>}
      {!readOnly && review.draft && review.review && ["ready", "sending", "error"].includes(state.status) && (
        <Button className="justify-self-start" type="button" disabled={disabled || sending} onClick={requestApproval}>
          {sending ? (direct ? "Approving…" : "Sending…") : action}
        </Button>
      )}
      {state.status === "sent" && <p className="text-sm text-muted-foreground" role="status">Sent to Inbox for approval. Access stays the same until approved.</p>}
      {state.status === "applied" && <p className="text-sm font-medium text-success" role="status">
        {singleView ? "Approved. The recipient can open this report once before the deadline. Their profile is unchanged." : "Approved and applied."}
      </p>}
      {state.message && <p className="text-sm text-destructive" role="alert">{state.message}</p>}
      {children}
    </section>
  );
}
