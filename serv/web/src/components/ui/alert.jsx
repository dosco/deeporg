import * as React from "react";

import { cn } from "@/lib/utils";

const variants = {
  default: "bg-card text-card-foreground shadow-soft",
  destructive: "bg-destructive/10 text-destructive [&_[data-slot=alert-description]]:text-foreground/85",
  warning: "bg-warning/10 text-warning [&_[data-slot=alert-description]]:text-foreground/85",
  success: "bg-success/10 text-success [&_[data-slot=alert-description]]:text-foreground/85",
};

const Alert = React.forwardRef(({ className, variant = "default", ...props }, ref) => (
  <div ref={ref} role="alert" className={cn("relative grid w-full min-w-0 grid-cols-1 gap-2 rounded-xl p-4 [overflow-wrap:anywhere] text-sm [&>svg]:absolute [&>svg]:left-4 [&>svg]:top-4 [&>svg~*]:pl-7", variants[variant], className)} {...props} />
));
Alert.displayName = "Alert";

const AlertTitle = React.forwardRef(({ className, ...props }, ref) => (
  <strong ref={ref} className={cn("font-bold leading-none tracking-tight", className)} {...props} />
));
AlertTitle.displayName = "AlertTitle";

const AlertDescription = React.forwardRef(({ className, ...props }, ref) => (
  <div ref={ref} data-slot="alert-description" className={cn("text-sm leading-6 [&_p]:leading-relaxed", className)} {...props} />
));
AlertDescription.displayName = "AlertDescription";

export { Alert, AlertTitle, AlertDescription };
