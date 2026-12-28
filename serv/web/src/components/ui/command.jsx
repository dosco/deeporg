import React, { useId, useLayoutEffect, useRef, useState } from "react";
import { Search } from "@/components/icons";
import { Modal } from "./modal";

// Prefer complete words and substrings, then accept abbreviations like "wkb".
function rank(item, query) {
  if (!query) return 0;
  const label = item.label.toLowerCase();
  if (label === query) return 0;
  if (label.startsWith(query)) return 1;
  const text = [item.group, label, item.hint].join(" ").toLowerCase();
  if (text.includes(query)) return 2;
  let pos = 0;
  for (const char of query) {
    pos = text.indexOf(char, pos) + 1;
    if (!pos) return -1;
  }
  return 3;
}

function matches(items, query) {
  const groups = new Map();
  const ranked = items.map(item => ({ item, score: rank(item, query) }))
    .filter(hit => hit.score >= 0).sort((a, b) => a.score - b.score);
  for (const { item } of ranked) {
    if (!groups.has(item.group)) groups.set(item.group, []);
    groups.get(item.group).push(item);
  }
  return [...groups.values()].flat();
}

export function CommandDialog({ items, onDismiss }) {
  const id = useId();
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(0);
  const activeRef = useRef(null);
  const results = matches(items, query.trim().toLowerCase());
  const selected = Math.min(index, results.length - 1);
  const active = results[selected];

  useLayoutEffect(() => {
    activeRef.current?.scrollIntoView?.({ block: "nearest" });
  }, [selected, query]);

  function select(run) {
    onDismiss();
    run();
  }

  function navigate(event) {
    if (!active || event.nativeEvent.isComposing || event.keyCode === 229) return;
    const key = event.key;
    if (key === "Enter") select(active.run);
    else if (key === "Home") setIndex(0);
    else if (key === "End") setIndex(results.length - 1);
    else if (key === "ArrowDown" || (event.ctrlKey && (key === "n" || key === "j"))) setIndex(Math.min(selected + 1, results.length - 1));
    else if (key === "ArrowUp" || (event.ctrlKey && key === "p")) setIndex(Math.max(selected - 1, 0));
    else return;
    event.preventDefault();
  }

  return (
    <Modal onDismiss={onDismiss} aria-label="Command menu">
      <div className="fixed left-1/2 top-[15vh] w-[min(92vw,38rem)] -translate-x-1/2 overflow-hidden rounded-[1.75rem] bg-popover text-popover-foreground shadow-float">
        <div className="flex h-14 items-center gap-3 border-b px-5">
          <Search aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
          <input role="combobox" aria-label="Search console views and actions" aria-expanded="true"
            aria-autocomplete="list" aria-controls={id} aria-activedescendant={active ? id + selected : undefined}
            className="h-12 w-full bg-transparent text-[0.9375rem] outline-none placeholder:text-muted-foreground"
            placeholder="Go to a view or run an action" autoComplete="off" value={query}
            onChange={event => { setQuery(event.target.value); setIndex(0); }} onKeyDown={navigate} />
        </div>
        <div id={id} role="listbox" aria-label="Views and actions" className="max-h-[min(60vh,24rem)] overflow-y-auto overscroll-contain p-2">
          {results.map(({ group, label, hint, current, icon: Icon, tone, run }, i) => (
            <React.Fragment key={group + label}>
              {group !== results[i - 1]?.group && <div aria-hidden="true" className="px-3 py-2 font-mono text-[0.6875rem] uppercase tracking-[0.08em] text-muted-foreground">{group}</div>}
              <div role="option" id={id + i} aria-selected={i === selected} ref={i === selected ? activeRef : null}
                className="flex cursor-pointer select-none items-center gap-3 rounded-full px-3 py-2 text-[0.9375rem] font-medium text-foreground aria-selected:bg-accent aria-selected:text-accent-foreground"
                onPointerMove={() => setIndex(i)} onMouseDown={event => event.preventDefault()} onClick={() => select(run)}>
                <span data-tone={tone} className="tone-tile size-6"><Icon aria-hidden="true" className="size-3.5" /></span>
                <span><span className="sr-only">{group} </span>{label}</span>
                {current && <span className="ml-auto font-mono text-[0.6875rem] text-brand">current</span>}
                {hint && <span className="ml-auto font-mono text-[0.6875rem] text-muted-foreground">{hint}</span>}
              </div>
            </React.Fragment>
          ))}
        </div>
        {!active && <div role="status" className="py-10 text-center text-sm text-muted-foreground">No matches</div>}
      </div>
    </Modal>
  );
}
