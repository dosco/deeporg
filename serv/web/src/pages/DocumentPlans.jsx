import React from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { requestDocument } from "../services/agent";
import { newID } from "./DocumentMedia";

const blankMeasure = () => ({ metric_id: "", op: "lte", value: "", prefer: "", reserve: "" });
const integer = /^(0|-?[1-9][0-9]*)$/;
const validInteger = (value) => value.length <= 80 && integer.test(value);
const validReserve = (value) => value === "" || (validInteger(value) && !value.startsWith("-"));
const amount = (value, unit) => [value, unit].filter(Boolean).join(" ");

export function DocumentPlanEditor({ doc, block, save, close, busy }) {
  const [title, setTitle] = React.useState(block?.title || "Compare plans");
  const [measures, setMeasures] = React.useState(() => block?.plan.measures || [blankMeasure()]);
  const [metrics, setMetrics] = React.useState(null);
  const [error, setError] = React.useState("");
  const ids = React.useRef([]);
  const identity = React.useRef(block?.id || "plan" + newID().slice(0, 14));
  React.useEffect(() => {
    const abort = new AbortController();
    requestDocument({ action: "plan_metrics", id: doc.id, revision: doc.revision }, abort.signal)
      .then((rows) => { if (!abort.signal.aborted) setMetrics(rows || []); })
      .catch((err) => { if (!abort.signal.aborted) setError(err.message); });
    return () => abort.abort();
  }, [doc.id, doc.revision]);
  const update = (index, patch) => setMeasures(rows => rows.map((row, i) => i === index ? { ...row, ...patch } : row));
  const sources = new Set(measures.map(m => metrics?.find(option => option.id === m.metric_id)?.source).filter(Boolean));
  const valid = metrics && title.trim() && sources.size === 1 && new Set(measures.map(row => row.metric_id)).size === measures.length &&
    measures.every(m => metrics.some(option => option.id === m.metric_id) &&
      (m.op ? validInteger(m.value || "") && validReserve(m.reserve || "") : m.prefer));
  return (
    <form className="grid min-w-0 gap-3 rounded-md border p-4" onSubmit={event => {
      event.preventDefault();
      if (valid && !busy) save({ id: identity.current, kind: "compare_plans", title: title.trim(), plan: { measures } });
    }}>
      <h3 className="font-semibold">{block ? "Edit plan criteria" : "Add Compare plans"}</h3>
      <label className="grid gap-1 text-sm">Title
        <Input value={title} maxLength={160} onChange={event => setTitle(event.target.value)} />
      </label>
      {error && <p role="alert">{error}</p>}
      {!metrics && !error && <p role="status">Loading saved metrics…</p>}
      {metrics?.length === 0 && <p>Save a count or integer sum in Business definitions first.</p>}
      {metrics?.length > 0 && <>
        <p className="text-sm text-muted-foreground">Use one source and stored units. The first ranking preference has priority.</p>
        {measures.map((m, index) => {
          ids.current[index] ||= "metric" + newID();
          const metric = metrics.find(option => option.id === m.metric_id);
          return <fieldset key={ids.current[index]} className="grid gap-2 rounded-md border p-3">
            <legend className="px-1 text-sm">Metric {index + 1}</legend>
            <label className="grid gap-1 text-sm">Saved metric
              <Select value={m.metric_id} onChange={event => update(index, { metric_id: event.target.value })}>
                <option value="" disabled>Choose a metric</option>
                {m.metric_id && !metric && <option value={m.metric_id} disabled>Saved revision unavailable</option>}
                {metrics.map(option => <option key={option.id} value={option.id}
                  disabled={measures.some((measure, other) => other !== index && measure.metric_id === option.id)}>
                  {option.name} · {option.source}{option.unit ? " · " + option.unit : ""}
                </option>)}
              </Select>
            </label>
            <div className="grid gap-2 sm:grid-cols-2">
              <label className="grid gap-1 text-sm">Limit
                <Select value={m.op || ""} onChange={event => update(index, event.target.value
                  ? { op: event.target.value } : { op: "", value: "", reserve: "" })}>
                  <option value="lte">At most</option><option value="gte">At least</option><option value="">No limit</option>
                </Select>
              </label>
              <label className="grid gap-1 text-sm">Preference
                <Select value={m.prefer || ""} onChange={event => update(index, { prefer: event.target.value })}>
                  <option value="">No preference</option><option value="min">Minimize</option><option value="max">Maximize</option>
                </Select>
              </label>
              {m.op && <>
                <label className="grid gap-1 text-sm">Limit value
                  <Input value={m.value || ""} maxLength={80} inputMode="text" onChange={event => update(index, { value: event.target.value })} />
                </label>
                <label className="grid gap-1 text-sm">Default reserve
                  <Input value={m.reserve || ""} maxLength={80} inputMode="numeric" placeholder="0" onChange={event => update(index, { reserve: event.target.value })} />
                </label>
              </>}
            </div>
            {measures.length > 1 && <div><Button type="button" size="sm" variant="ghost" onClick={() => {
              ids.current.splice(index, 1);
              setMeasures(rows => rows.filter((_, i) => i !== index));
            }}>Remove metric {index + 1}</Button></div>}
          </fieldset>;
        })}
        {sources.size > 1 && <p role="alert">Choose metrics from the same source.</p>}
        {measures.length < 4 && <div><Button type="button" variant="outline" size="sm"
          onClick={() => setMeasures(rows => [...rows, blankMeasure()])}>Add metric</Button></div>}
      </>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" size="sm" disabled={!valid || busy}>Save plan criteria</Button>
        <Button type="button" variant="ghost" size="sm" onClick={close} disabled={busy}>Cancel</Button>
      </div>
    </form>
  );
}

function PlanResults({ report }) {
  const [selection, setSelection] = React.useState(report.best || "");
  if (report.status === "limited") return <p role="status">The search reached its limits. Feasibility is unknown.</p>;
  const baseline = report.choices.find(choice => choice.name === "baseline");
  const selected = report.choices.find(choice => choice.name === selection);
  const metrics = baseline?.metrics || [];
  const labels = new Map(metrics.map(metric => [metric.name, metric.label]));
  const alternatives = (report.frontier || []).filter(name => name !== report.best);
  const witness = selection && selection !== report.best && !alternatives.includes(selection);
  const title = report.status === "feasible"
    ? (report.best === "baseline" ? "The current plan meets the limits" : "A feasible plan is available")
    : "No tested plan meets every limit";
  return (
    <div className="grid min-w-0 gap-3">
      <p role="status" className="font-medium">{title}</p>
      {(report.conflicts || []).map((names) => <p key={names.join("/")} className="text-sm break-words">Conflicting limits on {names.map(name => labels.get(name) || name).join(", ")}.</p>)}
      {(alternatives.length > 0 || witness) && <label className="grid gap-1 text-sm">View plan
        <Select value={selection} onChange={event => setSelection(event.target.value)}>
          <option value={report.best || ""}>{report.best ? "Recommended plan" : "Current plan"}</option>
          {alternatives.map((name, i) => <option key={name} value={name}>Alternative {i + 1}</option>)}
          {witness && <option value={selection}>Plan for the selected limit</option>}
        </Select>
      </label>}
      <div className="overflow-x-auto">
        <table className="w-full text-left text-sm tabular-nums">
          <thead><tr className="border-b">
            <th scope="col" className="py-2 pr-3">Metric</th><th scope="col" className="pr-3">Current</th>
            {selected && selected !== baseline && <th scope="col" className="pr-3">Projected</th>}
            <th scope="col">Effective limit</th>
          </tr></thead>
          <tbody>{metrics.map((m, i) => {
            const shown = selected?.metrics[i] || m;
            const check = shown.check;
            return <tr key={m.name} className="border-b">
              <th scope="row" className="py-2 pr-3 font-medium">{m.label}</th><td className="pr-3">{amount(m.total, m.unit)}</td>
              {selected && selected !== baseline && <td className="pr-3">{amount(shown.total, m.unit)}</td>}
              <td>{check ? <>{check.operator === "at_least" ? "At least" : "At most"} {amount(check.target, m.unit)} · {check.met ? "Met" : "Missed"}</> : "—"}</td>
            </tr>;
          })}</tbody>
        </table>
      </div>
      {selected?.steps?.length > 0 && <ul className="list-disc pl-5 text-sm" aria-label="Projected assignments">
        {selected.steps.map(step => <li className="break-words" key={JSON.stringify(step)}>{step.action} · {step.table} · Record {step.id}</li>)}
      </ul>}
      {report.limits?.length > 0 && <details className="text-sm">
        <summary className="cursor-pointer">Capacity and limit details</summary>
        <ul className="mt-2 grid gap-2">
          {report.limits.map(limit => {
            const metric = metrics.find(m => m.name === limit.name);
            return <li key={limit.name} className="break-words">
              <strong>{labels.get(limit.name)}</strong>{" "}
              {limit.attainable === undefined ? "Changing this limit alone cannot satisfy the other limits." :
                <>Attainable {amount(limit.attainable, metric?.unit)} with the other limits held fixed.</>}
              {limit.gap && limit.gap !== "0" ? <> Gap {amount(limit.gap, metric?.unit)}.</> : null}
              {limit.max_reserve !== undefined && <> Maximum reserve {amount(limit.max_reserve, metric?.unit)}.</>}
              {limit.required_limit !== undefined && <> Limit needed for this reserve {amount(limit.required_limit, metric?.unit)}.</>}
              {limit.witness && limit.witness !== selection && <div><Button type="button" variant="ghost" size="sm"
                onClick={() => setSelection(limit.witness)}>Show plan for this limit</Button></div>}
            </li>;
          })}
        </ul>
      </details>}
      <p className="text-xs text-muted-foreground">{report.trials} combinations tested. Results are projections. No capacity was booked.</p>
    </div>
  );
}

export function DocumentPlanBlock({ doc, block, frozen, onFailure }) {
  const [reserves, setReserves] = React.useState({});
  const [metrics, setMetrics] = React.useState(null);
  const [report, setReport] = React.useState(null);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const pending = React.useRef(null);
  React.useEffect(() => () => pending.current?.abort(), []);
  React.useEffect(() => {
    if (frozen) return;
    const abort = new AbortController();
    requestDocument({ action: "plan_metrics", id: doc.id, revision: doc.revision, block: block.id }, abort.signal)
      .then(rows => { if (!abort.signal.aborted) setMetrics(rows); })
      .catch(err => { if (!abort.signal.aborted) setError(err.message); });
    return () => abort.abort();
  }, [block.id, doc.id, doc.revision, frozen]);
  const runnable = Object.values(reserves).every(validReserve);
  if (frozen) return <p className="text-sm text-muted-foreground">Open the live document to compare plans.</p>;
  async function compare() {
    if (!runnable || pending.current) return;
    const abort = new AbortController();
    pending.current = abort;
    setError("");
    setReport(null);
    setBusy(true);
    try {
      const value = await requestDocument({ action: "compare_plans", id: doc.id, revision: doc.revision,
        block: block.id, reserves }, abort.signal);
      if (!abort.signal.aborted) setReport(value);
    } catch (err) {
      if (!abort.signal.aborted) {
        setError(err.message);
        onFailure?.(err);
      }
    } finally {
      if (!abort.signal.aborted) setBusy(false);
      if (pending.current === abort) pending.current = null;
    }
  }
  return (
    <div className="grid min-w-0 gap-3">
      <p className="text-sm text-muted-foreground">Test registered assignments against current data. Reserve changes apply to your preview.</p>
      {metrics && block.plan.measures.some(m => m.op) && <div className="grid gap-2 sm:grid-cols-2">
        {block.plan.measures.map((m, index) => m.op && <label key={m.metric_id} className="grid gap-1 text-sm">
          Reserve for {metrics[index].name}
          <span className="text-muted-foreground">{m.op === "gte" ? "Floor" : "Ceiling"} {amount(m.value, metrics[index].unit)}</span>
          <Input inputMode="numeric" value={reserves[m.metric_id] ?? m.reserve ?? ""} placeholder="0" maxLength={80} disabled={busy}
            onChange={event => {
              setReserves(old => ({ ...old, [m.metric_id]: event.target.value }));
              setReport(null);
              setError("");
            }} />
        </label>)}
      </div>}
      {!runnable && <p role="alert">Reserve must be a nonnegative whole number.</p>}
      <div><Button type="button" size="sm" disabled={busy || !runnable || !metrics} onClick={compare}>{busy ? "Comparing…" : "Compare plans"}</Button></div>
      {error && <p role="alert">{error}</p>}
      {report && <PlanResults report={report} />}
    </div>
  );
}
