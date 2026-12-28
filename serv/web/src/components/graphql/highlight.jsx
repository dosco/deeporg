import React from "react";
import { tokens } from "./syntax";

// Keep unstyled runs (field names, punctuation and spaces) in one text node.
// The caller can carry lexer state across lines for multiline strings.
export function highlight(source, state) {
  const parts = [];
  let start = 0;
  let pos = 0;
  for (const { text, kind } of tokens(source, state)) {
    if (kind && kind !== "name") {
      if (start < pos) parts.push(source.slice(start, pos));
      parts.push(<span key={pos} className={"tok-" + kind}>{text}</span>);
      start = pos + text.length;
    }
    pos += text.length;
  }
  if (start < pos) parts.push(source.slice(start));
  return parts;
}
