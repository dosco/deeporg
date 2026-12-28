import React, { useId, useState } from "react";

// The desktop inspector takes 24–52% of the width. The separator reports
// the size of the primary (chat) pane as a percentage.
const min = 48;
const max = 76;
const initial = 65;

export function InspectorSplit({ children, inspector }) {
  const id = useId();
  const [width, setWidth] = useState(initial);

  function resize(value) {
    setWidth(Math.max(min, Math.min(max, value)));
  }

  function drag({ currentTarget, pointerId, clientX }) {
    if (!currentTarget.hasPointerCapture(pointerId)) return;
    const { left, width } = currentTarget.parentElement.getBoundingClientRect();
    if (width) resize((clientX - left) * 100 / width);
  }

  function keyDown(event) {
    const step = event.shiftKey ? 10 : 1;
    switch (event.key) {
      case "ArrowLeft": resize(width - step); break;
      case "ArrowRight": resize(width + step); break;
      case "Home": resize(min); break;
      case "End": resize(max); break;
      case "Enter": resize(initial); break;
      default: return;
    }
    event.preventDefault();
  }

  return (
    <div className="grid h-full min-h-0 min-w-0 grid-rows-1"
      style={{ gridTemplateColumns: inspector ? `${width}% 0 minmax(0,1fr)` : "minmax(0,1fr)" }}>
      <div id={id} className="min-h-0 min-w-0">{children}</div>
      {inspector && <>
        <div role="separator" tabIndex={0} aria-label="Chat width" aria-controls={id}
          aria-orientation="vertical" aria-valuenow={Math.round(width)} aria-valuemin={min} aria-valuemax={max}
          className="relative z-10 flex w-3 -translate-x-1/2 cursor-col-resize touch-none select-none items-center justify-center rounded-full outline-none hover:bg-border/40 focus-visible:ring-2 focus-visible:ring-ring"
          onPointerDown={event => {
            if (event.isPrimary && event.button === 0) event.currentTarget.setPointerCapture(event.pointerId);
          }}
          onPointerMove={drag} onKeyDown={keyDown} onDoubleClick={() => resize(initial)}>
          <span aria-hidden="true" className="h-8 w-0.5 bg-muted-foreground/40" />
        </div>
        {inspector}
      </>}
    </div>
  );
}
