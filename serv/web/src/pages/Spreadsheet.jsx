import React, { useMemo, useRef, useState } from "react";
import { SearchField } from "@/components/ui";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { cursorColor } from "./DocumentLive";
import { Button } from "@/components/ui/button";
import { addressOf, cellInput, coords, displayCell, mergeEdits, pasteCells, withEdits } from "@/lib/document-sheet";
import { calculateSheet, fillFormula } from "../../../../agent/document_formula.mjs";

const line = "border-b border-r border-border";
const indices = (n) => Array.from({ length: n }, (_, i) => i + 1);

function QueryRanges({ ranges, rows }) {
  const [search, setSearch] = useState("");
  const [sort, setSort] = useState(null);
  const fields = Object.entries(ranges);
  const shown = rows.filter((row) => fields.some(([, k]) => String(row[k] ?? "").toLowerCase().includes(search.toLowerCase())));
  if (sort) {
    const { key, dir } = sort;
    shown.sort((a, b) => dir * (typeof a[key] === "number" && typeof b[key] === "number"
      ? a[key] - b[key] : String(a[key]).localeCompare(String(b[key]), "en", { numeric: true })));
  }
  return <details className="min-w-0 text-xs">
    <summary className="cursor-pointer font-medium">Query ranges · Read only · {rows.length} {rows.length===1 ? "row" : "rows"}</summary>
    <div className="my-2 flex flex-wrap items-center gap-2">
      <SearchField compact placeholder="Find rows" aria-label="Find query rows" value={search} onChange={(e) => setSearch(e.target.value)} />
      <span className="text-muted-foreground">Formulas use all returned rows in their original order.</span>
    </div>
    <Table aria-label="Read-only query rows" containerClassName="max-h-52 rounded border"
      className="border-separate border-spacing-0 text-left text-xs">
      <TableHeader><TableRow>{fields.map(([name, key]) =>
        <TableHead key={name} className={line + " sticky top-0 bg-muted p-2 font-sans text-xs normal-case tracking-normal"}
          aria-sort={sort?.key === key ? (sort.dir > 0 ? "ascending" : "descending") : "none"}>
          <Button type="button" variant="link" size="inline" onClick={() => setSort({ key, dir: sort?.key === key ? -sort.dir : 1 })}>
            {name} {sort?.key === key ? (sort.dir > 0 ? "↑" : "↓") : "↕"}
          </Button>
          <div className="font-normal text-muted-foreground">{key}</div>
        </TableHead>)}</TableRow></TableHeader>
      <TableBody>{shown.map((row, i) => <TableRow key={i}>{fields.map(([name, key]) =>
        <TableCell key={name} className={line + " whitespace-nowrap px-2 py-1"}>{String(row[key] ?? "")}</TableCell>)}</TableRow>)}</TableBody>
    </Table>
  </details>;
}

