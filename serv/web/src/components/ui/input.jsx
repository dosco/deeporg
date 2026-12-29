import * as React from "react";

import { cn } from "@/lib/utils";

const Input = React.forwardRef(({ className, type, compact, compose, ...props }, ref) => {
  const choice = type === "checkbox" || type === "radio";
  const style = choice ? "ui-choice" : compose ? "compose-field" : "ui-input";
  return <input type={type} ref={ref}
    className={cn(style, compact && "ui-compact", className)} {...props} />;
});
Input.displayName = "Input";

export { Input };
