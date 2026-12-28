import React, { createContext, useContext, useId, useState } from "react";
import { cn } from "@/lib/utils";

const Selection = createContext(null);

export function Tabs({ value, defaultValue, onValueChange, children, ...props }) {
  const id = useId();
  const [local, setLocal] = useState(defaultValue);
  const selection = { id, active: value ?? local, select: onValueChange ?? setLocal };
  // Some lists filter an external view, others have one panel per tab.
  const panels = React.Children.toArray(children).some(child => child.type === TabsContent);
  return (
    <Selection.Provider value={{ ...selection, panels }}>
      <div {...props}>{children}</div>
    </Selection.Provider>
  );
}

function navigate(event) {
  if (event.altKey || event.metaKey || event.ctrlKey) return;
  const { key, currentTarget, target } = event;
  if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(key)) return;
  const tabs = Array.from(currentTarget.querySelectorAll('[role="tab"]:enabled'));
  const index = tabs.indexOf(target);
  if (index < 0) return;
  event.preventDefault();
  const step = key === "ArrowLeft" ? -1 : 1;
  const next = key === "Home" ? 0 : key === "End" ? tabs.length - 1 : (index + step + tabs.length) % tabs.length;
  tabs[next].focus();
  tabs[next].click();
}

export function TabsList({ className, ...props }) {
  return <div role="tablist" onKeyDown={navigate}
    className={cn("ui-tabs-list", className)} {...props} />;
}

export function TabsTrigger({ value, className, ...props }) {
  const { id, active, select, panels } = useContext(Selection);
  const selected = value === active;
  return (
    <button type="button" role="tab" id={id + "-tab-" + value} aria-selected={selected}
      aria-controls={panels ? id + "-panel-" + value : undefined}
      tabIndex={selected ? 0 : -1}
      onClick={() => { if (!selected) select(value); }}
      className={cn(
        "relative inline-flex min-h-(--control) cursor-pointer items-center justify-center gap-1.5 whitespace-nowrap px-0 text-sm font-medium transition-colors outline-none hover:text-foreground focus-visible:ring-ring focus-visible:ring-2 disabled:pointer-events-none disabled:opacity-50 aria-selected:font-bold aria-selected:text-foreground after:absolute after:inset-x-0 after:bottom-1 after:h-px after:bg-transparent after:transition-colors aria-selected:after:bg-brand",
        className
      )}
      {...props}
    />
  );
}

export function TabsContent({ value, children, className }) {
  const { id, active } = useContext(Selection);
  return (
    <div role="tabpanel" id={id + "-panel-" + value} aria-labelledby={id + "-tab-" + value}
      tabIndex={0} hidden={active !== value} className={cn("ui-tab-panel", className)}>
      {active === value && children}
    </div>
  );
}
