import React, { useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState } from "react";
import { completeQuery } from "@/services/workbench";
import { completionContext, completionEdit, indentQuery, keyEdit } from "./editing";
import { highlight } from "./highlight";
import "./editor.css";

const limit = 40;

// In ordinary queries only the edited line needs to be tokenized again.
// Triple-quoted strings can carry lexer state from one line to the next.
const Line = React.memo(function Line({ text, number }) {
  return <span className="code-line" data-line={number}>{highlight(text)}</span>;
});

function highlightedLines(value) {
  // Bound the DOM work on paste, including long runs of blank lines.
  if (value.length > 48000) return null;
  const lines = value.split("\n", 2001);
  if (lines.length > 2000) return null;
  const state = value.includes('"""') ? {} : null;
  return lines.map((line, i) => (
    state ? <span key={i} className="code-line" data-line={i + 1}>{highlight(line, state)}</span>
      : <Line key={i} text={line} number={i + 1} />
  ));
}

// Measure the cursor in the highlighted copy. Its line boxes already
// account for wrapping, variable-width characters, tabs and scrolling.
function positionList(list, mirror, { value, pos }) {
  const box = list.parentElement.getBoundingClientRect();
  const before = value.slice(0, pos);
  const line = mirror?.children[before.split("\n").length - 1];
  let caret = line?.getBoundingClientRect() || { top: box.top, bottom: box.top, left: box.left };
  if (line) {
    let offset = pos - before.lastIndexOf("\n") - 1;
    const walker = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      if (offset <= node.length) {
        const range = document.createRange();
        range.setStart(node, offset);
        range.collapse(true);
        const rect = range.getBoundingClientRect?.();
        if (rect?.height) caret = rect;
        break;
      }
      offset -= node.length;
    }
  }
  const above = caret.top - box.top;
  const below = box.bottom - caret.bottom;
  const flip = below < 150 && above > below;
  list.style.maxHeight = Math.max(30, Math.min(216, (flip ? above : below) - 4)) + "px";
  const top = flip ? above - list.offsetHeight - 2 : caret.bottom - box.top + 2;
  list.style.top = Math.max(0, Math.min(top, box.height - list.offsetHeight)) + "px";
  list.style.left = Math.max(0, Math.min(caret.left - box.left, box.width - list.offsetWidth)) + "px";
}

