import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { BookOpenText, History, Ellipsis } from "@/components/icons";
import { requestDocument } from "../services/agent";
import { HistoryTrack, historyDate, historyTime } from "./DocumentHistoryTrack";

const isRevision = item => item.type ? item.type === "revision" : item.point.startsWith("r");
const sources = {agent:"Agent",lead:"Agent",schedule:"Routine",manual:"Manual",owner:"Owner",chat:"Chat",baseline:"Baseline"};

export function useTimeline(id, latest, head, onFailure) {
  const [items,setItems] = useState([]);
  useEffect(() => {
    if (!id) return;
    const controller = new AbortController();
    requestDocument({action:"timeline",id},controller.signal).then(result => {
      if (controller.signal.aborted) return;
      const points = (result.points || []).slice().reverse();
      points.sort((a,b) => historyDate(a.created_at) - historyDate(b.created_at) || a.revision - b.revision ||
        Number(isRevision(b)) - Number(isRevision(a)));
      setItems(points.map(item => ({
        ...item, key:item.point,
        meta:[isRevision(item) ? "Version " + item.revision : "Saved report · Version " + item.revision,
          sources[item.source],historyTime(item.created_at)].filter(Boolean).join(" · "),
      })));
    }).catch(error => {
      if (!controller.signal.aborted) onFailure(error);
    });
    return () => controller.abort();
  }, [id,latest,head,onFailure]);
  return items;
}

// Keep the same paragraph in view across versions, even if earlier sections
// changed height. A short loading fallback mustn't reset the reading position.
function ReadingPane({location,children}) {
  const pane = useRef(null);
  const place = useRef(null);
  function remember() {
    const el = pane.current;
    if (!el || el.querySelector("[data-opening-history]")) return;
    const top = el.getBoundingClientRect().top;
    const block = el.scrollTop && Array.from(el.querySelectorAll("[data-doc-block]"))
      .find(node => node.getBoundingClientRect().bottom > top);
    place.current = {scroll:el.scrollTop,id:block?.dataset?.docBlock,offset:block && block.getBoundingClientRect().top - top};
  }
  useLayoutEffect(() => {
    const el = pane.current, last = place.current;
    if (!last || el.querySelector("[data-opening-history]")) return;
    const match = last.id && Array.from(el.querySelectorAll("[data-doc-block]")).find(node => node.dataset.docBlock === last.id);
    el.scrollTop = match ? el.scrollTop + match.getBoundingClientRect().top - el.getBoundingClientRect().top - last.offset : last.scroll;
  }, [location]);
  return <div className="doc-scroll" ref={pane} onScroll={remember}>{children}</div>;
}

function Tools({openTools,children}) {
  const ref = useRef(null);
  useEffect(() => {
    const close = event => {
      if (ref.current?.open && !ref.current.contains(event.target)) ref.current.open = false;
    };
    document.addEventListener("pointerdown",close);
    return () => document.removeEventListener("pointerdown",close);
  },[]);
  return <details ref={ref} className="doc-tools" open={openTools || undefined} onKeyDown={event => {
    if (event.key === "Escape" && event.currentTarget.open && !event.defaultPrevented) {
      event.currentTarget.open = false;
      event.currentTarget.querySelector("summary").focus();
    }
  }}>
    <summary title="Document tools" aria-label="Document tools"><Ellipsis size={19}/><span className="sr-only">Tools</span></summary>
    <div className="doc-toolbar" role="group" aria-label="Document tools">{children}</div>
  </details>;
}

export function DocumentWorkspace({view,historyPoint,historyBar,timeline,room,replaying,busy,dirty,onClose,onTravel,onOpen,onLatest,tools,openTools,children}) {
  const doc=view?.document;
  const display=historyPoint || doc;
  const owner=view?.access?.role==="owner";
  const waiting=room?.head>doc?.revision;
  const state=room?.offline ? "Reconnecting" : view?.capture ? "Saved report" : view?.head>doc?.revision ? "Earlier version" :
    room?.session ? "Live" : room ? "Connecting" : "Saved";
  const location = replaying ? (historyPoint?.capture || "r"+historyPoint?.revision) + ":" + historyPoint?.compare
    : "document:"+(view?.capture || doc?.revision);
  return <div className="doc-workspace" data-history={replaying} data-compare={Boolean(historyPoint?.compare)}>
    <header className="doc-top">
      <div className="doc-crumbs">
        <button className="doc-back" disabled={busy || dirty} aria-label="Documents" onClick={onClose}><BookOpenText size={16}/><span>Documents</span></button>
        <span className="doc-crumb-divider" aria-hidden="true">/</span>
        <span className="doc-crumb">{display?.title || "Opening document"}</span>
      </div>
      {replaying ? <div className="doc-history-slot" ref={historyBar}/> : <>
        {doc && <span className="doc-state" data-live={state === "Live"} title={"Version " + doc.revision}>
          {state === "Live" && <i/>}{state}
        </span>}
        {owner && <div className="doc-header-history" role="group" aria-label="Version history">
          <HistoryTrack points={timeline} current={view.capture || "r" + doc.revision} disabled={busy || dirty} onJump={key => {
            const item = timeline.find(point => point.key === key);
            if (isRevision(item)) onTravel(item.revision);
            else onOpen(item);
          }}/>
          <button type="button" className="doc-history-link" title="Browse versions and saved reports" disabled={busy || dirty} onClick={() => onTravel()}>
            <History size={16}/>History
          </button>
        </div>}
        {tools && <Tools openTools={openTools}>{tools}</Tools>}
      </>}
      {owner && (waiting || view.capture || view.head>doc.revision || replaying) &&
        <button type="button" className="doc-return" disabled={dirty || busy} onClick={onLatest}>
          {waiting ? "Open revision " + room.head : "Back to live"}
        </button>}
    </header>
    <ReadingPane location={location}>
      <article className="doc-paper">
        {doc && <h1 className="doc-title">{display.title}</h1>}
        {room?.agent && <p className="doc-running" role="status">{room.agent}…</p>}
        {children}
      </article>
    </ReadingPane>
  </div>;
}
