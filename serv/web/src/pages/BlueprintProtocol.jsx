import React from "react";
import { useQuery, useMutation, useQueryClient } from "@/lib/query";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Link } from "@/app/router";
import { listBots, listSkills } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { fetchJSON } from "../services/graphql";
import { blueprintEndpoint } from "./BlueprintFiles";

const url = blueprintEndpoint + "?view=protocols";
const layout = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";

function useCheck(account, initial, selection) {
  const client = useQueryClient();
  const [fields, setFields] = React.useState(initial);
  const request = useMutation({
    mutationFn: body => fetchJSON(url, {
      account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    }),
    onSuccess(data, { action }) {
      if (action === "suggest" && data.check) setFields(f => ({ ...f, check: data.check }));
      if (action.startsWith("propose_")) {
        client.invalidateQueries({ queryKey: ["access-grants"] });
        client.invalidateQueries({ queryKey: ["blueprint-actions"] });
      }
      if (["ask", "answer", "withdraw", "propose_hold", "propose_escalation"].includes(action)) {
        client.invalidateQueries({ queryKey: ["mission"] });
        client.invalidateQueries({ queryKey: ["reviews"] });
        client.invalidateQueries({ queryKey: ["blueprint-running"] });
      }
    },
  });
  function edit(changes) {
    request.reset();
    setFields(f => ({ ...f, ...changes }));
  }
  function send(action, extra) {
    const { question, ...protocol } = fields;
    if (action === "suggest") protocol.question = question;
    request.mutate({ action, protocol: { ...protocol, ...extra }, review: request.data?.review, ...selection });
  }
  const feedback = <>
    {request.error && <p role="alert">{request.error.message}</p>}
    {request.data && <p role="status">{request.data.summary}</p>}
  </>;
  return { fields, edit, send, busy: request.isPending, result: request.data, feedback };
}

export function Choice({ label, value, options, onChange, optional = false }) {
  return <label>{label}
    <Select required={!optional} value={value || ""} onChange={event => onChange(event.target.value)}>
      <option value="">{optional ? "Find from request" : "Choose…"}</option>
      {options?.map(o => <option key={o.id} value={o.id}>{o.name}</option>)}
    </Select>
  </label>;
}

export function blueprintBots(bots, skills) {
  const available = bots.filter(b => !b.target_ref && b.runs_as !== "service" && b.skill_ids?.length);
  if (skills?.length) available.push({ id: "default", name: "My primary bot", skill_ids: skills.map(s => s.id) });
  return available;
}

export function Actor({ role, fields, edit, bots, skills, optional = false }) {
  const available = blueprintBots(bots, skills);
  const pinned = available.find(b => b.id === fields.profile)?.skill_ids || [];
  if (!available.length) return <p>Pin a skill to a bot that uses your permissions to start this check.</p>;
  return <>
    <Choice optional={optional} label={"Bot for " + role} value={fields.profile} options={available} onChange={profile => edit({ profile, skill: "" })} />
    <Choice optional={optional} label={optional && !fields.profile ? "Skill" : "Pinned skill"} value={fields.skill}
      options={optional && !fields.profile ? skills : skills.filter(s => pinned.includes(s.id))} onChange={skill => edit({ skill })} />
  </>;
}

export function DispatchCheck({ bots, skills, fixedCheck, selection }) {
  const identity = useOperatorIdentity();
  const account = identity.accountId;
  const [open, setOpen] = React.useState(false);
  const query = useQuery({
    queryKey: ["dispatch-checks", operatorIdentityKey(identity)], queryFn: () => fetchJSON(url, { account }), enabled: open, retry: false,
  });
  const { edit, fields, send, busy, result, feedback } = useCheck(account, { question: "", subject: "", ...(fixedCheck && { check: fixedCheck }) }, selection);
  const options = query.data;
  const settings = options && <>
    <Actor role="Shipping" bots={bots} skills={skills} fields={fields} edit={edit} />
    <Choice label="Dispatch source" options={options.sources} value={fields.source} onChange={source => edit({ source })} />
    <label>Dispatch number<Input required inputMode="numeric" pattern="[1-9][0-9]*" value={fields.subject} onChange={e => edit({ subject: e.target.value })} /></label>
    {!fixedCheck && <><details className="min-w-0">
      <summary>Help me choose a check</summary>
      <p>Only this description goes to the model. Leave out private details.</p>
      <label>What needs to happen?<Input maxLength={512} value={fields.question} onChange={e => edit({ question: e.target.value })} /></label>
      <Button type="button" variant="outline" disabled={!fields.source || !fields.subject || !fields.question.trim()} onClick={() => send("suggest")}>Suggest a check</Button>
    </details>
    <Choice label="Required check" options={options.checks} value={fields.check} onChange={check => edit({ check })} /></>}
    <Choice label="Team to ask" options={options.teams} value={fields.team} onChange={team => edit({ team })} />
  </>;
  return <article aria-label="Dispatch checks" className={layout + " rounded-xl border border-border p-4"}>
    <h3 className="font-semibold">Dispatch checks</h3>
    <p>Ask Finance about payment or the warehouse about packing for one queued south dispatch. Shipping receives only the result.</p>
    <Button size="sm" variant="outline" className="justify-self-start" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "Hide check" : "Set up a check"}</Button>
    {open && query.error && <p role="alert">{query.error.message}</p>}
    {open && options && (!options.sources?.length || !options.teams?.length
      ? <p>You need access to dispatches and a team with a reviewer.</p>
      : <form onSubmit={e => { e.preventDefault(); send(result?.review ? "ask" : "prepare"); }}>
        <fieldset className={layout} disabled={busy || !!result?.id}>
          {result?.review && <p><strong>{options.teams.find(team => team.id === fields.team)?.name || "Selected team"}</strong> will receive the check for dispatch {fields.subject} in Inbox.</p>}
          {!result?.review && settings}
          {feedback}
          {!result?.id && <BlueprintDecision>
            <Button type="submit" disabled={!fields.skill}>{result?.review ? "Send to team" : "Review question"}</Button>
            {result?.review && <Button type="button" variant="outline" onClick={() => edit({})}>Edit check</Button>}
          </BlueprintDecision>}
          {result?.review && <BlueprintDetails label="Check and recipients">
            <p>Source {options.sources.find(source => source.id === fields.source)?.name || fields.source}</p>
            <p>{options.checks?.find(check => check.id === fields.check)?.name || fields.check} · {skills.find(skill => skill.id === fields.skill)?.name}</p>
          </BlueprintDetails>}
        </fieldset>
        {result?.id && <Link to="/user/inbox">Open Inbox</Link>}
      </form>)}
  </article>;
}

