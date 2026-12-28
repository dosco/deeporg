import React from "react";
import { reference } from "./markdown-blocks";

const entities = new Map(Object.entries({ amp: "&", quot: '"', apos: "'", lt: "<", gt: ">", nbsp: "\u00a0" }));

function decode(token) {
  if (token.startsWith("\\")) return token.slice(1);
  const name = token.slice(1, -1);
  if (!name.startsWith("#")) return entities.get(name) ?? token;
  const value = Number(name.slice(1).replace(/^x/i, "0x"));
  return value > 0 && value <= 0x10ffff && !(value >= 0xd800 && value <= 0xdfff)
    ? String.fromCodePoint(value) : "\ufffd";
}

function href(destination) {
  const url = destination.replace(/\\[^\w\s]|&(?:#x[\da-f]+|#\d+|\w+);/gi, decode);
  if (/[\u0000-\u001f\\]/.test(url)) return "#";
  return /^(?:https?:\/\/|mailto:|\/(?!\/)|#)/i.test(url) ? url : "#";
}

function link(key, url, label) {
  return (
    <a key={key} href={href(url)} target="_blank" rel="noreferrer noopener"
      className="font-medium text-brand underline underline-offset-4">{label}</a>
  );
}

// A label may contain a linked image. Accept balanced parentheses in URLs
// and consume optional link titles without adding them to the destination.
const labelPattern = /!?\[([^\[\]\n]*|!\[[^\[\]\n]*\]\([^\n)]*\))\]/y;
const targetPattern = /\([ \t]*(?:<([^<>\n]*)>|((?:[^\\()\s]|\\.|[(][^()\s]*[)])+))(?:[ \t]+(?:"[^"\n]*"|'[^'\n]*'))?[ \t]*\)/y;
const refPattern = /\[([^\[\]\n]*)\]/y;

function linkAt(source, start, doc, insideLink) {
  labelPattern.lastIndex = start;
  const label = labelPattern.exec(source);
  if (!label) return;
  const end = labelPattern.lastIndex;
  const image = source[start] === "!";
  const name = reference(label[1]);
  if (!insideLink && !image && doc.notes.has(name)) {
    if (!doc.used.has(name)) doc.used.set(name, doc.used.size + 1);
    const number = doc.used.get(name);
    return { end, node: <sup key={start}><a href={"#" + doc.id + number}>[{number}]</a></sup> };
  }
  targetPattern.lastIndex = end;
  refPattern.lastIndex = end;
  const target = targetPattern.exec(source);
  const ref = target ? null : refPattern.exec(source);
  const url = target ? target[1] ?? target[2] : doc.links.get(ref?.[1] ? reference(ref[1]) : name);
  if (url == null || (insideLink && !image)) return;
  const next = target ? targetPattern.lastIndex : ref ? refPattern.lastIndex : end;
  const text = image ? label[1] || url || "image link" : inline(label[1], doc, true);
  return {
    end: next,
    node: insideLink ? text : link(start, url, text),
  };
}

function autoLink(key, raw) {
  const angle = raw.startsWith("<");
  const text = angle ? raw.slice(1, -1) : raw;
  const url = /^www\./i.test(text) ? "https://" + text
    : text.includes("@") && !text.includes("://") ? "mailto:" + text : text;
  return link(key, url, text);
}

// Exclude closing punctuation and emphasis from bare URLs. Keep balanced
// parentheses such as those in documentation links.
function bareUrl(raw, mark) {
  let end = raw.length;
  let unmatched = 0;
  for (const char of raw) {
    if (char === ")") unmatched++;
    if (char === "(") unmatched--;
  }
  while (end) {
    const last = raw[end - 1];
    if (last === ")" && unmatched > 0) unmatched--;
    else if (!/[.,!?;:]/.test(last)) break;
    end--;
  }
  if (mark && raw.endsWith(mark, end)) end -= mark.length;
  return raw.slice(0, end);
}

function codeEnd(text, from, width) {
  const runs = /\x60+/g;
  runs.lastIndex = from;
  for (let next; (next = runs.exec(text));) {
    if (next[0].length === width) return next.index;
  }
  return -1;
}

const marks = { "*": "em", "_": "em", "**": "strong", "__": "strong", "***": "em", "___": "em", "~~": "del" };

// Scan forward, pairing emphasis as delimiters close. Incomplete spans in a
// streaming answer remain readable and never become HTML.
export function inline(text, doc, insideLink = false) {
  const tokens = /\\(?:\n|[^\w\s]|_)|&(?:#x[\da-f]+|#\d+|[a-z]+);|\x60+|!?\[|<(?:https?:\/\/[^<>\s]+|[^<>\s@]+@[^<>\s@]+)>|<\/?[a-z][^<>\n]*>|\b(?:https?:\/\/|www\.)[^\s<>]+|\b[\w.+-]{1,64}@[\w-]+(?:\.[\w-]+)+|\*{1,3}|_{1,3}|~~|\n/gi;
  const parts = [];
  const open = [];
  let pos = 0;
  for (let match; (match = tokens.exec(text));) {
    const at = match.index;
    const raw = match[0];
    let node;
    if (raw[0] === "\x60") {
      const end = codeEnd(text, tokens.lastIndex, raw.length);
      if (end === -1) continue;
      let code = text.slice(tokens.lastIndex, end).replace(/\n/g, " ");
      if (code.startsWith(" ") && code.endsWith(" ") && code.trim()) code = code.slice(1, -1);
      node = <code key={at} className="rounded-md bg-accent px-1.5 py-px font-mono text-[0.84em] text-foreground">{code}</code>;
      tokens.lastIndex = end + raw.length;
    } else if (raw === "[" || raw === "![") {
      const result = linkAt(text, at, doc, insideLink);
      if (!result) continue;
      node = result.node;
      tokens.lastIndex = result.end;
    } else if (raw.endsWith("\n")) {
      if (raw === "\n" && text.slice(at - 2, at) !== "  ") continue;
      node = <br key={at} />;
    } else if (raw.startsWith("\\") || raw.startsWith("&")) {
      node = decode(raw);
    } else if (Object.hasOwn(marks, raw)) {
      const left = text[at - 1] || "";
      const right = text[tokens.lastIndex] || "";
      if (raw[0] === "_" && /\w/.test(left) && /\w/.test(right)) continue;
      if (open.at(-1)?.mark === raw && /\S/.test(left)) {
        const { index, key } = open.pop();
        if (pos < at) parts.push(text.slice(pos, at));
        const Tag = marks[raw];
        const content = parts.splice(index + 1);
        parts[index] = <Tag key={key}>{raw.length === 3 ? <strong>{content}</strong> : content}</Tag>;
        pos = tokens.lastIndex;
        continue;
      }
      if (!/\S/.test(right) || open.length >= 16) continue;
      open.push({ mark: raw, key: at, index: parts.length + Number(at > pos) });
      node = raw;
    } else {
      if (insideLink || (raw[0] === "<" && !/^<(?:https?:\/\/|[^<>\s@]+@[^<>\s@]+>)/i.test(raw))) continue;
      const url = bareUrl(raw, open.at(-1)?.mark);
      tokens.lastIndex = at + url.length;
      node = autoLink(at, url);
    }
    if (pos < at) parts.push(text.slice(pos, at));
    parts.push(node);
    pos = tokens.lastIndex;
  }
  if (pos < text.length) parts.push(text.slice(pos));
  return parts;
}
