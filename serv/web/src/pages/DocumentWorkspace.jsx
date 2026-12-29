import React, { useEffect, useState } from "react";
import { Activity, Bot, ChevronRight, History, PenLine, Save } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { requestDocument } from "../services/agent";

const time = date => new Date(date).toLocaleString(undefined,{month:"short",day:"numeric",hour:"numeric",minute:"2-digit"});
const isRevision = item => item.point.startsWith("r");
const sources = {agent:"Agent",lead:"Agent",schedule:"Routine",manual:"Manual",owner:"Owner",chat:"Chat",baseline:"Baseline"};

function Timeline({id,revision,capture,room,disabled,onOpen,onTravel,onFailure}) {
  const [data,setData]=useState(null);
  const [filter,setFilter]=useState("All");
  const [error,setError]=useState(false);
  const [retry,setRetry]=useState(0);
  const [older,setOlder]=useState(null);
  const [pending,setPending]=useState(false);
  const active=React.useRef(null);
  const [page,setPage]=useState(0);
  // Retain a single bounded page. Older references are keyset cursors.
  const latest=room?.latest;
  const head=room?.head;
  useEffect(()=>{
    if (older) return;
    const ac=new AbortController();
    setError(false);
    requestDocument({action:"timeline",id},ac.signal).then(result=>{
      if(!ac.signal.aborted) setData(result);
    }).catch(e=>{
      if(!ac.signal.aborted){onFailure(e);setError(true);}
    });
    return ()=>ac.abort();
  },[id,head,latest,onFailure,retry,older]);
  useEffect(()=>()=>active.current?.abort(),[]);
  async function more(key){
    const cursor=data[key];
    const ac=new AbortController();
    active.current=ac;
    setPending(true);
    try {
      const next=await requestDocument({action:"timeline",id,...(key==="next_revision" ? {before_revision:Number(cursor.slice(1))} : {before_capture:cursor})},ac.signal);
      if(ac.signal.aborted)return;
      setData(next);setOlder(key);setPage(p=>p+1);setFilter("All");
    } catch(e){if(!ac.signal.aborted){onFailure(e);setError(true);}}
    finally {if(!ac.signal.aborted)setPending(false);}
  }
  const items=(data?.points || []).filter(item=>filter==="All" || isRevision(item)===(filter==="Edits"))
    .sort((a,b)=>new Date(b.created_at)-new Date(a.created_at));
  const newest=()=>{setOlder(null);setData(null);setPage(0);setRetry(x=>x+1);};
  return <aside className="doc-timeline" aria-label="Version timeline">
    <h2><History size={18}/> Version history</h2>
    <Button size="sm" variant="outline" disabled={disabled} onClick={()=>onTravel()}><Activity size={15}/> Time travel</Button>
    {room?.agent && <div className="doc-running" role="status"><Bot size={16}/>{room.agent}…</div>}
    {older ? <button className="doc-return" disabled={pending} onClick={newest}>Back to latest · Page {page+1}</button> :
      <div className="doc-tabs" role="group" aria-label="Filter timeline">
        {["All","Edits","Reports"].map(tab=><button key={tab} onClick={()=>setFilter(tab)} aria-pressed={filter===tab}>{tab}</button>)}
      </div>}
    {error ? <button onClick={newest}>Couldn’t load history. Retry</button> : !data ? <p role="status">Loading history…</p> : <>
      {!items.length && <p>No saved reports yet.</p>}
      <ol>{items.map(item=>{
        const rev=isRevision(item);
        const current=capture ? item.point===capture : rev && item.revision===revision;
        const Icon=["lead","agent","schedule","chat"].includes(item.source) ? Bot : rev ? PenLine : Save;
        return <li key={item.point}><button disabled={disabled || pending} aria-current={current ? "true":undefined}
          onClick={()=>rev ? onTravel(item.revision) : onOpen(item)}>
          <span className="doc-node"><Icon size={14}/></span>
          <span><small>{rev ? "REVISION " : "REPORT · REV. "}{item.revision} · {sources[item.source] || "Saved"}</small>
            <strong>{item.label}</strong>
            <time dateTime={item.created_at}>{time(item.created_at)}</time>
            {item.blocks?.length>0 && <em>{item.blocks.join(", ")}</em>}</span>
        </button></li>;
      })}</ol>
      {data.next_revision && filter!=="Reports" && <button className="doc-return" disabled={pending} onClick={()=>more("next_revision")}>Older edits</button>}
      {data.next_capture && filter!=="Edits" && <button className="doc-return" disabled={pending} onClick={()=>more("next_capture")}>Older reports</button>}
    </>}
  </aside>;
}

export function DocumentWorkspace({view,historyPoint,room,replaying,busy,dirty,onClose,onTravel,onOpen,onFailure,onLatest,children}) {
  const [show,setShow]=useState(true);
  const doc=view?.document;
  const display=historyPoint || doc;
  const owner=view?.access?.role==="owner";
  const timeline=owner && show;
  const pinned=replaying || view?.capture || view?.head>doc?.revision;
  const waiting=room?.head>doc?.revision;
  const state=room?.offline ? "Reconnecting" : pinned ? "Paused" : room?.session ? "Live" : room ? "Connecting" : "Saved";
  return <div className="doc-workspace">
    <header className="doc-top">
      <button className="doc-back" disabled={busy || dirty} onClick={onClose}>Documents</button>
      <ChevronRight size={15}/><span className="doc-crumb">{display?.title || "Opening document"}</span>
      {doc && <span className="doc-state" data-live={state==="Live"}><i/>{state}</span>}
      {owner && <Button size="sm" variant="ghost" aria-label="Show version history" aria-pressed={show} onClick={()=>setShow(v=>!v)}><History size={16}/> History</Button>}
    </header>
    <div className="doc-surface" data-timeline={!!timeline}>
      <div className="doc-scroll">
        <article className="doc-paper">
          {doc && <header className="doc-title">
            <div><small>{owner ? "My document" : "Shared with me"} · Revision {display.revision}</small>
              <h1>{display.title}</h1></div>
            {(pinned || waiting) && owner && <Button size="sm" disabled={dirty || busy} onClick={onLatest}>
              {waiting ? "Open revision "+room.head : "Back to live"}
            </Button>}
          </header>}
          {!timeline && room?.agent && <p className="doc-running" role="status">{room.agent}…</p>}
          {children}
        </article>
      </div>
      {timeline && <Timeline id={doc.id} revision={display.revision} capture={historyPoint ? historyPoint.capture : view.capture} room={room} disabled={busy || dirty}
        onOpen={onOpen} onTravel={onTravel} onFailure={onFailure}/>}
    </div>
  </div>;
}
