import * as React from "react";

import { cn } from "@/lib/utils";

// Spinner is a slowly turning dashed ring: something is on its way.
export function Spinner({ className, ...props }) {
  return (
    <svg viewBox="0 0 20 20" fill="none" className={cn("size-4 shrink-0 animate-[spin_2.4s_linear_infinite]", className)} {...props}>
      <circle cx="10" cy="10" r="8" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeDasharray="2.6 4.1" />
    </svg>
  );
}
