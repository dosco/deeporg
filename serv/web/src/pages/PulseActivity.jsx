import React, { useLayoutEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "@/app/router";
import { ArrowRight } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { usePulse } from "../services/pulse";

const series = [
  { key: "verified", label: "Verified tasks", color: "var(--viz-1)" },
  { key: "unchecked", label: "Unchecked tasks", color: "var(--viz-3)" },
  { key: "completed", label: "Completed runs", color: "var(--viz-2)" },
  { key: "failed", label: "Failed runs", color: "var(--warning)" },
];
const search = "?view=explore&section=activity";
export const activityPath = "/user/pulse" + search;
const number = new Intl.NumberFormat();
const shortDate = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short", timeZone: "UTC" });
// These are calendar dates in the reporting zone, independent of the browser's zone.
const dateLabel = day => shortDate.format(new Date(day));

function ActivityPlot({ days, rows, flat, expanded }) {
  const svg = useRef(null);
  const [width, setWidth] = useState(640);
  useLayoutEffect(() => {
    const target = svg.current;
    if (!window.ResizeObserver) return;
    const resize = new ResizeObserver(([entry]) => setWidth(Math.round(entry.contentRect.width)));
    resize.observe(target);
    return () => resize.disconnect();
  }, []);

  const compact = width < 460;
  const rowHeight = expanded ? 76 : compact ? 52 : 56;
  const base = rows.length * rowHeight;
  const height = base + 28;
  const left = compact ? 102 : 196;
  const depth = flat ? 0 : Math.min(width * 0.068, base * 0.24);
  const span = Math.max(90, width - left - depth - 12);
  const lastDay = days.length - 1;
  const x = (day, y) => left + day * span / lastDay + depth * (1 - y / base);
  const gridSteps = flat ? 1 : 4;
  const peak = Math.max(1, ...rows.flatMap(row => row.values));
  const scale = (rowHeight - 15) / peak;
  const summary = rows.map(row => row.label + " " + number.format(row.total)).join(", ");

  return <svg ref={svg} className="block w-full tabular-nums" height={height} viewBox={`0 0 ${width} ${height}`}
    role="img" aria-label={summary}>
    {!flat && <g fill="var(--muted-foreground)">
      {rows.map(({ key }, i) => {
        const top = i * rowHeight;
        const bottom = top + rowHeight;
        const plane = [[x(0, top), top], [x(lastDay, top), top], [x(lastDay, bottom), bottom], [x(0, bottom), bottom]];
        return <polygon key={key} points={plane.join(" ")} opacity={i % 2 ? ".03" : ".07"} />;
      })}
    </g>}
    <g stroke="var(--border)" strokeWidth="1">
      {Array.from({ length: lastDay * gridSteps + 1 }, (_, i) => {
        const day = i / gridSteps;
        return <line key={i} x1={x(day, 0)} y1="0" x2={x(day, base)} y2={base} opacity={i % gridSteps ? ".45" : "1"} />;
      })}
      {Array.from({ length: rows.length * gridSteps + 1 }, (_, i) => {
        const y = i * rowHeight / gridSteps;
        return <line key={i} x1={x(0, y)} y1={y} x2={x(lastDay, y)} y2={y} opacity={i % gridSteps ? ".45" : "1"} />;
      })}
    </g>
    {rows.map(({ key, label, color, values, total }, i) => {
      const y = (i + 1) * rowHeight;
      const mid = y - rowHeight / 2;
      const points = values.map((v, d) => [x(d, y), y - v * scale]);
      const line = "M" + points.join(" L");
      const area = line + " V" + y + " H" + points[0][0] + " Z";
      const count = number.format(total);
      return <g key={key} fill={color}>
        <text x="0" y={mid + (compact ? -5 : 5)} fontSize={compact ? 11.5 : 13} fontWeight="500">{label}</text>
        <text x={compact ? 0 : left - 16} textAnchor={compact ? "start" : "end"} y={mid + (compact ? 16 : 6)}
          fill="var(--heading)" fontSize={Math.min(19, 92 / count.length)} fontWeight="600">{count}</text>
        <path d={area} opacity=".12" />
        <path d={line} fill="none" stroke={color} strokeLinejoin="round" strokeWidth="2" />
        {points.map(([px, py], d) => <g key={d}>
          <circle cx={px} cy={py} r={d === days.length - 1 ? 3.25 : 2.25} />
          <title>{dateLabel(days[d])} · {label} {number.format(values[d])}</title>
        </g>)}
      </g>;
    })}
    {days.map((day, i) => <text key={day} x={x(i, base)} y={base + 20} fontSize={compact ? 11 : 12}
      textAnchor="middle" fill="var(--muted-foreground)">{weekday.format(new Date(day)).slice(0, span < 160 ? 2 : 3)}</text>)}
  </svg>;
}

function DailyCounts({ activity }) {
  const groups = [
    { section: "tasks", label: "Tasks", first: "verified", second: "unchecked", units: "verified / unchecked" },
    { section: "runs", label: "Agent runs", first: "completed", second: "failed", units: "completed / failed" },
  ].filter(group => activity[group.first]);
  return <Card className="grid min-w-0 gap-3">
    <h2 className="font-display text-xl">Activity by day</h2>
    <Table aria-label="Activity by day">
      <TableHeader><TableRow>
        <TableHead className="px-1">Day</TableHead>
        {groups.map(g => <TableHead key={g.section} className="whitespace-normal px-1 pb-2 text-right">
          {g.label}<span className="block font-sans text-xs font-normal normal-case tracking-normal">{g.units}</span>
        </TableHead>)}
      </TableRow></TableHeader>
      <TableBody>{activity.days.map((day, i) =>
        <TableRow key={day}>
          <TableCell className="whitespace-nowrap px-1"><time dateTime={day}>{dateLabel(day)}</time></TableCell>
          {groups.map(g => {
            const a = activity[g.first][i], b = activity[g.second][i];
            return <TableCell key={g.section} className="px-1 text-right">{a + b > 0
              ? <Link className="py-2 text-heading underline decoration-border underline-offset-4 hover:text-brand"
                  aria-label={`${dateLabel(day)} · ${g.label} · ${number.format(a)} ${g.first}, ${number.format(b)} ${g.second}`}
                  to={`/user/pulse?view=explore&section=${g.section}&day=${day}`}>
                  {number.format(a)} / {number.format(b)}
                </Link> : "0 / 0"}</TableCell>;
          })}
        </TableRow>).reverse()}</TableBody>
    </Table>
    <p className="text-xs leading-5 text-muted-foreground">Select counts to see the work behind them.
      {activity.verified && " Unchecked tasks closed without verification."}
      {activity.completed && " Completed runs can include a blocked request or an error reply. Stopped runs are excluded."}
    </p>
  </Card>;
}

export function PulseActivity({ data, preview = false }) {
  const [params] = useSearchParams();
  const [flat, setFlat] = useState(params.get("mode") === "flat");
  const { activity, zone } = data.explore;
  const rows = series.filter(row => activity[row.key]).map(row =>
    ({ ...row, values: activity[row.key], total: activity[row.key].reduce((n, v) => n + v, 0) }));
  const days = activity.days;
  const plot = rows.length > 0 && <ActivityPlot days={days} rows={rows} flat={flat} expanded={!preview} />;
  const quiet = !data.partial && !rows.some(row => row.total);
  const note = data.partial ? "Run counts unavailable" : "Today so far · " + zone;
  return <>
    <section aria-label="Your activity" className="min-w-0 overflow-hidden rounded-2xl border border-[light-dark(#cbd9e0,#2b4250)] bg-[light-dark(#f1f6f8,#0b1924)] bg-[radial-gradient(ellipse_at_40%_80%,light-dark(#dceaf080,#14334280),transparent_75%)] text-foreground shadow-soft">
      <div className="flex items-center justify-between gap-2 px-4 pt-4 sm:px-6 sm:pt-5">
        <div>
          <h2 className="text-lg font-semibold leading-tight tracking-tight text-heading">Last 7 days</h2>
          <p className="mt-1 text-sm text-muted-foreground">{dateLabel(days[0])} – {dateLabel(days.at(-1))}</p>
        </div>
        {plot && !quiet && <div role="group" aria-label="Chart view" className="flex shrink-0 gap-0.5 rounded-lg bg-muted p-0.5">
          {["3D", "2D"].map(mode => <Button type="button" key={mode} variant="ghost" size="sm" aria-pressed={flat === (mode === "2D")}
            className="min-w-11 rounded-md text-muted-foreground aria-pressed:bg-foreground/12 aria-pressed:font-semibold aria-pressed:text-heading"
            onClick={() => setFlat(mode === "2D")}>{mode}</Button>)}
        </div>}
      </div>
      {preview ? <Link to={activityPath + (flat ? "&mode=flat" : "")} className="group block focus-visible:outline-offset-[-3px]">
        {!quiet && <div className="px-4 py-4 sm:px-6">{plot}</div>}
        {quiet && <p className="px-4 py-5 text-sm sm:px-6">No activity recorded in the last 7 days.</p>}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t px-4 py-3 group-hover:bg-accent sm:px-6">
          <span className="text-xs text-muted-foreground">{note}</span>
          <span className="inline-flex items-center gap-2 text-sm font-medium text-heading">Explore results <ArrowRight className="size-4" aria-hidden="true" /></span>
        </div>
      </Link> : <div className="grid gap-3 px-4 py-4 sm:px-6">
        {quiet ? <p>No activity recorded in the last 7 days.</p> : plot}
        <p className="text-sm text-muted-foreground">{note}</p>
      </div>}
    </section>
    {!preview && plot && !quiet && <DailyCounts activity={activity} />}
  </>;
}

// Fetch the same summary as Explore independently of the decision queue.
export function ActivityPreview({ fallback }) {
  const query = usePulse(search);
  if (query.isLoading) return <p role="status" className="text-sm text-muted-foreground">Checking activity…</p>;
  if (query.error || !query.data?.explore?.activity) return <>
    <p className="text-sm text-muted-foreground" role="status">Activity couldn’t be checked.</p>
    {fallback}
  </>;
  return <PulseActivity data={query.data} preview />;
}
