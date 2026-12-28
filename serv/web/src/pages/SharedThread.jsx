import React from "react";
import { Select } from "@/components/ui/select";
import { Link } from "@/app/router";
import { useInfiniteQuery, useQuery } from "@/lib/query";
import { Check, ChevronRight, LockKeyhole, Share2, Sparkles } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { CopyButton } from "@/components/ui/copy-button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { accountPage } from "@/services/accounts";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";
import { openSharedThread, threadShares } from "@/services/agent";

// Show exactly the text the owner reviewed. Rich messages can contain tool
// results, actions, external resources and private references.
function Transcript({ messages, summary }) {
  return <div className="space-y-5">
    {messages.length > 0 && <ol className="space-y-5">
    {messages.map((message) => (
      <li key={message.seq} className="space-y-1">
        <div className="text-xs font-medium text-muted-foreground">{message.role === "user" ? "Question" : "Answer"}</div>
        <p className="whitespace-pre-wrap break-words text-sm leading-relaxed">{message.content}</p>
      </li>
    ))}
    </ol>}
    {summary && <section className="space-y-1 rounded-xl bg-muted/60 p-4">
      <h3 className="font-semibold text-sm">Summary from the sender</h3>
      <p className="whitespace-pre-wrap break-words text-sm leading-relaxed">{summary}</p>
    </section>}
  </div>;
}

export function SharedThread({ thread, grant }) {
  const identity = operatorIdentityKey(useOperatorIdentity());
  const read = useInfiniteQuery({
    queryKey: ["shared-thread", identity, thread, grant],
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => openSharedThread(thread, grant || "", pageParam, signal),
    getNextPageParam(page) {
      const last = page.messages.at(-1)?.seq;
      return last && last < page.through ? { after: last, version: page.version } : undefined;
    },
    retry: false,
    gcTime: 0,
    refetchOnMount: "always",
    refetchOnWindowFocus: "always",
  });
  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-3xl space-y-(--gutter) p-(--gutter)">
        <Link to="/user/agent" className="text-sm text-muted-foreground underline">My chats</Link>
        <div>
          <h1 className="text-xl font-semibold">Shared conversation</h1>
          <p className="pt-1 text-sm text-muted-foreground">Read only · Later replies stay private unless shared with you.</p>
        </div>
        {read.isError ? <p role="alert">This shared conversation is unavailable. Ask the person who shared it to check access.</p>
          : read.isPending ? <p role="status">Opening conversation…</p>
          : <>
            <Transcript messages={read.data.pages.flatMap((page) => page.messages)} summary={read.data.pages.at(-1)?.summary} />
            {read.hasNextPage && <Button variant="outline" disabled={read.isFetching} onClick={() => read.fetchNextPage()}>Show more replies</Button>}
          </>}
      </div>
    </div>
  );
}

export function ShareThread({ thread, messages, pending }) {
  const [open, setOpen] = React.useState(false);
  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger as={Button} type="button" variant="ghost" size="sm" aria-label="Share chat" title="Share chat"><Share2 aria-hidden="true" /><span className="hidden sm:inline">Share</span></SheetTrigger>
      <SheetContent side="right" className="w-[min(96vw,34rem)] overflow-y-auto sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>Share this conversation</SheetTitle>
          <SheetDescription>Check a teammate’s access and review exactly what they’ll see. Future replies stay private.</SheetDescription>
        </SheetHeader>
        {open && <ShareForm key={thread} thread={thread} messages={messages} pending={pending} />}
      </SheetContent>
    </Sheet>
  );
}

function restriction(issue) {
  const source = [issue.source, issue.schema, issue.table, issue.column].filter(Boolean).join(".");
  switch (issue.kind) {
    case "source": return `This reply uses data from ${source}, which this teammate can’t access.`;
    case "table": return `This teammate can’t read the table ${source}.`;
    case "column": return `This reply uses a field this teammate can’t see (${source}).`;
    case "rule": return `The read rules for ${source} don’t cover the same data for this teammate.`;
    case "private": return "This reply used private context or an operation that can’t be shared.";
    default: return "We couldn’t verify all the data or conversation history used in this reply.";
  }
}

