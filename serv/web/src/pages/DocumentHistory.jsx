import React from "react";
import { Select } from "@/components/ui/select";
import { createPortal } from "react-dom";
import { Button } from "@/components/ui/button";
import { requestDocument } from "../services/agent";
import { ArrowRightLeft, BookOpenText, ChevronRight, Undo2, X } from "@/components/icons";
import { DocumentRecords } from "./DocumentRecords";
import { ImageBlock } from "./DocumentMedia";
import { Block, chartView } from "./DocumentBlock";
import { HistoryTrack, historyTime, Jump } from "./DocumentHistoryTrack";
import { pointOf, version } from "./documentTimeline";
import { formulaInputs } from "../../../../agent/document_formula.mjs";
import { completedPeriods, periodLabel } from "./DocumentComparison";

const value = x => x === undefined ? "—" : typeof x === "string" ? x : JSON.stringify(x);
const different = (a,b) => JSON.stringify(a) !== JSON.stringify(b);
const findBlock = (point,id) => point?.document.blocks.find(b=>b.id === id);
const name = b => b.title || b.field || b.id;
const query = (point,b) => point.document.definitions?.find(d=>d.id === b.source)?.query;
const result = (point,b) => point.snapshot?.results?.[b.source];
const cellValue = (point,b,cell) => {
  const saved = point.snapshot?.sheets?.[b.id];
  return saved?.errors?.[cell] ?? saved?.values?.[cell];
};
const period = point => point.capture ? point.snapshot.period : point.document.period;

// A definition has no historical rows. Never show the current data as if
// it were the result at the time of the edit.
function definition(view) {
  return {document:view.document,origin:view.origin};
}

function changed(before, after, id) {
  const a = findBlock(before,id), b = findBlock(after,id);
  if (!a) return "Added";
  if (!b) return "Removed";
  if (different(a,b) || query(before,a)!==query(after,b)) return "Edited";
  if (before.document.blocks.indexOf(a)!==after.document.blocks.indexOf(b)) return "Moved";
  if (!before.capture || !after.capture) return "";
  if (b.control && different(before.snapshot.inputs?.[b.control.variable],after.snapshot.inputs?.[b.control.variable])) return "Input changed";
  if (b.sheet && different(before.snapshot.sheets?.[id],after.snapshot.sheets?.[id])) return "Cells changed";
  if (b.kind==="metric") {
    if (different(result(before,a)?.rows[0]?.[a.field],result(after,b)?.rows[0]?.[b.field])) return "Value changed";
  } else if (b.source && different(result(before,a)?.rows,result(after,b)?.rows)) return "Rows changed";
  return "";
}

function CellTrace({point,block,cell,onCell}) {
  const raw=block.sheet.cells[cell];
  let inputs;
  try { inputs=formulaInputs(block.sheet,cell); } catch { /* A legacy expression can still be inspected. */ }
  const saved = addr => value(cellValue(point,block,addr));
  return <div className="grid min-w-0 gap-2">
    <code className="break-all">{cell} · {value(raw)}</code>
    {point.capture && <p>Recorded value · {saved(cell)}</p>}
    {block.sheet.formats?.[cell] && <p>Format · {block.sheet.formats[cell]}</p>}
    {!inputs && <p>Could not trace this formula.</p>}
    {inputs?.cells.length > 0 && <div className="flex max-h-40 flex-wrap items-center gap-1 overflow-auto">
      <span>Depends on</span>
      {inputs.cells.map(addr=><Button key={addr} size="sm" variant="outline" disabled={!Object.hasOwn(block.sheet.cells,addr)}
        onClick={()=>onCell(addr)}>{addr} · {point.capture ? saved(addr) : value(block.sheet.cells[addr])}</Button>)}
    </div>}
    {inputs?.fields.map((key,index)=><p key={index} className="break-words">Source column · {key}</p>)}
  </div>;
}

function pointLabel(point) {
  return (point.capture ? point.snapshot.checkpoint?.label : point.origin?.checkpoint?.label)
    || (point.capture ? "Data snapshot" : "Version " + point.document.revision);
}

