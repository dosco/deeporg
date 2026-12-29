import React from "react";
import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { History } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { requestDocument } from "../services/agent";
import { describe, periodLabel } from "./DocumentComparison";

const label = p => "r" + p.revision + " · " + new Date(p.created_at).toLocaleString();
const later = (p,base) => p.created_at>base.created_at || (p.created_at===base.created_at && p.id>base.id);
const reasons = {
  dates: "The saved dates differ from this schedule.",
  source_or_filters: "The queries, metric or filters changed.",
  window: "This checkpoint has no matching period pair in the chosen time zone.",
  unchanged: "All selected values already match.",
  invalid_value: "An input is unavailable. Relative change needs a nonzero baseline.",
  calculation: "A destination sheet could not be recalculated.",
  invalid_edit: "The complete edit did not pass validation.",
  draft_failed: "The agent could not draft the complete update.",
};
function verdict(point) {
  if (point.action === "reuse") return "Reuse checkpoint";
  if (point.action === "review") return "Needs approval";
  if (point.action === "direct") return "Would update";
  if (point.outcome === "clear") return "Condition clear";
  if (point.outcome === "unavailable") return "Cannot compare";
  return "Skipped";
}

function ReplayPoint({point, draft, busy}) {
  const {change, changes = [], before_period:before, period} = point;
  const notes = changes.filter(row => row.kind === "note");
  const cells = changes.filter(row => row.kind !== "note");
  const pending = notes.some(note => !note.after);
  const match = point.outcome === "matched";
  return <details className="min-w-0 border-t border-border py-2" open={match && point.action !== "reuse"}>
    <summary className="cursor-pointer text-xs">
      <span className="font-medium">{label(point)}</span>
      <Badge className="ml-2" variant={changes.length ? "default" : "muted"}>{verdict(point)}</Badge>
      {change && <span className="mt-1 block break-words text-sm tabular-nums">{describe(change)}</span>}
    </summary>
    <div className="mt-2 grid min-w-0 gap-2 text-xs">
      <p className="break-words text-muted-foreground">{point.label} · {point.capture.slice(0,8)}</p>
      {period && <p>{before && before.from!==period.from && periodLabel(before)+" → "}{periodLabel(period)}</p>}
      {point.reason && <p>{reasons[point.reason] || "This run cannot update the document."}</p>}
      {point.action==="reuse" && <p>The selected reports repeat the preceding comparison. An unchanged successful run reuses its checkpoint.</p>}
      {cells.length>0 && <Table className="table-fixed text-left text-xs">
        <TableHeader><TableRow>
          <TableHead className="w-1/2">Cell</TableHead>
          <TableHead className="px-1 text-right">Before</TableHead>
          <TableHead className="px-1 text-right">After</TableHead>
        </TableRow></TableHeader>
        <TableBody>{cells.map(row=><TableRow key={row.block+"!"+row.cell}>
          <th scope="row" className="break-words py-1.5 font-medium">{row.title || row.block} · {row.cell}
            {row.kind==="formula" && <span className="block font-normal text-muted-foreground">Recalculated</span>}
          </th>
          <TableCell className="break-all px-1 py-1.5 text-right text-muted-foreground">{row.before ?? "—"}</TableCell>
          <TableCell className="break-all px-1 py-1.5 text-right font-medium">{row.after ?? "—"}</TableCell>
        </TableRow>)}</TableBody>
      </Table>}
      {point.more>0 && <p>{point.more} more formula results would change.</p>}
      {notes.map(note=><div key={note.block} className="grid min-w-0 gap-1 rounded-md bg-muted/50 p-2">
        <strong className="break-words">{note.title || note.block}</strong>
        <p className="whitespace-pre-wrap break-words text-muted-foreground">Before · {note.before}</p>
        {note.after && <p className="whitespace-pre-wrap break-words">Draft · {note.after}</p>}
      </div>)}
      {pending && <div className="flex flex-wrap items-center gap-2">
        <Button type="button" size="sm" variant="outline" disabled={!!busy} onClick={()=>draft(point.capture)}>
          {busy===point.capture ? "Drafting…" : "Preview note draft"}
        </Button>
        <span className="text-muted-foreground">Uses your agent budget for this checkpoint.</span>
      </div>}
    </div>
  </details>;
}

// The parent keys this component by every input that can affect a result.
// Drop older responses even if a provider finishes after cancellation.
function ReplayResults({report, request, onFailure}) {
  const [points,setPoints]=React.useState([]);
  const [busy,setBusy]=React.useState("");
  const [error,setError]=React.useState("");
  const active=React.useRef();
  React.useEffect(()=>()=>active.current?.abort(),[]);
  async function run(id) {
    const controller = new AbortController();
    active.current=controller;
    setBusy(id || "all");
    setError("");
    if (!id) setPoints([]);
    try {
      const replay = id ? {...request,captures:[id],draft:true} : request;
      const result=await requestDocument({...report,action:"replay",replay},controller.signal);
      if (controller.signal.aborted) return;
      if (result.head!==request.head || (id && result.points[0]?.capture!==id)) throw new Error("Document changed");
      setPoints(prev=>id ? prev.map(p=>p.capture===id ? result.points[0] : p) : result.points);
    } catch(e) {
      if (controller.signal.aborted) return;
      setPoints([]);
      onFailure(e);
      setError(e.status===409 ? "The document or schedule changed. Reopen the saved report." :
        "Could not replay these checkpoints. Check the baseline, dates, filters and current access.");
    } finally {
      if (!controller.signal.aborted) setBusy("");
    }
  }
  const matched=points.filter(p=>p.outcome==="matched").length;
  const approvals=points.filter(p=>p.action==="review").length;
  const updates=points.filter(p=>p.action==="direct").length;
  const summary=approvals ? (approvals===1 ? "1 needs approval" : approvals+" need approval") :
    updates ? (updates===1 ? "1 automatic update" : updates+" automatic updates") : "No changes";
  return <>
    <div className="flex flex-wrap items-center gap-2">
      <Button type="button" size="sm" variant="outline" disabled={!!busy || !request.captures.length} onClick={()=>run()}>
        {busy==="all" ? "Replaying…" : "Run replay"}
      </Button>
      <span className="text-xs text-muted-foreground">Uses saved figures only.</span>
    </div>
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    {points.length>0 && <div className="grid min-w-0">
      <p role="status" className="py-2 text-xs font-medium">{matched} of {points.length} matched · {summary}</p>
      {points.map(point=><ReplayPoint key={point.capture} point={point} draft={run} busy={busy}/>)}
    </div>}
  </>;
}

