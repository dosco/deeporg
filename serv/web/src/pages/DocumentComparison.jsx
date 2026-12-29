import React from "react";
import { Columns3 } from "@/components/icons";
import { requestDocument } from "../services/agent";
import { Button } from "@/components/ui/button";

export function describe(change) {
  if (change.kind === "metric") {
    if (change.errors) return "No numeric comparison available";
    const sign = change.changed && !change.delta.startsWith("-") ? "+" : "";
    const percent = change.percent ? " · " + (Number(change.percent)>0 ? "+" : "") + change.percent + "%"
      : Number(change.before) === 0 ? " · No percentage for a zero baseline" : "";
    return `${change.before} → ${change.after} (${sign}${change.delta})${percent}`;
  }
  if (!change.changed) return change.partial ? "No change in the visible data" : "Unchanged";
  if (change.kind === "spreadsheet") {
    const cells = change.cells || [];
    return `${change.cell_count} changed · ${cells.join(", ")}${change.cell_count > cells.length ? "…" : ""}`;
  }
  return `${change.added || 0} added · ${change.removed || 0} removed`;
}

export function DocumentComparison({ before, after, onAsk, disabled }) {
  const changes = after.changes || [];
  const date = view => new Date(view.snapshot.finished_at).toLocaleString();
  const dated = before.snapshot.period && after.snapshot.period;
  return <section className="grid gap-2 rounded-lg border border-border p-4 text-sm" aria-label="Report comparison">
    <h3 className="font-semibold">What changed</h3>
    <p className="text-xs text-muted-foreground">{date(before)} → {date(after)}</p>
    {dated && <p className="text-xs text-muted-foreground">{periodLabel(before.snapshot.period)} → {periodLabel(after.snapshot.period)}</p>}
    {changes.length === 0 && <p>No data blocks to compare.</p>}
    {changes.map(change => <div key={change.block} className="flex flex-wrap items-center gap-2 border-t py-2">
      <div className="mr-auto min-w-0">
        <div className="break-words font-medium">{change.title}</div>
        <div className="break-words tabular-nums">{describe(change)}</div>
        {change.partial && <p>Query limit reached. Only visible rows were compared.</p>}
        {change.errors && change.kind === "spreadsheet" && <p>Some cells have errors.</p>}
      </div>
      {onAsk && <Button size="sm" variant="outline" disabled={disabled}
        onClick={() => onAsk(change)}>{after.capture ? "Ask about change" : "Save comparison and ask"}</Button>}
    </div>)}
  </section>;
}

// The user chooses both metrics. Identical titles do not establish that
// the units, filters or time windows mean the same thing.
export function OtherReport({ view, compare, disabled, onFailure }) {
  const [choices, setChoices] = React.useState([]);
  const [doc, setDoc] = React.useState("");
  const [reports, setReports] = React.useState([]);
  const [other, setOther] = React.useState(null);
  const [error,setError] = React.useState("");
  const active = React.useRef(null);
  const metrics = v => v.document.blocks.filter(b => b.kind === "metric");
  const options = v => metrics(v).map(m => <option key={m.id} value={m.id}>{m.title || m.field || m.id}</option>);
  const selectStyle = "max-w-full rounded-md border border-border bg-background px-2 py-1.5 text-sm";
  React.useEffect(() => () => active.current?.abort(), []);
  if (!metrics(view).length) return null;

  async function read(command, apply) {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    setError("");
    try {
      const result = await requestDocument(command, controller.signal);
      if (!controller.signal.aborted) apply(result);
    } catch (e) {
      if (controller.signal.aborted) return;
      setChoices([]);
      setReports([]);
      setOther(null);
      setDoc("");
      onFailure(e);
      setError("Could not load these reports.");
    }
  }
  return <details className="rounded-lg border border-border p-3 text-sm" onToggle={e => {
    if (e.currentTarget.open) {
      read(null, list => setChoices(list.filter(item => item.role === "owner" && item.id !== view.document.id)));
    } else {
      active.current?.abort();
      setChoices([]); setReports([]); setOther(null); setDoc("");
    }
  }}>
    <summary className="cursor-pointer font-medium"><Columns3 className="doc-menu-icon" size={16}/>Compare metrics across documents</summary>
    <p className="my-2">Choose saved figures in the same units. Check the dates and filters in both reports.</p>
    <form onSubmit={e => {
      e.preventDefault();
      const data = new FormData(e.currentTarget);
      compare({id:doc, revision:other.document.revision,capture:other.capture,baseline_block:data.get("baseline"),block:data.get("block")});
    }}>
      <fieldset disabled={disabled} className="flex flex-wrap items-center gap-2">
        <select className={selectStyle} name="baseline" aria-label="Baseline metric">{options(view)}</select>
        <select className={selectStyle} aria-label="Other document" value={doc} onChange={e => {
          const id=e.target.value;
          setDoc(id); setReports([]); setOther(null); active.current?.abort();
          if (id) read({action:"history",id}, response=>{
            setReports(response.captures);
            if (!response.captures.length) setError("This document has no saved reports.");
          });
        }}>
          <option value="">Choose another document</option>
          {choices.map(d => <option key={d.id} value={d.id}>{d.title}</option>)}
        </select>
        {reports.length>0 && <select className={selectStyle} aria-label="Other report" value={other?.capture || ""} onChange={e => {
          const report=reports.find(r=>r.id===e.target.value);
          active.current?.abort(); setOther(null);
          if (report) read({action:"frozen",id:doc,revision:report.revision,capture:report.id},setOther);
        }}>
          <option value="">Choose a report</option>
          {reports.map(r => <option key={r.id} value={r.id}>Revision {r.revision} · {new Date(r.created_at).toLocaleString()}</option>)}
        </select>}
        {other && (metrics(other).length ? <>
          <select className={selectStyle} name="block" aria-label="Other metric">{options(other)}</select>
          <Button size="sm" type="submit">Compare metrics</Button>
        </> : <p>This report has no metrics.</p>)}
      </fieldset>
    </form>
    {error && <p role="alert">{error}</p>}
  </details>;
}

