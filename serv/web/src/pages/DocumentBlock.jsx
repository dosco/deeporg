import React from "react";
import { MarkdownContent } from "@/components/ui/markdown-content";
import { AnswerDisplay, DisplayTable, chartPlan } from "./AnswerDisplay";

export function chartView(block, result) {
  const field = (name) => result.columns.find(column => column.name === name);
  const columns = [{ ...field(block.x), role: block.mark === "bar" ? "text" : "time" }, field(block.y)];
  const hint = { ...result, columns, kind: block.mark };
  const plan = chartPlan(hint);
  return { hint, canChart: Boolean(plan.chart), plan };
}

export function Block({ block, result, chart, showChartTable, workspace, valueDomain }) {
  if (block.kind === "markdown") return <MarkdownContent value={block.text} />;
  if (!result?.rows?.length) return <p>No matching records.</p>;
  if (block.kind === "metric") {
    const value = result.rows[0][block.field];
    return <p className="text-3xl font-semibold tracking-tight tabular-nums">{value == null ? "No data" : String(value)}</p>;
  }
  if (block.kind === "table") {
    const columns = block.fields.map(name => result.columns.find(column => column.name === name));
    return <DisplayTable includeKeys hint={{ ...result, columns }} />;
  }
  if (!chart) chart = chartView(block,result);
  // Keep a single point, missing value or unsupported chart visible as data.
  return !showChartTable && chart.canChart
    ? <AnswerDisplay hint={chart.hint} embedded={workspace} valueDomain={valueDomain} />
    : <DisplayTable includeKeys hint={chart.hint} />;
}
