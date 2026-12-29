// Shared by the browser and the agent's existing Goja runtime. The parser
// produces closures over scalar values, never executable source from a cell.
const token = /\s*("(?:[^"]|"")*"|(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?|\$?[a-z]+\$?\d+\b|[a-z_][a-z_0-9]*|<>|>=|<=|[-+*/^&():,%<>=])/iy;
const reference = /^(\$?)([A-Z])(\$?)([1-9]\d?|100)$/;
const precedence = { "=": 1, "<>": 1, ">": 1, "<": 1, ">=": 1, "<=": 1, "&": 2, "+": 3, "-": 3, "*": 4, "/": 4, "^": 5 };
const arity = {
  IF: [2, 3], IFERROR: [2], AND: [], OR: [], NOT: [1], TRUE: [0], FALSE: [0],
  SUM: [], AVERAGE: [], MIN: [], MAX: [], COUNT: [], COUNTA: [], MEDIAN: [], PRODUCT: [],
  SUMIF: [2, 3], COUNTIF: [2], AVERAGEIF: [2, 3], SUMPRODUCT: [],
  ROUND: [1, 2], ROUNDUP: [1, 2], ROUNDDOWN: [1, 2], INT: [1], ABS: [1],
  SQRT: [1], MOD: [2], POWER: [2], LOG10: [1], LEN: [1], LOWER: [1], UPPER: [1],
  TRIM: [1], ISBLANK: [1], ISNUMBER: [1], DATE: [3], YEAR: [1], MONTH: [1], DAY: [1],
};
const own = (object, key) => Object.prototype.hasOwnProperty.call(object, key);

function tokenize(input) {
  const tokens = [];
  let i = 0;
  while (i < input.length) {
    token.lastIndex = i;
    const match = token.exec(input);
    if (!match || tokens.length >= 128) throw new Error("Invalid or oversized formula");
    tokens.push(match[1][0] === '"' ? match[1] : match[1].toUpperCase());
    i = token.lastIndex;
  }
  return tokens;
}

// Use the same lexer for fills so quoted addresses and absolute references
// stay fixed. Out-of-grid fills fail before the caller applies any edits.
function fillFormula(formula, deltaRow, deltaColumn = 0) {
  return "=" + tokenize(formula.slice(1).trim()).map(t => {
    const match = reference.exec(t);
    if (!match) return t;
    const [, fixedCol, col, fixedRow, row] = match;
    const c = col.charCodeAt(0) + (fixedCol ? 0 : deltaColumn);
    const r = Number(row) + (fixedRow ? 0 : deltaRow);
    if (c < 65 || c > 90 || r < 1 || r > 100) throw new Error("Fill would move a reference outside the sheet.");
    return fixedCol + String.fromCharCode(c) + fixedRow + r;
  }).join("");
}

