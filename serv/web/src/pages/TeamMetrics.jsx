import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { BadgeCheck, Eye, RefreshCw, Users } from "@/components/icons";

import { Panel } from "../components/ui";
import { Button } from "../components/ui/button";
import { changePersonalMetric, listPersonalMetrics } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

function Formula({ children }) {
  return <code className="block break-all rounded-lg bg-muted/60 px-3 py-2 text-xs leading-5">{children}</code>;
}

function TeamLabel({ team }) {
  return <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"><Users aria-hidden="true" className="size-3.5" />{team}</span>;
}

function dateLabel(value) {
  return new Date(value).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
}

// Old threads carry revision references. Recheck access and the active
// revision before offering a one-turn choice, including after a reload.
export function ChatTeamChoices({ choices, onChoose }) {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const query = useQuery({ queryKey: ["personal-metrics", identityKey], queryFn: listPersonalMetrics, staleTime: 0, retry: false });
  if (query.isFetching) return <p role="status">Checking team definitions…</p>;
  const options = (query.data?.team_defaults || []).filter((d) => choices.some((c) => c.revision === d.id && c.team === d.team));
  if (query.error || options.length !== choices.length) {
    return <p role="status" className="text-sm text-muted-foreground">The available definitions changed. Ask the question again.</p>;
  }
  return (
    <ul className="grid min-w-0 divide-y divide-border rounded-xl border border-border bg-raised/50 px-4">
      {options.map((d) => (
        <li key={d.id} className="flex flex-wrap items-center gap-3 py-3">
          <Button size="sm" variant="secondary" onClick={() => onChoose(d.team, d.id)}>Use {d.team}</Button>
          <code className="min-w-44 flex-1 break-all text-xs leading-5">{d.calculation}</code>
        </li>
      ))}
    </ul>
  );
}

const receipts = {
  endorse: "Endorsed. Review the calculation before publishing.",
  publish: "The new default is live in team members’ chats.",
  cancel_endorsement: "Endorsement cancelled.",
  rollback: "The previous calculation is live again.",
  unpublish: "Team default removed. Personal definitions are unchanged.",
};

export function Review({ review, act, busy, preview, queueOnly }) {
  const { name, team, pending, current, previous, candidates, version } = review;
  const [confirm, setConfirm] = React.useState("");
  const send = (action, id) => act({ action, team, id, version });
  const options = pending ? (candidates || []).filter((c) => c.id === pending.suggestion_id) : candidates || [];
  return (
    <li className="grid min-w-0 gap-3 py-4 first:pt-0 last:pb-0">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-medium text-heading">{name}</h3>
        <TeamLabel team={team} />
        {pending && <span className="ml-auto inline-flex items-center gap-1 text-xs font-medium text-success"><BadgeCheck aria-hidden="true" className="size-4" />Endorsed {dateLabel(pending.endorsed_at)}</span>}
      </div>
      {current && <div className="grid gap-1.5">
        <span className="text-xs text-muted-foreground">Current default</span>
        {current.calculation ? <Formula>{current.calculation}</Formula> : <p>The current calculation is unavailable.</p>}
      </div>}
      {options.map((item) => (
        <div key={item.id} className="grid gap-2">
          <span className="text-xs text-muted-foreground">{pending ? "Endorsed calculation" : "Suggested calculation"} · {item.contributors} contributors</span>
          <Formula>{item.calculation}</Formula>
          {preview?.id === item.id && <p role="status">Your preview is <strong className="tabular-nums">{preview.value}</strong></p>}
          {pending && <p className="text-xs leading-5 text-muted-foreground">Publishing {current ? "replaces this default" : "sets the default"} for {team}. Personal definitions still take precedence.</p>}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" disabled={busy} onClick={() => pending ? send("publish", pending.id) : send("endorse", item.id)}>
              <BadgeCheck aria-hidden="true" />{pending ? "Publish for " + team : "Endorse"}
            </Button>
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => send("preview_review", item.id)}><Eye aria-hidden="true" />Preview value</Button>
          </div>
        </div>
      ))}
      {pending && !options.length && <p className="text-muted-foreground">This proposal is no longer eligible. Cancel the endorsement to review other suggestions.</p>}
      {pending ? (
        <Button size="sm" className="justify-self-start" variant="ghost" disabled={busy} onClick={() => send("cancel_endorsement", pending.id)}>Cancel endorsement</Button>
      ) : confirm ? (
        <div className="grid gap-2 rounded-xl border border-border p-3">
          {confirm === "rollback" ? <>
            <p>Restore this calculation for {team}?</p><Formula>{previous.calculation}</Formula>
          </> : <p>Remove this default for {team}? Personal copies will keep working.</p>}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant={confirm === "unpublish" ? "destructive" : "default"} disabled={busy} onClick={() => send(confirm, confirm === "rollback" ? previous.id : current.id)}>
              {confirm === "rollback" ? "Confirm restore" : "Confirm unpublish"}
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setConfirm("")}>Cancel</Button>
          </div>
        </div>
      ) : !queueOnly && (current || previous) && (
        <div className="flex flex-wrap gap-2">
          {previous && <Button size="sm" variant="secondary" disabled={busy} onClick={() => setConfirm("rollback")}>Restore previous default</Button>}
          {current && <Button size="sm" variant="ghost" disabled={busy} onClick={() => setConfirm("unpublish")}>Unpublish</Button>}
        </div>
      )}
    </li>
  );
}

