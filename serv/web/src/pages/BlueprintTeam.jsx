import React from "react";
import { useQuery } from "@/lib/query";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { blueprintEndpoint, useBlueprintAction } from "./BlueprintFiles";
import BlueprintTeamHistory, { BlueprintChanges } from "./BlueprintTeamHistory";

const stack = "grid min-w-0 gap-3";

export function useBlueprintTeams(enabled) {
  const identity = useOperatorIdentity();
  return useQuery({
    queryKey: ["blueprint-team-library", operatorIdentityKey(identity)],
    queryFn: () => fetchJSON(blueprintEndpoint + "?view=team", { account: identity.accountId }),
    enabled,
    retry: false,
    staleTime: 0,
  });
}

export function BlueprintTeamShare({ draft, teams, canShare, canPublishAccount, standing = false, workflow }) {
  const action = useBlueprintAction();
  const [team, setTeam] = React.useState(teams[0]?.id || "");
  const [audience, setAudience] = React.useState(teams.length ? "team" : "member");
  const [recipient, setRecipient] = React.useState("");
  const reviewed = action.data?.review;
  const saved = action.data?.saved;
  const name = workflow?.name || draft.blueprint.name;
  const choices = [
    ...(teams.length ? [["team", "A team"]] : []),
    ...(canShare ? [["member", "A coworker"]] : []),
    ...(canPublishAccount ? [["account", "Everyone in this account"]] : []),
  ];
  const teamName = teams.find(t => t.id === team)?.name;
  const audienceName = action.data?.audience_name || (audience === "team" ? teamName : audience === "member" ? recipient.trim() : "this account");

  function submit(event) {
    event.preventDefault();
    const destination = audience === "team" ? { team } : audience === "member" ? { recipient: recipient.trim() } : { account_wide: true };
    action.mutate({
      action: reviewed ? "share_team" : "review_team_share", name, expected: draft?.digest,
      ...(standing && { standing: true }),
      ...(workflow && { workflow }),
      team_share: destination, ...(reviewed && { review: reviewed }),
    });
  }

  return <details className="min-w-0 rounded-lg border border-border p-3">
    <summary className="cursor-pointer font-medium">{canShare ? "Share Blueprint" : "Share with a team"}</summary>
    <form onSubmit={submit} className={stack + " mt-3"}>
      {choices.length > 1 && <label>Audience
        <Select value={audience} onChange={e => { setAudience(e.target.value); action.reset(); }}>
          {choices.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </Select>
      </label>}
      {audience === "team" && <label>Team
        <Select required value={team} onChange={e => { setTeam(e.target.value); action.reset(); }}>
          {teams.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
        </Select>
      </label>}
      {audience === "member" && <label>Coworker email or membership ID
        <Input required maxLength={254} value={recipient} onChange={e => { setRecipient(e.target.value); action.reset(); }} />
      </label>}
      {saved ? <p role="status">Shared with {audienceName}. Recipients can find it in Blueprints.</p> :
        <BlueprintDecision effect={reviewed && <>Share this definition with <strong>{audienceName}</strong>. Recipients choose their own bot, data and permissions.</>}>
          <Button type="submit" size="sm" disabled={action.isPending || (audience === "team" && !team) || (audience === "member" && !recipient.trim())}>
            {reviewed ? "Share with " + audienceName : audience === "team" ? "Review team share" : "Review share"}
          </Button>
        </BlueprintDecision>}
      {action.error && <p role="alert">{action.error.message}</p>}
      {reviewed && !saved && <BlueprintDetails label="Shared definition and changes">
        <BlueprintChanges changes={action.data.changes} />
        {action.data.workflow ? <WorkflowSteps workflow={action.data.workflow} /> :
          action.data.standing ? <StandingSummary definition={action.data.standing} /> : <FileContents file={action.data.file} />}
      </BlueprintDetails>}
    </form>
  </details>;
}

function FileContents({ file }) {
  return <pre className="max-h-64 overflow-auto rounded-lg bg-muted p-2 text-xs">{JSON.stringify(file, null, 2)}</pre>;
}

function StandingSummary({ definition }) {
  if (definition.minimum) return <p>Open a case when {definition.minimum} or more unresolved tickets reach their SLA deadlines. Recipients choose their own bot, data, schedule and escalation policy.</p>;
  return <p>Monitor the share of balances more than {definition.days} days overdue. Suggested limit {definition.percent}%. Recipients choose their own bots, data, schedule and reminder policy.</p>;
}

export function WorkflowSteps({ workflow }) {
  return <ol className="list-decimal space-y-2 pl-5" aria-label="Workflow steps">
    {workflow.steps.map(step => <li key={step.id}>
      <span className="font-medium">{step.name}</span>
      <p className="text-sm text-muted-foreground">{step.output}</p>
    </li>)}
  </ol>;
}

export function BlueprintTeamCard({ release, drafts, canSave, canManage, onAdopt, onUseStanding, onUseWorkflow }) {
  const action = useBlueprintAction();
  const [open, setOpen] = React.useState(false);
  const [withdraw, setWithdraw] = React.useState(false);
  const original = (release.workflow || release.standing || release.blueprint).name;
  const [name, setName] = React.useState(original);
  const match = drafts.find(d => d.blueprint.name === name);
  const existingCopy = drafts.find(d => !d.retired && !d.parent && d.team_origin?.id === release.id && d.team_origin.version !== release.version);
  const collision = match && (match.retired || match.team_origin?.id !== release.id || match.team_origin?.version !== release.version || match.maximum !== release.maximum);
  const reviewed = action.data?.review;
  const team_share = { id: release.id, version: release.version };
  const label = original.replaceAll("-", " ");
  if (release.withdrawn) return <article aria-label={label + " from " + release.team_name} className={stack + " rounded-xl border border-border p-4"}>
    <h3 className="font-semibold">{label}</h3>
    <p>Withdrawn · {release.team_name}</p>
    {release.can_manage && <BlueprintTeamHistory release={release} />}
  </article>;

  function submit(event) {
    event.preventDefault();
    action.mutate({
      action: reviewed ? "adopt_team" : "review_team_copy",
      team_share: { ...team_share, name }, ...(reviewed && { review: reviewed }),
    }, { onSuccess: result => { if (result.saved) onAdopt(result.name); } });
  }

  return <article aria-label={label + " from " + release.team_name} className={stack + " rounded-xl border border-border p-4 [overflow-wrap:anywhere]"}>
    <h3 className="font-semibold">{label}</h3>
    {release.workflow ? <>
      <p>{release.team_name}</p>
      {onUseWorkflow && !release.outgoing && <Button type="button" size="sm" variant="outline" className="justify-self-start" onClick={() => onUseWorkflow(release)}>
        Use workflow
      </Button>}
      <BlueprintDetails label="Workflow steps"><WorkflowSteps workflow={release.workflow} /></BlueprintDetails>
    </> : release.standing ? <>
      <p>{release.team_name}</p>
      <StandingSummary definition={release.standing} />
      {onUseStanding && !release.outgoing && <Button type="button" size="sm" variant="outline" className="justify-self-start" onClick={() => onUseStanding(release)}>
        Set up monitoring
      </Button>}
    </> : <p>{release.team_name} · Suggested maximum {release.maximum}</p>}
    {canManage && existingCopy && <Button type="button" size="sm" variant="outline" className="justify-self-start" onClick={() => onAdopt(existingCopy.blueprint.name)}>
      Open private copy to review update
    </Button>}
    {!release.standing && !release.workflow && canSave && !release.outgoing && <Button type="button" size="sm" variant="outline" className="justify-self-start" aria-expanded={open} onClick={() => setOpen(!open)}>
      {open ? "Hide setup" : "Try here"}
    </Button>}
    {open && <form className={stack} onSubmit={submit}>
      <label>Private copy name
        <Input required maxLength={48} value={name} onChange={e => { setName(e.target.value); action.reset(); }} />
      </label>
      {collision && <p role="status">This name is already used in your library. Choose a different name for the copy.</p>}
      <BlueprintDecision effect={reviewed && "Save a private copy to connect to your own bot and data."}>
        <Button type="submit" size="sm" disabled={action.isPending || !!collision}>
          {reviewed ? "Save private copy" : "Review private copy"}
        </Button>
      </BlueprintDecision>
      {reviewed && <BlueprintDetails label="Private copy settings"><FileContents file={action.data.file} /></BlueprintDetails>}
    </form>}
    {release.can_withdraw && (withdraw ? <div className={stack}>
      <p>Remove this release from the shared library? Recipients can still use copies they already saved.</p>
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="sm" variant="outline" disabled={action.isPending} onClick={() => action.mutate({ action: "withdraw_team", team_share })}>Confirm withdrawal</Button>
        <Button type="button" size="sm" variant="ghost" onClick={() => setWithdraw(false)}>Cancel</Button>
      </div>
    </div> : <Button type="button" size="sm" variant="ghost" className="justify-self-start" onClick={() => setWithdraw(true)}>{(!release.audience || release.audience === "team") ? "Withdraw from team" : "Withdraw share"}</Button>)}
    {action.error && <p role="alert">{action.error.message}</p>}
    {release.can_manage && <BlueprintTeamHistory release={release} />}
    {release.can_suggest && <SuggestCorrection release={release} />}
    {release.can_review_corrections && !!release.corrections?.length && <section aria-label="Suggested corrections" className={stack}>
      <h4 className="font-medium text-heading">Suggested corrections ({release.corrections.length})</h4>
      {release.corrections.map(correction => <ReviewCorrection key={correction.id} release={release} correction={correction} />)}
    </section>}
  </article>;
}

function SuggestCorrection({ release }) {
  const action = useBlueprintAction();
  const pending = release.corrections?.find(item => item.mine);
  const [maximum, setMaximum] = React.useState(String(pending?.maximum ?? ""));
  const team_share = { id: release.id, version: release.version };
  const value = Number(maximum);
  return <details className="min-w-0 rounded-lg border border-border p-3">
    <summary className="cursor-pointer font-medium">Suggest a correction</summary>
    <form className={stack + " mt-3"} onSubmit={event => {
      event.preventDefault();
      action.mutate({ action: "suggest_correction", team_share, maximum: value });
    }}>
      <label>Proposed maximum
        <Input required type="number" min="0" max="1000000000" step="1" value={maximum}
          onChange={event => { setMaximum(event.target.value); action.reset(); }} />
      </label>
      {pending && <p role="status">You suggested {pending.maximum}. The publisher can review your correction.</p>}
      {action.error && <p role="alert">{action.error.message}</p>}
      <div className="flex flex-wrap gap-2">
        <Button size="sm" type="submit" disabled={action.isPending || !maximum || value === release.maximum || value === pending?.maximum}>
          {pending ? "Update suggestion" : "Send suggestion"}
        </Button>
        {pending && <Button type="button" size="sm" variant="outline" disabled={action.isPending}
          onClick={() => action.mutate({ action: "dismiss_correction", team_share: { ...team_share, correction: pending.id } }, { onSuccess: () => setMaximum("") })}>
          Withdraw suggestion
        </Button>}
      </div>
    </form>
  </details>;
}

function ReviewCorrection({ release, correction }) {
  const action = useBlueprintAction();
  const team_share = { id: release.id, version: release.version, correction: correction.id };
  return <div className={stack + " rounded-lg bg-muted p-3"}>
    <p>Suggested maximum {release.maximum} → {correction.maximum}</p>
    {action.error && <p role="alert">{action.error.message}</p>}
    <BlueprintDecision effect={action.data?.review && "Publish a new shared version. Existing copies can adopt it separately."}>
      {action.data?.review ? <Button size="sm" disabled={action.isPending}
        onClick={() => action.mutate({ action: "publish_correction", team_share, review: action.data.review })}>
        Publish correction
      </Button> : <Button size="sm" variant="outline" disabled={action.isPending}
        onClick={() => action.mutate({ action: "review_correction", team_share })}>Review correction</Button>}
      <Button size="sm" variant="ghost" disabled={action.isPending}
        onClick={() => action.mutate({ action: "dismiss_correction", team_share })}>Dismiss correction</Button>
    </BlueprintDecision>
    {action.data?.review && <BlueprintDetails label="Corrected definition"><FileContents file={action.data.file} /></BlueprintDetails>}
  </div>;
}
