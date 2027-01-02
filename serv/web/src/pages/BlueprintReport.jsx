import React from "react";
import { blueprintBots } from "./BlueprintProtocol";
import { ReportMonitor } from "./StandingBlueprint";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Link } from "@/app/router";
import { useQuery } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

import { ExchangePublication } from "./BlueprintExchange";
import BlueprintReleases from "./BlueprintReleases";
import { BlueprintTeamShare } from "./BlueprintTeam";
import { BlueprintExport, BlueprintLesson, blueprintEndpoint, useBlueprintAction } from "./BlueprintFiles";

export default function BlueprintReport({ item, bots, skills, library, directory, sharing, sharedReleases = [], initialOpen = false }) {
  const [open, setOpen] = React.useState(initialOpen);
  const identity = useOperatorIdentity();
  const origin = item.draft?.origin;
  const releases = directory?.items || [];
  const update = origin && !item.draft.parent && releases.find(x => x.available && x.name === item.blueprint.name && x.origin.public_key === origin.public_key && x.origin.version > origin.version);
  const sharedOrigin = item.draft?.team_origin;
  const sharedUpdate = sharedOrigin && !item.draft.parent && sharedReleases.find(x => !x.outgoing && x.id === sharedOrigin.id && x.version !== sharedOrigin.version);
  const removed = releases.filter(x => (x.withdrawn || x.hidden) && (x.origin.id === origin?.id || item.draft?.history?.some(v => v.origin?.id === x.origin.id)));
  return <article aria-label={item.name} className="grid min-w-0 gap-3 rounded-xl border border-border p-4">
    <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="break-all font-semibold">{item.name}</h3>
      <span className="text-xs text-muted-foreground">Blueprint · {item.blueprint.version}</span>
    </div>
    <p>{item.description}</p>
    {item.draft?.retired ? <p>Retired · Checks are paused.</p> : <Button size="sm" variant="outline" className="justify-self-start" aria-expanded={open}
      onClick={() => setOpen(!open)}>{open ? "Hide setup" : "Try here"}</Button>}
    {item.draft && <p>{item.draft.team_origin ? "Private copy of a shared release" : origin ? "Private copy · " + origin.publisher + " · Source release " + origin.version : item.draft.imported ? "Imported draft · Publisher unverified" : "Private draft"} · Suggested maximum {item.draft.maximum}</p>}
    {removed.map(x => <p key={x.origin.id} role="status">Source release {x.origin.version} was {x.withdrawn ? "withdrawn by its publisher" : "removed locally"}. Review saved tasks and retire this copy if needed.</p>)}
    {update && !item.draft.retired && <p>Release {update.origin.version} is available. Review it in Manage releases.</p>}
    {sharedUpdate && library?.can_manage && !item.draft.retired && <p>A new shared release is available. Review it in Manage releases.</p>}
    {item.draft && library?.can_manage && <BlueprintReleases key={sharedUpdate?.version || update?.origin.id} draft={item.draft} update={update} sharedUpdate={sharedUpdate} />}
    {item.draft && !item.draft.retired && !item.draft.parent && !item.draft.imported && directory?.can_sign && <ExchangePublication name={item.blueprint.name} />}
    {item.draft && !item.draft.retired && !item.draft.parent && !item.draft.imported && library?.can_export && <BlueprintExport key={operatorIdentityKey(identity)} name={item.blueprint.name} />}
    {item.draft && !item.draft.retired && !item.draft.parent && !item.draft.imported && (sharing?.canShare || sharing?.teams?.length > 0) &&
      <BlueprintTeamShare draft={item.draft} {...sharing} />}
    {open && !item.draft?.retired && <Mapping draft={item.draft} teach={library?.can_save && !item.draft} key={operatorIdentityKey(identity)} identity={identity} bots={bots} skills={skills} blueprint={item.blueprint} />}
  </article>;
}

