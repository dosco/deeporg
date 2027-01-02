import React from "react";

import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "@/lib/utils";
import { DepthTrend } from "./DepthTrend";
import "./answer-display.css";

// Answer displays draw the engine's display hints under an answer. A hint
// already says which field names the rows, which is a measure and which is a
// time, and suggests a form; nothing here reads the answer's prose. A value
// hint draws nothing: the answer already states the number.

const SERIES = ["var(--viz-1)", "var(--viz-2)", "var(--viz-3)"];
const MAX_HINTS = 3;
const TABLE_PREVIEW_ROWS = 8;

export function AnswerDisplays({ hints }) {
  const shown = (Array.isArray(hints) ? hints : []).filter((hint) => displayable(hint)).slice(0, MAX_HINTS);
  if (shown.length === 0) {
    return null;
  }
  return (
    <div className="grid w-full min-w-0 grid-cols-[minmax(0,1fr)] gap-6">
      {shown.map((hint, index) => <AnswerDisplay key={`${hint.root}-${index}`} hint={hint} labelled={shown.length > 1} />)}
    </div>
  );
}

function displayable(hint) {
  return hint && Array.isArray(hint.rows) && hint.rows.length > 0 && Array.isArray(hint.columns) && hint.kind !== "value";
}

export function AnswerDisplay({ hint, labelled = false, embedded = false, valueDomain }) {
  const plan = React.useMemo(() => chartPlan(hint), [hint]);
  const [showTable, setShowTable] = React.useState(false);
  const caption = (labelled && hint.question) || plan.caption;
  const rowNote = hint.truncated ? `first ${hint.rows.length} of ${formatNumber(hint.row_count)} rows` : `${formatNumber(hint.rows.length)} ${hint.rows.length === 1 ? "row" : "rows"}`;

  if (!plan.chart) {
    return (
      <figure className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2">
        <figcaption className="flex items-center justify-between gap-3 text-xs text-muted-foreground">
          <span className="min-w-0 truncate">{caption}</span>
          <Button type="button" variant="ghost" size="sm" onClick={() => setShowTable((value) => !value)} aria-expanded={showTable}>
            {showTable ? "Hide table" : `Show table · ${rowNote}`}
          </Button>
        </figcaption>
        {showTable && <DisplayTable hint={hint} />}
      </figure>
    );
  }
  return (
    <figure className={cn("grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2",embedded && "doc-embedded-chart")}>
      <figcaption className={embedded ? "sr-only" : "flex items-center justify-between gap-3 text-xs text-muted-foreground"}>
        <span className="min-w-0 truncate">{caption}</span>
        {!embedded && <Button type="button" variant="ghost" size="sm" onClick={() => setShowTable((value) => !value)} aria-pressed={showTable}>
          {showTable ? "Chart" : "Table"}
        </Button>}
      </figcaption>
      {showTable ? <DisplayTable hint={hint} /> : plan.chart === "bar"
        ? <BarDisplay plan={plan} domain={valueDomain || plan.domain} />
        : <LineDisplay plan={plan} domain={valueDomain || plan.domain} />}
      {hint.truncated && <p className="text-xs text-muted-foreground">Showing the {rowNote}.</p>}
    </figure>
  );
}

