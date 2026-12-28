import React, { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";

// The controls already have accessible names. Render their visual labels
// outside scrolling panels so a narrow rail or code block can't clip them.
export function Tooltip({ children, label, side = "top" }) {
  const [anchor, setAnchor] = useState(null);
  const tip = useRef(null);

  useLayoutEffect(() => {
    if (!anchor || !label) return;
    const rect = anchor.getBoundingClientRect();
    const { offsetWidth: width, offsetHeight: height } = tip.current;
    const right = side === "right";
    const x = right ? rect.right + 10 : rect.left + (rect.width - width) / 2;
    const y = right ? rect.top + (rect.height - height) / 2
      : rect.top > height + 8 ? rect.top - height - 5 : rect.bottom + 5;
    tip.current.style.left = Math.max(4, Math.min(x, window.innerWidth - width - 4)) + "px";
    tip.current.style.top = Math.max(4, Math.min(y, window.innerHeight - height - 4)) + "px";

    const hide = () => setAnchor(null);
    const escape = event => { if (event.key === "Escape") hide(); };
    window.addEventListener("keydown", escape);
    window.addEventListener("scroll", hide, true);
    window.addEventListener("resize", hide);
    return () => {
      window.removeEventListener("keydown", escape);
      window.removeEventListener("scroll", hide, true);
      window.removeEventListener("resize", hide);
    };
  }, [anchor, label, side]);

  return <>
    {React.cloneElement(children, {
      onPointerEnter: event => { if (label && event.pointerType !== "touch") setAnchor(event.currentTarget); },
      onPointerLeave: () => setAnchor(null),
      onFocus: event => { if (label && event.target.matches(":focus-visible")) setAnchor(event.currentTarget); },
      onBlur: () => setAnchor(null),
    })}
    {anchor && label && createPortal(
      <span ref={tip} aria-hidden="true" className="pointer-events-none fixed z-[60] max-w-[calc(100vw-8px)] rounded-full bg-foreground px-3 py-1 font-mono text-[0.6875rem] text-background">
        {label}
      </span>, anchor.closest("dialog") ?? document.body)}
  </>;
}
