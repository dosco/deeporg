import React from "react";
import { requestDocument } from "@/services/agent";
import { Button } from "@/components/ui/button";

function differences(before, after) {
  const changes = [];
  const add = (name, a, b) => {
    if (JSON.stringify(a) !== JSON.stringify(b)) changes.push({name, a, b});
  };
  add("Title", before.title, after.title);
  add("Reporting dates", before.period, after.period);
  for (const key of ["blocks", "definitions"]) {
    const index = doc => new Map((doc[key] || []).map(item => [item.id, item]));
    const a = index(before), b = index(after);
    add(key === "blocks" ? "Block order" : "Query order", [...a.keys()], [...b.keys()]);
    for (const id of new Set([...a.keys(), ...b.keys()])) {
      const prev = a.get(id), next = b.get(id);
      if (prev?.sheet && next?.sheet) {
        // Show addresses instead of entire worksheets only when every other
        // property (including formats and range bindings) is identical.
        const metadata = block => JSON.stringify({...block,sheet:{...block.sheet,cells:undefined}});
        if (metadata(prev) === metadata(next)) {
          const left = prev.sheet.cells, right = next.sheet.cells;
          for (const cell of new Set([...Object.keys(left), ...Object.keys(right)])) {
            add((prev.title || id) + " · " + id + "!" + cell, left[cell], right[cell]);
          }
          continue;
        }
      }
      add((key === "blocks" ? "Block " : "Query ") + id, prev, next);
    }
  }
  return changes;
}

function exact(value) {
  if (value === undefined) return "Absent";
  return JSON.stringify(value,null,2).replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g,
    char => "\\u" + char.charCodeAt(0).toString(16).padStart(4,"0"));
}

export function DocumentApproval({approval,account,decide,deciding,state}) {
  const [draft,setDraft] = React.useState(null);
  const {id,revision} = approval.preview;
  const pending = state.status === "pending";
  React.useEffect(() => {
    if (!pending) return;
    const controller = new AbortController();
    requestDocument({action:"proposal",id,revision,approval_id:approval.id}, controller.signal, account)
      .then(result => {
        if (controller.signal.aborted) return;
        if (!approval.hash || result.hash!==approval.hash || result.before.id!==id || result.before.revision!==revision ||
            result.after.id!==id || result.after.revision!==revision+1) throw Error("stale");
        setDraft({title:result.before.title,changes:differences(result.before,result.after)});
      })
      .catch(() => { if (!controller.signal.aborted) setDraft({unavailable:true}); });
    return () => controller.abort();
  },[account,approval.hash,approval.id,id,revision,pending]);
  if (!pending) return <p role="status" className="text-sm">{state.status==="executed" ?
    "Approved and saved document revision " + (revision+1) + "." : "Document edit " + state.status + "."}</p>;
  return <section aria-label="Document edit awaiting approval" className="grid min-w-0 gap-3 rounded-xl border bg-raised p-4 text-sm">
    <h3 className="font-semibold">Review document edit · Revision {revision} → {revision+1}</h3>
    {!draft ? <p role="status">Checking access and loading changes…</p> :
      draft.unavailable ? <p role="alert">This proposal is no longer available. Check the latest document and request a new edit.</p> : <>
        <p className="break-words">{draft.title}</p>
        {draft.changes.map(({name,a,b}) => <div key={name} className="grid min-w-0 gap-1">
          <h4 className="font-medium">{name}</h4>
          {[[a,"Before"],[b,"Proposed"]].map(([value,label]) => <div key={label} className="min-w-0">
            <span className="text-xs text-muted-foreground">{label}</span>
            <pre dir="ltr" className="max-h-56 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-2 text-xs">{exact(value)}</pre>
          </div>)}
        </div>)}
        <p>Approval saves this revision for everyone who can open the live document. Form actions require a separate submission.</p>
      </>}
    {approval.expires_at && <p className="text-xs text-muted-foreground">Expires {new Date(approval.expires_at).toLocaleString()}</p>}
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={Boolean(deciding) || !draft?.changes?.length} onClick={()=>decide("approve")}>Approve edit</Button>
      <Button size="sm" variant="outline" disabled={Boolean(deciding)} onClick={()=>decide("reject")}>Reject</Button>
    </div>
    {state.error && <p role="alert">{state.error}</p>}
  </section>;
}
