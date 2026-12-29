export function coords(address) {
  if (!/^[A-Z]([1-9][0-9]?|100)$/.test(address)) throw new Error("Use addresses A1 through Z100.");
  return [Number(address.slice(1)), address.charCodeAt(0) - 64];
}

export const addressOf = (row, column) => String.fromCharCode(64 + column) + row;

export function cellInput(text) {
  if (text === "") return null;
  if (/^true$|^false$/i.test(text)) return text.toLowerCase() === "true";
  if (/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?%?$/i.test(text)) {
    const n = text.endsWith("%") ? Number(text.slice(0, -1)) / 100 : Number(text);
    if (!Number.isFinite(n) || Math.abs(n) > Number.MAX_SAFE_INTEGER) throw new Error("Number is outside the supported range.");
    return n;
  }
  if (new TextEncoder().encode(text).length > 512) throw new Error("Each cell can contain up to 512 bytes.");
  return text;
}

const formatters = {
  percent: new Intl.NumberFormat("en-US", { style: "percent", minimumFractionDigits: 2 }),
  currency: new Intl.NumberFormat("en-US", { style: "currency", currency: "USD" }),
  integer: new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 }),
  number: new Intl.NumberFormat("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 }),
};

export function displayCell(value, format) {
  if (typeof value === "boolean") return value ? "TRUE" : "FALSE";
  if (typeof value !== "number") return String(value ?? "");
  if (format === "date") {
    const date = new Date(Date.UTC(1899, 11, 30) + Math.floor(value) * 86400000);
    return Number.isFinite(date.getTime()) ? date.toISOString().slice(0, 10) : "#NUM!";
  }
  return formatters[format]?.format(value) ?? String(Number(value.toPrecision(15)));
}

export function withEdits(sheet, patch) {
  const cells = { ...sheet.cells }, formats = { ...sheet.formats };
  for (const [key, value] of Object.entries(patch?.cells || {})) {
    if (value === null) delete cells[key];
    else cells[key] = value;
  }
  for (const [key, value] of Object.entries(patch?.formats || {})) {
    if (value === "general") delete formats[key];
    else formats[key] = value;
  }
  return { ...sheet, cells, formats };
}

// Compact edits relative to the saved revision. Restoring the original
// value removes the edit, including for an originally empty cell.
export function mergeEdits(sheet, patch, changes) {
  const merged = {};
  for (const kind of ["cells", "formats"]) {
    const values = { ...patch?.[kind], ...changes[kind] };
    for (const [key, value] of Object.entries(values)) {
      coords(key);
      const original = sheet[kind]?.[key] ?? (kind === "formats" ? "general" : null);
      if (value === original) delete values[key];
    }
    if (Object.keys(values).length) merged[kind] = values;
  }
  const next = withEdits(sheet, merged);
  if (Object.keys(next.cells).length > 512 || Object.keys(next.formats).length > 512) throw new Error("Keep up to 512 cells per sheet.");
  return Object.keys(merged).length ? merged : null;
}

export function pasteCells(start, text) {
  const [r, c] = coords(start);
  if (text.length > 65536) throw new Error("Paste up to 64 KiB at a time.");
  const cells = {};
  text.replace(/\r\n?/g, "\n").replace(/\n$/, "").split("\n").forEach((line, y) => {
    line.split("\t").forEach((value, x) => {
      if (r + y > 100 || c + x > 26) throw new Error("Paste would extend past Z100.");
      cells[addressOf(r + y, c + x)] = cellInput(value);
    });
  });
  return cells;
}
