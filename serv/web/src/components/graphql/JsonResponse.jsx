import React, { useMemo, useState } from "react";
import { highlight } from "./highlight";

const lineHeight = 22;

// Workbench emits JSON.stringify(..., null, 2). Each nonempty container
// opens at the end of one line and closes on its own line. String values
// always end with a quote, even when the text inside contains brackets.
function responseLines(value) {
  const lines = value.split("\n");
  const stack = [];
  const ends = new Map();
  lines.forEach((line, i) => {
    if (line.endsWith("{") || line.endsWith("[")) stack.push(i);
    else if (/^\s*[}\]]/.test(line)) ends.set(stack.pop(), i);
  });
  return { lines, ends };
}

function JsonResponse({ value }) {
  const { lines, ends } = useMemo(() => responseLines(value), [value]);
  const [folded, setFolded] = useState(new Set());
  const [top, setTop] = useState(0);
  const visible = useMemo(() => {
    if (!folded.size) return null;
    const indices = [];
    for (let i = 0; i < lines.length; i++) {
      indices.push(i);
      if (folded.has(i) && ends.has(i)) i = ends.get(i);
    }
    return indices;
  }, [lines, ends, folded]);

  // Large responses use fixed-height rows and a small overscan. Copy
  // response always uses the original string, including collapsed rows.
  const count = visible?.length ?? lines.length;
  const windowed = count > 1000;
  const start = windowed ? Math.max(0, Math.min(top - 20, count - 60)) : 0;
  const end = windowed ? Math.min(count, start + 60 + Math.ceil(window.innerHeight / lineHeight)) : count;
  function scroll(event) {
    // Update the rendered window in ten-line steps, within the overscan.
    setTop(10 * Math.floor(event.currentTarget.scrollTop / (10 * lineHeight)));
  }
  function toggle(index) {
    const next = new Set(folded);
    if (next.has(index)) next.delete(index);
    else next.add(index);
    setFolded(next);
  }

  return (
    <pre aria-label="Response JSON" tabIndex={0} className={"query-code code-response" + (windowed ? " windowed" : "")}
      style={{ lineHeight: lineHeight + "px" }} onScroll={windowed ? scroll : undefined}>
      {start > 0 && <span aria-hidden="true" style={{ display: "block", height: start * lineHeight }} />}
      {Array.from({ length: end - start }, (_, offset) => {
        const i = visible?.[start + offset] ?? start + offset;
        const last = ends.get(i);
        const closed = folded.has(i) && last != null;
        const text = closed ? lines[i] + " … " + lines[last].trimStart() : lines[i];
        return (
          <span key={i} className="code-line" data-line={i + 1}>
            {last != null && <button type="button" aria-label={(closed ? "Expand" : "Collapse") + " line " + (i + 1)}
              aria-expanded={!closed} onClick={() => toggle(i)} />}
            {text.length > 16000 ? text : highlight(text)}
          </span>
        );
      })}
      {end < count && <span aria-hidden="true" style={{ display: "block", height: (count - end) * lineHeight }} />}
    </pre>
  );
}

export default React.memo(JsonResponse);