// chartPlan reads the hint's columns into what a form needs. A hint whose
// values don't fit the form it suggests (a negative bar, an unreadable time)
// falls back to a table rather than drawing something misleading.
export function chartPlan(hint) {
  const columns = displayColumns(hint);
  const rows = hint?.rows || [];
  const measures = columns.filter((column) => column.role === "measure");
  const labels = columns.filter((column) => column.role === "text" || column.role === "reference");
  const time = columns.find((column) => column.role === "time");
  const table = { chart: "", caption: humanize(hint?.root || "result") };

  const label = hint?.label ? labels.find((column) => column.name === hint.label) : labels.length === 1 ? labels[0] : null;
  if (hint?.kind === "bar" && label && measures.length === 1 && rows.length >= 2 && rows.length <= 30 && !hint.truncated) {
    const measure = measures[0];
    if (rows.some((row) => valueAt(row, label.name) == null)) return table;
    const bars = rows.map((row) => ({ label: textValue(valueAt(row, label.name)), value: measureValue(valueAt(row, measure.name), measure) }));
    const names = bars.map((bar) => bar.label.trim());
    if (names.includes("") || new Set(names).size !== rows.length || bars.some((bar) => bar.value == null || bar.value < 0)) {
      return table;
    }
    const caption = measure.currency && label.name === "name"
      ? columnTitle(measure)
      : `${columnTitle(measure)} by ${columnTitle(label).toLowerCase()}`;
    return { chart: "bar", caption, measure, bars, domain: { min: 0, max: Math.max(...bars.map((bar) => bar.value)) } };
  }

  if (hint?.kind === "line" && time && measures.length >= 1) {
    // A shared axis cannot represent different currencies or a mix of money and counts.
    if (measures.length > SERIES.length || measures.some((measure) => measure.currency !== measures[0].currency || (!measure.currency && measure.unit !== measures[0].unit))) {
      return table;
    }
    const series = measures;
    const points = rows.map((row) => ({ x: timeValue(valueAt(row, time.name)), raw: valueAt(row, time.name), values: series.map((measure) => measureValue(valueAt(row, measure.name), measure)) }));
    if (points.length < 2 || points.some((point) => point.x == null || point.values.some((value) => value == null)) || new Set(points.map((point) => point.x)).size !== points.length) {
      return table;
    }
    points.sort((a, b) => a.x - b.x);
    const values = points.flatMap((point) => point.values);
    const domain = { min: Math.min(0, ...values), max: Math.max(0, ...values) };
    if (!Number.isFinite(domain.max - domain.min) || !Number.isFinite(points.at(-1).x - points[0].x)) return table;
    return { chart: "line", caption: `${series.map(columnTitle).join(", ")} over ${columnTitle(time).toLowerCase()}`, series, points, time, domain };
  }
  return table;
}

function BarDisplay({ plan, domain }) {
  const max = domain.max || 1;
  return (
    <ol className="chart-surface chart-bars grid grid-cols-[fit-content(35%)_minmax(0,1fr)_auto] gap-x-3 gap-y-2.5" aria-label={plan.caption}>
      {plan.bars.map((bar, index) => (
        <li key={`${bar.label}-${index}`} className="col-span-full grid grid-cols-subgrid items-center text-sm">
          <span className="truncate" title={bar.label}>{bar.label}</span>
          <span className="chart-track flex min-w-0 items-center" aria-hidden="true">
            <span className="chart-bar" style={{ width: `${Math.max((bar.value / max) * 100, bar.value > 0 ? 1 : 0)}%` }} />
          </span>
          <span className="text-right text-xs font-medium tabular-nums text-heading">{formatNumber(bar.value, plan.measure.currency)}</span>
        </li>
      ))}
    </ol>
  );
}

const LINE_HEIGHT = 184;
const STROKES = [undefined, "7 4", "2 4"];

