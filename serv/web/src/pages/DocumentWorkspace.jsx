import { useEffect, useState } from "react";
import { requestDocument } from "../services/agent";
import { HistoryTrack } from "./DocumentHistoryTrack";

const date = value => new Date(value.includes("T") ? value : value.replace(" ","T") + "Z");
const time = value => date(value).toLocaleString(undefined,{month:"short",day:"numeric",hour:"numeric",minute:"2-digit"});
const isRevision = item => item.point.startsWith("r");
const sources = {agent:"Agent",lead:"Agent",schedule:"Routine",manual:"Manual",owner:"Owner",chat:"Chat",baseline:"Baseline"};

function Timeline({id,revision,capture,latest,head,disabled,onOpen,onTravel,onFailure}) {
  const [items,setItems] = useState([]);
  useEffect(() => {
    const controller = new AbortController();
    requestDocument({action:"timeline",id},controller.signal).then(result => {
      if (controller.signal.aborted) return;
      const points = (result.points || []).slice().reverse();
      points.sort((a,b) => date(a.created_at) - date(b.created_at) || a.revision - b.revision ||
        Number(isRevision(b)) - Number(isRevision(a)));
      setItems(points);
    }).catch(error => {
      if (!controller.signal.aborted) onFailure(error);
    });
    return () => controller.abort();
  }, [id,latest,head,onFailure]);
  const points = items.map(item => ({
    key:item.point,
    label:item.label,
    meta:[isRevision(item) ? "Revision " + item.revision : "Saved report · Rev. " + item.revision,
      sources[item.source],time(item.created_at)].filter(Boolean).join(" · "),
  }));
  return <HistoryTrack points={points} current={capture || "r" + revision} disabled={disabled} onJump={key => {
    const item = items.find(point => point.point === key);
    if (isRevision(item)) onTravel(item.revision);
    else onOpen(item);
  }} />;
}

export function DocumentWorkspace({view,historyPoint,room,replaying,busy,dirty,onClose,onTravel,onOpen,onFailure,onLatest,tools,openTools,children}) {
  const doc=view?.document;
  const display=historyPoint || doc;
  const owner=view?.access?.role==="owner";
  const pinned=replaying || view?.capture || view?.head>doc?.revision;
  const waiting=room?.head>doc?.revision;
  const state=room?.offline ? "Reconnecting" : pinned ? "Paused" : room?.session ? "Live" : room ? "Connecting" : "Saved";
  return <div className="doc-workspace">
    <header className="doc-top">
      <button className="doc-back" disabled={busy || dirty} onClick={onClose}>Documents</button>
      <span className="doc-crumb-divider" aria-hidden="true">/</span>
      <span className="doc-crumb">{display?.title || "Opening document"}</span>
      {owner && !replaying && <div className="doc-header-history" role="group" aria-label="Version history">
        <Timeline id={doc.id} revision={display.revision} capture={view.capture} latest={room?.latest} head={room?.head}
          disabled={busy || dirty} onOpen={onOpen} onTravel={onTravel} onFailure={onFailure}/>
        <button type="button" className="doc-history-link" disabled={busy || dirty} onClick={() => onTravel()}>History</button>
      </div>}
      {(waiting || pinned && (!replaying || view?.capture)) && owner &&
        <button type="button" className="doc-history-link" disabled={dirty || busy} onClick={onLatest}>
          {waiting ? "Open revision " + room.head : "Back to live"}
        </button>}
      {tools && <details className="doc-tools" open={openTools || undefined} onKeyDown={event => {
        if (event.key === "Escape" && event.currentTarget.open && !event.defaultPrevented) {
          event.currentTarget.open = false;
          event.currentTarget.querySelector("summary").focus();
        }
      }}>
        <summary>Tools</summary>
        <div className="doc-toolbar" role="group" aria-label="Document tools">{tools}</div>
      </details>}
      {doc && <span className="doc-state" data-live={state === "Live"}><i/>{state}</span>}
    </header>
    <div className="doc-surface">
      <div className="doc-scroll">
        <div className="doc-stage">
          <article className="doc-paper">
            {doc && <header className="doc-title">
              <h1>{display.title}</h1>
              <small>{!owner && "Shared · "}Revision {display.revision}</small>
            </header>}
            {room?.agent && <p className="doc-running" role="status">{room.agent}…</p>}
            {children}
          </article>
        </div>
      </div>
    </div>
  </div>;
}
