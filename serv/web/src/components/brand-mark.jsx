import React from "react";

import { cn } from "@/lib/utils";

// BrandMark is the deeporg.io mark: a sea-glass orb lit from the top left,
// with a soft halo. The site draws it before the wordmark in its header; the
// favicon is the same orb on a dark ink tile.
export function BrandMark({ className, large = false }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-block shrink-0 rounded-full bg-[radial-gradient(circle_at_34%_30%,#fff_0,var(--sea)_46%,var(--brand)_100%)]",
        large
          ? "size-9 shadow-[0_0_0_9px_color-mix(in_srgb,var(--sea)_18%,transparent),0_0_40px_color-mix(in_srgb,var(--sea)_30%,transparent)]"
          : "size-2.5 shadow-[0_0_0_4px_color-mix(in_srgb,var(--sea)_22%,transparent)]",
        className
      )}
    />
  );
}

// The four steps of a question, in the order the glow visits them: left,
// top, right, bottom of the O.
const loopSteps = [
  { label: "You ask", at: "left" },
  { label: "It writes the query", at: "top" },
  { label: "Your database runs it", at: "right" },
  { label: "You get the answer", at: "bottom" },
];

// BrandBackdrop sets the wordmark huge behind a start screen, cut off by the
// bottom edge. Its O is drawn as a ring with a glowing arc that travels round
// it and stops at each step of a question. It is decoration only.
export function BrandBackdrop({ className }) {
  const gradientID = React.useId().replace(/:/g, "");
  return (
    <div aria-hidden="true" className={cn("brand-backdrop", className)}>
      <span className="brand-backdrop-glow" />
      <span className="brand-backdrop-word">
        <span className="brand-backdrop-letters">Deep</span>
        <span className="brand-loop">
          <svg viewBox="0 0 100 100" className="brand-loop-ring">
            <defs>
              <linearGradient id={`${gradientID}-fill`} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0" className="brand-loop-stop-top" />
                <stop offset="1" className="brand-loop-stop-bottom" />
              </linearGradient>
              <radialGradient id={`${gradientID}-core`}>
                <stop offset="0" className="brand-loop-core-in" />
                <stop offset="1" className="brand-loop-core-out" />
              </radialGradient>
            </defs>
            <circle cx="50" cy="50" r="37" fill={`url(#${gradientID}-core)`} className="brand-loop-core" />
            <circle cx="50" cy="50" r="43.5" fill="none" stroke={`url(#${gradientID}-fill)`} strokeWidth="13" />
            {[[6.5, 50], [50, 6.5], [93.5, 50], [50, 93.5]].map(([cx, cy], index) => (
              <circle key={index} cx={cx} cy={cy} r="1.3" className="brand-loop-node" style={{ animationDelay: `${index === 0 ? 0 : (index - 4) * 2}s` }} />
            ))}
            <g className="brand-loop-arc">
              <circle cx="50" cy="50" r="43.5" pathLength="100" className="brand-loop-trail-glow" />
              <circle cx="50" cy="50" r="43.5" pathLength="100" className="brand-loop-trail" />
              <circle cx="93.5" cy="50" r="2.4" className="brand-loop-head-halo" />
              <circle cx="93.5" cy="50" r="1.5" className="brand-loop-head" />
            </g>
          </svg>
          {loopSteps.map((step, index) => (
            <span key={step.at} className="brand-loop-label" data-at={step.at} style={{ animationDelay: `${index === 0 ? 0 : (index - 4) * 2}s` }}>
              {step.label}
            </span>
          ))}
        </span>
        <span className="brand-backdrop-letters">RG</span>
      </span>
    </div>
  );
}
