import React, { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";

// Mount only while open. The browser owns focus, restoration and inertness.
// Portal outside the app so fields in a sheet never join a surrounding form.
export function Modal({ onDismiss, children, ...props }) {
  const ref = useRef(null);
  const outside = useRef(false);
  useLayoutEffect(() => {
    const dialog = ref.current;
    dialog.showModal();
    return () => dialog.close();
  }, []);

  return createPortal(
    <dialog ref={ref} aria-modal="true" {...props}
      className="fixed inset-0 m-0 size-full max-h-none max-w-none overflow-hidden border-0 bg-transparent p-0 text-foreground outline-none backdrop:bg-black/35 backdrop:backdrop-blur-[3px]"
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
