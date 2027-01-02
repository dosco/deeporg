import React from "react";
import { Link, useSearchParams } from "@/app/router";
import { ArrowRight, Bot, ChevronRight, CircleAlert, CircleCheck, ListTodo } from "@/components/icons";
import { Card } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { DataErrorState, LoadingState, PageHeader } from "@/components/ui";
import { useOperatorIdentity } from "../services/identity";
import { pulseReviewLink, usePulse } from "../services/pulse";
import { ActivityPreview, activityPath } from "./PulseActivity";
import { DecisionReason, elapsed } from "./PulseDecision";
import { PulseExplore, PulseResult } from "./PulseResults";

const reviewTitles = {
  approval: "A change needs your approval",
  scheduled_approval: "A scheduled change needs your approval",
  answer: "A question needs an answer",
  context: "A reviewer asked for more context",
  continue: "Your work is ready to continue",
  check_commit: "Check whether a change took effect",
  recovery: "A change needs a recovery decision",
};

const reasons = {
  owner: "This request is for work you own.",
  assigned: "This question was assigned to you.",
  claimed: "You claimed this review.",
  team: "Your team can answer this question. Another eligible reviewer can take it.",
  requested: "You own the original request.",
};

const number = new Intl.NumberFormat();
const time = value => new Date(value).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZoneName: "short" });

function Progress({ progress, unavailable, explore }) {
  if (!progress) return unavailable ? <p role="status" className="text-sm text-muted-foreground">Task progress couldn’t be checked.</p> : null;
  const firstDay = new Date(progress.from).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: progress.zone });
  return <Card as="section" aria-labelledby="pulse-progress" className="grid grid-cols-[auto_minmax(0,1fr)] items-start gap-x-2 gap-y-1 py-3 -outline-offset-1 outline outline-border sm:gap-x-3 sm:py-4">
    <span aria-hidden="true" className="grid size-8 place-items-center self-center rounded-md bg-muted text-muted-foreground"><ListTodo className="size-4" /></span>
    <div className="ui-action-row justify-between gap-x-2 gap-y-0">
      <h2 id="pulse-progress" className="flex-1 text-sm font-semibold leading-5 text-heading">
        Progress <span className="text-xs font-normal whitespace-nowrap text-muted-foreground">since {firstDay}</span>
      </h2>
      <Button as={Link} to={explore ? "/user/pulse?view=explore" : "/user/tasks"} variant="quiet" size="inline" className="shrink-0 text-sm">{explore ? "Explore results" : "View tasks"} <ArrowRight aria-hidden="true" /></Button>
    </div>
    <div className="col-start-2 grid gap-0.5 text-sm leading-5">
      {progress.verified > 0 ? <>
        <p className="text-heading"><strong className="font-semibold tabular-nums">{number.format(progress.verified)}</strong> {progress.verified === 1 ? "task passed its check" : "tasks passed their checks"}</p>
        {progress.unchecked > 0 && <p className="text-muted-foreground">{number.format(progress.unchecked)} closed without verification</p>}
      </> : <p className="text-heading">{progress.unchecked > 0
        ? `${number.format(progress.unchecked)} ${progress.unchecked === 1 ? "task" : "tasks"} closed without verification`
        : "No tasks closed this week."}</p>}
    </div>
  </Card>;
}

function Timing({ item, showUrgency, asOf }) {
  const age = elapsed(item.requested_at, asOf);
  const urgent = showUrgency && item.urgent;
  if (!age && !urgent && !item.deadline && !item.expires_at) return null;
  return <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[0.8125rem] leading-5 text-muted-foreground">
    {age && <time dateTime={item.requested_at} title={time(item.requested_at)}>Requested {age} ago</time>}
    {urgent && <Badge variant="warning">Needs attention now</Badge>}
    {item.deadline && <span>Work deadline <time dateTime={item.deadline} className="whitespace-nowrap">{time(item.deadline)}</time></span>}
    {item.expires_at && <span>Review expires <time dateTime={item.expires_at} className="whitespace-nowrap">{time(item.expires_at)}</time></span>}
  </div>;
}