function PointSummary({point,side,showTitle}) {
  const dates=period(point), window=point.snapshot?.window;
  const time=historyTime(point.capture ? point.snapshot.finished_at : point.origin?.created_at);
  return <div className="doc-point-summary">
    {side && <span className="doc-side">{side}</span>}
    {showTitle && <h2>{point.document.title}</h2>}
    <strong>{pointLabel(point)}</strong>
    <span>{[time,pointLabel(point)!=="Version "+point.document.revision && "Version "+point.document.revision].filter(Boolean).join(" · ")}</span>
      {window && <p>{completedPeriods[window.rolling]} · {window.zone} · As of {new Date(window.as_of).toLocaleString(undefined,{timeZone:window.zone})}</p>}
      {dates && <p>{periodLabel(dates)}</p>}
      {Object.entries(point.snapshot?.inputs || {}).map(([key,x])=><p key={key} className="break-words">{key} · {value(x)}</p>)}
  </div>;
}

function PointDetails({point}) {
  const checkpoint=point.capture ? point.snapshot.checkpoint : point.origin?.checkpoint;
  const policy=point.origin?.maintenance;
  return <div>
    <strong>{pointLabel(point)}</strong>
      {checkpoint?.source && <p>Source · {checkpoint.source}</p>}
      {!point.capture && point.origin?.author && <p>Edited by member {point.origin.author}</p>}
      {checkpoint?.blocks?.length>0 && <p className="break-words">Affected blocks · {checkpoint.blocks.join(", ")}</p>}
      {checkpoint?.kind==="policy" && policy && <div className="break-words">
        <p>{policy.purpose}</p>
        <p>Refresh · {policy.refresh} · Edits · {policy.edits} · Checkpoints · {policy.checkpoints==="on_change" ? "on change" : "always"}</p>
        {policy.protected?.length>0 && <p>Protected · {policy.protected.join(", ")}</p>}
      </div>}
  </div>;
}

function SectionContent({point,id,cell,onCell,showName,side,chart,valueDomain}) {
  const block=findBlock(point,id);
  if (!block) return <div className="doc-absent"><span className="doc-mobile-side">{side}</span>Absent from this version</div>;
  const data=result(point,block), review=point.snapshot?.review;
  return <div className="doc-section-body" data-kind={block.kind}>
    {side && <span className="doc-mobile-side">{side}</span>}
    {showName && <h4>{name(block)}</h4>}
    {block.image ? <ImageBlock block={block} view={point}/> :
      block.records ? <DocumentRecords block={block} view={point}/> :
      block.sheet ? <CellTrace point={point} block={block} cell={cell} onCell={onCell} /> :
      block.control ? <p>{point.capture ? value(point.snapshot.inputs?.[block.control.variable]) : "Default · "+value(block.control.default)}</p> :
      block.form ? <p className="doc-muted">Form · {block.form.title || block.id}</p> :
      block.kind==="markdown" || data ? <Block block={block} result={data} chart={chart} valueDomain={valueDomain} workspace/> :
      <p className="doc-muted">{block.kind==="metric" ? "Metric" : block.kind==="chart" ? block.mark==="bar" ? "Bar chart" : "Line chart" : "Table"}</p>}
    {data?.at_limit && <p className="doc-muted">Only the first {data.rows.length} rows were saved.</p>}
      {review?.rule.metric===block.id && <div className="grid gap-1 border-t pt-2">
        <p>Recorded check · {review.outcome}</p>
        <p>{review.rule.operator} {review.rule.threshold} · {review.change.before} → {review.change.after}
          {review.change.percent && " (" + review.change.percent + "%)"}</p>
        {review.finding && <p className="whitespace-pre-wrap break-words">{review.finding}</p>}
      </div>}
  </div>;
}

