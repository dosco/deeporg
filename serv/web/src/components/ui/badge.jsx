import * as React from "react";

import { cn } from "@/lib/utils";

const variants = {
  default: "text-brand",
  info: "text-info",
  violet: "text-[var(--violet)]",
  secondary: "text-secondary-foreground",
  destructive: "text-destructive",
  outline: "bg-transparent px-0 text-muted-foreground",
  success: "text-success",
  warning: "text-warning",
  muted: "text-muted-foreground",
};

function Badge({ className, variant = "default", ...props }) {
  return <span className={cn("ui-badge", variants[variant], className)} {...props} />;
}

export { Badge };