function Mapping({ identity, bots, skills, blueprint, draft, teach }) {
  const account = identity.accountId;
  const key = ["blueprint-options", operatorIdentityKey(identity), blueprint.name];
  const query = useQuery({ queryKey: key, queryFn: () => fetchJSON(blueprintEndpoint + "?name=" + encodeURIComponent(blueprint.name), { account }), staleTime: 0, retry: false });
  const action = useBlueprintAction(blueprint.name);
  const [fields, setFields] = React.useState(() => {
    const attached = skills.find(s => s.id === draft?.private_skill);
    return { profile: attached ? "default" : "", skill: attached?.id || "", publication: "", maximum: String(draft?.maximum ?? 0) };
  });
  function edit(changes) {
    action.reset();
    setFields(current => ({ ...current, ...changes }));
  }
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p role="status">Finding published counts…</p>;
  const available = blueprintBots(bots, skills);
  const pinned = available.find(bot => bot.id === fields.profile)?.skill_ids || [];
  const metrics = query.data.metrics || [];
  const dates = metrics.find(m => m.id === fields.publication)?.dates || [];
  const before = blueprint.metric.window === "before";
  const mapping = { ...fields, release: draft?.digest, name: blueprint.name, maximum: Number(fields.maximum) };
  const result = action.data;
  const reviewed = Boolean(result?.review && !result.task);
  const settings = <fieldset disabled={action.isPending} className="grid min-w-0 gap-3">
      <label>Bot for {blueprint.role.id}
        <Select required value={fields.profile} onChange={e => edit({ profile: e.target.value, skill: "" })}>
          <option value="">Choose a bot</option>
          {available.map(b => <option key={b.id} value={b.id}>{b.name}</option>)}
        </Select>
      </label>
      <label>Pinned skill for {blueprint.role.skill.replaceAll("-", " ")}
        <Select required value={fields.skill} onChange={e => edit({ skill: e.target.value })}>
          <option value="">Choose a skill</option>
          {skills.filter(s => pinned.includes(s.id)).map(s => <option key={s.id} value={s.id}>{s.name}</option>)}
        </Select>
      </label>
      <label>Published count
        <Select required value={fields.publication} onChange={e => edit({ publication: e.target.value, date: "" })}>
          <option value="">Choose a calculation</option>
          {metrics.map(m => <option key={m.id} value={m.id}>{m.name}</option>)}
        </Select>
      </label>
      {before && <>
        <label>Date column
          <Select required value={fields.date || ""} onChange={e => edit({ date: e.target.value })}>
            <option value="">Choose a column</option>
            {dates.map(d => <option key={d}>{d}</option>)}
          </Select>
        </label>
        <label>Due before (excludes this day)
          <Input required type="date" value={fields.before || ""} onChange={e => edit({ before: e.target.value })} />
        </label>
      </>}
      <label>Maximum count on target
        <Input required type="number" min="0" max="1000000000" step="1" value={fields.maximum} onChange={e => edit({ maximum: e.target.value })} />
      </label>
  </fieldset>;
  return <div className="grid min-w-0 gap-3 [overflow-wrap:anywhere] border-t border-border pt-3">
    {(query.data.assignments || []).map(saved => <div className="grid min-w-0 gap-2 rounded-lg border border-border p-3" key={saved.id}>
      <span className="break-all">{saved.name}</span>
      <Button size="sm" variant="outline" className="justify-self-start" disabled={action.isPending} onClick={() => action.mutate({ action: "run", task: saved.id })}>Run again</Button>
      {draft && saved.release && (saved.release !== draft.digest || saved.shared_version && saved.shared_version !== draft.team_origin?.version) && <Button size="sm" variant="outline" className="justify-self-start" disabled={action.isPending}
        onClick={() => action.mutate({ action: "reuse", task: saved.id, name: blueprint.name, expected: draft.digest }, {
          onSuccess: ({ reused }) => setFields({ ...reused, maximum: String(reused.maximum) }),
        })}>Preview with current release</Button>}
      {query.data.can_monitor && <ReportMonitor task={saved.id} maximum={saved.maximum} />}
      {teach && <BlueprintLesson task={saved.id} />}
    </div>)}
    <p>Choose a bot and a skill for this task. DeepORG checks the count with your access. The check runs without calling a model. {query.data.can_monitor && "Save the task first, then choose a schedule if you want regular checks."}</p>
    {!available.length && <p>Create a skill first or choose a bot with a pinned skill.</p>}
    {!metrics.length && <p>You need a published team or organization count{before ? " with a date column" : ""} that you can read.</p>}
    {!!metrics.length && !!available.length && <form className="grid min-w-0 gap-3" onSubmit={e => {
      e.preventDefault();
      action.mutate(reviewed ? { action: "activate", mapping, review: result.review } : { action: "preview", mapping });
    }}>
      {reviewed && <>
        <p className="font-medium" role="status">{result.summary}</p>
        <BlueprintDecision effect={result.reused
          ? "Create a separate task using the current release and post its count in chat."
          : "Save this task and post the count in your chat with the bot."}>
          <Button type="submit" disabled={action.isPending}>Save task and post report</Button>
          <Button type="button" variant="outline" disabled={action.isPending} onClick={() => action.reset()}>Edit assignment</Button>
        </BlueprintDecision>
        <BlueprintDetails label="Count and assignment settings">
          <p>{available.find(bot => bot.id === fields.profile)?.name} · {skills.find(skill => skill.id === fields.skill)?.name}</p>
          <p>{metrics.find(metric => metric.id === fields.publication)?.name} · Maximum {mapping.maximum}</p>
          {before && <p>{fields.date} before {fields.before}</p>}
        </BlueprintDetails>
      </>}
      {!reviewed && <>
        {settings}
        <Button type="submit" className="justify-self-start" disabled={action.isPending}>Preview count</Button>
      </>}
    </form>}
    {action.isPending && <p role="status">Checking the current records…</p>}
    {action.error && <p role="alert">{action.error.message}</p>}
    {result?.task && <div role="status" className="grid gap-2 rounded-lg bg-muted p-3">
      {result.existing ? <p>You already saved this task. Choose Run again to post a fresh count.</p> : <strong>{result.summary}</strong>}
      <Link className="underline underline-offset-4" to={"/user/agent?thread=" + encodeURIComponent(result.thread)}>Open report in chat</Link>
    </div>}
  </div>;
}
