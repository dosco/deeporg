// Block syntax used by answers, review previews and evaluation reports.
// Keep code opaque and resolve references after the whole message is read.
const fence = /^ {0,3}(\x60{3,}|~{3,})(.*)$/;
const heading = /^ {0,3}(#{1,6})(?:[ \t]+|$)(.*)$/;
const quote = /^ {0,3}> ?/;
const bullet = /^( {0,3})([-+*]|\d{1,9}[.)])([ \t]+|$)/;
const rule = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/;
const definition = /^ {0,3}\[([^\[\]]{1,999})\]:[ \t]*(.+)$/;
const destination = /^(?:<([^<>]+)>|(\S+))(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^()]*\)))?$/;
const indent = /^(?: {4}|\t)/;

export function reference(label) {
  return label.trim().replace(/\s+/g, " ").toLowerCase();
}

function cells(line) {
  const row = line.trim().replace(/^\|/, "").replace(/(?<!\\)\|$/, "");
  return row.split(/(?<!\\)\|/).map(cell => cell.trim().replace(/\\\|/g, "|"));
}

function tableHeader(line, separator) {
  if (!separator || !line.includes("|") || !/^[ \t|:-]+$/.test(separator)) return;
  const spec = cells(separator);
  if (!spec.every(cell => /^:?-+:?$/.test(cell))) return;
  const headers = cells(line);
  if (spec.length !== headers.length) return;
  const align = spec.map(cell => cell.endsWith(":") ? (cell.startsWith(":") ? "center" : "right") : "left");
  return { kind: "table", headers, align, rows: [] };
}

function startsBlock(line) {
  return heading.test(line) || fence.test(line) || quote.test(line) ||
    rule.test(line) || bullet.test(line) || definition.test(line);
}

function blocks(lines, doc, depth = 0) {
  // Stop pathological nesting without dropping any of the message.
  if (depth >= 16) return [{ kind: "literal", text: lines.join("\n") }];
  const result = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }
    const opening = fence.exec(line);
    if (opening) {
      const [, mark, info] = opening;
      const padding = line.indexOf(mark);
      const body = [];
      i++;
      while (i < lines.length) {
        const next = lines[i++];
        const close = fence.exec(next);
        if (close && close[1][0] === mark[0] && close[1].length >= mark.length && !close[2].trim()) break;
        body.push(next.slice(Math.min(padding, next.length - next.trimStart().length)));
      }
      result.push({ kind: "code", language: info.trim().split(/\s/, 1)[0], text: body.length ? body.join("\n") + "\n" : "" });
      continue;
    }
    if (indent.test(line)) {
      const body = [];
      while (i < lines.length && (indent.test(lines[i]) || !lines[i].trim())) {
        body.push(lines[i++].replace(indent, ""));
      }
      while (body.length && !body.at(-1).trim()) body.pop();
      result.push({ kind: "code", text: body.join("\n") + "\n" });
      continue;
    }
    const ref = definition.exec(line);
    const target = ref && destination.exec(ref[2].trim());
    if (ref && (target || ref[1].startsWith("^"))) {
      i++;
      const label = reference(ref[1]);
      if (label.startsWith("^")) {
        const body = [ref[2]];
        while (i < lines.length && indent.test(lines[i])) body.push(lines[i++].replace(indent, ""));
        doc.notes.set(label, body.join("\n"));
      } else if (!doc.links.has(label)) {
        doc.links.set(label, target[1] ?? target[2]);
      }
      continue;
    }
    const title = heading.exec(line);
    if (title) {
      result.push({ kind: "h" + title[1].length, text: title[2].trimEnd().replace(/[ \t]#+$/, "").trimEnd() });
      i++;
      continue;
    }
    if (rule.test(line)) {
      result.push({ kind: "hr" });
      i++;
      continue;
    }
    if (quote.test(line)) {
      const body = [];
      while (i < lines.length && quote.test(lines[i])) body.push(lines[i++].replace(quote, ""));
      result.push({ kind: "quote", children: blocks(body, doc, depth + 1) });
      continue;
    }
    const first = bullet.exec(line);
    if (first) {
      const ordered = first[2].length > 1;
      const items = [];
      while (i < lines.length && !rule.test(lines[i])) {
        const marker = bullet.exec(lines[i]);
        if (!marker || marker[1] !== first[1] || marker[2].at(-1) !== first[2].at(-1)) break;
        const padding = " ".repeat(marker[0].length);
        const body = [lines[i++].slice(padding.length)];
        const task = /^\[([ xX])\]\s+/.exec(body[0]);
        if (task) body[0] = body[0].slice(task[0].length);
        while (i < lines.length) {
          if (!lines[i].trim()) { body.push(""); i++; }
          else if (lines[i].startsWith(padding)) body.push(lines[i++].slice(padding.length));
          else if (body.at(-1) && !startsBlock(lines[i])) body.push(lines[i++]);
          else break;
        }
        items.push({ checked: task ? task[1] !== " " : undefined, children: blocks(body, doc, depth + 1) });
      }
      result.push({ kind: ordered ? "ol" : "ul", start: ordered ? parseInt(first[2], 10) : undefined, items });
      continue;
    }
    const table = tableHeader(line, lines[i + 1]);
    if (table) {
      i += 2;
      while (i < lines.length && lines[i].includes("|") && !startsBlock(lines[i])) {
        table.rows.push(cells(lines[i++]));
      }
      result.push(table);
      continue;
    }

    const paragraph = [line];
    let kind = "p";
    i++;
    while (i < lines.length && lines[i].trim()) {
      if (/^ {0,3}(?:=+|-+)[ \t]*$/.test(lines[i])) {
        kind = lines[i++].trim()[0] === "=" ? "h1" : "h2";
        break;
      }
      if (startsBlock(lines[i]) || tableHeader(lines[i], lines[i + 1])) break;
      paragraph.push(lines[i++]);
    }
    result.push({ kind, text: paragraph.join("\n").trim() });
  }
  return result;
}

export function parseMarkdown(value) {
  const doc = { links: new Map(), notes: new Map() };
  const lines = value.split(/\r\n?|\n/);
  // A final line break terminates the last line of a streaming fence.
  if (lines.at(-1) === "") lines.pop();
  doc.blocks = blocks(lines, doc);
  return doc;
}
