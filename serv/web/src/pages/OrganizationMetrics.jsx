import React from "react";
import { Check, Sparkles } from "@/components/icons";
import { Button } from "../components/ui/button";
import { useDecision } from "./Reviews";

const note = "text-xs leading-5 text-muted-foreground";
const labels = {
  waiting: "Waiting for defaults", conflict: "Different calculations",
  proposed: "Awaiting endorsements", ready: "Ready to publish", published: "Published",
};

export function ConsensusCard({ row }) {
  const { detail, status, version } = row;
  const { teams, team, calculation } = detail;
  const endorsed = detail.endorsed || [];
  const decision = useDecision(row);
  const [withdrawing, setWithdrawing] = React.useState(null);
  const can = (action) => row.actions?.includes(action);
  const result = calculation && decision.data?.version === version && decision.data.detail;
  const send = (action) => decision.mutate({ action });
  const button = (action, title, variant = "default") => can(action) && (
    <Button size="sm" variant={variant} disabled={decision.isPending} onClick={() => send(action)}>{title}</Button>
  );
  return <article className="soft-card grid min-w-0 gap-3 p-4 text-sm leading-5 [overflow-wrap:anywhere] sm:p-5">
    <div className={"flex flex-wrap justify-between gap-2 " + note}>
      <span>You represent {team}</span>
      <span className="font-medium text-foreground">{labels[status]}</span>
    </div>
    <h3 className="font-semibold text-heading">{row.title}</h3>
    {detail.paused && <p role="status">The organization default is paused. The teams need to agree again.</p>}
    {status === "waiting" && <p>Waiting for a published team default from {detail.missing.join(", ")}.</p>}
    {status === "conflict" && <p>The teams use different calculations. Each team keeps its own definition. Experts can review their team defaults in Memory.</p>}
    {!calculation && !!row.actions?.length && <p>The calculation is unavailable with your current access. You can still {status === "published" ? "withdraw the default" : "retract your team’s endorsement"}.</p>}
    {calculation && <div className="grid min-w-0 gap-1 rounded-lg border border-border p-3">
      <p className="font-medium">{calculation}</p>
      <p className={note}>This applies to everyone with access who has no matching personal or team definition.</p>
    </div>}
    <div className="grid gap-1.5">
      {calculation && <p className={note}>{endorsed.length} of {teams.length} teams endorsed this calculation</p>}
      <ul className="flex flex-wrap gap-2">
        {teams.map((t) => <li key={t} className="flex min-w-0 items-center gap-1 rounded-lg bg-muted px-2 py-1 text-xs">
          {endorsed.includes(t) && <Check className="size-3.5 shrink-0 text-primary" aria-label="Endorsed" />}
          <span>{t}</span>
        </li>)}
      </ul>
    </div>
    {status === "proposed" && <p className={note}>{!endorsed.includes(team) && !can("endorse_organization")
      ? "Another expert must endorse for this team because you already endorsed for a different team."
      : "A different expert must endorse for each team. Publishing is a separate step."}</p>}
    {can("assist_organization") && <p className={note}>If you ask for an explanation, DeepORG sends the metric name and calculation to the configured models.</p>}
    {result?.draft && <p role="status">{result.draft}</p>}
    {result?.preview && <p role="status">With your access · {result.preview}</p>}
    {can("withdraw_organization") && withdrawing === version ? <>
      <p>Withdrawing clears all endorsements. Each team keeps its own default.</p>
      <div className="flex flex-wrap gap-2">
        {button("withdraw_organization", "Confirm withdrawal", "destructive")}
        <Button size="sm" variant="ghost" disabled={decision.isPending} onClick={() => setWithdrawing(null)}>Cancel</Button>
      </div>
    </> : !!row.actions?.length && <div className="flex flex-wrap gap-2">
      {button("validate_organization", "Check calculation", "secondary")}
      {button("assist_organization", <><Sparkles className="size-4" aria-hidden="true" />Ask DeepORG to explain</>, "ghost")}
      {button("endorse_organization", "Endorse for " + team)}
      {button("publish_organization", "Publish organization default")}
      {button("retract_endorsement", "Retract endorsement", "secondary")}
      {can("withdraw_organization") && <Button size="sm" variant="secondary" disabled={decision.isPending}
        onClick={() => setWithdrawing(version)}>Withdraw organization default</Button>}
    </div>}
    {decision.isPending && <p className={note} role="status">Working…</p>}
    {decision.error && <p role="alert" className="text-destructive">{decision.variables.action === "assist_organization"
      ? "DeepORG couldn’t verify an explanation. You can still check the calculation." : decision.error.message}</p>}
  </article>;
}
