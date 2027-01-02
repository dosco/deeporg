import { Card } from "@/components/ui/card";
import React from "react";
import { RuleQueue, useInboxRules } from "./DecisionMemory";
import { ReviewInbox, useReviews } from "./Reviews";
import { InboxRoutineReport } from "./RoutineTeamDelivery";
import { workspaceServes } from "../app/workspaces";
import { useConsole } from "../components/Layout/console-context";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link, useNavigate, useSearchParams } from "@/app/router";
import { ArrowUpRight, Bot, CheckCheck, CircleX, Eye, EyeOff, Hand, PenLine, ShieldCheck, TriangleAlert, Users } from "@/components/icons";

import { DataErrorState, EmptyState, LoadingState, PageHeader } from "../components/ui";
import { openAccount } from "../services/accounts";
import { fetchApproval } from "../services/agent";
import { pulseResultLink, usePulse } from "../services/pulse";
import { PulseResult } from "./PulseResults";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import {
  useInboxNotifications,
  markAllNotificationsSeen,
  markNotificationSeen,
  notificationCountKey,
  notificationsKey,
} from "../services/notifications";
import { ApprovalCard } from "@/components/ApprovalCard";
import { isOrdinaryApprovalID, resolveApprovalChatLink } from "@/lib/chat-artifacts";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Inbox lists what GraphJin needs you to know about: changes waiting for your
// approval, answers routines posted, runs that stopped. New ones arrive live
// through a scoped list stream while this page is open.
const Inbox = () => {
  const identity = useOperatorIdentity();
  const identityKey = operatorIdentityKey(identity);
  const { bootstrap } = useConsole();
  const accounts = bootstrap?.directory?.accounts;
  const unified = Boolean(bootstrap?.directory);
  const reviewAccounts = accounts?.filter((account) => account.inbox_reviews);
  const noticeAccounts = accounts?.filter((account) => account.inbox_notifications);
  const showReviews = unified ? Boolean(reviewAccounts?.length) : workspaceServes(bootstrap, "user", "gj_review");
  const showNotices = unified ? Boolean(noticeAccounts?.length) : workspaceServes(bootstrap, "user", "gj_notification");
  const canFollow = workspaceServes(bootstrap, "user", "pulse") && workspaceServes(bootstrap, "user", "gj_approval");
  const reviews = useReviews(identityKey, "", showReviews, reviewAccounts);
  const rules = useInboxRules(identityKey, showReviews, reviewAccounts);
  const hasReviews = showReviews && (reviews.data?.length > 0 || rules.data.length > 0);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const reportID = params.get("report");
  const reportAccount = params.get("report-account");
  const reportAccessible = !unified || noticeAccounts?.some((account) => account.id === reportAccount);
  const query = useInboxNotifications(bootstrap, identityKey, showNotices);
  const refresh = () => Promise.all([
    queryClient.invalidateQueries({ queryKey: notificationsKey }),
    queryClient.invalidateQueries({ queryKey: notificationCountKey }),
  ]);
  const markAll = useMutation({ mutationFn: () => unified ? Promise.all(noticeAccounts.map((account) => markAllNotificationsSeen(account.id))) : markAllNotificationsSeen(), onSettled: refresh });
  const markOne = useMutation({ mutationFn: ({ id, seen, account }) => markNotificationSeen(id, seen, account), onSuccess: refresh });

  const notifications = (showNotices && query.data?.notifications) || [];
  const unseen = showNotices ? query.data?.unseen_count ?? notifications.filter((item) => !item.seen).length : 0;

  function open(item) {
    if (!item.seen) {
      markOne.mutate({ id: item.id, seen: true, account: item.workspace_id }, {
        onSettled: () => openLink(item),
      });
      return;
    }
    openLink(item);
  }

  async function openLink(item) {
    if (!item.link) return;
    if ((item.kind === "team_routine_report" || item.kind === "scheduled_document_report") && item.workspace_id) {
      setParams({ report: item.id, "report-account": item.workspace_id });
    } else {
      const link = item.ref_kind === "approval" && isOrdinaryApprovalID(item.ref_id)
        ? await resolveApprovalChatLink(item.ref_id, item.link, item.workspace_id) : item.link;
      if (item.workspace_id && item.workspace_id !== bootstrap?.account?.id) openAccount(item.workspace_id, link);
      else navigate(link);
    }
  }

  function closeReport() {
    setParams((current) => {
      const next = new URLSearchParams(current);
      next.delete("report");
      next.delete("report-account");
      return next;
    }, { replace: true });
  }

  return (
    <div className="ui-stack max-w-3xl">
      <PageHeader
        title="Inbox"
        description={inboxSummary(unseen, notifications.length)}
        actions={unseen > 0 && (
          <Button type="button" variant="ghost" size="sm" disabled={markAll.isPending} onClick={() => markAll.mutate()}>
            <CheckCheck aria-hidden="true" />
            Mark all seen
          </Button>
        )}
      />
      {showReviews && <ReviewInbox query={reviews} />}
      {showReviews && <RuleQueue key={identityKey} query={rules} />}
      {hasReviews && notifications.length > 0 && <h2 className="font-semibold text-heading">Notifications</h2>}
      {query.isLoading ? (
        <LoadingState />
      ) : query.error ? (
        <DataErrorState error={query.error} unavailableMessage="Couldn't load your inbox." />
      ) : notifications.length === 0 ? (
        !reviews.error && !reviews.isLoading && !rules.isLoading && !rules.error && !hasReviews && <EmptyState title="Nothing here yet" message="Questions, approvals and updates from DeepORG show up here." />
      ) : (
        <ol className="grid gap-3" aria-label="Notifications">
          {notifications.map((item) => (
            <NotificationItem key={item.workspace_id + ":" + item.id} item={item} onOpen={() => open(item)}
              queued={reviews.data?.some((row) => row.id === "approval_" + item.ref_id && row.workspace_id === item.workspace_id)}
              resultAccount={canFollow && (!unified || item.workspace_id === identity.accountId) ? identity.accountId : null}
              onToggleSeen={() => markOne.mutate({ id: item.id, seen: !item.seen, account: item.workspace_id })} onDecided={refresh} />
          ))}
        </ol>
      )}
      {reportID && <InboxRoutineReport key={identityKey + ":" + reportAccount + ":" + reportID} id={reportID}
        account={reportAccount} accessible={reportAccessible} viewer={bootstrap?.identity?.user_ref || identityKey} onClose={closeReport} />}
    </div>
  );
};

