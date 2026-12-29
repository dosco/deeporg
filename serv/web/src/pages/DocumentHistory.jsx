import React from "react";
import { Button } from "@/components/ui/button";
import { requestDocument } from "../services/agent";
import { HistoryTrack } from "./DocumentHistoryTrack";
import { formulaInputs } from "../../../../agent/document_formula.mjs";
import { completedPeriods, periodLabel } from "./DocumentComparison";

const field = "min-w-0 max-w-full rounded-md border border-border bg-background px-2 py-1.5";
const stamp = date => new Date(date).toLocaleString();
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

function Frame({point,id,cell,onCell,label,showTitle}) {
  const block=findBlock(point,id), dates=period(point);
  const data=block && result(point,block);
  const window=point.snapshot?.window;
  const review=point.snapshot?.review;
  const checkpoint=point.capture ? point.snapshot.checkpoint : point.origin?.checkpoint;
  const policy=point.origin?.maintenance;
  return <article className="grid min-w-0 content-start gap-2 rounded-lg border p-3">
    <h4 className="font-semibold">{label} · Revision {point.document.revision}</h4>
    {showTitle && <p className="break-words">{point.document.title}</p>}
    <div className="grid gap-1 text-xs text-muted-foreground">
      {checkpoint && <p className="break-words font-medium text-foreground">{checkpoint.label} · {checkpoint.source}</p>}
      {checkpoint?.blocks?.length>0 && <p className="break-words">Affected blocks · {checkpoint.blocks.join(", ")}</p>}
      {checkpoint?.kind==="policy" && policy && <div className="break-words">
        <p>{policy.purpose}</p>
        <p>Refresh · {policy.refresh} · Edits · {policy.edits} · Checkpoints · {policy.checkpoints==="on_change" ? "on change" : "always"}</p>
        {policy.protected?.length>0 && <p>Protected · {policy.protected.join(", ")}</p>}
      </div>}
      {!point.capture && point.origin && <p>Edited {stamp(point.origin.created_at)} by member {point.origin.author}</p>}
      {point.capture && <p>Captured {stamp(point.snapshot.finished_at)}</p>}
      {window && <p>{completedPeriods[window.rolling]} · {window.zone} · As of {new Date(window.as_of).toLocaleString(undefined,{timeZone:window.zone})}</p>}
      {dates && <p>{periodLabel(dates)}</p>}
      {Object.entries(point.snapshot?.inputs || {}).map(([key,x])=><p key={key} className="break-words">{key} · {value(x)}</p>)}
    </div>
    {!block ? <p>This block is absent.</p> : <>
      <h5 className="break-words border-t pt-2 font-medium">{name(block)} · {block.kind}</h5>
      {block.text && <p className="whitespace-pre-wrap break-words">{block.text}</p>}
      {block.control && <p>Default · {value(block.control.default)}</p>}
      {block.sheet && <CellTrace point={point} block={block} cell={cell} onCell={onCell} />}
      {block.kind==="metric" && data && <p className="break-words text-xl font-semibold tabular-nums">{value(data.rows[0]?.[block.field])}</p>}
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
      {review?.rule.metric===block.id && <div className="grid gap-1 border-t pt-2">
        <p>Recorded check · {review.outcome}</p>
        <p>{review.rule.operator} {review.rule.threshold} · {review.change.before} → {review.change.after}
          {review.change.percent && " (" + review.change.percent + "%)"}</p>
        {review.finding && <p className="whitespace-pre-wrap break-words">{review.finding}</p>}
      </div>}
    </>}
  </article>;
}