function fault(code = "#VALUE!") { throw new Error(code); }
function scalar(x) { return Array.isArray(x) ? fault() : x; }
function num(x) {
  if (x == null) return 0;
  if (typeof x === "string" && !x.trim()) return fault();
  const n = Number(scalar(x));
  return Number.isFinite(n) ? n : fault();
}
function text(x) { return String(scalar(x) ?? ""); }
function checked(x) {
  if (typeof x === "number" && !Number.isFinite(x)) fault("#NUM!");
  if (typeof x === "string" && x.length > 4096) fault("#VALUE!");
  return x;
}
function divide(a, b) { return b === 0 ? fault("#DIV/0!") : a / b; }
function compare(op, a, b) {
  if (a == null) a = typeof b === "string" ? "" : 0;
  if (b == null) b = typeof a === "string" ? "" : 0;
  if (typeof a === "string") a = a.toUpperCase();
  if (typeof b === "string") b = b.toUpperCase();
  switch (op) {
    case "=": return a === b;
    case "<>": return a !== b;
    case "<": return a < b;
    case ">": return a > b;
    case "<=": return a <= b;
    case ">=": return a >= b;
  }
}
function binary(op, a, b) {
  switch (op) {
    case "+": return num(a) + num(b);
    case "-": return num(a) - num(b);
    case "*": return num(a) * num(b);
    case "/": return divide(num(a), num(b));
    case "^": return num(a) ** num(b);
    case "&": return text(a) + text(b);
    default: return compare(op, scalar(a), scalar(b));
  }
}
function matches(x, condition) {
  if (typeof condition !== "string") return compare("=", x, condition);
  const match = /^(<>|>=|<=|>|<|=)(.*)$/.exec(condition);
  if (!match) return compare("=", x, condition);
  const v = match[2];
  return compare(match[1], x, v.trim() && Number.isFinite(Number(v)) ? Number(v) : v);
}
function round(name, value, digits) {
  const places = Math.trunc(num(digits));
  if (Math.abs(places) > 15) fault("#NUM!");
  const n = num(value), scale = 10 ** places;
  const x = Math.abs(n) * scale;
  const nearest = Math.round(x);
  const scaled = Math.abs(x - nearest) <= Number.EPSILON * x ? nearest : x;
  const rounded = name === "ROUNDUP" ? Math.ceil(scaled) : name === "ROUNDDOWN" ? Math.floor(scaled) : Math.round(scaled + Number.EPSILON * scaled);
  return Math.sign(n) * rounded / scale;
}
const epoch = Date.UTC(1899, 11, 30);
function call(name, args) {
  // Evaluate only the chosen branch. IFERROR handles calculation errors,
  // but cannot conceal malformed syntax, cycles or an exhausted budget.
  if (name === "IF") return scalar(args[0]()) ? args[1]() : args.length === 3 ? args[2]() : false;
  if (name === "IFERROR") {
    try { return args[0](); } catch (e) { if (!e.message.startsWith("#")) throw e; return args[1](); }
  }
  const values = args.map(fn => fn());
  const [a, b, c] = values;
  switch (name) {
    case "TRUE": return true;
    case "FALSE": return false;
    case "NOT": return !scalar(a);
    case "ISBLANK": return scalar(a) == null;
    case "ISNUMBER": return typeof scalar(a) === "number";
    case "LEN": return text(a).length;
    case "LOWER": return text(a).toLowerCase();
    case "UPPER": return text(a).toUpperCase();
    case "TRIM": return text(a).trim().replace(/ +/g, " ");
    case "ROUND": case "ROUNDUP": case "ROUNDDOWN": return round(name, a, b);
    case "INT": return Math.floor(num(a));
    case "ABS": return Math.abs(num(a));
    case "SQRT": return Math.sqrt(num(a));
    case "LOG10": return Math.log10(num(a));
    case "MOD": return num(a) - Math.floor(divide(num(a), num(b))) * num(b);
    case "POWER": return num(a) ** num(b);
    case "DATE": return (Date.UTC(num(a), num(b) - 1, num(c)) - epoch) / 86400000;
    case "YEAR": case "MONTH": case "DAY": {
      const date = new Date(epoch + num(a) * 86400000);
      return name === "YEAR" ? date.getUTCFullYear() : name === "MONTH" ? date.getUTCMonth() + 1 : date.getUTCDate();
    }
    case "SUMIF": case "COUNTIF": case "AVERAGEIF": {
      const target = values.length === 3 ? c : a;
      if (!Array.isArray(a) || !Array.isArray(target) || a.length !== target.length) fault();
      let count = 0, sum = 0;
      for (let i = 0; i < a.length; i++) {
        if (!matches(a[i], scalar(b))) continue;
        if (name === "COUNTIF") count++;
        else if (typeof target[i] === "number") { sum += target[i]; count++; }
      }
      return name === "COUNTIF" ? count : name === "SUMIF" ? sum : divide(sum, count);
    }
    case "SUMPRODUCT": {
      if (!Array.isArray(a) || !values.every(v => Array.isArray(v) && v.length === a.length)) fault();
      return a.reduce((s, _, i) => s + values.reduce((v, col) => v * num(col[i]), 1), 0);
    }
  }
  const flat = values.flat();
  if (name === "AND") return flat.every(Boolean);
  if (name === "OR") return flat.some(Boolean);
  if (name === "COUNTA") return flat.filter(v => v != null).length;
  const ns = flat.filter(v => typeof v === "number");
  const sum = ns.reduce((s, x) => s + x, 0);
  switch (name) {
    case "SUM": return sum;
    case "COUNT": return ns.length;
    case "AVERAGE": return divide(sum, ns.length);
    case "MIN": return ns.length ? ns.reduce((x, y) => Math.min(x, y)) : 0;
    case "MAX": return ns.length ? ns.reduce((x, y) => Math.max(x, y)) : 0;
    case "PRODUCT": return ns.length ? ns.reduce((x, y) => x * y) : 0;
    case "MEDIAN":
      if (!ns.length) fault("#NUM!");
      ns.sort((x, y) => x - y);
      return (ns[Math.floor((ns.length - 1) / 2)] + ns[Math.floor(ns.length / 2)]) / 2;
    default: fault("#NAME?");
  }
}