function AccessBoundary({ plan, replies, label }) {
  const total = plan.through / 2;
  const count = plan.readable_through / 2;
  const first = plan.steps[count];
  const all = count === total;
  const bySeq = new Map(replies.map((reply) => [reply.seq, reply.content]));
  return (
    <section className="space-y-3">
      <div role="status" className="space-y-2">
        <h3 className="break-words text-base font-semibold">
          {all ? `${label} can read ${total === 1 ? "this reply" : "all " + total + " replies"}`
            : count ? `${label} can read through reply ${count} of ${total}`
              : `${label} can’t read the first reply with current access`}
        </h3>
        <div className="flex h-1.5 gap-1 overflow-hidden rounded-full" aria-hidden="true">
          {total <= 32 ? Array.from({ length: total }, (_, i) => (
            <span key={i} className={i < count ? "flex-1 rounded-full bg-success" : "flex-1 rounded-full bg-warning/60"} />
          )) : <>
            {count > 0 && <span className="bg-success" style={{ flex: count }} />}
            {!all && <span className="bg-warning/60" style={{ flex: total - count }} />}
          </>}
        </div>
        {all ? <p>All the data used through this reply is within their access.</p> : first?.issue && <p className="break-words leading-relaxed">
          <strong>Reply {count + 1}. </strong>{restriction(first.issue)}
          {count + 1 < total && " Later replies may reveal details from this answer."}
        </p>}
        {plan.stop && <p className="text-sm text-muted-foreground">{plan.stop === "protected"
          ? "Your organization requires normal access to this data. You can’t approve an exception."
          : `Sharing stops before reply ${plan.steps.at(-1).through / 2}. This part can’t be included in a summary or shared by approval.`}</p>}
      </div>
      <details className="group">
        <summary className="flex cursor-pointer list-none items-center gap-1 text-sm font-medium"><ChevronRight className="size-4 group-open:rotate-90" aria-hidden />Check each reply</summary>
        <ol className="mt-2 divide-y">
          {plan.steps.map(({ through, sources, issue }) => {
            const allowed = through <= plan.readable_through;
            return <li key={through} className="flex items-start gap-2 py-2">
              {allowed ? <Check className="mt-1 size-4 shrink-0 text-success" aria-hidden /> : <LockKeyhole className="mt-1 size-4 shrink-0 text-warning" aria-hidden />}
              <div className="min-w-0 space-y-1">
                <p className="line-clamp-2 break-words font-medium">Reply {through / 2} · {allowed ? "Accessible" : issue ? "Restricted" : "Uses earlier context"}</p>
                {bySeq.has(through) && <p className="line-clamp-2 break-words text-muted-foreground">{bySeq.get(through)}</p>}
                <p className="break-words text-xs">{issue ? restriction(issue) : sources?.length ? sources.join(", ") : "No new data query"}</p>
              </div>
            </li>;
          })}
        </ol>
      </details>
    </section>
  );
}

function description(r) {
  if (r.mode === "summary") return r.readable_through ? `through reply ${r.readable_through / 2} + summary` : "summary only";
  return `through reply ${r.through / 2}${r.mode === "full" ? " by approval" : ""}`;
}

function Audience({ audience, busy, latest, pending, onReview, onRemove }) {
  const { accountId } = useOperatorIdentity();
  return <>
    {audience.recipients?.length > 0 && <section className="space-y-4 border-t pt-4">
      <h3 className="font-semibold">People with a link</h3>
      {audience.recipients.map((r) => {
        const path = "/user/agent?" + new URLSearchParams({ shared: audience.thread, grant: r.grant });
        const link = new URL(accountPage(accountId, path), window.location.origin).href;
        return <div key={r.grant} className="space-y-1">
          <div className="flex items-center justify-between gap-2">
            <span className="min-w-0 break-words">{r.label} · {description(r)}</span>
            {!busy && !r.needs_review && <CopyButton label={"Copy link for " + r.label} text={link} />}
          </div>
          {r.needs_review && <p className="text-xs text-warning">Access settings changed. Review this link again.</p>}
          <div className="flex flex-wrap gap-1">
            <Button variant="outline" size="sm" disabled={busy || pending || !latest} onClick={() => onReview(r)}>
              {latest > r.through ? "Share latest replies" : "Review access"}
            </Button>
            <Button variant="ghost" size="sm" disabled={busy} onClick={() => onRemove(r)}>Remove access</Button>
          </div>
        </div>;
      })}
    </section>}
    {audience.history?.length > 0 && <details className="border-t pt-4">
      <summary className="cursor-pointer font-medium">Sharing history</summary>
      <ol className="mt-3 space-y-2">
        {audience.history.slice().reverse().map((event, i) => <li key={i} className="break-words text-sm">
          {event.action === "revoke" ? "Removed access for" : event.action === "replace" ? "Updated access for" : "Shared with"} {event.label} · {description(event)}
          <div className="text-xs text-muted-foreground">{new Date(event.at).toLocaleString()}</div>
        </li>)}
      </ol>
    </details>}
  </>;
}