function FocusedInboxReview({ id, account, from, after }) {
  const identity = useOperatorIdentity();
  const enabled = (account || "") === identity.accountId;
  const query = usePulse("?" + new URLSearchParams({ review: id }), enabled);
  const row = query.data?.review;
  const back = from === "pulse-queue"
    ? "/user/pulse?view=queue" + (enabled && after ? "&after=" + encodeURIComponent(after) : "")
    : "/user/pulse";
  let state;
  if (enabled && (query.isLoading || query.expired)) {
    state = <LoadingState label="Checking the current review" />;
  } else if (enabled && (query.error || query.data?.partial)) {
    state = <DataErrorState error={query.error || new Error("Couldn’t check this review.")} unavailableMessage="Couldn’t check this review." />;
  } else if (enabled && row?.id === id) {
    // A claim for receipt recovery can keep the proposal hash. Reset the
    // confirmation when the decision changes, even with the same hash.
    state = <ReviewInbox autoContinue={false} key={row.kind === "write" ? row.actions?.join(",") : row.kind}
      query={{ data: [{ ...row, workspace_id: account || undefined }] }} />;
  } else if (enabled && query.data?.result?.id === id) {
    state = <PulseResult key={id} result={query.data.result} account={account} inbox />;
  } else {
    state = <p role="status" className="text-sm text-muted-foreground">This review is no longer waiting for you in this account.</p>;
  }
  return <div className="ui-stack max-w-3xl">
    <PageHeader title="Inbox" description="Review from Pulse" actions={<Button as={Link} to={back} variant="outline" size="sm">Back to Pulse</Button>} />
    {state}
    <div><Button as={Link} to="/user/inbox" variant="quiet" size="inline">Open full Inbox <ArrowUpRight aria-hidden="true" /></Button></div>
  </div>;
}

// Each kind of notification keeps one icon and section colour.
const notificationLooks = {
  approval_pending: { icon: Hand, tone: "amber" },
  approval_decided: { icon: ShieldCheck, tone: "teal" },
  routine_answer: { icon: Bot, tone: "blue" },
  scheduled_document_report: { icon: Users, tone: "teal" },
  team_routine_report: { icon: Users, tone: "teal" },
  team_routine_report_issue: { icon: TriangleAlert, tone: "amber" },
  connector_issue: { icon: TriangleAlert, tone: "amber" },
  run_failed: { icon: CircleX, tone: "warm" },
  task_verify_failed: { icon: TriangleAlert, tone: "warm" },
  autonomous_write: { icon: PenLine, tone: "violet" },
};