export function MaintenanceReplay({report, page, rule, expected, rolling, timezone, onFailure}) {
  const [history,setHistory]=React.useState(page);
  const reports=history.captures || [];
  const initial=reports.findIndex(r=>r.id===report.capture);
  const [base,setBase]=React.useState(()=>rolling ? null : reports[initial>0 ? initial : Math.min(8,reports.length-1)]);
  const samples=base ? reports.filter(r=>later(r,base)) : reports;
  const [chosen,setChosen]=React.useState(()=>samples.slice(0,8));
  const [loading,setLoading]=React.useState(false);
  const [error,setError]=React.useState(false);
  const active=React.useRef();
  React.useEffect(()=>()=>active.current?.abort(),[]);
  async function turn(older) {
    const controller=new AbortController();
    active.current=controller;
    setLoading(true);
    setError(false);
    try {
      const cursor=older ? {before_capture:reports.at(-1).id} : {after_capture:reports[0].id};
      const result=await requestDocument({action:"history",id:report.id,revision:report.revision,...cursor},controller.signal);
      if (!controller.signal.aborted) {
        if (result.head!==page.head) throw new Error("Document changed");
        setHistory(result);
      }
    } catch(e) {
      if (!controller.signal.aborted) {setError(true);onFailure(e);}
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }
  const options=base && !reports.some(r=>r.id===base.id) ? [base,...reports] : reports;
  const request={head:page.head,expected,rule,timezone,rolling:rolling || undefined,baseline:base?.id,captures:chosen.map(r=>r.id)};
  return <details className="min-w-0 rounded-lg border border-border bg-background px-3 py-2">
    <summary className="cursor-pointer font-medium"><History className="mx-1 inline size-4"/> Replay history</summary>
    <div className="mt-2 grid min-w-0 gap-3">
      <p className="text-xs text-muted-foreground">Test the rule against saved data. Each example starts at revision {page.head}. Replay leaves your document, schedule and approvals unchanged.</p>
      {rolling ? <p className="text-xs">Each report uses its recorded preceding period in {timezone}.</p> : base &&
        <label className="grid min-w-0 gap-1 text-xs">Replay baseline
          <Select compact className="w-full" value={base.id} onChange={e=>{
            const baseline=options.find(r=>r.id===e.target.value);
            setBase(baseline);
            setChosen(reports.filter(r=>later(r,baseline)).slice(0,8));
          }}>
            {options.map(r=><option key={r.id} value={r.id}>{label(r)}{r.id===report.capture ? " · This report" : ""}</option>)}
          </Select>
        </label>}
      {base && base.id!==report.capture && <p className="text-xs text-muted-foreground">This baseline is for replay only. The schedule uses the report you opened.</p>}
      <div className="grid gap-1">
        <div className="flex items-center justify-between gap-2 text-xs font-medium">
          <span>Checkpoints · {chosen.length} of 8 selected</span>
          {chosen.length>0 && <Button size="inline" variant="link" type="button" onClick={()=>setChosen([])}>Clear</Button>}
        </div>
        <div className="max-h-36 overflow-y-auto text-xs">
          {samples.map(r=>{
            const checked=chosen.some(p=>p.id===r.id);
            return <label key={r.id} className="flex items-center gap-2 rounded px-1 py-1.5 hover:bg-muted">
              <Input type="checkbox" checked={checked} disabled={!checked && chosen.length>=8}
                onChange={()=>setChosen(checked ? chosen.filter(p=>p.id!==r.id) : [...chosen,r])}/>
              {label(r)} · {r.id.slice(0,6)}
            </label>;
          })}
          {!samples.length && <p className="py-2 text-muted-foreground">{rolling ? "Save a completed period comparison to replay it." : "Select an earlier baseline or save another report with the same dates and filters."}</p>}
        </div>
        <div className="flex gap-3 text-xs text-brand">
          {history.has_older && <Button size="inline" variant="link" type="button" disabled={loading} onClick={()=>turn(true)}>Older checkpoints</Button>}
          {history.has_newer && <Button size="inline" variant="link" type="button" disabled={loading} onClick={()=>turn(false)}>Newer checkpoints</Button>}
        </div>
        {error && <p role="alert" className="text-xs text-destructive">Could not read history. Reopen this report.</p>}
      </div>
      {!error && <ReplayResults key={JSON.stringify(request)} request={request} report={report} onFailure={onFailure}/>}
    </div>
  </details>;
}
