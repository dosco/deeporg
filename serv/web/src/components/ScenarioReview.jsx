import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { Table, TableHeader, TableHead, TableBody, TableRow, TableCell } from "@/components/ui/table";

function optionName(name) {
  return name === "baseline" ? "No change" : name;
}

function amount(value) {
  return String(value).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

function bound(check) {
  if (!check) return "";
  return (check.operator === "at_least" ? "≥ " : "≤ ") + amount(check.target);
}

function MonitorSummary({ history }) {
  const { monitor, recovery_of: parent, recovery_approval: draft, recovery_status: recovery, due_at: due } = history;
  if (!monitor) return null;
  const observations = history.events.filter(event => event.measures || event.kind === "error");
  const last = observations.at(-1);
  const active = observations.length < monitor.checks && (!last || last.kind === "hit");
  const outcome = {
    infeasible: "None of the reviewed options met every limit.",
    incomplete: "The search was incomplete. No recovery was proposed.",
    unavailable: "Recovery could not be verified. No change was made.",
    restored: "All limits held again when recovery was checked.",
  }[recovery];
  return (
    <div className="grid gap-1 text-xs leading-5">
      {parent && <p className="font-medium">Recovery for decision {parent}</p>}
      <p>Check all limits every {monitor.every_hours} {monitor.every_hours === 1 ? "hour" : "hours"} · {observations.length} of {monitor.checks} checks</p>
      {monitor.recover && <p>On a miss, stop checks and look for a recovery. Any change requires fresh approval.</p>}
      {active && due && <p>Next check due <time dateTime={due}>{new Date(due).toLocaleString()}</time></p>}
      {draft && <p className="font-medium">Recovery proposed · {draft}. Check its current status in Inbox.</p>}
      {outcome && <p>{outcome}</p>}
    </div>
  );
}

function CheckReadings({ event }) {
  if (event.kind === "error") return <p>Unable to verify the limits. No result was assumed.</p>;
  return event.measures?.map(m => (
    <div key={m.name} className="mt-1 border-l-2 border-border pl-2 leading-5">
      <span className="font-medium">{m.label || m.name}</span> · {amount(m.actual)} {m.unit} (limit {bound(m.check)})
      <p className="text-muted-foreground">Projected {amount(m.projected)} · Difference {amount(m.difference)}</p>
      {m.check.met ? <p>Within limit</p> : <p className="text-destructive">Missed by {amount(m.check.gap)} {m.unit}</p>}
    </div>
  ));
}

export function ScenarioReview({ history, variables, pending, note, setNote, disabled }) {
  const { comparison, selection, rationale, events } = history;
  const columns = comparison.baseline.metrics;
  return (
    <section aria-label="Scenario comparison" className="grid min-w-0 gap-3 break-words">
      <div>
        <p className="font-semibold">Proposed option · {selection}</p>
        <p>{rationale}</p>
      </div>
      <MonitorSummary history={history} />
      <Table aria-label="Projected results" className="text-xs">
        <TableHeader>
          <TableRow>
            <TableHead scope="col" className="min-w-20 pl-0 pr-1.5">Option</TableHead>
            {columns.map(m => <TableHead key={m.name} scope="col" className="px-1.5 text-right last:pr-0">
              {m.label || m.name}
              <span className="block break-normal font-sans font-normal normal-case tracking-normal"><span className="whitespace-nowrap">{bound(m.check)}</span> {m.unit}</span>
            </TableHead>)}
          </TableRow>
        </TableHeader>
        <TableBody>
          {[comparison.baseline, ...comparison.options].map(option =>
            <TableRow key={option.name} className={option.name === selection ? "bg-muted" : ""}>
              <TableCell className="min-w-20 max-w-40 break-words pl-0 pr-1.5 font-medium">
                {optionName(option.name)}
                {option.name === selection && <span className="block text-brand">Proposed</span>}
                {!option.eligible && <span className="block break-normal font-normal text-muted-foreground">
                  {option.reason === "constraint" ? "Outside limits" : "Missing target"}
                </span>}
              </TableCell>
              {option.metrics?.length ? option.metrics.map(m =>
                <TableCell key={m.name} className="break-normal px-1.5 text-right last:pr-0">
                  {amount(m.total)}
                  {m.check?.met === false && <span className="block break-normal text-destructive">Misses by {amount(m.check.gap)}</span>}
                  {option.name !== "baseline" && m.delta !== "0" &&
                    <span className="block text-muted-foreground">{m.delta.startsWith("-") ? "" : "+"}{amount(m.delta)}</span>}
                </TableCell>
              ) : <TableCell colSpan={columns.length} className="text-right">Unavailable</TableCell>}
            </TableRow>
          )}
        </TableBody>
      </Table>
      <p className="text-xs text-muted-foreground">
        Tested {comparison.trials} of {comparison.total} options.{" "}
        {comparison.best ? "Best among those tested · " + optionName(comparison.best) + "." : "No eligible result."}{" "}
        {!comparison.complete && "The search stopped at its limit. Other combinations may be better."}
      </p>
      {variables && Object.keys(variables).length > 0 && (
        <div className="min-w-0 text-xs">
          <p className="font-semibold">Values for {selection}</p>
          <pre dir="ltr" className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap break-all">{JSON.stringify(variables)}</pre>
        </div>
      )}
      {pending ? (
        <label className="grid gap-1">Decision reason (optional)
          <Textarea compact rows={2} disabled={disabled} maxLength={512} value={note}
            onChange={event => setNote(event.target.value)} />
        </label>
      ) : (
        <ol aria-label="Decision history" className="grid gap-2 text-xs">
          {events.map((event, index) => <li key={index} className="border-t border-border pt-2 first:border-0 first:pt-0">
            <strong className="capitalize">{event.kind}</strong>{" "}
            {event.at && <time dateTime={event.at}>{new Date(event.at).toLocaleString()}</time>}
            <CheckReadings event={event} />
            {event.reason && <p>{event.reason}</p>}
            {event.receipt && <p className="break-all">Receipt {event.receipt.id}</p>}
            {event.actual && <p>Observed {amount(event.actual)} · Difference from projection {amount(event.difference)}</p>}
          </li>)}
        </ol>
      )}
    </section>
  );
}
