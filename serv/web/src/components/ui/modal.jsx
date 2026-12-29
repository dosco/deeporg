import React, { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";

const overlay = "fixed inset-0 m-0 size-full max-h-none max-w-none overflow-hidden border-0 bg-transparent p-0 text-foreground outline-none backdrop:bg-black/35 backdrop:backdrop-blur-[3px]";

// Mount only while open. The browser owns focus, restoration and inertness.
// Portal outside the app so fields in a sheet never join a surrounding form.
export function Modal({ onDismiss, children, anchor, className = overlay, ...props }) {
  const ref = useRef(null);
  const outside = useRef(false);
  useLayoutEffect(() => {
    const dialog = ref.current;
    dialog.showModal();
    if (anchor) {
      const { left, top, bottom } = anchor.getBoundingClientRect();
      const above = bottom + dialog.offsetHeight + 12 > window.innerHeight;
      dialog.style.margin = "0";
      dialog.style.left = Math.max(8, Math.min(left, window.innerWidth - dialog.offsetWidth - 8)) + "px";
      dialog.style.top = Math.max(8, above ? top - dialog.offsetHeight - 4 : bottom + 4) + "px";
    }
    return () => dialog.close();
  }, [anchor]);

  return createPortal(
    <dialog ref={ref} aria-modal="true" {...props}
      className={className}
      onCancel={event => {
        event.preventDefault();
        event.stopPropagation();
        onDismiss();
      }}
      onPointerDown={event => { outside.current = event.target === event.currentTarget; }}
      onClick={event => {
        // Releasing a drag or text selection outside the panel keeps it open.
        if (outside.current && event.target === event.currentTarget) onDismiss();
      }}>
      {children}
    </dialog>,
    document.body
  );
}
