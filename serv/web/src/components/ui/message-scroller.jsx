import React, { useLayoutEffect, useRef, useState } from "react";
import { ArrowDown } from "@/components/icons";
import { Button } from "./button";

// Each thread starts at the latest message. Keep following streamed content
// and late layout changes only while the reader stays at the bottom.
export function MessageScroller({ children, pending, empty = false, compact = false }) {
  const viewport = useRef(null);
  const content = useRef(null);
  const following = useRef(true);
  const anchor = useRef(null);
  const lastWrite = useRef(null);
  const [showLatest, setShowLatest] = useState(false);

  function scrollToLatest() {
    const view = viewport.current;
    anchor.current = null;
    following.current = true;
    view.scrollTop = view.scrollHeight;
    lastWrite.current = view.scrollTop;
    setShowLatest(false);
  }

  function onScroll() {
    const view = viewport.current;
    // A programmatic scroll can arrive after the next chunk has grown.
    if (view.scrollTop === lastWrite.current) return;
    lastWrite.current = null;
    anchor.current = null;
    following.current = view.scrollHeight - view.scrollTop - view.clientHeight <= 8;
    setShowLatest(!following.current);
  }

  useLayoutEffect(() => {
    if (pending) scrollToLatest();
  }, [pending]);

  useLayoutEffect(() => {
    const view = viewport.current;
    // The welcome prompts read from the top, even when they fill the viewport.
    if (empty) {
      view.scrollTop = 0;
      following.current = true;
      anchor.current = null;
      lastWrite.current = null;
      setShowLatest(false);
      return;
    }
    const list = content.current;
    let first;
    let offset;
    function resize() {
      const next = list.querySelector("[data-message-id]");
      if (first && first !== next && list.contains(first)) {
        // Keep the same row under the reader as older messages are mounted
        // and their estimated heights are replaced with measured heights.
        anchor.current = { row: first, top: offset - view.scrollTop };
      }
      const saved = anchor.current;
      if (saved && list.contains(saved.row)) {
        view.scrollTop = saved.row.offsetTop - saved.top;
        lastWrite.current = view.scrollTop;
        following.current = view.scrollHeight - view.scrollTop - view.clientHeight <= 8;
        setShowLatest(!following.current);
      } else if (following.current) {
        scrollToLatest();
      } else {
        onScroll();
      }
      first = next;
      offset = first?.offsetTop;
    }
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(view);
    observer.observe(list);
    return () => observer.disconnect();
  }, [empty]);

  return (
    <div className="relative size-full min-h-0 overflow-hidden">
      <div ref={viewport} role="region" aria-label="Messages" tabIndex={0} onScroll={empty ? undefined : onScroll}
        data-slot="message-scroller-viewport"
        className="scrollbar-thin scrollbar-gutter-stable size-full overflow-y-auto overscroll-contain contain-content [overflow-anchor:none]">
        <div ref={content} role="log" aria-relevant="additions" className={"mx-auto flex min-h-full w-full max-w-3xl flex-col p-(--gutter) " + (compact ? "gap-3" : "gap-6")}>
          {children}
        </div>
      </div>
      {showLatest && <Button type="button" variant="secondary" size="icon-sm" aria-label="Scroll to latest message"
        className="absolute bottom-4 left-1/2 z-20 -translate-x-1/2 border bg-background text-foreground shadow-lg"
        onClick={scrollToLatest}>
        <ArrowDown />
      </Button>}
    </div>
  );
}

export function MessageScrollerItem({ id, children }) {
  return <div data-message-id={id} className="min-w-0 shrink-0 [contain-intrinsic-size:auto_10rem] [content-visibility:auto]">{children}</div>;
}