function Provider({ row, identity, check }) {
  const key = operatorIdentityKey(identity);
  const bots = useQuery({ queryKey: ["bot-directory", key], queryFn: () => listBots(identity.userId) });
  const skills = useQuery({ queryKey: ["agent-skills", key], queryFn: () => listSkills(identity.userId) });
  const { fields, edit, send, result, busy, feedback } = check;
  if (bots.error || skills.error) return <p role="alert">Couldn’t load your bots and skills.</p>;
  if (!bots.data || !skills.data) return <p role="status">Finding your bots…</p>;
  const settings = <>
    <Actor fields={fields} edit={edit} bots={bots.data} skills={skills.data} role={row.detail.role} />
    {row.detail.reference && <>
      <label>Private invoice number<Input inputMode="numeric" pattern="[1-9][0-9]*" value={fields.reference || ""} onChange={e => edit({ reference: e.target.value, confirmed: false })} /></label>
      <label><Input type="checkbox" checked={!!fields.confirmed} disabled={!fields.reference} onChange={e => edit({ confirmed: e.target.checked })} /> I verified this invoice belongs to dispatch {row.detail.subject}.</label>
      <p>Leave the number blank if you have no verified link.</p>
    </>}
  </>;
  return <form onSubmit={e => { e.preventDefault(); send(result?.review ? "answer" : "evaluate"); }}>
    <fieldset className={layout} disabled={busy || result?.decision === "answered"}>
      {!result?.review && settings}
      {feedback}
      <BlueprintDecision effect={result?.review && "Share the verdict with Shipping. They can recheck it for up to 15 minutes."}>
        <Button type="submit" disabled={!fields.skill}>{result?.review ? "Share result" : "Check evidence"}</Button>
        {result?.review && <Button type="button" variant="outline" onClick={() => edit({})}>Edit evidence</Button>}
      </BlueprintDecision>
      {result?.review && <BlueprintDetails label="Private evidence and bot">
        <p>{fields.reference ? "Invoice " + fields.reference : "The check uses the recorded evidence."}</p>
        <p>{blueprintBots(bots.data, skills.data).find(bot => bot.id === fields.profile)?.name} · {skills.data.find(skill => skill.id === fields.skill)?.name}</p>
      </BlueprintDetails>}
    </fieldset>
  </form>;
}

export function ProtocolReview({ row }) {
  const identity = useOperatorIdentity();
  const account = row.workspace_id || identity.accountId;
  const check = useCheck(account, { id: row.id, version: row.version, subject: row.detail.subject });
  const mine = row.direction === "outgoing";
  const waiting = row.status === "needs_review";
  const can = action => row.actions?.includes(action);
  const expired = !row.actions?.length;
  return <Card as="article" compact>
    <div className={layout}>
      <h3 className="font-semibold">{row.title}</h3>
      <p>{row.detail.route_label || row.detail.role} · {expired ? "Closed" : "Expires " + new Date(row.expires_at).toLocaleString()}</p>
      {String(identity.accountId) !== String(account) ? <p>Switch to this account to review the check.</p>
        : !expired && (can("evaluate") && can("answer") ? <Provider row={row} identity={identity} check={check} /> : <>
          {mine && waiting && <p>Waiting for a reviewer.</p>}
          {!mine && <p>You shared the result with Shipping.</p>}
          {check.feedback}
          <BlueprintDecision effect={can("check") && "Check whether the team’s verdict still applies."}>
            {can("check") && <Button disabled={check.busy} onClick={() => check.send("check")}>Recheck result</Button>}
            {can("withdraw") && <Button variant="outline" disabled={check.busy} onClick={() => check.send("withdraw")}>{mine ? "Cancel check" : "Withdraw result"}</Button>}
          </BlueprintDecision>
          {can("propose_hold") && check.result?.decision === "cleared" && <ActionForm row={row} />}
          {can("propose_escalation") && check.result?.decision === "cleared" && <ActionForm row={row} linked />}
        </>)}
    </div>
  </Card>;
}
export function TicketEscalation({ bots, skills, selection }) {
  const [open, setOpen] = React.useState(false);
  return <article aria-label="Ticket escalation" className={layout + " rounded-xl border border-border p-4"}>
    <h3 className="font-semibold">Ticket escalation</h3>
    <p>Raise a ticket’s priority from normal to high, then change its status from open to escalated. You review both steps in Inbox.</p>
    <Button size="sm" variant="outline" className="justify-self-start" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "Hide escalation" : "Plan an escalation"}</Button>
    {open && <ActionForm bots={bots} skills={skills} selection={selection} />}
  </article>;
}