// inboxSummary says how many are new, and never "nothing new" over a list
// that is still there.
export function inboxSummary(unseen, total) {
  if (unseen > 0) {
    return `${unseen} new`;
  }
  if (total > 0) {
    return `All read · ${total} earlier`;
  }
  return undefined;
}

export function NotificationItem({ queued, item, onOpen, onToggleSeen, onDecided, resultAccount }) {
  const waiting = !queued && item.kind === "approval_pending" && !item.seen;
  const look = notificationLooks[item.kind] || { icon: Bot, tone: "blue" };
  const Icon = look.icon;
  return (
    <Card as="li"
      data-tone={look.tone}
      className={cn(
        "relative grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2",
        item.seen && "bg-card/60 shadow-none",
      )}
    >
      <span aria-hidden="true" className={cn("ring-icon size-10 self-start", item.seen && "opacity-60")}>
        <Icon className="size-4" strokeWidth={1.75} />
        {!item.seen && <span className="absolute -right-0.5 -top-0.5 size-2.5 rounded-full bg-[var(--tone)] ring-2 ring-card" />}
      </span>
      <div className="grid min-w-0 gap-1.5">
        <div className="flex items-baseline justify-between gap-4">
          <h3 className={cn("min-w-0 text-[0.9375rem]", item.seen ? "font-medium text-muted-foreground" : "font-semibold text-foreground")}>
            {item.title}
          </h3>
          <time className="shrink-0 font-mono text-[0.6875rem] text-muted-foreground" dateTime={item.created_at} title={item.created_at}>
            {relativeTime(item.created_at)}
          </time>
        </div>
        {item.workspace_name && <p className="text-xs text-muted-foreground">{item.workspace_name}</p>}
        {item.body && (
          <p className={cn(
            "break-words text-sm leading-6 text-muted-foreground",
            item.kind === "routine_answer" ? "line-clamp-6 sm:line-clamp-3" : "line-clamp-3 whitespace-pre-wrap",
          )}>{item.body}</p>
        )}
        {waiting && <PendingApproval account={item.workspace_id} approvalID={item.ref_id} onDecided={onDecided} />}
        <div className="-ml-2 flex flex-wrap items-center gap-1 text-xs">
          {resultAccount != null && item.ref_kind === "approval" && item.ref_id && ["outcome_hit", "outcome_miss"].includes(item.kind) &&
            <Button as={Link} to={pulseResultLink("approval_" + item.ref_id, resultAccount)} variant="ghost" size="sm">View result</Button>}
          {item.link && (
            <Button type="button" variant="ghost" size="sm" onClick={onOpen}>
              <ArrowUpRight aria-hidden="true" />
              Open
            </Button>
          )}
          <Button type="button" variant="ghost" size="sm" className="text-muted-foreground" onClick={onToggleSeen}>
            {item.seen ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
            {item.seen ? "Mark unseen" : "Mark seen"}
          </Button>
          {item.delegated_by && <span className="text-muted-foreground">for {item.delegated_by}</span>}
        </div>
      </div>
    </Card>
  );
}

// PendingApproval lets a person decide a held change right from the inbox.
function PendingApproval({ approvalID, account, onDecided }) {
  const { data: row } = useQuery({
    queryKey: ["approval", approvalID, account],
    queryFn: () => fetchApproval(approvalID, account),
    enabled: Boolean(approvalID),
  });
  if (!row) {
    return null;
  }
  const approval = {
    id: row.id,
    hash: row.hash,
    origin: row.origin,
    summary: row.summary?.text || "",
    preview: row.preview || {},
    query: row.query,
    expires_at: row.expires_at,
    expect: row.expect?.text || "",
  };
  return <ApprovalCard approval={approval} account={account} onDecided={onDecided} />;
}

export function relativeTime(value, now = Date.now()) {
  const time = Date.parse(value);
  if (Number.isNaN(time)) {
    return "";
  }
  const seconds = Math.round((time - now) / 1000);
  const format = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  const units = [["day", 86400], ["hour", 3600], ["minute", 60]];
  for (const [unit, size] of units) {
    if (Math.abs(seconds) >= size) {
      return format.format(Math.round(seconds / size), unit);
    }
  }
  return "just now";
}

export default function InboxPage() {
  const [params] = useSearchParams();
  const id = params.get("review");
  const from = params.get("from");
  return id && (from === "pulse" || from === "pulse-queue")
    ? <FocusedInboxReview id={id} account={params.get("review-account")} from={from} after={params.get("after")} />
    : <Inbox />;
}
