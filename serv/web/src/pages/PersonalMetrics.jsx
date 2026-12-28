import React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Calculator, CircleCheck, Pencil, Plus, RefreshCw, TriangleAlert } from "@/components/icons";

import { DataErrorState, LoadingState, Panel } from "../components/ui";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Textarea } from "../components/ui/textarea";
import { MetricSharing, MetricSuggestions } from "./MetricSuggestions";
import { TeamMetrics } from "./TeamMetrics";
import { changePersonalMetric, listPersonalMetrics } from "../services/agent";

const examples = [
  { name: "MRR", calculation: "sum mrr_cents on subscriptions where status = active" },
  { name: "Open orders", calculation: "count orders where status = open" },
];

const checkLabels = {
  passed: "The calculation matches.",
  blocked: "Couldn't verify the data or your access.",
  selection_changed: "This question no longer selects this definition.",
  calculation_changed: "The calculation has changed.",
  answer_changed: "The answer differs from the calculation.",
  inconclusive: "The data changed during the check. Try again.",
};

function MetricEditor({ original, busy, onSave, onCancel }) {
  const [draft, setDraft] = React.useState(original);
  const name = draft.name.trim();
  const calculation = draft.calculation.trim();
  const editing = Boolean(original.id);
  return (
    <form className="grid gap-3" onSubmit={(event) => {
      event.preventDefault();
      onSave({ action: "learn", ...(editing && { id: original.id }), correction: `Define ${name} as ${calculation}` });
    }}>
      {!editing && <div className="flex flex-wrap items-center gap-1.5 text-sm text-muted-foreground">
        Try an example
        {examples.map((item) => <Button key={item.name} size="sm" variant="secondary" type="button" disabled={busy} onClick={() => setDraft(item)}>{item.name}</Button>)}
      </div>}
      <label className="grid gap-1.5 text-sm font-medium">Metric name
        <Input placeholder="Open orders" autoFocus={!editing} maxLength={64} disabled={busy || editing} value={draft.name}
          onChange={(event) => setDraft({ ...draft, name: event.target.value })} />
      </label>
      <label className="grid gap-1.5 text-sm font-medium">Calculation
        <Textarea placeholder="count orders where status = open" autoFocus={editing} maxLength={3900} rows={2}
          className="min-h-16 font-mono text-sm" disabled={busy} value={draft.calculation}
          onChange={(event) => setDraft({ ...draft, calculation: event.target.value })} />
      </label>
      <p className="text-xs leading-5 text-muted-foreground">Use a sum or count on one table. DeepORG checks the calculation on live data before saving it for your chats.</p>
      {original.shared_with?.length > 0 && <p className="text-xs text-warning">Changing this calculation withdraws your contributions to {original.shared_with.join(", ")}.</p>}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" size="sm" disabled={busy || !name || !calculation}>{busy ? "Checking…" : editing ? "Save changes" : "Save metric"}</Button>
        <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={onCancel}>Cancel</Button>
      </div>
    </form>
  );
}

