// The wire format uses Unicode code points. The DOM uses UTF-16 offsets.
export const pointAt = (text, index) => Array.from(text.slice(0, index)).length;
export const offsetAt = (text, point) => Array.from(text).slice(0, point).join("").length;

function span(a, b) {
  let start = 0, end = a.length, tail = b.length;
  while (start < end && start < tail && a[start] === b[start]) start++;
  while (end > start && tail > start && a[end - 1] === b[tail - 1]) { end--; tail--; }
  return { start, end, insert: b.slice(start, tail) };
}

export function movePoint(from, to, point) {
  const { start, end, insert } = span(Array.from(from), Array.from(to));
  if (point < start) return point;
  return start + insert.length + Math.max(0, point - end);
}

// Typing may continue while a save is in flight. Replay only what was
// typed since that request on top of its authorized, possibly merged result.
// Match mergeNote's insertion order and refuse overlapping replacements.
export function pendingText(sent, next, committed) {
  if (sent === next) return committed;
  if (sent === committed) return next;
  if (next === committed) return null;
  const base = Array.from(sent), head = Array.from(committed);
  const local = span(base, Array.from(next)), peer = span(base, head);
  if (peer.end <= local.start) {
    local.start += head.length - base.length;
    local.end += head.length - base.length;
  } else if (local.end > peer.start) return null;
  head.splice(local.start, local.end - local.start, ...local.insert);
  return head.join("");
}
