import React, { useId, useLayoutEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "@/app/router";
import { ArrowRight } from "@/components/icons";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { usePulse } from "../services/pulse";

const series = [
  { key: "verified", label: "Verified tasks", color: "#58e4cf" },
  { key: "unchecked", label: "Unchecked tasks", color: "#bf9dff" },
  { key: "completed", label: "Completed runs", color: "#77bcff" },
  { key: "failed", label: "Failed runs", color: "#ffb765" },
];
const search = "?view=explore&section=activity";
export const activityPath = "/user/pulse" + search;
const number = new Intl.NumberFormat();
const shortDate = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short", timeZone: "UTC" });
// These are calendar dates in the reporting zone, independent of the browser's zone.
const dateLabel = day => shortDate.format(new Date(day));

function ActivityPlot({ days, rows, flat, expanded }) {
  const id = useId().replace(/:/g, "");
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
  const x = (day, y) => left + day * span / (days.length - 1) + depth * (1 - y / base);
  const peak = Math.max(1, ...rows.flatMap(row => row.values));
  const scale = (rowHeight - 15) / peak;
  const summary = rows.map(row => row.label + " " + number.format(row.total)).join(", ");

  return <svg ref={svg} className="block w-full tabular-nums" height={height} viewBox={`0 0 ${width} ${height}`}
    role="img" aria-label={summary}>
    <defs>
      <pattern id={id + "dots"} width="7" height="6" patternUnits="userSpaceOnUse">
        <circle cx="1" cy="1" r="0.9" fill="#fff" opacity=".32" />
      </pattern>
    </defs>
    <g stroke="#a1d6ed" strokeWidth="1">
      {Array.from({ length: (days.length - 1) * 4 + 1 }, (_, i) =>
        <line key={i} x1={x(i / 4, 0)} y1="0" x2={x(i / 4, base)} y2={base} opacity={i % 4 ? .067 : .23} />)}
      {Array.from({ length: rows.length * 5 + 1 }, (_, i) => {
        const y = i * rowHeight / 5;
        return <line key={i} x1={x(0, y)} x2={x(days.length - 1, y)} y1={y} y2={y} opacity={i % 5 ? .055 : .18} />;
      })}
    </g>
    {rows.map(({ key, label, color, values, total }, i) => {
      const y = (i + 1) * rowHeight;
      const mid = y - rowHeight / 2;
      const points = values.map((v, d) => [x(d, y), y - v * scale]);
      const line = "M" + points.join(" L");
      const area = line + " V" + y + " H" + points[0][0] + " Z";
      const gradient = id + key;
      const count = number.format(total);
      return <g key={key} fill={color}>
        <text x={compact ? 0 : 13} y={mid + (compact ? -5 : 5)} fontSize={compact ? 11.5 : 13} fontWeight="500">{label}</text>
        {!compact && <circle cx="3" cy={mid} r="3" />}
        <text x={compact ? 0 : left - 16} textAnchor={compact ? "start" : "end"} y={mid + (compact ? 16 : 6)}
          fill="#f2f8ff" fontSize={Math.min(19, 92 / count.length)} fontWeight="600">{count}</text>
        <linearGradient id={gradient} x1="0" x2="0" y1="0" y2="1">
          <stop stopColor={color} stopOpacity=".35" />
          <stop offset="1" stopColor={color} stopOpacity=".035" />
        </linearGradient>
        <path d={area} fill={`url(#${gradient})`} />
        <path d={area} fill={`url(#${id}dots)`} opacity=".6" />
        <path d={`M${x(0, y)} ${y}h${span}`} stroke={color} opacity=".45" />
        <g fill="none" stroke={color} strokeLinejoin="round">
          {!flat && [1, 2, 3, 4].map(z =>
            <path key={z} d={line} transform={`translate(${z * depth * 2 / base}, ${-2 * z})`} opacity={.19 - z * .035} />)}
          <path d={line} strokeWidth="7" opacity=".11" />
          <path d={line} strokeWidth="2.5" />
        </g>
        {points.map(([px, py], d) => <g key={d}>
          <line x1={px} y1={y} x2={px} y2={py} stroke={color} opacity=".55" />
          {d === days.length - 1 && <circle cx={px} cy={py} r="9" opacity=".21" />}
          <circle cx={px} cy={py} r={d === days.length - 1 ? 4 : 3} />
          <title>{dateLabel(days[d])} · {label} {number.format(values[d])}</title>
        </g>)}
      </g>;
    })}
    {days.map((day, i) => <text key={day} x={x(i, base)} y={base + 20} fontSize={compact ? 11 : 12}
      textAnchor="middle" fill="#aec3d3">{weekday.format(new Date(day)).slice(0, span < 160 ? 2 : 3)}</text>)}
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
    <section aria-label="Your activity" className="min-w-0 overflow-hidden rounded-2xl border border-[#284052] bg-[#091722] bg-[radial-gradient(ellipse_at_40%_80%,#10313e88,transparent_75%)] text-[#edf7ff]">
      <div className="flex items-center justify-between gap-2 px-4 pt-4 sm:px-6 sm:pt-5">
        <div>
          <h2 className="text-lg font-semibold leading-tight tracking-tight">Last 7 days</h2>
          <p className="mt-1 text-sm text-[#aec3d3]">{dateLabel(days[0])} – {dateLabel(days.at(-1))}</p>
        </div>
        {plot && !quiet && <div role="group" aria-label="Chart view" className="flex rounded-xl bg-[#1c2e3b] p-1">
          {["3D", "2D"].map(mode => <button type="button" key={mode} aria-pressed={flat === (mode === "2D")}
            className="min-h-9 min-w-10 rounded-lg px-2 text-sm font-medium text-[#b4c9db] hover:text-white aria-pressed:bg-[#374b5b] aria-pressed:text-white sm:min-w-12"
            onClick={() => setFlat(mode === "2D")}>{mode}</button>)}
        </div>}
      </div>
      {preview ? <Link to={activityPath + (flat ? "&mode=flat" : "")} className="group block focus-visible:outline-offset-[-3px]">
        {!quiet && <div className="px-4 py-4 sm:px-6">{plot}</div>}
        {quiet && <p className="px-4 py-5 text-sm sm:px-6">No activity recorded in the last 7 days.</p>}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[#2a414f] bg-white/[.025] px-4 py-3 group-hover:bg-white/[.06] sm:px-6">
          <span className="text-xs text-[#aec3d3]">{note}</span>
          <span className="inline-flex items-center gap-2 text-sm font-medium text-[#71ebdc]">Explore results <ArrowRight className="size-4" aria-hidden="true" /></span>
        </div>
      </Link> : <div className="grid gap-3 px-4 py-4 sm:px-6">
        {quiet ? <p>No activity recorded in the last 7 days.</p> : plot}
        <p className="text-sm text-[#aec3d3]">{note}</p>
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