function ShareForm({ thread, messages, pending }) {
  const identity = operatorIdentityKey(useOperatorIdentity());
  const audienceRead = useQuery({
    queryKey: ["thread-shares", identity, thread],
    queryFn: ({ signal }) => threadShares(thread, undefined, signal),
    gcTime: 0,
    refetchOnMount: "always",
    refetchOnWindowFocus: "always",
  });
  const audience = audienceRead.data;
  const replies = messages.filter((m) => m.threadID === thread && m.role === "assistant" && m.seq);
  const latest = replies.at(-1)?.seq || 0;
  const [selected, setSelected] = React.useState(0);
  const [recipient, setRecipient] = React.useState("");
  const [plan, setPlan] = React.useState(null);
  const [mode, setMode] = React.useState("");
  const [summary, setSummary] = React.useState("");
  const [checkedSummary, setCheckedSummary] = React.useState("");
  const [instruction, setInstruction] = React.useState("");
  const [preview, setPreview] = React.useState(null);
  const [approved, setApproved] = React.useState(false);
  const [busy, setBusy] = React.useState("");
  const [error, setError] = React.useState("");
  const [notice, setNotice] = React.useState("");
  const form = React.useRef(null);
  const through = selected || latest;
  const label = audience?.recipients?.find((r) => r.member === plan?.member)?.label || recipient.trim();
  const summaryMode = mode === "summary";
  const reviewStatus = summary && (summary === checkedSummary
    ? "AI checked this draft. It can still miss a disclosure. Read it alongside the earlier replies and check what this person could work out."
    : "AI hasn’t checked this wording. Check what it reveals alongside the earlier replies and verify the next steps.");
  const summaryTooLong = new TextEncoder().encode(summary).length > 6000;

  React.useEffect(() => {
    // Return to the heading after leaving a long draft or a per-reply list.
    const panel = form.current?.closest('[role="dialog"]');
    if (panel) panel.scrollTop = 0;
  }, [plan, preview, error]);

  function resetPlan() {
    setPlan(null);
    setMode("");
    setPreview(null);
    setApproved(false);
    setSummary("");
    setCheckedSummary("");
    setInstruction("");
    setError("");
    setNotice("");
  }

  async function change(action, row) {
    setBusy(action);
    setError("");
    setNotice("");
    const request = { action, version: audience.version };
    if (action === "revoke") {
      request.grant = row.grant;
    } else if (action === "analyze") {
      request.recipient = row?.member || recipient.trim();
      request.through = row ? latest : through;
    } else if (action === "share") {
      Object.assign(request, preview.request, { action, preview: preview.preview, approved });
    } else {
      request.recipient = recipient.trim();
      request.member = plan.member;
      request.through = mode === "prefix" ? plan.readable_through : plan.through;
      request.mode = mode;
      if (mode !== "prefix") request.analysis = plan.analysis;
      if (summaryMode) request.summary = summary;
      if (action === "draft") request.instruction = instruction;
    }
    try {
      const result = await threadShares(thread, request);
      if (action === "analyze") {
        resetPlan();
        setRecipient(request.recipient);
        setSelected(result.through);
        setPlan(result);
        setMode(result.readable_through ? "prefix" : "");
      } else if (action === "draft") {
        setSummary(result.summary);
        setCheckedSummary(result.summary);
        setInstruction("");
      } else if (action === "preview") {
        setPreview({ ...result, request });
        setApproved(false);
      } else {
        resetPlan();
        setRecipient("");
        setSelected(0);
        await audienceRead.refetch();
        setNotice(action === "revoke" ? "Access removed." : "Conversation shared. You can copy the recipient’s link below.");
      }
    } catch (err) {
      if (err.status === 409 || err.status === 404 || (action === "share" && err.status === 422)) {
        resetPlan();
        await audienceRead.refetch();
      }
      setError(err.message);
    } finally {
      setBusy("");
    }
  }

  function option(value, title, detail) {
    return <label className="flex cursor-pointer items-start gap-3 rounded-xl border border-transparent px-3 py-2.5 has-[:checked]:border-border has-[:checked]:bg-muted/50">
      <input type="radio" className="mt-1 size-4 shrink-0 accent-foreground" name="share-access" value={value} checked={mode === value} onChange={() => { setMode(value); setError(""); }} />
      <span><span className="block font-medium">{title}</span><span className="block pt-0.5 text-xs leading-relaxed text-muted-foreground">{detail}</span></span>
    </label>;
  }

  return (
    <div ref={form} className="mt-5 min-w-0 space-y-5 pb-6 text-sm">
      {(error || audienceRead.error) && <p role="alert" className="text-destructive">{error || audienceRead.error.message}</p>}
      {notice && <p role="status">{notice}</p>}
      {audienceRead.isPending && !error && <p role="status">Loading access…</p>}
      {audience && !plan && <>
        <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); void change("analyze"); }}>
          <label className="block space-y-2"><span>Teammate’s email or membership ID</span>
            <Input required disabled={!!busy} value={recipient} onChange={(e) => setRecipient(e.target.value)} />
          </label>
          <label className="block space-y-2"><span>Include messages through</span>
            <Select value={through} disabled={!!busy} onChange={(e) => setSelected(Number(e.target.value))}>
              {replies.map((m) => <option key={m.seq} value={m.seq}>Reply {m.seq / 2} · {m.content?.slice(0, 64)}</option>)}
            </Select>
          </label>
          {!latest && <p role="status">Wait for a saved reply before sharing.</p>}
          <Button type="submit" disabled={!!busy || pending || !through || !recipient.trim()}>{busy === "analyze" ? "Checking access…" : "Check access"}</Button>
        </form>
        <Audience audience={{ ...audience, thread }} busy={!!busy || audienceRead.isFetching} latest={latest} pending={pending} onReview={(row) => change("analyze", row)} onRemove={(row) => change("revoke", row)} />
      </>}
      {plan && !preview && <>
        <AccessBoundary plan={plan} label={label} replies={replies} />
        {(plan.readable_through > 0 || plan.can_release) && <fieldset className="min-w-0 space-y-1" disabled={!!busy}>
          <legend className="mb-2 font-semibold">What should they see?</legend>
          {plan.readable_through > 0 && option("prefix",
            plan.readable_through === plan.through ? "Share all selected replies" : "Share through reply " + plan.readable_through / 2,
            "Only include questions and answers within their current access.")}
          {plan.can_release && <>
            {option("summary", plan.readable_through ? "Add a summary of the remaining replies" : "Share a summary only",
              "Review the summary before sharing. The restricted messages stay private.")}
            {option("full", plan.readable_through ? "Explicitly include the remaining replies" : "Explicitly share all selected replies",
              "They’ll see the full text, including restricted details. Their data permissions stay the same.")}
          </>}
        </fieldset>}
        {summaryMode && <div className="space-y-3">
          <label className="block space-y-1"><span className="break-words">Summary for {label}</span>
            <Textarea rows={5} maxLength={6000} disabled={!!busy} placeholder="Write your own summary or draft one with AI." value={summary} onChange={(e) => setSummary(e.target.value)} />
          </label>
          {summaryTooLong && <p role="alert">Shorten the summary to 6,000 bytes or less.</p>}
          <Input aria-label="Editing instructions" maxLength={300} disabled={!!busy} placeholder="Just include the recommendation…" value={instruction} onChange={(e) => setInstruction(e.target.value)} />
          <Button variant="outline" size="sm" disabled={!!busy || summaryTooLong || pending} onClick={() => change("draft")}>
            <Sparkles aria-hidden />{busy === "draft" ? "Drafting and checking…" : summary ? "Revise with AI" : "Draft with AI"}
          </Button>
          <p className="text-xs leading-relaxed text-muted-foreground">AI drafts next steps from the restricted replies, access reasons and your edits. An independent reviewer uses the original conversation to check for disclosures and missing work.</p>
          {reviewStatus && <p role="status" className="text-sm">{reviewStatus}</p>}
        </div>}
        <div className="flex flex-wrap justify-between gap-2 border-t pt-4">
          <Button variant="outline" disabled={!!busy} onClick={resetPlan}>Back</Button>
          {mode && <Button disabled={!!busy || pending || (summaryMode && (!summary.trim() || summaryTooLong))} onClick={() => change("preview")}>Preview as recipient</Button>}
        </div>
      </>}
      {preview && <section className="space-y-4">
        <h3 className="break-words font-semibold">Review what {label} will see</h3>
        <p className="text-muted-foreground">Check your questions for private details too. Only the text below will be shared.</p>
        {preview.mode === "summary" && <p className="text-sm">{reviewStatus}</p>}
        <div className="max-h-[48vh] overflow-y-auto rounded-lg border p-4"><Transcript messages={preview.messages} summary={preview.summary} /></div>
        {preview.mode && <label className="flex cursor-pointer items-start gap-3 rounded-xl bg-warning/10 p-3">
          <input type="checkbox" className="mt-1 size-4 shrink-0" checked={approved} disabled={!!busy} onChange={(e) => setApproved(e.target.checked)} />
          <span className="min-w-0 break-words">I approve sharing {preview.mode === "summary" ? "this summary" : "the full text, including restricted details,"} with {label} outside their normal data access.</span>
        </label>}
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" disabled={!!busy} onClick={() => { setPreview(null); setApproved(false); setError(""); }}>Back</Button>
          <Button disabled={!!busy || pending || (!!preview.mode && !approved)} onClick={() => change("share")}>
            {preview.mode === "summary" ? "Share with summary" : preview.mode === "full" ? "Share full text" : "Confirm share"}
          </Button>
        </div>
      </section>}
    </div>
  );
}
