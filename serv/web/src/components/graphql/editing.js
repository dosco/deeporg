import { cursorContext, tokens } from "./syntax";

const pairs = { "{": "}", "(": ")", "[": "]", '"': '"' };

// Only change leading whitespace. Brackets in comments and string values
// aren't tokens of their own. Even leading spaces in block strings are data.
export function indentQuery(value) {
  let depth = 0;
  const state = {};
  return value.split("\n").map(line => {
    const preserve = state.block;
    const body = line.trimStart();
    const indent = Math.max(0, depth - Number(/^[})\]]/.test(body)));
    for (const { text } of tokens(line, state)) {
      if ("{([".includes(text)) depth++;
      if ("})]".includes(text)) depth = Math.max(0, depth - 1);
    }
    return preserve || !body ? line : "  ".repeat(Math.min(64, indent)) + body;
  }).join("\n");
}

// Return the replacement and the new caret offset within it. All other
// keys, including Tab when the menu is closed, keep their native behavior.
export function keyEdit(value, pos, key, end = pos) {
  if (end !== pos && !Object.hasOwn(pairs, key)) return null;
  const left = value[pos - 1];
  const right = value[end];
  if (key === "Enter") {
    const line = value.slice(value.lastIndexOf("\n", pos - 1) + 1, pos);
    const base = line.match(/^[ \t]*/)[0];
    const indent = base + ("{[(".includes(left) ? "  " : "");
    if (!indent) return null;
    const close = indent !== base && pairs[left] === right ? "\n" + base : "";
    return { text: "\n" + indent + close, offset: 1 + indent.length };
  }
  if (key === "Backspace" && right && pairs[left] === right) {
    return { from: pos - 1, to: pos + 1, text: "", offset: 0 };
  }
  if (end === pos && key === right && '})]"'.includes(key) && left !== "\\") return { skip: true };
  if (!Object.hasOwn(pairs, key) || (right && !/[\s,)\]}]/.test(right))) return null;
  // Leave punctuation alone while typing literals and comments.
  let last;
  const state = {};
  for (const item of tokens(value.slice(0, pos), state)) last = item;
  if (state.block || last?.kind === "comment" || last?.kind === "string") return null;
  return { text: key + pairs[key], offset: 1 };
}

export function completionContext(before, columns) {
  if (!columns) return cursorContext(before);
  // Setup already supplies its own column list, independent of the active
  // data account. Never send a role filter to the completion endpoint.
  const prefix = before.slice(-257).match(/\$?\w*$/)[0];
  const left = before.slice(0, before.length - prefix.length);
  if (/^\s*\{\s*$/.test(left)) return { prefix, local: columns };
  if (/:\s*\{\s*$/.test(left)) return { prefix, local: ["eq"] };
  if (/\beq\s*:\s*$/.test(left)) return { prefix, local: ["$user_email"] };
  return null;
}

export function completionEdit({ value, pos, from, colon }, label) {
  let to = pos;
  while (to < value.length && /\w/.test(value[to])) to++;
  const text = label + (colon && !/^\s*:/.test(value.slice(to)) ? ": " : "");
  return { from, to, text, offset: text.length };
}
