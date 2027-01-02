import React from "react";

// Time is horizontal, value is vertical, and every lane uses the same axes.
// Translating a lane upward and to the right projects group depth independently of value.
export function DepthTrend({ points, lanes, selected, dateTicks, plot }) {
  const id = React.useId();
  const { xAt, yAt, top, bottom, height, offsetX, offsetY, ticks, tickLabels } = plot;
  const first = points[0];
  const last = points[points.length - 1];
  const left = xAt(first);
  const right = xAt(last);
  const zero = yAt(0);
  const steps = Math.max(1, lanes.length - 1);
  const backX = offsetX * steps;
  const backY = offsetY * steps;
  const guides = points.length <= 12 ? points : dateTicks.map(({ point }) => point);
  const mark = selected || last;

  return <>
    {lanes.length === 1 && <g className="chart-depth-mesh">
      <path d={`M${left},${top} l${backX},${-backY} H${right + backX} L${right},${top} M${right + backX},${top - backY} V${zero - backY}`} fill="none" />
      {ticks.map((tick) => <line key={tick} x1={left + backX} x2={right + backX} y1={yAt(tick) - backY} y2={yAt(tick) - backY} />)}
      {guides.map((point) => <line key={point.x} x1={xAt(point) + backX} x2={xAt(point) + backX} y1={top - backY} y2={bottom - backY} />)}
    </g>}
    <path d={`M${left},${zero} H${right} l${backX},${-backY} H${left + backX}Z`} className="chart-depth-floor" />
    {Array.from({ length: 4 * steps + 1 }, (_, index) => {
      const depth = index / 4;
      return <line key={index} x1={left + offsetX * depth} x2={right + offsetX * depth}
        y1={zero - offsetY * depth} y2={zero - offsetY * depth} className={index % 4 ? "chart-depth-mesh" : "chart-grid"} />;
    })}
    {guides.map((point) => <line key={point.x} x1={xAt(point)} x2={xAt(point) + backX}
      y1={zero} y2={zero - backY} className="chart-grid" />)}
    {selected && <line x1={xAt(selected)} x2={xAt(selected) + backX} y1={zero} y2={zero - backY} className="chart-cursor" />}
    {lanes.map((_, index) => lanes.length - index - 1).map((lane) => {
      const { name, color, endValue } = lanes[lane];
      const areaID = `${id}-fill-${lane}`;
      const dotsID = `${id}-mesh-${lane}`;
      const coords = points.map((point) => [xAt(point), yAt(point.values[lane])]);
      const ridge = `M${coords.join(" L")}`;
      const area = `${ridge} L${right},${zero} L${left},${zero}Z`;
      const lipX = offsetX * 0.3;
      const lipY = lanes.length === 1 ? 9 : 6;
      const lip = `${ridge} L${coords.slice().reverse().map(([x, y]) => [x + lipX, y - lipY]).join(" L")}Z`;
      const markX = xAt(mark);
      const markY = yAt(mark.values[lane]);
      const labelLimit = Math.max(4, Math.floor((right - left) / 7));
      const label = name.length <= labelLimit ? name : `${name.slice(0, labelLimit - 1)}…`;

      return <g key={lane} transform={`translate(${lane * offsetX},${-lane * offsetY})`}>
        <defs>
          <linearGradient id={areaID} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" stopColor={color} stopOpacity="0.36" />
            <stop offset="1" stopColor={color} stopOpacity="0.06" />
          </linearGradient>
          <pattern id={dotsID} width="5" height="5" patternUnits="userSpaceOnUse">
            <circle cx="1" cy="1" r="0.7" fill={color} opacity="0.42" />
          </pattern>
        </defs>
        {ticks.map((tick, index) => <g key={tick}>
          <line x1={left} x2={right} y1={yAt(tick)} y2={yAt(tick)} className={tick === 0 ? "chart-baseline" : "chart-grid"} />
          {lane === 0 && <text x={left - 8} y={yAt(tick)} dy="0.32em" textAnchor="end" className="chart-axis">{tickLabels[index]}</text>}
        </g>)}
        <path d={area} fill={`url(#${areaID})`} />
        <path d={area} fill={`url(#${dotsID})`} />
        <path d={lip} fill={color} fillOpacity="0.17" stroke={color} strokeOpacity="0.24" strokeWidth="0.8" />
        {guides.map((point) => <line key={point.x} x1={xAt(point)} x2={xAt(point)} y1={zero} y2={yAt(point.values[lane])} stroke={color} strokeOpacity="0.25" />)}
        <path d={ridge} fill="none" stroke={color} strokeWidth="2.5" strokeLinejoin="round" strokeLinecap="round" />
        {points.length <= 12 && coords.map(([x, y], index) => <circle key={points[index].x} cx={x} cy={y} r="2.7" fill={color} />)}
        {lanes.length > 1 && <text x={left} y={yAt(first.values[lane]) - 11} fill={color} className="chart-depth-label">
          {label !== name && <title>{name}</title>}{label}
        </text>}
        {selected && <line x1={markX} x2={markX} y1={top} y2={bottom} className="chart-cursor" />}
        <circle cx={markX} cy={markY} r="8" fill={color} opacity="0.22" />
        <circle cx={markX} cy={markY} r="4" fill={color} stroke="var(--chart-surface)" strokeWidth="1.5" />
        {endValue && !selected && <text x={right + 11} y={markY} dy="0.32em" className="chart-end-value">{endValue}</text>}
      </g>;
    })}
    {dateTicks.map(({ x, label, anchor, point }) => <text key={point.x} x={x} y={height - 6} textAnchor={anchor} className="chart-axis">{label}</text>)}
  </>;
}