function SectionDetails({point,id,side}) {
  const block=findBlock(point,id);
  if (!block) return <div/>;
  const data=result(point,block);
  return <div className="grid min-w-0 content-start gap-1">
    {side && <strong>{side}</strong>}
      {block.source && <div className="grid min-w-0 gap-1">
        <span className="break-words">{block.source} · {[block.field,block.x,block.y,...(block.fields || [])].filter(Boolean).join(", ")}</span>
        {data && <details><summary className="cursor-pointer">Recorded rows · {data.rows.length}{data.at_limit && " · Limit reached"}</summary>
          <pre className="max-h-52 overflow-auto text-xs">{JSON.stringify(data.rows,null,2)}</pre>
        </details>}
        <details><summary className="cursor-pointer">Source query</summary>
          <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-all text-xs">{query(point,block)}</pre>
        </details>
      </div>}
      <details><summary className="cursor-pointer">Block definition</summary>
        <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-all text-xs">{JSON.stringify(block,null,2)}</pre>
      </details>
  </div>;
}

function HistorySection({first,second,id}) {
  const [address,setAddress]=React.useState("");
  const left=findBlock(first,id), right=findBlock(second,id);
  const change=second && changed(first,second,id);
  const keys=[...new Set([...Object.keys(left?.sheet?.cells || {}),...Object.keys(right?.sheet?.cells || {})])]
    .sort((a,b)=>a.localeCompare(b,undefined,{numeric:true}));
  const cell=keys.includes(address) ? address : keys[0];
  const changedCells=second ? keys.filter(key=>{
    const state=(frame,b)=>[b?.sheet?.cells[key],b?.sheet?.formats?.[key],b && cellValue(frame,b,key)];
    return different(state(first,left),state(second,right));
  }) : [];
  const renamed=left && right && name(left)!==name(right);
  const block=left || right;
  const title=block.title || (block.kind!=="markdown" && name(block));
  const sides=second && (change || block.kind!=="markdown") ? [first,second] : [first];
  const charts=sides.map(frame=>{
    const b=findBlock(frame,id);
    const data=b?.kind==="chart" && result(frame,b);
    return data?.rows?.length ? chartView(b,data) : null;
  });
  // Compare matching saved measures on a single scale, even when the ranges differ.
  const [a,b]=charts.map(chart=>chart?.plan);
  const aMeasure=a?.measure || a?.series?.[0], bMeasure=b?.measure || b?.series?.[0];
  let valueDomain;
  if (a?.chart && a.chart===b?.chart && aMeasure.name===bMeasure.name &&
      aMeasure.currency===bMeasure.currency && aMeasure.unit===bMeasure.unit && query(first,left)===query(second,right)) {
    const min=Math.min(a.domain.min,b.domain.min), max=Math.max(a.domain.max,b.domain.max);
    if (Number.isFinite(max-min)) valueDomain={min,max};
  }
  return <section className="doc-history-section" data-doc-block={id}>
    {(title || change || keys.length>0) && <div className="doc-section-title">
      {title && !renamed && <h3>{title}</h3>}
      {change && <span>{change}</span>}
      {keys.length>0 && <label>Cell
        <Select compact value={cell} onChange={e=>setAddress(e.target.value)}>
          {keys.map(key=><option key={key}>{key}</option>)}
        </Select>
      </label>}
      {changedCells.length>0 && <details className="doc-changed-cells">
        <summary>{changedCells.length} changed {changedCells.length===1 ? "cell" : "cells"}</summary>
        <div className="flex max-h-32 flex-wrap gap-1 overflow-auto">
          {changedCells.map(key=><Button key={key} size="sm" variant="ghost" onClick={()=>setAddress(key)}>{key}</Button>)}
        </div>
      </details>}
    </div>}
    <div className="doc-sides">
      {sides.map((point,i)=><SectionContent key={i} point={point} id={id} cell={cell} showName={renamed}
        onCell={setAddress} chart={charts[i]} valueDomain={valueDomain} side={sides.length>1 && (i ? "After" : "Before")}/>)}
    </div>
  </section>;
}

