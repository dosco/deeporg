import React from "react";
import { fetchJSON } from "@/services/graphql";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { localTime } from "./permissionWindow";

export default function PermissionBatch({ url, teams, reports, person, batch, done, cancel }) {
  const [teamID, setTeam] = React.useState("");
  const [reportID, setReport] = React.useState("");
  const [purpose, setPurpose] = React.useState("");
  const [windows, setWindows] = React.useState({});
  const [plan, setPlan] = React.useState(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const members = Object.keys(teams.find(team => team.id === teamID)?.members || {});
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  const oversized = members.length > 50;

  async function run(command, review) {
    setBusy(true);
    setError("");
    try {
      const body = review ? { ...command, review } : command;
      const result = await fetchJSON(url + "/batch" + (review ? "" : "/preview"), {
        method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
      });
      if (review) done(batch ? "Team access revoked." : "Team access granted.");
      else if (!result.review || (!batch && (result.grants?.length !== command.recipients.length ||
        command.recipients.some(r => !result.grants.some(g => g.recipient_id === r.membership_id &&
          g.starts_at === r.starts_at && g.expires_at === r.expires_at && g.limit === r.limit))))) {
        setError("The preview is incomplete or the roster changed. Check the team and preview again.");
      } else setPlan({ command, result });
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }

  function preview(event) {
    event.preventDefault();
    if (batch) {
      void run({ batch_id: batch, request_id: crypto.randomUUID() });
      return;
    }
    const recipients = members.map(id => ({
      membership_id: id, starts_at: localTime(windows[id]?.starts), expires_at: localTime(windows[id]?.ends),
      limit: Number(windows[id]?.limit || 1),
    }));
    if (recipients.some(p => p.starts_at === null || p.expires_at === null || p.starts_at >= p.expires_at)) {
      setError("Choose a valid start and end for each person. If a clock change makes a time ambiguous, choose a time outside the repeated hour.");
      return;
    }
    void run({ team_id: teamID, report_id: reportID, purpose: purpose.trim(), recipients, request_id: crypto.randomUUID() });
  }

  return <section aria-label={batch ? "Revoke team access" : "Give a team temporary access"} className="grid gap-3">
    {!plan && <form onSubmit={preview}>
      <fieldset disabled={busy} className="grid gap-3">
        {!batch && <>
          <label>Published report<Select value={reportID} onChange={e => setReport(e.target.value)} required>
            <option value="">Choose a report</option>{reports.map(r => <option key={r.id} value={r.id}>{r.name}</option>)}
          </Select></label>
          <label>Team<Select value={teamID} onChange={e => { setTeam(e.target.value); setWindows({}); }} required>
            <option value="">Choose a team</option>{teams.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
          </Select></label>
          <label>Reason<Input value={purpose} onChange={e => setPurpose(e.target.value)} maxLength={500} required /></label>
          {oversized && <p role="alert">This team has {members.length} members. A single review can cover up to 50 people.</p>}
          {!oversized && members.length > 0 && <p>Times are in {zone}. Each member has a separate use limit.</p>}
          {!oversized && members.map(id => <fieldset key={id} className="grid min-w-0 gap-2 border-t pt-2 sm:grid-cols-3">
            <legend>{person(id)}</legend>
            {[["starts","Start"],["ends","End"],["limit","Maximum opens"]].map(([key,label]) =>
              <label key={key}>{label}<Input required type={key === "limit" ? "number" : "datetime-local"}
                min={key === "limit" ? 1 : undefined} max={key === "limit" ? 1000 : undefined}
                value={windows[id]?.[key] ?? (key === "limit" ? 1 : "")}
                onChange={e => setWindows({ ...windows, [id]: { ...windows[id], [key]: e.target.value }})} /></label>)}
          </fieldset>)}
        </>}
        <Button type="submit" size="sm" disabled={busy || (!batch && (!members.length || oversized))}>{batch ? "Preview revocation" : "Preview team access"}</Button>
      </fieldset>
    </form>}
    {plan && <>
      <h4 className="font-semibold">{batch ? "Access that will end" : "Review each recipient"}</h4>
      {!batch && <p>Only the people listed here get access. Leaving the team ends access. New members need a separate review.</p>}
      {!plan.result.grants?.length && <p>No grants in this batch can be revoked.</p>}
      <ul className="grid gap-2">{plan.result.grants?.map(p => <li key={p.id} className="border-t pt-2">
        <strong>{person(p.recipient_id)} · {p.name}</strong>
        <p>{new Date(p.starts_at * 1000).toLocaleString()} to {new Date(p.expires_at * 1000).toLocaleString()} ({zone}) · {p.limit === 1 ? "1 open" : p.limit + " opens"}</p>
        <p className="text-sm text-muted-foreground">UTC · {new Date(p.starts_at * 1000).toISOString().slice(0,16).replace("T"," ")} to {new Date(p.expires_at * 1000).toISOString().slice(0,16).replace("T"," ")}</p>
      </li>)}</ul>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={busy || !plan.result.grants?.length} onClick={() => run(plan.command, plan.result.review)}>{batch ? "Revoke team access" : "Grant team access"}</Button>
        <Button size="sm" variant="outline" disabled={busy} onClick={()=>setPlan(null)}>Change details</Button>
      </div>
    </>}
    {error && <p role="alert">{error}</p>}
    <Button size="sm" variant="ghost" disabled={busy} onClick={cancel}>Cancel</Button>
  </section>;
}
