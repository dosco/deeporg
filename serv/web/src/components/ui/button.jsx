import * as React from "react";

import { cn } from "@/lib/utils";

const variants = {
  default: "bg-[linear-gradient(180deg,color-mix(in_srgb,var(--primary)_52%,#fff)_0%,color-mix(in_srgb,var(--primary)_86%,#fff)_100%)] text-primary-foreground shadow-[inset_0_0_0_1px_rgba(255,255,255,0.55),0_8px_22px_-10px_var(--glow)] hover:-translate-y-px hover:shadow-[inset_0_0_0_1px_rgba(255,255,255,0.7),0_12px_26px_-10px_var(--glow)]",
  contrast: "bg-foreground font-semibold text-background hover:bg-foreground/88",
  destructive: "bg-destructive text-white hover:bg-destructive/88",
  outline: "border border-input bg-transparent hover:border-brand hover:text-accent-foreground",
  secondary: "bg-raised text-secondary-foreground shadow-soft hover:bg-card hover:text-heading",
  link: "text-brand underline-offset-4 hover:underline",
};

export function Button({ as: Component = "button", className, variant = "default", size = "default", ...props }) {
  return <Component data-size={size} data-variant={variant}
    className={cn("ui-button", variants[variant], className)} {...props} />;
}
