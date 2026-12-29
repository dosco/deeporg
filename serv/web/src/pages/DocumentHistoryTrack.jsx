import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { ChevronDown } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { version } from "./documentTimeline";

const format={month:"short",day:"numeric",hour:"numeric",minute:"2-digit"};
const short=new Intl.DateTimeFormat(undefined,format);
const dated=new Intl.DateTimeFormat(undefined,{...format,year:"numeric"});
export function historyTime(value) {
  if (!value) return "";
  const date=new Date(value.includes(" ") && !value.includes("T") ? value.replace(" ","T") + "Z" : value);
  if (Number.isNaN(date.valueOf())) return "";
  return (date.getFullYear()===new Date().getFullYear() ? short : dated).format(date);
}
const sources = {agent:"Agent",lead:"Agent",schedule:"Routine",manual:"Manual",owner:"Owner",chat:"Chat",baseline:"Baseline"};
const clamp = (v,max) => Math.max(0,Math.min(v,max));
const pitch=24;

function describe(point,labels) {
  const info=labels?.get(point.key);
  const kind=point.capture ? "Data snapshot" : "Version "+point.revision;
  const label=info?.label;
  const named=label && label!=="Saved report" && label!=="Saved revision";
  return {
    title:kind,
    meta:[named && label,point.capture && "Version "+point.revision,sources[info?.source]].filter(Boolean).join(" · "),
    time:historyTime(info?.created_at || point.created_at),
  };
}

export function Jump({current,head,onJump,disabled,children}) {
  const ref=useRef(null);
  useEffect(()=>{
    const close=e=>{ if (ref.current && !ref.current.contains(e.target)) ref.current.open=false; };
    document.addEventListener("pointerdown",close);
    return ()=>document.removeEventListener("pointerdown",close);
  },[]);
  return <details ref={ref} className="doc-travel-jump" onKeyDown={e=>{
    if (e.key==="Escape") { ref.current.open=false;ref.current.querySelector("summary").focus(); }
  }} onToggle={e=>{if (e.currentTarget.open) e.currentTarget.querySelector("input").select();}}>
    <summary aria-label="Jump to version" title="Jump to version">{children}<ChevronDown size={14} aria-hidden="true" /></summary>
    <form onSubmit={e=>{
      e.preventDefault();
      ref.current.open=false;
      const revision=Number(new FormData(e.currentTarget).get("revision"));
      if (!disabled && Number.isInteger(revision) && revision>=1 && revision<=head) onJump(version(revision));
    }}>
      <label>Jump to version <Input compact className="inline-block w-20" name="revision" type="number" min="1" max={head} required defaultValue={current.revision}/></label>
      <Button size="sm" variant="ghost" type="submit" disabled={disabled}>Go</Button>
    </form>
  </details>;
}

