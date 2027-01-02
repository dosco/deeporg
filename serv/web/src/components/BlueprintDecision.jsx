import React from "react";

export function BlueprintDecision({ effect, children }) {
  return <div className="grid min-w-0 gap-2">
    {effect && <p className="max-w-prose leading-5">{effect}</p>}
    <div className="flex flex-wrap items-center gap-2">{children}</div>
  </div>;
}

export function BlueprintDetails({ label, children }) {
  return <details className="min-w-0 border-t">
    <summary className="cursor-pointer py-2 font-medium text-heading focus-visible:outline focus-visible:outline-2 focus-visible:outline-ring">{label}</summary>
    <div className="grid min-w-0 gap-2 pb-3">{children}</div>
  </details>;
}