function LineDisplay({ plan, domain }) {
  const [ref, width] = useWidth(560);
  const [active, setActive] = React.useState(-1);
  const [depth, setDepth] = React.useState(true);
  const fillID = React.useId();
  const dotsID = React.useId();
  const { points, series } = plan;
  const dateFormat = React.useMemo(() => {
    const options = dateFormatOptions(points);
    return options && new Intl.DateTimeFormat(undefined, options);
  }, [points]);
  const currency = series[0].currency;
  const single = series.length === 1;
  const ticks = niceTicks(domain.min, domain.max, 4, currency ? 10 ** -series[0].digits : 0);
  const yMin = ticks[0];
  const yMax = ticks[ticks.length - 1];
  const compact = Math.max(Math.abs(yMin), Math.abs(yMax)) >= 10000;
  const tickLabels = ticks.map((tick) => formatNumber(tick, currency, compact));
  const last = points[points.length - 1];
  const latest = series.map((measure, index) => formatNumber(last.values[index], measure.currency));
  const steps = depth ? Math.max(1, series.length - 1) : 0;
  const offsetX = Math.min(27, width * 0.055);
  const offsetY = single ? 30 : 83;
  const left = 12 + 7 * Math.max(...tickLabels.map((label) => label.length));
  const valueRoom = 18 + 8 * Math.max(...latest.map((label) => label.length));
  const showEndValue = (depth || single) && width - left - offsetX * steps - valueRoom >= 90;
  const right = showEndValue ? valueRoom : 12;
  const top = depth ? 25 + offsetY * steps : 14;
  const bottom = depth ? top + (single ? 128 : 68) : LINE_HEIGHT - 24;
  const height = depth ? bottom + 24 : LINE_HEIGHT;
  const innerWidth = Math.max(width - left - right - offsetX * steps, 1);
  const x0 = points[0].x;
  const xSpan = last.x - x0 || 1;
  const xAt = (point) => left + ((point.x - x0) / xSpan) * innerWidth;
  const yAt = (value) => bottom - ((value - yMin) / (yMax - yMin || 1)) * (bottom - top);
  const labelDate = (point) => dateFormat && typeof point.raw === "string" ? dateFormat.format(point.x) : String(point.raw);
  const dateTicks = timeTicks(points, xAt, labelDate);
  const point = active >= 0 ? points[Math.min(active, points.length - 1)] : null;
  const lines = series.map((_, index) => points.map((p, i) => `${i === 0 ? "M" : "L"}${xAt(p)},${yAt(p.values[index])}`).join(" "));
  const baseline = yAt(Math.max(yMin, 0));
  const area = single ? `${lines[0]} L${xAt(last)},${baseline} L${xAt(points[0])},${baseline}Z` : "";

  const pick = (event) => {
    const box = ref.current?.getBoundingClientRect();
    if (!box) {
      return;
    }
    const x = event.clientX - box.left;
    const y = event.clientY - box.top;
    let nearest = 0;
    let closest = Infinity;
    points.forEach((candidate, index) => {
      const distance = depth && !single
        ? Math.min(...candidate.values.map((value, lane) => Math.hypot(xAt(candidate) + offsetX * lane - x, (yAt(value) - offsetY * lane - y) * 0.6)))
        : Math.abs(xAt(candidate) - x);
      if (distance >= closest) return;
      nearest = index;
      closest = distance;
    });
    setActive(nearest);
  };
  const onKeyDown = (event) => {
    if (event.key === "ArrowRight" || event.key === "ArrowLeft") {
      event.preventDefault();
      const step = event.key === "ArrowRight" ? 1 : -1;
      setActive((current) => Math.min(points.length - 1, Math.max(0, (current < 0 ? (step > 0 ? -1 : points.length) : current) + step)));
    }
  };
  return (
    <div className="chart-surface grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2"
      onPointerLeave={(event) => {
        const panel = event.currentTarget;
        if (event.pointerType !== "touch" && !panel.contains(panel.ownerDocument.activeElement)) setActive(-1);
      }}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) setActive(-1); }}>
      <div className="flex min-w-0 flex-wrap-reverse items-center justify-end gap-x-2 gap-y-1">
        {!single && (!depth || !showEndValue) && (
          <ul className="chart-legend mr-auto flex flex-wrap gap-x-4 gap-y-1.5 text-xs" aria-label={`Series and latest values on ${labelDate(last)}`}>
            {series.map((measure, index) => (
              <li key={measure.name} className="flex min-w-0 items-center gap-1.5">
                <svg width="20" height="8" className="shrink-0" aria-hidden="true">
                  <line x1="1" x2="19" y1="4" y2="4" stroke={SERIES[index]} strokeWidth="2.5" strokeDasharray={STROKES[index]} strokeLinecap="round" />
                </svg>
                <span className="min-w-0 wrap-anywhere text-muted-foreground">{columnTitle(measure)}</span>
                <strong className="font-semibold tabular-nums text-heading">{latest[index]}</strong>
              </li>
            ))}
          </ul>
        )}
        <div role="group" aria-label="Trend view" className="chart-view">
          <button type="button" aria-pressed={depth} onClick={() => setDepth(true)}>3D</button>
          <button type="button" aria-pressed={!depth} onClick={() => setDepth(false)}>2D</button>
        </div>
      </div>
      <div className="relative min-w-0">
        <div
          ref={ref}
          className="w-full min-w-0 rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
          tabIndex={0}
          role="img"
          aria-label={`${plan.caption}, ${points.length} points from ${labelDate(points[0])} to ${labelDate(last)}. ${depth ? "3D" : "2D"} view. Use arrow keys to inspect values.`}
          onPointerMove={pick}
          onPointerDown={pick}
          onKeyDown={onKeyDown}
        >
          <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="block max-w-full overflow-visible" aria-hidden="true">
            {depth ? <DepthTrend points={points} selected={point} dateTicks={dateTicks}
              lanes={series.map((measure, index) => ({ name: columnTitle(measure), color: SERIES[index], endValue: showEndValue ? latest[index] : "" }))}
              plot={{ xAt, yAt, top, bottom, height, offsetX, offsetY, ticks, tickLabels }} /> : <>
              {single && <defs>
                <linearGradient id={fillID} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0" stopColor={SERIES[0]} stopOpacity="0.23" />
                  <stop offset="1" stopColor={SERIES[0]} stopOpacity="0.03" />
                </linearGradient>
                <pattern id={dotsID} width="5" height="5" patternUnits="userSpaceOnUse">
                  <circle cx="1" cy="1" r="0.7" fill={SERIES[0]} opacity="0.22" />
                </pattern>
              </defs>}
              {ticks.map((tick, index) => (
                <g key={tick}>
                  <line x1={left} x2={left + innerWidth} y1={yAt(tick)} y2={yAt(tick)} className={tick === 0 ? "chart-baseline" : "chart-grid"} />
                  <text x={left - 8} y={yAt(tick)} dy="0.32em" textAnchor="end" className="chart-axis">{tickLabels[index]}</text>
                </g>
              ))}
              {dateTicks.map(({ x, label, anchor, point: timePoint }) => (
                <g key={timePoint.x}>
                  <line x1={x} x2={x} y1={top} y2={bottom} className="chart-grid" />
                  <text x={x} y={LINE_HEIGHT - 6} textAnchor={anchor} className="chart-axis">{label}</text>
                </g>
              ))}
              {single && <g>
                <path d={area} fill={`url(#${fillID})`} />
                <path d={area} fill={`url(#${dotsID})`} />
              </g>}
              {series.map((measure, index) => (
                <path
                  key={measure.name}
                  d={lines[index]}
                  fill="none"
                  stroke={SERIES[index]}
                  strokeWidth="2.5"
                  strokeDasharray={STROKES[index]}
                  strokeLinejoin="round"
                  strokeLinecap="round"
                />
              ))}
              {single && points.length <= 12 && points.slice(0, -1).map((p) => (
                <circle key={p.x} cx={xAt(p)} cy={yAt(p.values[0])} r="2.5" fill={SERIES[0]} />
              ))}
              {point && <line x1={xAt(point)} x2={xAt(point)} y1={top} y2={bottom} className="chart-cursor" />}
              {series.map((measure, index) => {
                const mark = point || last;
                const x = xAt(mark);
                const y = yAt(mark.values[index]);
                return <g key={measure.name}>
                  <circle cx={x} cy={y} r="8" fill={SERIES[index]} opacity="0.18" />
                  <circle cx={x} cy={y} r="4" fill={SERIES[index]} stroke="var(--chart-surface)" strokeWidth="1.5" />
                </g>;
              })}
              {showEndValue && !point && <text x={xAt(last) + 11} y={yAt(last.values[0])} dy="0.32em" className="chart-end-value">{latest[0]}</text>}
            </>}
          </svg>
        </div>
        {point && (
          <div
            className="pointer-events-none absolute top-0 z-10 grid gap-0.5 rounded-md bg-popover px-2.5 py-1.5 text-xs wrap-anywhere text-popover-foreground shadow-md"
            style={{ maxWidth: width / 2 - 10, ...(xAt(point) > width / 2 ? { right: width - xAt(point) + 10 } : { left: xAt(point) + 10 }) }}
            role="status"
          >
            <span className="text-muted-foreground">{labelDate(point)}</span>
            {series.map((measure, index) => (
              <span key={measure.name} className="flex items-center gap-1.5 tabular-nums">
                {series.length > 1 && <span className="size-2 rounded-full" style={{ background: SERIES[index] }} aria-hidden="true" />}
                {series.length > 1 && <span className="text-muted-foreground">{columnTitle(measure)}</span>}
                <span className="font-medium">{formatNumber(point.values[index], measure.currency)}</span>
              </span>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

function timeTicks(points, xAt, labelDate) {
  const first = points[0];
  const last = points[points.length - 1];
  const start = { point: first, x: xAt(first), label: labelDate(first), anchor: "start" };
  const end = { point: last, x: xAt(last), label: labelDate(last), anchor: "end" };
  const ticks = [start];
  const characterWidth = 6;
  const labelGap = 10;
  let nextSpace = start.x + start.label.length * characterWidth + labelGap;
  const endSpace = end.x - end.label.length * characterWidth;
  for (const point of points.slice(1, -1)) {
    const x = xAt(point);
    const label = labelDate(point);
    const half = label.length * characterWidth / 2;
    if (x - half >= nextSpace && x + half + labelGap <= endSpace) {
      ticks.push({ point, x, label, anchor: "middle" });
      nextSpace = x + half + labelGap;
    }
  }
  if (endSpace >= nextSpace) ticks.push(end);
  return ticks;
}

export function DisplayTable({ hint, includeKeys = false, showAll = false }) {
  const [expanded, setExpanded] = React.useState(false);
  const all = displayColumns(hint);
  const columns = includeKeys || all.every((column) => column.role === "key") ? all : all.filter((column) => column.role !== "key");
  const rows = showAll || expanded ? hint.rows : hint.rows.slice(0, TABLE_PREVIEW_ROWS);
  return (
    <div className="grid gap-1">
      <Table>
        <TableHeader>
          <TableRow>
            {columns.map((column) => <TableHead key={column.name} className={cn(column.role === "measure" && "text-right")}>{columnTitle(column)}</TableHead>)}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row, index) => (
            <TableRow key={index}>
              {columns.map((column) => <TableCell key={column.name} className={cn(column.role === "measure" && "text-right")}>{cellText(valueAt(row, column.name), column)}</TableCell>)}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {!showAll && hint.rows.length > TABLE_PREVIEW_ROWS && (
        <div>
          <Button type="button" variant="ghost" size="sm" onClick={() => setExpanded((value) => !value)}>
            {expanded ? "Show fewer" : `Show all ${hint.rows.length} rows`}
          </Button>
        </div>
      )}
    </div>
  );
}

function useWidth(fallback) {
  const ref = React.useRef(null);
  const [width, setWidth] = React.useState(fallback);
  React.useLayoutEffect(() => {
    const node = ref.current;
    if (!node) {
      return undefined;
    }
    const measure = () => {
      if (node.clientWidth > 0) {
        setWidth(node.clientWidth);
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") {
      return undefined;
    }
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return [ref, width];
}

// valueAt reads a column by its path inside a row ("owner.name").
export function valueAt(row, path) {
  return String(path || "").split(".").reduce((value, key) => (value && typeof value === "object" ? value[key] : undefined), row);
}

function numberValue(value) {
  if (typeof value === "number" && Number.isFinite(value)) {
    return value;
  }
  if (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value))) {
    return Number(value);
  }
  return null;
}

function timeValue(value) {
  if (typeof value === "number" && Number.isFinite(value)) {
    return value;
  }
  if (typeof value === "string") {
    const parsed = Date.parse(value);
    return Number.isNaN(parsed) ? null : parsed;
  }
  return null;
}

function textValue(value) {
  if (value == null || value === "") {
    return "(none)";
  }
  return typeof value === "object" ? JSON.stringify(value) : String(value);
}

// Only explicit units are safe to convert. Keep the source rows intact for
// evidence and use the same units in bars, tooltips, axes and table cells.
const MONEY_UNIT = /^(?:([a-z]{3})_)?(cents|pence|minor_units|major_units)$/;
const currencies = new Set(Intl.supportedValuesOf?.("currency"));

function parentPath(name) {
  return name.slice(0, name.lastIndexOf(".") + 1);
}

function displayColumns(hint) {
  const columns = hint?.columns || [];
  const codes = columns.filter((c) => c.unit === "currency_code" || /(^|\.)currency(_code)?$/i.test(c.name));
  return columns.map((column) => {
    if (column.role !== "measure" || column.aggregate === "count" || (!column.unit && /(^|\.)count_/i.test(column.name))) return column;
    const field = column.name.split(".").pop();
    // Saved replies predating schema units can still use an explicit
    // companion currency. Never infer money from a measure's magnitude.
    const unit = column.unit ?? /(?:^|_)(cents|pence|minor_units|major_units)$/i.exec(field)?.[1].toLowerCase();
    const match = MONEY_UNIT.exec(unit);
    if (!match) return column;
    const [, code, scale] = match;
    const explicit = code?.toUpperCase() || (scale === "pence" ? "GBP" : undefined);
    const siblings = codes.filter((c) => parentPath(c.name) === parentPath(column.name));
    const values = new Set(siblings.flatMap((c) => hint.rows.map((row) => String(valueAt(row, c.name) ?? "").trim().toUpperCase())));
    const currency = explicit ?? [...values][0];
    const suffix = new RegExp(`(?:^|_)(?:${unit}|${scale})$`, "i");
    const raw = { ...column, title: suffix.test(field) ? field : `${field} (${unit})` };
    if (!currency && !siblings.length) return raw;
    if (!currencies.has(currency) || (siblings.length && (values.size !== 1 || !values.has(currency) || hint.truncated))) {
      return { ...raw, incompatible: true };
    }
    const digits = new Intl.NumberFormat(undefined, { style: "currency", currency }).resolvedOptions().maximumFractionDigits;
    if ((scale === "cents" || scale === "pence") && digits !== 2) return { ...raw, incompatible: true };
    const stem = field.replace(suffix, "") || "amount";
    const title = /^[a-z]{2,3}$/.test(stem) ? stem.toUpperCase() : stem;
    return { ...column, currency, divisor: scale === "major_units" ? 1 : 10 ** digits, digits, title };
  });
}

function measureValue(value, column) {
  const number = numberValue(value);
  return number == null || column.incompatible ? null : number / (column.divisor || 1);
}

function cellText(value, column) {
  if (value == null) {
    return "";
  }
  if (column.role === "measure") {
    const number = measureValue(value, column);
    return number == null ? textValue(value) : formatNumber(number, column.currency);
  }
  return textValue(value);
}

export function niceTicks(min, max, count = 4, minStep = 0) {
  if (min === max) {
    max = min + 1;
  }
  const rough = Math.max(minStep, (max - min) / count);
  if (!Number.isFinite(rough) || rough === 0) return [min, max];
  const magnitude = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 5, 10].map((factor) => factor * magnitude).find((candidate) => candidate >= rough) || rough;
  const ticks = [];
  // The last tick is the first one at or above max, so no value sits above
  // the axis.
  let tick = Math.floor(min / step) * step;
  for (;;) {
    if (!Number.isFinite(tick)) return [min, max];
    ticks.push(Number(tick.toPrecision(15)));
    if (tick >= max) {
      break;
    }
    const next = tick + step;
    if (next === tick) return [min, max];
    tick = next;
  }
  if (!Number.isFinite(ticks.at(-1) - ticks[0])) return [min, max];
  return ticks;
}

function formatNumber(value, currency, compact = false) {
  const options = currency ? { style: "currency", currency, trailingZeroDisplay: "stripIfInteger" } : { maximumFractionDigits: 2 };
  if (compact) Object.assign(options, { notation: "compact", minimumFractionDigits: 0, maximumFractionDigits: 1 });
  return new Intl.NumberFormat(undefined, options).format(value);
}

function dateFormatOptions(points) {
  if (typeof points[0]?.raw === "number") {
    return null;
  }
  const first = new Date(points[0].x);
  const last = new Date(points[points.length - 1].x);
  const spansDays = points.some((point) => typeof point.raw === "string" && /T\d\d:\d\d/.test(point.raw) && !/T00:00(:00)?/.test(point.raw));
  if (spansDays && last - first < 3 * 86400000) {
    return { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" };
  }
  return first.getUTCFullYear() === last.getUTCFullYear() ? { month: "short", day: "numeric", timeZone: "UTC" } : { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" };
}

function columnTitle(column) {
  const name = column?.title || String(column?.name || "").split(".").pop();
  const aggregate = column?.aggregate;
  const field = aggregate && name.startsWith(`${aggregate}_`) ? name.slice(aggregate.length + 1) : name;
  if (aggregate) {
    if (column.aggregate === "count") {
      return field && field !== "id" && field !== name ? `Count of ${humanize(field).toLowerCase()}` : "Count";
    }
    return `${humanize(column.aggregate)} ${humanize(field).toLowerCase()}`;
  }
  return humanize(name);
}

function humanize(value) {
  const text = String(value || "").replace(/_/g, " ").trim();
  return text ? text[0].toUpperCase() + text.slice(1) : "";
}