export default function DocumentHistory({view,onPoint,startRevision,reportPage,onExit,onFailure,onRestore}) {
  const [head]=React.useState(view.head);
  const [confirm,setConfirm]=React.useState(false);
  const [point,setPoint]=React.useState(()=>view.capture ? view : definition(view));
  const [previous,setPrevious]=React.useState(null);
  const [pin,setPin]=React.useState(null);
  const [watch,setWatch]=React.useState("");
  const [address,setAddress]=React.useState("");
  const [busy,setBusy]=React.useState(false);
  const [error,setError]=React.useState("");
  const active=React.useRef(null);
  React.useEffect(()=>()=>active.current?.abort(),[]);
  const id=view.document.id;
  const [page,setPage]=React.useState(()=>{
    // A deep link can be much older than the first page. Seek relative
    // to it instead of jumping directly from it to the latest reports.
    if (view.capture && !reportPage.captures?.some(r=>r.id===view.capture)) {
      return {captures:[{revision:view.document.revision,id:view.capture,created_at:view.snapshot.finished_at}],has_older:true,has_newer:true};
    }
    return reportPage;
  });
  const history=React.useMemo(()=>(page.captures || []).slice().reverse(),[page]);
  const frozen=Boolean(point.capture);
  const index=frozen ? history.findIndex(r=>r.id===point.capture)+1 : point.document.revision;
  const max=frozen ? history.length : view.head;

  async function seek(position, report=frozen) {
    let capture=report ? history[position-1] : null;
    let nextPage;
    active.current?.abort();
    const controller=new AbortController();
    active.current=controller;
    setConfirm(false);
    setBusy(true);
    setError("");
    try {
      if (report && !capture) {
        const older=position<1;
        const cursor=older ? {before_capture:history[0].id} : {after_capture:history.at(-1).id};
        nextPage=await requestDocument({id,action:"history",revision:head,...cursor},controller.signal);
        if (controller.signal.aborted) return;
        capture=older ? nextPage.captures?.[0] : nextPage.captures?.at(-1);
        if (!capture) {
          setPage({...page,[older?"has_older":"has_newer"]:false});
          return;
        }
      }
      const cmd=report ? {id,action:"frozen",revision:capture.revision,capture:capture.id} : {id,action:"revision",revision:position};
      const next=await requestDocument(cmd,controller.signal);
      if (controller.signal.aborted) return;
      if (report!==frozen) {
        setPin(null);
        setPrevious(null);
      } else setPrevious(point);
      if (nextPage) setPage(nextPage);
      setPoint(report ? next : definition(next));
    } catch(e) {
      if (controller.signal.aborted) return;
      onFailure(e);
      setError("Could not open that point in history.");
    } finally { if (!controller.signal.aborted) setBusy(false); }
  }

  React.useEffect(()=>{
    if (startRevision && (view.capture || startRevision!==view.document.revision)) void seek(startRevision,false);
  },[startRevision]);
  React.useLayoutEffect(()=>{onPoint?.({revision:point.document.revision,title:point.document.title,capture:point.capture});},[point,onPoint]);
  const before=pin || previous;
  const blocks=React.useMemo(()=>{
    const ids=new Set([...point.document.blocks,...(before?.document.blocks || [])].map(b=>b.id));
    return [...ids].map(id=>({id,title:name(findBlock(point,id)||findBlock(before,id)),change:before && changed(before,point,id)}));
  },[point,before]);
  const selected=blocks.find(b=>b.id===watch) || blocks.find(b=>b.change) || blocks[0];
  const cells=frame=>findBlock(frame,selected?.id)?.sheet?.cells || {};
  const keys=[...new Set([...Object.keys(cells(point)),...Object.keys(cells(before))])].sort((a,b)=>a.localeCompare(b,undefined,{numeric:true}));
  const cell=keys.includes(address) ? address : keys[0];
  const changedCells=before ? keys.filter(key=>{
    const state=frame=>{
      const b=findBlock(frame,selected?.id);
      return [b?.sheet?.cells[key],b?.sheet?.formats?.[key],b && cellValue(frame,b,key)];
    };
    return different(state(before),state(point));
  }) : [];
  const differentInputs=before && (different(period(point),period(before)) || different(point.snapshot?.inputs,before.snapshot?.inputs));
  const variable = frozen ? "report" : "revision";
  const firstRevision = Math.max(1, Math.min(index - 11, head - 23));
  const points = frozen
    ? history.map((report, position) => ({
      key: position + 1,
      label: (report.id === point.capture ? point : report.id === pin?.capture ? pin : null)?.snapshot?.checkpoint?.label ||
        "Saved report " + (position + 1),
      meta: "Revision " + report.revision + " · " + stamp(report.created_at),
    }))
    : Array.from({length: Math.min(24, head)}, (_, offset) => {
      const revision = firstRevision + offset;
      const saved = revision === index ? point : revision === pin?.document.revision ? pin : null;
      return {key: revision, label: "Revision " + revision, meta: saved?.origin?.checkpoint?.label};
    });
  const showTitles = Boolean(before && before.document.title !== point.document.title);
  const pinned = pin && (frozen ? history.findIndex(report => report.id === pin.capture) + 1 : pin.document.revision);

  return <section aria-label="Time travel" className="doc-time-travel grid min-w-0 gap-3 text-sm">
    <div className="doc-travel-bar">
      <h3 className="text-base font-semibold">Time travel</h3>
      <div role="group" aria-label="History type" className="doc-tabs">
        <button type="button" aria-pressed={!frozen} disabled={busy} onClick={() => frozen && seek(point.document.revision,false)}>Revisions</button>
        <button type="button" aria-pressed={frozen} disabled={busy || !history.length} onClick={() => !frozen && seek(history.length,true)}>Saved reports</button>
      </div>
      <HistoryTrack points={points} current={index} pinned={pinned} disabled={busy}
        onJump={position => { if (position !== index) void seek(position); }} />
      <Button size="sm" variant="ghost" disabled={busy || index <= 1 && !(frozen && page.has_older)} onClick={() => seek(index-1)}>Earlier</Button>
      <Button size="sm" variant="ghost" disabled={busy || index >= max && !(frozen && page.has_newer)} onClick={() => seek(index+1)}>Later</Button>
      <span className="tabular-nums text-xs text-muted-foreground">{index} of {max}{frozen && (page.has_newer || page.has_older) ? " on this page" : ""}</span>
      <Button size="sm" variant="ghost" onClick={onExit}>Return to document</Button>
    </div>
    {frozen && (page.has_newer || page.has_older) && <div className="flex justify-between gap-2">
      <Button size="sm" variant="ghost" disabled={!page.has_older || busy} onClick={()=>seek(0)}>Older reports</Button>
      <Button size="sm" variant="ghost" disabled={!page.has_newer || busy} onClick={()=>seek(max+1)}>Newer reports</Button>
    </div>}
    <div className="doc-travel-inspect">
      {!frozen && head > points.length && <form className="doc-travel-jump" onSubmit={event => {
        event.preventDefault();
        const position = Number(new FormData(event.currentTarget).get("revision"));
        if (position >= 1 && position <= head && position !== index) void seek(position,false);
      }}>
        <input className={field} aria-label="Jump to revision" name="revision" type="number" min="1" max={head} required key={index} defaultValue={index} />
        <Button size="sm" variant="ghost" disabled={busy} type="submit">Jump</Button>
      </form>}
      <label className="grid min-w-0 flex-1 gap-1">Watch block
        <select className={field} value={selected?.id} onChange={e=>{setWatch(e.target.value);setAddress("");}}>
          {blocks.map(b=><option key={b.id} value={b.id}>{b.title}{b.change && " · "+b.change}</option>)}
        </select>
      </label>
      {!!keys.length && <label className="grid gap-1">Watch cell
        <select className={field} value={cell} onChange={e=>setAddress(e.target.value)}>
          {keys.map(key=><option key={key}>{key}</option>)}
        </select>
      </label>}
      <Button className="self-end" size="sm" variant="outline" disabled={busy} onClick={()=>setPin(pin?null:point)}>{pin?"Unpin":"Pin this "+variable}</Button>
    </div>
    {busy && <p role="status">Opening history…</p>}
    {error && <p role="alert">{error}</p>}
    {before && !blocks.some(b => b.change) && <p>No block changes.</p>}
    {changedCells.length > 0 && <details className="doc-changed-cells">
      <summary>{changedCells.length} changed {changedCells.length === 1 ? "cell" : "cells"}</summary>
      <div className="flex max-h-32 flex-wrap gap-1 overflow-auto">
        {changedCells.map(key => <Button key={key} size="sm" variant="ghost" onClick={() => setAddress(key)}>{key}</Button>)}
      </div>
    </details>}
    {differentInputs && <p>Dates or filters differ. Check both sets of inputs before interpreting a change.</p>}
    <div className={"grid min-w-0 gap-2 "+(before ? "sm:grid-cols-2" : "")}>
      {before && <Frame label={pin?"Pinned":"Previous step"} point={before} showTitle={showTitles} id={selected?.id} cell={cell} onCell={setAddress}/>}
      <Frame label="Selected" point={point} showTitle={showTitles} id={selected?.id} cell={cell} onCell={setAddress}/>
    </div>
    {!frozen && onRestore && index<head && <div className="grid justify-items-start gap-2 border-t pt-3">
      {view.head!==head ? <p>The document changed. Reopen history to review the latest revision.</p>
        : confirm ? <>
          <p>Restore revision {index} as revision {head+1}? Anyone with live access will see the restored contents. Queries will refresh, saved reports will stay unchanged and schedules for older revisions will pause on their next run.</p>
          <div className="flex gap-2">
            <Button size="sm" disabled={busy} onClick={()=>onRestore(head,index)}>Create revision {head+1}</Button>
            <Button size="sm" variant="outline" onClick={()=>setConfirm(false)}>Cancel</Button>
          </div>
        </> : <Button size="sm" variant="outline" disabled={busy} onClick={()=>setConfirm(true)}>Restore as new revision</Button>}
    </div>}
  </section>;
}