function ActionForm({ row, bots, skills, linked, selection }) {
  const identity = useOperatorIdentity();
  const hold = Boolean(row) && !linked;
  const work = hold ? "hold" : "ticket";
  const key = operatorIdentityKey(identity);
  const localBots = useQuery({ queryKey: ["bot-directory", key], queryFn: () => listBots(identity.userId), enabled: !!linked });
  const localSkills = useQuery({ queryKey: ["agent-skills", key], queryFn: () => listSkills(identity.userId), enabled: !!linked });
  const query = useQuery({
    queryKey: ["blueprint-actions", operatorIdentityKey(identity), work],
    queryFn: () => fetchJSON(url + "&work=" + work, { account: identity.accountId }),
    staleTime: 0, retry: false,
  });
  const [first, setFirst] = React.useState("");
  const [second, setSecond] = React.useState("");
  const { edit, fields, send, busy, result, feedback } = useCheck(identity.accountId, row
    ? { id: row.id, version: row.version, subject: row.detail.subject } : {}, selection);
  if (result?.id) return <div className={layout}>{feedback}{!hold && <Link to="/user/inbox">Review in Inbox</Link>}</div>;
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (linked && (localBots.error || localSkills.error)) return <p role="alert">Couldn’t load your bots and skills.</p>;
  if (linked && (!localBots.data || !localSkills.data)) return <p role="status">Finding your bots…</p>;
  if (!query.data) return <p role="status">Checking your delegated tasks…</p>;
  const { grants, tasks, requirements = [] } = query.data;
  const options = (grants || []).map(g => ({ ...g, name: "#" + g.subject + " · " + g.name + " · expires " + new Date(g.expires * 1000).toLocaleString() }));
  const choices = options.filter(g => hold ? g.subject === row.detail.subject : g.field === "priority");
  const selected = choices.find(g => g.id === first);
  const matches = options.filter(g => g.subject === selected?.subject && g.field === "status");
  const required = hold ? [selected] : [selected, matches.find(g => g.id === second)];
  if (!choices.length || (!row && !tasks?.length)) return <div>
    <p>{hold ? "Set up the delegated change for this dispatch in My access." : linked
      ? "Set up the delegated changes for a ticket linked to this dispatch in My access."
      : "Set up an open task and the delegated changes for the same ticket in My access."}</p>
    {requirements.length > 0 && <ul>{requirements.map(r => <li key={r.field}>{r.field} from {r.from} to {r.to} · {r.uses} use</li>)}</ul>}
  </div>;
  const ready = required.every(Boolean) && (hold || ((linked || fields.task) && fields.skill));
  return <form onSubmit={event => {
    event.preventDefault();
    if (ready) send(hold ? "propose_hold" : "propose_escalation", {
      subject: selected.subject, grants: required.map(({ id, authority }) => ({ id, authority })),
    });
  }}>
    <fieldset disabled={busy} className={layout}>
      {hold ? <p>A hold changes this south dispatch from queued to held. Payment must still be clear and more than one dispatch must still be queued when you approve.</p>
        : <>
          <Actor role="Support" fields={fields} edit={edit} bots={bots || localBots.data} skills={skills || localSkills.data} />
          {linked ? <p>Choose a ticket whose recorded dispatch link matches dispatch {row.detail.subject}.</p> :
            <Choice label="Open task" options={tasks} value={fields.task} onChange={task => edit({ task })} />}
        </>}
      <Choice label={hold ? "Hold permission" : "Priority permission"} options={choices} value={first} onChange={id => { setFirst(id); setSecond(""); edit({}); }} />
      {!hold && selected && (matches.length
        ? <Choice label="Escalation permission" options={matches} value={second} onChange={id => { setSecond(id); edit({}); }} />
        : <p>Delegate the open to escalated change for this ticket in My access.</p>)}
      <BlueprintDecision effect="Send the change to Inbox for approval and reserve one use of each selected permission.">
        <Button type="submit" disabled={!ready}>{hold ? "Propose hold" : "Propose escalation"}</Button>
      </BlueprintDecision>
      {feedback}
    </fieldset>
  </form>;
}
