import * as React from "react";
import { ChevronDown } from "@/components/icons";

import { cn } from "@/lib/utils";

// Keep the browser's keyboard and touch picker. The wrapper owns layout,
// while the field reserves space for the non-interactive chevron.
const Select = React.forwardRef(({ className, compact = false, children, ...props }, ref) => (
  <span className={cn("ui-select relative block min-w-0 max-w-full", className)}>
    <select
      ref={ref}
      className={cn(
        "ui-input appearance-none truncate pe-9 [&>option]:bg-popover",
        compact ? "h-(--control-compact) rounded-md border-border bg-background ps-2 font-normal" : "font-medium"
      )}
      {...props}
    >
      {children}
    </select>
    <ChevronDown className="pointer-events-none absolute end-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
  </span>
));
Select.displayName = "Select";

export { Select };
