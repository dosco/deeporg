import { RowButton } from "@/components/ui/button";
import React, {useEffect, useRef, useState} from "react";
import {BookOpenText, ChevronRight} from "@/components/icons";
import {requestDocument} from "../services/agent";
import {selectionLabel} from "./DocumentSelection";
import {DocumentAsset} from "./DocumentMedia";
import "./thread-document.css";

const short = value => String(value ?? "").slice(0,220);
function TableExcerpt({block,result}) {
  const table=block.records;
  const fields=table ? table.columns.slice(0,3) : block.fields.slice(0,3).map(id=>({id,name:id}));
  const rows=table?.rows || result?.rows || [];
  return <div className="thread-excerpt">
    <table>
      <thead><tr>{fields.map(c=><th key={c.id}>{c.name}</th>)}</tr></thead>
      <tbody>{rows.slice(0,3).map((row,i)=><tr key={i}>{fields.map(c=>{
        const cell=table && row.cells[c.id];
        const tag=cell?.tags?.[0];
        const value=table ? cell?.text ?? cell?.files?.map(f=>f.name).join(", ") : row[c.id];
        return <td key={c.id}>{tag ? <span className="record-tag" data-color={c.options?.find(o=>o.name===tag)?.color}>{tag}</span> : short(value)}</td>;
      })}</tr>)}</tbody>
    </table>
    {!rows.length && <p>No rows</p>}
  </div>;
}

function Excerpt({view,block,target,compact}) {
  const result=view.snapshot.results?.[block.source];
  if (target.end) return <blockquote>{short(Array.from(block.text.replace(/\r\n?/g,"\n")).slice(target.start || 0,target.end).join(""))}</blockquote>;
  if (target.cell) {
    const sheet=view.snapshot.sheets?.[block.id];
    return <p>{target.cell} · {short(sheet?.errors?.[target.cell] ?? sheet?.values?.[target.cell] ?? block.sheet.cells[target.cell])}</p>;
  }
  if (block.kind==="markdown") return <p>{short(block.text.replace(/^#+\s+/gm,""))}</p>;
  if (block.kind==="metric") return <p>{block.title} · <strong>{short(result?.rows?.[0]?.[block.field]) || "No data"}</strong></p>;
  if (block.image && !compact) return <DocumentAsset view={view} file={block.image} alt={block.title}/>;
  if (!compact && (block.records || block.kind==="table")) return <TableExcerpt block={block} result={result}/>;
  if (!compact && block.kind==="chart") {
    const rows=result?.rows?.slice(0,4) || [];
    const max=Math.max(1,...rows.map(r=>Math.abs(Number(r[block.y]))));
    return rows.map((row,i)=><div key={i} className="thread-bar">
      <span>{short(row[block.x])}</span><i style={{width:Math.abs(Number(row[block.y]))/max*100+"%"}}/>{short(row[block.y])}
    </div>);
  }
  if (block.records) {
    const count=block.records.rows.length;
    return <p>{count} {count===1 ? "row" : "rows"} · {block.records.columns.map(c=>c.name).join(", ")}</p>;
  }
  if (block.image) return <p>{block.text || block.image.name}</p>;
  return <p>{block.text || block.title || block.kind}</p>;
}

// The message stores coordinates. Read only while the reference is visible,
// using the current account and the exact revision, inputs or frozen capture.
export function ThreadDocument({target,title,onOpen,compact=false}) {
  const ref=useRef(null);
  const [visible,setVisible]=useState(compact);
  const [result,setResult]=useState(null);
  const {id,revision,capture,period,inputs,block,grant}=target;
  const request=JSON.stringify({id,revision,...(capture ? {action:"frozen",capture} : {action:"live",period,inputs})});
  useEffect(()=>{
    if (compact || !window.IntersectionObserver) {setVisible(true);return;}
    const watcher=new IntersectionObserver(entries=>setVisible(entries.some(e=>e.isIntersecting)),{rootMargin:"80px"});
    watcher.observe(ref.current);
    return ()=>watcher.disconnect();
  },[compact]);
  useEffect(()=>{
    if (!visible) return;
    let ac;
    function read(){
      ac?.abort();
      ac=new AbortController();
      const {signal}=ac;
      setResult(null);
      requestDocument(JSON.parse(request),signal).then(view=>{
        if (signal.aborted) return;
        if (view.document.id!==id || view.document.revision!==revision || grant && view.access?.grant!==grant ||
          capture && view.capture!==capture || block && !view.document.blocks.some(b=>b.id===block)) throw Error();
        setResult({request,view});
      }).catch(()=>{if(!signal.aborted) setResult({request,error:true});});
    }
    read();
    window.addEventListener("focus",read);
    return ()=>{ac.abort();window.removeEventListener("focus",read);};
  },[visible,request,block,id,revision,capture,grant]);
  const current=result?.request===request ? result : null;
  const view=current?.view;
  const doc=view?.document;
  const blocks=doc ? block ? doc.blocks.filter(b=>b.id===block) : doc.blocks.slice(0,compact ? 1 : 2) : [];
  const heading=doc ? [doc.title,block && (blocks[0]?.title || block)].filter(Boolean).join(" / ") : title;
  const label=target.whole ? "Open document · Revision "+revision :
    block ? "Open selection · "+(target.cell ? target.cell+" · " : "")+"Revision "+revision :
    (capture ? "Open saved report" : "Open document")+" · Revision "+revision;
  return <div ref={ref} className="thread-doc" data-compact={compact}>
    {current?.error ? <p>Document unavailable</p> : <>
      <RowButton onClick={()=>onOpen(target)}>
        <BookOpenText size={17}/>
        <span>{heading && <strong>{heading}</strong>}<small>{compact ? selectionLabel(target,title || heading) : label}</small></span>
        <ChevronRight size={15}/>
      </RowButton>
      {view && <div className="thread-preview">{blocks.map(b=><Excerpt key={b.id} block={b} target={target} view={view} compact={compact}/>)}</div>}
    </>}
  </div>;
}
