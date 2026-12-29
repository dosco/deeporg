import React from "react";
import { Button } from "@/components/ui/button";

function describe(change) {
  if (change.kind === "metric") {
    if (change.errors) return "No numeric comparison available";
    const sign = change.changed && !change.delta.startsWith("-") ? "+" : "";
    return `${change.before} → ${change.after} (${sign}${change.delta})`;
  }
  if (!change.changed) return change.partial ? "No change in the visible data" : "Unchanged";
  if (change.kind === "spreadsheet") {
    const cells = change.cells || [];
    return `${change.cell_count} changed · ${cells.join(", ")}${change.cell_count > cells.length ? "…" : ""}`;
  }
  return `${change.added || 0} added · ${change.removed || 0} removed`;
}

export function DocumentComparison({ before, after, onAsk, disabled }) {
  const changes = after.changes || [];
  const date = view => new Date(view.snapshot.finished_at).toLocaleString();
  return <section className="grid gap-2 rounded-lg border border-border p-4 text-sm" aria-label="Report comparison">
    <h3 className="font-semibold">What changed</h3>
    <p className="text-xs text-muted-foreground">{date(before)} → {date(after)}</p>
    {changes.length === 0 && <p>No data blocks to compare.</p>}
    {changes.map(change => <div key={change.block} className="flex flex-wrap items-center gap-2 border-t py-2">
      <div className="mr-auto min-w-0">
        <div className="break-words font-medium">{change.title}</div>
        <div className="break-words tabular-nums">{describe(change)}</div>
        {change.partial && <p>Query limit reached. Only visible rows were compared.</p>}
        {change.errors && change.kind === "spreadsheet" && <p>Some cells have errors.</p>}
      </div>
      {onAsk && <Button size="sm" variant="outline" disabled={disabled}
        onClick={() => onAsk(change)}>{after.capture ? "Ask about change" : "Save comparison and ask"}</Button>}
    </div>)}
  </section>;
}
