import React, { useEffect, useRef, useState } from "react";

export const historyDate = value => new Date(value?.includes(" ") && !value.includes("T") ? value.replace(" ","T") + "Z" : value);
export const historyTime = value => value ? historyDate(value).toLocaleString(undefined,{month:"short",day:"numeric",hour:"numeric",minute:"2-digit"}) : "";

export function HistoryTrack({ points, current, pinned, disabled, onJump }) {
  const [preview, setPreview] = useState(null);
  const viewport = useRef(null);
  const selected = useRef(null);
  const active = points.find(point => point.key === current) || points.at(-1);
  const detail = points.find(point => point.key === preview);

  useEffect(() => {
    const rail = viewport.current, tick = selected.current;
    if (!rail || !tick) return;
    const bounds = rail.getBoundingClientRect(), button = tick.getBoundingClientRect();
    if (button.left < bounds.left) rail.scrollLeft -= bounds.left - button.left;
    if (button.right > bounds.right) rail.scrollLeft += button.right - bounds.right;
  }, [current, points.length]);

  function moveFocus(event) {
    if (event.key === "Escape") {
      setPreview(null);
      return;
    }
    const ticks = [...event.currentTarget.querySelectorAll("button:not(:disabled)")];
    const index = ticks.indexOf(event.target);
    if (index < 0) return;
    let next;
    if (event.key === "ArrowRight") next = Math.min(index + 1, ticks.length - 1);
    else if (event.key === "ArrowLeft") next = Math.max(0, index - 1);
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = ticks.length - 1;
    else return;
    event.preventDefault();
    ticks[next].focus();
  }

  if (!active) return null;
  return <div className="doc-history-track" onMouseLeave={() => setPreview(null)}>
    <div ref={viewport} className="doc-history-viewport">
      <div className="doc-history-ticks" role="group" aria-label="History points" onKeyDown={moveFocus}
        onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget)) setPreview(null); }}>
        {points.map(point => <button key={point.key} ref={point.key === current ? selected : undefined}
          type="button" tabIndex={point.key === active.key ? 0 : -1} data-pinned={point.key === pinned || undefined}
          aria-current={point.key === current || undefined}
          aria-label={[point.label, point.meta, point.key === pinned ? "Comparing with this version" : null].filter(Boolean).join(" · ")}
          disabled={disabled} onFocus={() => setPreview(point.key)} onMouseEnter={() => setPreview(point.key)}
          onClick={() => { setPreview(null); onJump(point.key); }} />)}
      </div>
    </div>
    {!disabled && detail && <span className="doc-history-tooltip" role="tooltip">
      <strong>{detail.label}</strong>{detail.meta && <span>{detail.meta}</span>}
    </span>}
  </div>;
}
