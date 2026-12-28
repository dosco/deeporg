import * as React from "react";
import { ChevronDown } from "@/components/icons";

import { cn } from "@/lib/utils";

const Select = React.forwardRef(({ className, children, ...props }, ref) => (
  <span className={cn("relative block min-w-0 max-w-full", className)}>
    <select
      ref={ref}
      className="ui-input appearance-none truncate pr-9 font-medium [&>option]:bg-popover"
      {...props}
    >
      {children}
    </select>
    <ChevronDown className="pointer-events-none absolute right-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
  </span>
));
Select.displayName = "Select";

export { Select };