export function TeamMetrics({ query, disabled }) {
  const client = useQueryClient();
  const { organization_defaults: organization = [], team_defaults: defaults = [], publishing_teams: teams = [], reviews = [] } = query.data || {};
  const decision = useMutation({
    mutationFn: changePersonalMetric,
    onMutate: () => query.dataUpdatedAt,
    onSuccess: async (data) => {
      if (data.action) await client.invalidateQueries({ queryKey: ["reviews"] });
      if (data.action || (data.verdict && data.verdict !== "passed")) await query.refetch();
    },
    onError: () => query.refetch(),
  });
  const busy = disabled || decision.isPending || query.isFetching;
  const result = decision.data;
  const fresh = !query.isFetching && decision.context === query.dataUpdatedAt;
  const preview = fresh && result?.preview ? { id: decision.variables.id, value: result.preview } : null;
  return (
    <>
      {organization.length > 0 && (
        <Panel title="Organization defaults">
          <p className="mb-4 text-sm leading-5 text-muted-foreground">DeepORG uses these calculations when you have no matching personal or team definition. Your data permissions still apply.</p>
          <ul className="divide-y divide-border text-sm">
            {organization.map((d) => (
              <li key={d.id} className="grid min-w-0 gap-2 py-4 first:pt-0 last:pb-0">
                <h3 className="font-medium text-heading">{d.name}</h3>
                <Formula>{d.calculation}</Formula>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="secondary" disabled={busy}
                    onClick={() => decision.mutate({ action: "check_organization", id: d.id })}>
                    <RefreshCw aria-hidden="true" />Check organization default
                  </Button>
                  {result?.verdict && decision.variables.id === d.id && (fresh || result.verdict !== "passed") &&
                    <span role="status" className="text-xs">{result.verdict === "passed" ? "The calculation matches." : "Couldn’t verify the organization default."}</span>}
                </div>
              </li>
            ))}
          </ul>
        </Panel>
      )}
      {defaults.length > 0 && (
        <Panel title="Team defaults">
          <p className="mb-4 text-sm leading-5 text-muted-foreground">These calculations apply in chat when you have no personal definition. Ask for a team by name to use its default for one question.</p>
          <ul className="divide-y divide-border text-sm">
            {defaults.map((d) => (
              <li key={d.id} className="grid min-w-0 gap-2 py-4 first:pt-0 last:pb-0">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <h3 className="font-medium text-heading">{d.name}</h3>
                  <TeamLabel team={d.team} />
                  <span className="text-xs text-muted-foreground">Published {dateLabel(d.published_at)}</span>
                </div>
                <Formula>{d.calculation}</Formula>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="secondary" disabled={busy} onClick={() => decision.mutate({ action: "check_default", team: d.team, id: d.id })}>
                    <RefreshCw aria-hidden="true" />Check default
                  </Button>
                  {result?.verdict && decision.variables.id === d.id && (fresh || result.verdict !== "passed") &&
                    <span role="status" className="text-xs">{result.verdict === "passed" ? "The calculation matches." : "Couldn't verify this default. Check your access and the underlying data."}</span>}
                </div>
              </li>
            ))}
          </ul>
        </Panel>
      )}
      {decision.error && <p role="alert" className="text-sm text-destructive">{decision.error.message}</p>}
      {teams.length > 0 && (
        <Panel title="Review team definitions">
          <div className="grid min-w-0 gap-4 text-sm">
            <p className="leading-5 text-muted-foreground">You can publish for {teams.join(", ")}. Endorsement checks the calculation. The team starts using it when you publish.</p>
            {result?.action && <p role="status" className="text-success">{receipts[result.action]}</p>}
            {reviews.length ? (
              <ul className="divide-y divide-border">
                {reviews.map((r) => <Review key={JSON.stringify([r.team, r.name, r.version])} review={r} busy={busy} act={decision.mutate} preview={preview} />)}
              </ul>
            ) : <p className="text-muted-foreground">No definitions to review right now.</p>}
          </div>
        </Panel>
      )}
    </>
  );
}
