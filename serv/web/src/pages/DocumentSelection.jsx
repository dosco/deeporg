import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { Button } from "@/components/ui/button";
import { offsetAt, pointAt } from "../lib/document-text";

export function selectionLabel(p, title) {
  const part = p.compare ? " · Report comparison" : p.cell ? " · " + p.cell : p.end ? " · Text " + (p.start || 0) + "–" + p.end : "";
  return (title || p.block || "Document") + part + " · Revision " + p.revision;
}

// Render the actual Markdown source when selecting. A browser selection
// over rendered links, headings and lists has different offsets.
export function SelectNoteText({ block, attach, canEdit, close, initial }) {
  const input = React.useRef(null);
  const [range, setRange] = React.useState(() => initial?.end ? {start:initial.start || 0, end:initial.end} : null);
  const text = block.text.replace(/\r\n?/g,"\n");
  React.useLayoutEffect(() => {
    if (initial?.end) input.current.setSelectionRange(offsetAt(text, initial.start || 0), offsetAt(text, initial.end));
  }, [initial, text]);
  return <div className="grid gap-2">
    <Textarea ref={input} aria-label={(block.title || block.id) + " text selection"} value={text} readOnly autoFocus
      rows={Math.min(12, Math.max(3,text.split("\n").length+1))}
      compact className="p-3 font-mono leading-6"
      onSelect={e => {
        const {selectionStart:a, selectionEnd:b} = e.currentTarget;
        setRange(a===b ? null : {start:pointAt(text,a),end:pointAt(text,b)});
      }}/>
    <div className="flex flex-wrap items-center gap-2">
      <span className="mr-auto text-xs text-muted-foreground">{range ? (range.end-range.start)+" selected" : "Highlight the text to discuss."}</span>
      <Button size="sm" disabled={!range || !attach} onClick={()=>attach(range)}>Ask about text</Button>
      {canEdit && <Button size="sm" variant="outline" disabled={!range || !attach} onClick={()=>attach(range,true)}>Edit selection</Button>}
      <Button size="sm" variant="ghost" onClick={close}>Cancel</Button>
    </div>
  </div>;
}
