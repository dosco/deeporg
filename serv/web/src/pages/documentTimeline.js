import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { requestDocument } from "../services/agent";

export const version = revision => ({key:"r"+revision,revision});
export const pointOf = view => view.capture
  ? {key:view.capture,capture:view.capture,revision:view.document.revision}
  : version(view.document.revision);

// Revisions are contiguous. Only snapshots need slots in the index. Group
// each with its parent edit and keep server order for equal timestamps.
export function historyIndex(head, reports) {
  const snapshots = reports.map(({id,revision,created_at},order)=>({key:id,capture:id,revision,created_at,order}))
    .sort((a,b)=>a.revision-b.revision);
  const slots = new Map(snapshots.map((item,i)=>[item.key,item.revision+i]));
  function preceding(value, bySlot) {
    let lo=0, hi=snapshots.length;
    while (lo<hi) {
      const mid=Math.floor((lo+hi)/2);
      if (snapshots[mid].revision+(bySlot ? mid : 0)<value) lo=mid+1;
      else hi=mid;
    }
    return lo;
  }
  return {
    length:head+snapshots.length,
    indexOf(item) {
      return item.capture ? slots.get(item.capture) : item.revision-1+preceding(item.revision,false);
    },
    at(i) {
      if (i<0 || i>=head+snapshots.length) return;
      const n=preceding(i,true);
      return snapshots[n]?.revision+n===i ? snapshots[n] : version(i+1-n);
    },
  };
}

function initialPage(view,page) {
  const reports=(page.captures || []).slice().reverse();
  // A link into the archive can be outside the newest page. Page in
  // either direction from that exact snapshot, without skipping its peers.
  if (view?.capture && !reports.some(r=>r.id===view.capture)) {
    return {reports:[{id:view.capture,revision:view.document.revision,created_at:view.snapshot.finished_at}],older:true,newer:true};
  }
  return {reports,older:page.has_older,newer:page.has_newer};
}

export function useTimeline(view, page, latest, roomHead, workspace, onFailure) {
  const id=view?.document.id, head=view?.head || 0;
  const initial=useMemo(()=>initialPage(view,page),[page,id,view?.capture]);
  const [loaded,setLoaded]=useState();
  const {reports,older,newer}=loaded?.initial===initial ? loaded : initial;
  // Keyboard navigation and an edge prefetch can request opposite sides
  // of a deep link at the same time. Only share a read for the same side.
  const pending=useRef(new Map());
  useEffect(()=>()=>{
    for (const request of pending.current.values()) request.controller.abort();
    pending.current.clear();
  },[initial]);
  const more=useCallback(back=>{
    if (pending.current.has(back)) return pending.current.get(back).promise;
    const controller=new AbortController();
    const cursor=back ? {before_capture:reports[0].id} : {after_capture:reports.at(-1).id};
    const promise=requestDocument({action:"history",id,revision:head,...cursor},controller.signal).then(result=>{
      if (controller.signal.aborted) return;
      const extra=(result.captures || []).slice().reverse();
      setLoaded(prev=>{
        const page=prev?.initial===initial ? prev : initial;
        return back
          ? {...page,initial,reports:[...extra,...page.reports],older:!!extra.length && result.has_older}
          : {...page,initial,reports:[...page.reports,...extra],newer:!!extra.length && result.has_newer};
      });
      return back ? extra.at(-1) : extra[0];
    }).catch(error=>{
      if (!controller.signal.aborted) { onFailure(error); throw error; }
    }).finally(()=>{ if (pending.current.get(back)?.controller===controller) pending.current.delete(back); });
    pending.current.set(back,{controller,promise});
    return promise;
  },[initial,id,head,reports,onFailure]);

  // The timeline API authorizes and decodes five protected labels per read.
  // Seek directly to a hovered version. Never fan out reads while scrolling.
  const canLabel=workspace && view?.access?.role==="owner";
  const [cache,setCache]=useState();
  const labels=cache && cache.id===id ? cache.labels : null;
  const read=useCallback((cursor,signal)=>{
    if (!canLabel || !id) return;
    requestDocument({action:"timeline",id,...cursor},signal).then(result=>{
      if (signal.aborted) return;
      setCache(prev=>{
        const next=new Map(prev?.id===id ? prev.labels : []);
        for (const item of result.points || []) next.set(item.point,item);
        while (next.size>150) next.delete(next.keys().next().value);
        return {id,labels:next};
      });
    }).catch(error=>{if (!signal.aborted) onFailure(error);});
  },[id,canLabel,onFailure]);
  useEffect(()=>{
    const controller=new AbortController();
    read({},controller.signal);
    return ()=>controller.abort();
  },[read,latest,roomHead]);
  const index=useMemo(()=>historyIndex(head,reports),[head,reports]);
  return {head,index,reports,older,newer,more,labels,read};
}
