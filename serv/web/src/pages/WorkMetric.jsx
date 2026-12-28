import React from "react";
import { useQuery } from "@tanstack/react-query";
import { Calculator, ChevronDown } from "@/components/icons";
import { Link } from "react-router-dom";
import { Button } from "../components/ui/button";
import { useConsole } from "../components/Layout/console-context";
import { workspaceServes } from "../app/workspaces";
import { getWorkMetric, listPersonalMetrics } from "../services/agent";
import { parseJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { useDecision } from "./Reviews";

const note = "text-xs leading-5 text-muted-foreground";
const reasons = {
  changed: "The published calculation changed. Check the new formula before using it.",
  work_changed: "This work changed. Confirm which calculation it should use now.",
  check_failed: "The last check failed. Check access and data, then try the definition again.",
  unavailable: "The definition has been withdrawn or is unavailable with your current access.",
};

function label(d) {
  return d.name + " · " + (d.team ? d.team + " team" : "Organization");
}

// Load the owner-only row on demand, including for a job with no link yet.
export function WorkMetric({ task, watch, reviews }) {
  const { bootstrap } = useConsole();
  const identity = operatorIdentityKey(useOperatorIdentity());
  const [expanded, setExpanded] = React.useState("");
  const id = task ? "binding_task_" + task.id : "binding_routine_" + watch.id;
  const key = identity + ":" + id;
  const open = expanded === key;
  const delivery = typeof watch?.delivery_json === "string" ? parseJSON(watch.delivery_json) : watch?.delivery_json;
  const eligible = workspaceServes(bootstrap, "user", "gj_review") && (task
    ? ["open", "verifying"].includes(task.status)
    : delivery?.kind === "agent" && !(delivery.agent || delivery).once);
  const query = useQuery({
    queryKey: ["reviews", identity, "work_metric", id], queryFn: () => getWorkMetric(id),
    enabled: eligible && open, retry: false, gcTime: 0, refetchOnWindowFocus: "always",
  });
  if (!eligible) return null;
  const issue = reviews?.some((row) => row.id === id);
  return <div className="grid min-w-0 gap-2 whitespace-normal text-sm font-normal [overflow-wrap:anywhere]">
    <Button size="sm" type="button" variant="ghost" aria-expanded={open}
      className="justify-self-start" onClick={() => setExpanded(open ? "" : key)}>
      <Calculator aria-hidden="true" />{issue ? "Review definition" : "Published definition"}
      <ChevronDown className={open ? "rotate-180" : ""} aria-hidden="true" />
    </Button>
    {open && <div className="grid min-w-0 gap-2 rounded-lg border border-border p-3">
      {query.error ? <p role="alert">Couldn’t load this definition.</p> :
        query.isLoading ? <p role="status" className={note}>Loading…</p> :
        query.data ? <WorkMetricForm key={key + query.data.version} row={query.data} /> :
        <p className={note}>Only an eligible owner can manage this definition.</p>}
    </div>}
  </div>;
}

export function WorkMetricForm({ row, inbox = false }) {
  const identity = operatorIdentityKey(useOperatorIdentity());
  const decision = useDecision(row);
  const [choice, setChoice] = React.useState("");
  const [removing, setRemoving] = React.useState(false);
  const { task_id: task, watch_id: watch, current } = row.detail;
  const canBind = row.actions.includes("bind_metric");
  const options = useQuery({
    queryKey: ["personal-metrics", identity], queryFn: listPersonalMetrics,
    enabled: canBind, retry: false, gcTime: 0, refetchOnWindowFocus: "always",
  });
  const choices = canBind && !options.error
    ? [...(options.data?.team_defaults || []), ...(options.data?.organization_defaults || [])] : [];
  const selected = choices.find((d) => d.id === choice);
  const busy = decision.isPending;
  return <div className="grid min-w-0 gap-2 [overflow-wrap:anywhere]">
    {inbox && <div>
      <p className={note}>{watch ? "Routine" : "Task"} · Definition needs review</p>
      <h3 className="font-medium text-heading">{row.title}</h3>
    </div>}
    {reasons[row.status] && <p role="status">{reasons[row.status]}</p>}
    {row.status === "active" && !current && <p className={note}>
      The routine can use its linked calculation. Your current access doesn’t let you view the formula.
    </p>}
    {current && <div>
      <p className={note}>{row.status === "active" ? "In use" : "Currently published"} · {label(current)}</p>
      <p>{current.calculation}</p>
    </div>}
    {removing ? <>
      <p>The next run will proceed without this definition. The published calculation stays available to others.</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" type="button" disabled={busy} variant="secondary" onClick={() => decision.mutate({ action: "unbind_metric" })}>Confirm removal</Button>
        <Button size="sm" type="button" disabled={busy} variant="ghost" onClick={() => setRemoving(false)}>Cancel</Button>
      </div>
    </> : <>
      {canBind && (options.error ? <p role="alert">Couldn’t load published definitions.</p> :
        options.isLoading ? <p className={note}>Loading definitions…</p> :
        choices.length === 0 ? <p className={note}>No published team or organization definitions are available.</p> :
        <label className="grid min-w-0 gap-1 text-xs font-medium">Published calculation
          <select className="w-full min-w-0 rounded-lg border border-border bg-background p-2 text-sm"
            disabled={busy} value={selected?.id || ""} onChange={(e) => setChoice(e.target.value)}>
            <option value="">Choose a definition</option>
            {choices.map((d) => <option value={d.id} key={d.id}>{label(d)}</option>)}
          </select>
        </label>)}
      {selected && <p className="rounded-lg bg-muted p-2 text-sm">{selected.calculation}</p>}
      <p className={note}>{watch
        ? "This routine uses its own data access. It can keep using this calculation without a live team sign-in, even if you leave the team. The watch trigger stays the same."
        : "DeepORG checks the calculation with your access before each task run. For team calculations, you’ll need to sign in to continue after a review."}</p>
      <div className="flex flex-wrap gap-2">
        {canBind && choices.length > 0 && <Button type="button" size="sm" disabled={!selected || busy || options.isFetching}
          onClick={() => decision.mutate({ action: "bind_metric", target: selected.id })}>Check and use</Button>}
        {row.actions.includes("unbind_metric") && <Button type="button" size="sm" disabled={busy} variant="ghost" onClick={() => setRemoving(true)}>Remove link</Button>}
      </div>
    </>}
    {busy && <p role="status" className={note}>Updating…</p>}
    {decision.error && <p role="alert" className="text-destructive">{decision.error.message}</p>}
    {inbox && <Link className="justify-self-start text-xs underline" to={watch ? "/user/watches?watch_id=" + encodeURIComponent(watch) : "/user/tasks?task_id=" + encodeURIComponent(task)}>
      {watch ? "Open routine" : "Open task"}
    </Link>}
  </div>;
}