export const completedPeriods = {
  yesterday:"Yesterday", last_business_day:"Last business day", last_week:"Last week",
  last_month:"Last month", last_quarter:"Last quarter", last_year:"Last year",
  last_fiscal_quarter:"Last fiscal quarter", last_fiscal_year:"Last fiscal year",
};

export function periodLabel(period) {
  return period.from + " to " + period.to + " (exclusive)";
}

function ruleLabel(rule, rolling) {
  switch (rule.operator) {
    case "changed": return rolling ? "Changed since the preceding period" : "Changed since the saved report";
    case "decrease_pct": return "Down more than " + rule.threshold + "%";
    case "increase_pct": return "Up more than " + rule.threshold + "%";
    default: return rule.operator + " " + rule.threshold;
  }
}

export function ReportReview({ view, onOpen, disabled }) {
  const review = view.snapshot.review;
  const window = view.snapshot.window;
  const dates = window && <div className="grid gap-1">
    <p className="font-medium">{completedPeriods[window.rolling]} · {window.zone}</p>
    <p>{periodLabel(window.previous)} → {periodLabel(view.snapshot.period)}</p>
  </div>;
  if (!review) return window && <section className="grid justify-items-start gap-2 rounded-lg border p-3 text-sm">
    {dates}
    <Button size="sm" variant="outline" disabled={disabled} onClick={onOpen}>Compare with preceding period</Button>
  </section>;
  const { rule, change, outcome, finding } = review;
  const decision = view.document.blocks.find(b => b.id === rule.decision);
  const label = outcome === "matched" ? "Alert condition met" : outcome === "clear" ? "Outside alert condition" : "Could not check this metric";
  return <section aria-label="Private follow-up" className="grid gap-2 rounded-lg border border-border p-4 text-sm">
    <h3 className="font-semibold">{label}</h3>
    {dates}
    <p>{change.title} · {ruleLabel(rule, window)}</p>
    <p className="tabular-nums">{describe(change)}</p>
    {decision && <div className="border-l-2 pl-3">
      <p className="font-medium">{decision.title || "Decision"}</p>
      <p className="whitespace-pre-wrap break-words">{decision.text}</p>
    </div>}
    {(rule.maintain || rule.updates?.length>0) && outcome==="matched" && <p>{({
      saved:"The scheduled changes saved together in a new revision.",
      review:"The scheduled changes were submitted for approval.",
      unchanged:"The selected content was already up to date.",
    })[review.note_status] || "The report was saved. No scheduled edits were applied."}</p>}
    {rule.investigate && !rule.maintain && !rule.updates?.length && outcome === "matched" && <div>
      <h4 className="font-medium">Private findings</h4>
      <p className="whitespace-pre-wrap break-words">{finding || "The agent could not complete this investigation. The report is saved."}</p>
    </div>}
    <div className="flex flex-wrap items-center gap-3">
      <Button size="sm" variant="outline" disabled={disabled} onClick={onOpen}>Compare with baseline</Button>
      <span className="text-xs text-muted-foreground">Only you can see this follow-up.</span>
    </div>
  </section>;
}
