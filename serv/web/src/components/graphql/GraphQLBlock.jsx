import React, { lazy, Suspense, useState } from "react";
import { CopyButton } from "@/components/ui/copy-button";
import { Button } from "@/components/ui/button";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";
import { highlight } from "./highlight";

const CodeEditor = lazy(() => import("./CodeEditor"));

// Static snippets don't load the editor, issue requests, or execute code.
export const GraphQLText = React.memo(function GraphQLText({ value }) {
  return (
    <code className="query-code">{value.length > 16000 ? value : highlight(value)}</code>
  );
});

export function GraphQLBlock({ value, editable = false }) {
  const operator = useOperatorIdentity();
  return <Snippet key={operatorIdentityKey(operator) + value} value={value} editable={editable} account={operator.accountId} />;
}

function Snippet({ value, editable, account }) {
  const [draft, setDraft] = useState(null);
  if (!value) return null;
  return (
    <div className="min-w-0 rounded-xl bg-accent text-xs">
      <div className="flex items-center gap-1 px-2 pt-1">
        <span className="mr-auto pl-1 font-medium text-muted-foreground">{draft == null ? "GraphQL" : "Local copy"}</span>
        {editable && <Button type="button" size="sm" variant="ghost" onClick={() => setDraft(draft == null ? value : null)}>
          {draft == null ? "Edit copy" : "Discard copy"}
        </Button>}
        <CopyButton text={draft ?? value} label="Copy GraphQL" />
      </div>
      {draft == null ? (
        <pre className="max-h-72 overflow-auto whitespace-pre-wrap break-words p-3 pt-1 leading-5"><GraphQLText value={value} /></pre>
      ) : (
        <Suspense fallback={<p className="p-3">Opening editor…</p>}>
          <div className="h-48"><CodeEditor label="GraphQL copy" compact value={draft} onChange={setDraft} account={account} /></div>
        </Suspense>
      )}
    </div>
  );
}
