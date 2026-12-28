import * as React from "react";

import { cn } from "@/lib/utils";

const variants = {
  default: "*:data-[slot=bubble-content]:bg-primary *:data-[slot=bubble-content]:text-primary-foreground *:data-[slot=bubble-content]:shadow-glow",
  secondary: "*:data-[slot=bubble-content]:bg-secondary *:data-[slot=bubble-content]:text-secondary-foreground",
  muted: "*:data-[slot=bubble-content]:bg-card",
  outline: "*:data-[slot=bubble-content]:border-border *:data-[slot=bubble-content]:bg-background",
  ghost: "*:data-[slot=bubble-content]:rounded-none *:data-[slot=bubble-content]:bg-transparent *:data-[slot=bubble-content]:p-0",
  destructive: "*:data-[slot=bubble-content]:bg-destructive/10 *:data-[slot=bubble-content]:text-destructive",
};

function Bubble({ variant = "default", align = "start", className, ...props }) {
  return <div data-slot="bubble" data-variant={variant} data-align={align} className={cn("group/bubble relative flex ui-bubble min-w-0 flex-col gap-1", variants[variant], align === "end" && "self-end", className)} {...props} />;
}

function BubbleContent({ className, ...props }) {
  return <div data-slot="bubble-content" className={cn("ui-bubble-content", className)} {...props} />;
}

export { Bubble, BubbleContent };
