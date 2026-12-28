import React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, Eye, Users } from "@/components/icons";

import { Button } from "../components/ui/button";
import { changePersonalMetric, listPersonalMetrics } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

// Only IDs travel with a chat response. Fetch the current suggestions as the
// reader, including when a tab reopens an older conversation.
export function ChatMetricSuggestions({ ids }) {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const query = useQuery({
    queryKey: ["personal-metrics", identityKey],
    queryFn: listPersonalMetrics,
    retry: false,
    staleTime: 0,
  });
  if (query.error) return <p role="alert" className="text-sm text-muted-foreground">Couldn't load suggestions. Check Memory for the latest definitions.</p>;
  const items = (query.data?.suggestions || []).filter((item) => ids.includes(item.id));
  return (
    <div className="rounded-xl border border-border bg-raised/50 px-4 py-3">
      <MetricSuggestions key={identityKey} items={items} writable={query.data?.writable} query={query} />
    </div>
  );
}

export function MetricSuggestions({ items, writable, query }) {
  const { isFetching: loading, dataUpdatedAt } = query;
  const [previews, setPreviews] = React.useState({});
  const decision = useMutation({
    // The same suggestion can produce different results after a permissions
    // refresh. Bind previews to the list visible when the user clicked.
    mutationFn: async ({ action, id, version }) => {
      const result = await changePersonalMetric({ action, id });
      if (action === "preview") return { result, version };
      const updated = await query.refetch();
      return { result, version: updated.dataUpdatedAt };
    },
    onMutate: ({ id }) => setPreviews((prev) => ({ ...prev, [id]: undefined })),
    onSuccess: ({ result, version }, { action, id }) => {
      if (action === "preview") setPreviews((prev) => ({ ...prev, [id]: { value: result.preview, version } }));
    },
    onError: () => query.refetch(),
  });
  const act = (action, id) => decision.mutate({ action, id, version: dataUpdatedAt });
  const result = !loading && decision.data?.version === dataUpdatedAt ? decision.data?.result : null;
  const adopted = result?.adopted && query.data?.metrics?.some((m) => m.id === result.id && m.calculation);
  return (
    <div className="grid min-w-0 gap-2 text-sm">
      {decision.error && <p role="alert" className="text-destructive">{decision.error.message}</p>}
      {adopted && <p role="status" className="text-success">Saved for your chats. {result.name} is {result.value}. You can undo this in Memory.</p>}
      {result?.dismissed && <p role="status" className="text-muted-foreground">Suggestion dismissed for you.</p>}
      {loading ? <p role="status" className="text-muted-foreground">Checking suggestions…</p> : items.length ? (
        <ul className="grid min-w-0 divide-y divide-border">
          {items.map((item) => {
            const pending = decision.isPending && decision.variables.id === item.id;
            return (
              <li key={item.id} className="grid min-w-0 gap-2 py-4 first:pt-1 last:pb-0">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <h3 className="break-words font-medium text-heading">{item.name}</h3>
                  <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                    <Users aria-hidden="true" className="size-3.5" />{item.team} · {item.contributors} contributors
                  </span>
                </div>
                <code className="break-all rounded-lg bg-muted/60 px-3 py-2 text-xs leading-5">{item.calculation}</code>
                {previews[item.id]?.version === dataUpdatedAt && <p role="status">Your preview is <strong className="tabular-nums">{previews[item.id].value}</strong></p>}
                <div className="flex flex-wrap items-center gap-1.5">
                  {writable && <Button size="sm" disabled={decision.isPending} onClick={() => act("adopt", item.id)}><Check aria-hidden="true" />Adopt</Button>}
                  <Button size="sm" variant="secondary" disabled={decision.isPending} onClick={() => act("preview", item.id)}>
                    <Eye aria-hidden="true" />{pending && decision.variables.action === "preview" ? "Calculating…" : "Preview value"}
                  </Button>
                  {writable && <Button size="sm" variant="ghost" disabled={decision.isPending} onClick={() => act("dismiss", item.id)}>Dismiss</Button>}
                </div>
              </li>
            );
          })}
        </ul>
      ) : !adopted && !result?.dismissed && !decision.error && (
        <p className="text-muted-foreground">No suggestions available right now.</p>
      )}
    </div>
  );
}

export function MetricSharing({ item, teams, threshold, busy, onChange }) {
  const [choosing, setChoosing] = React.useState(false);
  const [selected, setSelected] = React.useState("");
  const shared = item.shared_with || [];
  const choices = teams.filter((team) => !shared.includes(team));
  const team = choices.includes(selected) ? selected : choices[0];
  if (item.adopted) return <p className="text-xs text-muted-foreground">Adopted for your chats. This copy doesn't add to the contributor count.</p>;
  if (!shared.length && (!team || !item.calculation)) return null;
  return (
    <div className="grid gap-1.5 text-sm">
      {shared.map((name) => (
        <div className="flex flex-wrap items-center gap-2" key={name}>
          <span className="inline-flex items-center gap-1.5 text-muted-foreground"><Users aria-hidden="true" className="size-3.5" />Contributed to {name}</span>
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => onChange({ action: "withdraw", team: name, id: item.id })}>Withdraw</Button>
        </div>
      ))}
      {team && item.calculation && (choosing ? (
        <div className="grid gap-3 rounded-xl border border-border p-3">
          <label className="grid gap-1.5 font-medium">Team
            <select className="w-full rounded-md border border-border bg-background px-2 py-1.5 font-normal" disabled={busy} value={team} onChange={(e) => setSelected(e.target.value)}>
              {choices.map((name) => <option key={name}>{name}</option>)}
            </select>
          </label>
          <p className="text-xs leading-5 text-muted-foreground">After {threshold} people independently contribute this rule, eligible teammates can see its name, formula, filter values and contributor count. The suggestion hides your name, conversation and results. Editing the rule ends this contribution.</p>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" disabled={busy} onClick={() => {
              setChoosing(false);
              onChange({ action: "share", team, id: item.id });
            }}>Contribute to {team}</Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setChoosing(false)}>Cancel</Button>
          </div>
        </div>
      ) : (
        <Button size="sm" variant="ghost" className="justify-self-start" disabled={busy} onClick={() => setChoosing(true)}>
          <Users aria-hidden="true" />Contribute to a team
        </Button>
      ))}
    </div>
  );
}
