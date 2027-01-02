import React from "react";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { fetchJSON } from "@/services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";

const rowName = row => [row.schema, row.table].filter(Boolean).join(".") + " ID " + row.id;
const names = rows => rows.map(rowName).join(", ");
const choiceLabel = choice => choice.assignments?.join(", ") || "Keep current assignments";
const bound = check => check.operator === "at_most" ? "at most" : "at least";

// Deliberately ephemeral. A private plan is re-authorized on every inspection,
// including when moving between pages. Never hydrate records from a message.
export function PlanReview({ thread, message }) {
  const identity = useOperatorIdentity();
  return <Inspector key={JSON.stringify([operatorIdentityKey(identity), thread, message])}
    thread={thread} message={message} account={identity.accountId}/>;
}

function Inspector({ thread, message, account }) {
  const [section, setSection] = React.useState("math");
  const [view, setView] = React.useState(null);
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState("");
  const [draft, setDraft] = React.useState(null);
  const [applied, setApplied] = React.useState(null);
  const active = React.useRef(null);
  const clear = React.useCallback(() => {
    active.current?.abort();
    active.current = null;
    setPending(false);
    setError("");
    setView(null);
    setSection("math");
    setDraft(null);
    setApplied(null);
  }, []);
  React.useEffect(() => {
    const hide = () => { if (document.hidden) clear(); };
    document.addEventListener("visibilitychange", hide);
    return () => { active.current?.abort(); document.removeEventListener("visibilitychange", hide); };
  }, [clear]);

  async function inspect(options = {}, change = applied) {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    setPending(true);
    setError("");
    try {
      const result = await fetchJSON("/api/v1/agent/metrics?view=plan", {
        method: "POST", headers: { "Content-Type": "application/json" }, account, signal: controller.signal,
        body: JSON.stringify({ thread, message, ...(change && { snapshot: view.snapshot, variation: change }), ...options }),
      });
      if (controller.signal.aborted) return;
      const initial = { limits: {}, unavailable: result.protection.unavailable || [] };
      if (!change) setSection("math");
      setView(result);
      setDraft(change || initial);
      setApplied(change || initial);
    } catch (e) {
      if (!controller.signal.aborted) {
        setView(null);
        setApplied(null);
        setDraft(null);
        setError(e.status === 409 ? "The records changed. Verify again to start a fresh comparison." : "Unable to verify this plan with current data and access.");
      }
    } finally {
      if (active.current === controller) setPending(false);
    }
  }

  if (!view) return <div className="space-y-2">
    <Button type="button" size="sm" variant="outline" disabled={pending} onClick={() => inspect({}, null)}>
      {pending ? "Checking the records…" : "Show me…"}
    </Button>
    {error && <div role="alert" className="text-sm text-destructive">{error}</div>}
  </div>;

  const p = view.protection;
  const choice = view.choices.find(c => c.name === view.choice);
  const metric = choice.metrics.find(m => m.name === view.measure);
  const dirty = draft !== applied;
  const original = view.choices[0].metrics;
  const shown = view.records || [];
  const inspectPage = offset => inspect({ choice: view.choice, measure: view.measure, offset });
  return <section aria-label="Plan evidence" aria-busy={pending}
    className="min-w-0 space-y-4 rounded-xl border border-input p-4 text-sm tabular-nums">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="font-semibold">Plan evidence</h3>
      <div className="flex gap-1">
        <Button type="button" variant="outline" size="sm" disabled={pending} onClick={() => inspect({}, null)}>Verify original again</Button>
        <Button type="button" variant="rail" size="sm" onClick={clear}>Close</Button>
      </div>
    </div>
    <div aria-live="polite" className="space-y-1">
      <div className={view.matches ? "text-muted-foreground" : "font-semibold"}>
        {view.matches ? "The original search still matches." : "Evidence changed since the answer. Showing a fresh search."}
      </div>
      <div className="text-base font-semibold">{p.remaining} feasible {p.remaining === 1 ? "plan" : "plans"} · {p.before} before adjustments</div>
      {p.required?.length > 0 && <div>Every remaining plan requires {names(p.required)}.</div>}
      {p.conflicts?.map((group, i) => <div key={i}>Blocking exclusions — {names(group)}</div>)}
      {p.restore?.map((group, i) => <div key={i}>One way to restore a plan is to allow {names(group)}.</div>)}
      {view.limits?.map(l => l.gap && l.gap !== "0" && <div key={l.name}>
        Holding the other limits fixed, {view.formulas[l.name]} needs a change of {l.gap} {original.find(m => m.name === l.name).unit}.
      </div>)}
    </div>
    <div role="group" aria-label="Show me" className="flex flex-wrap gap-1">
      {[["math", "Show me the math"], ["why", "Why this plan?"], ["limits", "What if…"]].map(([key, label]) =>
        <Button type="button" key={key} size="sm" variant={section === key ? "secondary" : "ghost"}
          aria-pressed={section === key} onClick={() => setSection(key)}>{label}</Button>)}
    </div>
    {section === "limits" ? <>
    <form className="space-y-3 rounded-lg bg-muted p-3" onSubmit={event => { event.preventDefault(); inspect(view.can_remember ? { remember: true } : {}, draft); }}>
      <fieldset disabled={pending} className="min-w-0 space-y-2">
        <legend className="font-medium">Try different limits</legend>
        {original.filter(m => m.check).map(m => {
          const limit = view.limits.find(l => l.name === m.name);
          return <label key={m.name} className="flex flex-wrap items-center justify-between gap-2">
            <span>{m.label} · {bound(m.check)}{m.unit !== "number" && " (" + m.unit + ")"}{limit.reserve && " · reserved " + limit.reserve}</span>
            <input required pattern="0|-?[1-9][0-9]*" maxLength={80} aria-label={m.label}
              className="w-32 max-w-full rounded-md border border-input bg-background px-2 py-1 text-right"
              value={draft.limits[m.name] ?? limit.original ?? m.check.target}
              onChange={event => setDraft({ ...draft, limits: { ...draft.limits, [m.name]: event.target.value } })}/>
          </label>;
        })}
        {view.candidates?.length > 0 && <>
          <div className="font-medium">Unavailable for new assignments</div>
          <div className="flex flex-wrap gap-3">{view.candidates.map(row => {
            const checked = draft.unavailable.some(v => rowName(v) === rowName(row));
            return <label key={rowName(row)} className="flex items-center gap-2">
              <input type="checkbox" checked={checked} disabled={!checked && draft.unavailable.length >= 4}
                onChange={() => setDraft({ ...draft, unavailable: checked ? draft.unavailable.filter(v => rowName(v) !== rowName(row)) : [...draft.unavailable, row] })}/>
              {rowName(row)}
            </label>;
          })}</div>
        </>}
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" type="submit" disabled={!dirty}>{pending ? "Checking…" : "Compare"}</Button>
          <span className="text-xs">{dirty ? "Results below still use the last checked inputs." : "Simulation only. No source records change."}</span>
        </div>
      </fieldset>
      {view.can_remember && <p className="text-xs text-muted-foreground">Up to 12 comparisons stay with this answer. Details are recalculated on demand.</p>}
    </form>
    {view.history?.length > 0 && <details>
      <summary className="cursor-pointer font-medium">Previous comparisons ({view.history.length})</summary>
      <ol className="mt-2 space-y-2">{view.history.map(h => <li key={h.at} className="border-t py-2">
        <time className="text-xs text-muted-foreground" dateTime={h.at}>{new Date(h.at).toLocaleString()}</time>
        {h.variation ? <>
          <div>{Object.entries(h.variation.limits || {}).map(([key, value]) => {
            const m = original.find(item => item.name === key);
            return <div key={key}>{m.label} · {bound(m.check)} {value} {m.unit}</div>;
          })}</div>
          {h.variation.unavailable?.length > 0 && <div>Unavailable · {names(h.variation.unavailable)}</div>}
          <div>{h.remaining} feasible {h.remaining === 1 ? "plan" : "plans"}</div>
          <Button type="button" size="sm" variant="outline" disabled={pending}
            onClick={() => inspect({}, { limits: {}, unavailable: [], ...h.variation })}>Recheck comparison</Button>
        </> : <div>Evidence changed. Earlier details are unavailable.</div>}
      </li>)}</ol>
    </details>}
    </> : <>
    {dirty && <div role="status">Showing the last verified inputs. Compare your edits under What if…</div>}
    <fieldset disabled={pending} className="min-w-0 space-y-3">
      <legend className="font-medium">Inspect a plan</legend>
      <Select aria-label="Plan" className="w-full" compact
        value={view.choice} onChange={event => inspect({ choice: event.target.value, measure: view.measure })}>
        {view.choices.map(c => <option key={c.name} value={c.name}>
          {c.name === view.best ? "Best" : c.eligible ? "Fits" : "Rejected"} · {choiceLabel(c)}
        </option>)}
      </Select>
      <div className="break-words">{choiceLabel(choice)} · Cost {choice.cost}</div>
      <div className="space-y-1">{choice.metrics.map(m => <label key={m.name} className="flex items-start gap-2 py-1">
        <input type="radio" className="mt-1" checked={m === metric} onChange={() => inspect({ choice: view.choice, measure: m.name })}/>
        <span>{m.label} · {m.total} {m.unit !== "number" && m.unit}
          {m.check && " · " + bound(m.check) + " " + m.check.target + (m.check.met ? " · met" : " · missed by " + m.check.gap)}
          {m.prefer && (m.prefer === "max" ? " · maximize" : " · minimize")}
        </span>
      </label>)}</div>
      {section === "why" ? <PlanReasons view={view} /> : <>
      <div className="space-y-1">
        <div className="font-medium break-words">{view.formulas[view.measure]}</div>
        <div>{view.total_rows} {view.total_rows === 1 ? "record" : "records"} in the comparison · Total {metric.total} {metric.unit !== "number" && metric.unit} · Change {metric.delta}</div>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full text-right">
          <thead><tr><th className="text-left">Record ID</th><th>Before</th><th>After</th><th>Change</th></tr></thead>
          <tbody>{shown.map((row,i) => <tr key={i} className="border-t border-input">
            <td className="py-1 text-left">{row.id}</td><td>{row.before ?? "—"}</td><td>{row.after ?? "—"}</td><td>{row.delta ?? "—"}</td>
          </tr>)}</tbody>
        </table>
      </div>
      {view.total_rows > 25 && <div className="flex flex-wrap items-center justify-between gap-2">
        <Button type="button" variant="outline" size="sm" disabled={!view.offset} onClick={() => inspectPage(view.offset-25)}>Previous</Button>
        <span>{view.offset+1}–{view.offset+shown.length} of {view.total_rows}</span>
        <Button type="button" variant="outline" size="sm" disabled={view.offset+shown.length >= view.total_rows} onClick={() => inspectPage(view.offset+25)}>Next</Button>
      </div>}
      <div className="text-xs text-muted-foreground">A dash means no contribution.</div>
      </>}
      <div className="text-xs text-muted-foreground">Bounds must hold together. Preferences apply in order, then lower cost and fewer assignments. Search includes up to {view.max_steps} initially available assignments on visible records.</div>
    </fieldset>
    </>}
  </section>;
}

