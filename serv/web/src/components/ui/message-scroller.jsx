import React, { useLayoutEffect, useRef, useState } from "react";
import { ArrowDown } from "@/components/icons";
import { Button } from "./button";
import { saveThreadPosition } from "@/lib/thread-position";

const PAGE_THRESHOLD = 320;
const BOTTOM_THRESHOLD = 8;

// The visible message and its offset survive both page changes and late
// layout changes, including Markdown, images, and rich result cards.
export function MessageScroller({
  children, pending, empty = false, compact = false, followOnPending = true,
  positionKey, restore, hasNewer, onEarlier, onNewer, onJumpToLatest, onReachedLatest,
}) {
  const viewport = useRef(null);
  const content = useRef(null);
  const following = useRef(true);
  const anchor = useRef(null);
  const previousTop = useRef(null);
  const appliedRestore = useRef(null);
  const position = useRef(undefined);
  const saveTimer = useRef(null);
  const [showLatest, setShowLatest] = useState(false);

  function rows() {
    return content.current.querySelectorAll("[data-message-id]");
  }

  function rememberVisibleRow() {
    const top = viewport.current.scrollTop;
    const messages = rows();
    const row = Array.from(messages).find(node => node.offsetTop + node.offsetHeight > top) ?? messages[0];
    if (row) anchor.current = { id: row.dataset.messageId, offset: top - row.offsetTop };
    return row;
  }

  function scrollTo(top) {
    const view = viewport.current;
    view.scrollTop = top;
    previousTop.current = view.scrollTop;
  }

  function scrollToLatest() {
    anchor.current = null;
    following.current = true;
    scrollTo(viewport.current.scrollHeight);
    setShowLatest(false);
  }

  function scheduleSave(value) {
    if (!positionKey) return;
    position.current = value;
    if (saveTimer.current == null) saveTimer.current = setTimeout(flushPosition, 120);
  }

  function flushPosition() {
    clearTimeout(saveTimer.current);
    saveTimer.current = null;
    if (position.current !== undefined) {
      saveThreadPosition(positionKey, position.current);
      position.current = undefined;
    }
  }

  function loadAtEdge(direction) {
    const view = viewport.current;
    if (direction < 0 && view.scrollTop <= PAGE_THRESHOLD) onEarlier?.();
    if (direction > 0 && view.scrollHeight - view.scrollTop - view.clientHeight <= PAGE_THRESHOLD) onNewer?.();
  }

  function onScroll() {
    const view = viewport.current;
    const top = view.scrollTop;
    if (top === previousTop.current) return;
    const direction = top - (previousTop.current ?? view.scrollHeight);
    previousTop.current = top;
    const wasFollowing = following.current;
    following.current = !hasNewer && view.scrollHeight - top - view.clientHeight <= BOTTOM_THRESHOLD;
    setShowLatest(!following.current);
    const row = rememberVisibleRow();
    if (following.current) {
      scheduleSave(null);
      if (!wasFollowing) onReachedLatest?.();
    } else if (row?.dataset.messageSeq) scheduleSave({ seq: Number(row.dataset.messageSeq), offset: anchor.current.offset });
    loadAtEdge(direction);
  }

  function jumpToLatest() {
    viewport.current.focus({ preventScroll: true });
    onJumpToLatest?.();
    if (hasNewer) return;
    scheduleSave(null);
    scrollToLatest();
    onReachedLatest?.();
  }

  useLayoutEffect(() => {
    window.addEventListener("pagehide", flushPosition);
    return () => {
      window.removeEventListener("pagehide", flushPosition);
      flushPosition();
    };
  }, [positionKey]);

  useLayoutEffect(() => {
    if (pending && followOnPending) scrollToLatest();
  }, [pending, followOnPending]);

  function align() {
    if (empty) {
      scrollTo(0);
      following.current = true;
      anchor.current = null;
      setShowLatest(false);
      return;
    }
    if (restore && restore !== appliedRestore.current) {
      const row = restore.seq && Array.from(rows()).find(node => Number(node.dataset.messageSeq) === restore.seq);
      if (row) {
        anchor.current = { id: row.dataset.messageId, offset: restore.offset };
        following.current = false;
        setShowLatest(true);
      } else {
        scrollToLatest();
        scheduleSave(null);
      }
      appliedRestore.current = restore;
    }
    if (following.current && !hasNewer) {
      scrollToLatest();
    } else if (anchor.current) {
      const row = Array.from(rows()).find(node => node.dataset.messageId === anchor.current.id);
      if (row) scrollTo(row.offsetTop + anchor.current.offset);
    }
  }

  // Also run after React commits pages of equal height. Such swaps might
  // never trigger a resize notification on the viewport or list.
  const alignRef = useRef(align);
  useLayoutEffect(() => {
    alignRef.current = align;
    align();
  });
  useLayoutEffect(() => {
    const observer = new ResizeObserver(() => alignRef.current());
    observer.observe(viewport.current);
    observer.observe(content.current);
    return () => observer.disconnect();
  }, []);

  return (
    <div className="grid size-full min-h-0 grid-rows-[minmax(0,1fr)_auto] overflow-hidden">
      <div ref={viewport} role="region" aria-label="Messages" tabIndex={0} onScroll={empty ? undefined : onScroll}
        onWheel={empty ? undefined : event => loadAtEdge(event.deltaY)}
        data-slot="message-scroller-viewport"
        className="scrollbar-thin scrollbar-gutter-stable min-h-0 size-full overflow-y-auto overscroll-contain contain-content [overflow-anchor:none]">
        <div ref={content} role="log" aria-relevant="additions" className={`mx-auto flex min-h-full w-full max-w-3xl flex-col p-(--gutter) ${compact ? "gap-3" : "gap-6"}`}>
          {children}
        </div>
      </div>
      {!empty && (showLatest || hasNewer) && (
        <div className="mx-auto flex w-full max-w-3xl justify-end px-(--gutter) py-1">
          <Button type="button" variant="secondary" size="sm" onClick={jumpToLatest}>
            <ArrowDown aria-hidden="true" />
            Jump to latest
          </Button>
        </div>
      )}
    </div>
  );
}

export function MessageScrollerItem({ id, seq, children }) {
  return <div data-message-id={id} data-message-seq={seq} className="min-w-0 shrink-0 [contain-intrinsic-size:auto_10rem] [content-visibility:auto]">{children}</div>;
}