export function HistoryTrack({timeline,current,pinned,disabled,onJump,live=false}) {
  const {index,head,labels,read,reports,older,newer,more}=timeline;
  const active=index.indexOf(current) ?? index.length-1;
  const rail=useRef(null), tip=useRef(null), pointer=useRef(null), frame=useRef(0);
  const [preview,setPreview]=useState(null);
  const [left,setLeft]=useState(0);
  const [indexed,setIndexed]=useState(index);
  const [width,setWidth]=useState(216);
  const [pageError,setPageError]=useState(false);
  // Adjust before rendering a different window, so React keeps the focused
  // button mounted when a page of older snapshots is inserted on the left.
  if (indexed!==index) {
    const old=Math.min(indexed.length-1,Math.floor((left+width/2)/pitch));
    const anchor=indexed.at(old);
    const next=anchor && index.indexOf(anchor);
    if (next!=null && next!==old) {
      setLeft(clamp(left+(next-old)*pitch,index.length*pitch-width));
      if (preview!=null) setPreview(preview+next-old);
    }
    setIndexed(index);
  }
  const first=Math.max(0,Math.floor(left/pitch)-5);
  const end=Math.min(index.length,Math.ceil((left+width)/pitch)+5);
  const detail=preview!=null && !disabled ? index.at(preview) : null;
  const info=detail && describe(detail,labels);
  const touch=useRef(false);
  const focus=useRef(null);
  const previous=useRef(null);

  function stop() {
    cancelAnimationFrame(frame.current);
    pointer.current=null;
  }
  function leave() { stop();setPreview(null); }
  useEffect(()=>{if (disabled) leave();return stop;},[disabled]);
  useEffect(()=>{
    window.addEventListener("blur",leave);
    return ()=>window.removeEventListener("blur",leave);
  },[]);

  useLayoutEffect(()=>{
    const el=rail.current;
    if (!el || typeof ResizeObserver==="undefined") return;
    setWidth(el.clientWidth);
    const observer=new ResizeObserver(()=>setWidth(el.clientWidth));
    observer.observe(el);
    return ()=>observer.disconnect();
  },[]);
  useLayoutEffect(()=>{
    const el=rail.current, last=previous.current;
    if (!last || last.key!==current.key || (last.width!==width && !el.contains(document.activeElement))) {
      const center=live ? index.length-1 : active;
      el.scrollLeft=clamp((center+.5)*pitch-width/2,index.length*pitch-width);
      setPreview(null);
    } else if (last.index!==index) {
      // A short strip can grow to its full width in this same commit.
      // Measure synchronously before the browser clamps the scroll offset.
      if (el.clientWidth) setWidth(el.clientWidth);
      el.scrollLeft=left;
    }
    previous.current={key:current.key,width,index};
    setLeft(el.scrollLeft);
  },[current.key,active,width,index,live]);

  const known=labels?.has(detail?.key);
  useEffect(()=>{
    if (!detail || known) return;
    const controller=new AbortController();
    const timer=setTimeout(()=>{
      const next=detail.capture && reports[detail.order+1];
      const cursor=next ? {before_capture:next.id}
        : !detail.capture && detail.revision<head ? {before_revision:detail.revision+1} : {};
      read(cursor,controller.signal);
    },160);
    return ()=>{clearTimeout(timer);controller.abort();};
  },[detail?.key,known,read,reports,head]);
  useLayoutEffect(()=>{
    if (!tip.current) return;
    const bounds=rail.current.getBoundingClientRect(), half=tip.current.offsetWidth/2;
    const x=bounds.left+(preview+.5)*pitch-left;
    tip.current.style.left=Math.max(half+8,Math.min(x,window.innerWidth-half-8))-bounds.left+"px";
  },[preview,left,info?.title,info?.meta,info?.time]);

  // Fetch only references near the edge of the known snapshot window.
  useEffect(()=>{
    if ((!detail && !touch.current) || !reports.length || pageError) return;
    const near=item=>{
      const slot=index.indexOf({capture:item.id});
      return slot>=first-3 && slot<end+3;
    };
    const back=older && near(reports[0]);
    if (back || (newer && near(reports.at(-1)))) more(Boolean(back)).catch(()=>setPageError(true));
  },[first,end,detail?.key,older,newer,reports,index,more,pageError]);

  function hover(event) {
    if (disabled || event.pointerType==="touch" || event.buttons) return;
    touch.current=false;
    const el=rail.current, bounds=el.getBoundingClientRect();
    if (!bounds.width) {
      const slot=event.target.closest("button")?.dataset.slot;
      if (slot!=null) setPreview(Number(slot));
      return;
    }
    const x=clamp(event.clientX-bounds.left,bounds.width-.5);
    const zone=Math.min(52,bounds.width*.26);
    const edge=clamp(1-Math.min(x,bounds.width-x)/zone,1)*(x<bounds.width/2 ? -1 : 1);
    setPreview(Math.floor((x+el.scrollLeft)/pitch));
    if (!edge || el.scrollWidth<=el.clientWidth) { stop();pointer.current={x,edge:0};return; }
    if (pointer.current && Math.sign(edge)===Math.sign(pointer.current.edge)) {
      Object.assign(pointer.current,{x,edge});
      return;
    }
    stop();
    const start=performance.now()+240;
    pointer.current={x,edge};
    let last=start, position=el.scrollLeft;
    function advance(now) {
      if (!pointer.current) return;
      if (now>start) {
        const {edge}=pointer.current;
        const max=el.scrollWidth-el.clientWidth;
        // Slow enough to pick one page just inside the edge. Dwell at the
        // extreme edge to cross a long archive in a few seconds.
        const ramp=clamp((now-start)/2000,1);
        const speed=5+Math.min(320,el.scrollWidth/pitch/6)*ramp*ramp*edge**4;
        if (Math.abs(position-el.scrollLeft)>1) position=el.scrollLeft;
        position=clamp(position+edge*speed*pitch*Math.min(48,now-last)/1000,max);
        el.scrollLeft=position;
        scroll();
        last=now;
        if (position===0 || position===max) {pointer.current.edge=0;return;}
      }
      frame.current=requestAnimationFrame(advance);
    }
    frame.current=requestAnimationFrame(advance);
  }
  function scroll() {
    const el=rail.current;
    setLeft(el.scrollLeft);
    if (pointer.current) setPreview(Math.floor((el.scrollLeft+pointer.current.x)/pitch));
    else if (!el.contains(document.activeElement)) setPreview(null);
  }
  function moveFocus(event) {
    const i=Number(event.target.dataset.slot);
    const step=Math.max(1,Math.floor(width/pitch)-1);
    const keys={ArrowRight:i+1,ArrowLeft:i-1,Home:0,End:index.length-1,PageDown:i+step,PageUp:i-step};
    if (event.key==="Escape") { leave();return; }
    if (!Object.hasOwn(keys,event.key)) return;
    event.preventDefault();
    stop();
    const next=clamp(keys[event.key],index.length-1);
    const el=rail.current;
    if (next*pitch<left || (next+1)*pitch>left+width) {
      el.scrollLeft=clamp((next+.5)*pitch-width/2,index.length*pitch-width);
      setLeft(el.scrollLeft);
    }
    focus.current=next;
    setPreview(next);
  }
  useLayoutEffect(()=>{
    if (focus.current==null) return;
    rail.current.querySelector('[data-slot="'+focus.current+'"]')?.focus({preventScroll:true});
    focus.current=null;
  });

  const tab=active*pitch>=left && (active+1)*pitch<=left+width ? active : Math.ceil(left/pitch);
  return <div className="doc-history-track" onPointerLeave={leave} onPointerCancel={leave}
      onBlur={event=>{if (!event.currentTarget.contains(event.relatedTarget)) leave();}}>
      <div ref={rail} className="doc-history-viewport" onPointerMove={hover} onScroll={scroll}
        onPointerDown={e=>{stop();touch.current=e.pointerType==="touch";}} onWheel={()=>{stop();touch.current=true;}}
        data-left={left>0} data-right={left+width<index.length*pitch-1}>
        <div className="doc-history-ticks" role="group" aria-label="History points" onKeyDown={moveFocus} style={{width:index.length*pitch}}>
          {Array.from({length:Math.max(0,end-first)},(_,n)=>{
            const i=first+n, point=index.at(i), text=describe(point,labels);
            return <button type="button" key={point.key} data-slot={i} tabIndex={i===tab ? 0 : -1} disabled={disabled}
              style={{left:i*pitch,width:pitch}} data-snapshot={!!point.capture} data-preview={preview===i}
              aria-current={point.key===current.key || undefined} data-pinned={point.key===pinned || undefined}
              aria-label={[text.title,text.meta,text.time,point.key===pinned && "Comparing with this version"].filter(Boolean).join(" · ")}
              onFocus={()=>setPreview(i)}
              onClick={()=>{leave();onJump(point);}}>
              <span aria-hidden="true"><i/><i/><i/></span>
            </button>;
          })}
        </div>
      </div>
      {detail && <span className="doc-history-tooltip" role="tooltip" ref={tip}>
        <span><strong>{info.title}</strong>{info.time && <time>{info.time}</time>}</span>
        {info.meta && <span>{info.meta}</span>}
        {pageError && <span>Could not load more snapshots.</span>}
      </span>}
    </div>;
}