function PlanReasons({ view }) {
  const best = view.choices.find(c => c.name === view.best);
  const other = view.choices.filter(c => c !== best);
  const reason = c => {
    const comparison = c.comparison;
    if (!c.eligible) return c.metrics.filter(m => m.check && !m.check.met)
      .map(m => m.label + " misses by " + m.check.gap + (m.unit === "number" ? "" : " " + m.unit)).join(", ");
    if (comparison.reason === "preference") {
      const winning = best.metrics.find(m => m.name === comparison.measure);
      const alternative = c.metrics.find(m => m.name === comparison.measure);
      return winning.label + (winning.prefer === "max" ? " is lower" : " is higher") +
        " (" + alternative.total + " vs " + winning.total + ").";
    }
    if (comparison.reason === "cost") return "Higher cost (" + c.cost + " vs " + best.cost + ").";
    if (comparison.reason === "steps") return "More assignments at the same cost.";
    return "Tied. The first plan in the search wins.";
  };
  return <div className="space-y-2">
    <div className="font-medium">{best ? "Best fit · " + choiceLabel(best) : "No plan meets every limit"}</div>
    {other.length === 0 && <div>No other eligible assignments to compare.</div>}
    <ol className="max-h-60 space-y-2 overflow-auto">{other.map(c =>
      <li className="border-t pt-2" key={c.name}>
        <div>{choiceLabel(c)}</div>
        <div className="text-muted-foreground">{reason(c)}</div>
      </li>)}</ol>
  </div>;
}