export function PersonalMetrics({ identityKey }) {
  const query = useQuery({ queryKey: ["personal-metrics", identityKey], queryFn: listPersonalMetrics, retry: false, staleTime: 0 });
  const [editor, setEditor] = React.useState(null);
  const [removing, setRemoving] = React.useState("");
  const [verdicts, setVerdicts] = React.useState({});
  const mutation = useMutation({
    mutationFn: changePersonalMetric,
    onMutate: (command) => {
      if (command.action === "check") setVerdicts((prev) => ({ ...prev, [command.id]: undefined }));
    },
    onSuccess: async (result, command) => {
      if (command.action === "check") {
        if (result.verdict === "blocked") await query.refetch();
        setVerdicts((prev) => ({ ...prev, [command.id]: result.verdict }));
        return;
      }
      setEditor(null);
      setRemoving("");
      setVerdicts({});
      await query.refetch();
    },
    onError: (error) => {
      if (error.status === 403 || error.status === 409) void query.refetch();
    },
  });
  if ([401, 403, 404].includes(query.error?.status)) return null;
  if (query.error) return <DataErrorState error={query.error} unavailableMessage="Couldn't load personal metrics." />;
  const writable = query.data?.writable;
  const teams = query.data?.teams || [];
  const threshold = query.data?.threshold ?? 3;
  const busy = mutation.isPending;
  const metrics = query.data?.metrics || [];
  function openEditor(item) {
    mutation.reset();
    setRemoving("");
    setEditor(item);
  }
  return (
    <>
    <Panel title="Personal metrics" action={writable && !editor &&
      <Button size="sm" disabled={busy} onClick={() => openEditor({ name: "", calculation: "" })}><Plus aria-hidden="true" />New metric</Button>
    }>
      <div className="grid gap-3">
        {query.isLoading && <LoadingState />}
        {editor && writable ? (
          <MetricEditor original={editor} busy={busy} onSave={mutation.mutate} onCancel={() => openEditor(null)} />
        ) : query.data && (
          <p className="text-sm leading-5 text-muted-foreground">Ask for a metric by name in chat. DeepORG uses your definition and recalculates the answer with your current access.</p>
        )}
        {mutation.error && <p role="alert" className="text-sm text-destructive">{mutation.error.message}</p>}
        {mutation.data?.value && <p role="status" className="text-sm text-success">{mutation.data.unchanged ? "Already saved." : "Saved."} {mutation.data.name} is {mutation.data.value}.</p>}
        {mutation.data?.shared === false && <p role="status" className="text-sm text-muted-foreground">Contribution withdrawn. Your personal calculation is unchanged.</p>}
        {mutation.data?.undone && <p role="status" className="text-sm text-success">Definition updated.</p>}
        {!editor && metrics.length > 0 && <ul className="grid min-w-0 divide-y divide-border">
          {metrics.map((item) => {
            const checking = busy && mutation.variables?.action === "check" && mutation.variables.id === item.id;
            const verdict = item.calculation ? verdicts[item.id] : "blocked";
            const VerdictIcon = verdict === "passed" ? CircleCheck : TriangleAlert;
            return <li className="flex min-w-0 gap-3 py-4 first:pt-1 last:pb-1" key={item.id}>
              <span aria-hidden="true" data-tone="teal" className="tone-dot mt-0.5 size-8 shrink-0"><Calculator className="size-4" /></span>
              <div className="grid min-w-0 flex-1 gap-2 break-words">
                <h3 className="font-medium text-heading">{item.name}</h3>
                {item.calculation && <code className="text-xs leading-5">{item.calculation}</code>}
                {item.question && <p className="text-sm text-muted-foreground">{item.question}</p>}
                {verdict && !checking && <span role="status" className={`flex items-center gap-1.5 text-sm ${verdict === "passed" ? "text-success" : "text-warning"}`}>
                  <VerdictIcon aria-hidden="true" className="size-4" />{checkLabels[verdict] || "Check unavailable."}
                </span>}
                <div className="flex flex-wrap items-center gap-1">
                  {removing === item.id ? <>
                    <span className="mr-1 text-sm">Remove this definition?</span>
                    <Button size="sm" variant="destructive" disabled={busy} onClick={() => mutation.mutate({ action: "undo", id: item.id })}>Confirm removal</Button>
                    <Button size="sm" variant="ghost" disabled={busy} onClick={() => setRemoving("")}>Cancel</Button>
                  </> : <>
                    <Button size="sm" variant="secondary" disabled={busy} onClick={() => mutation.mutate({ action: "check", id: item.id })}>
                      <RefreshCw aria-hidden="true" className={checking ? "animate-spin" : ""} />{checking ? "Checking…" : "Run check"}
                    </Button>
                    {writable && item.calculation && <Button size="sm" variant="ghost" disabled={busy} onClick={() => openEditor(item)}><Pencil aria-hidden="true" />Edit</Button>}
                    {writable && <Button size="sm" variant="ghost" disabled={busy} onClick={() => item.can_restore ? mutation.mutate({ action: "undo", id: item.id }) : setRemoving(item.id)}>
                      {item.can_restore ? "Restore previous" : "Remove"}
                    </Button>}
                  </>}
                </div>
                {query.data?.can_share && !removing && (
                  <MetricSharing key={JSON.stringify([teams, item.shared_with, threshold])}
                    item={item} teams={teams} threshold={threshold} busy={busy} onChange={mutation.mutate} />
                )}
              </div>
            </li>;
          })}
        </ul>}
      </div>
    </Panel>
    <TeamMetrics query={query} disabled={busy || !!editor} />
    {teams.length > 0 && (
      <Panel title="Team suggestions">
        <div className="grid gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            {teams.map((team) => <span key={team} className="rounded-full bg-muted px-2.5 py-1 text-xs font-medium">{team}</span>)}
          </div>
          <p className="text-sm leading-5 text-muted-foreground">
            Suggestions appear when at least {threshold} people on a team independently contribute the same calculation. Preview values using your access. Adopting saves a personal copy.
          </p>
          <MetricSuggestions items={query.data.suggestions || []} writable={writable && !editor && !busy} query={query} />
        </div>
      </Panel>
    )}
    </>
  );
}
