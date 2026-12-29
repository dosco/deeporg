import React from "react";
import { cn } from "@/lib/utils";

// Keep the semantics of the item (article, list item, form or section).
export function Card({ as: Component = "section", compact, className, ...props }) {
  return <Component className={cn("ui-panel", compact && "grid gap-3 text-sm leading-5 [overflow-wrap:anywhere]", className)} {...props} />;
}