function Attention({ item, account, asOf }) {
  return <Card as="section" aria-labelledby="pulse-attention" data-urgent={item.urgent || undefined}
    className="flex items-start gap-2 bg-[color-mix(in_srgb,var(--warning)_8%,var(--card))] -outline-offset-1 outline outline-warning/60 sm:gap-3 data-[urgent=true]:outline-warning">
    <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-md bg-warning text-card"><CircleAlert className="size-[18px]" /></span>
    <div className="grid min-w-0 flex-1 gap-3">
      <div className="grid gap-1">
        <p className="text-xs font-semibold leading-4 text-warning">{item.urgent ? "Needs attention now" : "Needs your attention"}</p>
        <h2 id="pulse-attention" className="text-base font-semibold leading-snug tracking-tight text-heading sm:text-lg">{reviewTitles[item.kind] || reviewTitles.approval}</h2>
        <DecisionReason item={item} />
        <Timing item={item} asOf={asOf} />
      </div>
      <div className="ui-action-row items-start gap-1.5">
        <Button as={Link} to={pulseReviewLink(item.id, account, false)} variant="outline" size="sm"
          className="border-warning/45 bg-warning/10 text-heading hover:border-warning hover:bg-warning/15">
          Review in Inbox <ArrowRight aria-hidden="true" className="max-[22rem]:hidden" />
        </Button>
        <details className="group min-w-0 flex-[1_1_5.625rem] text-sm text-muted-foreground">
          <Button as="summary" variant="ghost" size="sm" className="list-none gap-1 px-1.5 whitespace-nowrap text-muted-foreground [&::-webkit-details-marker]:hidden">
            <ChevronRight aria-hidden="true" className="group-open:rotate-90" /> Why me?
          </Button>
          <p className="mt-1 max-w-md px-1.5 leading-5">{reasons[item.why]}</p>
        </details>
      </div>
    </div>
  </Card>;
}

function Queue({ data, account, after, setParams }) {
  return <Card as="section" aria-labelledby="pulse-queue" className="grid gap-3">
    <h2 id="pulse-queue" className="font-display text-xl text-heading">Decisions for you</h2>
    {data.cursor_changed && <p role="status" className="text-sm text-muted-foreground">The queue changed. Showing the first page.</p>}
    {data.items?.length > 0 ? <ul className="ui-list">
      {data.items.map(item => <li key={item.id} className="flex flex-wrap items-start justify-between gap-3">
        <div className="grid min-w-0 gap-1">
          <p className="font-medium text-heading">{reviewTitles[item.kind] || "A decision is waiting"}</p>
          <DecisionReason item={item} />
          <Timing item={item} asOf={data.as_of} showUrgency />
        </div>
        <Button as={Link} to={pulseReviewLink(item.id, account, true, data.cursor_changed ? null : after)} variant="outline" size="sm">Review <ArrowRight aria-hidden="true" /></Button>
      </li>)}
    </ul> : !data.partial && <p className="text-sm text-muted-foreground">No tracked reviews are waiting for you.</p>}
    {data.next && <div><Button type="button" variant="outline" onClick={() => setParams({ view: "queue", after: data.next })}>Next page</Button></div>}
  </Card>;
}