export default function DocumentHistory({view,onPoint,startPoint,onExit,onFailure,onRestore,onOpenReport,toolbar,timeline}) {
  const [head]=React.useState(view.head);
  const [confirm,setConfirm]=React.useState(false);
  const [showSources,setShowSources]=React.useState(false);
  const [point,setPoint]=React.useState(()=>view.capture ? view : definition(view));
  const [compare,setCompare]=React.useState(null);
  const [busy,setBusy]=React.useState(false);
  const [error,setError]=React.useState("");
  const active=React.useRef(null);
  React.useEffect(()=>()=>active.current?.abort(),[]);
  const id=view.document.id;
  const {index,reports,older,newer,more}=timeline;
  const current=pointOf(point), frozen=Boolean(point.capture);
  const revision=current.revision;
  const slot=index.indexOf(current);
  const order=capture=>reports.findIndex(r=>r.id===capture);
  const reportIndex=frozen ? order(point.capture) : -1;
  const canCompare=frozen ? reports.length>1 || older || newer : head>1;

  async function seek(target,startCompare=false) {
    active.current?.abort();
    const controller=new AbortController();
    active.current=controller;
    setConfirm(false);
    setBusy(true);
    setError("");
    try {
      if (target.page) {
        const back=target.page==="older";
        let next=await more(back);
        if (!controller.signal.aborted && !next && startCompare && (back ? newer : older)) next=await more(!back);
        if (controller.signal.aborted || !next) return;
        target={capture:next.id,revision:next.revision};
      }
      const {revision,capture}=target;
      const cmd=capture ? {id,action:"frozen",revision,capture} : {id,action:"revision",revision};
      const next=await requestDocument(cmd,controller.signal);
      if (controller.signal.aborted) return;
      if (Boolean(capture)!==frozen) setCompare(null);
      else if (startCompare || (compare && pointOf(compare).key===pointOf(next).key)) setCompare(point);
      setPoint(capture ? next : definition(next));
    } catch(e) {
      if (controller.signal.aborted) return;
      onFailure(e);
      setError("Could not open that point in history.");
    } finally { if (!controller.signal.aborted) setBusy(false); }
  }

  // A comparison always uses like evidence. Skip text-only revisions when
  // comparing recorded values, and never run a query to fill in missing data.
  function neighbor(step,matching) {
    const atBoundary=frozen && (step<0 ? reportIndex===0 && older : reportIndex===reports.length-1 && newer);
    if (!matching && !atBoundary) return index.at(slot+step);
    if (!frozen) return revision+step>=1 && revision+step<=head ? version(revision+step) : null;
    const report=reports[reportIndex+step];
    if (report) return {revision:report.revision,capture:report.id};
    if (step<0 ? older : newer) return {page:step<0 ? "older" : "newer"};
  }
  const earlier=neighbor(-1,compare), later=neighbor(1,compare);
  function jump(item) {
    if (item.key!==current.key) void seek(item);
  }
  React.useEffect(()=>{
    if (startPoint && startPoint.key!==pointOf(view).key) void seek(startPoint);
  },[startPoint]);
  React.useLayoutEffect(()=>{
    onPoint?.({revision,title:point.document.title,capture:point.capture,compare:Boolean(compare)});
  },[point,onPoint,compare]);
  const before=compare && (frozen ? order(compare.capture)<reportIndex : compare.document.revision<revision);
  const [first,second]=before ? [compare,point] : [point,compare];
  const ids=[...new Set([...point.document.blocks,...(compare?.document.blocks || [])].map(block=>block.id))];
  const differentInputs=second && (different(period(first),period(second)) || different(first.snapshot?.inputs,second.snapshot?.inputs));
  const showTitles=second && first.document.title!==second.document.title;
  const controls=<nav aria-label="Time travel controls" className="doc-travel-bar">
    <div className="doc-selected" aria-live="polite">
      {frozen ? compare ? "Data snapshots" : "Data snapshot" : head>12
        ? <Jump key={revision} head={head} current={current} onJump={jump} disabled={busy}>Version {revision}</Jump>
        : "Version "+revision}
    </div>
    <div className="doc-steps">
      <Button variant="ghost" size="toolbar" type="button" aria-label="Earlier" title="Earlier" disabled={busy || !earlier} onClick={()=>seek(earlier)}>
        <ChevronRight size={16} className="rotate-180"/>
      </Button>
      <HistoryTrack timeline={timeline} current={current} pinned={compare && pointOf(compare).key} disabled={busy} onJump={jump}/>
      <Button variant="ghost" size="toolbar" type="button" aria-label="Later" title="Later" disabled={busy || !later} onClick={()=>seek(later)}><ChevronRight size={16}/></Button>
    </div>
    {canCompare && <Button variant="ghost" size="toolbar" className="doc-compare" type="button" disabled={busy} aria-pressed={Boolean(compare)}
      title={compare ? "Show only the selected version" : frozen ? "Compare saved data" : "Compare document edits"}
      onClick={()=>compare ? setCompare(null) : seek(neighbor(-1,true) || neighbor(1,true),true)}>
      <ArrowRightLeft size={16}/>Compare
    </Button>}
    {frozen && onOpenReport && !compare && <Button variant="ghost" size="toolbar" type="button" aria-label="Open report" title="Open report" disabled={busy} onClick={()=>onOpenReport(point)}><BookOpenText size={16}/><span>Open report</span></Button>}
    {!frozen && onRestore && !compare && revision<head && <Button variant="ghost" size="toolbar" type="button" disabled={busy} aria-label="Restore as new revision" title="Restore as new version" onClick={()=>setConfirm(!confirm)}>
      <Undo2 size={15}/><span>Restore</span>
    </Button>}
    {!toolbar && <Button variant="ghost" size="toolbar" type="button" aria-label="Return to document" title="Return to document" onClick={onExit}><X size={17}/></Button>}
    {confirm && <div className="doc-confirm" role="group" aria-label="Restore version">
      {view.head!==head ? <p>The document changed. Reopen history to review the latest revision.</p> : <>
        <p>Restore version {revision} as version {head+1}? Anyone with live access will see the restored contents. Queries will refresh, saved reports will stay unchanged and schedules for older versions will pause on their next run.</p>
        <Button size="sm" disabled={busy} onClick={()=>onRestore(head,revision)}>Create revision {head+1}</Button>
      </>}
      <Button size="sm" variant="ghost" onClick={()=>setConfirm(false)}>Cancel</Button>
    </div>}
  </nav>;

  const sides=second ? [first,second] : [first];
  return <section aria-label="Time travel" className="doc-time-travel">
    {toolbar ? createPortal(controls,toolbar) : controls}
    {busy && <p className="sr-only" role="status">Opening history…</p>}
    {error && <p role="alert">{error}</p>}
    <div className="doc-sides" aria-live="polite">
      {sides.map((frame,i)=><PointSummary key={i} point={frame} showTitle={showTitles} side={second && (i ? "After" : "Before")}/>)}
    </div>
    {!frozen && point.document.blocks.some(b=>b.source) && <p className="doc-muted">Versions keep the text and settings.{!!reports.length && " Select a chart on the timeline to see the figures saved at the time."}</p>}
    {differentInputs && <p>Dates or filters differ. Check both sets of inputs before interpreting a change.</p>}
    {second && !ids.some(id=>changed(first,second,id)) && <p className="doc-muted">No section changes.</p>}
    {ids.map(id=><HistorySection key={id} first={first} second={second} id={id}/>)}
    <details className="doc-history-sources" onToggle={event=>setShowSources(event.currentTarget.open)}>
      <summary>Sources and definitions</summary>
      {showSources && <>
      <div><div className="doc-sides">{sides.map((frame,i)=><PointDetails key={i} point={frame}/>)}</div></div>
      {ids.map(id=><div key={id}>
        <h4>{name(findBlock(point,id)||findBlock(compare,id))}</h4>
        <div className="doc-sides">
          {sides.map((frame,i)=><SectionDetails key={i} point={frame} id={id} side={second && (i ? "After" : "Before")}/>)}
        </div>
      </div>)}
      </>}
    </details>
  </section>;
}