function CodeEditor({ ref, value, onChange, account, columns, label, mode = "graphql", hint = "", compact = false }) {
  const input = useRef(null);
  const mirror = useRef(null);
  const list = useRef(null);
  const pending = useRef(null);
  const inserting = useRef(false);
  const listId = useId();
  const [menu, setMenu] = useState(null);
  const [error, setError] = useState("");
  const editableQuery = mode === "graphql";
  const lines = useMemo(() => highlightedLines(value), [value]);

  function cancel() {
    clearTimeout(pending.current?.timer);
    pending.current?.controller.abort();
    pending.current = null;
  }

  function dismiss() {
    cancel();
    setMenu(null);
    setError("");
  }

  useLayoutEffect(() => cancel, [account, columns]);

  function checkSelection() {
    const field = input.current;
    const active = pending.current || menu;
    if (active && (field.value !== active.value || field.selectionStart !== active.pos || field.selectionEnd !== active.pos)) dismiss();
  }

  function suggest(explicit = false) {
    const field = input.current;
    const { value, selectionStart: pos, selectionEnd } = field;
    dismiss();
    if (!editableQuery || pos !== selectionEnd || (!explicit && !/[\w@$]/.test(value[pos - 1] || ""))) return;

    // Reuse a complete page only while extending the same word in the
    // current menu. Full pages need a fresh lookup to reach later matches.
    if (!explicit && menu && menu.items.length < limit && pos > menu.pos &&
        value.startsWith(menu.value.slice(0, menu.pos)) && value.slice(pos) === menu.value.slice(menu.pos) &&
        /^\w+$/.test(value.slice(menu.pos, pos))) {
      const prefix = value.slice(menu.from, pos).toLowerCase();
      const items = menu.items.filter(item => item.label.toLowerCase().startsWith(prefix));
      if (items.length) setMenu({ ...menu, value, pos, items, index: 0 });
      return;
    }
    const controller = new AbortController();
    const job = { value, pos, controller };
    pending.current = job;
    async function lookup() {
      const context = completionContext(value.slice(0, pos), columns);
      if (!context) {
        pending.current = null;
        return;
      }
      try {
        const { local, prefix, scope } = context;
        const items = local
          ? local.filter(name => name.toLowerCase().startsWith(prefix.toLowerCase())).slice(0, limit).map(label => ({ label }))
          : await completeQuery(account, context, controller.signal);
        if (controller.signal.aborted || field.value !== value || field.selectionStart !== pos || field.selectionEnd !== pos) return;
        const colon = !local && scope !== "field" && scope !== "directive";
        if (items.length) setMenu({ value, pos, from: pos - prefix.length, items, colon, index: 0 });
      } catch {
        if (!controller.signal.aborted) setError("Suggestions unavailable. Try again with Ctrl+Space.");
      } finally {
        if (pending.current === job) pending.current = null;
      }
    }
    if (explicit) void lookup();
    else job.timer = setTimeout(lookup, 160);
  }

  // Use the browser's editing history for completion, pairing and indentation.
  // setRangeText is the fallback on browsers without the insertText command.
  function insert({ from, to, text, offset }) {
    dismiss();
    const field = input.current;
    field.focus({ preventScroll: true });
    field.setSelectionRange(from, to);
    inserting.current = true;
    try {
      if (!document.execCommand?.(text ? "insertText" : "delete", false, text)) {
        field.setRangeText(text, from, to, "end");
        onChange(field.value);
      }
    } finally {
      inserting.current = false;
    }
    field.setSelectionRange(from + offset, from + offset);
  }

  useImperativeHandle(ref, () => ({
    suggest() {
      input.current.focus({ preventScroll: true });
      suggest(true);
    },
    indent() {
      const text = indentQuery(value);
      if (text !== value) insert({ from: 0, to: value.length, text, offset: Math.min(input.current.selectionStart, text.length) });
      else input.current.focus();
    },
  }));

  function choose(item) {
    const field = input.current;
    if (menu.value === field.value && menu.pos === field.selectionStart && menu.pos === field.selectionEnd) insert(completionEdit(menu, item.label));
    else dismiss();
  }

  function keyDown(event) {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    const { key, currentTarget: field } = event;
    if (editableQuery && event.ctrlKey && key === " ") {
      event.preventDefault();
      suggest(true);
      return;
    }
    if (key === "Escape" && (menu || pending.current || error)) {
      event.preventDefault();
      event.stopPropagation();
      dismiss();
      return;
    }
    if (event.metaKey || event.ctrlKey || event.altKey) return;
    if (menu && !event.shiftKey && ["ArrowDown", "ArrowUp", "Enter", "Tab"].includes(key)) {
      event.preventDefault();
      const size = menu.items.length;
      if (key === "ArrowDown" || key === "ArrowUp") {
        setMenu({ ...menu, index: (menu.index + (key === "ArrowDown" ? 1 : -1) + size) % size });
      } else choose(menu.items[menu.index]);
      return;
    }
    const pos = field.selectionStart;
    const edit = keyEdit(field.value, pos, key, field.selectionEnd);
    if (!edit) return;
    event.preventDefault();
    if (edit.skip) {
      dismiss();
      field.setSelectionRange(pos + 1, pos + 1);
    } else {
      insert({ from: pos, to: field.selectionEnd, ...edit });
    }
  }

  function syncScroll() {
    if (mirror.current) mirror.current.scrollTop = input.current.scrollTop;
    if (list.current) positionList(list.current, mirror.current, menu);
  }
  useLayoutEffect(() => {
    syncScroll();
    checkSelection();
    const option = list.current?.children[menu?.index];
    if (option) {
      const box = list.current;
      if (option.offsetTop < box.scrollTop) box.scrollTop = option.offsetTop;
      else if (option.offsetTop + option.offsetHeight > box.scrollTop + box.clientHeight) {
        box.scrollTop = option.offsetTop + option.offsetHeight - box.clientHeight;
      }
    }
  }, [value, menu]);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className={"query-code code-editor" + (compact || !lines ? " compact" : "")}>
        {lines && <pre ref={mirror} aria-hidden="true">{lines}</pre>}
        <textarea ref={input} aria-label={label} value={value} placeholder={hint}
          spellCheck={false} autoCapitalize="off" autoCorrect="off" autoComplete="off"
          aria-autocomplete={editableQuery ? "list" : undefined}
          aria-controls={menu ? listId : undefined}
          aria-activedescendant={menu ? listId + "-" + menu.index : undefined}
          onChange={event => {
            onChange(event.currentTarget.value);
            if (inserting.current) return;
            if (event.nativeEvent.isComposing || event.nativeEvent.inputType?.startsWith("history")) dismiss();
            else suggest();
          }}
          onCompositionStart={dismiss} onSelect={checkSelection} onKeyDown={keyDown}
          onScroll={syncScroll} onBlur={dismiss} />
        {menu && <ul id={listId} ref={list} role="listbox" aria-label="Suggestions" className="code-options">
          {menu.items.map((item, index) =>
            <li key={item.label} id={listId + "-" + index} role="option" aria-selected={index === menu.index}
              onMouseDown={event => event.preventDefault()} onClick={() => choose(item)}>
              <span>{item.label}</span><small>{item.detail || item.kind}</small>
            </li>)}
        </ul>}
      </div>
      {error && <p role="status" className="px-3 py-1 text-xs text-warning">{error}</p>}
    </div>
  );
}

export default React.memo(CodeEditor);