export default function Pulse() {
  const [params, setParams] = useSearchParams();
  const queue = params.get("view") === "queue";
  const explore = params.get("view") === "explore";
  const after = params.get("after");
  const { accountId } = useOperatorIdentity();
  const result = explore && params.get("result");
  const section = params.get("section");
  const day = (section === "tasks" || section === "runs") && params.get("day");
  const enabled = !result || (params.get("account") || "") === accountId;
  const filters = explore ? "?" + new URLSearchParams({ view: "explore", ...(section && { section }), ...(day && { day }), ...(result && { result }) })
    : queue ? "?" + new URLSearchParams(after ? { view: "queue", after } : { view: "queue" }) : "";
  const query = usePulse(filters, enabled);
  const data = query.data;
  if (explore) {
    const page = Number(params.get("page")) || 1;
    const back = result ? "/user/pulse?view=explore" + (page > 1 ? "&page=" + page : "") : day ? activityPath : "/user/pulse";
    const unavailable = <p role="status">{day ? "This day is unavailable. Choose a date from the last 7 days." : "This result is unavailable in this account."}</p>;
    return <div className="ui-stack max-w-3xl">
      <PageHeader title={result ? "Decision result" : "Explore results"} eyebrow="Pulse"
        actions={<Button as={Link} to={back} variant="outline" size="sm">{result ? "Back to results" : day ? "Back to activity" : "Back to Pulse"}</Button>} />
      {!enabled ? unavailable : query.error ? <DataErrorState error={query.error} unavailableMessage="Couldn’t check results." />
        : query.isLoading || !data ? <LoadingState label="Checking results" />
        : result && data.result?.id === result ? <PulseResult key={result} result={data.result} account={accountId} />
        : !result && data.explore ? <PulseExplore data={data} page={page} account={accountId} setParams={setParams} />
        : data.partial ? <p role="status">Pulse couldn’t check these results. Try again shortly.</p> : unavailable}
    </div>;
  }
  const preview = !queue && !query.error && data?.sections?.includes("activity");
  const progress = data && <>
    <Progress progress={data.progress} unavailable={data.progress_unavailable} explore={data.sections?.length} />
    {!data.progress && data.sections?.length > 0 && <div><Button as={Link} to="/user/pulse?view=explore" variant="quiet" size="inline">Explore results <ArrowRight /></Button></div>}
  </>;
  const more = [data?.more_urgent > 0 && `${data.more_urgent} more urgent`, data?.more > 0 && `${data.more} other`].filter(Boolean).join(" · ");
  return <div className="ui-stack max-w-3xl gap-4 sm:gap-5">
    <PageHeader title="Pulse"
      actions={queue ? <Button as={Link} to="/user/pulse" variant="outline" size="sm">Back to Pulse</Button>
        : <Button as={Link} to="/user/agent" variant="outline" size="sm"><Bot aria-hidden="true" /> Open Agent</Button>} />
    {query.error ? <DataErrorState error={query.error} unavailableMessage="Couldn’t load Pulse." />
      : query.isLoading || !data ? <LoadingState label="Checking your work" />
      : <>
        {!queue && data.reviews_available && data.lead && <Attention key={data.lead.id} item={data.lead} asOf={data.as_of} account={accountId} />}
        {!queue && (preview ? <ActivityPreview fallback={progress} /> : progress)}
        {data.reviews_available && <>
          {queue ? <Queue data={data} account={accountId} after={after} setParams={setParams} />
            : !data.lead && !data.partial && <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                <CircleCheck className="size-[18px] text-teal" aria-hidden="true" /> No tracked reviews are waiting for you.
              </div>}
          {data.partial && <p role="status" className="text-sm text-muted-foreground">Pulse couldn’t check every review. More decisions may be waiting in Inbox.</p>}
          <div className="ui-action-row">
            {!queue && (more || (data.partial && data.lead)) && <Button as={Link} to="/user/pulse?view=queue" variant="outline" size="sm">View decisions {more && <span className="text-muted-foreground">{more}</span>}</Button>}
            <Button as={Link} to="/user/inbox" variant="quiet" size="inline" className="text-sm">Open Inbox <ArrowRight aria-hidden="true" /></Button>
            <span className="text-xs text-muted-foreground"><time dateTime={data.as_of}>Checked {time(data.as_of)}</time></span>
          </div>
        </>}
        {!data.reviews_available && !data.progress && !data.progress_unavailable && !data.sections?.length && <p role="status" className="text-sm text-muted-foreground">Pulse is unavailable for your current access.</p>}
      </>}
  </div>;
}
