import * as React from "react";

import { cn } from "@/lib/utils";

const Textarea = React.forwardRef(({ className, compact, compose, ...props }, ref) => (
  <textarea
    ref={ref}
    className={cn(compose ? "compose-field" : "ui-textarea", compact && "ui-compact", className)}
    {...props}
  />
));
Textarea.displayName = "Textarea";

export { Textarea };