export default function Spreadsheet({ block, rows, saved, patch, onChange, initialCell, onSelect, allowChatEdits = true, live, workspace, peers = [] }) {
  const [active, setActive] = useState(initialCell || "A1");
  const [size, setSize] = useState([7, 5]);
  const [message, setMessage] = useState("");
  const bar = useRef(null);
  const grid = useRef(null);
  React.useLayoutEffect(() => {
    if (initialCell) grid.current?.querySelector('[data-cell="' + initialCell + '"]')?.scrollIntoView?.({block:"nearest",inline:"nearest"});
  }, [initialCell]);
  const sheet = useMemo(() => withEdits(block.sheet, patch), [block.sheet, patch]);
  const result = useMemo(() => {
    if (!patch) return saved;
    try { return calculateSheet(sheet, rows); }
    catch (error) { return { values: sheet.cells, invalid: error.message }; }
  }, [sheet, rows, saved, patch]);
  const used = [...Object.keys(sheet.cells), ...Object.keys(sheet.formats), ...peers.map(p => p.cell), active].map(coords);
  const height = Math.max(size[0], ...used.map(([r]) => r));
  const width = Math.max(size[1], ...used.map(([, c]) => c));
  const [row, col] = coords(active);
  const raw = String(sheet.cells[active] ?? "");
  const point = (cell) => { if (onChange) live?.point({block:block.id, cell}); };
  const change = (make) => {
    if (!onChange) return;
    try {
      const merged = mergeEdits(block.sheet, patch, make());
      if (merged) {
        const next = withEdits(block.sheet, merged);
        if (!Object.keys(next.cells).length) throw new Error("Keep at least one populated cell.");
        calculateSheet(next, rows);
      }
      onChange(merged);
      setMessage("");
    } catch (e) {
      if (bar.current) bar.current.value = raw;
      setMessage("Change rejected. " + e.message);
    }
  };
  function select(r, c) {
    if (r < 1 || c < 1 || r > 100 || c > 26) return;
    const key = addressOf(r, c);
    setActive(key);
    requestAnimationFrame(() => grid.current?.querySelector('[data-cell="' + key + '"]')?.focus());
  }
  function edit(initial) {
    bar.current?.focus();
    bar.current?.select();
    if (initial != null && bar.current) {
      bar.current.value = initial;
      bar.current.setSelectionRange(initial.length, initial.length);
    }
  }
  function keyDown(event) {
    const delta = { ArrowLeft: [0,-1], ArrowRight: [0,1], ArrowUp: [-1,0], ArrowDown: [1,0] }[event.key];
    if (delta) select(row + delta[0], col + delta[1]);
    else if (!onChange || event.ctrlKey || event.metaKey || event.altKey) return;
    else if (event.key === "Enter" || event.key === "F2") edit();
    else if (event.key === "Delete" || event.key === "Backspace") change(() => ({ cells: { [active]: null } }));
    else if (event.key.length === 1) edit(event.key);
    else return;
    event.preventDefault();
  }
  function fill() {
    change(() => {
      const next = addressOf(row + 1, col);
      const value = sheet.cells[active];
      return {
        cells: { [next]: raw.startsWith("=") ? fillFormula(raw, 1) : value },
        formats: { [next]: sheet.formats[active] || "general" },
      };
    });
  }
  const formatControls = onChange && <>
    <Select compact aria-label="Cell format" value={sheet.formats[active] || "general"}
      onChange={e => change(() => ({ formats: { [active]: e.target.value } }))}>
      {["General","Number","Percent","Currency","Integer","Date"].map(name => <option key={name} value={name.toLowerCase()}>{name}</option>)}
    </Select>
    <Button size="sm" variant={workspace ? "ghost" : "outline"} disabled={row === 100 || !raw} onClick={fill}>Fill down</Button>
  </>;
  const selectionControls = onSelect && <>
    <Button size="sm" variant={workspace ? "ghost" : "outline"} onClick={() => onSelect({cell:active})}>Ask about {active}</Button>
    {onChange && allowChatEdits && <Button size="sm" variant="ghost" onClick={() => onSelect({cell:active},true)}>Edit {active} in chat</Button>}
  </>;
  const sizeControls = onChange && <>
    {height < 100 && <Button size="sm" variant="ghost" onClick={() => setSize([Math.min(100, height + 10), width])}>Add rows</Button>}
    {width < 26 && <Button size="sm" variant="ghost" onClick={() => setSize([height, Math.min(26, width + 3)])}>Add columns</Button>}
  </>;
  return <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2">
    <div className="flex flex-wrap items-center gap-2">
      <span className="w-10 text-center font-mono text-xs font-medium text-brand">{active}</span>
      <Input key={active + ":" + raw} ref={bar} aria-label={block.title + " cell " + active} compact className="flex-1 font-mono"
        defaultValue={raw} readOnly={!onChange} placeholder={onChange ? "Enter a value or =formula" : "Empty"}
        onFocus={() => { if (onChange) { live?.setCellFocused(true); point(active); } }}
        onBlur={(e) => {
          live?.setCellFocused(false);
          live?.point(null);
          const value = e.target.value;
          if (value !== raw) {
            change(() => ({ cells: { [active]: cellInput(value) } }));
            e.target.value = raw;
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape") { e.stopPropagation(); e.target.value = raw; e.target.blur(); }
          if (e.key === "Enter") { e.preventDefault(); e.target.blur(); select(row, col); }
        }} />
      {!workspace && formatControls}
      {workspace && (onChange || onSelect) && <details className="doc-block-menu doc-cell-menu">
        <summary>Cell options</summary>
        <div>{formatControls}{selectionControls}{sizeControls}</div>
      </details>}
    </div>
    {!workspace && onSelect && <div className="flex flex-wrap gap-1">{selectionControls}</div>}
    {(message || result?.invalid) && <p role="alert" className="text-sm text-destructive">{message || result.invalid}</p>}
    <div className="max-h-80 overflow-auto rounded-md border border-border" ref={grid} onKeyDown={keyDown}
      onCopy={(e) => { e.preventDefault(); e.clipboardData.setData("text/plain", raw); }}
      onPaste={(e) => {
        e.preventDefault();
        change(() => ({ cells: pasteCells(active, e.clipboardData.getData("text/plain")) }));
      }}>
      <table aria-label={block.title} className="w-full border-separate border-spacing-0 text-sm tabular-nums">
        <thead className="sticky top-0 z-10 bg-muted text-xs text-muted-foreground">
          <tr><th className={line} />{indices(width).map(c => <th key={c} className={line + " h-7 min-w-28 font-medium"}>{String.fromCharCode(c + 64)}</th>)}</tr>
        </thead>
        <tbody>{indices(height).map(r => <tr key={r}>
          <th scope="row" className={line + " sticky left-0 min-w-9 bg-muted text-xs font-normal text-muted-foreground"}>{r}</th>
          {indices(width).map(c => {
            const addr = addressOf(r, c);
            const v = result?.values[addr];
            const peer = peers.find(p => p.cell === addr);
            const formula = String(sheet.cells[addr] ?? "").startsWith("=");
            const color = result?.errors?.[addr] ? " text-destructive" : formula ? " font-medium text-heading" : " text-brand";
            return <td key={c} className={line + " p-0"}>
              <button data-cell={addr} aria-label={addr} tabIndex={active === addr ? 0 : -1} title={String(sheet.cells[addr] ?? "")}
                className={"block h-8 w-full max-w-64 truncate px-2 " + (typeof v === "number" ? "text-right" : "text-left") + color +
                  (addr === active ? " bg-muted ring-2 ring-brand ring-inset" : " hover:bg-muted/50")}
                style={peer && {boxShadow:"inset 0 0 0 2px " + cursorColor(peer.member)}}
                data-peer={peer?.member} onBlur={() => onChange && live?.point(null)}
                onFocus={() => { setActive(addr); point(addr); }} onClick={() => setActive(addr)} onDoubleClick={() => onChange && edit()}>
                {displayCell(v, sheet.formats[addr])}
              </button>
            </td>;
          })}
        </tr>)}</tbody>
      </table>
    </div>
    {!workspace && onChange && <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
      <span>Double-click a cell or type to edit. Press Enter to apply.</span>{sizeControls}
    </div>}
    {sheet.ranges && <QueryRanges ranges={sheet.ranges} rows={rows} />}
  </div>;
}
