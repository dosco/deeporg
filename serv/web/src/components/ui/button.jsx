import * as React from "react";

import { cn } from "@/lib/utils";

const variants = {
  contrast: "bg-foreground font-semibold text-background hover:bg-foreground/88",
  destructive: "bg-destructive text-white dark:text-background hover:bg-destructive/88",
  outline: "border border-input bg-transparent hover:border-brand hover:text-accent-foreground",
  secondary: "border border-input bg-raised text-secondary-foreground hover:bg-muted hover:text-heading",
  link: "text-brand underline-offset-4 hover:underline",
};

export function Button({ as: Component = "button", className, variant = "default", size = "default", ...props }) {
  return <Component data-size={size} data-variant={variant}
    className={cn("ui-button", variants[variant], className)} {...props} />;
}