function parseFormula(formula, names, read, spend, dependencies, ranges) {
  const tokens = tokenize(formula.slice(1).trim());
  let pos = 0;
  function take(t) { if (tokens[pos] !== t) return false; pos++; return true; }
  function atom() {
    const t = tokens[pos++];
    if (!t) throw new Error("Expected a value");
    if (t === "(") {
      const inside = expression(1);
      if (!take(")")) throw new Error("Missing closing parenthesis");
      return inside;
    }
    if (t === "-" || t === "+") {
      const fn = atom();
      return () => (t === "-" ? -1 : 1) * num(fn());
    }
    if (t[0] === '"') return () => t.slice(1, -1).replace(/""/g, '"');
    if (Number.isFinite(Number(t))) return () => Number(t);
    if (take("(")) {
      if (!own(arity, t)) throw new Error("Unknown function " + t);
      const args = [];
      if (!take(")")) {
        do { args.push(expression(1)); } while (take(","));
        if (!take(")")) throw new Error("Expected comma or closing parenthesis");
      }
      const [min = 1, max = arity[t][0] ?? 64] = arity[t];
      if (args.length < min || args.length > max) throw new Error("Wrong number of arguments for " + t);
      return () => checked(call(t, args));
    }
    if (t === "TRUE" || t === "FALSE") return () => t === "TRUE";
    if (own(names, t)) {
      if (ranges) ranges.add(t);
      return () => { spend(names[t].length); return names[t]; };
    }
    const start = reference.exec(t);
    if (!start) throw new Error("Unknown address or named range " + t);
    if (!take(":")) {
      const addr = start[2] + start[4];
      dependencies.add(addr);
      return () => read(addr);
    }
    const end = reference.exec(tokens[pos++]);
    if (!end || end[2] < start[2] || +end[4] < +start[4]) throw new Error("Invalid range");
    const keys = [];
    spend((+end[4] - +start[4] + 1) * (end[2].charCodeAt(0) - start[2].charCodeAt(0) + 1));
    for (let r = +start[4]; r <= +end[4]; r++) {
      for (let c = start[2].charCodeAt(0); c <= end[2].charCodeAt(0); c++) {
        const key = String.fromCharCode(c) + r;
        keys.push(key);
        dependencies.add(key);
      }
    }
    return () => keys.map(read);
  }
  function expression(min) {
    let result = atom();
    while (pos < tokens.length) {
      const left = result;
      if (take("%")) { result = () => num(left()) / 100; continue; }
      const op = tokens[pos], rank = precedence[op];
      if (!rank || rank < min) break;
      pos++;
      const right = expression(rank + 1);
      result = () => checked(binary(op, left(), right()));
    }
    return result;
  }
  const result = expression(1);
  if (pos !== tokens.length) throw new Error("Unexpected " + tokens[pos]);
  return result;
}

function calculateSheet(sheet, rows = [], traceCell = "") {
  const values = {}, errors = {}, names = {}, formulas = {}, refs = {};
  let budget = 100000;
  function spend(n) {
    budget -= n;
    if (budget < 0) throw new Error("Spreadsheet calculation limit reached");
  }
  for (const [name, field] of Object.entries(sheet.ranges || {})) {
    names[name.toUpperCase()] = (rows || []).map(row => {
      if (!own(row, field)) throw new Error("Missing query field " + field);
      if (typeof row[field] === "string" && row[field].length > 4096) throw new Error("Query text too long in " + field);
      return row[field];
    });
  }
  function read(addr) {
    if (own(errors, addr)) fault(errors[addr]);
    return own(values, addr) ? values[addr] : null;
  }
  for (const [addr, value] of Object.entries(sheet.cells)) {
    if (typeof value !== "string" || !value.startsWith("=")) {
      values[addr] = value;
      continue;
    }
    refs[addr] = new Set();
    try { formulas[addr] = parseFormula(value, names, read, spend, refs[addr]); }
    catch (e) { throw new Error(addr + " · " + e.message); }
  }
  const visiting = new Set(), depth = {};
  function resolve(addr) {
    if (!own(formulas, addr)) return 0;
    if (own(values, addr)) return depth[addr];
    if (visiting.has(addr)) throw new Error("Circular reference at " + addr);
    if (visiting.size >= 64) throw new Error("Too many dependent cells");
    visiting.add(addr);
    let longest = 0;
    for (const dep of refs[addr]) longest = Math.max(longest, resolve(dep));
    if (longest >= 64) throw new Error("Too many dependent cells");
    depth[addr] = longest + 1;
    visiting.delete(addr);
    try { values[addr] = checked(scalar(formulas[addr]())) ?? 0; }
    catch (e) {
      if (!e.message.startsWith("#")) throw e;
      values[addr] = errors[addr] = e.message;
    }
    return depth[addr];
  }
  for (const addr of Object.keys(formulas)) resolve(addr);
  // Chat needs only the selected formula's direct operands. Reuse the
  // parser's range expansion, absolute references and quoted-string rules.
  if (traceCell && own(refs, traceCell)) return { values, errors, references: Array.from(refs[traceCell]) };
  return { values, errors };
}

// History uses the same parser to trace a saved expression without running
// it. Keep the captured values and errors even if evaluation rules change.
function formulaInputs(sheet, address) {
  const cells = new Set(), ranges = new Set(), names = {};
  const formula = sheet.cells[address];
  if (typeof formula === "string" && formula.startsWith("=")) {
    for (const [key, field] of Object.entries(sheet.ranges || {})) names[key.toUpperCase()] = field;
    let remaining = 100000;
    parseFormula(formula, names, undefined, n => {
      remaining -= n;
      if (remaining < 0) throw new Error("Spreadsheet trace limit reached");
    }, cells, ranges);
  }
  return { cells: [...cells], fields: [...ranges].map(name => names[name]) };
}

export { calculateSheet, fillFormula, formulaInputs };
